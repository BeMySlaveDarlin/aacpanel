import contextlib
import io
import json
import os
import shutil
import subprocess
import sys
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import archive  # noqa: E402
import asked  # noqa: E402
import chat  # noqa: E402
import contours  # noqa: E402
import ctx  # noqa: E402
import held  # noqa: E402
import notes  # noqa: E402
from collect import live  # noqa: E402

SID = "55555555-5555-4555-8555-555555555555"


class Runtime(unittest.TestCase):
    """A runtime directory of its own, where a test plays the holder."""

    def setUp(self):
        self.run = test_barrier.tmp_path(prefix="held-")
        self.addCleanup(shutil.rmtree, self.run, True)
        self.old_env = os.environ.get("XDG_RUNTIME_DIR")
        os.environ["XDG_RUNTIME_DIR"] = self.run
        self.addCleanup(self.restore_env)

    def restore_env(self):
        if self.old_env is None:
            os.environ.pop("XDG_RUNTIME_DIR", None)
        else:
            os.environ["XDG_RUNTIME_DIR"] = self.old_env

    def hold(self, sid, pid, holder=None, **extra):
        os.makedirs(held.stream_dir(), exist_ok=True)
        data = {"protocol": 1, "sessionId": sid, "pid": pid,
                "holder": os.getpid() if holder is None else holder, "waiting": []}
        data.update(extra)
        with open(os.path.join(held.stream_dir(), sid + ".json"), "w", encoding="utf-8") as f:
            json.dump(data, f)


class Summary(Runtime):
    def test_a_live_holder_of_that_claude_is_found(self):
        self.hold(SID, 4321)
        self.assertEqual(held.summary(SID, 4321)["pid"], 4321)
        self.assertIsNotNone(held.summary(SID), "without a pid any live holder of the conversation counts")

    def test_another_claude_claiming_the_conversation_is_not_its_session(self):
        self.hold(SID, 4321)
        self.assertIsNone(held.summary(SID, 4322))

    def test_a_file_left_by_a_dead_holder_holds_nothing(self):
        dead = subprocess.Popen(["true"])
        dead.wait()
        self.hold(SID, 4321, holder=dead.pid)
        self.assertIsNone(held.summary(SID, 4321))

    def test_a_name_that_walks_out_of_the_directory_is_refused(self):
        for sid in ("../" + SID, "", None, ".hidden"):
            self.assertIsNone(held.summary(sid))

    def test_what_is_waited_for_is_said_in_the_words_of_a_terminal(self):
        self.assertEqual(held.waiting_for({"waiting": ["AskUserQuestion"]}), "input needed")
        self.assertEqual(held.waiting_for({"waiting": ["Bash"]}), "dialog open")
        self.assertEqual(held.waiting_for({"waiting": ["ExitPlanMode"]}), "dialog open")
        self.assertIsNone(held.waiting_for({"waiting": []}))
        self.assertIsNone(held.waiting_for({}))

    def test_holds_ask_matches_the_live_holders_waiting_state(self):
        self.assertFalse(held.holds_ask({"waiting": []}))
        self.assertFalse(held.holds_ask({"waiting": ["Bash"], "waitingUses": ["toolu_b"]}))
        self.assertFalse(held.holds_ask({"waiting": ["Bash"]}, "toolu_q"))
        self.assertTrue(held.holds_ask({"waiting": ["AskUserQuestion"]}, "toolu_q"))
        self.assertTrue(held.holds_ask({"waiting": ["AskUserQuestion"], "waitingUses": [""]}, "toolu_q"))
        self.assertTrue(held.holds_ask({"waiting": ["AskUserQuestion"], "waitingUses": ["toolu_q"]}, "toolu_q"))
        self.assertFalse(held.holds_ask({"waiting": ["AskUserQuestion"], "waitingUses": ["toolu_other"]}, "toolu_q"))

    def test_agy_bg_clear_reports_zero_procs_clear_timestamp_only(self):
        clear = "2026-12-14T14:56:00Z"
        self.assertEqual(
            held.agy_bg_clear({"agent": "agy", "bgProcs": 0, "bgClearAt": clear}),
            clear,
        )
        for data in (
            None,
            {"bgProcs": 0, "bgClearAt": clear},
            {"agent": "codex", "bgProcs": 0, "bgClearAt": clear},
            {"agent": "agy", "bgProcs": 1, "bgClearAt": clear},
            {"agent": "agy", "bgProcs": False, "bgClearAt": clear},
            {"agent": "agy", "bgClearAt": clear},
            {"agent": "agy", "bgProcs": 0},
            {"agent": "agy", "bgProcs": 0, "bgClearAt": ""},
        ):
            self.assertIsNone(held.agy_bg_clear(data), f"unexpected clear for {data!r}")

        self.hold(SID, 4321, agent="agy", bgProcs=0, bgClearAt=clear)
        self.assertEqual(held.agy_bg_clear_of(SID, 4321), clear)
        self.assertIsNone(held.agy_bg_clear_of(SID, 9999))


