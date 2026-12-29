"""Tests for agy background tasks, task logs, native subagents, row['work'], and session_open children."""

import json
import os
import unittest
from unittest import mock

import test_barrier  # noqa: F401

import agy_state
import ctx
import held
import opened
from chat import agy as agy_chat, server
from sesstate.limits import MAX_ITEMS


PARENT_ID = "9d6660d1-d64d-46f9-85c4-0d24483e7fbd"
SUB_ID = "690a6e3a-8226-48c2-92a3-2ea5df6f460d"
SUB2_ID = "994df2fc-5952-4983-aade-ea7bd0dd282c"
CLAUDE_PARENT = "11111111-2222-3333-4444-555555555555"
CODEX_PARENT = "01a12345-0000-7000-8000-00000000abcd"
CHILD_CLAUDE = "22222222-3333-4444-5555-666666666666"
CHILD_CODEX = "01a25750-1bcf-7693-99ae-bd238da4ba32"
CHILD_AGY = "9c772bb2-7efc-49a3-914c-2a76a6982483"
CLOSED_CHILD = "33333333-4444-5555-6666-777777777777"


def _write_jsonl(path, records):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        for rec in records:
            f.write(json.dumps(rec) + "\n")


def _append_jsonl(path, records):
    with open(path, "a", encoding="utf-8") as f:
        for rec in records:
            f.write(json.dumps(rec) + "\n")


def _agy_transcript(home, sid, records):
    path = agy_chat.transcript_of(home, sid)
    _write_jsonl(path, records)
    return path


def _planner(step, at, tool_calls, model="gemini-4-neon-high", tokens=1000, status="DONE"):
    return {
        "step_index": step,
        "type": "PLANNER_RESPONSE",
        "status": status,
        "created_at": at,
        "model": model,
        "input_tokens": tokens,
        "output_tokens": 50,
        "tool_calls": tool_calls,
    }


def _generic(step, at, content, status="DONE", error=""):
    rec = {
        "step_index": step,
        "type": "GENERIC",
        "status": status,
        "created_at": at,
        "content": content,
    }
    if error:
        rec["error"] = error
    return rec


def _sysmsg(step, at, msg_ts, sender, body):
    return {
        "step_index": step,
        "type": "SYSTEM_MESSAGE",
        "status": "DONE",
        "created_at": at,
        "content": (
            "<SYSTEM_MESSAGE>\n"
            f"[Message] timestamp={msg_ts} sender={sender} priority=MESSAGE_PRIORITY_HIGH "
            f"content={body}\n"
            "</SYSTEM_MESSAGE>"
        ),
    }


