import json
import os
import shutil
import subprocess
import sys
import time
import threading
import unittest
from types import SimpleNamespace
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import agent  # noqa: E402
import asked  # noqa: E402
import ctx  # noqa: E402
import paths  # noqa: E402
import seen  # noqa: E402
import sesstate  # noqa: E402
from collect import workers  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))

UUID_A = "11111111-1111-4111-8111-111111111111"

class SnapshotTime(unittest.TestCase):
    def test_a_session_snapshot_is_dated_before_its_sessions_are_read(self):
        now = [100]
        shared = {}

        def sessions():
            now[0] = 105
            return {"sessions": [{"status": "idle"}], "notes": []}

        def stop(_):
            raise StopIteration

        for name, value in {
            "chat": SimpleNamespace(observe_names=lambda: None),
            "time": SimpleNamespace(time=lambda: now[0]),
            "seen": SimpleNamespace(SESSIONS_WAKE=SimpleNamespace(clear=lambda: None, wait=stop)),
            "sessions": sessions,
        }.items():
            self.addCleanup(setattr, workers, name, getattr(workers, name))
            setattr(workers, name, value)
        with self.assertRaises(StopIteration):
            workers.sessions_worker(shared, threading.Lock(), threading.Event())
        self.assertEqual(shared["at"], 100,
                         "an idle read before readiness looks newer than readiness")
        self.assertEqual(shared["sessions"], [{"status": "idle"}])


class SessionWake(unittest.TestCase):
    def setUp(self):
        self.wake = threading.Event()
        self.patch = patch.object(seen, "SESSIONS_WAKE", self.wake)
        self.patch.start()
        self.addCleanup(self.patch.stop)

    def test_a_wake_between_passes_skips_the_sessions_timeout(self):
        self.run_passes(during=False)

    def test_a_wake_during_a_pass_is_kept_for_the_next_pass(self):
        self.run_passes(during=True)

    def run_passes(self, during):
        shared = {}
        publish = threading.Event()
        calls = []
        waits = []
        now = [100]
        wait = self.wake.wait

        def sessions():
            calls.append(now[0])
            if during and len(calls) == 1:
                seen.answer({"wake": "sessions"})
            return {"sessions": [{"pass": len(calls)}]}

        def pause(timeout):
            waits.append(timeout)
            self.assertTrue(publish.is_set(), "the snapshot loop was not woken after collecting")
            self.assertEqual(shared["sessions"], [{"pass": len(calls)}])
            if len(calls) == 2:
                raise StopIteration
            publish.clear()
            if not during:
                seen.answer({"wake": "sessions"})
            self.assertTrue(wait(0), "the worker lost the wake before waiting")
            return True

        with patch.object(workers, "sessions", sessions), \
                patch.object(workers.chat, "observe_names", lambda: None), \
                patch.object(workers, "time", SimpleNamespace(time=lambda: now[0])), \
                patch.object(self.wake, "wait", pause):
            with self.assertRaises(StopIteration):
                workers.sessions_worker(shared, threading.Lock(), publish)
        self.assertEqual(calls, [100, 100], "the worker slept instead of collecting at once")
        self.assertEqual(waits, [agent.SESSIONS_EVERY] * 2)


class NetLink(unittest.TestCase):
    def test_the_state_and_the_address_are_read_from_a_live_interface(self):
        live = [name for name in agent.net_counters()
                if agent.net_link(name)["addr"]]
        if not live:
            self.skipTest("the machine has no interface with an IPv4 address")

        link = agent.net_link(live[0])
        self.assertIn(link["state"], ("up", "down", "dormant", "unknown"))
        self.assertRegex(link["addr"], r"^\d+\.\d+\.\d+\.\d+$")
        self.assertGreaterEqual(link["speed"], 0)

    def test_a_missing_interface_does_not_break_the_collector(self):
        link = agent.net_link("no-such-interface")
        self.assertEqual(link["addr"], "")
        self.assertEqual(link["speed"], 0)

    def test_the_wifi_speed_does_not_turn_into_minus_one(self):
        for name in agent.net_counters():
            self.assertGreaterEqual(agent.net_link(name)["speed"], 0, name)