class InputQueue(Runtime):
    def test_the_stream_queue_names_the_full_input_without_its_words(self):
        text = "check the image\n/srv/files/shot.png"
        message = {"messageId": "input-id", "fingerprint": held.fingerprint(text),
                   "since": "2026-08-25T10:00:00Z"}
        self.hold(SID, 4321, queued=[message])
        self.assertEqual(held.queue(SID)["messages"], [message])
        for record in ({"type": "attachment", "attachment": {"type": "queued_command", "prompt": text}},
                       {"type": "queue-operation", "operation": "enqueue", "content": text}):
            row = chat.parse(record, 10, pending=chat.Pending())[0]
            self.assertEqual(row["fingerprint"], message["fingerprint"])
            self.assertEqual(row["state"], "queued")
        self.hold(SID, 4321, queued=[])
        self.assertEqual(held.queue(SID)["messages"], [], "an empty queue must reach the feed too")

    def test_a_cut_message_keeps_the_fingerprint_of_the_full_input(self):
        text = "x" * (chat.MAX_TEXT + 100)
        row = chat.parse({"type": "attachment", "attachment": {"type": "queued_command", "prompt": text}},
                         10, pending=chat.Pending())[0]
        self.assertTrue(row["cut"])
        self.assertEqual(row["fingerprint"], held.fingerprint(text))
        self.assertNotEqual(row["fingerprint"], held.fingerprint(row["text"]))

    def test_a_holder_without_queue_details_does_not_claim_nothing_waits(self):
        self.hold(SID, 4321, queue=1)
        self.assertIsNone(held.queue(SID))

    def test_an_agy_queue_takes_its_words_from_the_holder_queue_file(self):
        waiting = {"messageId": "m-1", "fingerprint": held.fingerprint("after lunch"), "since": "2026-12-09T04:16:52Z"}
        self.hold(SID, 4321, agent="agy", queued=[waiting])
        self.assertNotIn("text", held.queue(SID)["messages"][0], "without the queue file there are no words to give")
        os.makedirs(os.path.join(held.stream_dir(), "agy-outbox"))
        with open(os.path.join(held.stream_dir(), "agy-outbox", SID + ".json"), "w", encoding="utf-8") as f:
            json.dump({"queue": [{"id": "m-1", "text": "after lunch", "since": waiting["since"]},
                                 {"id": "m-gone", "text": "taken long ago", "since": waiting["since"]}]}, f)
        self.assertEqual(held.queue(SID)["messages"], [{**waiting, "text": "after lunch"}],
                         "words go only to what the state file still queues")
        self.hold(SID, 4321, queued=[waiting])
        self.assertNotIn("text", held.queue(SID)["messages"][0], "a claude's words come from its transcript")


