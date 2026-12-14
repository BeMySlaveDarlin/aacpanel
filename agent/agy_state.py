"""Background work and native subagents of an agy (Gemini) conversation.

agy writes each step as one JSON line in transcript_full.jsonl:
  - run_command / schedule that outlive their wait return a GENERIC record
    starting with "Tool is running as a background task with task id: ..."
    and write command output to .system_generated/tasks/<task-N>.log;
  - completion, cancellation, timer ticks and heartbeats arrive later as
    SYSTEM_MESSAGE notifications from sender=<conv>/task-N, or via
    manage_task (status / kill / list);
  - invoke_subagent returns JSON with conversationId and logAbsoluteUri for a
    child conversation whose own transcript_full.jsonl carries its model,
    context fill and whether a turn is still running.
"""

import datetime as dt
import json
import os
import re
import stat
import threading
import urllib.parse

from chat import agy
from sesstate import ordered_agents
from sesstate.background import ACTIVE
from sesstate.feed import _live_first, _task_seen
from sesstate.limits import MAX_ITEMS, _short
from sesstate.subagents import _stamp
from sesstate.tasks import TASK_BASH
from sesstate.wake import TASK_CRON, TASK_WAKE, _pinned

AGY_TASK_ID_RE = re.compile(r"^task-\d+$")
TASK_TAIL = 24 * 1024

_BG_START_RE = re.compile(
    r"^Tool is running as a background task with task id:\s*(?:[0-9a-fA-F-]+/)?(task-\d+)\b"
)
_BG_DESC_RE = re.compile(r"^Task Description:\s*(.+)$", re.M)
_SHORT_TASK_RE = re.compile(r"(?:^|/)(task-\d+)$")
_TASK_STATUS_RE = re.compile(
    r"^Task:\s*(?:[0-9a-fA-F-]+/)?(task-\d+)\s*\nStatus:\s*(\S+)", re.M
)
_TASK_CANCELLED_RE = re.compile(r'^Task "(?:[^/"]+/)?(task-\d+)" cance(?:l|ll)ed\b')

_MSG_RE = re.compile(
    r"\[Message\]\s+timestamp=(\S+)\s+sender=(\S+)(?:\s+priority=\S+)?\s+content=(.*?)"
    r"(?=\n\[Message\]|\n</SYSTEM_MESSAGE>|\Z)",
    re.S,
)
_TASK_DONE_MSG_RE = re.compile(
    r'^Task id "[^"]+" (?:finished|was cance(?:l|ll)ed|failed)\b'
)
_SUB_IDLE_RE = re.compile(
    r"^Subagent\s+([0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12})\s+has gone idle\."
)
_SUB_CANCEL_RE = re.compile(
    r'^Subagent\s+"([0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12})"\s+has been explicitly cance(?:l|ll)ed\b'
)
_ALL_STOPPED = "All your subagents and background tasks have been stopped"

_STEP_STATUS = {
    "pending": "pending",
    "in_progress": "active",
    "done": "done",
    "skipped": "dropped",
    "failed": "dropped",
}

_SUB_CONTEXT_CACHE = {}
_SUB_CONTEXT_LOCK = threading.Lock()
MAX_SUB_CONTEXTS = 512


def _epoch(stamp):
    if not isinstance(stamp, str) or not stamp:
        return None
    try:
        return dt.datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp()
    except ValueError:
        return None


def _utc_iso(stamp):
    """Normalizes an ISO timestamp (possibly with a local offset) to canonical UTC."""
    ts = _epoch(stamp)
    if ts is None:
        return stamp if isinstance(stamp, str) else ""
    return dt.datetime.fromtimestamp(ts, dt.timezone.utc).isoformat().replace("+00:00", "Z")


def _short_task_id(raw):
    if not isinstance(raw, str) or not raw:
        return ""
    found = _SHORT_TASK_RE.search(raw.strip())
    return found.group(1) if found else ""


def _due_after(at, seconds):
    ts = _epoch(at)
    if ts is None or isinstance(seconds, bool) or not isinstance(seconds, (int, float)) or seconds <= 0:
        return ""
    return _stamp(ts + float(seconds))