class AgyBackgroundTasksTest(unittest.TestCase):
    def setUp(self):
        self.tmp = test_barrier.tmp_dir(prefix="agy-work-")
        self.addCleanup(self.tmp.cleanup)
        self.home = os.path.join(self.tmp.name, "agy-home")
        self.cache = agy_state.Cache()

    def test_background_command_lifecycle_and_false_positive_guard(self):
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-08T10:00:00Z", [
                {"name": "run_command", "args": {"CommandLine": "make check", "toolSummary": "Full check"}},
                {"name": "run_command", "args": {"CommandLine": "cat other.log", "toolSummary": "Read log"}},
            ]),
            _generic(
                2, "2026-12-08T10:00:01Z",
                f"Created At: 2026-12-08T17:00:00+07:00\n"
                f"Tool is running as a background task with task id: {PARENT_ID}/task-2\n"
                f"Task Description: make check\n"
                f"Task logs are available at: file:///tmp/task-2.log",
                status="RUNNING",
            ),
            # A completed command printing another transcript must not register a task.
            _generic(
                3, "2026-12-08T10:00:02Z",
                "Created At: 2026-12-08T17:00:01+07:00\nCompleted At: 2026-12-08T17:00:02+07:00\n"
                "Command exited with code 0.\n\nCommand output:\n"
                f"Tool is running as a background task with task id: {PARENT_ID}/task-99\n",
            ),
        ])

        snap = self.cache.of(path)
        self.assertEqual([t["id"] for t in snap["tasks"]], ["task-2"])
        task = snap["tasks"][0]
        self.assertEqual(task["text"], "make check")
        self.assertEqual(task["kind"], "bash")
        self.assertFalse(task["done"])
        self.assertEqual(task["at"], "2026-12-08T10:00:00Z")

        # Heartbeat keeps the task open and records its event timestamp.
        _append_jsonl(path, [
            _sysmsg(4, "2026-12-08T10:02:00Z", "2026-12-08T10:02:00Z", f"{PARENT_ID}/task-2",
                    "Background command is still running after 120s: make check"),
        ])
        snap = self.cache.of(path)
        self.assertFalse(snap["tasks"][0]["done"])
        self.assertEqual(snap["tasks"][0]["event"], "2026-12-08T10:02:00Z")

        # Automatic SYSTEM_MESSAGE closes the task even without model polling.
        _append_jsonl(path, [
            _sysmsg(5, "2026-12-08T10:04:01Z", "2026-12-08T10:04:00Z", f"{PARENT_ID}/task-2",
                    f'Task id "{PARENT_ID}/task-2" finished with result:\nCommand exited with code 0.'),
        ])
        snap = self.cache.of(path)
        self.assertTrue(snap["tasks"][0]["done"])
        self.assertEqual(snap["tasks"][0]["doneAt"], "2026-12-08T10:04:00Z")

    def test_manage_task_status_kill_and_list(self):
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-08T10:00:00Z", [
                {"name": "run_command", "args": {"CommandLine": "sleep 60"}},
                {"name": "run_command", "args": {"CommandLine": "sleep 90"}},
                {"name": "run_command", "args": {"CommandLine": "sleep 120"}},
            ]),
            _generic(2, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-2", status="RUNNING"),
            _generic(3, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-3", status="RUNNING"),
            _generic(4, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-4", status="RUNNING"),
            _planner(5, "2026-12-08T10:01:00Z", [
                {"name": "manage_task", "args": {"Action": "status", "TaskId": f"{PARENT_ID}/task-2"}},
                {"name": "manage_task", "args": {"Action": "kill", "TaskId": f"{PARENT_ID}/task-3"}},
            ]),
            _generic(6, "2026-12-08T10:01:01Z",
                     f"Completed At: 2026-12-08T17:01:01+07:00\nTask: {PARENT_ID}/task-2\nStatus: DONE\nLog: file:///x"),
            _generic(7, "2026-12-08T10:01:02Z",
                     f'Completed At: 2026-12-08T17:01:02+07:00\nTask "{PARENT_ID}/task-3" cancelled.'),
        ])
        by_id = {t["id"]: t for t in self.cache.of(path)["tasks"]}
        self.assertTrue(by_id["task-2"]["done"])
        self.assertEqual(by_id["task-2"]["doneAt"], "2026-12-08T10:01:01Z")
        self.assertTrue(by_id["task-3"]["done"])
        self.assertFalse(by_id["task-4"]["done"])

        _append_jsonl(path, [
            _planner(8, "2026-12-08T10:02:00Z", [{"name": "manage_task", "args": {"Action": "list"}}]),
            _generic(9, "2026-12-08T10:02:01Z", "No background tasks are currently running."),
        ])
        by_id = {t["id"]: t for t in self.cache.of(path)["tasks"]}
        self.assertTrue(by_id["task-4"]["done"])

    def test_schedule_timer_cron_and_process_birth_cutoff(self):
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-08T10:00:00Z", [
                {"name": "schedule", "args": {"DurationSeconds": 120, "Prompt": "check CI"}},
                {"name": "schedule", "args": {"CronExpression": "*/5 * * * *", "Prompt": "poll status"}},
                {"name": "run_command", "args": {"CommandLine": "long-build"}},
            ]),
            _generic(2, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-2", status="RUNNING"),
            _generic(3, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-3", status="RUNNING"),
            _generic(4, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-4", status="RUNNING"),
        ])
        by_id = {t["id"]: t for t in self.cache.of(path)["tasks"]}
        self.assertEqual(by_id["task-2"]["kind"], "wake")
        self.assertEqual(by_id["task-2"]["due"], "2026-12-08T10:02:00Z")
        self.assertEqual(by_id["task-3"]["kind"], "cron")
        self.assertTrue(by_id["task-3"]["repeats"])
        self.assertEqual(by_id["task-3"]["schedule"], "*/5 * * * *")

        # Process restarted at 10:10:00Z closes older bash tasks and drops older alarms.
        born = agy_state._epoch("2026-12-08T10:10:00Z")
        after_restart = self.cache.of(path, born=born)
        self.assertEqual([t["id"] for t in after_restart["tasks"]], ["task-4"])
        self.assertTrue(after_restart["tasks"][0]["done"])
        self.assertEqual(after_restart["tasks"][0]["doneAt"], "2026-12-08T10:10:00Z")

        # Firing the one-shot wake removes it; firing the repeating cron keeps it.
        _append_jsonl(path, [
            _sysmsg(5, "2026-12-08T10:02:00Z", "2026-12-08T10:02:00Z", f"{PARENT_ID}/task-2", "check CI"),
            _sysmsg(6, "2026-12-08T10:05:00Z", "2026-12-08T10:05:00Z", f"{PARENT_ID}/task-3", "poll status"),
        ])
        by_id = {t["id"]: t for t in self.cache.of(path)["tasks"]}
        self.assertNotIn("task-2", by_id)
        self.assertIn("task-3", by_id)
        self.assertEqual(by_id["task-3"]["event"], "2026-12-08T10:05:00Z")

    def test_task_output_reads_tail_and_blocks_traversal(self):
        path = _agy_transcript(self.home, PARENT_ID, [])
        conv_dir = os.path.dirname(os.path.dirname(os.path.dirname(path)))
        tasks_dir = os.path.join(conv_dir, ".system_generated", "tasks")
        os.makedirs(tasks_dir, exist_ok=True)
        log_path = os.path.join(tasks_dir, "task-7.log")
        payload = "line\n" * 6000  # > TASK_TAIL (24 KiB)
        with open(log_path, "w", encoding="utf-8") as f:
            f.write(payload)

        out = agy_state.task_output(path, "task-7")
        self.assertIsNotNone(out)
        self.assertTrue(out["cut"])
        self.assertEqual(out["size"], len(payload.encode("utf-8")))
        self.assertEqual(len(out["text"].encode("utf-8")), agy_state.TASK_TAIL)

        # Reject invalid ids and symlinks escaping .system_generated/tasks.
        secret = os.path.join(self.tmp.name, "secret.txt")
        with open(secret, "w", encoding="utf-8") as f:
            f.write("top-secret")
        os.symlink(secret, os.path.join(tasks_dir, "task-8.log"))
        self.assertIsNone(agy_state.task_output(path, "../secret"))
        self.assertIsNone(agy_state.task_output(path, "task-8"))
        self.assertIsNone(agy_state.task_output(path, "task-999"))

    def test_bg_clear_closes_open_bash_tasks_only_and_guards_newer_events(self):
        sub_full = _agy_transcript(self.home, SUB_ID, [
            _planner(1, "2026-12-08T10:00:05Z", [{"name": "read_file", "args": {"Path": "/srv/a.py"}}]),
        ])
        self.assertTrue(os.path.isfile(sub_full))
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-08T10:00:00Z", [
                {"name": "run_command", "args": {"CommandLine": "chrome --headless"}},
                {"name": "schedule", "args": {"DurationSeconds": 120, "Prompt": "check later"}},
                {"name": "schedule", "args": {"CronExpression": "*/5 * * * *", "Prompt": "poll"}},
                {"name": "invoke_subagent", "args": {"Role": "Scout", "TypeName": "research", "Prompt": "Look"}},
            ]),
            _generic(2, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-2", status="RUNNING"),
            _generic(3, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-3", status="RUNNING"),
            _generic(4, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-4", status="RUNNING"),
            _generic(5, "2026-12-08T10:00:01Z",
                     "Created the following subagent:\n" + json.dumps({"conversationId": SUB_ID})),
        ])

        # Without bg_clear (live children or older holder): bash task stays open.
        snap = self.cache.of(path)
        by_id = {t["id"]: t for t in snap["tasks"]}
        self.assertFalse(by_id["task-2"]["done"])

        # A bgClearAt older than the GENERIC background-start record (even if after PLANNER)
        # must not close the newly started bash task.
        snap = self.cache.of(path, bg_clear="2026-12-08T10:00:00.500Z")
        by_id = {t["id"]: t for t in snap["tasks"]}
        self.assertFalse(by_id["task-2"]["done"])

        # bgClearAt at or after start closes bash task, leaving alarms and subagent open.
        snap = self.cache.of(path, bg_clear="2026-12-08T10:05:00Z")
        by_id = {t["id"]: t for t in snap["tasks"]}
        self.assertTrue(by_id["task-2"]["done"])
        self.assertEqual(by_id["task-2"]["doneAt"], "2026-12-08T10:05:00Z")
        self.assertFalse(by_id["task-3"]["done"])
        self.assertFalse(by_id["task-4"]["done"])
        self.assertEqual(snap["agents"][0]["status"], "active")

        # Heartbeat newer than bgClearAt keeps task open; newer bgClearAt closes it with canonical UTC.
        _append_jsonl(path, [
            _sysmsg(6, "2026-12-08T10:06:00Z", "2026-12-08T10:06:00Z", f"{PARENT_ID}/task-2",
                    "Background command is still running after 360s: chrome"),
        ])
        still = self.cache.of(path, bg_clear="2026-12-08T10:05:00Z")
        self.assertFalse({t["id"]: t for t in still["tasks"]}["task-2"]["done"])
        closed = self.cache.of(path, bg_clear="2026-12-08T10:06:00.500Z")
        t2 = {t["id"]: t for t in closed["tasks"]}["task-2"]
        self.assertTrue(t2["done"])
        self.assertEqual(t2["doneAt"], "2026-12-08T10:06:00.500000Z")


class AgyNativeSubagentsTest(unittest.TestCase):
    def setUp(self):
        self.tmp = test_barrier.tmp_dir(prefix="agy-sub-")
        self.addCleanup(self.tmp.cleanup)
        self.home = os.path.join(self.tmp.name, "agy-home")
        self.cache = agy_state.Cache()

    def test_subagent_spawn_enrichment_wake_and_settlement(self):
        sub_log = os.path.join(
            self.home, "antigravity-cli", "brain", SUB_ID, ".system_generated", "logs", "transcript.jsonl"
        )
        sub_full = _agy_transcript(self.home, SUB_ID, [
            _sysmsg(0, "2026-12-08T10:00:02Z", "2026-12-08T10:00:02Z", PARENT_ID, "Audit backend"),
            _planner(1, "2026-12-08T10:00:05Z", [{"name": "read_file", "args": {"Path": "/srv/a.py"}}],
                     model="gemini-4-neon-xhigh", tokens=42000),
        ])
        parent = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-08T10:00:00Z", [{
                "name": "invoke_subagent",
                "args": {"Role": "Backend Auditor", "TypeName": "research", "Prompt": "Audit backend"},
            }]),
            _generic(
                2, "2026-12-08T10:00:01Z",
                "Created At: 2026-12-08T17:00:00+07:00\nCompleted At: 2026-12-08T17:00:01+07:00\n"
                "Created the following subagent:\n"
                + json.dumps({"conversationId": SUB_ID, "logAbsoluteUri": f"file://{sub_log}"})
                + "\nThe subagent will send you a message when it has completed its task.",
            ),
        ])

        snap = self.cache.of(parent)
        self.assertEqual(len(snap["agents"]), 1)
        agent = snap["agents"][0]
        self.assertEqual(agent["agent"], "agy")
        self.assertEqual(agent["kind"], "subagent")
        self.assertEqual(agent["id"], SUB_ID)
        self.assertEqual(agent["name"], "Backend Auditor")
        self.assertEqual(agent["text"], "research")
        self.assertEqual(agent["status"], "active")
        self.assertEqual(agent["model"], "gemini-4-neon")
        self.assertEqual(agent["tokens"], 42050)

        # Subagent finishes its turn without emitting "has gone idle" -> settles via own transcript.
        _append_jsonl(sub_full, [
            _generic(2, "2026-12-08T10:00:06Z", "file content"),
            _planner(3, "2026-12-08T10:01:00Z", [], model="gemini-4-neon-xhigh", tokens=50000),
        ])
        _append_jsonl(parent, [
            _sysmsg(3, "2026-12-08T10:01:00Z", "2026-12-08T10:01:00Z", SUB_ID, "Audit report done"),
        ])
        snap = self.cache.of(parent)
        agent = snap["agents"][0]
        self.assertEqual(agent["status"], "completed")
        self.assertEqual(agent["doneAt"], "2026-12-08T10:01:00Z")
        self.assertEqual(agent["reportedAt"], "2026-12-08T10:01:00Z")

        # Parent sends a follow-up message -> subagent wakes back to active until it writes a newer reply.
        _append_jsonl(parent, [
            _planner(4, "2026-12-08T10:02:00Z", [{"name": "send_message", "args": {"Recipient": SUB_ID, "Message": "more"}}]),
            _generic(5, "2026-12-08T10:02:01Z", "Sent message."),
        ])
        snap = self.cache.of(parent)
        self.assertEqual(snap["agents"][0]["status"], "active")

        # Explicit kill transitions it to stopped.
        _append_jsonl(parent, [
            _planner(6, "2026-12-08T10:03:00Z", [
                {"name": "manage_subagents", "args": {"Action": "kill", "ConversationIds": [SUB_ID]}},
            ]),
            _generic(7, "2026-12-08T10:03:01Z", "Killed subagent."),
        ])
        snap = self.cache.of(parent)
        self.assertEqual(snap["agents"][0]["status"], "stopped")
        self.assertEqual(snap["agents"][0]["doneAt"], "2026-12-08T10:03:01Z")

    def test_server_serves_agy_state_task_log_and_subagent_feed(self):
        sub_full = _agy_transcript(self.home, SUB_ID, [
            _planner(1, "2026-12-08T10:00:05Z", [], model="gemini-4-neon-high", tokens=10000),
        ])
        parent = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-08T10:00:00Z", [
                {"name": "run_command", "args": {"CommandLine": "go test ./..."}},
                {"name": "invoke_subagent", "args": {"Role": "Scout", "TypeName": "research", "Prompt": "Look"}},
            ]),
            _generic(2, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-2", status="RUNNING"),
            _generic(3, "2026-12-08T10:00:01Z",
                     "Created the following subagent:\n" + json.dumps({"conversationId": SUB_ID}) + "\nDone."),
        ])
        tasks_dir = os.path.join(os.path.dirname(os.path.dirname(os.path.dirname(parent))), ".system_generated", "tasks")
        os.makedirs(tasks_dir, exist_ok=True)
        with open(os.path.join(tasks_dir, "task-2.log"), "w", encoding="utf-8") as f:
            f.write("PASS ok\n")

        with mock.patch("contours.agy_homes", return_value=[("work", self.home)]), \
             mock.patch("ctx.agy_born", return_value=None):
            reply = server.answer({"session": PARENT_ID, "state": True})
            self.assertTrue(reply["ok"], reply)
            self.assertEqual([t["id"] for t in reply["state"]["tasks"]], ["task-2"])
            self.assertEqual([a["id"] for a in reply["state"]["agents"]], [SUB_ID])

            log_reply = server.answer({"session": PARENT_ID, "task": {"id": "task-2"}})
            self.assertTrue(log_reply["ok"], log_reply)
            self.assertIn("PASS ok", log_reply["text"])

            # Opening the subagent's own conversation UUID serves its feed directly.
            self.assertTrue(os.path.isfile(sub_full))
            sub_reply = server.answer({"session": SUB_ID, "limit": 20})
            self.assertTrue(sub_reply["ok"], sub_reply)

    def test_agy_row_work_counts_tasks_wakes_and_native_agents_only(self):
        parent = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-08T10:00:00Z", [
                {"name": "run_command", "args": {"CommandLine": "make build"}},
                {"name": "schedule", "args": {"DurationSeconds": 60, "Prompt": "wake"}},
                {"name": "invoke_subagent", "args": {"Role": "Worker", "TypeName": "self", "Prompt": "Work"}},
            ]),
            _generic(2, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-2", status="RUNNING"),
            _generic(3, "2026-12-08T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-3", status="RUNNING"),
            _generic(4, "2026-12-08T10:00:01Z",
                     "Created the following subagent:\n" + json.dumps({"conversationId": SUB_ID})),
        ])
        data = {
            "sessionId": PARENT_ID, "name": "harness-v3", "agent": "agy",
            "agyHome": self.home, "contour": "work", "cwd": "/srv/repo",
            "transcript": parent, "busy": False,
        }
        row = ctx.agy_row(data, waits={"observers": 1})
        self.assertEqual(row["work"], {"tasks": 2, "agents": 1, "wakes": 1, "observers": 1, "names": ["make build", "Worker"]})

        # Same count for panel tmux and outside agy rows.
        proc = {
            "pid": 0, "procStart": "", "name": "harness-tmux", "home": self.home,
            "contour": "work", "sessionId": PARENT_ID, "transcript": parent,
            "cwd": "/srv/repo", "born": None, "startModel": "", "startEffort": "",
            "remoteControl": False, "envParent": "",
        }
        trow = ctx.agy_tmux_row(proc)
        self.assertEqual(trow["work"], {"tasks": 2, "agents": 1, "wakes": 1, "names": ["make build", "Worker"]})
        orow = ctx.agy_own_row(proc)
        self.assertEqual(orow["work"], {"tasks": 2, "agents": 1, "wakes": 1, "names": ["make build", "Worker"]})

    def _held_data(self, path, busy=True, **extra):
        data = {
            "sessionId": PARENT_ID, "name": "gem-worker", "agent": "agy",
            "agyHome": self.home, "contour": "work", "cwd": "/srv/repo",
            "transcript": path, "busy": busy,
        }
        data.update(extra)
        return data

    def test_agy_turn_over_when_replied_and_held_by_background_work(self):
        # (a) busy + final model reply without tool calls + running background command -> turnOver + work.
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-09T10:38:20Z", [
                {"name": "run_command", "args": {"CommandLine": "gh pr checks 42"}},
                {"name": "run_command", "args": {"CommandLine": "python3 watch-ci.py --wait-seconds 600"}},
                {"name": "call_mcp_tool", "args": {"ServerName": "aacpanel", "ToolName": "checklist", "Arguments": {}}},
            ]),
            _generic(2, "2026-12-09T10:38:32Z", "Completed At: 2026-12-09T10:38:35Z\nCommand exited with code 0."),
            _generic(3, "2026-12-09T10:38:32Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-3", status="RUNNING"),
            _generic(4, "2026-12-09T10:38:32Z", "Completed At: 2026-12-09T10:38:37Z\nThe checklist is kept."),
            _planner(5, "2026-12-09T10:38:38Z", []),
        ])
        row = ctx.agy_row(self._held_data(path, busy=True))
        self.assertEqual(row["status"], "busy")
        self.assertTrue(row.get("turnOver"))
        self.assertEqual(row.get("work"), {"tasks": 1, "agents": 0, "names": ["python3 watch-ci.py --wait-seconds 600"]})

        # Idle and waiting sessions stay idle / waiting without turnOver.
        idle = ctx.agy_row(self._held_data(path, busy=False))
        self.assertEqual(idle["status"], "idle")
        self.assertNotIn("turnOver", idle)
        waiting = ctx.agy_row(self._held_data(path, busy=True, waiting=["run_command"], waitingUses=["c1"]))
        self.assertEqual(waiting["status"], "waiting")
        self.assertNotIn("turnOver", waiting)

        # (b) A new step after the reply wakes the model -> turnOver clears even if background still runs.
        _append_jsonl(path, [
            _sysmsg(6, "2026-12-09T10:40:00Z", "2026-12-09T10:40:00Z", f"{PARENT_ID}/task-3",
                    "Background command is still running after 120s: watch-ci.py"),
        ])
        woken = ctx.agy_row(self._held_data(path, busy=True))
        self.assertEqual(woken["status"], "busy")
        self.assertNotIn("turnOver", woken)
        self.assertEqual(woken.get("work"), {"tasks": 1, "agents": 0, "names": ["python3 watch-ci.py --wait-seconds 600"]})

        # Once the model replies again with no calls, turnOver returns while the task runs.
        _append_jsonl(path, [_planner(7, "2026-12-09T10:40:05Z", [])])
        self.assertTrue(ctx.agy_row(self._held_data(path, busy=True)).get("turnOver"))

        # When the background command finishes and wakes the model -> no turnOver and no live work.
        _append_jsonl(path, [
            _sysmsg(8, "2026-12-09T10:48:20Z", "2026-12-09T10:48:20Z", f"{PARENT_ID}/task-3",
                    f'Task id "{PARENT_ID}/task-3" finished with result:\nCommand exited with code 0.'),
        ])
        done = ctx.agy_row(self._held_data(path, busy=True))
        self.assertEqual(done["status"], "busy")
        self.assertNotIn("turnOver", done)
        self.assertNotIn("work", done)

    def test_agy_turn_over_with_native_subagent(self):
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-09T10:00:00Z", [{
                "name": "invoke_subagent",
                "args": {"Role": "Auditor", "TypeName": "research", "Prompt": "Audit"},
            }]),
            _generic(2, "2026-12-09T10:00:01Z",
                     "Created the following subagent:\n" + json.dumps({"conversationId": SUB_ID})),
            _planner(3, "2026-12-09T10:00:02Z", []),
        ])
        row = ctx.agy_row(self._held_data(path, busy=True))
        self.assertTrue(row.get("turnOver"))
        self.assertEqual(row.get("work"), {"tasks": 0, "agents": 1, "names": ["Auditor"]})

    def test_agy_no_turn_over_mid_turn_even_with_background_running(self):
        # (c) Mid-turn: last step is a tool result or a tool call without a final reply after it.
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-09T10:00:00Z", [
                {"name": "run_command", "args": {"CommandLine": "python3 watch-ci.py"}},
                {"name": "read_file", "args": {"Path": "/srv/repo/a.py"}},
            ]),
            _generic(2, "2026-12-09T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-2", status="RUNNING"),
        ])
        after_bg = ctx.agy_row(self._held_data(path, busy=True))
        self.assertEqual(after_bg.get("work"), {"tasks": 1, "agents": 0, "names": ["python3 watch-ci.py"]})
        self.assertNotIn("turnOver", after_bg)

        _append_jsonl(path, [
            _generic(3, "2026-12-09T10:00:02Z", "file body"),
        ])
        after_result = ctx.agy_row(self._held_data(path, busy=True))
        self.assertNotIn("turnOver", after_result)

        _append_jsonl(path, [
            _planner(4, "2026-12-09T10:00:03Z", [
                {"name": "run_command", "args": {"CommandLine": "go test ./..."}},
            ]),
        ])
        with_call = ctx.agy_row(self._held_data(path, busy=True))
        self.assertNotIn("turnOver", with_call)

        # Canceled / errored planner steps without calls are not final replies either.
        _append_jsonl(path, [
            _planner(5, "2026-12-09T10:00:04Z", [], status="ERROR"),
        ])
        self.assertNotIn("turnOver", ctx.agy_row(self._held_data(path, busy=True)))

    def test_agy_no_turn_over_without_running_agy_work(self):
        # (d) busy + final reply, but no running agy command or native subagent -> no turnOver.
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-09T10:00:00Z", [
                {"name": "schedule", "args": {"DurationSeconds": 120, "Prompt": "wake later"}},
            ]),
            _generic(2, "2026-12-09T10:00:01Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-2", status="RUNNING"),
            _planner(3, "2026-12-09T10:00:02Z", []),
        ])
        # Only a schedule wake and a panel observer: neither is running agy work that holds the turn.
        row = ctx.agy_row(self._held_data(path, busy=True), waits={"observers": 1})
        self.assertEqual(row["status"], "busy")
        self.assertNotIn("turnOver", row)
        self.assertEqual(row.get("work"), {"tasks": 1, "agents": 0, "wakes": 1, "observers": 1})

        plain = _agy_transcript(self.home, SUB2_ID, [
            _planner(1, "2026-12-09T10:00:00Z", []),
        ])
        plain_row = ctx.agy_row(self._held_data(plain, busy=True, sessionId=SUB2_ID))
        self.assertEqual(plain_row["status"], "busy")
        self.assertNotIn("turnOver", plain_row)
        self.assertNotIn("work", plain_row)

    def test_agy_row_and_state_close_dead_bash_tasks_when_holder_reports_zero_bg_procs(self):
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-09T10:38:20Z", [
                {"name": "run_command", "args": {"CommandLine": "node watch.js"}},
                {"name": "schedule", "args": {"DurationSeconds": 120, "Prompt": "wake later"}},
            ]),
            _generic(2, "2026-12-09T10:38:21Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-2", status="RUNNING"),
            _generic(3, "2026-12-09T10:38:21Z",
                     f"Tool is running as a background task with task id: {PARENT_ID}/task-3", status="RUNNING"),
            _planner(4, "2026-12-09T10:38:22Z", []),
        ])

        # Live child (bgProcs=1) and legacy holders (no bgProcs) keep the bash task open.
        for extra in ({}, {"bgProcs": 1}):
            row = ctx.agy_row(self._held_data(path, busy=True, **extra))
            self.assertEqual(row.get("work"), {"tasks": 2, "agents": 0, "wakes": 1, "names": ["node watch.js"]})
            self.assertTrue(row.get("turnOver"))

        # bgProcs=0 closes the bash task and clears turnOver while keeping the wake.
        cleared_row = ctx.agy_row(self._held_data(path, busy=True, bgProcs=0, bgClearAt="2026-12-09T10:42:00Z"))
        self.assertEqual(cleared_row.get("work"), {"tasks": 1, "agents": 0, "wakes": 1})
        self.assertNotIn("turnOver", cleared_row)

        # Without a wake, work disappears completely once bgProcs=0 closes the bash task.
        bash_only = _agy_transcript(self.home, SUB2_ID, [
            _planner(1, "2026-12-09T10:38:20Z", [{"name": "run_command", "args": {"CommandLine": "node watch.js"}}]),
            _generic(2, "2026-12-09T10:38:21Z",
                     f"Tool is running as a background task with task id: {SUB2_ID}/task-2", status="RUNNING"),
            _planner(3, "2026-12-09T10:38:22Z", []),
        ])
        bash_row = ctx.agy_row(self._held_data(
            bash_only, busy=False, sessionId=SUB2_ID, bgProcs=0, bgClearAt="2026-12-09T10:42:00Z",
        ))
        self.assertNotIn("work", bash_row)

        # chat/server state also closes the dead bash task when bgProcs=0.
        with mock.patch("contours.agy_homes", return_value=[("work", self.home)]), \
             mock.patch("ctx.agy_born", return_value=None):
            with mock.patch("held.summary", return_value=self._held_data(path, busy=False, bgProcs=1)):
                live_reply = server.answer({"session": PARENT_ID, "state": True})
                by_id = {t["id"]: t for t in live_reply["state"]["tasks"]}
                self.assertFalse(by_id["task-2"]["done"])
            with mock.patch("held.summary", return_value=self._held_data(
                path, busy=False, bgProcs=0, bgClearAt="2026-12-09T10:42:00Z",
            )):
                clear_reply = server.answer({"session": PARENT_ID, "state": True})
                by_id = {t["id"]: t for t in clear_reply["state"]["tasks"]}
                self.assertTrue(by_id["task-2"]["done"])
                self.assertEqual(by_id["task-2"]["doneAt"], "2026-12-09T10:42:00Z")
                self.assertFalse(by_id["task-3"]["done"])

    def test_update_steps_checklist_statuses_since_errors_clear_and_restart(self):
        first_steps = [
            {"title": "Read code", "status": "done"},
            {"title": "Skip legacy", "status": "skipped"},
            {"title": "Old probe", "status": "failed"},
            {"title": "Wire checklist", "status": "in_progress"},
            {"title": "Run suite", "status": "pending"},
        ]
        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-08T10:00:00Z", [
                {"name": "update_steps", "args": {"steps": json.dumps(first_steps)}},
            ]),
            _generic(2, "2026-12-08T17:00:05+07:00", "Created At: 2026-12-08T17:00:05+07:00\nOK"),
        ])

        snap = self.cache.of(path)
        ck = snap["checklist"]
        self.assertEqual(ck["at"], "2026-12-08T10:00:05Z")
        self.assertTrue(ck.get("native"))
        self.assertEqual(ck["items"], [
            {"text": "Read code", "status": "done", "since": "2026-12-08T10:00:05Z"},
            {"text": "Skip legacy", "status": "dropped"},
            {"text": "Old probe", "status": "dropped"},
            {"text": "Wire checklist", "status": "active", "since": "2026-12-08T10:00:05Z"},
            {"text": "Run suite", "status": "pending"},
        ])

        # A subsequent list-form update keeps prior since on unchanged active/done rows
        # and timestamps newly transitioned rows.
        _append_jsonl(path, [
            _planner(3, "2026-12-08T10:02:00Z", [
                {"name": "update_steps", "args": {"steps": [
                    {"title": "Read code", "status": "done"},
                    {"title": "Wire checklist", "status": "done"},
                    {"title": "Run suite", "status": "in_progress"},
                ]}},
            ]),
            _generic(4, "2026-12-08T10:02:01Z", "OK"),
        ])
        ck = self.cache.of(path)["checklist"]
        self.assertEqual(ck["at"], "2026-12-08T10:02:01Z")
        self.assertEqual(ck["items"], [
            {"text": "Read code", "status": "done", "since": "2026-12-08T10:00:05Z"},
            {"text": "Wire checklist", "status": "done", "since": "2026-12-08T10:02:01Z"},
            {"text": "Run suite", "status": "active", "since": "2026-12-08T10:02:01Z"},
        ])

        # Checklist survives a process restart (unlike ephemeral background tasks).
        restarted = self.cache.of(path, born=agy_state._epoch("2026-12-08T10:10:00Z"))
        self.assertEqual(restarted["checklist"], ck)

        # Denied / errored / canceled update_steps calls do not overwrite the checklist.
        _append_jsonl(path, [
            _planner(5, "2026-12-08T10:03:00Z", [
                {"name": "update_steps", "args": {"steps": [{"title": "Bogus", "status": "in_progress"}]}},
                {"name": "update_steps", "args": {"steps": [{"title": "Invalid", "status": "in_progress"}]}},
                {"name": "update_steps", "args": {"steps": [{"title": "Canceled", "status": "in_progress"}]}},
            ]),
            _generic(6, "2026-12-08T10:03:01Z", "denied", status="ERROR", error="blocked by hook"),
            _generic(7, "2026-12-08T10:03:02Z", "invalid", status="INVALID"),
            _generic(8, "2026-12-08T10:03:03Z", "canceled", status="CANCELED"),
        ])
        self.assertEqual(self.cache.of(path)["checklist"], ck)

        # An explicit empty list clears the checklist.
        _append_jsonl(path, [
            _planner(9, "2026-12-08T10:04:00Z", [{"name": "update_steps", "args": {"steps": "[]"}}]),
            _generic(10, "2026-12-08T10:04:01Z", "OK"),
        ])
        self.assertNotIn("checklist", self.cache.of(path))

    def test_checklist_freshness_prefers_newer_across_live_closed_and_ctx_rows(self):
        import checklists

        path = _agy_transcript(self.home, PARENT_ID, [
            _planner(1, "2026-12-08T10:05:00Z", [
                {"name": "update_steps", "args": {"steps": json.dumps([
                    {"title": "Native step", "status": "in_progress"},
                ])}},
            ]),
            _generic(2, "2026-12-08T10:05:00Z", "OK"),
        ])

        state_home = os.path.join(self.tmp.name, "xdg-state")
        os.makedirs(os.path.join(state_home, "aacpanel", "checklists"), exist_ok=True)
        panel_file = os.path.join(
            state_home, "aacpanel", "checklists",
            checklists.name_of(self.home, "/srv/repo", "gem-dev"),
        )

        def write_panel(at, text):
            with open(panel_file, "w", encoding="utf-8") as f:
                json.dump({
                    "configDir": self.home, "repo": "/srv/repo", "dir": "/srv/repo",
                    "name": "gem-dev", "sessionId": PARENT_ID, "at": at,
                    "items": [{"text": text, "status": "active", "since": at}],
                }, f)

        old_state = os.environ.get("XDG_STATE_HOME")
        os.environ["XDG_STATE_HOME"] = state_home
        self.addCleanup(lambda: os.environ.pop("XDG_STATE_HOME", None) if old_state is None
                        else os.environ.__setitem__("XDG_STATE_HOME", old_state))

        with mock.patch("contours.agy_homes", return_value=[("work", self.home)]), \
             mock.patch("ctx.agy_born", return_value=None):
            # Closed session (no holder, no panel checklist): native checklist still surfaces.
            closed = server.answer({"session": PARENT_ID, "state": True})
            self.assertTrue(closed["ok"], closed)
            self.assertEqual(closed["state"]["checklist"]["items"][0]["text"], "Native step")
            self.assertTrue(closed["state"]["checklist"].get("native"))

            data = {
                "sessionId": PARENT_ID, "name": "gem-dev", "agent": "agy",
                "agyHome": self.home, "contour": "work", "cwd": "/srv/repo",
                "transcript": path, "busy": False,
            }
            self.assertEqual(ctx.agy_row(data)["checklist"]["items"][0]["text"], "Native step")

            # Panel checklist older than native (17:04+07:00 == 10:04Z < 10:05Z) -> native wins.
            write_panel("2026-12-08T17:04:00+07:00", "Older panel step")
            with mock.patch("held.summary", return_value=data):
                got = server.answer({"session": PARENT_ID, "state": True})
                self.assertEqual(got["state"]["checklist"]["items"][0]["text"], "Native step")
            self.assertEqual(ctx.agy_row(data)["checklist"]["items"][0]["text"], "Native step")

            # Panel checklist newer than native (17:06+07:00 == 10:06Z > 10:05Z) -> panel wins.
            write_panel("2026-12-08T17:06:00+07:00", "Newer panel step")
            with mock.patch("held.summary", return_value=data):
                got = server.answer({"session": PARENT_ID, "state": True})
                self.assertEqual(got["state"]["checklist"]["items"][0]["text"], "Newer panel step")
            self.assertEqual(ctx.agy_row(data)["checklist"]["items"][0]["text"], "Newer panel step")
            self.assertNotIn("native", ctx.agy_row(data)["checklist"])