class LiveStream(Runtime):
    """A real process whose command line says -p, the way claude on the stream does."""

    def setUp(self):
        super().setUp()
        self.sessions_dir = test_barrier.tmp_path(prefix="held-sessions-")
        self.addCleanup(shutil.rmtree, self.sessions_dir, True)
        self.old_live = archive.LIVE
        archive.LIVE = self.sessions_dir
        self.addCleanup(setattr, archive, "LIVE", self.old_live)
        self.projects_dir = test_barrier.tmp_path(prefix="held-projects-")
        self.addCleanup(shutil.rmtree, self.projects_dir, True)
        self.old_projects = chat.PROJECTS_DIR
        chat.PROJECTS_DIR = self.projects_dir
        self.addCleanup(setattr, chat, "PROJECTS_DIR", self.old_projects)

        self.proc = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)",
                                      "-p", "--input-format", "stream-json", "--session-id", SID])
        self.addCleanup(self.proc.wait)
        self.addCleanup(self.proc.terminate)
        # Popen comes back while the child is still inside exec: for a moment
        # its command line is read through the parent's memory, then it is
        # empty. claude writes its session file long after, so only a test can
        # land there. The runner's own command line may carry "-p" as well, so
        # the wait is for what only the child has.
        deadline = time.monotonic() + 5
        while SID.encode() not in self.cmdline():
            self.assertLess(time.monotonic(), deadline, "the child never showed its own command line")
            time.sleep(0.01)
        with open(os.path.join(self.sessions_dir, f"{self.proc.pid}.json"), "w", encoding="utf-8") as f:
            json.dump({"pid": self.proc.pid, "sessionId": SID, "cwd": "/opt/x", "name": "held",
                       "procStart": ctx.proc_start(self.proc.pid), "kind": "interactive"}, f)

    def cmdline(self):
        with open(f"/proc/{self.proc.pid}/cmdline", "rb") as f:
            return f.read()

    def test_a_stream_run_nobody_holds_is_not_a_live_session(self):
        self.assertEqual(ctx.live_sessions(), [],
                         "an SDK reviewer or a script on the stream was put on the list of sessions")

    def test_a_held_stream_run_is_a_live_session(self):
        self.hold(SID, self.proc.pid)
        self.assertEqual([s["name"] for s in ctx.live_sessions()], ["held"])

    def test_live_session_follows_switched_holder_after_clear(self):
        # After /clear on the stream, the holder moves its state file to the new
        # conversation id while claude's cmdline and <pid>.json may still carry
        # the old id. The collector follows the live holder by pid everywhere:
        # ctx.live_sessions, live_session_places, session_profiles, openedKey,
        # holderProtocol, switchedFrom, and resource readings.
        new_sid = "66666666-6666-4666-8666-666666666666"
        self.hold(new_sid, self.proc.pid, protocol=3, switchedFrom=SID)
        by_pid = held.summary_by_pid(self.proc.pid)
        self.assertIsNotNone(by_pid)
        self.assertEqual(by_pid["sessionId"], new_sid)
        sessions = ctx.live_sessions()
        self.assertEqual(len(sessions), 1)
        self.assertEqual(sessions[0]["sessionId"], new_sid)
        self.assertEqual(sessions[0]["name"], "held")

        import agent as agent_mod
        old_claude_sessions = agent_mod.CLAUDE_SESSIONS
        agent_mod.CLAUDE_SESSIONS = self.sessions_dir
        self.addCleanup(setattr, agent_mod, "CLAUDE_SESSIONS", old_claude_sessions)

        places = live.live_session_places()
        self.assertIn(new_sid, places)
        self.assertNotIn(SID, places)
        self.assertEqual(places[new_sid][1:], ("/opt/x", "held"))

        old_sources = live.sessions_sources
        live.sessions_sources = lambda: [("work", "/srv/work/.claude", self.sessions_dir)]
        self.addCleanup(setattr, live, "sessions_sources", old_sources)
        profiles = live.session_profiles()
        self.assertIn(new_sid, profiles)
        self.assertNotIn(SID, profiles)
        self.assertEqual(profiles[new_sid][0], "work")

        old_ctx_sessions = live.ctx.sessions
        live.ctx.sessions = lambda: {"sessions": [{"session": "held", "sessionId": new_sid, "cwd": "/opt/x"}]}
        self.addCleanup(setattr, live.ctx, "sessions", old_ctx_sessions)
        notes_dir = test_barrier.tmp_dir()
        self.addCleanup(notes_dir.cleanup)
        self.addCleanup(setattr, notes, "BOARD", notes.BOARD)
        notes.BOARD = notes.Board(os.path.join(notes_dir.name, "notes.json"))
        self.addCleanup(setattr, live.roles, "of", live.roles.of)
        live.roles.of = lambda cfg, cwd, name: f"role:{name}" if (cfg, cwd, name) == ("/srv/work/.claude", "/opt/x", "held") else None
        self.addCleanup(setattr, live.checklists, "of", live.checklists.of)
        live.checklists.of = lambda cfg, cwd, name, sid="": {"items": [{"text": "step", "status": "active"}]} if sid == new_sid else None
        self.addCleanup(setattr, live.pins, "of", live.pins.of)
        live.pins.of = lambda cfg, cwd, name: "2026-12-07T00:00:00Z" if name == "held" else None
        seen_res_sids = []
        self.addCleanup(setattr, live.resources, "of_sessions", live.resources.of_sessions)
        def fake_resources(files):
            seen_res_sids.extend(f.get("sessionId") for f in files)
            return {f["sessionId"]: {"mem": 12345} for f in files if f.get("sessionId")}
        live.resources.of_sessions = fake_resources
        snap = live.sessions()["sessions"]
        self.assertEqual(len(snap), 1)
        row = snap[0]
        self.assertEqual(row["sessionId"], new_sid)
        self.assertEqual(row["transport"], "stream")
        self.assertEqual(row["holderProtocol"], 3)
        self.assertEqual(row["switchedFrom"], SID)
        self.assertEqual(row["profile"], "work")
        self.assertEqual(row["role"], "role:held")
        self.assertEqual(row["checklist"]["items"][0]["text"], "step")
        self.assertEqual(row["pinnedAt"], "2026-12-07T00:00:00Z")
        self.assertEqual(row["openedKey"], f"process-{self.proc.pid}-{ctx.proc_start(self.proc.pid)}")
        self.assertEqual(row["res"], {"mem": 12345})
        self.assertIn(new_sid, seen_res_sids)
        self.assertNotIn(SID, seen_res_sids)

    def test_snapshot_and_live_sessions_read_holder_dir_once(self):
        # Three live stream sessions with switched holder ids: both a full
        # live.sessions() snapshot and a standalone ctx.live_sessions() call
        # must scan stream_dir() once and read each holder file once.
        procs = [self.proc]
        old_sids = [SID, "11111111-1111-4111-8111-111111111112", "11111111-1111-4111-8111-111111111113"]
        new_sids = [
            "66666666-6666-4666-8666-666666666661",
            "66666666-6666-4666-8666-666666666662",
            "66666666-6666-4666-8666-666666666663",
        ]
        for idx in (1, 2):
            p = subprocess.Popen(
                ["python3", "-c", "import time; time.sleep(60)", "-p", "--session-id", old_sids[idx]],
                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            )
            self.addCleanup(p.wait)
            self.addCleanup(p.terminate)
            deadline = time.monotonic() + 5
            def read_cmd(pid=p.pid):
                with open(f"/proc/{pid}/cmdline", "rb") as f:
                    return f.read()
            while old_sids[idx].encode() not in read_cmd():
                self.assertLess(time.monotonic(), deadline)
                time.sleep(0.01)
            with open(os.path.join(self.sessions_dir, f"{p.pid}.json"), "w", encoding="utf-8") as f:
                json.dump({"pid": p.pid, "sessionId": old_sids[idx], "cwd": f"/opt/x{idx}", "name": f"held-{idx}",
                           "procStart": ctx.proc_start(p.pid), "kind": "interactive"}, f)
            procs.append(p)
        for p, new_sid, old_sid in zip(procs, new_sids, old_sids):
            self.hold(new_sid, p.pid, protocol=3, switchedFrom=old_sid)

        import agent as agent_mod
        old_claude_sessions = agent_mod.CLAUDE_SESSIONS
        agent_mod.CLAUDE_SESSIONS = self.sessions_dir
        self.addCleanup(setattr, agent_mod, "CLAUDE_SESSIONS", old_claude_sessions)
        old_sources = live.sessions_sources
        live.sessions_sources = lambda: [("work", "/srv/work/.claude", self.sessions_dir)]
        self.addCleanup(setattr, live, "sessions_sources", old_sources)
        old_ctx_sessions = live.ctx.sessions
        live.ctx.sessions = lambda: {
            "sessions": [{"session": s["name"], "sessionId": s["sessionId"], "cwd": s["cwd"]}
                         for s in ctx.live_sessions()]
        }
        self.addCleanup(setattr, live.ctx, "sessions", old_ctx_sessions)
        notes_dir = test_barrier.tmp_dir()
        self.addCleanup(notes_dir.cleanup)
        self.addCleanup(setattr, notes, "BOARD", notes.BOARD)
        notes.BOARD = notes.Board(os.path.join(notes_dir.name, "notes.json"))
        self.addCleanup(setattr, live.resources, "of_sessions", live.resources.of_sessions)
        live.resources.of_sessions = lambda files: {}

        sdir = held.stream_dir()
        counts = {"listdir": 0, "reads": 0}
        orig_listdir = os.listdir
        orig_read = held._read_summary

        def counted_listdir(path="."):
            if path == sdir:
                counts["listdir"] += 1
            return orig_listdir(path)

        def counted_read(sid, pid=None):
            counts["reads"] += 1
            return orig_read(sid, pid)

        self.addCleanup(setattr, os, "listdir", orig_listdir)
        self.addCleanup(setattr, held, "_read_summary", orig_read)
        os.listdir = counted_listdir
        held._read_summary = counted_read

        # 1. Full live.sessions() snapshot scans stream_dir() once and reads each holder file once.
        snap = live.sessions()["sessions"]
        self.assertEqual(sorted(r["sessionId"] for r in snap), sorted(new_sids))
        self.assertEqual(counts["listdir"], 1, f"expected 1 stream_dir listdir per snapshot, got {counts}")
        self.assertEqual(counts["reads"], len(new_sids), f"expected 1 read per holder file per snapshot, got {counts}")

        # 2. Standalone ctx.live_sessions() also scans stream_dir() once across all 3 sessions.
        counts["listdir"] = 0
        counts["reads"] = 0
        found = ctx.live_sessions()
        self.assertEqual(sorted(s["sessionId"] for s in found), sorted(new_sids))
        self.assertEqual(counts["listdir"], 1, f"expected 1 stream_dir listdir per live_sessions(), got {counts}")
        self.assertEqual(counts["reads"], len(new_sids), f"expected 1 read per holder file per live_sessions(), got {counts}")


