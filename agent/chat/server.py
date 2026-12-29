"""Chat socket and its handles: one client, one request, one reply."""
import json
import os
import socket
import threading
import time

import agy_state
import archive
import asked
import briefs
import checklists
import codex_archive
import ctx
import held
import notes
import observers
import opened
import pages
import reviews
import sesstate

from . import agy as agy_chat
from .codex import is_rollout
from .disk import MAX_FILE, MAX_RAW, mentioned, read_file, read_raw, task_output
from .locate import subagent_path, transcript_contour, transcript_cwd, transcript_path
from .mail import agent_mail
from .repo import answer as repo_answer
from .taskstore import answer as taskstore_answer
from .search import refusal, search
from .spots import TEXT_ROLES, call, image, text as full_text
from .uploads import sent_as, upload, uploads_home, uploads_in
from .window import feed
from .waiting import cards as waiting_cards

import chat


# Project filters carry the map and the saved ownership of closed conversations.
MAX_REQUEST = 1024 * 1024


_archive = None


def archive_index():
    global _archive
    if _archive is None:
        _archive = archive.Index()
    return _archive


def observe_names():
    """Remembers the names of live sessions."""
    try:
        archive_index().observe()
    except OSError:
        pass


def answer(request):
    """Returns the reply to one request, with the addressee echoed back."""
    reply = _answer(request)
    sub = request.get("subagent")
    if isinstance(sub, str) and sub and isinstance(reply, dict) and reply.get("ok"):
        reply["subagent"] = sub
    return reply


