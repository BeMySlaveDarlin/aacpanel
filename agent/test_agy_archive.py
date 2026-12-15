import json
import os
import shutil
import sqlite3
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402
import agy_archive  # noqa: E402
import archive  # noqa: E402
import chat  # noqa: E402
import contours  # noqa: E402
import held  # noqa: E402
import models  # noqa: E402
from chat import agy  # noqa: E402
from test_agy_chat import encode_metadata, put_env  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))
FIXTURE = os.path.join(HERE, "testdata", "agy-transcript.jsonl")

# 2026-10-10T09:50:00Z
T0 = 1_791_625_800


def aid(n):
    return f"aaaa0000-0000-4000-8000-{n:012d}"


class ProtobufMetadata(unittest.TestCase):
    def test_decodes_workspace_uri_spaces_timestamp_and_id(self):
        blob = encode_metadata("/srv/my%20app/repo", T0, aid(1))
        got = agy_archive.decode_metadata(blob)
        self.assertEqual(got["cwd"], "/srv/my app/repo")
        self.assertEqual(got["createdAt"], "2026-10-10T09:50:00Z")
        self.assertEqual(got["conversationId"], aid(1))

    def test_falls_back_to_field_7_when_field_1_absent(self):
        # Build field 7 only (wire type 2): (7 << 3) | 2 = 0x3A.
        uri = b"file:///srv/fallback"
        blob = bytes([0x3A, len(uri)]) + uri
        got = agy_archive.decode_metadata(blob)
        self.assertEqual(got["cwd"], "/srv/fallback")
        self.assertEqual(got["createdAt"], "")

    def test_handles_empty_or_truncated_blobs_without_crashing(self):
        for bad in (b"", None, b"\xff\xff\xff\xff", b"\x0a\x99\x01abc"):
            got = agy_archive.decode_metadata(bad)
            self.assertEqual(got["cwd"], "")


class AgyArchiveBase(unittest.TestCase):
    def setUp(self):
        agy_archive._meta_cache.clear()
        agy_archive._summaries_cache.clear()
        self.root = os.path.realpath(test_barrier.tmp_path(prefix="agyarch-"))
        self.addCleanup(shutil.rmtree, self.root, True)
        self.addCleanup(self.unlock)
        self.locked = []
        models.CACHE_PATH = None
        put_env(self, "XDG_RUNTIME_DIR", os.path.join(self.root, "run"))
        put_env(self, "XDG_STATE_HOME", os.path.join(self.root, "state"))
        os.makedirs(held.stream_dir(), exist_ok=True)
        self.personal = os.path.join(self.root, ".gemini")
        self.work = os.path.join(self.root, ".gemini-profiles", "work")
        put_env(self, contours.AGY_ENV, os.pathsep.join([self.personal, self.work]))
        self.projects = os.path.join(self.root, "projects")
        os.makedirs(os.path.join(self.projects, "-srv-app"))
        self.addCleanup(setattr, archive, "PROJECTS", archive.PROJECTS)
        archive.PROJECTS = self.projects
        self.addCleanup(setattr, chat, "PROJECTS_DIR", chat.PROJECTS_DIR)
        chat.PROJECTS_DIR = self.projects
        self.index = archive.Index(os.path.join(self.root, "index.json"))

    def unlock(self):
        for path in self.locked:
            os.chmod(path, 0o755)

    def make_conv(self, n, home=None, cwd="/srv/app", created=T0, last="2026-10-10T11:00:00Z",
                  model="gemini-4-neon-high", tokens=50_000, compact=False, wal=False,
                  lines=None):
        home = home or self.work
        sid = aid(n)
        tpath = agy.transcript_of(home, sid)
        os.makedirs(os.path.dirname(tpath), exist_ok=True)
        if lines is None:
            lines = [
                {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
                 "created_at": "2026-10-10T10:00:00Z",
                 "content": "<USER_REQUEST>\nRefactor the billing service\n</USER_REQUEST>"},
                {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
                 "created_at": last, "model": model,
                 "input_tokens": tokens - 500, "cache_read_tokens": 400, "output_tokens": 100,
                 "content": "Done."},
            ]
            if compact:
                lines.append({"step_index": 2, "source": "SYSTEM", "type": "CHECKPOINT",
                              "status": "DONE", "created_at": last, "content": "# Summary"})
        with open(tpath, "w", encoding="utf-8") as f:
            for rec in lines:
                f.write(json.dumps(rec) + "\n")
        db_path = os.path.join(home, "antigravity-cli", "conversations", f"{sid}.db")
        os.makedirs(os.path.dirname(db_path), exist_ok=True)
        db = sqlite3.connect(db_path)
        if wal:
            db.execute("PRAGMA journal_mode=wal")
        db.execute("CREATE TABLE trajectory_metadata_blob (id TEXT PRIMARY KEY, data BLOB)")
        db.execute("INSERT INTO trajectory_metadata_blob VALUES ('main', ?)",
                   (encode_metadata(cwd, created, sid),))
        db.commit()
        db.close()
        return sid, tpath, db_path

    def claude(self, uuid, stamp, cwd="/srv/app"):
        path = os.path.join(self.projects, "-srv-app", f"{uuid}.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            for record in (
                {"type": "user", "timestamp": stamp, "cwd": cwd, "message": {"content": "hello"}},
                {"type": "assistant", "timestamp": stamp,
                 "message": {"model": "claude-opus-5", "usage": {"input_tokens": 1000}}},
            ):
                f.write(json.dumps(record) + "\n")

    def seed_summaries(self, home, rows, wal=False):
        db_path = os.path.join(home, "antigravity-cli", "conversation_summaries.db")
        os.makedirs(os.path.dirname(db_path), exist_ok=True)
        db = sqlite3.connect(db_path)
        if wal:
            db.execute("PRAGMA journal_mode=wal")
        db.execute(
            "CREATE TABLE conversation_summaries ("
            "conversation_id text PRIMARY KEY, "
            "agent_name text NOT NULL DEFAULT '', "
            "parent_conversation_id text NOT NULL DEFAULT '', "
            "nesting_depth integer NOT NULL DEFAULT 0)"
        )
        for cid, depth, parent, agent in rows:
            db.execute(
                "INSERT INTO conversation_summaries VALUES (?, ?, ?, ?)",
                (cid, agent, parent, depth),
            )
        db.commit()
        db.close()
        return db_path

    def page(self, **want):
        return self.index.page(limit=50, **want)["rows"]


