#!/usr/bin/env python3
"""Context fill of live sessions."""
import contextlib
import datetime as dt
import glob
import json
import os
import re
import threading

import agy_archive
import agy_state
import archive
import claude_bg
import chat
import checklists
import codex_archive
import contours
import held
import models
import pins
import roles
import sesstate
from chat import agy as agy_chat, codex
from sesstate import ordered_agents
from sesstate.background import ACTIVE
from sesstate.limits import MAX_ITEMS, work_names
from sesstate.wake import ALARMS

SESSION_MODELS = os.environ.get("AACP_SESSION_MODELS")

# What a process of the panel's own sessions is started under: the server of
# tmux for a console, the holder for a session on the stream.
TMUX_SERVER = "tmux: server"
HOLDER = "aacpanel-exec"

# The servers of tmux the executor finds consoles on, as tmux_server names
# them: the user's own, and the one the terminals of the panel live on, where a
# person may type claude into a shell. The executor names the socket of the
# terminals too, and a test of the executor holds the two names together.
PANEL_TMUX = "aacpanel-term"
PANEL_SERVERS = ("", "-L " + PANEL_TMUX)

# The options of tmux that take a value, as its getopt string has them.
TMUX_VALUED = "cfLST"

# Where the processes are read: procfs, or a tree laid out the same way.
PROC = "/proc"

# The variable the launcher names the session that had the panel open this one
# in, by its name; launcher.ParentEnv.
PARENT_VAR = "AACP_PARENT"

_scan = threading.local()


def pass_cache():
    """Returns the per-pass lookup cache dict when inside snapshot(), or None."""
    return getattr(_scan, "data", None)


@contextlib.contextmanager
def snapshot():
    """Shares session files, /proc scans and process stats across one collection pass."""
    if getattr(_scan, "data", None) is not None:
        yield
        return
    _scan.data = {}
    try:
        with archive.live_snapshot():
            yield
    finally:
        _scan.data = None


def _proc_stat(pid):
    """Returns (ppid, start_ticks) from /proc/<pid>/stat, cached for the current pass."""
    cache = pass_cache()
    key = ("stat", PROC, pid)
    if cache is not None and key in cache:
        return cache[key]
    try:
        with open(f"{PROC}/{pid}/stat") as f:
            fields = f.read().rsplit(")", 1)[1].split()
        parsed = (int(fields[1]), fields[19])
    except (OSError, IndexError, ValueError):
        parsed = None
    if cache is not None:
        cache[key] = parsed
    return parsed


def proc_start(pid):
    """Returns the start time of a process in ticks, from /proc/<pid>/stat."""
    info = _proc_stat(pid)
    return info[1] if info is not None else None


def parent_pid(pid):
    """Returns the parent of a process, or None when it is gone."""
    info = _proc_stat(pid)
    return info[0] if info is not None else None


def proc_args(pid):
    """Returns the arguments a process was started with, or an empty list when it is gone."""
    try:
        with open(f"{PROC}/{pid}/cmdline", "rb") as f:
            raw = f.read().rstrip(b"\0")
    except OSError:
        return []
    return [os.fsdecode(arg) for arg in raw.split(b"\0")] if raw else []


def _comm(pid):
    try:
        with open(f"{PROC}/{pid}/comm") as f:
            return f.read().strip()
    except OSError:
        return ""


def tmux_server(pid):
    """Says how a server of tmux is reached, the way its start named it.

    tmux names its server through the name of the process and leaves the
    command line as the client that started the server gave it, so the socket
    is read off that: "-L <name>", "-S <path>", or "" for the user's own server,
    started with neither or as -L default. The price of reading the start: a
    server whose socket directory was moved with TMUX_TMPDIR passes for the
    socket of the same name in the usual directory.
    """
    args = proc_args(pid)[1:]
    label, path = "default", ""
    i = 0
    while i < len(args):
        arg = args[i]
        if arg == "--" or len(arg) < 2 or not arg.startswith("-"):
            break
        for at, flag in enumerate(arg[1:], 1):
            if flag not in TMUX_VALUED:
                continue
            value = arg[at + 1:]
            if not value:
                i += 1
                value = args[i] if i < len(args) else ""
            if flag == "L":
                label = value
            elif flag == "S":
                path = value
            break
        i += 1
    if path:
        return "-S " + path
    return "" if label == "default" else "-L " + label


def lineage(pid, owners):
    """Says what a session's process was started under.

    The first parent up the chain that tells decides: another live session —
    this one is a run inside its work; the user's server of tmux, the server of
    the panel's terminals or the holder of the stream — a session of the panel,
    named with the session that had the panel open it, where one did. A server
    of tmux on a socket of its own is out of the panel's reach: the claude in it
    is named with the server and only read. A chain that reaches the top with
    none of them is a claude started outside the panel, in a terminal of its
    own. `owners` maps the pids of the live sessions to what names them.
    """
    seen = set()
    at = parent_pid(pid) if pid else None
    while at and at > 1 and at not in seen:
        seen.add(at)
        owner = owners.get(at)
        if owner:
            return {"outside": True, "parent": dict(owner)}
        comm = _comm(at)
        if comm == TMUX_SERVER:
            server = tmux_server(at)
            return opened_by(pid) if server in PANEL_SERVERS else {"outside": True, "tmuxServer": server}
        if comm == HOLDER:
            return opened_by(pid)
        at = parent_pid(at)
    return {"outside": True} if pid else {}


def opened_by(pid):
    """Names the session a session of the panel stands under, by its process.

    The launcher puts the session that had the panel open it into its
    environment; the panel stands a live session under another later, or takes
    it from under one, in a file of its process, which the executor keeps, and
    the later word wins. A session a person opened has no parent until it is
    stood under one, and the parent a session was opened with is not known
    where its environment cannot be read.
    """
    if not pid:
        return {}
    parent = held.process_parent(pid, proc_start(pid))
    if parent is None:
        parent = _environ(pid, (PARENT_VAR,)).get(PARENT_VAR)
    return {"parent": {"session": parent}} if parent else {}


def _oneshot(pid, sid=None):
    """Says whether a process is a run of its own: a `-p` that no holder keeps."""
    try:
        with open(f"{PROC}/{pid}/cmdline", "rb") as f:
            cmdline = f.read().decode("utf-8", "replace").replace("\0", " ")
    except OSError:
        return False
    if not re.search(r"(^|\s)(-p|--print)(\s|$)", cmdline):
        return False
    return held.summary(sid, pid) is None


def _boot_time():
    """Returns when the machine was booted, in epoch seconds, or None when it is not told."""
    cache = pass_cache()
    key = ("btime", PROC)
    if cache is not None and key in cache:
        return cache[key]
    boot = None
    try:
        with open(f"{PROC}/stat") as f:
            for row in f:
                if row.startswith("btime "):
                    boot = float(row.split()[1])
                    break
    except (OSError, IndexError, ValueError):
        boot = None
    if cache is not None:
        cache[key] = boot
    return boot


def started_at(pid):
    """Returns when a process was born, in epoch seconds, or None when it is gone.

    The birth is counted from the ticks of /proc/<pid>/stat against the boot
    time, and never from the directory of the process: procfs stamps that
    directory when it builds the inode, at the first look, so a long living
    process nobody has looked at until now would pass for a newborn. Sessions
    lose their background tasks and their agents to such a birth.
    """
    ticks, boot = proc_start(pid), _boot_time()
    if ticks is None or boot is None:
        return None
    try:
        return boot + int(ticks) / os.sysconf("SC_CLK_TCK")
    except (TypeError, ValueError, ZeroDivisionError):
        return None


def _iso(ts):
    return dt.datetime.fromtimestamp(ts).astimezone().isoformat() if ts else None


def live_sessions():
    """Returns the live claude sessions of every contour: name, uuid, directory, transcript."""
    with held.snapshot():
        return _live_sessions()


def _live_sessions():
    holders = held.claude_by_pid()
    out = []
    for root in archive.live_dirs():
        for path, data in archive.live_entries(root):
            pid, sid, cwd = data.get("pid"), data.get("sessionId"), data.get("cwd") or ""
            if not pid or not sid or not cwd:
                continue
            start = proc_start(pid)
            if start is None or (data.get("procStart") and str(data["procStart"]) != start):
                continue
            hold = holders.get(pid)
            if hold is not None and isinstance(hold.get("sessionId"), str) and hold["sessionId"]:
                sid = hold["sessionId"]
            if _oneshot(pid, sid) or data.get("kind") not in (None, "", "interactive", "bg"):
                continue
            name = data.get("name") or os.path.basename(cwd.rstrip("/")) or cwd
            out.append({
                "name": name, "sessionId": sid, "cwd": cwd, "pid": pid,
                "transcript": chat.claude_path(sid),
                "procStartedAt": started_at(pid),
                # The catalogue of a background session is its account's.
                **({"transport": "bg", "configDir": own_config(data, os.path.dirname(os.path.dirname(path)),
                                                               os.path.dirname(path))}
                   if data.get("kind") == "bg" else {}),
            })
    return out


