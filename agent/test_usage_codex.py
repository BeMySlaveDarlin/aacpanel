import json
import os
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import contours  # noqa: E402
import ctx  # noqa: E402
import paths  # noqa: E402
from usage import parse_file, parse_codex_file, replay  # noqa: E402

THREAD_A = "019a0000-0000-7000-8000-00000000aaaa"
THREAD_B = "019a0000-0000-7000-8000-00000000bbbb"
CHILD_A = "019a0000-0000-7000-8000-00000000cccc"


def meta(tid=THREAD_A, ts="2026-10-09T10:00:00.000Z", cwd="/srv/demo",
         version="0.162.0", branch="main", source="vscode", **extra):
    payload = {"id": tid, "timestamp": ts, "cwd": cwd, "cli_version": version,
               "source": source, "git": {"branch": branch}}
    payload.update(extra)
    return {"timestamp": ts, "type": "session_meta", "payload": payload}


def turn_ctx(ts, model="gpt-5.4", tier=None):
    payload = {"model": model}
    if tier is not None:
        payload["service_tier"] = tier
    return {"timestamp": ts, "type": "turn_context", "payload": payload}


def tok(ts, total, last=None):
    info = None if total is None else {
        "total_token_usage": {
            "input_tokens": total[0],
            "cached_input_tokens": total[1],
            "output_tokens": total[2],
            "reasoning_output_tokens": total[3],
            "total_tokens": total[0] + total[2],
        },
        "last_token_usage": None if last is None else {
            "input_tokens": last[0],
            "cached_input_tokens": last[1],
            "output_tokens": last[2],
            "reasoning_output_tokens": last[3],
            "total_tokens": last[0] + last[2],
        },
    }
    return {"timestamp": ts, "type": "event_msg", "payload": {"type": "token_count", "info": info}}


def item_done(ts, item, tid=THREAD_A):
    return {"timestamp": ts, "type": "event_msg",
            "payload": {"type": "item_completed", "thread_id": tid, "item": item}}