class OnTheCard(Runtime):
    """What the holder knows reaches the snapshot the screen reads."""

    def setUp(self):
        super().setUp()
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)
        self.addCleanup(setattr, notes, "BOARD", notes.BOARD)
        notes.BOARD = notes.Board(os.path.join(self.dir.name, "notes.json"))
        self.rows = {"sessions": [{"session": "held", "sessionId": SID, "cwd": "/srv/proj/lab"}]}
        for name, value in (("sessions", lambda: self.rows), ("session_profiles", dict),
                            ("session_births", dict), ("live_session_waits", dict),
                            ("live_session_status", lambda: {"held": "busy"}), ("live_session_status_at", dict)):
            owner = live.ctx if name == "sessions" else live
            self.addCleanup(setattr, owner, name, getattr(owner, name))
            setattr(owner, name, value)

    def card(self):
        # The snapshot takes the transcript off the row it builds: each look
        # is given it again, as the sessions are read anew for each.
        if getattr(self, "talk", None):
            self.rows["sessions"][0]["transcript"] = self.talk
        return live.sessions()["sessions"][0]

    def test_a_permission_waiting_with_the_holder_is_a_dialog_on_the_card(self):
        self.hold(SID, 1, waiting=["Bash"], mode="plan")
        got = self.card()
        self.assertEqual(got["transport"], "stream")
        self.assertEqual(got["status"], "waiting", "claude said busy; the holder knows a person is waited for")
        self.assertEqual(got["waitingFor"], "dialog open")
        self.assertEqual(got["mode"], "plan")

    def test_the_effort_picked_in_the_feed_is_on_the_card(self):
        self.hold(SID, 1, effort="max")
        self.assertEqual(self.card()["effort"], "max",
                         "the transcript of claude -p does not carry the effort; the holder does")

    def test_a_session_that_has_not_answered_yet_has_the_model_of_the_handshake(self):
        self.hold(SID, 1, model="claude-opus-5-5[1m]")
        self.assertEqual(self.card()["model"], "claude-opus-5-5[1m]",
                         "the transcript names the model with the first answer; the holder has it before")

    def test_the_model_the_transcript_names_stays(self):
        self.rows["sessions"][0]["model"] = "claude-sonnet-5"
        self.hold(SID, 1, model="claude-opus-5-5[1m]")
        self.assertEqual(self.card()["model"], "claude-sonnet-5")

    def test_a_compaction_running_is_on_the_card(self):
        self.hold(SID, 1, compacting="2026-01-02T03:04:05.5+07:00")
        self.assertEqual(self.card()["compacting"], "2026-01-02T03:04:05.5+07:00",
                         "the transcript says nothing of a compaction until it is over; the holder does")

    def test_no_compaction_leaves_the_card_without_one(self):
        for value in (None, "", 5):
            self.hold(SID, 1, compacting=value)
            self.assertNotIn("compacting", self.card(), f"a compaction of {value!r} reached the card")

    def test_messages_the_session_has_not_taken_are_on_the_card(self):
        self.hold(SID, 1, queue=2)
        self.assertEqual(self.card()["queued"], 2,
                         "claude said busy or idle; only the holder knows what it has not taken yet")

    def test_an_empty_queue_leaves_the_card_without_one(self):
        for value in (0, None, True, "1"):
            self.hold(SID, 1, queue=value)
            self.assertNotIn("queued", self.card(), f"a queue of {value!r} reached the card")

    def test_a_question_is_input_needed(self):
        self.hold(SID, 1, waiting=["AskUserQuestion"])
        self.assertEqual(self.card()["waitingFor"], "input needed")

    def test_a_held_session_waiting_for_nothing_keeps_what_claude_said(self):
        self.hold(SID, 1)
        got = self.card()
        self.assertEqual((got["transport"], got["status"]), ("stream", "busy"))
        self.assertNotIn("waitingFor", got)

    def claude_waits(self):
        """claude's file of the session says it waits for input, from the moment a question was asked."""
        live.live_session_status = lambda: {"held": "waiting"}
        live.live_session_waits = lambda: {"held": "input needed"}
        live.live_session_status_at = lambda: {"held": 1790000000000}

    def test_a_waiting_claude_left_after_the_answer_is_idle_on_the_stream(self):
        self.claude_waits()
        self.hold(SID, 1, busy=False)
        got = self.card()
        self.assertEqual((got["transport"], got["status"]), ("stream", "idle"),
                         "claude left waiting in its file after the answer went through the holder")
        for key in ("waitingFor", "statusUpdatedAt", "turnOver"):
            self.assertNotIn(key, got, f"the waiting claude left behind put {key} on the card")

    def test_a_waiting_claude_left_after_the_answer_is_busy_while_the_holder_runs_a_turn(self):
        self.claude_waits()
        self.hold(SID, 1, busy=True)
        got = self.card()
        self.assertEqual(got["status"], "busy")
        self.assertNotIn("waitingFor", got)
        self.assertNotIn("turnOver", got)

    def test_a_request_the_holder_holds_waits_with_the_holders_reason(self):
        self.claude_waits()
        self.hold(SID, 1, busy=True, waiting=["Bash"])
        got = self.card()
        self.assertEqual((got["status"], got["waitingFor"]), ("waiting", "dialog open"),
                         "the reason of a session on the stream is the holder's, not claude's")

    def test_a_waiting_claude_in_a_terminal_stays_waiting(self):
        self.claude_waits()
        got = self.card()
        self.assertEqual((got["status"], got["waitingFor"], got["statusUpdatedAt"]),
                         ("waiting", "input needed", 1790000000000),
                         "in a terminal claude's file is the only word on what the session waits for")

    def test_a_session_in_a_terminal_is_not_marked(self):
        self.assertNotIn("transport", self.card())

    def transcript(self, *calls):
        """The transcript of the session, with calls of claude that have no result yet."""
        path = os.path.join(self.dir.name, "t.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            for use, tool, data in calls:
                f.write(json.dumps({"type": "assistant", "timestamp": "2026-08-25T10:00:00Z", "message": {
                    "content": [{"type": "tool_use", "id": use, "name": tool, "input": data}]}}) + "\n")
        self.talk = path

    def test_a_permission_on_the_stream_names_the_tool_and_what_its_call_runs(self):
        self.transcript(("toolu_1", "Bash", {"command": "sleep 1000"}), ("toolu_2", "Bash", {"command": "tar -xf a.tgz -C /srv"}))
        self.hold(SID, 1, waiting=["Bash"], waitingUses=["toolu_2"])
        self.assertEqual(self.card()["permission"], {"tool": "Bash", "head": "tar -xf a.tgz", "use": "toolu_2"})
        self.hold(SID, 1, waiting=["Bash"], waitingUses=["toolu_1"])
        self.assertEqual(self.card()["permission"], {"tool": "Bash", "head": "sleep 1000", "use": "toolu_1"},
                         "the holder names the call; the newest of the tool is not always it")

    def test_a_holder_without_the_ids_names_the_newest_call_of_the_tool(self):
        self.transcript(("toolu_1", "Edit", {"file_path": "/srv/ui.js"}), ("toolu_2", "Bash", {"command": "ls"}))
        self.hold(SID, 1, waiting=["Edit"])
        self.assertEqual(self.card()["permission"], {"tool": "Edit", "head": "ui.js"})

    def test_a_permission_whose_call_is_not_read_names_the_tool_alone(self):
        self.hold(SID, 1, waiting=["mcp__claude-in-chrome__navigate"], waitingUses=["toolu_9"])
        self.assertEqual(self.card()["permission"], {"tool": "claude-in-chrome: navigate", "head": "", "use": "toolu_9"},
                         "a session with no transcript read yet, or a call of its agent, still says the tool")

    def test_a_question_the_holder_waits_on_outlives_a_day_in_the_book(self):
        self.addCleanup(setattr, asked, "BOOK", asked.BOOK)
        asked.BOOK = asked.Book(os.path.join(self.dir.name, "asks.json"))
        old = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() - asked.MAX_AGE - 3600))
        for use in ("toolu_held", "toolu_gone"):
            asked.BOOK.put({"sessionId": SID, "toolUseId": use, "at": old, "questions": [{"question": "Which form?"}]})
        self.hold(SID, 1, waiting=["AskUserQuestion"], waitingUses=["toolu_held"])
        with contextlib.redirect_stdout(io.StringIO()):
            self.card()
        self.assertEqual([a["toolUseId"] for a in asked.BOOK._asks.get(SID, [])], ["toolu_held"],
                         "the question the holder still waits on stays; the one it does not hold goes by age")

    def test_a_question_is_no_permission(self):
        self.transcript(("toolu_1", "AskUserQuestion", {"questions": []}))
        self.hold(SID, 1, waiting=["AskUserQuestion"], waitingUses=["toolu_1"])
        self.assertNotIn("permission", self.card())

    def test_a_dialog_in_the_console_names_the_newest_call(self):
        self.claude_waits()
        live.live_session_waits = lambda: {"held": "dialog open"}
        self.transcript(("toolu_1", "Read", {"file_path": "/srv/a.py"}), ("toolu_2", "Write", {"file_path": "/srv/b.py"}))
        self.assertEqual(self.card()["permission"], {"tool": "Write", "head": "b.py"})

    def test_a_dialog_in_the_console_while_an_agent_works_names_nothing(self):
        self.claude_waits()
        live.live_session_waits = lambda: {"held": "dialog open"}
        self.transcript(("toolu_1", "Agent", {"description": "Audit", "prompt": "go"}))
        self.assertNotIn("permission", self.card(), "the dialog is about the agent's call, which is not in this transcript")

    def test_input_needed_in_the_console_is_no_permission(self):
        self.claude_waits()
        self.transcript(("toolu_1", "Bash", {"command": "ls"}))
        self.assertNotIn("permission", self.card())

    def test_a_session_not_waiting_has_no_permission(self):
        self.transcript(("toolu_1", "Bash", {"command": "ls"}))
        self.assertNotIn("permission", self.card())

    def test_busy_past_the_end_of_its_turn_is_marked(self):
        self.hold(SID, 1, busy=False)
        got = self.card()
        self.assertEqual((got["status"], got.get("turnOver")), ("busy", True),
                         "claude holds the session busy for the agents it sent off; the holder saw its turn end")

    def test_busy_in_its_turn_is_not_marked(self):
        for value in (True, None, 0, ""):
            self.hold(SID, 1, busy=value)
            self.assertNotIn("turnOver", self.card(), f"a holder saying busy {value!r} ended the turn")

    def test_an_idle_session_is_not_marked(self):
        live.live_session_status = lambda: {"held": "idle"}
        self.hold(SID, 1, busy=False)
        self.assertNotIn("turnOver", self.card())

    def test_a_book_question_not_held_by_the_stream_holder_is_left_off_the_card(self):
        self.addCleanup(setattr, asked, "BOOK", asked.BOOK)
        asked.BOOK = asked.Book(os.path.join(self.dir.name, "asks.json"))
        now = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        asked.BOOK.put({"sessionId": SID, "toolUseId": "toolu_old", "at": now, "questions": [{"question": "Which form?"}]})
        self.transcript(("toolu_old", "AskUserQuestion", {"questions": [{"question": "Which form?"}]}))
        self.hold(SID, 1, busy=False, waiting=[], waitingUses=[])
        self.assertNotIn("ask", self.card())
        self.hold(SID, 1, busy=True, waiting=["AskUserQuestion"], waitingUses=["toolu_other"])
        self.assertNotIn("ask", self.card())

    def test_a_book_question_held_by_the_stream_holder_stays_on_the_card(self):
        self.addCleanup(setattr, asked, "BOOK", asked.BOOK)
        asked.BOOK = asked.Book(os.path.join(self.dir.name, "asks.json"))
        now = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        asked.BOOK.put({"sessionId": SID, "toolUseId": "toolu_held", "at": now, "questions": [{"question": "Which form?"}]})
        self.transcript(("toolu_held", "AskUserQuestion", {"questions": [{"question": "Which form?"}]}))
        self.hold(SID, 1, busy=True, waiting=["AskUserQuestion"], waitingUses=["toolu_held"])
        self.assertEqual(self.card()["ask"]["toolUseId"], "toolu_held")


