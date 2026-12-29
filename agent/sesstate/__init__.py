"""State of a claude session: background commands, subagents, artifacts, sent files."""

import collections
import json
import os
import threading

import archive
import contours

from .artifacts import (ARTIFACT_PUBLISH, ARTIFACT_URL_RE, DOC_EXT,  # noqa: F401
                        DOC_TOOLS, SENT_TOOLS, artifact_fields, inside, opens, result_text, secrets_dir,
                        sent_files, sent_result)
from .feed import State, _feed_record, _sub_record, ordered_agents  # noqa: F401
from .limits import MAX_ITEMS, MAX_TEXT, work_names  # noqa: F401
from .subagents import (AGENT_ID_RE, TERMINATED_RE, _drop_terminated,  # noqa: F401
                        _lose_older_than, _mark_reported, _stamp, agent_meta,
                        background_meta, letter_text, talks)
from .tasks import (DONE_STATUSES, MAYBE_BACKGROUND, MONITOR_OVER_RE,  # noqa: F401
                    NOTIF_BLOCK_RE, NOTIF_EVENT_RE, NOTIF_STATUS_RE,
                    NOTIF_TASK_RE, NOTIF_USE_RE, STOPPERS,
                    TASK_BASH, TASK_ID_KEYS, TASK_KIND_BY_KEY, TASK_MONITOR,
                    _finish_older_than)
from .wake import ALARMS, TASK_CRON, TASK_WAKE, WAKE_ID, is_wakeup  # noqa: F401
from . import background, calls, runs, workflows  # noqa: F401

TEAMS_DIR = os.environ.get("AACP_CLAUDE_TEAMS")


def teams_dirs():
    """Returns the team directories of every contour, the personal one first."""
    return contours.dirs("teams", TEAMS_DIR)


_team_cache = {}
_team_lock = threading.Lock()


