import datetime
import json
import os
import shutil
import socket
import sys
import tempfile
import threading
import unittest
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402
import chat  # noqa: E402
import ctx  # noqa: E402
import seen  # noqa: E402

TALK = "6b0a0f2c-3d1e-4a5b-8c7d-9e0f1a2b3c4d"


class Wake(unittest.TestCase):
    def test_the_sessions_wake_sets_the_event_without_a_conversation(self):
        wake = threading.Event()
        with patch.object(seen, "SESSIONS_WAKE", wake):
            self.assertEqual(seen.answer({"wake": "sessions"}), {"ok": True})
        self.assertTrue(wake.is_set())

    def test_a_malformed_wake_is_refused_without_waking(self):
        wake = threading.Event()
        with patch.object(seen, "SESSIONS_WAKE", wake):
            for request in ({"wake": None}, {"wake": True}, {"wake": []},
                            {"wake": {"sessions": True}}, {"wake": "metrics"},
                            {"wake": "sessions", "session": TALK}):
                with self.subTest(request=request):
                    self.assertFalse(seen.answer(request)["ok"])
                    self.assertFalse(wake.is_set())


class AboutAProcess(unittest.TestCase):
    """The executor, confined to a user namespace of its own, has the collector read a few fields of a process."""

    def setUp(self):
        self.proc = test_barrier.tmp_path()
        self.addCleanup(shutil.rmtree, self.proc)
        self.addCleanup(setattr, ctx, "PROC", ctx.PROC)
        ctx.PROC = self.proc
        d = os.path.join(self.proc, "4242")
        os.makedirs(d)
        with open(os.path.join(d, "stat"), "w") as f:
            f.write("4242 (claude) S 1 " + " ".join(["0"] * 17) + " 777 0 0\n")
        with open(os.path.join(d, "environ"), "wb") as f:
            f.write(
                f"HOME=/home/u\0CLAUDE_CONFIG_DIR=/home/u/.claude-two\0CODEX_THREAD_ID={TALK}\0"
                "ANTHROPIC_API_KEY=sk-not-for-the-executor\0".encode("utf-8")
            )
        os.symlink("/work/proj", os.path.join(d, "cwd"))

    def ask(self, **request):
        return seen.answer({"pid": 4242, "start": "777", **request})

    def test_a_variable_sessions_and_daemons_are_placed_by(self):
        self.assertEqual(self.ask(ask="environ", name="CLAUDE_CONFIG_DIR"),
                         {"ok": True, "found": True, "value": "/home/u/.claude-two"})
        self.assertEqual(self.ask(ask="environ", name="CODEX_THREAD_ID"),
                         {"ok": True, "found": True, "value": TALK})
        self.assertEqual(self.ask(ask="environ", name="CODEX_HOME"), {"ok": True, "found": False, "value": ""})

    def test_any_other_variable_is_refused(self):
        reply = self.ask(ask="environ", name="ANTHROPIC_API_KEY")
        self.assertFalse(reply["ok"])
        self.assertNotIn("sk-not-for-the-executor", json.dumps(reply))

    def test_the_working_directory(self):
        self.assertEqual(self.ask(ask="cwd"), {"ok": True, "found": True, "value": "/work/proj"})

    def test_a_process_started_anew_under_the_pid_is_not_read_for_the_one_named(self):
        self.assertEqual(seen.answer({"ask": "environ", "pid": 4242, "start": "778", "name": "CLAUDE_CONFIG_DIR"}),
                         {"ok": True, "found": False, "value": ""})
        self.assertEqual(seen.answer({"ask": "cwd", "pid": 4242, "start": "778"}),
                         {"ok": True, "found": False, "value": ""})

    def test_a_process_not_named_is_refused(self):
        for request in ({"pid": "4242", "start": "777"}, {"pid": 0, "start": "777"}, {"pid": True, "start": "777"},
                        {"pid": 4242}, {"pid": 4242, "start": 777}):
            with self.subTest(request=request):
                self.assertFalse(seen.answer({"ask": "cwd", **request})["ok"])

    def test_agy_conversations_reads_presence_lock_and_checks_comm_and_start(self):
        home = test_barrier.tmp_path()
        self.addCleanup(shutil.rmtree, home)
        presence = os.path.join(home, "antigravity-cli", "presence")
        os.makedirs(presence)
        lock = os.path.join(presence, f"{TALK}.lock")
        open(lock, "w").close()

        agy_dir = os.path.join(self.proc, "5151")
        os.makedirs(os.path.join(agy_dir, "fd"))
        with open(os.path.join(agy_dir, "stat"), "w") as f:
            f.write("5151 (agy) S 1 " + " ".join(["0"] * 17) + " 888 0 0\n")
        with open(os.path.join(agy_dir, "comm"), "w") as f:
            f.write("agy\n")
        with open(os.path.join(agy_dir, "cmdline"), "wb") as f:
            f.write(f"agy\0--gemini_dir={home}\0".encode("utf-8"))
        os.symlink(lock, os.path.join(agy_dir, "fd", "7"))

        self.assertEqual(seen.answer({"ask": "agy_conversations", "pid": 5151, "start": "888"}),
                         {"ok": True, "found": True, "values": [TALK]})
        self.assertEqual(seen.answer({"ask": "agy_conversations", "pid": 5151, "start": "889"}),
                         {"ok": True, "found": False, "values": []})
        # A non-agy process returns no agy conversations even if queried.
        self.assertEqual(seen.answer({"ask": "agy_conversations", "pid": 4242, "start": "777"}),
                         {"ok": True, "found": False, "values": []})