class Withdrawn(unittest.TestCase):
    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)
        self.addCleanup(os.environ.pop, "XDG_STATE_HOME", None)
        os.environ["XDG_STATE_HOME"] = self.dir.name

    def withdraw(self, *texts):
        path = held.withdrawn_path(SID)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            json.dump([held.fingerprint(t) for t in texts], f)

    def test_a_message_taken_back_is_not_shown_as_sent(self):
        self.withdraw("drop the table")
        items = [{"role": "me", "text": "run the tests", "pos": 1},
                 {"role": "me", "text": "drop the table", "pos": 2},
                 {"role": "ai", "text": "drop the table", "pos": 3}]
        got = held.mark_withdrawn(items, SID)
        self.assertEqual([i.get("state") for i in got], [None, "withdrawn", None])
        self.assertNotIn("state", items[1], "the items of the tail are changed in place")

    def test_sent_twice_and_taken_back_once_marks_one(self):
        self.withdraw("again")
        items = [{"role": "me", "text": "again", "pos": 1}, {"role": "me", "text": "again", "pos": 2}]
        got = held.mark_withdrawn(items, SID)
        self.assertEqual([i.get("state") for i in got], ["withdrawn", None])

    def test_the_fingerprint_is_the_holders(self):
        # The holder writes it in Go; the same constant stands in its test.
        self.assertEqual(held.fingerprint("  slow  "), "5e0cf7bd1dfa3831788b0cf6dedcdd22")

    def test_a_cut_message_is_withdrawn_by_its_full_input_fingerprint(self):
        self.withdraw("the full message")
        row = {"role": "me", "text": "the full", "cut": True, "state": "queued",
               "fingerprint": held.fingerprint("the full message")}
        self.assertEqual(held.mark_withdrawn([row], SID)[0]["state"], "withdrawn")

    def test_nothing_taken_back_changes_nothing(self):
        items = [{"role": "me", "text": "hi", "pos": 1}]
        self.assertIs(held.mark_withdrawn(items, SID), items)


