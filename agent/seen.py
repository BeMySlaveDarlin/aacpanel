#!/usr/bin/env python3
"""Whether a prompt landed in the conversation: a mark in, a fact out."""

import datetime
import json
import os
import socket
import threading

import agy_state
import chat
from chat import agy as agy_chat
import ctx
import held
from sesstate.background import ACTIVE

SOCKET_DIR = os.environ.get("AACP_SEEN_DIR", "/run/aacpanel-agent")
SOCKET_NAME = "seen.sock"

# The socket the executor asks on is bound by PID 1, by the socket unit
# aacpanel-agent@.socket, and handed over to the collector by this name. The
# executor runs in a user namespace of its own, and AppArmor on Ubuntu 23.10
# and later refuses it a connect to a socket bound from inside the mount
# namespace of a sandboxed unit, the collector's own. Not handed one — a test,
# a machine without the unit — the collector binds it itself, in SOCKET_DIR.
FD_NAME = "seen"

# The first descriptor systemd hands over (sd_listen_fds); a test hands over
# one of its own.
LISTEN_FDS_START = 3

MAX_REQUEST = 4096

MAX_MARK = 200

MAX_CHUNK = 4 << 20

MAX_PATHS = 64

# Bounds on the background work summary returned for agy_work so every reply
# stays well inside the executor's seen-socket read cap (4 KiB).
MAX_WORK_ITEMS = 6
MAX_WORK_TEXT = 80
MAX_WORK_BYTES = 120

# How much of the end of a conversation is read for whether its turn is over:
# the last word of the conversation is at the very end unless it is one huge
# answer.
TURN_TAIL = 512 << 10

CHIPS = ("[Image#", "[Pastedtext#")

# What the collector reads of a process for the executor, which cannot: the
# sandbox of its unit puts it in a user namespace of its own, and the kernel
# shows the environment and the working directory of a process only to a
# reader it would let trace it (internal/hostproc). Only the variables the
# executor places sessions and daemons by are read; the rest of an environment
# carries keys.
PROCESS_VARS = (
    "CLAUDE_CONFIG_DIR", "CLAUDE_JOB_DIR", "CODEX_HOME", "CODEX_THREAD_ID", "HOME",
    "AACP_SESSION", "AACP_CONTOUR", "AACP_PARENT", "AACP_MCP_OFF",
)

_paths = {}
_paths_lock = threading.Lock()

SESSIONS_WAKE = threading.Event()


def squeeze(text):
    """Returns the string without any whitespace."""
    return "".join(str(text or "").split())


def clip_work(text):
    """Returns one background task or subagent label clipped to fit a seen reply."""
    line = " ".join(str(text or "").split())
    if len(line) > MAX_WORK_TEXT:
        line = line[:MAX_WORK_TEXT - 1] + "…"
    raw = line.encode("utf-8")
    if len(raw) > MAX_WORK_BYTES:
        line = raw[:MAX_WORK_BYTES - 3].decode("utf-8", "ignore") + "…"
    return line


def content_text(raw):
    """Returns the text of a content field, however it arrived."""
    if isinstance(raw, str):
        return raw
    if not isinstance(raw, list):
        return ""
    out = []
    for block in raw:
        if isinstance(block, dict) and block.get("type") == "text":
            text = block.get("text")
            if isinstance(text, str):
                out.append(text)
    return "\n".join(out)


def own_words(record):
    """Returns the text of a human prompt and whether it was queued, or None."""
    if not isinstance(record, dict):
        return None
    kind = record.get("type")
    if kind == "queue-operation" and record.get("operation") == "enqueue":
        return content_text(record.get("content")), True
    if kind == "user":
        message = record.get("message")
        if not isinstance(message, dict):
            return None
        return content_text(message.get("content")), False
    return None


def ours(said, mark):
    """Reports whether this is the prompt that was sent, by its mark or by an attachment chip."""
    packed = squeeze(said)
    if not packed:
        return False
    if mark and mark in packed:
        return True
    return any(chip in packed for chip in CHIPS)


def scan(chunk, mark):
    """Returns whether the prompt was seen in the tail and whether it was queued."""
    seen = False
    queued = False
    for line in chunk.splitlines():
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            record = json.loads(line)
        except ValueError:
            continue
        said = own_words(record)
        if not said:
            continue
        text, in_queue = said
        if ours(text, mark):
            seen = True
            queued = queued or in_queue
    return seen, queued


def tail(path, pos):
    """Returns the tail of a file from a position: whole lines and how far it was read."""
    with open(path, "rb") as f:
        f.seek(pos)
        chunk = f.read(MAX_CHUNK)
    cut = chunk.rfind(b"\n")
    if cut < 0:
        return "", pos
    return chunk[:cut].decode("utf-8", "replace"), pos + cut + 1