def _answer(request):
    want_waiting = request.get("waiting")
    if isinstance(want_waiting, list):
        if len(want_waiting) > 32 or any(not isinstance(s, str) for s in want_waiting):
            return {"ok": False, "error": "waiting names at most 32 conversations"}
        found = {}
        for session in want_waiting:
            path = transcript_path(session, None)
            if path:
                try:
                    found[session] = waiting_cards(path)
                except OSError as e:
                    return {"ok": False, "error": f"the waiting cards were not read: {e}"}
        return {"ok": True, "waiting": found}

    if request.get("briefGuide") is True:
        return briefs.legacy_guide()

    want_tasks = request.get("taskStore")
    if isinstance(want_tasks, dict):
        return taskstore_answer(want_tasks)

    # Briefs are read here and written nowhere near here: publishing has a
    # socket of its own, which the service cannot reach at all.
    want_briefs = request.get("briefs")
    if isinstance(want_briefs, dict):
        session = want_briefs.get("session")
        return {"ok": True,
                "briefs": briefs.SHELF.cards(session=session if isinstance(session, str) and session else None)}

    want_brief = request.get("brief")
    if isinstance(want_brief, str) and want_brief:
        doc = briefs.SHELF.of(want_brief)
        if doc is None:
            return {"ok": False,
                    "error": "there is no brief under this name: it was either never published or has been swept"}
        return {"ok": True, "brief": doc}

    # A published page is read here for the same reason a brief is: the copy
    # arrives on a socket of its own, which the service cannot reach at all.
    # Removing a brief is asked for here, by the panel on behalf of the person
    # and by the publisher on behalf of a session. The rule differs between
    # them: a session names the directory it works in and may remove only the
    # documents of that directory, while the panel names none and removes what
    # the person is looking at.
    drop_brief = request.get("dropBrief")
    if isinstance(drop_brief, dict):
        brief_id = drop_brief.get("id")
        cwd = drop_brief.get("cwd")
        ok, why = briefs.SHELF.drop(
            brief_id if isinstance(brief_id, str) else "",
            cwd if isinstance(cwd, str) and cwd else None,
        )
        return {"ok": True, "dropped": brief_id} if ok else {"ok": False, "error": why}

    # The calls of the sessions are taken on a socket of their own, which the
    # service cannot reach; here the panel waits for the next one, and the
    # collector answers the moment it takes it.
    want_notes = request.get("notes")
    if isinstance(want_notes, dict):
        after = want_notes.get("after")
        if isinstance(after, bool) or not isinstance(after, int):
            after = None
        wait = want_notes.get("wait")
        if isinstance(wait, bool) or not isinstance(wait, (int, float)):
            wait = 0
        seq, standing = notes.BOARD.wait(after, wait)
        return {"ok": True, "notes": standing, "seq": seq}

    # Reading a repository is reading, and the service in the container has no
    # rights on the host: git runs here or nowhere.
    want_repo = request.get("repo")
    if isinstance(want_repo, dict):
        return repo_answer(want_repo)

    want_pages = request.get("pages")
    if isinstance(want_pages, dict):
        session = want_pages.get("session")
        return {"ok": True,
                "pages": pages.SHELF.cards(session=session if isinstance(session, str) and session else None)}

    want_page = request.get("page")
    if isinstance(want_page, str) and want_page:
        doc = pages.SHELF.of(want_page)
        if doc is None:
            return {"ok": False,
                    "error": "there is no copy of this page: it was published before the panel kept them, or has been swept"}
        return {"ok": True, "page": doc}

    # A reading of a branch is read here and written on a socket of its own,
    # which is where the panel hands one over: the shelf takes a reading from
    # one side only, and asking for one is not that side.
    want_reviews = request.get("reviews")
    if isinstance(want_reviews, dict):
        session = want_reviews.get("session")
        return {"ok": True,
                "reviews": reviews.SHELF.cards(session=session if isinstance(session, str) and session else None)}

    want_review = request.get("review")
    if isinstance(want_review, str) and want_review:
        doc = reviews.SHELF.of(want_review)
        if doc is None:
            return {"ok": False,
                    "error": "there is no reading under this name: it was either never sent or has been swept"}
        return {"ok": True, "review": doc}

    want_archive = request.get("archive")
    if isinstance(want_archive, dict):
        conversations = want_archive.get("conversations")
        if conversations is not None and (not isinstance(conversations, list) or len(conversations) > 2000
                or any(not isinstance(s, str) or not s or len(s) > 128 for s in conversations)):
            return {"ok": False, "error": "the archive accepts at most 2000 conversation ids"}
        try:
            page = archive_index().page(
                limit=want_archive.get("limit"),
                offset=want_archive.get("offset"),
                skip=want_archive.get("skip") or (),
                profile=want_archive.get("profile"),
                profiles=[p for p in (want_archive.get("profiles") or ())
                          if isinstance(p, str) and p],
                under=want_archive.get("under") if isinstance(want_archive.get("under"), str) else None,
                under_paths=want_archive.get("underPaths") if isinstance(want_archive.get("underPaths"), list) else None,
                exclude_paths=want_archive.get("excludePaths") if isinstance(want_archive.get("excludePaths"), list) else None,
                path_roots=want_archive.get("pathRoots") if isinstance(want_archive.get("pathRoots"), list) else None,
                project=want_archive.get("project") if isinstance(want_archive.get("project"), dict) else None,
                q=want_archive.get("q") if isinstance(want_archive.get("q"), str) else "",
                conversations=conversations,
            )
        except OSError as e:
            return {"ok": False, "error": f"the archive was not read: {e}"}
        return {"ok": True, "archive": page}

    want_names = request.get("sessionNames")
    if isinstance(want_names, dict):
        days = want_names.get("days", 7)
        if isinstance(days, bool) or not isinstance(days, int) or days < 1 or days > 30:
            return {"ok": False, "error": "sessionNames accepts days between 1 and 30"}
        try:
            rows = archive_index().recent_names(days=days)
        except OSError as e:
            return {"ok": False, "error": f"session names were not read: {e}"}
        return {"ok": True, "sessionNames": rows}

    session = request.get("session")
    profile = request.get("profile")

    sub = request.get("subagent")
    sub = sub if isinstance(sub, str) else ""

    if sub:
        path = subagent_path(session, sub, profile)
        if not path:
            return {"ok": False,
                    "error": "there is no feed of this agent on disk: it has either just started "
                             "and said nothing yet, or belongs to another conversation"}
    else:
        path = transcript_path(session, profile)
        if not path:
            return {"ok": False,
                    "error": "there is no transcript with this identifier on disk: "
                             "the conversation has either not started yet, or was deleted"}

    parent = request.get("parent")
    parent_dir = proved_parent_dir(path, parent, profile) if not sub else ""
    extra_dirs = (parent_dir,) if parent_dir else ()

    # A picture the panel sent is asked for by its name in the executor's
    # directory, and only a picture directly in it comes back; any other is
    # asked for by where it lies in the transcript.
    want = request.get("image")
    if isinstance(want, dict):
        sent = want.get("upload")
        try:
            if sent is not None:
                found = upload(sent)
            else:
                part = want.get("part")
                found = image(path, int(want.get("pos", -1)), int(want.get("index", -1)),
                              None if part is None else int(part), extra_dirs=extra_dirs)
        except (OSError, ValueError, TypeError) as e:
            return {"ok": False, "error": f"the attachment was not read: {e}"}
        if not found and sent is not None:
            return {"ok": False,
                    "error": "there is no picture under this name among the files the panel sent: "
                             "it was either swept, or is not a picture, or is over 4 MB or a HEIC "
                             "and came without a smaller copy"}
        if not found:
            return {"ok": False, "error": "there is no attachment at this position"}
        return {"ok": True, "session": session, **found}

    want = request.get("call")
    if isinstance(want, dict):
        try:
            found = call(path, int(want.get("pos", -1)), int(want.get("index", -1)))
        except (OSError, ValueError, TypeError) as e:
            return {"ok": False, "error": f"the call was not read: {e}"}
        if not found:
            return {"ok": False, "error": "there is no call at this position"}
        return {"ok": True, "session": session, **found}

    want = request.get("text")
    if isinstance(want, dict):
        role = want.get("role")
        head = want.get("head")
        at = want.get("at") or ""
        raw_pos = want.get("pos", -1)
        raw_nth = want.get("nth")
        if raw_nth is None:
            raw_nth = 0
        if isinstance(raw_pos, bool) or isinstance(raw_nth, bool):
            return {"ok": False, "error": "a position is a number"}
        if role not in TEXT_ROLES:
            return {"ok": False, "error": "only messages, thinking and plans can be read whole"}
        if not isinstance(head, str) or not head:
            return {"ok": False, "error": "the beginning of the text is required"}
        if not isinstance(at, str):
            return {"ok": False, "error": "the timestamp must be a string"}
        try:
            found = full_text(path, int(raw_pos), role, nth=int(raw_nth),
                              head=head, at=at, sidechain=bool(sub))
        except (OSError, ValueError, TypeError) as e:
            return {"ok": False, "error": f"the text was not read: {e}"}
        if not found:
            return {"ok": False, "error": "the text is no longer at this position — refresh the conversation"}
        return {"ok": True, "session": session, **found}

    want = request.get("task")
    if isinstance(want, dict):
        try:
            task_id = str(want.get("id") or "")
            if agy_chat.is_transcript(path):
                found = agy_state.task_output(path, task_id)
            else:
                found = task_output(session, transcript_cwd(path), task_id)
        except OSError as e:
            return {"ok": False, "error": f"the task output was not read: {e}"}
        if found is None:
            return {"ok": False,
                    "error": "there is no output of this task on disk: it has either written "
                             "nothing yet, or its directory is already gone"}
        return {"ok": True, "session": session, **found}

    # The log of an observer lies with the executor, not with the
    # conversation, and is read only for the conversation that started it.
    want = request.get("observer")
    if isinstance(want, dict):
        found = observers.tail(session, want.get("id"))
        if found is None:
            return {"ok": False,
                    "error": "this conversation has no such observer: it has either been stopped, "
                             "or ended with its session"}
        return {"ok": True, "session": session, **found}

    want = request.get("raw")
    if isinstance(want, str) and want:
        found = read_in_place(read_raw, want, path,
                              offset=request.get("offset") or 0,
                              limit=request.get("bytes") or MAX_RAW)
        if found is None:
            return {"ok": False,
                    "error": "the file was not opened: it either does not exist, or is not "
                             "a file that can be read, or is a secret"}
        return {"ok": True, "session": session, **found}

    want = request.get("file")
    if isinstance(want, str) and want:
        found = read_in_place(read_file, want, path,
                              offset=request.get("offset") or 0,
                              limit=request.get("bytes") or MAX_FILE)
        if found is None:
            return {"ok": False,
                    "error": "the file was not opened: it either does not exist, or is not "
                             "a file that can be read, or is a secret"}
        return {"ok": True, "session": session, **found}

    want = request.get("agent")
    if isinstance(want, str) and want:
        try:
            letters = agent_mail(path, want)
        except OSError as e:
            return {"ok": False, "error": f"the letters were not read: {e}"}
        return {"ok": True, "session": session, "letters": letters}

    # The feed holds a window of the conversation and the search goes through
    # the whole of it: here, where the transcript lies, rather than on the
    # screen, which has only the window, or in the service, which has no
    # parser of transcripts.
    want = request.get("search")
    if isinstance(want, dict):
        why = refusal(want.get("q"))
        if why:
            return {"ok": False, "error": why}
        try:
            found = search(path, want["q"], want.get("limit"), sidechain=bool(sub))
        except (OSError, ValueError, TypeError) as e:
            return {"ok": False, "error": f"the transcript was not searched: {e}"}
        return {"ok": True, "session": session, **found}

    before = request.get("before")
    after = request.get("after")
    try:
        chunk = feed(path, request.get("limit"),
                     before=int(before) if before is not None else None,
                     after=int(after) if after is not None else None,
                     sidechain=bool(sub), extra_dirs=extra_dirs)
    except (OSError, ValueError) as e:
        return {"ok": False, "error": f"the transcript was not read: {e}"}

    items = chunk["items"]
    if session and not sub:
        items = held.mark_withdrawn(items, session)
    reply = {
        "ok": True,
        "session": session,
        "items": items,
        "total": chunk["total"],
        "moreBefore": chunk["moreBefore"],
        "first": items[0]["pos"] if items else None,
        "last": chunk.get("last") if items else None,
        "size": os.path.getsize(path),
    }
    # The state of a claude session — its background work, agents, questions
    # and checklist — is read off its transcript and beside it. A codex thread
    # has the agents it started, as its rollout says they stand, the question
    # or the form it waits on, which the executor keeps in the thread's state
    # file in the shape of a question of claude's, else the question it asked
    # without waiting that nobody answered, read off its rollout in that shape
    # too, and the checklist it keeps by its thread. Either has the observers
    # and the alarms it asked the panel for, kept by its conversation. The
    # state goes with every answer, with no question too: a question answered
    # goes off the screen only when a state without it arrives. Its lists of
    # tasks and agents are always there, empty or not: the screen counts them.
    if request.get("state") and not sub and is_rollout(path):
        agents = opened.merge_agents(ctx.codex_crew(path), opened.children_of(session))
        reply["state"] = {"tasks": [], "agents": agents, **held_by(session)}
        ask = held.codex_ask(session) or ctx.codex_ask(path)
        if ask:
            reply["state"]["ask"] = ask
        checklist = checklists.of_thread(session)
        if checklist:
            reply["state"]["checklist"] = checklist
    elif request.get("state") and not sub and agy_chat.is_transcript(path):
        found = agy_state.SHARED.of(path, born=ctx.agy_born(session), bg_clear=held.agy_bg_clear_of(session)) or {"tasks": [], "agents": []}
        agents = opened.merge_agents(found["agents"], opened.children_of(session))
        reply["state"] = {"tasks": found["tasks"], "agents": agents, **held_by(session)}
        ask = held.agy_ask(session) or agy_chat.pending_ask(path)
        if ask:
            reply["state"]["ask"] = ask
        checklist = checklists.fresher(agy_checklist(session, path), found.get("checklist"))
        if checklist:
            reply["state"]["checklist"] = checklist
    elif request.get("state") and not sub:
        state = sesstate.SHARED.state(path)
        found = state.snapshot() if state else None
        if found is not None:
            place = live_place(session)
            # A run of codex exec the session started is one of its agents,
            # though claude's transcript has no word of its thread: while it
            # runs its process says whose it is, and once it is over the call
            # that started it does.
            found = ctx.with_codex_runs(found, codex_runs_of(session),
                                        codex_runs_over(state, path, live=bool(place)))
            children = opened.children_of(session)
            if children:
                found = {**found, "agents": opened.merge_agents(found.get("agents"), children)}
            if session:
                asked.BOOK.answered(session, set(state.answered), state.ended, state.prompted, state.heard)
            ask = asked.BOOK.of(session)
            if ask:
                found = {**found, "ask": ask}
            checklist = conversation_checklist(session, path, place)
            if checklist:
                found = {**found, "checklist": checklist}
            reply["state"] = {**found, **held_by(session)}
    return reply