def team_names(path):
    """Returns who is in the team of this session, or None when no team is found."""
    session = os.path.basename(path)[: -len(".jsonl")] if path.endswith(".jsonl") else ""
    if len(session) < 8:
        return None
    cfg = ""
    for root in teams_dirs():
        candidate = os.path.join(root, "session-" + session[:8], "config.json")
        if os.path.exists(candidate):
            cfg = candidate
            break
    if not cfg:
        return None
    try:
        stat = os.stat(cfg)
    except OSError:
        return None
    key = (stat.st_mtime_ns, stat.st_size)
    with _team_lock:
        hit = _team_cache.get(cfg)
        if hit and hit[0] == key:
            return hit[1]
    try:
        with open(cfg, encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return None
    members = data.get("members")
    if not isinstance(members, list):
        return None
    names = {m.get("name") for m in members if isinstance(m, dict) and m.get("name")}
    with _team_lock:
        _team_cache[cfg] = (key, names)
    return names


def _let_go_before_birth(state):
    """Lets go what the previous process of the session took with it."""
    _lose_older_than(state, state.born)
    _finish_older_than(state, state.born)
    background.older_than(state, _stamp(state.born) if state.born else "")
    workflows.finish_older_than(state, _stamp(state.born) if state.born else "")
    calls.older_than(state, _stamp(state.born) if state.born else "")


MAX_STATES = 256
EDGE_BYTES = 1024


def _head_edge_match(f, pos, head, edge):
    """Checks whether the file prefix and the bytes ending at pos still match the cached read."""
    if pos == 0:
        return True
    f.seek(0)
    if f.read(len(head)) != head:
        return False
    f.seek(pos - len(edge))
    return f.read(len(edge)) == edge


def _advance_talk(state, path, st):
    """Reads completed transcript lines from the last byte offset, resetting on replacement or rewrite."""
    sig = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
    if state is not None and state.sig == sig:
        return state
    with open(path, "rb") as f:
        fst = os.fstat(f.fileno())
        if (state is None or state.sig is None
                or state.sig[:2] != (fst.st_dev, fst.st_ino)
                or fst.st_size < state.pos
                or (fst.st_size == state.pos and state.sig[3] != fst.st_mtime_ns)
                or not _head_edge_match(f, state.pos, state.head, state.edge)):
            state = State()
        f.seek(state.pos)
        state.scan_tail = None
        trailing = 0
        advanced = False
        for raw in f:
            if not raw.endswith(b"\n"):
                trailing = len(raw)
                text = raw.decode("utf-8", "replace").strip()
                if text:
                    try:
                        record = json.loads(text)
                    except ValueError:
                        record = None
                    if isinstance(record, dict):
                        tail_scan = dict(state.scan)
                        archive.take_record(tail_scan, record, with_prompts=False)
                        state.scan_tail = tail_scan
                break
            if state.pos < EDGE_BYTES:
                state.head += raw[:EDGE_BYTES - state.pos]
            state.edge = (state.edge + raw)[-EDGE_BYTES:]
            state.pos += len(raw)
            advanced = True
            line = raw.decode("utf-8", "replace")
            try:
                record = json.loads(line)
            except ValueError:
                continue
            if not isinstance(record, dict):
                continue
            archive.take_record(state.scan, record, with_prompts=False)
            _mark_reported(state, record)
            _drop_terminated(state, record)
            try:
                _feed_record(state, record, line)
            except (AttributeError, TypeError, ValueError):
                continue
    state.sig = (fst.st_dev, fst.st_ino, state.pos + trailing, fst.st_mtime_ns)
    if advanced:
        state.talk_dirty = True
    return state


def _refresh_agents(state, path):
    names = team_names(path)
    if names is not None:
        for gone in [name for name in state.agents if name not in names]:
            del state.agents[gone]

    meta = agent_meta(path)
    for name, agent in state.agents.items():
        known = meta.get(name)
        if not known:
            continue
        agent["model"] = known["model"]
        agent["color"] = known["color"]
        agent["last"] = known["last"]
        agent["id"] = known["id"]
        agent["kind"] = known["kind"]
        agent["tokens"] = known["tokens"]
        agent["limit"] = known["limit"]
        agent["limitKnown"] = known["limitKnown"]
        if known["text"]:
            agent["text"] = known["text"]


def read(path, state=None, size=None, born=None, _stat=None):
    """Returns the state of a transcript, reading a ready state on from its position.

    Born is when the process of the session started, in epoch seconds: the
    subagents spawned and the background work started before it died with
    the process that ran them.
    """
    st = _stat if _stat is not None else os.stat(path)
    state = _advance_talk(state, path, st)
    if born:
        state.born = born
    if state.talk_dirty:
        _refresh_agents(state, path)
        state.talk_dirty = False
    # The transcripts of the subagents are read whether the session's own grew
    # or not: a session waiting for its agents writes nothing while they start
    # and finish the work it is waiting for.
    _read_subs(state, path)
    if state.bg:
        background.fill(state, background_meta(path))
    workflows.fill(state, path)
    _let_go_before_birth(state)
    return state


def _read_subs(state, path):
    """Reads the background work out of the transcripts of the subagents."""
    for name, talk in talks(path):
        try:
            size = os.path.getsize(talk)
        except OSError:
            continue
        pos = state.subs.get(talk, 0)
        # A transcript that got shorter is another one under the same name.
        if pos > size:
            pos = 0
        if pos == size:
            continue
        try:
            f = open(talk, encoding="utf-8", errors="replace")
        except OSError:
            continue
        with f:
            f.seek(pos)
            for line in f:
                if not line.endswith("\n"):
                    break
                pos += len(line.encode("utf-8"))
                try:
                    record = json.loads(line)
                except ValueError:
                    continue
                if not isinstance(record, dict):
                    continue
                try:
                    _sub_record(state, record, line, name)
                except (AttributeError, TypeError, ValueError):
                    continue
        state.subs[talk] = pos


class Cache:
    """Parsed states of live sessions, keyed by transcript path."""

    def __init__(self):
        self._states = collections.OrderedDict()
        self._lock = threading.Lock()

    def _put(self, path, state):
        self._states[path] = state
        self._states.move_to_end(path)
        while len(self._states) > MAX_STATES:
            self._states.popitem(last=False)

    def _load(self, path, full=False, born=None):
        try:
            st = os.stat(path)
        except OSError:
            with self._lock:
                self._states.pop(path, None)
            return None
        with self._lock:
            try:
                state = (read(path, self._states.get(path), born=born, _stat=st)
                         if full else _advance_talk(self._states.get(path), path, st))
            except OSError:
                self._states.pop(path, None)
                return None
            self._put(path, state)
            return state

    def scan(self, path):
        """Returns the transcript context summary, advancing only over new bytes."""
        state = self._load(path)
        return state.summary() if state is not None else {}

    def state(self, path, born=None):
        return self._load(path, full=True, born=born)

    def of(self, path):
        """Returns the state for the panel, or None when there is no transcript."""
        state = self.state(path)
        return state.snapshot() if state else None

    def forget(self, keep):
        """Forgets the states of sessions that are gone."""
        with self._lock:
            for path in list(self._states):
                if path not in keep:
                    del self._states[path]


SHARED = Cache()