class LiveSessionWaits(unittest.TestCase):
    def setUp(self):
        self.dir = test_barrier.tmp_path()
        self.addCleanup(shutil.rmtree, self.dir, ignore_errors=True)
        self._was = agent.CLAUDE_SESSIONS
        agent.CLAUDE_SESSIONS = self.dir
        self.addCleanup(setattr, agent, "CLAUDE_SESSIONS", self._was)
        self.pid = os.getpid()
        self.start = ctx.proc_start(self.pid)

    def write(self, name, file=None, **fields):
        data = {"pid": self.pid, "procStart": self.start, "name": name,
                "sessionId": f"uuid-{file or name}"}
        data.update(fields)
        with open(os.path.join(self.dir, f"{self.pid}-{file or name}.json"), "w") as f:
            json.dump(data, f)

    def test_a_waiting_session_names_the_reason(self):
        self.write("site", status="waiting", waitingFor="input needed")
        self.assertEqual(agent.live_session_waits(), {"site": "input needed"})

    def test_a_busy_session_is_not_waiting(self):
        self.write("aacpanel", status="busy")
        self.assertEqual(agent.live_session_waits(), {})

    def test_a_dead_file_does_not_count(self):
        self.write("site", status="waiting", waitingFor="input needed",
                   procStart="0")
        self.assertEqual(agent.live_session_waits(), {})

    def test_a_daemon_fork_does_not_shadow_its_namesake(self):
        self.write("site", status="waiting", waitingFor="input needed")
        self.write("site", file="site-fork", status="idle", kind="bg")
        self.assertEqual(agent.live_session_waits(), {"site": "input needed"})
        self.assertEqual(agent.live_session_status(), {"site": "waiting"})

    def test_a_reason_without_a_name_is_not_invented(self):
        self.write("site", status="waiting")
        self.assertEqual(agent.live_session_waits(), {})
        self.assertEqual(agent.live_session_status(), {"site": "waiting"})

    def test_all_five_reasons_arrive_as_they_are(self):
        reasons = ["dialog open", "input needed", "sandbox request",
                   "goal proposal", "worker request"]
        for i, reason in enumerate(reasons):
            self.write(f"s{i}", status="waiting", waitingFor=reason)
        self.assertEqual(agent.live_session_waits(),
                         {f"s{i}": r for i, r in enumerate(reasons)})

    def test_an_unknown_reason_is_not_dropped(self):
        self.write("site", status="waiting", waitingFor="brand new thing")
        self.assertEqual(agent.live_session_waits(), {"site": "brand new thing"})

    def test_a_reason_that_is_not_a_string_is_dropped(self):
        self.write("site", status="waiting", waitingFor={"kind": "dialog"})
        self.write("aacpanel", status="waiting", waitingFor="   ")
        self.assertEqual(agent.live_session_waits(), {})

    def test_the_time_of_the_status_change_is_read_next_to_the_status(self):
        self.write("site", status="waiting", waitingFor="input needed",
                   statusUpdatedAt=1788795235163)
        self.assertEqual(agent.live_session_status_at(), {"site": 1788795235163})

    def test_a_time_that_is_not_a_number_is_not_invented(self):
        self.write("a", status="waiting")
        self.write("b", status="waiting", statusUpdatedAt="yesterday")
        self.write("c", status="waiting", statusUpdatedAt=True)
        self.write("d", status="waiting", statusUpdatedAt=0)
        self.write("site", status="waiting", statusUpdatedAt=1788795235163)
        self.write("site", file="site-2", status="waiting")
        self.assertEqual(agent.live_session_status_at(), {"site": 1788795235163})

    def test_a_session_with_remote_control_on_gives_its_address(self):
        self.write("site", status="idle", bridgeSessionId="session_01AaaaBbbbCcccDdddEeeeFf")
        self.write("aacpanel", status="idle")
        self.write("book", status="idle", bridgeSessionId="  ")
        self.assertEqual(agent.live_session_remote(),
                         {"site": "https://claude.ai/code/session_01AaaaBbbbCcccDdddEeeeFf"})