class CodexParser(unittest.TestCase):
    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)

    def write(self, records, name=f"rollout-2026-10-09T10-00-00-{THREAD_A}.jsonl"):
        path = os.path.join(self.dir.name, name)
        with open(path, "wb") as f:
            for r in records:
                f.write((json.dumps(r, ensure_ascii=False) + "\n").encode("utf-8"))
        return path

    def test_counts_uncached_cached_output_and_skips_duplicate_totals(self):
        path = self.write([
            meta(),
            turn_ctx("2026-10-09T10:00:01.000Z", model="gpt-5.4", tier="fast"),
            item_done("2026-10-09T10:00:02.000Z", {"type": "UserMessage", "content": [{"type": "text", "text": "hi"}]}),
            tok("2026-10-09T10:00:05.000Z", None),
            tok("2026-10-09T10:00:06.000Z", (1000, 200, 100, 30)),
            # Exact duplicate total_token_usage must not be billed twice.
            tok("2026-10-09T10:00:07.000Z", (1000, 200, 100, 30)),
            # Post-compaction status event with unchanged total and synthetic last.
            tok("2026-10-09T10:00:08.000Z", (1000, 200, 100, 30), last=(0, 0, 0, 0)),
            item_done("2026-10-09T10:00:09.000Z", {"type": "AgentMessage", "content": [{"type": "Text", "text": "ok"}]}),
            item_done("2026-10-09T10:01:00.000Z", {"type": "UserMessage", "content": [{"type": "text", "text": "more"}]}),
            tok("2026-10-09T10:01:02.000Z", (2500, 1200, 350, 30)),
        ])
        got = parse_file(path, contour="work")
        self.assertEqual(got.session["sessionId"], THREAD_A)
        self.assertEqual(got.session["agent"], "codex")
        self.assertEqual(got.session["contour"], "work")
        self.assertEqual(got.session["cwd"], "/srv/demo")
        self.assertEqual(got.session["gitBranch"], "main")
        self.assertEqual(got.session["version"], "0.162.0")
        self.assertEqual(got.session["agents"], [""])

        self.assertEqual(len(got.rows), 1)
        row = got.rows[0]
        self.assertEqual(row["bucket"], "2026-10-09T10:00:00Z")
        self.assertEqual(row["model"], "gpt-5.4")
        self.assertEqual(row["serviceTier"], "fast")
        self.assertEqual(row["agent"], "")
        self.assertEqual(row["answers"], 2)
        # Total input is 2500 (1200 cached, 1300 uncached); total output is 350.
        self.assertEqual(row["inputTokens"], 1300)
        self.assertEqual(row["cacheRead"], 1200)
        self.assertEqual(row["outputTokens"], 350)
        self.assertEqual(row["thinking"], 1)
        self.assertEqual(row["latencyMsSum"], 6000)
        self.assertEqual(row["latencyMsMax"], 4000)

        self.assertEqual(len(got.events), 1)
        ev = got.events[0]
        self.assertEqual(ev["messages"], 3)
        self.assertEqual(ev["idle"]["under2m"], 1)
        self.assertEqual(ev["idle"]["maxMs"], 51000)

    def test_two_round_incremental_scan_counts_once(self):
        # Round 1 spans hours 10 and 11 so its cut lands at the start of hour 11.
        # A >1 MiB command output at the end of hour 10 forces lookback to walk
        # past both tail windows to byte 0 so cumulative totals stay exact.
        big_output = "x" * (1_100_000)
        round1_records = [
            meta(ts="2026-10-09T10:00:00.000Z"),
            turn_ctx("2026-10-09T10:00:01.000Z", model="gpt-5.4", tier="priority"),
            item_done("2026-10-09T10:00:02.000Z", {"type": "UserMessage", "content": [{"type": "text", "text": "go"}]}),
            tok("2026-10-09T10:00:05.000Z", (1000, 300, 120, 20)),
            tok("2026-10-09T10:00:06.000Z", (1000, 300, 120, 20)),
            item_done("2026-10-09T10:00:08.000Z", {
                "type": "CommandExecution", "status": "completed", "aggregated_output": big_output,
            }),
            item_done("2026-10-09T10:00:09.000Z", {"type": "AgentMessage", "content": [{"type": "Text", "text": "done"}]}),
            item_done("2026-10-09T11:05:00.000Z", {"type": "UserMessage", "content": [{"type": "text", "text": "next"}]}),
            tok("2026-10-09T11:05:03.000Z", (2600, 1100, 300, 60)),
        ]
        round2_extra = [
            # Duplicate of hour 11's total, followed by more spend in hours 11 and 12.
            tok("2026-10-09T11:05:04.000Z", (2600, 1100, 300, 60)),
            tok("2026-10-09T11:20:00.000Z", (3100, 1500, 400, 60)),
            turn_ctx("2026-10-09T12:00:00.000Z", model="gpt-5.4-mini", tier=None),
            tok("2026-10-09T12:01:00.000Z", (4100, 2000, 550, 90)),
        ]
        path = self.write(round1_records)
        first = parse_file(path, offset=0, contour="work")
        self.assertGreater(first.offset, 0, "a file spanning two hours must advance its cut")

        with open(path, "ab") as f:
            for r in round2_extra:
                f.write((json.dumps(r, ensure_ascii=False) + "\n").encode("utf-8"))

        second = parse_file(path, offset=first.offset, contour="work")
        self.assertFalse(second.rewind)
        self.assertEqual(second.since, "2026-10-09T11:00:00Z")

        full = parse_file(path, offset=0, contour="work")
        db = {name: {} for name, _, _ in replay.KEYS}
        replay.apply(db, first, True)
        replay.apply(db, second, False)
        for name, key, _ in replay.KEYS:
            self.assertEqual(db[name], {key(r): r for r in getattr(full, name)}, name)

        # Total tokens across all three hours match the final cumulative totals once.
        tot_in = sum(r["inputTokens"] + r["cacheRead"] + r["cacheCreation"] for r in db["rows"].values())
        tot_cached = sum(r["cacheRead"] for r in db["rows"].values())
        tot_out = sum(r["outputTokens"] for r in db["rows"].values())
        self.assertEqual((tot_in, tot_cached, tot_out), (4100, 2000, 550))

    def test_out_of_order_timestamp_after_offset_triggers_rewind(self):
        records = [
            meta(ts="2026-10-09T10:00:00.000Z"),
            turn_ctx("2026-10-09T10:00:01.000Z"),
            tok("2026-10-09T10:00:02.000Z", (500, 0, 50, 0)),
            tok("2026-10-09T11:00:00.000Z", (900, 0, 80, 0)),
        ]
        path = self.write(records)
        first = parse_file(path, offset=0)
        with open(path, "ab") as f:
            f.write((json.dumps(tok("2026-10-09T10:30:00.000Z", (1200, 0, 100, 0))) + "\n").encode("utf-8"))
        second = parse_file(path, offset=first.offset)
        self.assertTrue(second.rewind)

    def test_counter_reset_falls_back_to_last_token_usage(self):
        path = self.write([
            meta(),
            turn_ctx("2026-10-09T10:00:01.000Z"),
            tok("2026-10-09T10:00:02.000Z", (2000, 500, 200, 0)),
            tok("2026-10-09T10:00:05.000Z", (300, 100, 40, 10), last=(300, 100, 40, 10)),
        ])
        got = parse_file(path)
        self.assertEqual(len(got.rows), 1)
        row = got.rows[0]
        self.assertEqual(row["inputTokens"] + row["cacheRead"], 2300)
        self.assertEqual(row["outputTokens"], 240)

    def test_forked_subagent_rollout_attaches_to_parent_and_ignores_copied_meta(self):
        path = self.write([
            meta(tid=CHILD_A, ts="2026-10-09T13:00:00.000Z",
                 source={"subagent": {"thread_spawn": {"parent_thread_id": THREAD_A, "agent_role": "explorer"}}},
                 forked_from_id=THREAD_A, parent_thread_id=THREAD_A, thread_source="subagent"),
            # Copied parent session_meta from an earlier hour must be ignored.
            meta(tid=THREAD_A, ts="2026-10-09T10:00:00.000Z", source="vscode", thread_source="user"),
            turn_ctx("2026-10-09T13:00:01.000Z", model="gpt-5.4"),
            tok("2026-10-09T13:00:05.000Z", (600, 200, 80, 10)),
            # Foreign thread item ignored; own item counted.
            item_done("2026-10-09T13:00:06.000Z", {"type": "CommandExecution", "status": "completed"}, tid=THREAD_B),
            item_done("2026-10-09T13:00:07.000Z", {"type": "CommandExecution", "status": "completed"}, tid=CHILD_A),
        ], name=f"rollout-2026-10-09T13-00-00-{CHILD_A}.jsonl")

        got = parse_codex_file(path, contour="work")
        self.assertEqual(got.session["sessionId"], THREAD_A)
        self.assertEqual(got.session["agent"], "codex")
        self.assertEqual(got.session["agents"], [CHILD_A])
        self.assertEqual(got.session["startedAt"], "2026-10-09T13:00:00.000Z")
        self.assertEqual(len(got.rows), 1)
        self.assertEqual(got.rows[0]["agent"], CHILD_A)
        self.assertEqual(got.rows[0]["agentKind"], "explorer")
        self.assertEqual(got.rows[0]["inputTokens"], 400)
        self.assertEqual(got.rows[0]["cacheRead"], 200)
        self.assertEqual(got.tools, [{"bucket": "2026-10-09T13:00:00Z", "agent": CHILD_A,
                                      "tool": "Bash", "calls": 1, "errors": 0}])

    def test_tools_compactions_interrupts_and_legacy_messages(self):
        path = self.write([
            meta(),
            turn_ctx("2026-10-09T10:00:01.000Z"),
            {"timestamp": "2026-10-09T10:00:02.000Z", "type": "event_msg", "payload": {"type": "user_message"}},
            item_done("2026-10-09T10:00:03.000Z", {"type": "CommandExecution", "source": "user_shell", "status": "completed"}),
            item_done("2026-10-09T10:00:04.000Z", {"type": "CommandExecution", "status": "failed"}),
            item_done("2026-10-09T10:00:05.000Z", {"type": "FileChange", "status": "completed",
                                                   "changes": {"a.go": {}, "b.go": {}}}),
            item_done("2026-10-09T10:00:06.000Z", {"type": "McpToolCall", "server": "aacpanel",
                                                   "tool": "task_list", "status": "completed",
                                                   "result": {"isError": True}}),
            item_done("2026-10-09T10:00:07.000Z", {"type": "Extension", "kind": "web.search", "status": "completed"}),
            item_done("2026-10-09T10:00:08.000Z", {"type": "Extension", "kind": "clock.sleep", "status": "completed"}),
            item_done("2026-10-09T10:00:09.000Z", {"type": "ImageView", "status": "completed"}),
            item_done("2026-10-09T10:00:10.000Z", {"type": "CollabAgentToolCall", "tool": "spawn_agent", "status": "completed"}),
            {"timestamp": "2026-10-09T10:00:11.000Z", "type": "compacted", "payload": {}},
            item_done("2026-10-09T10:00:11.500Z", {"type": "ContextCompaction"}),
            {"timestamp": "2026-10-09T10:00:12.000Z", "type": "event_msg",
             "payload": {"type": "turn_aborted", "reason": "interrupted"}},
            {"timestamp": "2026-10-09T10:00:13.000Z", "type": "event_msg", "payload": {"type": "agent_message"}},
        ])
        got = parse_file(path)
        tools = {t["tool"]: (t["calls"], t["errors"]) for t in got.tools}
        self.assertEqual(tools, {
            "Bash": (1, 1),
            "Edit": (2, 0),
            "mcp__aacpanel__task_list": (1, 1),
            "WebSearch": (1, 0),
            "Sleep": (1, 0),
            "ViewImage": (1, 0),
            "Agent": (1, 0),
        })
        self.assertEqual(len(got.events), 1)
        self.assertEqual(got.events[0]["messages"], 2)
        self.assertEqual(got.events[0]["compacts"], 1)
        self.assertEqual(got.events[0]["interrupts"], 1)