def held_by(session):
    """Returns the conversation's observers, alarms and input queue from their owners.

    A list goes only when it holds something: most conversations ask the
    panel for neither, and the screen reads an absent list as an empty one.
    An input queue also goes when empty: that update settles waiting messages.
    """
    lists = {"observers": observers.of(session), "alarms": observers.alarms_of(session)}
    found = {key: value for key, value in lists.items() if value}
    queue = held.queue(session)
    if queue is not None:
        # Codex has no rollout row before delivery. Resolve the outbox's
        # saved paths here, with the same rules as delivered messages.
        for message in queue["messages"]:
            if "text" not in message:
                continue
            text = "\n".join([message["text"], *message.get("images", [])])
            shots, files = uploads_in(text)
            if shots:
                message["shots"] = shots
            if files:
                message["files"] = files
        found["queue"] = queue
    return found


def codex_runs_of(session):
    """Returns the runs of codex exec a live claude session started, as its agents."""
    if not session:
        return []
    return ctx.codex_runs(ctx.codex_live()).get(session) or []


def codex_runs_over(state, path, live):
    """Returns the runs of codex exec a claude session started, as its agents that are over.

    The runs are threads of the codex home of the contour the transcript lies
    in, found by the calls the state of the session keeps. A call that never
    came back is still out in a live session, and was out no longer than the
    last word of one that is over.
    """
    until = int(time.time() * 1000) if live else sesstate.runs.ms(state.heard)
    runs = codex_archive.runs(list(state.codex.values()), transcript_contour(path), until)
    return [ctx.codex_run_over(run) for run in runs]