def user_line(text):
    return json.dumps({"type": "user", "message": {"role": "user",
                                                   "content": [{"type": "text", "text": text}]}},
                      ensure_ascii=False)


def queue_line(text):
    return json.dumps({"type": "queue-operation", "operation": "enqueue", "content": text},
                      ensure_ascii=False)


def assistant_line(text):
    return json.dumps({"type": "assistant", "message": {"role": "assistant",
                                                        "content": [{"type": "text", "text": text}]}},
                      ensure_ascii=False)


class Listen(unittest.TestCase):
    """Where the collector answers: on the socket the socket unit hands over,
    or, handed none, on one it binds itself."""

    def setUp(self):
        self.dir = test_barrier.tmp_path()
        self.addCleanup(shutil.rmtree, self.dir, True)
        for p in (patch.object(seen, "SOCKET_DIR", self.dir), patch.dict(os.environ)):
            p.start()
            self.addCleanup(p.stop)
        for name in ("LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"):
            os.environ.pop(name, None)
        self.unit = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.addCleanup(self.unit.close)
        self.unit.bind(f"\0aacpanel-seen-test-{os.getpid()}")
        self.unit.listen(1)
        # The unit hands over two, and the socket of the collector is second.
        p = patch.object(seen, "LISTEN_FDS_START", self.unit.fileno() - 1)
        p.start()
        self.addCleanup(p.stop)
        self.own = os.path.join(self.dir, seen.SOCKET_NAME)

    def hand(self, pid):
        os.environ.update(LISTEN_PID=str(pid), LISTEN_FDS="2", LISTEN_FDNAMES="other:seen")

    def test_the_socket_the_unit_hands_over_answers(self):
        self.hand(os.getpid())
        sock = seen.listen()
        # The descriptor is the unit's: closed once, by it.
        self.addCleanup(sock.detach)
        self.assertEqual(sock.fileno(), self.unit.fileno())
        self.assertFalse(os.path.exists(self.own))
        for name in ("LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"):
            self.assertNotIn(name, os.environ)
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as asker:
            asker.connect(self.unit.getsockname())
            asker.sendall(b"not json")
            asker.shutdown(socket.SHUT_WR)
            conn, _ = sock.accept()
            seen.handle(conn)
            self.assertFalse(json.loads(asker.recv(seen.MAX_REQUEST).decode("utf-8"))["ok"])

    def test_a_handover_meant_for_another_process_is_not_taken(self):
        self.hand(os.getpid() + 1)
        sock = seen.listen()
        self.addCleanup(sock.close)
        self.assertNotEqual(sock.fileno(), self.unit.fileno())
        self.assertEqual(sock.getsockname(), self.own)
        self.assertNotIn("LISTEN_FDS", os.environ)

    def test_handed_none_the_collector_binds_its_own(self):
        sock = seen.listen()
        self.addCleanup(sock.close)
        self.assertEqual(sock.getsockname(), self.own)
        self.assertEqual(os.stat(self.own).st_mode & 0o777, 0o600)