def session_model_dirs():
    """Returns the directories of the status line snapshots of every contour."""
    return contours.dirs("session-models", SESSION_MODELS)


def status_line(sid):
    """Returns the model and the effort the status line last saw for the session, or None."""
    for d in session_model_dirs():
        try:
            with open(os.path.join(d, f"{sid}.json"), encoding="utf-8") as f:
                data = json.load(f)
        except (OSError, ValueError):
            continue
        if isinstance(data, dict) and isinstance(data.get("at"), (int, float)):
            return data
    return None


def _epoch(stamp):
    try:
        return dt.datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp()
    except (AttributeError, ValueError):
        return None


def _model_and_effort(found, sid):
    """Returns the model and the effort of a live session.

    The transcript learns of a change of model or effort only with the next
    request; the status line snapshot knows at once. The snapshot wins while it
    is fresher than the last request, after that the transcript is the truth.
    """
    model, effort = found.get("model") or "", found.get("effort") or ""
    seen = status_line(sid)
    if not seen:
        return model, effort
    last = _epoch(found.get("lastRequestAt") or "")
    if last is not None and seen["at"] <= last:
        return model, effort
    picked = seen.get("model")
    picked = picked.get("id") if isinstance(picked, dict) else ""
    if "effort" in seen:
        effort = str(seen["effort"] or "")
    return picked or model, effort


def _mode(found):
    mode = found.get("mode") or ""
    if not mode:
        return {}
    return {"mode": mode, "modeAt": found.get("lastAt") or ""}


def _row(live):
    transcript = live["transcript"]
    found = sesstate.SHARED.scan(transcript) if transcript else {}
    model, effort = _model_and_effort(found, live["sessionId"])
    limit, known = archive.limit_for(model)
    started = found.get("startedAt") or _iso(live["procStartedAt"])

    if not found.get("lastRequestAt"):
        return {
            "session": live["name"], "sessionId": live["sessionId"], "cwd": live["cwd"],
            "transcript": transcript,
            "tokens": 0, "limit": limit, "pct": 0.0, "limitKnown": known,
            "tokensIn": 0, "tokensOut": 0,
            "stale": False, "noRequests": True, "model": model,
            "effort": effort, "messages": found.get("messages") or 0,
            "compacts": found.get("compacts") or 0, "startedAt": started,
            "lastRequestAt": None,
            "lastTurnAt": found.get("lastTurnAt") or "",
            **_mode(found),
        }

    total = found.get("tokens") or 0
    if total > limit:
        limit, known = archive.DEFAULT_LIMIT_TOKENS, False
    pct = round(total / limit * 100, 1) if limit else 0.0
    return {
        "session": live["name"], "sessionId": live["sessionId"], "cwd": live["cwd"],
        "transcript": transcript,
        "tokens": total, "limit": limit, "pct": pct, "limitKnown": known,
        "tokensIn": found.get("tokensIn") or 0, "tokensOut": found.get("tokensOut") or 0,
        "stale": bool(found.get("stale")), "model": model,
        "effort": effort, "messages": found.get("messages") or 0,
        "compacts": found.get("compacts") or 0, "startedAt": started,
        "lastRequestAt": found.get("lastRequestAt"),
        "lastTurnAt": found.get("lastTurnAt") or "",
        **_mode(found),
    }


def _heard(data):
    """Returns how full the context of a thread is as the executor heard it from the daemon, or None.

    The daemon tells it to the clients of the thread with every request, in
    the same count the rollout keeps: the input of the last request against
    the window of the model.
    """
    heard = data.get("context")
    if not isinstance(heard, dict):
        return None
    tokens, window, at = heard.get("tokens"), heard.get("window"), heard.get("at")
    if (isinstance(tokens, bool) or not isinstance(tokens, int) or tokens < 0
            or isinstance(window, bool) or not isinstance(window, int) or window < 0
            or not isinstance(at, str) or _epoch(at) is None):
        return None
    return {"tokens": tokens, "limit": window, "at": at}


def _fill(data, path):
    """Returns how full the context of a thread is: the fresher of what the daemon said and the rollout.

    The executor hears the daemon only while it is a client of the thread,
    and a turn another client runs reaches it through the rollout alone.
    """
    found = (codex.context(path) if path else None) or {"tokens": 0, "limit": 0, "at": "", "lastTurnAt": ""}
    heard = _heard(data)
    if heard and (not found["at"] or _epoch(heard["at"]) >= (_epoch(found["at"]) or 0)):
        if not heard["limit"]:
            heard["limit"] = found["limit"]
        heard["lastTurnAt"] = found.get("lastTurnAt") or ""
        return heard
    return found


def _goal(raw):
    """Returns the goal of a thread as a row carries it, or None.

    What codex works towards across turns: the objective, how it stands —
    active, paused, blocked, usageLimited, budgetLimited or complete — the
    tokens spent, the budget (None for none) and the seconds it has taken.
    """
    if not isinstance(raw, dict):
        return None
    objective, status = raw.get("objective"), raw.get("status")
    if not isinstance(objective, str) or not objective or not isinstance(status, str) or not status:
        return None

    def count(value):
        return value if isinstance(value, int) and not isinstance(value, bool) and value >= 0 else None

    return {"objective": objective, "status": status, "tokensUsed": count(raw.get("tokensUsed")) or 0,
            "tokenBudget": count(raw.get("tokenBudget")),
            "timeUsedSeconds": count(raw.get("timeUsedSeconds")) or 0,
            "updatedAt": count(raw.get("updatedAt"))}


def _filled(found):
    """Returns the fields of a codex row that say how full its context is."""
    tokens, limit = found["tokens"], found["limit"]
    out = {"tokens": tokens, "limit": limit, "pct": round(tokens / limit * 100, 1) if limit else 0.0,
           "limitKnown": limit > 0, "lastRequestAt": found["at"] or None}
    if found.get("lastTurnAt"):
        out["lastTurnAt"] = found["lastTurnAt"]
    if not found["at"]:
        out["noRequests"] = True
    return out


def _account(contour, home=None):
    """Returns the config directory of the claude account of a codex contour, or None.

    The map knows a contour by the config directory of its claude account,
    and a codex home is named after the contour it belongs to: the thread
    carries that directory, and the service puts it on the contour the
    claude sessions of the same name are on. A home no claude account is
    named like has none, and lands where a session of no known contour does.
    The home of an account of a working contour (or a link to one) is said by
    its own path, as a claude session on an account is: the service reads the
    contour and account off it.
    """
    if home:
        resolved = contours.account_home(home)
        if contours.working_contour(resolved):
            return os.path.normpath(resolved)
    return dict(contours.profiles()).get(contour) if contour else None