class CodexAccountHome(unittest.TestCase):
    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)
        self.panel = os.path.join(self.dir.name, "panel")
        self.account = os.path.join(self.panel, "contours", "Work", "codex", "accounts", "cx1")
        os.makedirs(self.account)
        with open(os.path.join(self.panel, "layout"), "w", encoding="utf-8") as f:
            f.write("1")
        self.old = os.path.join(self.dir.name, "codex-work")
        os.symlink(self.account, self.old)
        env = patch.dict(os.environ, {"AACP_ROOT": self.panel})
        env.start()
        self.addCleanup(env.stop)

    def test_moved_codex_home_symlink_resolves_to_account_home(self):
        self.assertEqual(paths.layout(), 1)
        self.assertEqual(contours.account_home(self.old), self.account)
        self.assertEqual(ctx._account("Work", self.old), self.account)

    def test_codex_account_runs_lists_parent_driven_runs_on_working_accounts(self):
        procs = [
            {"thread": THREAD_A, "parent": "claude-parent", "home": self.old},
            {"thread": THREAD_B, "parent": "", "home": self.account},
            {"thread": CHILD_A, "parent": "claude-parent", "home": os.path.join(self.dir.name, "plain")},
        ]
        self.assertEqual(ctx.codex_account_runs(procs),
                         [{"sessionId": THREAD_A, "configDir": self.account}])


if __name__ == "__main__":
    unittest.main()