class OpenedChildrenTest(unittest.TestCase):
    def setUp(self):
        self.tmp = test_barrier.tmp_dir(prefix="opened-kids-")
        self.addCleanup(self.tmp.cleanup)
        self.kept = os.path.join(self.tmp.name, "kept")
        self.opened_root = os.path.join(self.kept, "opened")
        os.makedirs(self.opened_root, exist_ok=True)
        self.addCleanup(opened.set_live, [])

    def _keep(self, key, record):
        with open(os.path.join(self.opened_root, f"{key}.json"), "w", encoding="utf-8") as f:
            json.dump(record, f)

    def test_live_children_match_and_closed_children_are_omitted(self):
        self._keep("process-101-999", {
            "name": "lead", "conversation": PARENT_ID,
            "session": "worker-claude", "sessionId": CHILD_CLAUDE, "agent": "claude",
        })
        self._keep(CHILD_CODEX, {
            "name": "lead", "conversation": PARENT_ID,
            "session": "codex-review", "sessionId": CHILD_CODEX, "agent": "codex",
        })
        self._keep("process-202-888", {
            "name": "lead", "conversation": PARENT_ID,
            "session": "worker-agy", "sessionId": CHILD_AGY, "agent": "agy",
        })
        self._keep("process-303-777", {
            "name": "lead", "conversation": PARENT_ID,
            "session": "gone-worker", "sessionId": CLOSED_CHILD, "agent": "claude",
        })

        live = [
            {
                "session": "worker-claude", "sessionId": CHILD_CLAUDE,
                "openedKey": "process-101-999", "status": "busy", "statusUpdatedAt": 1765188000000,
                "model": "claude-sonnet-5", "tokens": 50000, "limit": 200000, "limitKnown": True,
                "role": "UI patcher", "lastRequestAt": "2026-12-08T10:00:00Z",
            },
            {
                "session": "codex-12345678", "title": "codex-review", "sessionId": CHILD_CODEX,
                "agent": "codex", "status": "idle", "startedAt": "2026-12-08T09:50:00Z",
                "model": "gpt-6-sol", "lastRequestAt": "2026-12-08T09:58:00Z",
            },
            {
                "session": "worker-agy", "sessionId": CHILD_AGY, "openedKey": "process-202-888",
                "agent": "agy", "status": "waiting", "waitingFor": "input needed",
                "statusUpdatedAt": 1765188100000, "model": "gemini-4-neon",
            },
        ]

        with mock.patch.object(held, "kept_dir", return_value=self.kept):
            kids = opened.children_of(PARENT_ID, live=live)

        by_session = {k["session"]: k for k in kids}
        self.assertEqual(set(by_session), {"worker-claude", "codex-12345678", "worker-agy"})
        self.assertNotIn("gone-worker", by_session)

        c = by_session["worker-claude"]
        self.assertEqual(c["kind"], "session")
        self.assertEqual(c["agent"], "claude")
        self.assertEqual(c["status"], "active")
        self.assertEqual(c["text"], "UI patcher")
        self.assertEqual(c["tokens"], 50000)

        x = by_session["codex-12345678"]
        self.assertEqual(x["name"], "codex-review")
        self.assertEqual(x["agent"], "codex")
        self.assertEqual(x["status"], "idle")

        g = by_session["worker-agy"]
        self.assertEqual(g["agent"], "agy")
        self.assertEqual(g["status"], "waiting")

    def test_children_appear_in_state_for_claude_codex_and_gemini(self):
        # Set up one live child opened by each of Claude, Codex, and Gemini parents.
        for parent_id, key, child_name, child_id in [
            (CLAUDE_PARENT, "process-11-1", "kid-from-claude", CHILD_CLAUDE),
            (CODEX_PARENT, "process-12-2", "kid-from-codex", CHILD_CODEX),
            (PARENT_ID, "process-13-3", "kid-from-agy", CHILD_AGY),
        ]:
            self._keep(key, {
                "name": "parent", "conversation": parent_id,
                "session": child_name, "sessionId": child_id, "agent": "claude",
            })

        opened.set_live([
            {"session": "kid-from-claude", "sessionId": CHILD_CLAUDE, "openedKey": "process-11-1",
             "status": "busy", "startedAt": "2026-12-08T10:00:00Z"},
            {"session": "kid-from-codex", "sessionId": CHILD_CODEX, "openedKey": "process-12-2",
             "status": "idle", "startedAt": "2026-12-08T10:00:00Z"},
            {"session": "kid-from-agy", "sessionId": CHILD_AGY, "openedKey": "process-13-3",
             "status": "busy", "startedAt": "2026-12-08T10:00:00Z"},
        ])

        # Build minimal transcripts for all three agents.
        claude_path = os.path.join(self.tmp.name, "claude-proj", f"{CLAUDE_PARENT}.jsonl")
        _write_jsonl(claude_path, [
            {"type": "user", "timestamp": "2026-12-08T10:00:00Z",
             "message": {"role": "user", "content": "hi"}},
        ])
        codex_path = os.path.join(
            self.tmp.name, "codex", "sessions", "2026", "12", "08",
            f"rollout-2026-12-08T10-00-00-{CODEX_PARENT}.jsonl",
        )
        _write_jsonl(codex_path, [
            {"type": "session_meta", "timestamp": "2026-12-08T10:00:00Z",
             "payload": {"id": CODEX_PARENT, "cwd": "/srv/x"}},
        ])
        agy_home = os.path.join(self.tmp.name, "agy-home")
        agy_path = _agy_transcript(agy_home, PARENT_ID, [
            _planner(1, "2026-12-08T10:00:00Z", []),
        ])

        paths_by_id = {
            CLAUDE_PARENT: claude_path,
            CODEX_PARENT: codex_path,
            PARENT_ID: agy_path,
        }
        with mock.patch.object(held, "kept_dir", return_value=self.kept), \
             mock.patch("chat.server.transcript_path", side_effect=lambda sid, _p=None: paths_by_id.get(sid, "")), \
             mock.patch("chat.server.live_place", return_value=None), \
             mock.patch("chat.server.codex_runs_of", return_value=[]), \
             mock.patch("ctx.agy_born", return_value=None):
            for parent_id, want_child in [
                (CLAUDE_PARENT, "kid-from-claude"),
                (CODEX_PARENT, "kid-from-codex"),
                (PARENT_ID, "kid-from-agy"),
            ]:
                reply = server.answer({"session": parent_id, "state": True})
                self.assertTrue(reply["ok"], (parent_id, reply))
                sessions = [a.get("session") for a in reply["state"]["agents"] if a.get("kind") == "session"]
                self.assertEqual(sessions, [want_child], f"missing session_open child for {parent_id}")

    def test_merge_keeps_live_idle_children_ahead_of_finished_native_cap(self):
        native = [
            {"id": f"a{i}", "name": f"old-{i}", "status": "completed",
             "at": f"2026-12-08T09:{i:02d}:00Z", "doneAt": f"2026-12-08T09:{i:02d}:30Z"}
            for i in range(MAX_ITEMS + 5)
        ]
        child = {
            "kind": "session", "agent": "claude", "session": "live-kid",
            "name": "live-kid", "id": CHILD_CLAUDE, "status": "idle",
            "at": "2026-12-08T08:00:00Z",
        }
        merged = opened.merge_agents(native, [child])
        self.assertEqual(len(merged), MAX_ITEMS)
        self.assertEqual(merged[0]["session"], "live-kid")


if __name__ == "__main__":
    unittest.main()