def codex_row(data, waits=None):
    """Returns the row of a codex thread a live executor follows.

    The executor knows what the thread is doing — busy, what waits for a
    person, the model, the effort, the mode and the plan where the daemon
    told them, the name and the goal of the thread, how many background
    terminals run, the messages that wait in the panel's queue, and how full
    the context is as the daemon last said it; the rollout says the fill when
    the executor heard nothing newer, as a claude row reads its transcript,
    and the agents the thread has at work. The checklist is the one the thread
    keeps through the panel's tool, and the observers and the alarms it asked
    the panel for — waits — are counted as a claude row counts them.
    """
    sid = data["sessionId"]
    name = data.get("name") if isinstance(data.get("name"), str) and data["name"] else f"codex-{sid[-8:]}"
    codex_home = data.get("codexHome") if isinstance(data.get("codexHome"), str) else ""
    contour = (data.get("contour") if isinstance(data.get("contour"), str) and data["contour"]
               else (contours.codex_contour(codex_home) if codex_home else ""))
    path = codex.rollout_path(sid, contour)
    row = {
        "session": name, "sessionId": sid, "cwd": data.get("cwd") or "",
        "profile": contour, "agent": "codex", "transport": "stream", "codexHome": codex_home,
        "model": data.get("model") or "", "effort": data.get("effort") or "",
        "startedAt": data.get("started") or None,
        **_filled(_fill(data, path)),
    }
    # A thread codex runs in a tmux session the panel started lives in that
    # terminal, as a claude session in tmux does; one the daemon alone holds is
    # reached the way a session on the stream is, through the panel.
    terminal = data.get("terminal")
    if isinstance(terminal, str) and terminal:
        row["transport"], row["tmux"] = "tmux", terminal
    # The session that had the panel start the thread: a thread has no process
    # of its own to carry it in, and the executor keeps it for it.
    parent = data.get("parent")
    if isinstance(parent, str) and parent:
        row["parent"] = {"session": parent}
    if isinstance(data.get("mode"), str) and data["mode"]:
        row["mode"] = data["mode"]
    if isinstance(data.get("plan"), bool):
        row["plan"] = data["plan"]
    # The name the panel gave the thread, while codex still calls the thread
    # by it — the executor leaves out a name codex made up or was given in its
    # own terminal: the session keeps the name the panel addresses it by, and
    # the screen shows this in its place.
    if isinstance(data.get("title"), str) and data["title"]:
        row["title"] = data["title"]
    goal = _goal(data.get("goal"))
    if goal:
        row["goal"] = goal
    # Background terminals a turn left running, as the executor last read them.
    processes = data.get("processes")
    if isinstance(processes, int) and not isinstance(processes, bool) and processes > 0:
        row["processes"] = processes
    # Messages that wait in the panel's queue, counted as a claude row counts
    # the queue of its holder.
    queued = data.get("queue")
    if isinstance(queued, int) and not isinstance(queued, bool) and queued > 0:
        row["queued"] = queued
    config_dir = _account(contour, row["codexHome"])
    if config_dir:
        row["configDir"] = config_dir
    role = roles.of(data.get("codexHome"), row["cwd"], name)
    if role:
        row["role"] = role
    pinned = pins.of(data.get("codexHome"), row["cwd"], name)
    if pinned:
        row["pinnedAt"] = pinned
    _with_checklist(row)
    wait = held.waiting_for(data)
    if wait:
        row["status"] = "waiting"
        row["waitingFor"] = wait
        # The executor names the tool and keeps what the call runs to itself:
        # the rollout of codex is not read for it.
        asked = held.permission_of(data)
        if asked:
            perm = {"tool": asked[0], "head": ""}
            if asked[1]:
                perm["use"] = asked[1]
            row["permission"] = perm
    else:
        row["status"] = "busy" if data.get("busy") is True else "idle"
    row = _with_crew(row, path)
    counts = {k: v for k, v in (waits or {}).items() if k in ("observers", "alarms") and v}
    if counts:
        work = {"tasks": 0, "agents": 0, **row.get("work", {}), **counts}
        obs_names = (waits or {}).get("observerNames") or ()
        if obs_names:
            merged = work_names(observers=[*(work.get("names") or ()), *obs_names])
            if merged:
                work["names"] = merged
        row["work"] = work
    return _with_codex_account(row)


def _with_codex_account(row):
    account = contours.codex_account(row.get("codexHome"))
    if account:
        row["account"] = account
    return row


def _with_checklist(row):
    """Puts on the row of a codex thread the checklist it keeps through the panel's tool, kept by its thread."""
    checklist = checklists.of_thread(row["sessionId"])
    if checklist:
        row["checklist"] = checklist
    return row


def codex_sessions(held_by=None):
    """Returns the rows of the codex threads live executors follow.

    held_by maps a thread to how many of the observers it started still run
    and how many of its alarms have a ring ahead.
    """
    return [codex_row(data, (held_by or {}).get(data["sessionId"])) for data in held.codex_threads()]


# What the rollouts of codex threads say of the agents they started, by the
# rollout: read on at every look, as a claude transcript is for its agents.
_crews = {}
_crews_touched = set()
MAX_CREWS = 256

# How the panel says an agent of a codex thread stands, by the word codex says
# it with: at work, or how it ended, in the words the list of agents knows.
CREW_STATUSES = {"pending_init": ACTIVE, "running": ACTIVE, "completed": "completed", "interrupted": "stopped",
                 "errored": "failed", "shutdown": "closed", "not_found": "gone"}


def codex_crew(path):
    """Returns the agents a codex thread started, as the agents of a session are listed: the ones at work first.

    An agent stands as the last word of it in the rollout of the thread: at
    work from its start until its turn is over, it is interrupted or it
    fails, and at work again when the thread gives it a task more. The
    thread hears nothing of a turn of the agent's stopped from outside — by
    the panel, in codex's own terminal — so an agent the thread holds at work
    is at work only while the rollout of its own thread says a turn runs, and
    idle otherwise; that rollout gives it its model and how full its context
    is besides. It is named by its nickname, else by its path or its role,
    with the role under the name, and its conversation is its own thread, by
    the id the agent carries. An agent whose thread died with the daemon in
    the middle of a turn stays at work.
    """
    found = _crew(path)
    if found is None:
        return []
    agents = []
    for one in found["agents"].values():
        agent = {"agent": CODEX, "kind": "subagent", "id": one["id"], "name": one["name"],
                 "status": CREW_STATUSES.get(one["state"], one["state"]), "at": one["at"]}
        if one["role"] and one["role"] != one["name"]:
            agent["text"] = one["role"]
        if one.get("doneAt"):
            agent["doneAt"] = one["doneAt"]
        own = _agent_rollout(path, one)
        seen = _context_over(own) if own else {}
        if agent["status"] == ACTIVE and seen and not seen.get("busy"):
            agent["status"] = CREW_IDLE
        agents.append(_with_context(agent, seen, one["model"]))
    return ordered_agents(agents)[:MAX_ITEMS]


# How an agent the thread holds at work stands when its own thread runs no
# turn: it waits, and a task more sets it to work again.
CREW_IDLE = "idle"

# Where the rollout of an agent's own thread lies, by the thread: found once,
# since a rollout does not move.
_agent_rollouts = {}
_agent_rollouts_touched = set()


def begin_pass():
    """Marks the start of a collection pass so unvisited caches can be pruned at the end."""
    _crews_touched.clear()
    _agent_rollouts_touched.clear()
    codex.begin_pass()
    agy_chat.begin_pass()


def sweep_caches():
    """Drops cached codex and agy entries not visited since begin_pass()."""
    for cache, keep in ((_crews, _crews_touched), (_agent_rollouts, _agent_rollouts_touched)):
        for key in list(cache):
            if key not in keep:
                del cache[key]
        keep.clear()
    codex.sweep()
    agy_chat.sweep()


def _agent_rollout(parent, agent):
    """Returns the rollout of an agent's own thread, or empty while there is none.

    Codex files a rollout under the day its thread started, by the clock of
    the machine, in the home of the thread that started the agent: the day
    of the start is looked in, and the days beside it for a start near
    midnight.
    """
    known = _agent_rollouts.get(agent["id"])
    if known:
        _agent_rollouts_touched.add(agent["id"])
        return known
    sessions = os.path.dirname(os.path.dirname(os.path.dirname(os.path.dirname(parent))))
    try:
        start = dt.datetime.fromisoformat(agent["at"].replace("Z", "+00:00")).astimezone()
    except (AttributeError, ValueError):
        return ""
    name = f"rollout-*-{glob.escape(agent['id'])}.jsonl"
    for shift in (0, -1, 1):
        day = (start + dt.timedelta(days=shift)).strftime("%Y/%m/%d")
        found = sorted(glob.glob(os.path.join(glob.escape(sessions), day, name)))
        if found:
            if len(_agent_rollouts) >= MAX_CREWS:
                _agent_rollouts.clear()
            _agent_rollouts[agent["id"]] = found[-1]
            _agent_rollouts_touched.add(agent["id"])
            return found[-1]
    return ""


def _crew(path):
    """Returns what the rollout of a codex thread says it has going beside its turn, read on from the last look."""
    if not path:
        return None
    found = codex.crew(path, _crews.get(path))
    if found is None:
        return None
    if path not in _crews and len(_crews) >= MAX_CREWS:
        _crews.clear()
    _crews[path] = found
    _crews_touched.add(path)
    return found


def codex_ask(path):
    """Returns the question a codex thread asked without waiting and nobody answered, as a question of claude's.

    Nothing in the protocol takes the answer: the next message of the person
    is the answer, and the screen sends it, so the question is offered in
    the sheet a question of claude's is answered in, in its shape — each
    question with its options, one pick of them or words of one's own, and
    no header, for codex gives none — named by the latest question, the id
    the answer goes under. It is read off the whole rollout, not the end
    the screen holds: a question asked hours of work before the end still
    hangs. Async marks it a question the turn did not stop for.
    """
    asked = (_crew(path) or {}).get("asked")
    if not asked:
        return None
    return {"toolUseId": asked["id"], "at": asked["at"], "async": True,
            "questions": [{"text": one["title"], "header": "", "multi": False, "other": True,
                           "options": [{"label": label} for label in one["options"]]}
                          for one in asked["asks"]]}