def live_place(session):
    """Returns the place of a live session, None for a conversation that is over."""
    from collect.live import live_session_places
    try:
        return live_session_places().get(session)
    except OSError:
        return None


def read_in_place(reader, want, path, **window):
    """Reads a file asked for from the feed of a transcript.

    A relative path is taken from the directory of the conversation, and one
    that is not there is looked for where the conversation itself has been.
    A file the panel sent is named by its full path in the directory the
    executor keeps such files in, and is named back by the name it went under.
    """
    home = uploads_home(want)
    if home:
        found = reader(want, home, **window)
        if found:
            found["name"] = sent_as(found["name"])
        return found
    cwd = transcript_cwd(path)
    found = reader(want, cwd, **window)
    if found is None:
        elsewhere = mentioned(path, want)
        if elsewhere:
            found = reader(elsewhere, cwd, **window)
    return found


def proved_parent_dir(path, parent, profile=None):
    """Returns parent's brain dir only when parent's transcript proves it spawned path."""
    if not isinstance(parent, str) or not parent or not agy_chat.is_transcript(path):
        return ""
    sub_id = agy_chat.session_id(path)
    if not sub_id or parent == sub_id or not agy_chat.UUID_RE.match(parent):
        return ""
    parent_path = transcript_path(parent, profile)
    if not parent_path or not agy_chat.is_transcript(parent_path):
        return ""
    if agy_chat.session_id(parent_path) != parent:
        return ""
    sub_home, parent_home = agy_chat.home_of(path), agy_chat.home_of(parent_path)
    if not sub_home or not parent_home or os.path.realpath(sub_home) != os.path.realpath(parent_home):
        return ""
    if not agy_state.SHARED.has_subagent(parent_path, sub_id):
        return ""
    return agy_chat.reader(parent_path).get(agy_chat.CONV_DIR, "")


