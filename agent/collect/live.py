"""Live sessions: where their files are, what they are busy with and what goes into the snapshot."""
import os
import socket

import archive
import asked
import checklists
import contours
import ctx
import held
import notes
import observers
import opened
import projects
import roles
import pins

import agent
from chat.tools import tool_label
from sesstate import calls
from sesstate.limits import work_names
from sesstate.wake import ALARMS
from . import resources


def home_session_name():
    """Returns the name the host gives its main session, as the executor reads it."""
    return (os.environ.get("AACP_HOME_SESSION") or socket.gethostname() or "aacpanel").lower()


def main_of_home(sessions, main):
    """Leaves the mark of the host's main session on one session of the home directory.

    A session living in the home directory is the host's main one, which the
    panel never closes. Where several live there, it is the one under the name
    the host gives its main session, and the others close as any session does;
    with none under that name they all keep the mark, as a lone one does.
    """
    homes = [s for s in sessions if s.get("home")]
    if len(homes) < 2:
        return

    def is_main(s):
        if (s.get("session") or "").lower() == main:
            return True
        return s.get("agent") == "codex" and (s.get("title") or "").lower() == main

    if not any(is_main(s) for s in homes):
        return
    for s in homes:
        s["home"] = is_main(s)


def claude_config_dirs():
    """Returns the config directories of every contour, the personal one first."""
    return contours.config_dirs()


def sessions_dirs():
    """Returns the live session directories of every contour, the personal one first."""
    return contours.dirs("sessions", agent.CLAUDE_SESSIONS)


def sessions_sources():
    """Returns triples of contour name, config directory and its live session directory, the personal one first."""
    if agent.CLAUDE_SESSIONS:
        return [("", "", agent.CLAUDE_SESSIONS)]
    return contours.walked("sessions")


def session_files():
    """Returns the parsed <pid>.json of every contour as (contour, config directory, content).

    For a live claude session kept on the stream, the holder's current
    sessionId overrides the file's sessionId so profiles, places, checklists,
    roles, pins, accounts, opened keys and resource readings follow /clear
    even when claude does not rewrite sessions/<pid>.json.
    """
    sources = tuple(sessions_sources())
    cache = ctx.pass_cache()
    key = ("session_files", sources)
    if cache is not None and key in cache:
        return cache[key]
    holders = held.claude_by_pid()
    out = []
    for profile, config_dir, root in sources:
        for _, data in archive.live_entries(root):
            if _alive(data) and data.get("kind") != "bg":
                hold = holders.get(data.get("pid"))
                if hold is not None and isinstance(hold.get("sessionId"), str) and hold["sessionId"]:
                    data = {**data, "sessionId": hold["sessionId"]}
            own = ctx.own_config(data, config_dir, root)
            if own != config_dir:
                out.append((contours.contour_of(own), own, data))
            else:
                out.append((profile, config_dir, data))
    if cache is not None:
        cache[key] = out
    return out


def session_profiles():
    """Maps a sessionId to the contour of the conversation: its name and config directory.

    A session started at the old place of a home is said by the home of its
    account, which the service reads the account off; its place stays the
    old one, the one its own server keeps its checklist under.
    """
    out = {}
    for profile, config_dir, data in session_files():
        sid = data.get("sessionId")
        if sid and profile:
            out[sid] = (profile, contours.account_home(config_dir))
    return out


def session_births():
    """Maps a sessionId to when the process of the session was born, in epoch seconds."""
    out = {}
    for data in live_session_files():
        sid = data.get("sessionId")
        born = ctx.started_at(data["pid"]) if sid else None
        if born:
            out[sid] = born
    return out


def _alive(data):
    """Says whether the process a session file names is really the one alive."""
    pid = data.get("pid")
    if not pid:
        return False
    start = ctx.proc_start(pid)
    if start is None or (data.get("procStart") and str(data["procStart"]) != start):
        return False
    return data.get("kind") in (None, "", "interactive", "bg")


def live_session_files():
    """Returns the parsed files of the sessions whose process is really alive."""
    return [data for _, _, data in session_files() if _alive(data)]