def _with_crew(row, path, asks=True):
    """Returns the row of a codex thread with the agents it has at work and the question it left hanging.

    Codex lets a thread go once its own turn is over, while the agents it
    started work on; the row is then busy with the turn over, as a claude
    session waiting for its agents is, and counts them as a claude row does.
    A question codex asked without waiting stands on the row as a question
    of claude's does — the list says the session asks and a push goes out —
    and leaves it with the next message of the person; the row stays as busy
    or as free as the thread is, since codex goes on, and says it asks so.
    The question itself, with its options, goes with the state of the
    conversation (see codex_ask), as claude's does; the row names it by the
    id its answer goes under, as claude's row does. A thread a claude session
    drives asks that session, not the person (asks false): the question goes
    back with the answer of the turn.
    """
    asked = (_crew(path) or {}).get("asked") if asks else None
    if asked:
        row["ask"] = {"header": "", "text": asked["text"], "count": asked["count"], "at": asked["at"],
                      "async": True, "toolUseId": asked["id"]}
    active_agents = [agent for agent in codex_crew(path) if agent["status"] == ACTIVE]
    if not active_agents:
        return row
    work = {"tasks": 0, "agents": len(active_agents)}
    names = work_names(agents=active_agents)
    if names:
        work["names"] = names
    row["work"] = work
    if row.get("status") == "idle":
        row["status"], row["turnOver"] = "busy", True
    return row


# A codex is found by its process too, beside the threads the executors
# follow: a run of codex exec a claude session started — a reviewer, a
# worker — codex as an MCP server of a claude session, and a codex in a
# terminal with the server of its threads built in. Codex calls its process
# codex whoever started it. A process of the daemon of a home — the daemon
# itself, or a client that reaches it with --remote — runs threads the
# executor follows through that daemon, and is passed by.
CODEX = "codex"
CODEX_DAEMON = "app-server"
CODEX_REMOTE = "--remote"

# Codex as an MCP server runs a thread for every call of its tool and keeps
# each loaded for a call that goes on with it, as long as the claude session
# that started the server lives: every thread it writes is a run of its own,
# and the server's life says nothing of whether one is at work.
CODEX_MCP = "mcp-server"

# Codex holds a lock on a thread while it writes it: a file named by the
# thread, under its home.
CODEX_LOCKS = "thread-writer-locks"

# What the collector reads of the environment of a codex: its home, and the
# claude session and the role a run of codex exec was started with.
CODEX_VARS = ("CODEX_HOME", "CLAUDE_CODE_SESSION_ID", "CODEX_AGENT_ROLE")

# How much of the head of a rollout is read for what codex says the thread
# is: the head carries the instructions of the model too.
CODEX_HEAD = 1024 * 1024

# What a run of codex exec, or a thread of codex as an MCP server, is called
# when it was started with no role.
CODEX_EXEC = "codex exec"
CODEX_MCP_RUN = "codex mcp-server"


def claude_config_dir(pid):
    """Returns the CLAUDE_CONFIG_DIR a process runs with, or None where it names none or cannot be read."""
    if not isinstance(pid, int) or isinstance(pid, bool) or pid <= 0:
        return None
    return _environ(pid, ("CLAUDE_CONFIG_DIR",)).get("CLAUDE_CONFIG_DIR") or None


def own_config(data, config_dir, root):
    """Returns the config directory a session whose file lies in root, the sessions of config_dir, runs with.

    The accounts of a working contour share one directory of live sessions,
    walked once under the first of them: a session there runs on the account
    its own CLAUDE_CONFIG_DIR names, as the panel's server places it. A
    directory not shared, or an environment that cannot be read, leaves the
    one walked.
    """
    if not config_dir or not os.path.islink(root):
        return config_dir
    own = claude_config_dir(data.get("pid"))
    if not own or os.path.normpath(own) == os.path.normpath(config_dir):
        return config_dir
    if os.path.realpath(os.path.join(own, "sessions")) != os.path.realpath(root):
        return config_dir
    return os.path.normpath(own)


def proc_env(pid, name):
    """Returns a variable of the environment a process started with, or "" where it has none or it cannot be read."""
    return _environ(pid, (name,)).get(name, "")


def _environ(pid, names):
    """Returns the variables of a process among names, none when they cannot be read."""
    try:
        with open(f"{PROC}/{pid}/environ", "rb") as f:
            raw = f.read()
    except OSError:
        return {}
    out = {}
    for entry in raw.split(b"\0"):
        key, _, value = entry.partition(b"=")
        key = os.fsdecode(key)
        if key in names:
            out[key] = os.fsdecode(value)
    return out


def _open_files(pid):
    """Returns the paths a process holds open."""
    root = f"{PROC}/{pid}/fd"
    try:
        fds = os.listdir(root)
    except OSError:
        return []
    out = []
    for fd in fds:
        try:
            out.append(os.readlink(os.path.join(root, fd)))
        except OSError:
            continue
    return out


def _codex_threads(pid, home):
    """Returns the threads a codex process writes, the eldest first, and the rollouts it holds open, by thread.

    A codex with subagents writes their threads too and holds a lock on each;
    its own is the eldest: a codex id grows with time, and a subagent is
    started by a thread that already runs.
    """
    locks = os.path.join(home, CODEX_LOCKS)
    sessions = os.path.join(home, "sessions") + os.sep
    threads, rollouts = [], {}
    for path in _open_files(pid):
        folder, name = os.path.split(path)
        if folder == locks and name.endswith(".lock"):
            threads.append(name[:-len(".lock")])
        elif path.startswith(sessions) and codex.is_rollout(path):
            rollouts[codex.own(path)[codex.OWN]] = path
    return sorted(t for t in (threads or rollouts) if chat.UUID_RE.match(t)), rollouts


def _codex_rollout(home, thread, rollouts):
    """Returns the rollout of a thread a codex writes: the one it holds open, else the one of its id under the home."""
    if thread in rollouts:
        return rollouts[thread]
    found = sorted(glob.glob(os.path.join(glob.escape(home), "sessions", "*", "*", "*",
                                          f"rollout-*-{thread}.jsonl")))
    return found[-1] if found else ""


def _codex_head(path):
    """Returns what the head of a rollout says of its thread: how and when it was started and where, or None.

    A thread of codex exec says exec; one of a terminal, of an editor or of a
    subagent says otherwise. A head not written whole yet says nothing.
    """
    try:
        with open(path, "rb") as f:
            record = json.loads(f.readline(CODEX_HEAD))
    except (OSError, ValueError):
        return None
    if not isinstance(record, dict) or record.get("type") != "session_meta":
        return None
    payload = record.get("payload")
    if not isinstance(payload, dict):
        return None
    return {"exec": payload.get("source") == "exec", "agent": codex.subagent(payload), "cwd": codex.cwd_of(record),
            "at": _epoch(payload.get("timestamp") or record.get("timestamp"))}


def proc_cwd(pid):
    """Returns the working directory of a process, or "" where it cannot be read."""
    try:
        return os.readlink(f"{PROC}/{pid}/cwd")
    except OSError:
        return ""


def _codex_process(pid, followed):
    """Returns what a process says of the codex threads it runs, none for any other process.

    The contour is that of the home CODEX_HOME names, ~/.codex with none, and
    never the program's: one program serves every home. A codex that writes no
    thread yet, or one whose rollout has no head yet, has nothing to read. A
    codex runs one thread of its own, and codex as an MCP server one for every
    call of its tool; the threads of their subagents are part of their turns.
    """
    if _comm(pid) != CODEX:
        return []
    try:
        if os.stat(f"{PROC}/{pid}").st_uid != os.getuid():
            return []
    except OSError:
        return []
    args = proc_args(pid)[1:]
    if CODEX_DAEMON in args or any(a == CODEX_REMOTE or a.startswith(CODEX_REMOTE + "=") for a in args):
        return []
    env = _environ(pid, CODEX_VARS)
    home = os.path.normpath(os.path.expanduser(env.get("CODEX_HOME") or contours.CODEX_HOME))
    threads, rollouts = _codex_threads(pid, home)
    server = CODEX_MCP in args
    out = []
    for thread in (threads if server else threads[:1]):
        rollout = "" if thread in followed else _codex_rollout(home, thread, rollouts)
        head = _codex_head(rollout) if rollout else None
        if head is None or (server and head["agent"]):
            continue
        found = {
            "pid": pid, "home": home, "contour": contours.codex_contour(home),
            "thread": thread, "rollout": rollout, "born": started_at(pid),
            "cwd": head["cwd"] or proc_cwd(pid), "exec": head["exec"],
            "claude": env.get("CLAUDE_CODE_SESSION_ID") or "", "role": env.get("CODEX_AGENT_ROLE") or "",
        }
        if server:
            found["mcp"] = True
            found["born"] = head["at"] or found["born"]
        out.append(found)
    return out