def agy_checklist(session, path):
    """Returns the checklist of an agy conversation, live or closed, or None."""
    data = held.summary(session)
    if isinstance(data, dict) and data.get("agent") == agy_chat.AGENT:
        home = data.get("agyHome") or agy_chat.home_of(path)
        cwd = data.get("cwd") or transcript_cwd(path)
        name = data.get("name") or None
        if home and cwd:
            return checklists.of(home, cwd, name, sid=session)
    tmux_agy = ctx.agy_tmux_by_session(session)
    if tmux_agy:
        home = tmux_agy.get("home") or agy_chat.home_of(path)
        cwd = tmux_agy.get("cwd") or transcript_cwd(path)
        name = tmux_agy.get("name") or None
        if home and cwd:
            return checklists.of(home, cwd, name, sid=session)
    home = agy_chat.home_of(path)
    cwd = transcript_cwd(path)
    if home and cwd and session:
        return checklists.of_conversation(home, cwd, session)
    return None


def conversation_checklist(session, path, place=None):
    """Returns the checklist the feed of a conversation shows, or None.

    A checklist is kept by the session: its account, its repository and its
    name. A live conversation shows the checklist of its session whoever sent
    it — a session started again under its name goes on with it. A
    conversation that is over is placed by its transcript, which lies under
    the config directory of its account and names the directory it ran in, and
    shows the checklist of that account and repository it sent last, whatever
    the name, only while no later conversation sent it. The place of a live
    session is looked up when it is not given.
    """
    if place is None:
        place = live_place(session)
    if place:
        return checklists.of(*place, sid=session)
    config_dir = os.path.dirname(os.path.dirname(os.path.dirname(path)))
    return checklists.of_conversation(config_dir, transcript_cwd(path), session)


def serve(sock):
    """Serves one client per request without keeping the connection."""
    while True:
        try:
            conn, _ = sock.accept()
        except OSError:
            return
        threading.Thread(target=handle, args=(conn,), daemon=True).start()


def handle(conn):
    with conn:
        try:
            conn.settimeout(10)
            with conn.makefile("rb") as stream:
                raw = stream.read(MAX_REQUEST + 1)
            if len(raw) > MAX_REQUEST:
                raise ValueError("the request is too large")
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


def listen():
    """Opens a 0600 socket in its own directory."""
    os.makedirs(chat.SOCKET_DIR, exist_ok=True)
    path = os.path.join(chat.SOCKET_DIR, chat.SOCKET_NAME)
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
    """Runs the chat thread of the agent."""
    try:
        sock = listen()
    except OSError as e:
        print(f"aacpanel-agent: the chat is unavailable, the socket did not come up: {e}", flush=True)
        return
    print(f"aacpanel-agent: the chat listens on {os.path.join(chat.SOCKET_DIR, chat.SOCKET_NAME)}", flush=True)
    serve(sock)