def _sub_transcript_path(parent_path, sub_id, log_uri):
    """Resolves a native subagent's transcript_full.jsonl beside its log URI or parent home."""
    if isinstance(log_uri, str) and log_uri.strip():
        text = log_uri.strip()
        raw = ""
        if text.startswith("file://"):
            parsed = urllib.parse.urlparse(text)
            if parsed.scheme == "file" and parsed.path:
                raw = urllib.parse.unquote(parsed.path)
        elif os.path.isabs(text):
            raw = text
        if raw:
            cand = os.path.join(os.path.dirname(raw), agy.TRANSCRIPT)
            if agy.session_id(cand) == sub_id:
                return cand
    home = agy.home_of(parent_path)
    if home:
        return agy.transcript_of(home, sub_id)
    return ""


def _sub_context(path):
    """Reads a subagent's transcript context cached by (size, mtime)."""
    if not path:
        return None
    try:
        st = os.stat(path)
    except OSError:
        return None
    key = (st.st_size, st.st_mtime_ns)
    with _SUB_CONTEXT_LOCK:
        hit = _SUB_CONTEXT_CACHE.get(path)
        if hit and hit[0] == key:
            return hit[1]
    found = agy.context(path)
    with _SUB_CONTEXT_LOCK:
        if len(_SUB_CONTEXT_CACHE) >= MAX_SUB_CONTEXTS:
            _SUB_CONTEXT_CACHE.clear()
        _SUB_CONTEXT_CACHE[path] = (key, found)
    return found


def _prune_done_tasks(tasks, task_seen=None):
    """Drops the oldest finished tasks once the dict grows past MAX_ITEMS."""
    if len(tasks) <= MAX_ITEMS:
        return
    done = [tid for tid, t in tasks.items() if t.get("done")]
    done.sort(key=lambda tid: _task_seen(tasks[tid]))
    for tid in done[:len(tasks) - MAX_ITEMS]:
        tasks.pop(tid, None)
        if task_seen is not None:
            task_seen.pop(tid, None)


class AgyState:
    """Incremental background-work and subagent state of one agy transcript."""

    def __init__(self, path=""):
        self.path = path
        self.tasks = {}
        self.task_seen = {}
        self.agents = {}
        self.sub_meta = {}
        self.checklist = None
        self.pending = []
        self.replied = False
        self.pos = 0

    def _copy_raw(self):
        checklist = None
        if self.checklist is not None:
            checklist = {
                "items": [dict(item) for item in self.checklist["items"]],
                "at": self.checklist["at"],
            }
        return (
            [dict(raw) for raw in self.tasks.values()],
            [(sub_id, dict(raw), dict(self.sub_meta.get(sub_id) or {}))
             for sub_id, raw in self.agents.items()],
            checklist,
            self.replied,
            dict(self.task_seen),
        )

    def snapshot(self, born=None, bg_clear=None):
        """Returns {tasks, agents, replied, checklist?} ordered live-first and newest-first.

        Enriches native subagents from their own transcripts, closes open
        in-process work started before born (the live agy process birth time),
        and closes open bash tasks when the holder reports zero non-MCP child
        processes at bg_clear.
        """
        raw_tasks, raw_agents, checklist, replied, task_seen = self._copy_raw()
        return _materialize(raw_tasks, raw_agents, checklist=checklist, born=born, replied=replied,
                            bg_clear=bg_clear, task_seen=task_seen)