def _pids_by_comm():
    """Walks PROC once per pass and groups numeric pids for codex and agy."""
    cache = pass_cache()
    key = ("proc_comms", PROC)
    if cache is not None and key in cache:
        return cache[key]
    grouped = {CODEX: [], AGY: []}
    try:
        pids = sorted(int(name) for name in os.listdir(PROC) if name.isdigit())
    except OSError:
        pids = []
    for pid in pids:
        comm = _comm(pid)
        if comm in grouped:
            grouped[comm].append(pid)
    if cache is not None:
        cache[key] = grouped
    return grouped


def codex_processes():
    """Returns the live codex processes of the user whose threads no executor follows, one for each such thread.

    Each says its pid, its home and the contour of the home, the thread it
    writes and the rollout of it, when it was born and in what directory —
    for a thread of codex as an MCP server, when the thread was — whether it
    is a run of codex exec or a thread of codex as an MCP server, and the
    claude session and the role it was started with.
    """
    followed = {data.get("sessionId") for data in held.codex_threads()}
    return [found for pid in _pids_by_comm()[CODEX] for found in _codex_process(pid, followed)]


def _driven(proc):
    """Reports whether a claude session drives a thread: a run of codex exec, or one of codex as its MCP server."""
    return proc["exec"] or proc.get("mcp", False)


def live_rollout(thread, contour=None):
    """Returns the rollout of a thread a live codex writes, of the contour named or of any, empty for none."""
    for proc in codex_processes():
        if proc["thread"] == thread and (not contour or proc["contour"] == contour):
            return proc["rollout"]
    return ""


def codex_parent(proc, owners, sessions):
    """Returns the id of the live claude session that started a run of codex, empty for none.

    Up the chain of parents, the first live session is it. A codex met on the
    way started the run itself: a daemon keeps the environment of the claude
    it was started from and hands it down to every command its threads run.
    A chain that reaches the top with neither — a run sent off on its own,
    whose parent let it go — is named by the session claude put into its
    environment, while that session lives, else by the live session that
    goes by the name that conversation went by: a restart starts another
    conversation under the same name, and the run stays with the session.
    `owners` maps the pids of the live sessions to what names them,
    `sessions` maps the ids of the live sessions to their names.
    """
    seen = set()
    at = parent_pid(proc["pid"])
    while at and at > 1 and at not in seen:
        seen.add(at)
        owner = owners.get(at)
        if owner:
            return owner["sessionId"]
        if _comm(at) == CODEX:
            return ""
        at = parent_pid(at)
    if proc["claude"] in sessions:
        return proc["claude"]
    name = _conversation_name(proc["claude"])
    return next((sid for sid, named in sessions.items() if named == name), "")


# The names claude conversations went by, by the size and the time of their
# transcripts: a run of codex sent off by a conversation that is over is
# looked up on every reading of the sessions, and its transcript no longer
# grows.
_names = {}


def _conversation_name(conversation):
    """Returns the name a claude conversation went by last, empty for none."""
    path = chat.claude_path(conversation)
    try:
        st = os.stat(path)
    except OSError:
        return ""
    key = (st.st_size, st.st_mtime_ns)
    hit = _names.get(path)
    if hit and hit[0] == key:
        return hit[1]
    if len(_names) >= MAX_CONTEXTS:
        _names.clear()
    _names[path] = (key, chat.title(path))
    return _names[path][1]


def codex_live(lives=None):
    """Returns the codex processes no executor follows, a run of a claude session with the session that started it.

    A run is one of codex exec or a thread of codex as an MCP server. `lives`
    are the live claude sessions as live_sessions returns them, read afresh
    when not given.
    """
    procs = codex_processes()
    if not any(_driven(proc) for proc in procs):
        return procs
    if lives is None:
        lives = live_sessions()
    owners = {live["pid"]: {"session": live["name"], "sessionId": live["sessionId"]}
              for live in lives if live.get("pid")}
    sessions = {live["sessionId"]: live["name"] for live in lives}
    for proc in procs:
        if _driven(proc):
            proc["parent"] = codex_parent(proc, owners, sessions)
    return procs


def _utc(ts):
    if not ts:
        return ""
    return dt.datetime.fromtimestamp(ts, dt.timezone.utc).isoformat(timespec="milliseconds") \
        .replace("+00:00", "Z")


def codex_agent(proc):
    """Returns a run of codex as an agent of the claude session that started it.

    A run of codex exec is at work while its process lives. A thread of codex
    as an MCP server is at work while a turn of it runs, and idle otherwise:
    the server lives as long as the session, and a call of its tool may go on
    with the thread. A run is named by its role, and its conversation is its
    thread: the id of the agent is the id of the thread, which the feed opens
    as a conversation of its own. Nothing of what it was asked goes with it:
    the prompt of a role carries the words of the work.
    """
    found = codex.context(proc["rollout"]) or {}
    status = CREW_IDLE if proc.get("mcp") and not found.get("busy") else ACTIVE
    agent = {"agent": CODEX, "id": proc["thread"], "name": _run_name(proc), "status": status,
             "at": _utc(proc["born"])}
    return _with_context(agent, found)


def _run_name(proc):
    """Returns what a run of codex is called: its role, else the command it was started with."""
    return proc["role"] or (CODEX_MCP_RUN if proc.get("mcp") else CODEX_EXEC)


def _with_context(agent, found, model=""):
    """Returns the agent of a run with the model it ran on and how full its context was."""
    model = model or found.get("model")
    if model:
        agent["model"] = model
    if found.get("tokens"):
        agent["tokens"], agent["limit"] = found["tokens"], found["limit"]
        agent["limitKnown"] = found["limit"] > 0
    if found.get("at"):
        agent["last"] = found["at"]
    return agent


# How a run of codex exec that is over stands among the agents.
CODEX_DONE = "done"

# Cache cap for looked-up conversation names.
MAX_CONTEXTS = 512


def _context_over(path):
    return codex.context(path) or {}


def codex_run_over(run):
    """Returns a run of codex exec that is over as an agent of the claude session that started it.

    It reads as the run at work does, over since codex last wrote its thread,
    and is named by what the session called the call that started it, else by
    its role. The run is one codex_archive.runs returns.
    """
    agent = {"agent": CODEX, "id": run["thread"], "name": run["text"] or run["role"] or CODEX_EXEC,
             "status": CODEX_DONE, "at": _utc(run["createdMs"] / 1000), "doneAt": _utc(run["updatedMs"] / 1000)}
    return _with_context(agent, _context_over(run["rollout"]), run["model"])


def codex_runs(procs):
    """Maps a claude session to the runs of codex it started, as its agents, the newest first."""
    out = {}
    for proc in sorted(procs, key=lambda p: -(p["born"] or 0)):
        if proc.get("parent"):
            out.setdefault(proc["parent"], []).append(codex_agent(proc))
    return out


def with_codex_runs(state, runs, over=()):
    """Returns the state of a claude session with the runs of codex it started among its agents.

    A run at work stands first. A run that is over, and an idle thread of
    codex as an MCP server, stand among the agents that are, by when they
    were last heard of; while the process of a run of codex exec lives the
    run is at work, whatever its thread says.
    """
    runs = list(runs or ())
    live = {run["id"] for run in runs}
    rest = [run for run in runs if run["status"] != ACTIVE] + [run for run in over if run["id"] not in live]
    if not runs and not rest:
        return state
    agents = list(state.get("agents") or [])
    if rest:
        agents = ordered_agents(agents + rest)
    return {**state, "agents": ([run for run in runs if run["status"] == ACTIVE] + agents)[:MAX_ITEMS]}