if __name__ == "__main__":
    unittest.main()


class Traits(unittest.TestCase):
    """What the holders learned of the models, read from the file they keep."""

    def setUp(self):
        self.state = test_barrier.tmp_path(prefix="traits-")
        self.addCleanup(shutil.rmtree, self.state, True)
        self.old = os.environ.get("XDG_STATE_HOME")
        os.environ["XDG_STATE_HOME"] = self.state
        self.addCleanup(lambda: os.environ.pop("XDG_STATE_HOME", None) if self.old is None
                        else os.environ.__setitem__("XDG_STATE_HOME", self.old))

    def keep(self, models):
        os.makedirs(held.kept_dir(), exist_ok=True)
        path = os.path.join(held.kept_dir(), "traits.json")
        with open(path, "w", encoding="utf-8") as f:
            json.dump({"at": 1, "models": models}, f)
        os.utime(path, ns=(time.time_ns(), time.time_ns()))

    def test_no_file_is_nothing_known(self):
        self.assertEqual(held.traits(), {})

    def test_the_file_is_read_and_read_again_when_it_changes(self):
        self.keep({"claude-opus-5-5": {"effort": True, "efforts": ["low", "high"], "autoMode": True}})
        self.assertEqual(held.traits()["claude-opus-5-5"]["efforts"], ["low", "high"])
        self.keep({"claude-haiku-4-5": {"effort": False, "autoMode": False},
                   "claude-opus-5-5": {"effort": True, "efforts": ["low"], "autoMode": True}})
        self.assertEqual(sorted(held.traits()), ["claude-haiku-4-5", "claude-opus-5-5"])

    def test_a_broken_file_is_nothing_known(self):
        os.makedirs(held.kept_dir(), exist_ok=True)
        with open(os.path.join(held.kept_dir(), "traits.json"), "w", encoding="utf-8") as f:
            f.write("{not json")
        self.assertEqual(held.traits(), {})