def session_name(data):
    """Returns the name of a live session, or None for one started without a name.

    It is the name claude keeps in the file of the session, or else the one its
    process was started with, in either form claude takes.
    """
    name = data.get("name")
    if isinstance(name, str) and name:
        return name
    args = ctx.proc_args(data.get("pid"))
    for i, arg in enumerate(args):
        for flag in ("-n", "--name"):
            if arg == flag and i + 1 < len(args):
                return args[i + 1] or None
            if arg.startswith(flag + "="):
                return arg[len(flag) + 1:] or None
    return None


def live_session_places():
    """Maps the sessionId of a live session to its place and its name.

    The place is the config directory of its account and its directory. The
    checklist of a session is kept by its account, the repository of its
    directory and its name, and the executor finds them in this same file: the
    directory the file lies under, the directory it names and the name of the
    session.
    """
    out = {}
    for _, config_dir, data in session_files():
        sid, cwd = data.get("sessionId"), data.get("cwd")
        if not sid or not isinstance(cwd, str) or not cwd or not _alive(data):
            continue
        config_dir = config_dir or os.path.dirname((agent.CLAUDE_SESSIONS or "").rstrip("/"))
        out[sid] = (config_dir, cwd, session_name(data))
    return out


def live_session_waits():
    """Maps a session name to what it is waiting for, when it waits."""
    out, dropped = {}, set()
    for data in live_session_files():
        label = data.get("name")
        if data.get("kind") == "bg" or not label or data.get("status") != "waiting":
            continue
        reason = data.get("waitingFor")
        if not isinstance(reason, str) or not reason.strip():
            continue
        reason = reason.strip()
        if label in out and out[label] != reason:
            dropped.add(label)
        out[label] = reason
    for label in dropped:
        out.pop(label, None)
    return out


def live_session_status():
    """Maps a session name to what it is busy with: busy, idle or waiting."""
    return _by_name(lambda data: data.get("status") or None)


def live_session_status_at():
    """Maps a session name to when its status became what it is, in epoch milliseconds."""
    def stamp(data):
        value = data.get("statusUpdatedAt")
        if isinstance(value, bool) or not isinstance(value, (int, float)) or value <= 0:
            return None
        return int(value)
    return _by_name(stamp)


# The address of a session on claude.ai while its Remote Control is up: claude
# keeps the id of the bridge in the file of the session and takes it out when
# the bridge goes.
REMOTE_URL = "https://claude.ai/code/"


def live_session_remote():
    """Maps a session name to its address on claude.ai while Remote Control is on."""
    def address(data):
        bridge = data.get("bridgeSessionId")
        if not isinstance(bridge, str) or not bridge.strip():
            return None
        return REMOTE_URL + bridge.strip()
    return _by_name(address)


def live_session_version():
    """Maps a session name to the version of claude it runs."""
    def version(data):
        said = data.get("version")
        return said.strip() if isinstance(said, str) and said.strip() else None
    return _by_name(version)


def _by_name(value_of):
    out, dropped = {}, set()
    for data in live_session_files():
        if data.get("kind") == "bg":
            continue
        label, value = data.get("name"), value_of(data)
        if not label or value is None:
            continue
        if label in out and out[label] != value:
            dropped.add(label)
        out[label] = value
    for label in dropped:
        out.pop(label, None)
    return out


# What a session asked the panel to wake it with, by the names the row counts it under.
HELD = ("observers", "alarms")