def codex_own_row(proc):
    """Returns the row of a codex no live claude session started and no executor follows.

    The panel reaches a codex thread through the daemon of its home alone,
    and this one runs in a process of its own: the row is only read, out of
    the panel's reach as a claude typed into a terminal of its own is. It is
    called the way a thread of a daemon is, by the tail of its id, and reads
    by its role for a run of codex exec or of codex as an MCP server, else by
    the name the panel gave the thread while a daemon held it, for as long as
    codex calls the thread by it: a name given in codex's own terminal since
    is not shown, as it is not for a thread a daemon holds. A run asks no
    question of the person: the claude session that started it reads it.
    """
    thread = proc["thread"]
    found = codex.context(proc["rollout"]) or {"tokens": 0, "limit": 0, "at": "", "model": "",
                                               "effort": "", "busy": False}
    row = {
        "session": f"codex-{thread[-8:]}", "sessionId": thread, "cwd": proc["cwd"],
        "profile": proc["contour"], "agent": CODEX, "outside": True, "codexHome": proc["home"],
        "model": found["model"], "effort": found["effort"], "startedAt": _iso(proc["born"]),
        "status": "busy" if found["busy"] else "idle",
        **_filled(found),
    }
    title = _run_name(proc) if _driven(proc) else _given_name(proc["home"], thread)
    if title:
        row["title"] = title
    config_dir = _account(proc["contour"], proc["home"])
    if config_dir:
        row["configDir"] = config_dir
    return _with_codex_account(_with_crew(_with_checklist(row), proc["rollout"], asks=not _driven(proc)))


def _given_name(home, thread):
    """Returns the name the panel gave a thread while codex calls the thread by it, empty otherwise."""
    given = held.given_name(thread)
    return given if given and codex_archive.called(home, thread).strip() == given else ""


def codex_own_rows(procs):
    """Returns the rows of the codex processes that are no run of a live claude session."""
    return [codex_own_row(proc) for proc in procs if not proc.get("parent")]


def codex_account_runs(procs):
    """Returns live parent-driven codex runs on working contour account homes, for account spans."""
    out = []
    for proc in procs:
        if not proc.get("parent") or not proc.get("thread"):
            continue
        home = contours.account_home(proc.get("home") or "")
        if home and contours.working_contour(home):
            out.append({"sessionId": proc["thread"], "configDir": os.path.normpath(home)})
    return out


# agy (Gemini) sessions: live sessions held by `-hold-agy` on ACP, panel-launched
# interactive agy sessions in tmux (identified via /proc/<pid>/environ and
# presence/<uuid>.lock without writing into the agy home), plus external agy
# processes as read-only outside rows.
AGY = "agy"
AGY_DIR_FLAGS = ("--gemini_dir", "--gemini-dir")
AGY_CONV_FLAGS = ("--conversation", "-r", "--resume")
AGY_SESSION_VAR = "AACP_SESSION"
AGY_CONTOUR_VAR = "AACP_CONTOUR"
AGY_VARS = (AGY_SESSION_VAR, AGY_CONTOUR_VAR, PARENT_VAR)
AGY_PRESENCE = ("antigravity-cli", "presence")
AGY_CONVERSATIONS = ("antigravity-cli", "conversations")
# Short-lived CLI subcommands that inspect or manage agy state rather than run a conversation.
AGY_HELPERS = frozenset({
    "usage", "models", "login", "logout", "update", "remote-control",
    "conversations", "help", "version", "auth",
})
# The temporary home of the panel's own one-shot runs (task summaries, turn
# checks) begins with this name; shown as a session, each would flash in the
# list and close with a false push.
AGY_ONE_SHOT = "aacp-summary-agy-"


def _agy_fill(data, found, model):
    """Returns the context fill fields of an agy row: fresher of holder usage_update and transcript."""
    heard = _heard(data) if data else None
    if heard and (not found["at"] or _epoch(heard["at"]) >= (_epoch(found["at"]) or 0)):
        tokens, limit, known, at, stale = heard["tokens"], heard["limit"], heard["limit"] > 0, heard["at"], False
    else:
        tokens, limit, known, at = found["tokens"], found["limit"], found["limitKnown"], found["at"]
        stale = bool(found.get("stale"))
    if not limit and model:
        mlimit, mknown = models.limit_for(model)
        if mknown:
            limit, known = mlimit, True
    out = {
        "tokens": tokens, "limit": limit,
        "pct": round(tokens / limit * 100, 1) if limit else 0.0,
        "limitKnown": known, "lastRequestAt": at or None,
    }
    if not at:
        out["noRequests"] = True
    if stale:
        out["stale"] = True
    if found.get("lastTurnAt"):
        out["lastTurnAt"] = found["lastTurnAt"]
    return out


def agy_row(data, waits=None):
    """Returns the snapshot row of an agy session held on ACP by a live holder."""
    sid = data["sessionId"]
    name = data.get("name") if isinstance(data.get("name"), str) and data["name"] else f"agy-{sid[-8:]}"
    agy_home = data.get("agyHome") if isinstance(data.get("agyHome"), str) else ""
    contour = (data.get("contour") if isinstance(data.get("contour"), str) and data["contour"]
               else (contours.agy_contour(agy_home) if agy_home else ""))
    transcript = data.get("transcript") if isinstance(data.get("transcript"), str) else ""
    path = transcript if transcript and os.path.isfile(transcript) else agy_chat.transcript_path(sid, contour)
    found = (agy_chat.context(path) if path else None) or {
        "tokens": 0, "limit": 0, "limitKnown": False, "at": "", "lastTurnAt": "",
        "model": "", "effort": "", "stale": False, "busy": False,
    }
    held_model = data.get("model") if isinstance(data.get("model"), str) and data["model"] else ""
    held_effort = data.get("effort") if isinstance(data.get("effort"), str) and data["effort"] else ""
    model = held_model or found["model"]
    # Models like Orchestrator omit thought_level; do not inherit an old turn's effort
    # when the holder explicitly names the active model without an effort.
    effort = held_effort if held_effort else ("" if held_model else found["effort"])
    cwd = data.get("cwd") if isinstance(data.get("cwd"), str) else ""

    proto = data.get("protocol")
    row = {
        "session": name, "sessionId": sid, "cwd": cwd,
        "profile": contour, "agent": AGY, "transport": "stream", "agyHome": agy_home,
        "holderProtocol": proto if isinstance(proto, int) and not isinstance(proto, bool) and proto > 0 else 0,
        "model": model, "effort": effort,
        "startedAt": data.get("started") or None,
        **_agy_fill(data, found, model),
    }
    if isinstance(data.get("switchedFrom"), str) and data["switchedFrom"]:
        row["switchedFrom"] = data["switchedFrom"]
    if isinstance(data.get("switchedAt"), str) and data["switchedAt"]:
        row["switchedAt"] = data["switchedAt"]
    pid = data.get("pid")
    if isinstance(pid, int) and not isinstance(pid, bool) and pid > 0:
        start = proc_start(pid)
        if start:
            row["openedKey"] = f"process-{pid}-{start}"
    parent = data.get("parent")
    if isinstance(parent, str) and parent:
        row["parent"] = {"session": parent}
    if isinstance(data.get("mode"), str) and data["mode"]:
        row["mode"] = data["mode"]
    # The holder's title is the one agy makes up from the first prompt, not a
    # name: the session reads by the name the panel gave it, as a claude one does.
    if isinstance(data.get("agentVersion"), str) and data["agentVersion"]:
        row["version"] = data["agentVersion"]
    if isinstance(data.get("compacting"), str) and data["compacting"]:
        row["compacting"] = data["compacting"]
    if isinstance(data.get("limitHit"), str) and data["limitHit"]:
        row["limitHit"] = {"at": data["limitHit"], "window": ""}
    queued = data.get("queue")
    if isinstance(queued, int) and not isinstance(queued, bool) and queued > 0:
        row["queued"] = queued
    config_dir = _account(contour, agy_home)
    if config_dir:
        row["configDir"] = config_dir
    role = roles.of(agy_home, cwd, name)
    if role:
        row["role"] = role
    pinned = pins.of(agy_home, cwd, name)
    if pinned:
        row["pinnedAt"] = pinned
    checklist = checklists.of(agy_home, cwd, name, sid=sid)
    if checklist:
        row["checklist"] = checklist
    ask = data.get("ask")
    if isinstance(ask, dict) and isinstance(ask.get("questions"), list) and ask["questions"]:
        first = ask["questions"][0] if isinstance(ask["questions"][0], dict) else {}
        row["ask"] = {
            "header": first.get("header") or "",
            "text": first.get("text") or "",
            "count": len(ask["questions"]),
            "at": ask.get("at") or "",
            "toolUseId": ask.get("toolUseId") or "",
        }
    wait = held.waiting_for(data)
    if wait:
        row["status"] = "waiting"
        row["waitingFor"] = wait
        asked = held.permission_of(data)
        if asked:
            perm = {"tool": agy_chat.permission_label(asked[0]), "head": ""}
            if asked[1]:
                perm["use"] = asked[1]
            row["permission"] = perm
    else:
        row["status"] = "busy" if data.get("busy") is True else "idle"
    born = started_at(pid) if isinstance(pid, int) and not isinstance(pid, bool) and pid > 0 else None
    return _with_agy_work(row, path, born, waits, bg_clear=held.agy_bg_clear(data))