class CodexReleases(unittest.TestCase):
    """The releases of codex the daemons ran, read from the files the executor keeps by contour."""

    def setUp(self):
        self.state = test_barrier.tmp_path(prefix="releases-")
        self.addCleanup(shutil.rmtree, self.state, True)
        self.old = os.environ.get("XDG_STATE_HOME")
        os.environ["XDG_STATE_HOME"] = self.state
        self.addCleanup(lambda: os.environ.pop("XDG_STATE_HOME", None) if self.old is None
                        else os.environ.__setitem__("XDG_STATE_HOME", self.old))
        self.dir = os.path.join(held.kept_dir(), "codex-release")

    def keep(self, name, body):
        os.makedirs(self.dir, exist_ok=True)
        with open(os.path.join(self.dir, name), "w", encoding="utf-8") as f:
            f.write(body if isinstance(body, str) else json.dumps(body))

    def test_no_file_is_no_release(self):
        self.assertEqual(held.codex_releases(), [])

    def test_the_release_of_each_contour_is_read_as_the_executor_wrote_it(self):
        work = {"at": 1791548000, "contour": "work", "codexHome": "/home/u/.codex-profiles/work",
                "release": "0.163.0", "reference": "0.162.1"}
        personal = dict(work, contour="personal", codexHome="/home/u/.codex", release="0.162.1")
        self.keep("work.json", work)
        self.keep("personal.json", personal)
        self.assertEqual(held.codex_releases(), [personal, work])

    def test_a_host_that_does_not_serve_codex_has_no_release(self):
        self.keep("personal.json", {"at": 1791548000, "contour": "personal", "codexHome": "/home/u/.codex",
                                    "release": "0.162.1", "reference": "0.162.1"})
        old = os.environ.get(contours.AGENTS_ENV)
        self.addCleanup(lambda: os.environ.pop(contours.AGENTS_ENV, None) if old is None
                        else os.environ.__setitem__(contours.AGENTS_ENV, old))
        os.environ[contours.AGENTS_ENV] = "claude"
        self.assertEqual(held.codex_releases(), [], "the file an executor kept before codex was taken off")

    def test_the_release_of_the_home_of_an_account_is_read_beneath_its_contour(self):
        listed = {"at": 1791548000, "contour": "Office", "codexHome": "/home/u/.codex-profiles/office",
                  "release": "0.162.1", "reference": "0.162.1"}
        account = dict(listed, codexHome="/home/u/.aacpanel/contours/Office/codex/accounts/office", release="0.163.0")
        self.keep("Office.json", listed)
        os.makedirs(os.path.join(self.dir, "Office"))
        self.keep(os.path.join("Office", "office.json"), account)
        os.makedirs(os.path.join(self.dir, ".hidden"))
        self.keep(os.path.join(".hidden", "office.json"), account)
        self.assertEqual(held.codex_releases(), [listed, account])

    def test_a_file_that_does_not_read_or_names_no_contour_is_passed_by(self):
        self.keep("broken.json", "{not json")
        self.keep("nobody.json", {"release": "0.163.0", "reference": "0.162.1"})
        self.keep(".work.json.tmp", {"contour": "work", "release": "0.163.0"})
        self.assertEqual(held.codex_releases(), [])