class Sessions(unittest.TestCase):
    def setUp(self):
        self.addCleanup(setattr, agent, "CLAUDE_SESSIONS", agent.CLAUDE_SESSIONS)
        self.root = test_barrier.tmp_path(prefix="sessions-")
        self.addCleanup(shutil.rmtree, self.root, True)
        agent.CLAUDE_SESSIONS = os.path.join(self.root, "sessions")
        os.makedirs(agent.CLAUDE_SESSIONS)
        self.addCleanup(setattr, agent.ctx, "sessions", agent.ctx.sessions)
        self.addCleanup(setattr, asked, "BOOK", asked.BOOK)
        asked.BOOK = asked.Book(os.path.join(self.root, "asked.json"))

    def rows(self, *rows):
        agent.ctx.sessions = lambda: {"sessions": list(rows), "notes": []}

    def test_no_external_process_is_started_for_the_sessions(self):
        self.addCleanup(setattr, subprocess, "run", subprocess.run)

        def deny(*a, **k):
            raise AssertionError(f"the sessions start an external process again: {a[:1]}")

        subprocess.run = deny
        self.rows({"session": "aacpanel", "sessionId": UUID_A, "pct": 12.0})
        self.assertEqual(agent.sessions()["sessions"][0]["pct"], 12.0)

    def test_the_opening_key_names_the_exact_live_process(self):
        from collect import live

        self.rows({"session": "worker", "sessionId": UUID_A})
        with patch.object(live, "live_session_files", return_value=[{"sessionId": UUID_A, "pid": 4321}]), \
                patch.object(ctx, "proc_start", return_value="12345"):
            row = agent.sessions()["sessions"][0]
        self.assertEqual(row["openedKey"], "process-4321-12345")

    def test_the_sweep_of_the_questions_does_not_touch_the_store_of_the_machine(self):
        self.assertNotEqual(asked.BOOK.path, paths.state("asked.json"),
                            "the run writes to the question store of the machine")
        asked.BOOK.put({"sessionId": UUID_A, "toolUseId": "toolu_live",
                        "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                        "questions": [{"text": "?"}]})
        self.rows({"session": "aacpanel", "sessionId": UUID_A, "pct": 1.0})
        agent.sessions()
        self.assertIsNotNone(asked.BOOK.of(UUID_A), "the sweep dropped the question of a live session")

    def test_a_failed_calculation_travels_as_a_note(self):
        def boom():
            raise OSError("the transcripts are not readable")

        agent.ctx.sessions = boom
        data = agent.sessions()
        self.assertEqual(data["sessions"], [])
        self.assertTrue(data["notes"], "the failure to parse went unnoticed")

    def test_the_session_state_is_read_from_the_transcript_in_the_row(self):
        seen = []

        class Cache:
            def state(self, path, born=None):
                seen.append(path)
                return None

            def forget(self, alive):
                pass

        self.addCleanup(setattr, agent, "SESSION_STATE", agent.SESSION_STATE)
        agent.SESSION_STATE = Cache()
        path = f"/home/x/.claude/projects/-opt-p/{UUID_A}.jsonl"
        self.rows({"session": "aacpanel", "sessionId": UUID_A, "transcript": path})
        agent.sessions()
        self.assertEqual(seen, [path])

    def test_a_limit_hit_reaches_the_session_row_until_the_next_reply(self):
        path = os.path.join(self.root, "talk.jsonl")
        self.addCleanup(setattr, agent, "SESSION_STATE", agent.SESSION_STATE)
        agent.SESSION_STATE = sesstate.Cache()
        with open(path, "w", encoding="utf-8") as f:
            f.write(json.dumps({"type": "assistant", "timestamp": "2026-08-25T10:00:00Z",
                                "isApiErrorMessage": True, "error": "rate_limit",
                                "apiError": "usage_limit_reached", "message": {"content": []}}) + "\n")
        self.rows({"session": "aacpanel", "sessionId": UUID_A, "transcript": path, "status": "idle"})
        self.assertEqual(agent.sessions()["sessions"][0].get("limitHit"),
                         {"at": "2026-08-25T10:00:00Z", "window": ""})
        with open(path, "a", encoding="utf-8") as f:
            f.write(json.dumps({"type": "assistant", "message": {"content": []}}) + "\n")
        self.rows({"session": "aacpanel", "sessionId": UUID_A, "transcript": path, "status": "idle"})
        self.assertNotIn("limitHit", agent.sessions()["sessions"][0])

    def test_a_question_the_turn_outlived_leaves_the_row(self):
        # The hook reported a call the conversation never made: the row must not
        # go on saying the session waits for an answer after its turn is over.
        state = sesstate.State()
        state.ended = "2026-09-26T15:47:07.105Z"

        class Cache:
            def state(self, path, born=None):
                return state

            def forget(self, alive):
                pass

        self.addCleanup(setattr, agent, "SESSION_STATE", agent.SESSION_STATE)
        agent.SESSION_STATE = Cache()
        asked.BOOK.put({"sessionId": UUID_A, "toolUseId": "toolu_ghost", "at": "2026-09-26T15:42:30Z",
                        "questions": [{"text": "What next?", "header": "Next"}]})
        path = f"/home/x/.claude/projects/-opt-p/{UUID_A}.jsonl"
        self.rows({"session": "aacpanel", "sessionId": UUID_A, "transcript": path})
        row = agent.sessions()["sessions"][0]
        self.assertNotIn("ask", row, "the row still offers a question nobody can answer")
        self.assertIsNone(asked.BOOK.of(UUID_A))

    def test_a_question_that_hangs_is_named_on_the_row_by_its_id(self):
        # The screen that answered a question stops saying the session asks
        # before the next snapshot drops it: it knows the question by its id.
        state = sesstate.State()

        class Cache:
            def state(self, path, born=None):
                return state

            def forget(self, alive):
                pass

        self.addCleanup(setattr, agent, "SESSION_STATE", agent.SESSION_STATE)
        agent.SESSION_STATE = Cache()
        at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        asked.BOOK.put({"sessionId": UUID_A, "toolUseId": "toolu_next", "at": at,
                        "questions": [{"text": "What next?", "header": "Next"}]})
        self.addCleanup(asked.BOOK.drop, UUID_A)
        path = f"/home/x/.claude/projects/-opt-p/{UUID_A}.jsonl"
        self.rows({"session": "aacpanel", "sessionId": UUID_A, "transcript": path})
        row = agent.sessions()["sessions"][0]
        self.assertEqual(row.get("ask"), {"header": "Next", "text": "What next?", "count": 1,
                                          "at": at, "toolUseId": "toolu_next"})

    def test_the_birth_of_the_process_reaches_the_session_state(self):
        seen = []

        class Cache:
            def state(self, path, born=None):
                seen.append(born)
                return None

            def forget(self, alive):
                pass

        self.addCleanup(setattr, agent, "SESSION_STATE", agent.SESSION_STATE)
        agent.SESSION_STATE = Cache()
        pid = os.getpid()
        with open(os.path.join(agent.CLAUDE_SESSIONS, f"{pid}.json"), "w") as f:
            json.dump({"pid": pid, "procStart": agent.ctx.proc_start(pid),
                       "name": "aacpanel", "sessionId": UUID_A}, f)
        self.rows({"session": "aacpanel", "sessionId": UUID_A,
                   "transcript": f"/home/x/.claude/projects/-opt-p/{UUID_A}.jsonl"})
        agent.sessions()
        self.assertEqual(seen, [agent.ctx.started_at(pid)])
        self.assertGreater(seen[0], 0)

    def test_the_path_to_the_transcript_does_not_leak_outside(self):
        self.rows({"session": "aacpanel", "sessionId": UUID_A,
                   "transcript": f"/home/x/.claude/projects/-opt-p/{UUID_A}.jsonl"})
        row = agent.sessions()["sessions"][0]
        self.assertNotIn("transcript", row)
        self.assertEqual(row["sessionId"], UUID_A)

    def test_the_permission_mode_travels_in_the_row_as_it_is(self):
        self.rows({"session": "aacpanel", "sessionId": UUID_A,
                   "mode": "bypassPermissions", "modeAt": "2026-09-01T00:00:00Z"})
        row = agent.sessions()["sessions"][0]
        self.assertEqual(row["mode"], "bypassPermissions")
        self.assertEqual(row["modeAt"], "2026-09-01T00:00:00Z")

    def test_an_unknown_mode_stays_unknown(self):
        self.rows({"session": "aacpanel", "sessionId": UUID_A})
        self.assertNotIn("mode", agent.sessions()["sessions"][0])

    def test_the_time_of_the_status_change_travels_in_the_row_next_to_the_status(self):
        pid = os.getpid()
        with open(os.path.join(agent.CLAUDE_SESSIONS, f"{pid}.json"), "w") as f:
            json.dump({"pid": pid, "procStart": agent.ctx.proc_start(pid),
                       "name": "aacpanel", "sessionId": UUID_A,
                       "status": "waiting", "waitingFor": "input needed",
                       "statusUpdatedAt": 1788795235163}, f)
        self.rows({"session": "aacpanel", "sessionId": UUID_A})
        row = agent.sessions()["sessions"][0]
        self.assertEqual(row["status"], "waiting")
        self.assertEqual(row["statusUpdatedAt"], 1788795235163)

    def test_the_address_of_remote_control_travels_in_the_row(self):
        pid = os.getpid()
        with open(os.path.join(agent.CLAUDE_SESSIONS, f"{pid}.json"), "w") as f:
            json.dump({"pid": pid, "procStart": agent.ctx.proc_start(pid),
                       "name": "aacpanel", "sessionId": UUID_A, "status": "idle",
                       "bridgeSessionId": "session_01AaaaBbbbCcccDdddEeeeFf"}, f)
        self.rows({"session": "aacpanel", "sessionId": UUID_A})
        row = agent.sessions()["sessions"][0]
        self.assertEqual(row["remote"], "https://claude.ai/code/session_01AaaaBbbbCcccDdddEeeeFf")


class PassDeduplicationAndTimers(unittest.TestCase):
    def test_observe_and_sessions_read_session_files_and_proc_once_per_pass(self):
        import builtins
        import archive
        import chat
        import held
        from collect import live

        root = test_barrier.tmp_path(prefix="single-pass-")
        self.addCleanup(shutil.rmtree, root, True)
        sessions_dir = os.path.join(root, "sessions")
        proc_dir = os.path.join(root, "proc")
        os.makedirs(sessions_dir)
        os.makedirs(proc_dir)
        with open(os.path.join(proc_dir, "stat"), "w", encoding="utf-8") as f:
            f.write("cpu 0 0 0 0\nbtime 1791640000\n")
        pid = 7001
        pdir = os.path.join(proc_dir, str(pid))
        os.makedirs(os.path.join(pdir, "fd"))
        with open(os.path.join(pdir, "comm"), "w", encoding="utf-8") as f:
            f.write("claude\n")
        with open(os.path.join(pdir, "cmdline"), "wb") as f:
            f.write(b"claude\0")
        with open(os.path.join(pdir, "stat"), "w", encoding="utf-8") as f:
            f.write(f"{pid} (claude) S 1 " + " ".join(["0"] * 17) + " 500 0 0\n")
        sfile = os.path.join(sessions_dir, f"{pid}.json")
        with open(sfile, "w", encoding="utf-8") as f:
            json.dump({"pid": pid, "sessionId": UUID_A, "cwd": "/opt/x", "name": "lab", "procStart": "500"}, f)

        old_live, old_sessions, old_proc = archive.LIVE, agent.CLAUDE_SESSIONS, ctx.PROC
        archive.LIVE = sessions_dir
        agent.CLAUDE_SESSIONS = sessions_dir
        ctx.PROC = proc_dir
        self.addCleanup(setattr, archive, "LIVE", old_live)
        self.addCleanup(setattr, agent, "CLAUDE_SESSIONS", old_sessions)
        self.addCleanup(setattr, ctx, "PROC", old_proc)

        file_opens = [0]
        proc_scans = [0]
        real_open = builtins.open
        real_listdir = os.listdir

        def spy_open(file, *args, **kwargs):
            if os.fspath(file) == sfile:
                file_opens[0] += 1
            return real_open(file, *args, **kwargs)

        def spy_listdir(path="."):
            if os.fspath(path) == proc_dir:
                proc_scans[0] += 1
            return real_listdir(path)

        with patch.object(builtins, "open", spy_open), \
                patch.object(os, "listdir", spy_listdir), \
                patch.object(chat, "claude_path", return_value=""), \
                patch.object(held, "stream_dir", return_value=os.path.join(root, "stream")):
            with held.snapshot(), ctx.snapshot():
                chat.observe_names()
                live.sessions()
        self.assertEqual(file_opens[0], 1, "sessions/*.json must be parsed once per pass")
        self.assertLessEqual(proc_scans[0], 1, "/proc must be listed at most once per pass")