def _materialize(raw_tasks, raw_agents, checklist=None, born=None, replied=False, bg_clear=None, task_seen=None):
    since = _stamp(born) if born else ""
    clear_ts = None
    clear_at = ""
    if isinstance(bg_clear, str) and bg_clear:
        clear_ts = _epoch(bg_clear)
        if clear_ts is not None:
            clear_at = _utc_iso(bg_clear)
    elif isinstance(bg_clear, (int, float)) and not isinstance(bg_clear, bool) and bg_clear > 0:
        clear_ts = float(bg_clear)
        clear_at = _stamp(clear_ts)
    seen_map = task_seen or {}

    tasks = []
    for task in raw_tasks:
        if born and not task.get("done"):
            ts = _epoch(task.get("at") or "")
            if ts is not None and ts < born:
                if task.get("kind") != TASK_BASH:
                    continue
                task["done"] = True
                task["doneAt"] = since
        if clear_ts is not None and not task.get("done") and task.get("kind") == TASK_BASH:
            latest = max(
                (t for t in (_epoch(task.get("at") or ""), seen_map.get(task.get("id")), _epoch(task.get("event") or ""))
                 if t is not None),
                default=None,
            )
            if latest is None or latest <= clear_ts:
                task["done"] = True
                task["doneAt"] = clear_at
        tasks.append(task)
    tasks = _live_first(tasks, lambda t: not t.get("done"), _task_seen)

    agents = []
    for sub_id, agent, meta in raw_agents:
        sub_path = meta.get("transcript") or ""
        if sub_path and not os.path.isfile(sub_path):
            sub_path = agy.transcript_path(sub_id)
        elif not sub_path:
            sub_path = agy.transcript_path(sub_id)
        sub_ctx = _sub_context(sub_path) if sub_path else None
        if sub_ctx:
            if sub_ctx.get("model"):
                agent["model"] = sub_ctx["model"]
            if sub_ctx.get("tokens"):
                agent["tokens"] = sub_ctx["tokens"]
                agent["limit"] = sub_ctx["limit"]
                agent["limitKnown"] = bool(sub_ctx.get("limitKnown"))
            sub_at = _utc_iso(sub_ctx.get("at") or "")
            if sub_at:
                agent["last"] = sub_at
            # agy does not always append a "has gone idle" system notice
            # when a subagent finishes; its own transcript settles it once
            # it has answered after the latest wake and is no longer mid-turn.
            if agent["status"] in (ACTIVE, "reported") and sub_at and not sub_ctx.get("busy"):
                woken = meta.get("woken") or agent.get("at") or ""
                woken_ts = _epoch(woken)
                sub_ts = _epoch(sub_at)
                if woken_ts is None or (sub_ts is not None and sub_ts >= woken_ts):
                    agent["status"] = "completed"
                    agent["doneAt"] = sub_at
        if born and agent["status"] == ACTIVE:
            latest = max(
                (t for t in (_epoch(agent.get("at")), _epoch(meta.get("woken")), _epoch(agent.get("last")))
                 if t is not None),
                default=None,
            )
            if latest is not None and latest < born:
                agent["status"] = "killed"
                agent["doneAt"] = since
        agents.append(agent)
    agents = ordered_agents(agents)
    out = {
        "tasks": tasks[:MAX_ITEMS],
        "agents": agents[:MAX_ITEMS],
        "replied": bool(replied),
    }
    if checklist:
        out["checklist"] = checklist
    return out


def _finish_task(state, task_id, at):
    task = state.tasks.get(task_id)
    if task is None:
        return
    if task.get("kind") != TASK_BASH:
        state.tasks.pop(task_id, None)
        return
    if not task.get("done"):
        task["done"] = True
        task["doneAt"] = at or task.get("doneAt") or ""
        _prune_done_tasks(state.tasks, state.task_seen)


def _stop_all_open(state, at):
    for tid in list(state.tasks):
        if not state.tasks[tid].get("done"):
            _finish_task(state, tid, at)
    for agent in state.agents.values():
        if agent.get("status") == ACTIVE:
            agent["status"] = "stopped"
            agent["doneAt"] = at


_JSON_DECODER = json.JSONDecoder()


def _parse_json_tail(text, open_char):
    idx = text.find(open_char)
    if idx < 0:
        return None
    try:
        # raw_decode tolerates trailing status lines after the JSON payload
        # (for example the polling reminder agy appends to invoke_subagent).
        val, _ = _JSON_DECODER.raw_decode(text, idx)
        return val
    except ValueError:
        return None


def _handle_planner(state, record, at):
    state.pending = []
    if record.get("status") in ("CANCELED", "ERROR"):
        return
    calls = record.get("tool_calls")
    if not isinstance(calls, list):
        return
    for tc in calls:
        if not isinstance(tc, dict):
            continue
        name = tc.get("name") or ""
        args = tc.get("args") if isinstance(tc.get("args"), dict) else {}
        explicit = tc.get("id") or tc.get("tool_call_id") or ""
        state.pending.append({
            "name": name,
            "args": args,
            "id": explicit if isinstance(explicit, str) else "",
            "at": at,
        })


def _pop_pending(state, record):
    if not state.pending:
        return None
    explicit = record.get("tool_call_id") or record.get("call_id") or ""
    if isinstance(explicit, str) and explicit:
        for i, item in enumerate(state.pending):
            if item.get("id") == explicit:
                return state.pending.pop(i)
    return state.pending.pop(0)


