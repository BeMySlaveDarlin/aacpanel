import json
import os
import sqlite3
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import agy_archive  # noqa: E402
import contours  # noqa: E402
from chat import agy as agy_chat  # noqa: E402
from test_agy_chat import encode_metadata, put_env  # noqa: E402
from usage import parse_file, replay, scan  # noqa: E402

ROOT_ID = "11111111-1111-4111-8111-11111111aaaa"
SUB_ID = "22222222-2222-4222-8222-22222222bbbb"
OTHER_ID = "33333333-3333-4333-8333-33333333cccc"
T0 = 1_791_625_800  # 2026-10-10T09:50:00Z


def make_conv(home, sid, records, cwd="/srv/demo", created=T0):
    tpath = agy_chat.transcript_of(home, sid)
    os.makedirs(os.path.dirname(tpath), exist_ok=True)
    with open(tpath, "wb") as f:
        for r in records:
            f.write((json.dumps(r, ensure_ascii=False) + "\n").encode("utf-8"))
    if cwd or created:
        db_path = os.path.join(home, "antigravity-cli", "conversations", f"{sid}.db")
        os.makedirs(os.path.dirname(db_path), exist_ok=True)
        db = sqlite3.connect(db_path)
        db.execute("CREATE TABLE IF NOT EXISTS trajectory_metadata_blob (id TEXT PRIMARY KEY, data BLOB)")
        db.execute("INSERT OR REPLACE INTO trajectory_metadata_blob VALUES ('main', ?)",
                   (encode_metadata(cwd, created, sid),))
        db.commit()
        db.close()
    return tpath


def seed_summaries(home, rows):
    db_path = os.path.join(home, "antigravity-cli", "conversation_summaries.db")
    os.makedirs(os.path.dirname(db_path), exist_ok=True)
    db = sqlite3.connect(db_path)
    db.execute(
        "CREATE TABLE IF NOT EXISTS conversation_summaries ("
        "conversation_id text PRIMARY KEY, "
        "agent_name text NOT NULL DEFAULT '', "
        "parent_conversation_id text NOT NULL DEFAULT '', "
        "nesting_depth integer NOT NULL DEFAULT 0)"
    )
    for cid, depth, parent, agent in rows:
        db.execute("INSERT OR REPLACE INTO conversation_summaries VALUES (?, ?, ?, ?)",
                   (cid, agent, parent, depth))
    db.commit()
    db.close()


SAMPLE_RECORDS = [
    {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
     "created_at": "2026-10-10T10:00:00Z", "content": "<USER_REQUEST>\nstart\n</USER_REQUEST>"},
    {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
     "created_at": "2026-10-10T10:00:05Z", "model": "gemini-4-neon-high",
     "input_tokens": 10000, "cache_read_tokens": 0, "output_tokens": 200,
     "thinking": "plan", "tool_calls": [{"name": "run_command", "args": {"CommandLine": "echo ok"}}]},
    {"step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "ERROR",
     "error": "exit status 1", "created_at": "2026-10-10T10:00:06Z", "content": "fail"},
    {"step_index": 3, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "ERROR",
     "error": "transient", "created_at": "2026-10-10T10:00:07Z", "model": "gemini-4-neon-high",
     "input_tokens": 700, "cache_read_tokens": 9000, "output_tokens": 30},
    {"step_index": 4, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
     "created_at": "2026-10-10T10:00:10Z", "model": "gemini-4-neon-low",
     "input_tokens": 1500, "cache_read_tokens": 10000, "output_tokens": 120,
     "tool_calls": [{"name": "read_file", "args": {"Path": "/srv/demo/a.go"}}]},
    {"step_index": 5, "source": "MODEL", "type": "GENERIC", "status": "DONE",
     "created_at": "2026-10-10T10:00:11Z", "content": "ok"},
    {"step_index": 6, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
     "created_at": "2026-10-10T10:01:10Z", "content": "<USER_REQUEST>\nnext\n</USER_REQUEST>"},
    {"step_index": 7, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "CANCELED",
     "created_at": "2026-10-10T10:01:14Z", "model": "gemini-4-neon-low",
     "input_tokens": 500, "cache_read_tokens": 11500, "output_tokens": 80,
     "tool_calls": [{"name": "edit_file", "args": {"Path": "/srv/demo/a.go"}}]},
    {"step_index": 8, "source": "SYSTEM", "type": "CHECKPOINT", "status": "DONE",
     "created_at": "2026-10-10T11:00:00Z",
     "input_tokens": 2000, "cache_read_tokens": 5000, "output_tokens": 400, "content": "# summary"},
    {"step_index": 9, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
     "created_at": "2026-10-10T11:00:03Z", "model": "gemini-pro-orchestrator-neon",
     "input_tokens": 3000, "cache_read_tokens": 0, "output_tokens": 150, "content": "done"},
]