# Both counts are of what is still going on. A shell that is over stays in the
# state so its output can be read, an agent that has reported may never be
# heard from again, and one sent to the background keeps its place once it is
# over; the card of a session says what it is doing now, not what it did.
def work_of(busy, held=None):
    """Returns how much of the session's work is still going on.

    An alarm the session set itself — a wake-up or a job of its cron — stands
    among its tasks, the way the panel lists it; the count of them rides along
    as wakes, since an alarm runs nothing and a restart of the session must not
    wait for it. A workflow that runs is work of its own, whether or not an
    agent of it is counted yet. What the session asked the panel to wake it
    with — held, the observers whose command still runs and the alarms ahead —
    is counted apart from the tasks, under its own names: the card counts it
    among the background work, and a restart does not wait for it, since it
    ends with the restart and an observer waits as long as its command does.
    """
    live = [t for t in busy["tasks"] if not t.get("done")]
    running_tasks = [t for t in live if t.get("kind") not in ALARMS]
    active_agents = [a for a in busy["agents"] if a.get("status") == "active"]
    running_flows = [f for f in busy.get("workflows") or [] if f.get("status") == "running"]
    work = {
        "tasks": len(live),
        "agents": len(active_agents),
    }
    wakes = sum(1 for t in live if t.get("kind") in ALARMS)
    if wakes:
        work["wakes"] = wakes
    if running_flows:
        work["workflows"] = len(running_flows)
    for key in HELD:
        if (held or {}).get(key):
            work[key] = held[key]
    names = work_names(running_tasks, active_agents, running_flows, (held or {}).get("observerNames") or ())
    if names:
        work["names"] = names
    return work


def permission_of(s, hold, state):
    """Returns the tool a waiting session asks a permission for and what the call runs, or None.

    On the stream the holder names the call; in the console claude says only
    that a dialog is open, and the call is the session's newest one still
    without a result. The call is found in the transcript, so a session with
    none read yet names the tool alone.
    """
    use = ""
    if hold:
        asked = held.permission_of(hold)
        if not asked:
            return None
        tool, use = asked
        call = calls.asking(state, tool, use) if state else None
    elif s.get("waitingFor") == "dialog open" and state:
        call = calls.dialog(state)
        if not call:
            return None
        tool = call["tool"]
    else:
        return None
    out = {"tool": tool_label(tool), "head": call["head"] if call else ""}
    if use:
        out["use"] = use
    return out


def sessions():
    """Returns the live sessions for the snapshot."""
    with held.snapshot(), ctx.snapshot():
        return _collect_sessions()