def _update_checklist(state, args, at):
    """Updates state.checklist from one succeeded update_steps call, preserving step since times."""
    steps = agy.parse_steps(args)
    if steps is None:
        return
    if not steps:
        state.checklist = None
        return
    prev_since = {
        (item["text"], item["status"]): item.get("since", "")
        for item in (state.checklist or {}).get("items", [])
    }
    items = []
    for raw in steps:
        if not isinstance(raw, dict):
            continue
        title = raw.get("title")
        text = " ".join(title.split()) if isinstance(title, str) else ""
        status = _STEP_STATUS.get(raw.get("status"))
        if not text or not status:
            continue
        item = {"text": text, "status": status}
        if status in ("active", "done"):
            since = prev_since.get((text, status)) or at
            if since:
                item["since"] = since
        items.append(item)
    state.checklist = {"items": items, "at": at} if items else None


def _handle_generic(state, record, at):
    entry = _pop_pending(state, record)
    if entry is None:
        return
    if record.get("status") in ("ERROR", "INVALID", "CANCELED") or record.get("error"):
        return
    body, completed = agy.strip_result_headers(record.get("content") or "")
    done_at = _utc_iso(completed) if completed else at
    name = entry["name"]
    args = entry["args"]

    if name == "update_steps":
        _update_checklist(state, args, done_at or entry["at"] or at)
        return

    if name in ("run_command", "schedule"):
        # Anchor at body start so a completed command printing another
        # transcript's text cannot register a phantom background task.
        found = _BG_START_RE.match(body)
        if not found:
            return
        tid = found.group(1)
        desc_m = _BG_DESC_RE.search(body)
        desc = desc_m.group(1).strip() if desc_m else ""
        started_at = entry["at"] or at
        if name == "run_command":
            cmd = args.get("CommandLine") or args.get("command") or desc or args.get("toolSummary") or tid
            state.tasks[tid] = {
                "id": tid, "text": _short(cmd), "at": started_at,
                "kind": TASK_BASH, "done": False,
            }
            seen_ts = max(
                (t for t in (_epoch(started_at), _epoch(at)) if t is not None),
                default=None,
            )
            if seen_ts is not None:
                state.task_seen[tid] = seen_ts
        else:
            cron = str(args.get("CronExpression") or "").strip()
            prompt = args.get("Prompt") or desc
            if cron:
                repeats = args.get("MaxIterations") != 1
                state.tasks[tid] = {
                    "id": tid, "text": _short(prompt or cron), "at": started_at,
                    "kind": TASK_CRON, "schedule": _short(cron), "repeats": repeats,
                    "due": "" if repeats else _pinned(cron, started_at), "done": False,
                }
            else:
                state.tasks[tid] = {
                    "id": tid, "text": _short(prompt or "wake-up"), "at": started_at,
                    "kind": TASK_WAKE, "due": _due_after(started_at, args.get("DurationSeconds")),
                    "done": False,
                }
        _prune_done_tasks(state.tasks, state.task_seen)
        return

    if name in ("manage_task", "command_status"):
        action = str(args.get("Action") or "").lower()
        if action == "kill":
            tid = _short_task_id(args.get("TaskId") or "")
            if not tid:
                m = _TASK_CANCELLED_RE.match(body)
                tid = m.group(1) if m else ""
            if tid:
                _finish_task(state, tid, done_at)
            return
        if action == "list":
            if body.startswith("No background tasks are currently running"):
                for tid in list(state.tasks):
                    if not state.tasks[tid].get("done"):
                        _finish_task(state, tid, done_at)
                return
            listed = _parse_json_tail(body, "[")
            if isinstance(listed, list):
                alive = {_short_task_id(item.get("taskId") or "") for item in listed if isinstance(item, dict)}
                alive.discard("")
                for tid in list(state.tasks):
                    if not state.tasks[tid].get("done") and tid not in alive:
                        _finish_task(state, tid, done_at)
            return
        m = _TASK_STATUS_RE.search(body)
        if m:
            tid, status = m.group(1), m.group(2).upper()
            if status != "RUNNING":
                _finish_task(state, tid, done_at)
            elif tid in state.tasks and not state.tasks[tid].get("done"):
                state.tasks[tid]["event"] = done_at
        return

    if name == "invoke_subagent":
        if not body.startswith("Created the following subagent:"):
            return
        data = _parse_json_tail(body, "{")
        if not isinstance(data, dict):
            return
        sub_id = data.get("conversationId")
        if not isinstance(sub_id, str) or not agy.UUID_RE.match(sub_id):
            return
        role = _short(args.get("Role"))
        typename = _short(args.get("TypeName"))
        prompt = _short(args.get("Prompt"))
        label = role or typename or "subagent"
        text = typename if (role and typename and typename != role) else ("" if role else prompt)
        started_at = entry["at"] or at
        row = {
            "agent": agy.AGENT, "kind": "subagent", "id": sub_id, "name": label,
            "status": ACTIVE, "at": started_at, "reportedAt": "",
        }
        if text:
            row["text"] = text
        state.agents[sub_id] = row
        state.sub_meta[sub_id] = {
            "transcript": _sub_transcript_path(state.path, sub_id, data.get("logAbsoluteUri")),
            "woken": started_at,
        }
        return

    if name == "send_message":
        recipient = args.get("Recipient")
        if isinstance(recipient, str) and recipient in state.agents:
            agent = state.agents[recipient]
            agent["status"] = ACTIVE
            agent.pop("doneAt", None)
            meta = state.sub_meta.setdefault(recipient, {})
            meta["woken"] = done_at or at
        return

    if name == "manage_subagents":
        action = str(args.get("Action") or "").lower()
        if action == "kill_all":
            for agent in state.agents.values():
                if agent.get("status") in (ACTIVE, "reported"):
                    agent["status"] = "stopped"
                    agent["doneAt"] = done_at
            return
        if action == "kill":
            cids = args.get("ConversationIds") if isinstance(args.get("ConversationIds"), list) else []
            for cid in cids:
                if isinstance(cid, str) and cid in state.agents:
                    if state.agents[cid].get("status") in (ACTIVE, "reported"):
                        state.agents[cid]["status"] = "stopped"
                        state.agents[cid]["doneAt"] = done_at
            return
        if action == "list":
            if body.startswith("You have 0 active subagent"):
                for agent in state.agents.values():
                    if agent.get("status") == ACTIVE:
                        agent["status"] = "completed"
                        agent["doneAt"] = done_at
                return
            listed = _parse_json_tail(body, "[")
            if isinstance(listed, list):
                states = {
                    item.get("conversationId"): str(item.get("state") or "").lower()
                    for item in listed if isinstance(item, dict) and isinstance(item.get("conversationId"), str)
                }
                for cid, agent in state.agents.items():
                    st = states.get(cid)
                    if st == "running":
                        agent["status"] = ACTIVE
                    elif st == "idle" and agent.get("status") == ACTIVE:
                        agent["status"] = "completed"
                        agent["doneAt"] = done_at
                    elif st is None and agent.get("status") == ACTIVE:
                        agent["status"] = "completed"
                        agent["doneAt"] = done_at