class AgyUsageParser(unittest.TestCase):
    def setUp(self):
        agy_archive._meta_cache.clear()
        agy_archive._summaries_cache.clear()
        self.tmp = test_barrier.tmp_dir()
        self.addCleanup(self.tmp.cleanup)
        self.home = os.path.join(self.tmp.name, ".gemini")
        put_env(self, contours.AGY_ENV, self.home)
        put_env(self, contours.AGENTS_ENV, "agy")

    def test_sample_sums_match_source_exactly(self):
        path = make_conv(self.home, ROOT_ID, SAMPLE_RECORDS)
        got = parse_file(path, contour="personal")
        self.assertEqual(got.session["sessionId"], ROOT_ID)
        self.assertEqual(got.session["agent"], "agy")
        self.assertEqual(got.session["contour"], "personal")
        self.assertEqual(got.session["cwd"], "/srv/demo")
        self.assertEqual(got.session["agents"], [""])
        self.assertEqual(got.session["startedAt"], "2026-10-10T09:50:00Z")
        self.assertEqual(got.session["endedAt"], "2026-10-10T11:00:03Z")

        # Separate input_tokens and cache_read_tokens: no double counting.
        total_in = sum(r["inputTokens"] for r in got.rows)
        total_cache = sum(r["cacheRead"] for r in got.rows)
        total_out = sum(r["outputTokens"] for r in got.rows)
        total_answers = sum(r["answers"] for r in got.rows)
        total_thinking = sum(r["thinking"] for r in got.rows)
        # The call that failed midway is paid for as well.
        self.assertEqual(total_in, 10000 + 700 + 1500 + 500 + 2000 + 3000)
        self.assertEqual(total_cache, 0 + 9000 + 10000 + 11500 + 5000 + 0)
        self.assertEqual(total_out, 200 + 30 + 120 + 80 + 400 + 150)
        self.assertEqual(total_answers, 6)
        self.assertEqual(total_thinking, 1)

        by_key = {(r["bucket"], r["model"]): r for r in got.rows}
        # Effort suffix stripped from gemini-4-neon-high/low so they merge.
        r10 = by_key[("2026-10-10T10:00:00Z", "gemini-4-neon")]
        self.assertEqual((r10["answers"], r10["inputTokens"], r10["cacheRead"], r10["outputTokens"]),
                         (4, 12700, 30500, 430))
        self.assertEqual((r10["latencyMsSum"], r10["latencyMsMax"]), (9000, 5000))
        # CHECKPOINT attributes to latest known model (gemini-4-neon).
        rcp = by_key[("2026-10-10T11:00:00Z", "gemini-4-neon")]
        self.assertEqual((rcp["answers"], rcp["inputTokens"], rcp["cacheRead"], rcp["outputTokens"]),
                         (1, 2000, 5000, 400))
        # Orchestrator keeps its full id.
        ror = by_key[("2026-10-10T11:00:00Z", "gemini-pro-orchestrator-neon")]
        self.assertEqual((ror["answers"], ror["inputTokens"], ror["cacheRead"], ror["outputTokens"]),
                         (1, 3000, 0, 150))

        tools = {(t["bucket"], t["tool"]): (t["calls"], t["errors"]) for t in got.tools}
        self.assertEqual(tools, {
            ("2026-10-10T10:00:00Z", "Bash"): (1, 1),
            ("2026-10-10T10:00:00Z", "Read"): (1, 0),
        })

        evs = {e["bucket"]: e for e in got.events}
        self.assertEqual((evs["2026-10-10T10:00:00Z"]["messages"],
                          evs["2026-10-10T10:00:00Z"]["apiErrors"],
                          evs["2026-10-10T10:00:00Z"]["interrupts"],
                          evs["2026-10-10T10:00:00Z"]["idle"]["under2m"]),
                         (6, 1, 1, 1))
        self.assertEqual(evs["2026-10-10T11:00:00Z"]["compacts"], 1)

    def test_subagent_attaches_to_root_and_falls_back_to_root_cwd(self):
        make_conv(self.home, ROOT_ID, SAMPLE_RECORDS[:2], cwd="/srv/root")
        sub_path = make_conv(self.home, SUB_ID, [
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:05:00Z", "model": "gemini-4-hydrogen-low",
             "input_tokens": 400, "cache_read_tokens": 100, "output_tokens": 50},
        ], cwd="", created=T0)
        seed_summaries(self.home, [
            (ROOT_ID, 0, "", ""),
            (SUB_ID, 1, ROOT_ID, "research"),
        ])

        got = parse_file(sub_path, contour="work")
        self.assertEqual(got.session["sessionId"], ROOT_ID)
        self.assertEqual(got.session["cwd"], "/srv/root")
        self.assertEqual(got.session["agents"], [SUB_ID])
        self.assertEqual(got.rows[0]["agent"], SUB_ID)
        self.assertEqual(got.rows[0]["agentKind"], "research")
        self.assertEqual(got.rows[0]["model"], "gemini-4-hydrogen")
        self.assertEqual((got.rows[0]["inputTokens"], got.rows[0]["cacheRead"], got.rows[0]["outputTokens"]),
                         (400, 100, 50))

    def test_repeated_and_incremental_reads_match_full_pass(self):
        path = make_conv(self.home, ROOT_ID, SAMPLE_RECORDS)
        full = parse_file(path, contour="personal")
        # Repeated full scan replaces via apply without doubling.
        db = {name: {} for name, _, _ in replay.KEYS}
        replay.apply(db, full, True)
        replay.apply(db, parse_file(path, contour="personal"), True)
        for name, key, _ in replay.KEYS:
            self.assertEqual(db[name], {key(r): r for r in getattr(full, name)})

        # Incremental cuts across every line boundary (including before CHECKPOINT and hour boundary).
        with open(path, "rb") as f:
            raw = f.read()
        cuts = []
        pos = 0
        while True:
            nl = raw.find(b"\n", pos)
            if nl < 0 or nl + 1 >= len(raw):
                break
            cuts.append(nl + 1)
            pos = nl + 1
        for cut in cuts:
            with open(path, "rb") as f:
                prefix = f.read(cut)
            tmp_path = make_conv(self.home, OTHER_ID, [], cwd="/srv/demo", created=T0)
            with open(tmp_path, "wb") as f:
                f.write(prefix)
            before = parse_file(tmp_path, contour="personal")
            # Re-align sessionId and agents because the prefix copy lives under OTHER_ID.
            before.session["sessionId"] = ROOT_ID
            after = parse_file(path, offset=before.offset, contour="personal")
            db = {name: {} for name, _, _ in replay.KEYS}
            replay.apply(db, before, True)
            if after.rewind:
                replay.apply(db, parse_file(path, contour="personal"), True)
            else:
                replay.apply(db, after, before.offset == 0)
            for name, key, _ in replay.KEYS:
                self.assertEqual(db[name], {key(r): r for r in getattr(full, name)},
                                 f"divergence in {name} at byte cut {cut}")

    def test_unrecognized_formats_raise_value_error(self):
        # 1. Non-JSON garbage.
        bad_json = make_conv(self.home, OTHER_ID, [])
        with open(bad_json, "w", encoding="utf-8") as f:
            f.write("not json at all\n")
        with self.assertRaisesRegex(ValueError, "no JSON objects"):
            parse_file(bad_json)

        # 2. JSON objects with unknown step types.
        unknown = make_conv(self.home, OTHER_ID, [{"type": "FUTURE_STEP", "created_at": "2026-10-10T10:00:00Z"}])
        with self.assertRaisesRegex(ValueError, "unknown step types"):
            parse_file(unknown)

        # 3. DONE PLANNER_RESPONSE without token counts.
        no_tokens = make_conv(self.home, OTHER_ID, [
            {"type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z", "model": "gemini-4-neon-low", "content": "hi"},
        ])
        with self.assertRaisesRegex(ValueError, "no token counts"):
            parse_file(no_tokens)

        # 4. Tokenized PLANNER_RESPONSE without created_at.
        no_stamp = make_conv(self.home, OTHER_ID, [
            {"type": "PLANNER_RESPONSE", "status": "DONE",
             "model": "gemini-4-neon-low", "input_tokens": 100, "output_tokens": 10},
        ])
        with self.assertRaisesRegex(ValueError, "missing created_at"):
            parse_file(no_stamp)

        # Valid conversation without completed planner response must NOT raise.
        user_only = make_conv(self.home, OTHER_ID, [
            {"type": "USER_INPUT", "status": "DONE", "created_at": "2026-10-10T10:00:00Z", "content": "hi"},
            {"type": "PLANNER_RESPONSE", "status": "ERROR", "created_at": "2026-10-10T10:00:01Z", "error": "boom"},
        ])
        got = parse_file(user_only)
        self.assertEqual(got.rows, [])
        self.assertEqual(got.events[0]["apiErrors"], 1)

    def test_local_offset_timestamp_normalizes_to_utc(self):
        path = make_conv(self.home, ROOT_ID, [
            {"type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T17:00:00+07:00", "model": "gemini-4-neon-low",
             "input_tokens": 10, "cache_read_tokens": 5, "output_tokens": 2},
        ])
        got = parse_file(path)
        self.assertEqual(got.rows[0]["bucket"], "2026-10-10T10:00:00Z")