class ReadOnlySqlite(AgyArchiveBase):
    def test_reads_wal_database_in_readonly_directory_without_shm(self):
        sid, _, db_path = self.make_conv(1, cwd="/srv/readonly", wal=True)
        conv_dir = os.path.dirname(db_path)
        for suffix in ("-shm", "-wal"):
            p = db_path + suffix
            if os.path.exists(p):
                os.unlink(p)
        os.chmod(conv_dir, 0o555)
        self.locked.append(conv_dir)

        got = agy_archive.metadata(db_path)
        self.assertEqual(got["cwd"], "/srv/readonly",
                         "ProtectHome=read-only prevents creating -shm; immutable fallback must read metadata")
        self.assertEqual(got["createdAt"], "2026-10-10T09:50:00Z")

    def test_reads_uncheckpointed_wal_rows_while_writer_is_open(self):
        sid = aid(2)
        db_path = os.path.join(self.work, "antigravity-cli", "conversations", f"{sid}.db")
        os.makedirs(os.path.dirname(db_path), exist_ok=True)
        writer = sqlite3.connect(db_path)
        self.addCleanup(writer.close)
        writer.execute("PRAGMA journal_mode=wal")
        writer.execute("PRAGMA wal_autocheckpoint=0")
        writer.execute("CREATE TABLE trajectory_metadata_blob (id TEXT PRIMARY KEY, data BLOB)")
        writer.execute("INSERT INTO trajectory_metadata_blob VALUES ('main', ?)",
                       (encode_metadata("/srv/live-wal", T0, sid),))
        writer.commit()

        got = agy_archive.metadata(db_path)
        self.assertEqual(got["cwd"], "/srv/live-wal",
                         "mode=ro must read uncheckpointed WAL rows when the database is active")