def _handle_system(state, record, at):
    content = record.get("content")
    if not isinstance(content, str) or not content:
        return
    for m in _MSG_RE.finditer(content):
        msg_ts = _utc_iso(m.group(1)) or at
        sender = m.group(2).strip()
        body = m.group(3).strip()

        if sender == "system":
            if _ALL_STOPPED in body:
                _stop_all_open(state, msg_ts)
                continue
            idle = _SUB_IDLE_RE.match(body)
            if idle:
                agent = state.agents.get(idle.group(1))
                if agent is not None and agent.get("status") in (ACTIVE, "reported"):
                    agent["status"] = "completed"
                    agent["doneAt"] = msg_ts
                continue
            cancel = _SUB_CANCEL_RE.match(body)
            if cancel:
                agent = state.agents.get(cancel.group(1))
                if agent is not None:
                    agent["status"] = "stopped"
                    agent["doneAt"] = msg_ts
                continue
            continue

        tid = _short_task_id(sender)
        if tid:
            task = state.tasks.get(tid)
            if _TASK_DONE_MSG_RE.match(body):
                _finish_task(state, tid, msg_ts)
            elif body.startswith("Background command is still running"):
                if task is not None and not task.get("done"):
                    task["event"] = msg_ts
            elif task is not None and task.get("kind") == TASK_WAKE:
                state.tasks.pop(tid, None)
            elif task is not None and task.get("kind") == TASK_CRON:
                task["event"] = msg_ts
                if not task.get("repeats"):
                    state.tasks.pop(tid, None)
            continue

        if agy.UUID_RE.match(sender) and sender in state.agents:
            agent = state.agents[sender]
            agent["reportedAt"] = msg_ts
            if agent.get("status") == ACTIVE:
                agent["status"] = "reported"