class AgyUsageScan(unittest.TestCase):
    def setUp(self):
        self.tmp = test_barrier.tmp_dir()
        self.addCleanup(self.tmp.cleanup)
        self.h1 = os.path.join(self.tmp.name, ".gemini")
        self.h2 = os.path.join(self.tmp.name, ".gemini-work")
        self.h3 = os.path.join(self.tmp.name, ".gemini-link")
        self.p1 = make_conv(self.h1, ROOT_ID, SAMPLE_RECORDS[:2])
        self.p2 = make_conv(self.h2, OTHER_ID, SAMPLE_RECORDS[:2])
        os.makedirs(os.path.join(self.h3, "antigravity-cli"))
        os.symlink(os.path.join(self.h2, "antigravity-cli", "brain"),
                   os.path.join(self.h3, "antigravity-cli", "brain"))
        put_env(self, contours.AGY_ENV, os.pathsep.join([self.h1, self.h2, self.h3]))
        put_env(self, contours.AGENTS_ENV, "agy")

    def test_deduplicates_real_brain_dirs_and_reads_created_at(self):
        found = scan.scan_agy(heads=True)
        self.assertEqual(len(found), 2)
        self.assertEqual({os.path.realpath(r["path"]) for r in found},
                         {os.path.realpath(self.p1), os.path.realpath(self.p2)})
        for row in found:
            self.assertEqual(row["first"], "2026-10-10T10:00:00Z")
            self.assertTrue(row["head"])

    def test_respects_aacp_agents_exclusion(self):
        with patch.dict(os.environ, {contours.AGENTS_ENV: "claude,codex"}):
            self.assertEqual(contours.agy_walked(os.path.join("antigravity-cli", "brain")), [])
            self.assertEqual(scan.agy_roots(), [])
            self.assertEqual(scan.scan_agy(), [])


if __name__ == "__main__":
    unittest.main()