class AgyReleases(unittest.TestCase):
    """agy releases read from the holder's kept agy-release files."""

    def setUp(self):
        self.state = test_barrier.tmp_path(prefix="agy-releases-")
        self.addCleanup(shutil.rmtree, self.state, True)
        self.old = os.environ.get("XDG_STATE_HOME")
        os.environ["XDG_STATE_HOME"] = self.state
        self.addCleanup(lambda: os.environ.pop("XDG_STATE_HOME", None) if self.old is None
                        else os.environ.__setitem__("XDG_STATE_HOME", self.old))
        self.old_agents = os.environ.get(contours.AGENTS_ENV)
        os.environ[contours.AGENTS_ENV] = "claude,codex,agy"
        self.addCleanup(lambda: os.environ.pop(contours.AGENTS_ENV, None) if self.old_agents is None
                        else os.environ.__setitem__(contours.AGENTS_ENV, self.old_agents))
        self.dir = os.path.join(held.kept_dir(), "agy-release")

    def keep(self, name, body):
        os.makedirs(self.dir, exist_ok=True)
        with open(os.path.join(self.dir, name), "w", encoding="utf-8") as f:
            f.write(body if isinstance(body, str) else json.dumps(body))

    def test_reads_contour_and_account_agy_releases(self):
        self.assertEqual(held.agy_releases(), [])
        personal = {"at": 1791548000, "contour": "personal", "agyHome": "/home/u/.gemini",
                    "release": "1.5.25", "reference": "1.5.25"}
        account = {"at": 1791548001, "contour": "work",
                   "agyHome": "/home/u/.aacpanel/contours/work/agy/accounts/one",
                   "release": "1.6.0", "reference": "1.5.25"}
        self.keep("personal.json", personal)
        os.makedirs(os.path.join(self.dir, "work"))
        self.keep(os.path.join("work", "one.json"), account)
        self.assertEqual(held.agy_releases(), [personal, account])

    def test_host_not_serving_agy_reports_no_agy_releases(self):
        self.keep("personal.json", {"at": 1791548000, "contour": "personal", "agyHome": "/home/u/.gemini",
                                    "release": "1.6.0", "reference": "1.5.25"})
        os.environ[contours.AGENTS_ENV] = "claude,codex"
        self.assertEqual(held.agy_releases(), [])


class AgyLimits(Runtime):
    """agy's quota, read from the file the executor keeps of the host's sign-in."""

    def setUp(self):
        super().setUp()
        self.dir = os.path.join(held.stream_dir(), "agy-limits")
        os.makedirs(self.dir)
        old = os.environ.get(contours.AGENTS_ENV)
        self.addCleanup(lambda: os.environ.pop(contours.AGENTS_ENV, None) if old is None
                        else os.environ.__setitem__(contours.AGENTS_ENV, old))
        os.environ.pop(contours.AGENTS_ENV, None)

    def keep(self, body, name="host.json"):
        with open(os.path.join(self.dir, name), "w", encoding="utf-8") as f:
            f.write(body if isinstance(body, str) else json.dumps(body))

    def test_the_quota_of_the_hosts_sign_in_is_read_as_the_executor_wrote_it(self):
        quota = {"at": 1791548000, "signedIn": True, "fiveHour": {"pct": 60, "resetsAt": 1791550000},
                 "sevenDay": {"pct": 25, "resetsAt": 1791900000}}
        self.keep(quota)
        self.assertEqual(held.agy_limits(), quota)
        self.keep({"at": 1791548060, "signedIn": False})
        self.assertEqual(held.agy_limits(), {"at": 1791548060, "signedIn": False})

    def test_no_poll_yet_is_no_quota(self):
        self.assertIsNone(held.agy_limits())
        self.keep({"at": 1791548000, "signedIn": True}, name="other.json")
        self.assertIsNone(held.agy_limits(), "a sign-in other than the host's")
        for body in ("{not json", [1], {"at": 1791548000}, {"at": 1791548000, "signedIn": "yes"}):
            self.keep(body)
            self.assertIsNone(held.agy_limits(), body)

    def test_a_host_that_does_not_serve_agy_has_no_quota(self):
        self.keep({"at": 1791548000, "signedIn": True, "fiveHour": {"pct": 60, "resetsAt": 1791550000}})
        os.environ[contours.AGENTS_ENV] = "claude,codex"
        self.assertIsNone(held.agy_limits(), "the file an executor kept before agy was taken off")


class Programs(unittest.TestCase):
    setUp = CodexReleases.setUp
    keep = CodexReleases.keep

    def test_versions_and_verdicts_reach_the_snapshot(self):
        self.dir = os.path.join(held.kept_dir(), "programs")
        self.assertEqual(held.programs(), {})
        codex = {"version": "0.163.0", "checkedVersion": "0.163.0", "verdict": "passed", "detail": "protocol checked"}
        claude = {"version": "2.1.0"}
        agy = {"version": "1.6.2"}
        self.keep("codex.json", codex)
        self.keep("claude.json", claude)
        self.keep("agy.json", agy)
        self.assertEqual(held.programs(), {"codex": codex, "claude": claude, "agy": agy})
        os.environ[contours.AGENTS_ENV] = "agy"
        self.assertEqual(held.programs(), {"agy": agy})
        os.environ[contours.AGENTS_ENV] = "claude,codex"
        self.keep("claude.json", "invalid")
        self.assertEqual(held.programs(), {"codex": codex})