def _is_final_reply(record):
    """Reports whether a PLANNER_RESPONSE ended with no tool calls left to run."""
    if record.get("status") not in (None, "", "DONE"):
        return False
    calls = record.get("tool_calls")
    return not (isinstance(calls, list) and len(calls) > 0)


def _feed_record(state, record):
    kind = record.get("type")
    at = _utc_iso(record.get("created_at") or "")
    # Any step after a reply without tool calls means agy woke the model again
    # or started a new turn; only a fresh final reply sets replied back to True.
    state.replied = False
    if kind in ("USER_INPUT", "CHECKPOINT"):
        state.pending = []
    elif kind == "PLANNER_RESPONSE":
        _handle_planner(state, record, at)
        state.replied = _is_final_reply(record)
    elif kind == "GENERIC":
        _handle_generic(state, record, at)
    elif kind == "SYSTEM_MESSAGE":
        _handle_system(state, record, at)


def read(path, state=None, size=None):
    """Reads an agy transcript forward from its last byte offset into an AgyState."""
    if size is None:
        size = os.path.getsize(path)
    if state is None or state.pos > size:
        state = AgyState(path)
    if state.pos < size:
        with open(path, encoding="utf-8", errors="replace") as f:
            f.seek(state.pos)
            for line in f:
                if not line.endswith("\n"):
                    break
                state.pos += len(line.encode("utf-8"))
                try:
                    record = json.loads(line)
                except ValueError:
                    continue
                if isinstance(record, dict):
                    _feed_record(state, record)
    return state


def task_output(path, task_id):
    """Returns the tail of an agy background task log confined to its conversation directory."""
    if not agy.is_transcript(path) or not AGY_TASK_ID_RE.match(task_id or ""):
        return None
    conv_dir = agy.reader(path).get(agy.CONV_DIR, "")
    if not conv_dir:
        return None
    tasks_dir = os.path.realpath(os.path.join(conv_dir, ".system_generated", "tasks"))
    log_path = os.path.realpath(os.path.join(tasks_dir, f"{task_id}.log"))
    if not log_path.startswith(tasks_dir + os.sep):
        return None
    try:
        st = os.stat(log_path)
    except OSError:
        return None
    if not stat.S_ISREG(st.st_mode):
        return None
    size = st.st_size
    with open(log_path, "rb") as f:
        if size > TASK_TAIL:
            f.seek(size - TASK_TAIL)
        data = f.read()
    return {"text": data.decode("utf-8", "replace"), "cut": size > TASK_TAIL, "size": size}


class Cache:
    """Parsed agy states keyed by transcript path."""

    def __init__(self):
        self._states = {}
        self._lock = threading.Lock()

    def of(self, path, born=None, bg_clear=None):
        """Returns {tasks, agents} for an agy transcript, or None when unreadable."""
        try:
            size = os.path.getsize(path)
        except OSError:
            return None
        with self._lock:
            state = read(path, self._states.get(path), size)
            if path not in self._states and len(self._states) >= MAX_SUB_CONTEXTS:
                self._states.clear()
            self._states[path] = state
            raw_tasks, raw_agents, checklist, replied, task_seen = state._copy_raw()
        return _materialize(raw_tasks, raw_agents, checklist=checklist, born=born, replied=replied,
                            bg_clear=bg_clear, task_seen=task_seen)

    def has_subagent(self, path, sub_id):
        """Reports whether an agy transcript proves it spawned sub_id via invoke_subagent."""
        if not agy.is_transcript(path) or not agy.UUID_RE.match(sub_id or ""):
            return False
        try:
            size = os.path.getsize(path)
        except OSError:
            return False
        with self._lock:
            state = read(path, self._states.get(path), size)
            if path not in self._states and len(self._states) >= MAX_SUB_CONTEXTS:
                self._states.clear()
            self._states[path] = state
            return sub_id in state.agents


SHARED = Cache()