def _with_agy_work(row, path, born, waits=None, bg_clear=None):
    """Counts live agy background commands, alarms and native subagents into row['work']."""
    busy = agy_state.SHARED.of(path, born=born, bg_clear=bg_clear) if path else None
    checklist = checklists.fresher(row.get("checklist"), (busy or {}).get("checklist"))
    if checklist:
        row["checklist"] = checklist
    live_tasks = [t for t in (busy or {}).get("tasks", []) if not t.get("done")]
    running_tasks = [t for t in live_tasks if t.get("kind") not in ALARMS]
    active_agents = [a for a in (busy or {}).get("agents", []) if a.get("status") == ACTIVE]
    tasks = len(live_tasks)
    agents = len(active_agents)
    wakes = sum(1 for t in live_tasks if t.get("kind") in ALARMS)
    counts = {k: v for k, v in (waits or {}).items() if k in ("observers", "alarms") and v}
    if tasks or agents or counts:
        work = {"tasks": tasks, "agents": agents, **counts}
        if wakes:
            work["wakes"] = wakes
        names = work_names(running_tasks, active_agents, observers=(waits or {}).get("observerNames") or ())
        if names:
            work["names"] = names
        row["work"] = work
    # agy keeps the ACP turn open while its own background commands or native
    # subagents run, long after the model's final reply. Mark the turn over
    # once the latest transcript step is a reply with no tool calls and live
    # agy work (not just alarms or panel observers) is what holds it busy.
    if row.get("status") == "busy" and (busy or {}).get("replied") and (tasks - wakes > 0 or agents > 0):
        row["turnOver"] = True
    return row


def agy_born(sid):
    """Returns when the live agy process holding conversation sid started, in epoch seconds, or None."""
    if not sid:
        return None
    data = held.summary(sid)
    if isinstance(data, dict) and data.get("agent") == AGY:
        pid = data.get("pid")
        if isinstance(pid, int) and not isinstance(pid, bool) and pid > 0:
            return started_at(pid)
    proc = agy_tmux_by_session(sid)
    if proc:
        return proc.get("born")
    for proc in agy_processes():
        if proc["sessionId"] == sid:
            return proc.get("born")
    return None


def _agy_flag(args, *flags):
    """Returns the value of the first matching flag in args, or empty."""
    for i, arg in enumerate(args):
        for flag in flags:
            if arg.startswith(flag + "="):
                return arg[len(flag) + 1:]
            if arg == flag and i + 1 < len(args):
                return args[i + 1]
    return ""


def _agy_panel_tmux_proc(pid, held_pids):
    """Returns the descriptor of a panel-launched interactive agy running in tmux, or None.

    Panel tmux launches exec agy directly from tmux's pane command, so agy is a
    direct child of a panel-reachable tmux server and carries AACP_SESSION in its
    environment. Requiring the direct tmux server parent prevents a child agy
    spawned by a shell tool inside a session from hijacking its parent's name.
    """
    if pid in held_pids or _comm(pid) != AGY:
        return None
    try:
        if os.stat(f"{PROC}/{pid}").st_uid != os.getuid():
            return None
    except OSError:
        return None
    args = proc_args(pid)[1:]
    sub = _agy_subcommand(args)
    if sub in AGY_HELPERS or sub == "acp":
        return None
    ppid = parent_pid(pid)
    if not ppid or _comm(ppid) != TMUX_SERVER or tmux_server(ppid) not in PANEL_SERVERS:
        return None
    env = _environ(pid, AGY_VARS)
    name = (env.get(AGY_SESSION_VAR) or "").strip()
    if not name:
        return None
    p_cwd = proc_cwd(pid)
    home = _agy_dir_arg(args, p_cwd)
    contour = (env.get(AGY_CONTOUR_VAR) or "").strip() or contours.agy_contour(home)
    convs = _agy_conversations(pid, home)
    sid = convs[0] if convs else ""
    if not sid:
        cand = _agy_flag(args, *AGY_CONV_FLAGS)
        if chat.UUID_RE.match(cand):
            sid = cand
    transcript = agy_chat.transcript_of(home, sid) if sid else ""
    has_transcript = bool(transcript) and os.path.isfile(transcript)
    db = os.path.join(home, "antigravity-cli", "conversations", f"{sid}.db") if sid else ""
    meta = agy_archive.metadata(db) if db and os.path.isfile(db) else {}
    return {
        "pid": pid, "procStart": proc_start(pid), "name": name,
        "home": home, "contour": contour, "sessionId": sid,
        "transcript": transcript if has_transcript else "",
        "cwd": meta.get("cwd") or p_cwd, "born": started_at(pid),
        "startModel": _agy_flag(args, "--model"),
        "startEffort": _agy_flag(args, "--effort"),
        "remoteControl": "--remote-control" in args,
        "envParent": (env.get(PARENT_VAR) or "").strip(),
    }


def agy_tmux_processes():
    """Returns panel-launched interactive agy sessions running in tmux."""
    if not contours.served(AGY):
        return []
    cache = pass_cache()
    key = ("agy_tmux", PROC)
    if cache is not None and key in cache:
        return cache[key]
    held_pids = {d.get("pid") for d in held.agy_sessions() if isinstance(d.get("pid"), int)}
    out = []
    for pid in _pids_by_comm()[AGY]:
        found = _agy_panel_tmux_proc(pid, held_pids)
        if found is not None:
            out.append(found)
    if cache is not None:
        cache[key] = out
    return out


def agy_tmux_by_session(sid):
    """Returns the panel tmux agy descriptor matching conversation sid, or None."""
    if not sid:
        return None
    for proc in agy_tmux_processes():
        if proc["sessionId"] == sid:
            return proc
    return None


def agy_tmux_row(proc, waits=None):
    """Returns the snapshot row of a panel-launched agy session running in tmux."""
    sid = proc["sessionId"]
    name = proc["name"]
    agy_home = proc["home"]
    contour = proc["contour"]
    cwd = proc["cwd"]
    transcript = proc["transcript"]
    found = (agy_chat.context(transcript) if transcript else None) or {
        "tokens": 0, "limit": 0, "limitKnown": False, "at": "", "lastTurnAt": "",
        "model": "", "effort": "", "stale": False, "busy": False,
    }
    start_model, start_effort = agy_chat.split_model(proc["startModel"])
    model = found["model"] or start_model
    effort = found["effort"] or proc["startEffort"] or start_effort

    row = {
        "session": name, "sessionId": sid, "cwd": cwd,
        "profile": contour, "agent": AGY, "transport": "tmux", "agyHome": agy_home,
        "model": model, "effort": effort,
        "startedAt": _iso(proc["born"]),
        **_agy_fill(None, found, model),
    }
    if proc["procStart"]:
        row["openedKey"] = f"process-{proc['pid']}-{proc['procStart']}"
    # Interactive agy switches permission modes in place (e.g. Shift+Tab from
    # --mode plan to ask) without changing argv; leave mode unset so the UI
    # reads the live screen mode from /api/session/models instead of stale flags.
    if proc["remoteControl"]:
        row["remoteControl"] = True
    parent = held.process_parent(proc["pid"], proc["procStart"])
    if parent is None:
        parent = proc["envParent"]
    if parent:
        row["parent"] = {"session": parent}
    config_dir = _account(contour, agy_home)
    if config_dir:
        row["configDir"] = config_dir
    role = roles.of(agy_home, cwd, name)
    if role:
        row["role"] = role
    pinned = pins.of(agy_home, cwd, name)
    if pinned:
        row["pinnedAt"] = pinned
    checklist = checklists.of(agy_home, cwd, name, sid=sid)
    if checklist:
        row["checklist"] = checklist
    ask = agy_chat.pending_ask(transcript) if transcript else None
    if ask and ask.get("questions"):
        first = ask["questions"][0]
        row["ask"] = {
            "header": first.get("header") or "",
            "text": first.get("text") or "",
            "count": len(ask["questions"]),
            "at": ask.get("at") or "",
            "toolUseId": ask.get("toolUseId") or "",
        }
        row["status"] = "waiting"
        row["waitingFor"] = "input needed"
    else:
        row["status"] = "busy" if found["busy"] else "idle"
    return _with_agy_work(row, transcript, proc.get("born"), waits)


def agy_sessions(held_by=None):
    """Returns the rows of live panel agy sessions (ACP holders and panel tmux)."""
    rows = [agy_row(data, (held_by or {}).get(data["sessionId"])) for data in held.agy_sessions()]
    for proc in agy_tmux_processes():
        rows.append(agy_tmux_row(proc, (held_by or {}).get(proc["sessionId"])))
    return rows