def turn_ended(text):
    """Reports whether the session's own turn is over, by the last word of its conversation, or None.

    Claude keeps a session busy while an agent it sent off to work runs, long
    after the turn that sent it: the turn is over when the last word is an
    answer that ended it, and the reason an answer ended is written once it
    has. A prompt, the result of a call or the news of a task after it is a
    turn going on; the words of an agent are its own.
    """
    for line in reversed(text.splitlines()):
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            record = json.loads(line)
        except ValueError:
            continue
        if not isinstance(record, dict) or record.get("isSidechain"):
            continue
        if record.get("type") == "user":
            return False
        if record.get("type") == "assistant":
            message = record.get("message")
            return isinstance(message, dict) and message.get("stop_reason") == "end_turn"
    return None


def last_mode(text, since):
    """Returns the permission mode a session in tmux was last in, or "".

    Claude writes the mode as a record of its own, and a message a person sends
    may carry it too. Only a mode written since the session started counts
    (since, in epoch milliseconds): an older one was written by another process
    of the same conversation and says nothing of this one. The record of the
    mode carries no time, so it is dated by the nearest word before it that
    does.
    """
    found = None
    for line in reversed(text.splitlines()):
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            record = json.loads(line)
        except ValueError:
            continue
        if not isinstance(record, dict):
            continue
        mode = record.get("permissionMode")
        at = epoch_ms(record.get("timestamp"))
        if found is None and isinstance(mode, str) and mode:
            found = mode
        if found is not None and at is not None:
            return found if at >= since else ""
    return ""


def epoch_ms(stamp):
    """Returns an ISO timestamp as epoch milliseconds, or None."""
    if not isinstance(stamp, str) or not stamp:
        return None
    try:
        return int(datetime.datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp() * 1000)
    except ValueError:
        return None


def end_of(path):
    """Returns the whole lines at the end of a file."""
    with open(path, "rb") as f:
        size = f.seek(0, os.SEEK_END)
        f.seek(max(0, size - TURN_TAIL))
        chunk = f.read(TURN_TAIL)
    if size > TURN_TAIL:
        chunk = chunk[chunk.find(b"\n") + 1:]
    return chunk.decode("utf-8", "replace")


def locate(session):
    """Returns the conversation file for a uuid, remembering it for the time of sending."""
    with _paths_lock:
        known = _paths.get(session)
    if known and os.path.isfile(known):
        return known
    path = chat.transcript_path(session)
    with _paths_lock:
        if not path:
            _paths.pop(session, None)
        else:
            if len(_paths) >= MAX_PATHS:
                _paths.clear()
            _paths[session] = path
    return path


def about_process(request):
    """Returns a variable, working directory or agy conversations of the process the request names by its pid and start.

    The start is checked after the reading: a pid another process took
    meanwhile is not read for the one named.
    """
    pid = request.get("pid")
    if not isinstance(pid, int) or isinstance(pid, bool) or pid <= 0:
        return {"ok": False, "error": "the process is not named"}
    start = request.get("start")
    if not isinstance(start, str) or not start:
        return {"ok": False, "error": "the start of the process is not named"}
    ask = request.get("ask")
    if ask == "agy_conversations":
        convs = []
        if ctx._comm(pid) == ctx.AGY:
            args = ctx.proc_args(pid)[1:]
            if ctx._agy_subcommand(args) not in ctx.AGY_HELPERS:
                home = ctx._agy_dir_arg(args, ctx.proc_cwd(pid))
                convs = ctx._agy_conversations(pid, home)
        if ctx.proc_start(pid) != start:
            return {"ok": True, "found": False, "values": []}
        return {"ok": True, "found": bool(convs), "values": convs}
    if ask == "environ":
        name = request.get("name")
        if name not in PROCESS_VARS:
            return {"ok": False, "error": f"{name!r} is not a variable the collector reads"}
        value = ctx.proc_env(pid, name)
    else:
        value = ctx.proc_cwd(pid)
    if ctx.proc_start(pid) != start:
        return {"ok": True, "found": False, "value": ""}
    return {"ok": True, "found": bool(value), "value": value}