class Seen(unittest.TestCase):
    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)
        self.was = chat.PROJECTS_DIR
        chat.PROJECTS_DIR = os.path.join(self.dir.name, "projects")
        self.addCleanup(self.restore)
        self.talk = os.path.join(chat.PROJECTS_DIR, "-srv-proj-panel", TALK + ".jsonl")
        os.makedirs(os.path.dirname(self.talk))
        open(self.talk, "w", encoding="utf-8").close()

    def restore(self):
        chat.PROJECTS_DIR = self.was
        with seen._paths_lock:
            seen._paths.clear()

    def append(self, line):
        with open(self.talk, "a", encoding="utf-8") as f:
            f.write(line + "\n")

    def start(self):
        reply = seen.answer({"session": TALK})
        self.assertTrue(reply["ok"])
        self.assertTrue(reply["found"])
        self.assertFalse(reply["seen"])
        return reply["pos"]

    def test_a_prompt_to_a_free_session_is_seen(self):
        pos = self.start()
        self.append(user_line("a delivery check, a prompt longer than the mark"))
        reply = seen.answer({"session": TALK, "pos": pos, "mark": "adeliverycheck,aprompt"})
        self.assertTrue(reply["seen"])
        self.assertFalse(reply["queued"])
        self.assertGreater(reply["pos"], pos)

    def test_a_queued_prompt_is_named_queued(self):
        pos = self.start()
        self.append(queue_line("a prompt into a busy session"))
        reply = seen.answer({"session": TALK, "pos": pos, "mark": "apromptintoabusysession"})
        self.assertTrue(reply["seen"])
        self.assertTrue(reply["queued"])

    def test_a_prompt_with_a_file_is_known_by_its_chip(self):
        pos = self.start()
        self.append(queue_line("[Image #1]"))
        reply = seen.answer({"session": TALK, "pos": pos,
                             "mark": "/srv/files/20260908-035522-shot.png"})
        self.assertTrue(reply["seen"])

    def test_an_earlier_prompt_does_not_count_as_delivery(self):
        text = "this prompt was already sent an hour ago"
        self.append(user_line(text))
        pos = self.start()
        reply = seen.answer({"session": TALK, "pos": pos, "mark": seen.squeeze(text)})
        self.assertFalse(reply["seen"])

    def test_a_quote_by_the_model_does_not_count_as_delivery(self):
        text = "count how much two plus two is"
        pos = self.start()
        self.append(assistant_line(text))
        reply = seen.answer({"session": TALK, "pos": pos, "mark": seen.squeeze(text)})
        self.assertFalse(reply["seen"])

    def test_someone_elses_prompt_does_not_pass_for_ours(self):
        pos = self.start()
        self.append(user_line("a completely different conversation about something else"))
        reply = seen.answer({"session": TALK, "pos": pos, "mark": "ourpromptthatisnotthere"})
        self.assertFalse(reply["seen"])

    def test_text_split_across_lines_is_found(self):
        pos = self.start()
        self.append(user_line("look at the logs\nof the stack and say,\nwhat fell over"))
        reply = seen.answer({"session": TALK, "pos": pos, "mark": "lookatthelogsofthestackandsay"})
        self.assertTrue(reply["seen"])

    def test_a_half_written_record_does_not_move_the_position(self):
        pos = self.start()
        half = user_line("a prompt the core did not finish writing")
        with open(self.talk, "a", encoding="utf-8") as f:
            f.write(half[: len(half) // 2])
        reply = seen.answer({"session": TALK, "pos": pos, "mark": "apromptthecoredidnot"})
        self.assertFalse(reply["seen"])
        self.assertEqual(reply["pos"], pos)
        with open(self.talk, "a", encoding="utf-8") as f:
            f.write(half[len(half) // 2:] + "\n")
        again = seen.answer({"session": TALK, "pos": reply["pos"], "mark": "apromptthecoredidnot"})
        self.assertTrue(again["seen"])

    def test_the_conversation_is_not_there(self):
        reply = seen.answer({"session": "0b0a0f2c-3d1e-4a5b-8c7d-9e0f1a2b3c4d"})
        self.assertTrue(reply["ok"])
        self.assertFalse(reply["found"])
        self.assertFalse(reply["seen"])

    def test_the_conversation_is_not_a_uuid(self):
        reply = seen.answer({"session": "../../../etc/passwd", "pos": 0, "mark": "x"})
        self.assertFalse(reply["found"])

    def test_the_conversation_is_not_named(self):
        self.assertFalse(seen.answer({"pos": 0})["ok"])

    def test_a_long_mark_is_rejected(self):
        reply = seen.answer({"session": TALK, "pos": 0, "mark": "a" * (seen.MAX_MARK + 1)})
        self.assertFalse(reply["ok"])

    def test_the_reply_carries_only_the_fact(self):
        secret = "the bank key hunter2 and a private conversation"
        pos = self.start()
        self.append(user_line(secret))
        reply = seen.answer({"session": TALK, "pos": pos, "mark": "ourpromptthatisnotthere"})
        body = json.dumps(reply, ensure_ascii=False)
        self.assertNotIn("hunter2", body)
        self.assertNotIn(self.talk, body)
        self.assertEqual(set(reply), {"ok", "found", "pos", "seen", "queued"})

    def test_the_path_of_the_conversation_is_remembered_and_checked(self):
        self.assertEqual(seen.locate(TALK), self.talk)
        os.unlink(self.talk)
        self.assertEqual(seen.locate(TALK), "")

    def test_the_socket_answers_json(self):
        pos = self.start()
        self.append(user_line("a prompt that arrived over the socket"))
        here, there = socket.socketpair(socket.AF_UNIX, socket.SOCK_STREAM)
        with here:
            here.sendall(json.dumps({"session": TALK, "pos": pos,
                                     "mark": "apromptthatarrivedoverthesocket"}).encode("utf-8"))
            seen.handle(there)
            reply = json.loads(here.recv(seen.MAX_REQUEST).decode("utf-8"))
        self.assertTrue(reply["seen"])

    def test_garbage_in_the_socket_does_not_break_the_reply(self):
        here, there = socket.socketpair(socket.AF_UNIX, socket.SOCK_STREAM)
        with here:
            here.sendall("not json at all".encode("utf-8"))
            seen.handle(there)
            reply = json.loads(here.recv(seen.MAX_REQUEST).decode("utf-8"))
        self.assertFalse(reply["ok"])


if __name__ == "__main__":
    unittest.main()


class TurnEnded(Seen):
    """Whether the session's own turn is over, for a console busy with the agents it sent off."""

    def turn(self):
        reply = seen.answer({"session": TALK, "ask": "turn"})
        self.assertTrue(reply["ok"])
        return reply["found"], reply["ended"]

    def test_an_answer_that_ended_the_turn_and_the_hooks_after_it(self):
        self.append(json.dumps({"type": "user", "message": {"content": "launch an agent"}}))
        self.append(json.dumps({"type": "assistant", "message": {"stop_reason": "end_turn"}}))
        self.append(json.dumps({"type": "system", "subtype": "stop_hook_summary"}))
        self.assertEqual(self.turn(), (True, True))

    def test_a_prompt_the_news_of_a_task_or_a_call_is_a_turn_going_on(self):
        for last in ({"type": "user", "message": {"content": "write about rivers"}},
                     {"type": "user", "message": {"content": "<task-notification>done</task-notification>"}},
                     {"type": "assistant", "message": {"stop_reason": "tool_use"}}):
            self.append(json.dumps({"type": "assistant", "message": {"stop_reason": "end_turn"}}))
            self.append(json.dumps(last))
            self.assertEqual(self.turn(), (True, False), f"{last} read as a turn that is over")

    def test_the_words_of_an_agent_are_its_own(self):
        self.append(json.dumps({"type": "user", "message": {"content": "write about rivers"}}))
        self.append(json.dumps({"type": "assistant", "isSidechain": True, "message": {"stop_reason": "end_turn"}}))
        self.assertEqual(self.turn(), (True, False))

    def test_a_conversation_with_no_word_yet_is_not_known(self):
        self.assertEqual(self.turn(), (False, False))


class LastMode(Seen):
    """The mode a session in tmux was last in, for a move of it to the stream."""

    START = 1790000000000  # 2026-09-21T14:13:20Z

    def mode(self, since=START):
        reply = seen.answer({"session": TALK, "ask": "mode", "since": since})
        self.assertTrue(reply["ok"])
        return reply["mode"]

    def test_the_last_mode_said_since_the_start(self):
        self.append(json.dumps({"type": "user", "permissionMode": "default", "timestamp": "2026-09-21T14:14:00Z"}))
        self.append(json.dumps({"type": "assistant", "message": {"stop_reason": "end_turn"}}))
        self.append(json.dumps({"type": "user", "permissionMode": "plan", "timestamp": "2026-09-21T14:15:00.5Z"}))
        self.append(json.dumps({"type": "assistant", "message": {"stop_reason": "end_turn"}}))
        self.assertEqual(self.mode(), "plan")

    def test_a_mode_said_before_the_start_is_another_process(self):
        self.append(json.dumps({"type": "user", "permissionMode": "auto", "timestamp": "2026-09-21T14:13:19.999Z"}))
        self.assertEqual(self.mode(), "")

    def test_a_fraction_of_a_second_is_read_as_time_not_as_text(self):
        self.append(json.dumps({"type": "user", "permissionMode": "auto", "timestamp": "2026-09-21T14:13:20.5Z"}))
        self.assertEqual(self.mode(), "auto")

    def test_a_record_of_the_mode_is_dated_by_the_word_before_it(self):
        self.append(json.dumps({"type": "user", "permissionMode": "default", "timestamp": "2026-09-21T14:14:00Z"}))
        self.append(json.dumps({"type": "assistant", "timestamp": "2026-09-21T14:14:05Z"}))
        self.append(json.dumps({"type": "permission-mode", "permissionMode": "plan"}))
        self.assertEqual(self.mode(), "plan", "the mode changed in tmux after the last message is lost")

    def test_a_record_of_the_mode_before_the_start_is_another_process(self):
        self.append(json.dumps({"type": "assistant", "timestamp": "2026-09-21T14:13:00Z"}))
        self.append(json.dumps({"type": "permission-mode", "permissionMode": "plan"}))
        self.assertEqual(self.mode(), "")

    def test_a_start_that_is_not_a_time_is_refused(self):
        for since in (None, "2026-09-21", True, -1):
            reply = seen.answer({"session": TALK, "ask": "mode", "since": since})
            self.assertFalse(reply["ok"], f"since {since!r} was taken")


class AgyWork(unittest.TestCase):
    """Live in-process background tasks and subagents of an agy session."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(dir=os.environ.get("AACP_TEST_TMPDIR"))
        self.addCleanup(self.tmp.cleanup)
        self.sid = "11111111-2222-4333-8444-555555555555"
        self.sub_live = "aaaaaaaa-1111-4222-8333-444444444444"
        self.sub_done = "bbbbbbbb-1111-4222-8333-444444444444"
        logs_dir = os.path.join(self.tmp.name, "antigravity-cli", "brain", self.sid, ".system_generated", "logs")
        os.makedirs(logs_dir)
        self.path = os.path.join(logs_dir, "transcript_full.jsonl")
        seen._paths.clear()

    def write(self, records):
        with open(self.path, "w", encoding="utf-8") as f:
            for r in records:
                f.write(json.dumps(r) + "\n")

    def test_lists_live_tasks_and_subagents_and_skips_finished_or_preborn(self):
        self.write([
            {
                "type": "PLANNER_RESPONSE", "created_at": "2026-12-10T09:00:00Z",
                "tool_calls": [{"id": "c0", "name": "run_command", "args": {"CommandLine": "stale pre-restart cmd"}}],
            },
            {
                "type": "GENERIC", "created_at": "2026-12-10T09:00:01Z", "tool_call_id": "c0",
                "content": "Tool is running as a background task with task id: task-1\n",
            },
            {
                "type": "PLANNER_RESPONSE", "created_at": "2026-12-10T10:01:00Z",
                "tool_calls": [
                    {"id": "c1", "name": "run_command", "args": {"CommandLine": "npm run dev"}},
                    {"id": "c2", "name": "run_command", "args": {"CommandLine": "echo done"}},
                    {"id": "c3", "name": "invoke_subagent", "args": {"Role": "Codebase Researcher", "TypeName": "research"}},
                    {"id": "c4", "name": "invoke_subagent", "args": {"Role": "Finished Helper", "TypeName": "research"}},
                ],
            },
            {
                "type": "GENERIC", "created_at": "2026-12-10T10:01:01Z", "tool_call_id": "c1",
                "content": "Tool is running as a background task with task id: task-2\n",
            },
            {
                "type": "GENERIC", "created_at": "2026-12-10T10:01:02Z", "tool_call_id": "c2",
                "content": "Tool is running as a background task with task id: task-3\n",
            },
            {
                "type": "GENERIC", "created_at": "2026-12-10T10:01:03Z", "tool_call_id": "c3",
                "content": "Created the following subagent:\n" + json.dumps({"conversationId": self.sub_live}),
            },
            {
                "type": "GENERIC", "created_at": "2026-12-10T10:01:04Z", "tool_call_id": "c4",
                "content": "Created the following subagent:\n" + json.dumps({"conversationId": self.sub_done}),
            },
            {
                "type": "SYSTEM_MESSAGE", "created_at": "2026-12-10T10:02:00Z",
                "content": (
                    "[Message] timestamp=2026-12-10T10:02:00Z sender=x/task-3 content=Task id \"task-3\" finished\n"
                    f"[Message] timestamp=2026-12-10T10:02:01Z sender=system content=Subagent {self.sub_done} has gone idle.\n"
                ),
            },
        ])
        born = datetime.datetime(2026, 12, 10, 10, 0, 0, tzinfo=datetime.timezone.utc).timestamp()
        with patch.object(seen, "locate", return_value=self.path), \
                patch.object(seen.ctx, "agy_born", return_value=born):
            reply = seen.answer({"session": self.sid, "ask": "agy_work"})
        self.assertTrue(reply["ok"])
        self.assertTrue(reply["found"])
        self.assertEqual(reply["tasks"], ["npm run dev"])
        self.assertEqual(reply["taskCount"], 1)
        self.assertEqual(reply["agents"], ["Codebase Researcher"])
        self.assertEqual(reply["agentCount"], 1)

    def test_unknown_or_non_agy_session_reports_not_found(self):
        with patch.object(seen, "locate", return_value=""):
            reply = seen.answer({"session": self.sid, "ask": "agy_work"})
        self.assertEqual(reply, {"ok": True, "found": False, "tasks": [], "taskCount": 0, "agents": [], "agentCount": 0})

    def test_agy_work_closes_dead_bash_tasks_when_holder_reports_zero_bg_procs(self):
        self.write([
            {
                "type": "PLANNER_RESPONSE", "created_at": "2026-12-10T10:01:00Z",
                "tool_calls": [
                    {"id": "c1", "name": "run_command", "args": {"CommandLine": "npm run dev"}},
                    {"id": "c2", "name": "invoke_subagent", "args": {"Role": "Worker", "TypeName": "research"}},
                ],
            },
            {
                "type": "GENERIC", "created_at": "2026-12-10T10:01:01Z", "tool_call_id": "c1",
                "content": "Tool is running as a background task with task id: task-2\n",
            },
            {
                "type": "GENERIC", "created_at": "2026-12-10T10:01:02Z", "tool_call_id": "c2",
                "content": "Created the following subagent:\n" + json.dumps({"conversationId": self.sub_live}),
            },
        ])
        born = datetime.datetime(2026, 12, 10, 10, 0, 0, tzinfo=datetime.timezone.utc).timestamp()
        with patch.object(seen, "locate", return_value=self.path), \
                patch.object(seen.ctx, "agy_born", return_value=born):
            with patch.object(seen.held, "summary", return_value={
                "agent": "agy", "sessionId": self.sid, "bgProcs": 1,
            }):
                live_reply = seen.answer({"session": self.sid, "ask": "agy_work"})
            self.assertEqual(live_reply["taskCount"], 1)
            self.assertEqual(live_reply["agentCount"], 1)

            with patch.object(seen.held, "summary", return_value={
                "agent": "agy", "sessionId": self.sid, "bgProcs": 0, "bgClearAt": "2026-12-10T10:05:00Z",
            }):
                clear_reply = seen.answer({"session": self.sid, "ask": "agy_work"})
            self.assertEqual(clear_reply["taskCount"], 0)
            self.assertEqual(clear_reply["tasks"], [])
            self.assertEqual(clear_reply["agentCount"], 1)