class ArchiveIndex(AgyArchiveBase):
    def test_agy_rows_merge_with_claude_sorted_by_last_activity(self):
        self.make_conv(1, last="2026-10-10T11:00:00Z", tokens=52_429, compact=True)
        self.make_conv(2, home=self.personal, cwd="/srv/other", last="2026-10-10T13:00:00Z",
                       model="gemini-pro-orchestrator-neon", tokens=104_858)
        self.claude("22222222-2222-4222-8222-222222222222", "2026-10-10T12:00:00Z")

        rows = self.page()
        self.assertEqual([r["sessionId"] for r in rows], [
            aid(2), "22222222-2222-4222-8222-222222222222", aid(1),
        ])
        by_id = {r["sessionId"]: r for r in rows}
        r1, r2 = by_id[aid(1)], by_id[aid(2)]
        self.assertEqual((r1["agent"], r1["profile"], r1["model"], r1["effort"]),
                         ("agy", "work", "gemini-4-neon", "high"))
        self.assertEqual((r1["tokens"], r1["limit"], r1["limitKnown"], r1["pct"]),
                         (52_429, 1_048_576, True, 5.0))
        self.assertEqual((r1["compacts"], r1["stale"], r1["messages"]), (1, True, 2))
        self.assertEqual(r1["startedAt"], "2026-10-10T09:50:00Z",
                         "created_at from SQLite earlier than first transcript step wins for startedAt")
        self.assertEqual(r1["prompts"], ["Refactor the billing service"])
        self.assertEqual((r2["profile"], r2["model"], r2["effort"], r2["pct"]),
                         ("personal", "gemini-pro-orchestrator-neon", "", 10.0))

    def test_filters_by_profile_under_skip_query_and_project(self):
        self.make_conv(1, home=self.work, cwd="/srv/app/sub", last="2026-10-10T11:00:00Z")
        self.make_conv(2, home=self.personal, cwd="/srv/other", last="2026-10-10T12:00:00Z")

        self.assertEqual([r["sessionId"] for r in self.page(profile="work")], [aid(1)])
        self.assertEqual([r["sessionId"] for r in self.page(under="/srv/app")], [aid(1)])
        self.assertEqual([r["sessionId"] for r in self.page(skip=[aid(2)])], [aid(1)])
        self.assertEqual([r["sessionId"] for r in self.page(q="other")], [aid(2)])

        project = {"id": "p1", "paths": [{"id": "p1", "path": "/srv/app"}]}
        self.assertEqual([r["sessionId"] for r in self.page(project=project, path_roots=["/srv"])], [aid(1)])

    def test_observe_remembers_held_agy_session_name_after_close(self):
        sid, tpath, _ = self.make_conv(1, cwd="/srv/app")
        state_file = os.path.join(held.stream_dir(), f"{sid}.json")
        with open(state_file, "w", encoding="utf-8") as f:
            json.dump({
                "protocol": 1, "agent": "agy", "name": "billing-gemini", "sessionId": sid,
                "pid": os.getpid(), "holder": os.getpid(), "cwd": "/srv/app",
                "agyHome": self.work, "transcript": tpath,
            }, f)
        self.index.observe()
        os.unlink(state_file)

        rows = self.page()
        self.assertEqual((rows[0]["name"], rows[0]["nameGuessed"]), ("billing-gemini", False))

    def test_not_served_hides_agy_archive(self):
        self.make_conv(1)
        put_env(self, contours.AGENTS_ENV, "claude")
        self.assertEqual(self.page(), [])

    def test_lineage_walks_root_handles_cycles_and_reads_wal_readonly(self):
        root_id, mid_id, sub1, sub2 = aid(1), aid(2), aid(3), aid(4)
        orphan, missing_root, cyc_a, cyc_b = aid(5), aid(6), aid(7), aid(8)
        db_path = self.seed_summaries(self.work, [
            (root_id, 0, "", ""),
            (mid_id, 1, root_id, "coordinator"),
            (sub1, 1, root_id, "investigator"),
            (sub2, 2, mid_id, "research"),
            (orphan, 1, missing_root, "worker"),
            (cyc_a, 1, cyc_b, "looper"),
            (cyc_b, 1, cyc_a, "looper"),
        ], wal=True)
        for suffix in ("-shm", "-wal"):
            p = db_path + suffix
            if os.path.exists(p):
                os.unlink(p)
        conv_dir = os.path.dirname(db_path)
        os.chmod(conv_dir, 0o555)
        self.locked.append(conv_dir)

        self.assertFalse(agy_archive.lineage(self.work, root_id)["subagent"])
        self.assertEqual(
            agy_archive.lineage(self.work, sub1),
            {"subagent": True, "depth": 1, "agentName": "investigator", "root": root_id},
        )
        self.assertEqual(
            agy_archive.lineage(self.work, sub2),
            {"subagent": True, "depth": 2, "agentName": "research", "root": root_id},
        )
        self.assertEqual(
            agy_archive.lineage(self.work, orphan),
            {"subagent": True, "depth": 1, "agentName": "worker", "root": missing_root},
        )
        self.assertEqual(
            agy_archive.lineage(self.work, cyc_a),
            {"subagent": True, "depth": 1, "agentName": "looper", "root": ""},
        )

    def test_archive_hides_subagents_in_browsing_but_marks_exact_lookup(self):
        root_id, _, _ = self.make_conv(1, cwd="/srv/app", last="2026-10-10T11:00:00Z")
        sub_id, _, _ = self.make_conv(2, cwd="", last="2026-10-10T12:00:00Z")
        self.seed_summaries(self.work, [
            (root_id, 0, "", ""),
            (sub_id, 1, root_id, "investigator"),
        ])

        browsed = self.page()
        self.assertEqual([r["sessionId"] for r in browsed], [root_id])
        self.assertNotIn("subagent", browsed[0])

        exact = self.page(conversations=[sub_id])
        self.assertEqual(len(exact), 1)
        self.assertEqual(exact[0]["sessionId"], sub_id)
        self.assertTrue(exact[0]["subagent"])
        self.assertEqual(exact[0]["subagentOf"], root_id)
        self.assertEqual(exact[0]["subagentName"], "investigator")


if __name__ == "__main__":
    unittest.main()