def _collect_sessions():
    ctx.begin_pass()
    try:
        data = ctx.sessions()
    except Exception as e:  # noqa: BLE001
        return {"sessions": [], "notes": [f"the session count did not run: {e}"]}
    home_slug = os.path.expanduser("~").replace("/", "-")
    profiles = session_profiles()
    births = session_births()
    waits = live_session_waits()
    statuses = live_session_status()
    stamps = live_session_status_at()
    remotes = live_session_remote()
    versions = live_session_version()
    places = live_session_places()
    live_files = live_session_files()
    opened_keys, accounts = {}, {}
    for live in live_files:
        sid = live.get("sessionId")
        if not sid:
            continue
        pid = live["pid"]
        start = ctx.proc_start(pid)
        opened_keys[sid] = f"process-{pid}-{start}"
        account = contours.claude_account(pid, start)
        if account:
            accounts[sid] = account
    held_agy = held.agy_sessions()
    agy_res_files = [{"sessionId": d["sessionId"], "pid": d["pid"]}
                     for d in held_agy
                     if isinstance(d.get("pid"), int) and not isinstance(d.get("pid"), bool) and d["pid"] > 0]
    for proc in ctx.agy_tmux_processes():
        if proc.get("sessionId") and proc.get("pid", 0) > 0:
            agy_res_files.append({"sessionId": proc["sessionId"], "pid": proc["pid"]})
    readings = resources.of_sessions(live_files + agy_res_files)
    held_by = observers.held_by_conversation()
    seen_transcripts = set()
    # The questions the holders still wait on, by session: the book keeps them
    # however old they are.
    holding = {}
    for s in data.get("sessions", []):
        # A run of codex exec the session started is one of its agents: the
        # card counts it among the agents at work.
        runs = s.pop("codexRuns", None)
        transcript = s.get("transcript") or ""
        s["home"] = f"/projects/{home_slug}/" in transcript
        sid = s.get("sessionId") or ""
        if sid in opened_keys:
            s["openedKey"] = opened_keys[sid]
        if sid in readings and s.get("agent") != "codex":
            s["res"] = readings[sid]
        if sid in accounts and s.get("agent") != "codex":
            s["account"] = accounts[sid]
        if sid:
            found = profiles.get(sid)
            if found:
                s["profile"], config_dir = found
                if config_dir:
                    s["configDir"] = config_dir
        # The checklist is the session's: a session started again under its
        # name shows the one it left at once, under a conversation of its own
        # and in any checkout of its repository, and another session of the
        # repository shows its own or none.
        place = places.get(sid) if sid else None
        checklist = checklists.of(*place, sid=sid) if place else None
        if checklist:
            s["checklist"] = checklist
        # The role is the session's too, kept by its repository and its name:
        # left out of the row when it has none.
        role = roles.of(*place) if place else None
        if role:
            s["role"] = role
        pinned = pins.of(*place) if place else None
        if pinned:
            s["pinnedAt"] = pinned
        wait = waits.get(s.get("session") or "")
        if wait:
            s["waitingFor"] = wait
        remote = remotes.get(s.get("session") or "")
        if remote:
            s["remote"] = remote
        version = versions.get(s.get("session") or "")
        if version:
            s["version"] = version
        status = statuses.get(s.get("session") or "")
        if status and s.get("transport") != "bg":
            s["status"] = status
            stamp = stamps.get(s.get("session") or "")
            if stamp:
                s["statusUpdatedAt"] = stamp
        hold = held.summary(sid) if sid else None
        if hold and held.asked_uses(hold):
            holding[sid] = held.asked_uses(hold)
        if hold:
            # On the stream the holder alone knows a person is waited for: a
            # request sits with it until the answer goes through it. claude
            # writes waiting to its own file too and can leave it there after
            # the answer went through the holder, so a waiting the holder
            # holds no request for is dropped, with the moment it names: the
            # session is busy while the holder's turn runs and idle otherwise.
            s["transport"] = "stream"
            proto = hold.get("protocol")
            s["holderProtocol"] = proto if isinstance(proto, int) and not isinstance(proto, bool) and proto > 0 else 0
            if isinstance(hold.get("switchedFrom"), str) and hold["switchedFrom"]:
                s["switchedFrom"] = hold["switchedFrom"]
            if isinstance(hold.get("switchedAt"), str) and hold["switchedAt"]:
                s["switchedAt"] = hold["switchedAt"]
            wait = held.waiting_for(hold)
            if wait:
                s["status"] = "waiting"
                s["waitingFor"] = wait
            else:
                s.pop("waitingFor", None)
                if s.get("status") == "waiting":
                    s["status"] = "busy" if hold.get("busy") is True else "idle"
                    s.pop("statusUpdatedAt", None)
            # claude keeps a session busy while an agent it sent off works,
            # long after its own turn ended. The holder knows the turn by the
            # protocol: from the word that starts it to the result claude
            # writes at its end, however it ended — an answer, an error or
            # a stop.
            if s.get("status") == "busy" and hold.get("busy") is False:
                s["turnOver"] = True
            if isinstance(hold.get("mode"), str) and hold["mode"]:
                s["mode"] = hold["mode"]
            # The transcript names the model with the first answer, and the
            # holder with the handshake: a session that has not answered yet
            # still has one.
            if not s.get("model") and isinstance(hold.get("model"), str) and hold["model"]:
                s["model"] = hold["model"]
            # An effort picked on the stream is known to the holder at once; the
            # transcript of a claude -p does not carry it.
            if isinstance(hold.get("effort"), str) and hold["effort"]:
                s["effort"] = hold["effort"]
            # A compaction is reported by claude on the stream alone: the
            # transcript learns of it only once it is over.
            if isinstance(hold.get("compacting"), str) and hold["compacting"]:
                s["compacting"] = hold["compacting"]
            # Messages the session has not taken yet are lost with a move to
            # the console, so the switch waits for them: the screen says so
            # before a press rather than after it.
            queued = hold.get("queue")
            if isinstance(queued, int) and not isinstance(queued, bool) and queued > 0:
                s["queued"] = queued
        state = None
        if transcript:
            seen_transcripts.add(transcript)
            state = agent.SESSION_STATE.state(transcript, born=births.get(sid))
            busy = state.snapshot() if state else None
            if busy and busy.get("limitHit"):
                s["limitHit"] = busy["limitHit"]
            if state and sid:
                asked.BOOK.answered(sid, set(state.answered), state.ended, state.prompted, state.heard)
            ask = asked.BOOK.of(sid) if sid else None
            # The row names the question by the id its answer goes under: a
            # screen that answered it stops saying the session asks before
            # the next snapshot drops the question. A live stream holder only
            # holds the question while its own waiting state names it.
            if ask and (not hold or held.holds_ask(hold, ask.get("toolUseId") or "")):
                first = (ask.get("questions") or [{}])[0]
                s["ask"] = {
                    "header": first.get("header") or "",
                    "text": first.get("text") or "",
                    "count": len(ask.get("questions") or []),
                    "at": ask.get("at") or "",
                    "toolUseId": ask.get("toolUseId") or "",
                }
            if busy:
                work = work_of(ctx.with_codex_runs(busy, runs), held_by.get(sid))
                if any(work.get(k) for k in ("tasks", "agents", "workflows", *HELD)):
                    s["work"] = work
        permission = permission_of(s, hold, state)
        if permission:
            s["permission"] = permission
        s.pop("transcript", None)
    agent.SESSION_STATE.forget(seen_transcripts)
    # A codex thread has none of what the rows above are filled with: no file
    # of a claude session, no transcript of claude, and a checklist kept by
    # its thread rather than by a place. A codex no executor follows and no
    # live session started stands on its own, only read.
    data.setdefault("sessions", []).extend(ctx.codex_sessions(held_by))
    data["sessions"].extend(data.pop("codex", None) or [])
    agy_rows = ctx.agy_sessions(held_by)
    for row in agy_rows:
        sid = row.get("sessionId")
        if sid in readings:
            row["res"] = readings[sid]
    data["sessions"].extend(agy_rows)
    data["sessions"].extend(data.pop("agy", None) or [])
    ctx.sweep_caches()
    # Mark Codex and Gemini sessions running directly in ~ as home candidates,
    # exclude session_open helpers across all agents, then break ties by
    # AACP_HOME_SESSION across all agents together.
    home_dir = os.path.normpath(os.path.expanduser("~"))
    helper_keys, helper_sids = opened.helper_identities()
    for s in data["sessions"]:
        if s.get("agent") in ("codex", "agy"):
            cwd = (s.get("cwd") or "").strip()
            if cwd and os.path.normpath(cwd) == home_dir:
                s["home"] = True
        if s.get("home") and opened.is_helper(s, helper_keys, helper_sids):
            if s.get("agent") in ("codex", "agy"):
                s.pop("home", None)
            else:
                s["home"] = False
    main_of_home(data["sessions"], home_session_name())
    # The service finds the project of a session by its directory and does
    # not see the disk. A worktree kept beside its repository may lie under a
    # directory the walk of the projects stops at, so the repository a session
    # works in is read off the .git file of its worktree here.
    for s in data["sessions"]:
        alarms = held_by.get(s.get("sessionId")) or {}
        counts = {key: alarms[key] for key in HELD if alarms.get(key)}
        if counts:
            w = s.setdefault("work", {})
            w.update(counts)
            obs_names = alarms.get("observerNames") or ()
            if obs_names:
                merged = work_names(observers=[*(w.get("names") or ()), *obs_names])
                if merged:
                    w["names"] = merged
        for key in ("nextAlarm", "pauseAlarm"):
            if alarms.get(key):
                s[key] = alarms[key]
        cwd = s.get("cwd") or ""
        checkout = projects.checkout_of(cwd)
        if checkout:
            s["checkout"] = checkout
        branch = projects.branch_of(cwd)
        if branch:
            s["branch"] = branch
    opened.set_live(data.get("sessions", []))
    alive = {s.get("sessionId") for s in data.get("sessions", []) if s.get("sessionId")}
    asked.BOOK.sweep(alive, holding)
    notes.BOARD.sweep(alive)

    return data
