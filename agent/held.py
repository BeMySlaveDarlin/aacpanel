#!/usr/bin/env python3
"""Sessions of the panel held on the stream protocol.

A `claude -p` is a run of its own — a one-off question, an SDK reviewer, a
script — unless a holder keeps it: then it is a session of the panel, kept on
the stream instead of in a terminal. The holder's state file names the
conversation and the pid of its claude, and says what a person is waited for
by the names of the tools, never by their text.
"""
import contextlib
import hashlib
import json
import os
import threading

import contours
import paths

_snapshot = threading.local()


def stream_dir():
    """Returns where the holders keep their state files: the owner's runtime directory."""
    base = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"
    return os.path.join(base, "aacpanel-stream")


def named(sid):
    """Reports whether a conversation id names a file of its own and nothing outside the directory."""
    return isinstance(sid, str) and bool(sid) and "/" not in sid and not sid.startswith(".")


def _read_summary(sid, pid=None):
    """Reads one holder state file from disk, or returns None when not live."""
    if not named(sid):
        return None
    try:
        with open(os.path.join(stream_dir(), sid + ".json"), encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return None
    if not isinstance(data, dict) or data.get("sessionId") != sid:
        return None
    if pid and data.get("pid") != pid:
        return None
    holder = data.get("holder")
    if isinstance(holder, bool) or not isinstance(holder, int) or holder <= 0:
        return None
    if not os.path.exists(f"/proc/{holder}"):
        return None
    return data


def _scan_stream_dir():
    """Reads every live holder state file in stream_dir() once, keyed by sessionId."""
    try:
        names = sorted(os.listdir(stream_dir()))
    except OSError:
        return {}
    out = {}
    for name in names:
        if not name.endswith(".json"):
            continue
        sid = name[:-len(".json")]
        data = summary(sid)
        if data is not None:
            out[sid] = data
    return out


@contextlib.contextmanager
def snapshot():
    """Reads stream_dir() once and serves holder lookups from memory for one census tick."""
    if getattr(_snapshot, "holders", None) is not None:
        yield
        return
    _snapshot.holders = _scan_stream_dir()
    try:
        yield
    finally:
        _snapshot.holders = None


def summary(sid, pid=None):
    """Returns the holder's state of a conversation, or None when no live holder keeps it.

    With a pid, the claude the holder keeps has to be that one: another
    process claiming the conversation is not its session.
    """
    holders = getattr(_snapshot, "holders", None)
    if holders is not None:
        data = holders.get(sid) if named(sid) else None
        if data is None:
            return None
        if pid and data.get("pid") != pid:
            return None
        return data
    return _read_summary(sid, pid)


def claude_by_pid():
    """Returns live claude stream holders keyed by child pid."""
    holders = getattr(_snapshot, "holders", None)
    if holders is None:
        holders = _scan_stream_dir()
    out = {}
    for data in holders.values():
        if data.get("agent"):
            continue
        pid = data.get("pid")
        if isinstance(pid, int) and not isinstance(pid, bool) and pid > 0:
            out[pid] = data
    return out


def summary_by_pid(pid):
    """Returns the claude stream holder's state keeping pid, or None.

    After /clear inside the same process, the holder moves its state file to
    the new conversation id ahead of (or independently of) Claude's session file.
    """
    if isinstance(pid, bool) or not isinstance(pid, int) or pid <= 0:
        return None
    holders = getattr(_snapshot, "holders", None)
    if holders is not None:
        for data in holders.values():
            if not data.get("agent") and data.get("pid") == pid:
                return data
        return None
    try:
        names = sorted(os.listdir(stream_dir()))
    except OSError:
        return None
    for name in names:
        if not name.endswith(".json"):
            continue
        data = summary(name[:-len(".json")], pid)
        if data is not None and not data.get("agent"):
            return data
    return None


def codex_threads():
    """Returns the state of every codex thread a live executor follows.

    The executor writes a file for a thread beside the holders' files, with
    no process of its own: the holder it names is the executor, and a file
    whose executor is gone is a thread nobody follows any more.
    """
    holders = getattr(_snapshot, "holders", None)
    if holders is None:
        holders = _scan_stream_dir()
    return [data for data in holders.values() if data.get("agent") == "codex"]


def codex_ask(sid):
    """Returns the question or the form a codex thread waits on, as the executor keeps it, or None.

    The executor writes it into the state file of the thread in the shape the
    panel keeps a question of claude's in: the questions with their options,
    and the id an answer names.
    """
    data = summary(sid)
    if not isinstance(data, dict) or data.get("agent") != "codex":
        return None
    ask = data.get("ask")
    if not isinstance(ask, dict) or not isinstance(ask.get("questions"), list) or not ask["questions"]:
        return None
    return ask


def agy_sessions():
    """Returns the state of every agy session a live holder keeps.

    Each agy session runs under its own holder process, which writes a state
    file beside the claude holders' files with agent "agy". A file whose
    holder is gone is a session nobody holds any more.
    """
    holders = getattr(_snapshot, "holders", None)
    if holders is None:
        holders = _scan_stream_dir()
    return [data for data in holders.values() if data.get("agent") == "agy"]


def agy_ask(sid):
    """Returns the question an agy session waits on, as its holder keeps it, or None.

    The holder writes an open ask_question into the state file in the shape the
    panel keeps a question of claude's in: the questions with their options,
    and the id an answer names.
    """
    data = summary(sid)
    if not isinstance(data, dict) or data.get("agent") != "agy":
        return None
    ask = data.get("ask")
    if not isinstance(ask, dict) or not isinstance(ask.get("questions"), list) or not ask["questions"]:
        return None
    return ask


def agy_bg_clear(data):
    """Returns when an agy holder last observed zero non-MCP child processes, or None."""
    if not isinstance(data, dict) or data.get("agent") != "agy":
        return None
    procs = data.get("bgProcs")
    if isinstance(procs, bool) or not isinstance(procs, int) or procs != 0:
        return None
    clear_at = data.get("bgClearAt")
    return clear_at if isinstance(clear_at, str) and clear_at else None


def agy_bg_clear_of(sid, pid=None):
    """Returns when sid's live agy holder last observed zero non-MCP child processes, or None."""
    return agy_bg_clear(summary(sid, pid))


def codex_limits():
    """Returns the rate limits of the codex accounts, by contour, as live executors last heard them.

    The executor keeps a file per contour beside the state files of the
    threads; a file outlives its executor, and its time says how old it is.
    It outlives the choice that took codex off as well: a host that does not
    serve codex has none.
    """
    if not contours.served("codex"):
        return []
    return by_contour(os.path.join(stream_dir(), "codex-limits"))


def agy_limits():
    """Returns agy's quota as the executor last read it with the host's sign-in, or None before it has.

    agy signs in once on the host, in the Secret Service of its desktop, and
    every home of agy reads the quota of that sign-in: the executor keeps one
    file of it beside the limits of codex, named by the sign-in. It says
    whether the host is signed in at all, and the share used of each window
    as the snapshot of claude's limits does. A host that does not serve agy
    has none.
    """
    if not contours.served("agy"):
        return None
    try:
        with open(os.path.join(stream_dir(), "agy-limits", "host.json"), encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return None
    if not isinstance(data, dict) or not isinstance(data.get("signedIn"), bool):
        return None
    return data


def codex_account_limits(contour, account):
    """Returns the rate limits of the codex account of a working contour, as live executors last heard them, or None.

    The link of the account's home keeps them beneath the contour's
    directory, by the account's name: they are the account's, not the
    contour's, and by_contour does not see them.
    """
    try:
        with open(os.path.join(stream_dir(), "codex-limits", contour, account + ".json"), encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


def codex_releases():
    """Returns the release of codex the daemon of each codex home ran at its last handshake with an executor.

    Each beside the release the protocol was last checked against, which the
    executor knows from the reference it was built with: the service says
    once a release that the two differ. The file outlives the executor and a
    restart of the machine, since a daemon down or not dialled yet last ran
    what it says. It outlives the choice that took codex off as well: a host
    that does not serve codex has none.
    """
    if not contours.served("codex"):
        return []
    root = os.path.join(kept_dir(), "codex-release")
    out = by_contour(root)
    # The daemon of the home of an account of a working contour keeps its
    # file beneath the contour's directory, by the account's name.
    try:
        names = sorted(os.listdir(root))
    except OSError:
        return out
    for name in names:
        if named(name) and os.path.isdir(os.path.join(root, name)):
            out += by_contour(os.path.join(root, name))
    return out


def agy_releases():
    """Returns the release of agy each home's holder ran at its last ACP handshake.

    Mirrors codex_releases: each entry names its contour, running release and
    the contract reference release the holder was built with.
    """
    if not contours.served("agy"):
        return []
    root = os.path.join(kept_dir(), "agy-release")
    out = by_contour(root)
    try:
        names = sorted(os.listdir(root))
    except OSError:
        return out
    for name in names:
        if named(name) and os.path.isdir(os.path.join(root, name)):
            out += by_contour(os.path.join(root, name))
    return out


def by_contour(root):
    """Returns the files the executor keeps a contour each in a directory, every one naming its contour."""
    try:
        names = sorted(os.listdir(root))
    except OSError:
        return []
    out = []
    for name in names:
        if not name.endswith(".json") or name.startswith("."):
            continue
        try:
            with open(os.path.join(root, name), encoding="utf-8") as f:
                data = json.load(f)
        except (OSError, ValueError):
            continue
        if isinstance(data, dict) and isinstance(data.get("contour"), str) and data["contour"]:
            out.append(data)
    return out


def waiting_for(data):
    """Says what a held session waits on, in the words claude in a terminal uses for it.

    A question is input the session needs; anything else — a permission for a
    tool, a plan to approve — is a dialog. The screen already knows both.
    """
    tools = data.get("waiting") if isinstance(data, dict) else None
    if not isinstance(tools, list) or not tools:
        return None
    return "input needed" if "AskUserQuestion" in tools else "dialog open"


def asked_uses(data):
    """Returns the ids of the questions a held session waits on; empty when none or unnamed."""
    tools = data.get("waiting") if isinstance(data, dict) else None
    uses = data.get("waitingUses") if isinstance(data, dict) else None
    if not isinstance(tools, list) or not isinstance(uses, list) or len(uses) != len(tools):
        return set()
    return {use for tool, use in zip(tools, uses) if tool == "AskUserQuestion" and isinstance(use, str) and use}


def holds_ask(data, tool_use_id=""):
    """Reports whether a held session currently waits on AskUserQuestion, matching tool_use_id when named."""
    tools = data.get("waiting") if isinstance(data, dict) else None
    if not isinstance(tools, list) or "AskUserQuestion" not in tools:
        return False
    if not tool_use_id:
        return True
    uses = data.get("waitingUses")
    if not isinstance(uses, list) or len(uses) != len(tools):
        return True
    ask_uses = [use for tool, use in zip(tools, uses) if tool == "AskUserQuestion"]
    return any(not isinstance(use, str) or not use or use == tool_use_id for use in ask_uses)


def permission_of(data):
    """Returns the tool a held session asks a permission for and the id of its call, or None.

    The first request that is not a question: a question is input, and the
    rest wait one at a time. The id is empty when the holder named none —
    a holder older than the ids, or claude giving none. A codex thread's
    executor writes the flags of the thread when it holds no request, and a
    flag is no tool.
    """
    tools = data.get("waiting") if isinstance(data, dict) else None
    if not isinstance(tools, list):
        return None
    uses = data.get("waitingUses")
    uses = uses if isinstance(uses, list) and len(uses) == len(tools) else [""] * len(tools)
    for tool, use in zip(tools, uses):
        if not isinstance(tool, str) or not tool or tool == "AskUserQuestion" or tool.startswith("waitingOn"):
            continue
        return tool, use if isinstance(use, str) else ""
    return None


def kept_dir():
    """Returns where the holders keep what outlives them: what the transcript does not say."""
    return paths.stream_dir()


def kept(path):
    """Returns a list a holder kept, empty when there is none."""
    try:
        with open(path, encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return []
    return data if isinstance(data, list) else []


_traits = {}
_traits_key = None


def traits():
    """Returns what the holders learned of the models, by resolved id; empty when nothing yet.

    A property of the model, the same in every account: which efforts it takes and
    whether it has the auto mode. Read again only when the file changes.
    """
    global _traits, _traits_key
    path = os.path.join(kept_dir(), "traits.json")
    try:
        stat = os.stat(path)
        key = (stat.st_mtime_ns, stat.st_size)
    except OSError:
        return {}
    if key != _traits_key:
        try:
            with open(path, encoding="utf-8") as f:
                data = json.load(f)
        except (OSError, ValueError):
            data = None
        models = data.get("models") if isinstance(data, dict) else None
        _traits = models if isinstance(models, dict) else {}
        _traits_key = key
    return _traits


def named_path(sid):
    """Returns where the executor keeps the name the panel gave a codex thread."""
    return os.path.join(kept_dir(), "named", sid + ".json")


def given_name(sid):
    """Returns the name the panel gave a codex thread, as the executor keeps it, or empty."""
    if not named(sid):
        return ""
    try:
        with open(named_path(sid), encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return ""
    name = data.get("name") if isinstance(data, dict) else None
    return name.strip() if isinstance(name, str) else ""


def process_parent_path(pid):
    """Returns where the executor keeps the session a live claude was stood under after it started."""
    return os.path.join(kept_dir(), "process-parents", f"{pid}.json")


def process_parent(pid, start):
    """Returns the session a live claude process was stood under after it started.

    The environment of a running process does not change, so the executor
    keeps a parent set later in a file of the process. The file names the
    start of the process it was kept for: a pid used again by another process
    takes nothing over. Empty is a session taken from under its parent, which
    stands under none whatever its environment says; None is a process the
    executor kept no word of.
    """
    if not isinstance(pid, int) or pid <= 0 or not start:
        return None
    try:
        with open(process_parent_path(pid), encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return None
    if not isinstance(data, dict) or data.get("procStart") != start:
        return None
    session = data.get("session")
    return session if isinstance(session, str) else None


def withdrawn_path(sid):
    """Returns where the holder keeps the fingerprints of the messages taken back."""
    return os.path.join(kept_dir(), "withdrawn", sid + ".json")


def permits_path(sid):
    """Returns where the holder keeps the answers to the permissions of a conversation."""
    return os.path.join(kept_dir(), "permits", sid + ".json")


def permits(sid):
    """Returns the answers a person gave to the permissions of a conversation, by call.

    The transcript has the call and its result and nothing of the question
    between them: on the stream it is a request and a reply. The holder keeps
    no words of the call, only which it was and what was answered.
    """
    if not named(sid):
        return {}
    out = {}
    for entry in kept(permits_path(sid)):
        if (isinstance(entry, dict) and isinstance(entry.get("use"), str) and entry["use"]
                and entry.get("decision") in ("allow", "deny")):
            out[entry["use"]] = entry
    return out


def fingerprint(text):
    """Names a message without its words, the way the holder does."""
    return hashlib.sha256(text.strip().encode("utf-8")).hexdigest()[:32]


def queue(sid):
    """Returns the cancellable input from its owner, or None when it is unknown.

    Claude's summary carries only fingerprints; its transcript supplies the
    words. Codex has no rollout record until delivery, so its pending words
    come from the outbox the executor already keeps on disk.
    """
    data = summary(sid)
    if data is None:
        return None
    if data.get("agent") != "codex":
        messages = data.get("queued")
        if not isinstance(messages, list):
            return None
        if data.get("agent") == "agy":
            messages = agy_words(sid, messages)
        return {"messages": messages, "withdrawn": withdrawn(sid)}
    home = codex_home_name(data.get("contour"), data.get("codexHome"))
    if home is None:
        return None
    path = os.path.join(stream_dir(), "codex-outbox", *home.split("/"), sid + ".json")
    try:
        with open(path, encoding="utf-8") as f:
            outbox = json.load(f)
    except FileNotFoundError:
        outbox = {"queue": []}
    except (OSError, ValueError):
        return None
    waiting = outbox.get("queue") if isinstance(outbox, dict) else None
    if not isinstance(waiting, list):
        return None
    messages = []
    for row in waiting:
        if not isinstance(row, dict):
            continue
        text = row.get("text") or ""
        images = row.get("images") or []
        messages.append({"messageId": row.get("id") or "", "text": text,
                         "since": row.get("since") or "", "images": images})
    return {"messages": messages, "withdrawn": []}


def agy_words(sid, messages):
    """Gives each message of an agy holder's queue its words from the holder's queue file.

    agy writes nothing of a message into its transcript until a turn takes
    it, and the state file names it by fingerprint alone. Only messages the
    state file still queues take words: a file left by a holder that died
    speaks for no queue.
    """
    path = os.path.join(stream_dir(), "agy-outbox", sid + ".json")
    try:
        with open(path, encoding="utf-8") as f:
            outbox = json.load(f)
    except (OSError, ValueError):
        return messages
    rows = outbox.get("queue") if isinstance(outbox, dict) else None
    words = {row.get("id"): row.get("text") for row in rows or [] if isinstance(row, dict)}
    out = []
    for message in messages:
        text = words.get(message.get("messageId")) if isinstance(message, dict) else None
        out.append({**message, "text": text} if isinstance(text, str) else message)
    return out


def codex_home_name(contour, home):
    """Returns the name the executor keeps what it holds of a codex home by, or None for a contour that names no file.

    It is the contour, and for the home of an account of a working contour the
    account after it: a contour holds several of those, a daemon runs in each
    (internal/contours, CodexHome.Name). The home of an account is told by its
    place under the panel's root, where the executor builds it from the names;
    a directory the host lists stands under its contour wherever it lies.
    """
    if not named(contour):
        return None
    if not isinstance(home, str) or not os.path.isabs(home) or paths.layout() != 1:
        return contour
    home = os.path.normpath(home)
    parts = os.path.relpath(home, os.path.join(paths.root(), contours.CONTOURS)).split(os.sep)
    if len(parts) != 4 or parts[0] != contour or parts[1:3] != ["codex", "accounts"] or not contours.plain(parts[3]):
        return contour
    if any(os.path.normpath(d) == home for _, d in contours.listed_codex_homes()):
        return contour
    return contour + "/" + parts[3]


def withdrawn(sid):
    """Returns the fingerprints of the messages taken back from the queue, with repeats."""
    if not named(sid):
        return []
    return [x for x in kept(withdrawn_path(sid)) if isinstance(x, str)]


def mark_withdrawn(items, sid):
    """Marks the messages of a person that were taken back before the session read them.

    The transcript writes the same record for a message read and for one taken
    back, and the feed would show it as sent. A message sent twice and taken
    back once has only its first copy marked. A cut message needs the fingerprint
    its queue record kept before truncation; a partial text cannot identify it.
    """
    left = {}
    for mark in withdrawn(sid):
        left[mark] = left.get(mark, 0) + 1
    if not left:
        return items
    out = []
    for item in items:
        if item.get("role") == "me" and isinstance(item.get("text"), str):
            mark = item.get("fingerprint") or (fingerprint(item["text"]) if not item.get("cut") else None)
            if left.get(mark):
                left[mark] -= 1
                item = {**item, "state": "withdrawn"}
        out.append(item)
    return out


def programs():
    """Returns installed agent versions and the last update verdict kept by the executor."""
    out = {}
    for name in ("codex", "claude", "agy"):
        if not contours.served(name):
            continue
        try:
            with open(os.path.join(kept_dir(), "programs", name + ".json"), encoding="utf-8") as f:
                row = json.load(f)
        except (OSError, ValueError):
            continue
        if isinstance(row, dict):
            out[name] = row
    return out