def answer(request):
    """Returns the reply to one request: the fact and nothing but the fact."""
    if request.get("ask") in ("environ", "cwd", "agy_conversations"):
        return about_process(request)
    if "wake" in request:
        if request != {"wake": "sessions"}:
            return {"ok": False, "error": "the wake request must name only sessions"}
        SESSIONS_WAKE.set()
        return {"ok": True}

    session = request.get("session")
    if not isinstance(session, str) or not session:
        return {"ok": False, "error": "the conversation is not named"}

    mark = request.get("mark")
    if mark is not None and not isinstance(mark, str):
        return {"ok": False, "error": "the mark is not a string"}
    mark = squeeze(mark)
    if len(mark) > MAX_MARK:
        return {"ok": False, "error": f"the mark is longer than {MAX_MARK} characters"}

    path = locate(session)
    if request.get("ask") == "mode":
        since = request.get("since")
        if not isinstance(since, int) or isinstance(since, bool) or since < 0:
            return {"ok": False, "error": "since is not a time"}
        if not path:
            return {"ok": True, "found": False, "mode": ""}
        try:
            return {"ok": True, "found": True, "mode": last_mode(end_of(path), since)}
        except OSError:
            return {"ok": True, "found": False, "mode": ""}
    if request.get("ask") == "turn":
        if not path:
            return {"ok": True, "found": False, "ended": False}
        try:
            ended = turn_ended(end_of(path))
        except OSError:
            return {"ok": True, "found": False, "ended": False}
        return {"ok": True, "found": ended is not None, "ended": bool(ended)}
    if request.get("ask") == "agy_work":
        if not path or not agy_chat.is_transcript(path):
            return {"ok": True, "found": False, "tasks": [], "taskCount": 0, "agents": [], "agentCount": 0}
        pid = request.get("pid")
        valid_pid = pid if isinstance(pid, int) and not isinstance(pid, bool) and pid > 0 else None
        born = (ctx.started_at(valid_pid) if valid_pid else None) or ctx.agy_born(session)
        found = agy_state.SHARED.of(path, born=born, bg_clear=held.agy_bg_clear_of(session, valid_pid))
        if found is None:
            return {"ok": True, "found": False, "tasks": [], "taskCount": 0, "agents": [], "agentCount": 0}
        tasks = [
            clip_work(t.get("text") or t.get("id") or "task")
            for t in found.get("tasks", [])
            if not t.get("done")
        ]
        agents = [
            clip_work(a.get("name") or a.get("id") or "subagent")
            for a in found.get("agents", [])
            if a.get("status") == ACTIVE
        ]
        return {
            "ok": True, "found": True,
            "tasks": tasks[:MAX_WORK_ITEMS], "taskCount": len(tasks),
            "agents": agents[:MAX_WORK_ITEMS], "agentCount": len(agents),
        }
    if not path:
        return {"ok": True, "found": False, "pos": 0, "seen": False, "queued": False}

    pos = request.get("pos")
    if not isinstance(pos, int) or isinstance(pos, bool) or pos < 0:
        try:
            size = os.path.getsize(path)
        except OSError:
            return {"ok": True, "found": False, "pos": 0, "seen": False, "queued": False}
        return {"ok": True, "found": True, "pos": size, "seen": False, "queued": False}

    try:
        chunk, pos = tail(path, pos)
    except OSError:
        return {"ok": True, "found": False, "pos": pos, "seen": False, "queued": False}
    seen, queued = scan(chunk, mark)
    return {"ok": True, "found": True, "pos": pos, "seen": seen, "queued": queued}


def handle(conn):
    """Serves one request and answers once."""
    with conn:
        try:
            conn.settimeout(5)
            raw = conn.recv(MAX_REQUEST)
            request = json.loads(raw.decode("utf-8"))
            if not isinstance(request, dict):
                raise ValueError("an object was expected")
            reply = answer(request)
        except (OSError, ValueError, UnicodeDecodeError) as e:
            reply = {"ok": False, "error": f"the request was not parsed: {e}"}
        try:
            conn.sendall(json.dumps(reply, ensure_ascii=False).encode("utf-8"))
        except OSError:
            pass


def handed():
    """The socket the socket unit bound and handed over to this process, or None.

    The variables of the handover go: a process the collector starts is not
    the one they were meant for.
    """
    env = os.environ
    pid, count, names = env.pop("LISTEN_PID", ""), env.pop("LISTEN_FDS", ""), env.pop("LISTEN_FDNAMES", "")
    if pid != str(os.getpid()) or not count.isdigit():
        return None
    names = names.split(":")[:int(count)]
    if FD_NAME not in names:
        return None
    return socket.socket(fileno=LISTEN_FDS_START + names.index(FD_NAME))


def listen():
    """The socket the socket unit handed over, or a 0600 one in its own directory."""
    sock = handed()
    if sock is not None:
        return sock
    os.makedirs(SOCKET_DIR, exist_ok=True)
    path = os.path.join(SOCKET_DIR, SOCKET_NAME)
    try:
        os.unlink(path)
    except FileNotFoundError:
        pass
    sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    sock.bind(path)
    os.chmod(path, 0o600)
    sock.listen(8)
    return sock


def worker():
    """Runs the delivery answering thread."""
    try:
        sock = listen()
    except OSError as e:
        print(f"aacpanel-agent: the delivery acknowledgement is unavailable, the socket did not come up: {e}", flush=True)
        return
    print(f"aacpanel-agent: acknowledging the delivery of replies on {sock.getsockname()}", flush=True)
    while True:
        try:
            conn, _ = sock.accept()
        except OSError:
            return
        threading.Thread(target=handle, args=(conn,), daemon=True).start()


if __name__ == "__main__":
    worker()