def _agy_dir_arg(args, cwd):
    """Returns the --gemini_dir / --gemini-dir home of an agy process, defaulting to ~/.gemini."""
    found = ""
    for i, arg in enumerate(args):
        for flag in AGY_DIR_FLAGS:
            if arg.startswith(flag + "="):
                found = arg[len(flag) + 1:]
                break
            if arg == flag and i + 1 < len(args):
                found = args[i + 1]
                break
        if found:
            break
    if not found:
        return os.path.normpath(os.path.expanduser(contours.AGY_HOME))
    expanded = os.path.expanduser(found)
    if not os.path.isabs(expanded) and cwd and os.path.isabs(cwd):
        expanded = os.path.join(cwd, expanded)
    return os.path.normpath(expanded)


def _lock_has_pid(path, pid):
    """Reports whether a presence lock file names pid as its owner."""
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            raw = f.read(1024).strip()
    except OSError:
        return False
    if not raw:
        return False
    if raw.isdigit():
        return int(raw) == pid
    try:
        data = json.loads(raw)
    except ValueError:
        return False
    return isinstance(data, dict) and data.get("pid") == pid


def _agy_subcommand(args):
    """Returns the first positional subcommand of an agy invocation, or empty."""
    skip_next = False
    for arg in args:
        if skip_next:
            skip_next = False
            continue
        if arg in AGY_DIR_FLAGS:
            skip_next = True
            continue
        if arg.startswith("-"):
            continue
        return arg
    return ""


def _agy_conversations(pid, home):
    """Returns the conversation UUIDs held by an external agy process.

    Interactive agy uses presence/<uuid>.lock, while agy acp keeps
    conversations/<uuid>.db open without writing a presence lock; both are
    recognised from /proc/<pid>/fd, with a fallback to pid-bearing lock files.
    """
    presence = os.path.join(home, *AGY_PRESENCE)
    presence_dirs = {os.path.normpath(presence), os.path.realpath(presence)}
    convs = os.path.join(home, *AGY_CONVERSATIONS)
    conv_dirs = {os.path.normpath(convs), os.path.realpath(convs)}
    found = []
    for path in _open_files(pid):
        folder, name = os.path.split(path)
        folders = {os.path.normpath(folder), os.path.realpath(folder)}
        sid = ""
        if name.endswith(".lock") and folders & presence_dirs:
            sid = name[:-len(".lock")]
        elif name.endswith(".db") and folders & conv_dirs:
            sid = name[:-len(".db")]
        if sid and chat.UUID_RE.match(sid) and sid not in found:
            found.append(sid)
    if found:
        return sorted(found)
    try:
        names = sorted(os.listdir(presence))
    except OSError:
        return []
    for name in names:
        if not name.endswith(".lock"):
            continue
        sid = name[:-len(".lock")]
        if chat.UUID_RE.match(sid) and _lock_has_pid(os.path.join(presence, name), pid):
            found.append(sid)
    return found


def _agy_process(pid, held_pids, held_sids):
    """Returns descriptors of external agy conversations run by pid, empty for any other process."""
    if pid in held_pids or _comm(pid) != AGY:
        return []
    try:
        if os.stat(f"{PROC}/{pid}").st_uid != os.getuid():
            return []
    except OSError:
        return []
    args = proc_args(pid)[1:]
    if _agy_subcommand(args) in AGY_HELPERS:
        return []
    p_cwd = proc_cwd(pid)
    home = _agy_dir_arg(args, p_cwd)
    if os.path.basename(os.path.dirname(home)).startswith(AGY_ONE_SHOT):
        return []
    out = []
    for sid in _agy_conversations(pid, home):
        if sid in held_sids:
            continue
        transcript = agy_chat.transcript_of(home, sid)
        db = os.path.join(home, "antigravity-cli", "conversations", f"{sid}.db")
        has_transcript = os.path.isfile(transcript)
        has_db = os.path.isfile(db)
        if not has_transcript and not has_db:
            continue
        meta = agy_archive.metadata(db) if has_db else {}
        out.append({
            "pid": pid, "home": home, "contour": contours.agy_contour(home),
            "sessionId": sid, "transcript": transcript if has_transcript else "",
            "cwd": meta.get("cwd") or p_cwd, "born": started_at(pid),
        })
    return out


def agy_processes():
    """Returns external agy conversations of the current user not held by any live holder or panel tmux."""
    if not contours.served(AGY):
        return []
    live_held = held.agy_sessions()
    held_pids = {d.get("pid") for d in live_held if isinstance(d.get("pid"), int)}
    held_sids = {d.get("sessionId") for d in live_held if isinstance(d.get("sessionId"), str)}
    for proc in agy_tmux_processes():
        held_pids.add(proc["pid"])
        if proc["sessionId"]:
            held_sids.add(proc["sessionId"])
    return [found for pid in _pids_by_comm()[AGY] for found in _agy_process(pid, held_pids, held_sids)]


def live_agy_transcript(sid, contour=None):
    """Returns the transcript_full.jsonl of a live agy session or its subagent in a custom home."""
    procs = agy_tmux_processes() + agy_processes()
    for proc in procs:
        if proc["sessionId"] == sid and (not contour or proc["contour"] == contour):
            return proc["transcript"]
    seen_homes = set()
    homes = [(d.get("contour") or "", d.get("agyHome") or "") for d in held.agy_sessions()]
    homes += [(p.get("contour") or "", p.get("home") or "") for p in procs]
    for c, home in homes:
        if not home or home in seen_homes or (contour and c != contour):
            continue
        seen_homes.add(home)
        cand = agy_chat.transcript_of(home, sid)
        if os.path.isfile(cand):
            return cand
    return ""


def _outside_parent(pid, owners):
    """Returns the nearest live session up pid's parent chain, or None."""
    if not pid or not owners:
        return None
    seen = set()
    at = parent_pid(pid)
    while at and at > 1 and at not in seen:
        seen.add(at)
        owner = owners.get(at)
        if owner:
            return dict(owner)
        at = parent_pid(at)
    return None


def agy_own_row(proc, owners=None):
    """Returns a read-only outside row for an external agy process."""
    sid = proc["sessionId"]
    found = (agy_chat.context(proc["transcript"]) if proc["transcript"] else None) or {
        "tokens": 0, "limit": 0, "limitKnown": False, "at": "", "lastTurnAt": "",
        "model": "", "effort": "", "stale": False, "busy": False,
    }
    row = {
        "session": f"agy-{sid[-8:]}", "sessionId": sid, "cwd": proc["cwd"],
        "profile": proc["contour"], "agent": AGY, "outside": True, "agyHome": proc["home"],
        "model": found["model"], "effort": found["effort"], "startedAt": _iso(proc["born"]),
        "status": "busy" if found["busy"] else "idle",
        **_agy_fill(None, found, found["model"]),
    }
    start = proc_start(proc["pid"])
    if start:
        row["openedKey"] = f"process-{proc['pid']}-{start}"
    title = held.given_name(sid)
    if title:
        row["title"] = title
    parent = _outside_parent(proc["pid"], owners)
    if parent:
        row["parent"] = parent
    config_dir = _account(proc["contour"], proc["home"])
    if config_dir:
        row["configDir"] = config_dir
    return _with_agy_work(row, proc["transcript"], proc.get("born"))


def agy_own_rows(procs, owners=None):
    """Returns read-only outside rows for every external agy process."""
    return [agy_own_row(proc, owners) for proc in procs]


def sessions():
    """Returns the live sessions as {"sessions": [...], "notes": [], "codex": [...], "agy": [...]}, the fullest first.

    The codex processes no executor follows go along: the runs of codex a
    session started ride on its row under codexRuns, for the reader of its
    state to take off, and the rest are rows of their own under codex. External
    agy processes no holder keeps go under agy as read-only outside rows.
    """
    with snapshot():
        lives = live_sessions()
        owners = {live["pid"]: {"session": live["name"], "sessionId": live["sessionId"]}
                  for live in lives if live.get("pid")}
        procs = codex_live(lives)
        runs = codex_runs(procs)
        agy_procs = agy_processes()
        rows = []
        for live in lives:
            row = _row(live)
            row.update(lineage(live.get("pid"), owners))
            if live.get("transport") == "bg":
                row.update(claude_bg.row(live))
            if runs.get(live["sessionId"]):
                row["codexRuns"] = runs[live["sessionId"]]
            rows.append(row)
        rows.sort(key=lambda r: -r["pct"])
        return {"sessions": rows, "notes": [], "codex": codex_own_rows(procs),
                "agy": agy_own_rows(agy_procs, owners),
                "accountRuns": codex_account_runs(procs)}
