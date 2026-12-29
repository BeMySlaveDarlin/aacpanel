import json
import os
import shutil
import socket
import sys
import threading
import unittest
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import archive  # noqa: E402
import contours  # noqa: E402
import chat.server as chat_server  # noqa: E402

UUID_A = "11111111-1111-4111-8111-111111111111"
UUID_B = "22222222-2222-4222-8222-222222222222"

# A transcript claude appended a title to months after the talk, and one whose
# file was closed right after its last message.
TOUCHED = archive.seconds("2026-09-14T10:00:00Z")
SPOKE = archive.seconds("2026-08-24T10:00:05Z")


def line(record):
    return json.dumps(record, ensure_ascii=False) + "\n"


def usage(tokens):
    return {"input_tokens": tokens, "cache_creation_input_tokens": 0,
            "cache_read_input_tokens": 0}


class Scan(unittest.TestCase):
    def write(self, *records):
        path = os.path.join(self.dir.name, f"{UUID_A}.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            for record in records:
                f.write(line(record))
        return path

    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)

    def test_only_new_input_advances_the_turn_stamp(self):
        records = [
            {"type": "user", "timestamp": "2026-08-24T10:00:00Z",
             "message": {"content": "<panel-message from=\"session wrap up\">Save and call session_ready.</panel-message>"}},
            {"type": "assistant", "timestamp": "2026-08-24T10:00:01Z",
             "message": {"content": [{"type": "tool_use", "name": "mcp__aacpanel__session_ready"}], "usage": usage(100)}},
            {"type": "user", "timestamp": "2026-08-24T10:00:02Z",
             "message": {"content": [{"type": "tool_result", "content": "Readiness accepted."}]}},
            {"type": "assistant", "timestamp": "2026-08-24T10:00:03Z",
             "message": {"content": "Saved.", "usage": usage(110)}},
            {"type": "user", "timestamp": "2026-08-24T10:00:04Z", "isCompactSummary": True,
             "message": {"content": "The session saved its state."}},
            {"type": "user", "timestamp": "2026-08-24T10:00:05Z", "isMeta": True,
             "message": {"content": "A system reminder"}},
        ]
        got = archive.scan(self.write(*records))
        self.assertEqual(got["lastTurnAt"], "2026-08-24T10:00:00Z")
        self.assertEqual(got["lastRequestAt"], "2026-08-24T10:00:03Z")
        for content in ("Continue with the next task", [{"type": "image", "source": {"type": "base64", "data": "AA=="}}]):
            with self.subTest(content=content):
                got = archive.scan(self.write(*records, {"type": "user", "timestamp": "2026-08-24T10:00:06Z", "message": {"content": content}}))
                self.assertEqual(got["lastTurnAt"], "2026-08-24T10:00:06Z")

    def test_takes_the_last_context_and_the_peak(self):
        path = self.write(
            {"type": "user", "timestamp": "2026-08-24T10:00:00Z", "cwd": "/opt/x",
             "message": {"content": "hello"}},
            {"type": "assistant", "timestamp": "2026-08-24T10:00:01Z",
             "message": {"model": "claude-opus-5", "usage": usage(500_000)}},
            {"type": "assistant", "timestamp": "2026-08-24T10:00:02Z",
             "message": {"model": "claude-opus-5", "usage": usage(300_000)}},
        )
        got = archive.scan(path)
        self.assertEqual(got["tokens"], 300_000, "the context is the last one, not the largest")
        self.assertEqual(got["tokensMax"], 500_000, "the peak is the largest over the conversation")
        self.assertEqual(got["cwd"], "/opt/x")
        self.assertEqual(got["model"], "claude-opus-5")

    def test_sums_the_input_and_the_output_over_the_conversation(self):
        path = self.write(
            {"type": "assistant", "timestamp": "2026-08-24T10:00:01Z",
             "message": {"model": "claude-opus-5",
                         "usage": {"input_tokens": 1_000, "cache_creation_input_tokens": 20_000,
                                   "cache_read_input_tokens": 300_000, "output_tokens": 700}}},
            {"type": "assistant", "timestamp": "2026-08-24T10:00:02Z",
             "message": {"model": "claude-opus-5",
                         "usage": {"input_tokens": 2_000, "cache_creation_input_tokens": 0,
                                   "cache_read_input_tokens": 320_000, "output_tokens": 1_300}}},
            {"type": "assistant", "timestamp": "2026-08-24T10:00:03Z",
             "message": {"model": "<synthetic>",
                         "usage": {"input_tokens": 9_999, "output_tokens": 9_999},
                         "content": [{"type": "text", "text": "API Error: 529 Overloaded."}]}},
        )
        got = archive.scan(path)
        self.assertEqual(got["tokensIn"], 643_000,
                         "the input is every request's fresh, written and read tokens, added up")
        self.assertEqual(got["tokensOut"], 2_000, "the output is added up the same way")

    def test_a_request_without_output_still_counts_its_input(self):
        path = self.write(
            {"type": "assistant", "timestamp": "2026-08-24T10:00:01Z",
             "message": {"model": "claude-opus-5", "usage": usage(400)}},
        )
        got = archive.scan(path)
        self.assertEqual(got["tokensIn"], 400)
        self.assertEqual(got["tokensOut"], 0)

    def test_recent_names_filters_cutoff_dedupes_and_serves_chat_socket(self):
        import time
        import codex_archive
        import agy_archive

        now = time.time()
        old_ts = now - 10 * 86400
        mid_ts = now - 3 * 86400
        new_ts = now - 1 * 86400
        iso = lambda ts: archive.datetime.datetime.fromtimestamp(ts, archive.datetime.timezone.utc).isoformat().replace("+00:00", "Z")

        proj_dir = os.path.join(self.dir.name, "projects", "-srv-app")
        os.makedirs(proj_dir)
        uuid_old = "11111111-1111-4111-8111-111111111101"
        uuid_dup_a = "11111111-1111-4111-8111-111111111102"
        uuid_dup_b = "11111111-1111-4111-8111-111111111103"
        uuid_agy = "11111111-1111-4111-8111-111111111104"
        uuid_cx = "019a1f00-0000-7000-8000-00000000abcd"
        uuid_sub = "11111111-1111-4111-8111-111111111105"

        for sid, ts in ((uuid_old, old_ts), (uuid_dup_a, mid_ts), (uuid_dup_b, new_ts)):
            p = os.path.join(proj_dir, f"{sid}.jsonl")
            with open(p, "w", encoding="utf-8") as f:
                f.write(line({"type": "user", "timestamp": iso(ts), "cwd": "/srv/app", "message": {"content": "hi"}}))
            os.utime(p, (ts, ts))

        idx = archive.Index(path=os.path.join(self.dir.name, "idx.json"))
        idx.names = {uuid_old: "ancient", uuid_dup_a: "worker", uuid_dup_b: "worker", uuid_agy: "gem-ui"}

        agy_conv = {"id": uuid_agy, "home": self.dir.name, "contour": "personal", "transcript": "/t", "db": "", "size": 10, "mtime": new_ts}
        agy_sub = {"id": uuid_sub, "home": self.dir.name, "contour": "personal", "transcript": "/s", "db": "", "size": 10, "mtime": new_ts}
        cx_thread = {"id": uuid_cx, "contour": "work", "home": self.dir.name, "rollout": "/r", "cwd": "/srv/app",
                     "createdMs": int(mid_ts * 1000), "updatedMs": int(new_ts * 1000), "model": "o3", "effort": "",
                     "tokensUsed": 50, "called": "cx-helper"}

        with patch.object(archive, "resolve_profiles", return_value=[("personal", os.path.join(self.dir.name, "projects"))]), \
             patch.object(codex_archive, "threads", return_value=[cx_thread]), \
             patch.object(codex_archive, "name_of", return_value=("cx-helper", False)), \
             patch.object(agy_archive, "conversations", return_value=[agy_conv, agy_sub]), \
             patch.object(agy_archive, "lineage", side_effect=lambda _h, sid: {"subagent": sid == uuid_sub}), \
             patch.object(agy_archive, "metadata", return_value={"cwd": "/srv/gem"}), \
             patch.object(agy_archive, "tail_stamp", return_value=iso(new_ts)), \
             patch.object(chat_server, "archive_index", return_value=idx):
            names = idx.recent_names(days=7)
            by_name = {r["name"]: r for r in names}
            self.assertNotIn("ancient", by_name)
            self.assertEqual(by_name["worker"]["id"], uuid_dup_b)
            self.assertEqual(by_name["worker"]["profile"], "personal")
            self.assertEqual(by_name["cx-helper"]["id"], uuid_cx)
            self.assertEqual(by_name["cx-helper"]["alias"], "codex-0000abcd")
            self.assertEqual(by_name["gem-ui"]["id"], uuid_agy)
            self.assertEqual(len(names), 3)

            reply = chat_server.answer({"sessionNames": {"days": 7}})
            self.assertTrue(reply["ok"])
            self.assertEqual([r["name"] for r in reply["sessionNames"]], [r["name"] for r in names])

            bad = chat_server.answer({"sessionNames": {"days": 0}})
            self.assertFalse(bad["ok"])

    def test_a_service_record_does_not_zero_the_context(self):
        path = self.write(
            {"type": "assistant", "timestamp": "2026-08-24T10:00:00Z",
             "message": {"model": "claude-opus-5", "usage": usage(380_000)}},
            {"type": "assistant", "timestamp": "2026-08-24T10:00:05Z",
             "message": {"model": "<synthetic>", "usage": usage(0),
                         "content": [{"type": "text", "text": "API Error: 529 Overloaded."}]}},
        )
        got = archive.scan(path)
        self.assertEqual(got["tokens"], 380_000)
        self.assertEqual(got["model"], "claude-opus-5")

    def test_a_compaction_flags_the_context_as_overstated(self):
        path = self.write(
            {"type": "assistant", "timestamp": "2026-08-24T10:00:00Z",
             "message": {"model": "claude-opus-5", "usage": usage(900_000)}},
            {"type": "user", "timestamp": "2026-08-24T10:01:00Z", "isCompactSummary": True,
             "message": {"content": "summary"}},
        )
        got = archive.scan(path)
        self.assertTrue(got["stale"], "after a compaction with no request the context must be flagged")
        self.assertEqual(got["compacts"], 1)

    def test_a_request_after_a_compaction_clears_the_flag(self):
        path = self.write(
            {"type": "assistant", "timestamp": "2026-08-24T10:00:00Z",
             "message": {"model": "claude-opus-5", "usage": usage(900_000)}},
            {"type": "user", "timestamp": "2026-08-24T10:01:00Z", "isCompactSummary": True,
             "message": {"content": "summary"}},
            {"type": "assistant", "timestamp": "2026-08-24T10:02:00Z",
             "message": {"model": "claude-opus-5", "usage": usage(62_000)}},
        )
        got = archive.scan(path)
        self.assertFalse(got["stale"])
        self.assertEqual(got["tokens"], 62_000)


class Page(unittest.TestCase):
    def setUp(self):
        self.root = test_barrier.tmp_dir()
        self.addCleanup(self.root.cleanup)
        self.projects = os.path.join(self.root.name, "projects")
        os.makedirs(os.path.join(self.projects, "-opt-x"))
        self.old = archive.PROJECTS
        archive.PROJECTS = self.projects
        self.addCleanup(lambda: setattr(archive, "PROJECTS", self.old))
        self.index = archive.Index(os.path.join(self.root.name, "index.json"))

    def put(self, uuid, records, mtime=None):
        path = os.path.join(self.projects, "-opt-x", f"{uuid}.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            for record in records:
                f.write(line(record))
        if mtime:
            os.utime(path, (mtime, mtime))
        return path

    def talk(self, tokens, cwd="/opt/x"):
        return [
            {"type": "user", "timestamp": "2026-08-24T10:00:00Z", "cwd": cwd,
             "message": {"content": "hello"}},
            {"type": "assistant", "timestamp": "2026-08-24T10:00:01Z",
             "message": {"model": "claude-opus-5", "usage": usage(tokens)}},
        ]

    def test_conversation_filter_accepts_recorded_short_ids_before_pagination(self):
        self.put(UUID_A, self.talk(1000))
        self.put(UUID_B, self.talk(2000))
        out = self.index.page(conversations=[UUID_B[:8]], limit=1)
        self.assertEqual(out["total"], 1)
        self.assertEqual([r["sessionId"] for r in out["rows"]], [UUID_B])
        self.assertEqual(self.index.page(conversations=["missing-id"])["rows"], [])

    def talk_at(self, stamp, tokens=100_000, cwd="/opt/x"):
        return [
            {"type": "user", "timestamp": stamp, "cwd": cwd, "message": {"content": "hello"}},
            {"type": "assistant", "timestamp": stamp,
             "message": {"model": "claude-opus-5", "usage": usage(tokens)}},
        ]

    def test_a_line_written_later_does_not_lift_an_old_conversation(self):
        old = self.put(UUID_A, self.talk_at("2026-03-01T10:00:00Z"))
        with open(old, "a", encoding="utf-8") as f:
            f.write(line({"type": "ai-title", "title": "a talk of the spring"}))
        os.utime(old, (TOUCHED, TOUCHED))
        self.put(UUID_B, self.talk_at("2026-08-24T10:00:00Z"), mtime=SPOKE)

        rows = self.index.page(limit=10)["rows"]
        self.assertEqual([r["sessionId"] for r in rows], [UUID_B, UUID_A],
                         "the archive stands by when the file was touched: claude appends a title or a mode "
                         "to a transcript months after the talk ended, and that conversation jumps over a fresh one")
        self.assertEqual([r["lastAt"] for r in rows],
                         ["2026-08-24T10:00:00Z", "2026-03-01T10:00:00Z"],
                         "the order and the time on the card are not the same reading")

    def test_a_long_tail_without_a_stamp_is_read_through(self):
        old = self.put(UUID_A, self.talk_at("2026-03-01T10:00:00Z"))
        with open(old, "a", encoding="utf-8") as f:
            for i in range(400):
                f.write(line({"type": "file-history-snapshot", "n": i, "blob": "x" * 400}))
        os.utime(old, (TOUCHED, TOUCHED))
        self.put(UUID_B, self.talk_at("2026-08-24T10:00:00Z"), mtime=SPOKE)

        self.assertGreater(os.path.getsize(old), 64 * 1024,
                           "the tail of the fixture is shorter than the first window and proves nothing")
        rows = self.index.page(limit=10)["rows"]
        self.assertEqual([r["sessionId"] for r in rows], [UUID_B, UUID_A],
                         "the stamp lies further back than the first window of the tail and was not looked for")

    def test_a_conversation_that_spoke_again_moves_up(self):
        self.put(UUID_A, self.talk_at("2026-03-01T10:00:00Z"), mtime=TOUCHED)
        self.put(UUID_B, self.talk_at("2026-08-24T10:00:00Z"), mtime=SPOKE)
        self.assertEqual([r["sessionId"] for r in self.index.page(limit=10)["rows"]], [UUID_B, UUID_A])

        self.put(UUID_A, self.talk_at("2026-09-14T10:00:00Z"), mtime=TOUCHED + 1)
        self.assertEqual([r["sessionId"] for r in self.index.page(limit=10)["rows"]], [UUID_A, UUID_B],
                         "the remembered stamp outlived the transcript it was read from")

    def test_a_transcript_that_names_no_time_falls_back_to_its_file(self):
        self.put(UUID_A, [{"type": "summary", "summary": "nothing was said"}], mtime=TOUCHED)
        self.put(UUID_B, self.talk_at("2026-08-24T10:00:00Z"), mtime=SPOKE)
        rows = self.index.page(limit=10)["rows"]
        self.assertEqual([r["sessionId"] for r in rows], [UUID_A, UUID_B],
                         "a transcript that names no time has nothing left but its file")

    def test_the_freshest_come_first(self):
        self.put(UUID_A, self.talk(100_000), mtime=1000)
        self.put(UUID_B, self.talk(200_000), mtime=2000)
        rows = self.index.page(limit=10)["rows"]
        self.assertEqual([r["sessionId"] for r in rows], [UUID_B, UUID_A])

    def test_every_transcript_gets_its_own_row(self):
        self.put(UUID_A, self.talk(767_000), mtime=1000)
        self.put(UUID_B, self.talk(89_000), mtime=2000)
        rows = self.index.page(limit=10)["rows"]
        self.assertEqual(len(rows), 2)
        self.assertEqual(sorted(r["pctMax"] for r in rows), [8.9, 76.7])

    def test_the_second_time_it_is_read_from_the_cache(self):
        path = self.put(UUID_A, self.talk(100_000))
        self.index.page(limit=10)
        st = os.stat(path)
        with open(path, "w", encoding="utf-8") as f:
            f.write("x" * st.st_size)
        os.utime(path, (st.st_mtime, st.st_mtime))
        rows = self.index.page(limit=10)["rows"]
        self.assertEqual(rows[0]["tokens"], 100_000, "the parse was redone although the size and the time are the same")

    def test_a_rewritten_file_is_parsed_again(self):
        path = self.put(UUID_A, self.talk(100_000))
        self.index.page(limit=10)
        st = os.stat(path)
        with open(path, "w", encoding="utf-8") as f:
            for record in self.talk(400_000):
                f.write(line(record))
        with open(path, "a", encoding="utf-8") as f:
            f.write(" " * max(0, st.st_size - os.path.getsize(path)))
        os.utime(path, (st.st_mtime + 10, st.st_mtime + 10))
        rows = self.index.page(limit=10)["rows"]
        self.assertEqual(rows[0]["tokens"], 400_000, "the change of the time went unnoticed — the archive shows yesterday's numbers")

    def test_a_file_that_grew_is_parsed_again(self):
        path = self.put(UUID_A, self.talk(100_000))
        self.index.page(limit=10)
        with open(path, "a", encoding="utf-8") as f:
            f.write(line({"type": "assistant", "timestamp": "2026-08-24T11:00:00Z",
                          "message": {"model": "claude-opus-5", "usage": usage(400_000)}}))
        rows = self.index.page(limit=10)["rows"]
        self.assertEqual(rows[0]["tokens"], 400_000, "a file that grew must be read again")

    def test_the_page_is_not_shorter_than_asked_for(self):
        for i in range(4):
            self.put(f"3333333{i}-3333-4333-8333-333333333333",
                     [{"type": "file-history-snapshot", "timestamp": "2026-08-24T10:00:00Z"}],
                     mtime=3000 + i)
        self.put(UUID_A, self.talk(100_000), mtime=1000)
        page = self.index.page(limit=5)
        self.assertEqual(len(page["rows"]), 5)
        self.assertEqual(page["total"], 5)

    def test_the_count_and_the_rows_answer_one_question(self):
        for i in range(3):
            self.put(f"4444444{i}-4444-4444-8444-444444444444",
                     [{"type": "file-history-snapshot", "timestamp": "2026-08-24T10:00:00Z"}],
                     mtime=3000 + i)
        self.put(UUID_A, self.talk(100_000), mtime=1000)
        page = self.index.page(limit=10)
        self.assertEqual(len(page["rows"]), page["total"],
                         "the archive counts one set of conversations and hands over another: "
                         "the pager promises pages that are not there")
        self.assertEqual(page["total"], 4)
        self.assertEqual([r["messages"] for r in page["rows"]], [2, 0, 0, 0],
                         "the row does not say how much was said in it, and the screen has "
                         "nothing to tell an empty conversation by")

    def test_a_line_that_is_not_a_record_does_not_sink_the_page(self):
        # json.dumps writes these two as a bare string and a bare number: valid
        # json, and not the object every reader of a transcript expects.
        self.put(UUID_A, self.talk(100_000) + ["a line that parses into a string", 42],
                 mtime=1000)
        self.put(UUID_B, self.talk(200_000), mtime=2000)

        page = self.index.page(limit=10)
        self.assertEqual([r["sessionId"] for r in page["rows"]], [UUID_B, UUID_A],
                         "one malformed line in one transcript takes the whole archive down "
                         "with it instead of costing its own row")
        self.assertEqual([r["messages"] for r in page["rows"]], [2, 2],
                         "the rest of the transcript was not read past the broken line")

    def test_live_conversations_are_skipped(self):
        self.put(UUID_A, self.talk(100_000), mtime=1000)
        self.put(UUID_B, self.talk(200_000), mtime=2000)
        rows = self.index.page(limit=10, skip=[UUID_B])["rows"]
        self.assertEqual([r["sessionId"] for r in rows], [UUID_A])

    def test_an_observed_name_beats_the_directory(self):
        self.put(UUID_A, self.talk(100_000, cwd="/home/u"))
        self.index.names[UUID_A] = "home"
        row = self.index.page(limit=10)["rows"][0]
        self.assertEqual(row["name"], "home")
        self.assertFalse(row["nameGuessed"])

    def test_without_an_observation_the_name_comes_from_the_directory_and_is_flagged(self):
        self.put(UUID_A, self.talk(100_000, cwd="/srv/proj/aacpanel"))
        row = self.index.page(limit=10)["rows"][0]
        self.assertEqual(row["name"], "aacpanel")
        self.assertTrue(row["nameGuessed"], "the derived name must be flagged")

    def test_a_home_conversation_is_known_by_its_directory(self):
        home = os.path.expanduser("~")
        self.put(UUID_A, self.talk(100_000, cwd=home))
        self.put(UUID_B, self.talk(100_000, cwd="/opt/x"), mtime=1000)
        rows = {r["sessionId"]: r["home"] for r in self.index.page(limit=10)["rows"]}
        self.assertTrue(rows[UUID_A])
        self.assertFalse(rows[UUID_B])


class Profile(unittest.TestCase):
    def talk(self, tokens, cwd="/opt/x"):
        return [
            {"type": "user", "timestamp": "2026-08-24T10:00:00Z", "cwd": cwd,
             "message": {"content": "hello"}},
            {"type": "assistant", "timestamp": "2026-08-24T10:00:01Z",
             "message": {"model": "claude-opus-5", "usage": usage(tokens)}},
        ]

    def setUp(self):
        self.root = test_barrier.tmp_path(prefix="archive-profile-")
        self.addCleanup(shutil.rmtree, self.root, True)
        self.home = os.path.join(self.root, ".claude")
        os.makedirs(os.path.join(self.home, "projects"))
        self.reg = os.path.join(self.root, "registry.conf")

        for mod, name in ((contours, "HOME"), (contours, "REGISTRY"), (archive, "PROJECTS")):
            self.addCleanup(setattr, mod, name, getattr(mod, name))
        contours.HOME = self.home
        contours.REGISTRY = self.reg
        archive.PROJECTS = None

        self.index = archive.Index(os.path.join(self.root, "index.json"))

    def work(self):
        d = os.path.join(self.root, "work")
        os.makedirs(os.path.join(d, "projects"))
        with open(self.reg, "w", encoding="utf-8") as f:
            f.write("# profile | prefix | config | token\n"
                    "work | /srv/proj/Labs/ | %s | -\n"
                    "personal | * | %s | -\n" % (d, self.home))
        return os.path.join(d, "projects")

    def put(self, root, uuid, tokens):
        d = os.path.join(root, "-opt-x")
        os.makedirs(d, exist_ok=True)
        path = os.path.join(d, f"{uuid}.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            for record in self.talk(tokens):
                f.write(line(record))
        return path

    def test_without_a_profile_every_contour_is_returned(self):
        work = self.work()
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        self.put(work, UUID_B, 200_000)
        rows = self.index.page(limit=10)["rows"]
        self.assertEqual({r["sessionId"] for r in rows}, {UUID_A, UUID_B},
                         "asked for no contour in particular, the archive is the archive of the machine: "
                         "a caller that names none has no map of contours to name them by")

    def test_an_explicit_profile_returns_only_its_own(self):
        work = self.work()
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        self.put(work, UUID_B, 200_000)
        rows = self.index.page(limit=10, profile="work")["rows"]
        self.assertEqual([r["sessionId"] for r in rows], [UUID_B])

    def test_another_contour_is_not_visible_when_the_personal_one_is_asked_for(self):
        work = self.work()
        self.put(work, UUID_B, 200_000)
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        rows = self.index.page(limit=10, profile="personal")["rows"]
        self.assertEqual([r["sessionId"] for r in rows], [UUID_A],
                         "a work conversation must not show up in the archive of the personal contour")

    def test_an_unknown_profile_returns_an_empty_page(self):
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        page = self.index.page(limit=10, profile="ghost")
        self.assertEqual(page["rows"], [])
        self.assertEqual(page["total"], 0)

    def test_the_index_remembers_the_profile_of_the_record(self):
        work = self.work()
        self.put(work, UUID_B, 200_000)
        self.index.page(limit=10, profile="work")
        self.assertEqual(self.index.scanned[UUID_B]["profile"], "work")

    def test_the_row_names_its_own_contour(self):
        work = self.work()
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        self.put(work, UUID_B, 200_000)
        rows = self.index.page(limit=10, profile="work")["rows"]
        self.assertEqual([r["profile"] for r in rows], ["work"])
        self.assertEqual({r["profile"] for r in self.index.page(limit=10)["rows"]},
                         {"personal", "work"})

    def test_several_contours_at_once(self):
        work = self.work()
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        self.put(work, UUID_B, 200_000)
        page = self.index.page(limit=10, profiles=["personal", "work"])
        self.assertEqual({r["sessionId"] for r in page["rows"]}, {UUID_A, UUID_B})
        self.assertEqual({r["profile"] for r in page["rows"]}, {"personal", "work"})

    def test_the_counter_counts_what_was_selected(self):
        work = self.work()
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        self.put(work, UUID_B, 200_000)
        self.assertEqual(self.index.page(limit=10, profiles=["work"])["total"], 1)
        self.assertEqual(self.index.page(limit=10, profiles=["personal", "work"])["total"], 2)

    def test_an_unknown_name_in_the_list_does_not_pull_in_the_personal_one(self):
        work = self.work()
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        self.put(work, UUID_B, 200_000)
        page = self.index.page(limit=10, profiles=["work", "ghost"])
        self.assertEqual([r["sessionId"] for r in page["rows"]], [UUID_B])
        self.assertEqual(page["total"], 1)

    def test_a_moved_home_names_the_contour_of_its_accounts(self):
        panel = os.path.join(self.root, "panel")
        os.makedirs(panel)
        with open(os.path.join(panel, "layout"), "w", encoding="utf-8") as f:
            f.write("1")
        environment = patch.dict(os.environ, {"AACP_ROOT": panel})
        environment.start()
        self.addCleanup(environment.stop)
        agent = os.path.join(panel, "contours", "work", "claude")
        os.makedirs(os.path.join(agent, "shared", "projects"))
        for account in ("one", "two"):
            os.makedirs(os.path.join(agent, "accounts", account))
            os.symlink(os.path.join(agent, "shared", "projects"), os.path.join(agent, "accounts", account, "projects"))
        old = os.path.join(self.root, ".claude-work")
        os.symlink(os.path.join(agent, "accounts", "one"), old)
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        self.put(os.path.join(agent, "shared", "projects"), UUID_B, 200_000)

        page = self.index.page(limit=10, profiles=[old])
        self.assertEqual([r["sessionId"] for r in page["rows"]], [UUID_B],
                         "the map names a moved contour by the link at its old place, which the host lists no more")
        self.assertEqual(archive._named(old), "work", "the codex threads of the contour go by its name")

        with open(self.reg, "w", encoding="utf-8") as f:
            f.write("work-registry | /srv/proj/Labs/ | %s | -\n" % os.path.join(agent, "accounts", "two"))
        page = self.index.page(limit=10, profiles=[old])
        self.assertEqual([r["sessionId"] for r in page["rows"]], [UUID_B],
                         "a registry that lists the home of an account names the contour the link leads to")

    def test_a_contour_can_be_named_by_its_config_directory(self):
        work = self.work()
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        self.put(work, UUID_B, 200_000)

        page = self.index.page(limit=10, profiles=[os.path.join(self.root, "work")])
        self.assertEqual([r["sessionId"] for r in page["rows"]], [UUID_B])
        self.assertEqual(page["total"], 1)
        self.assertEqual([r["profile"] for r in page["rows"]], ["work"])

        page = self.index.page(limit=10, profiles=[self.home + "/"])
        self.assertEqual([r["sessionId"] for r in page["rows"]], [UUID_A])

    def test_a_foreign_directory_does_not_pull_in_the_personal_one(self):
        self.work()
        self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        page = self.index.page(limit=10, profiles=[os.path.join(self.root, "no-such")])
        self.assertEqual(page["rows"], [])
        self.assertEqual(page["total"], 0)

    def test_the_profile_of_the_record_is_updated_on_a_cache_hit(self):
        path = self.put(os.path.join(self.home, "projects"), UUID_A, 100_000)
        self.index.page(limit=10)
        self.assertEqual(self.index.scanned[UUID_A]["profile"], "personal")
        st = os.stat(path)
        work = self.work()
        moved = self.put(work, UUID_A, 100_000)
        os.utime(moved, (st.st_mtime, st.st_mtime))
        os.remove(path)
        self.assertEqual(os.path.getsize(moved), st.st_size,
                         "the test records must match byte for byte — otherwise there is no cache hit")
        rows = self.index.page(limit=10, profile="work")["rows"]
        self.assertEqual([r["sessionId"] for r in rows], [UUID_A])
        self.assertEqual(self.index.scanned[UUID_A]["profile"], "work")


class Names(unittest.TestCase):
    def setUp(self):
        self.root = test_barrier.tmp_dir()
        self.addCleanup(self.root.cleanup)
        self.live = os.path.join(self.root.name, "sessions")
        os.makedirs(self.live)
        self.old = archive.LIVE
        archive.LIVE = self.live
        self.addCleanup(lambda: setattr(archive, "LIVE", self.old))
        self.index = archive.Index(os.path.join(self.root.name, "index.json"))

    def put(self, pid, data):
        with open(os.path.join(self.live, f"{pid}.json"), "w", encoding="utf-8") as f:
            json.dump(data, f)

    def test_the_name_of_a_live_session_is_remembered(self):
        self.put(123, {"sessionId": UUID_A, "name": "home", "cwd": "/home/u"})
        self.index.observe()
        self.assertEqual(self.index.names[UUID_A], "home")

    def test_a_one_off_run_is_not_remembered(self):
        self.put(124, {"sessionId": UUID_B, "name": "tmp-8b", "cwd": "/opt/x"})
        self.index.observe()
        self.assertNotIn(UUID_B, self.index.names)

    def test_a_background_session_is_remembered(self):
        self.put(125, {"sessionId": UUID_B, "name": "demo",
                       "cwd": "/opt/x", "kind": "bg"})
        self.index.observe()
        self.assertEqual(self.index.names.get(UUID_B), "demo",
                         "a background session lost its name, so moving it to the panel would bring it back nameless")

    def test_an_unknown_kind_of_process_stays_a_session(self):
        self.put(126, {"sessionId": UUID_B, "name": "home", "cwd": "/home/u",
                       "kind": "a-new-kind-from-a-future-version"})
        self.index.observe()
        self.assertEqual(self.index.names.get(UUID_B), "home",
                         "an unknown kind of process hid a live session")

    def test_a_subkind_of_background_stays_background(self):
        self.put(127, {"sessionId": UUID_B, "name": "demo",
                       "cwd": "/opt/x", "kind": "bg-spare"})
        self.index.observe()
        self.assertNotIn(UUID_B, self.index.names)

    def test_the_names_survive_a_restart(self):
        self.put(123, {"sessionId": UUID_A, "name": "home", "cwd": "/home/u"})
        self.index.observe()
        again = archive.Index(self.index.path)
        self.assertEqual(again.names.get(UUID_A), "home",
                         "the name did not survive a restart of the agent — and it restarts on every edit")


if __name__ == "__main__":
    unittest.main()


class Mode(unittest.TestCase):
    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)

    def write(self, *records):
        path = os.path.join(self.dir.name, "t.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            for record in records:
                f.write(line(record))
        return path

    def test_takes_the_last_mode(self):
        path = self.write(
            {"type": "permission-mode", "permissionMode": "default"},
            {"type": "user", "timestamp": "2026-09-01T10:00:00Z", "permissionMode": "default",
             "message": {"content": "hello"}},
            {"type": "permission-mode", "permissionMode": "bypassPermissions"},
        )
        self.assertEqual(archive.scan(path)["mode"], "bypassPermissions")

    def test_reads_the_mode_from_a_human_prompt(self):
        path = self.write(
            {"type": "user", "timestamp": "2026-09-01T10:00:00Z", "permissionMode": "plan",
             "message": {"content": "hello"}},
        )
        self.assertEqual(archive.scan(path)["mode"], "plan")

    def test_with_no_mode_it_is_empty_not_default(self):
        path = self.write(
            {"type": "user", "timestamp": "2026-09-01T10:00:00Z", "message": {"content": "hello"}},
        )
        self.assertEqual(archive.scan(path)["mode"], "")


class Threads(unittest.TestCase):
    """The index under the panel's own load: a page per contour, all at once."""

    def setUp(self):
        self.root = test_barrier.tmp_dir()
        self.addCleanup(self.root.cleanup)
        self.projects = os.path.join(self.root.name, "projects")
        os.makedirs(os.path.join(self.projects, "-opt-x"))
        self.old = archive.PROJECTS
        archive.PROJECTS = self.projects
        self.addCleanup(lambda: setattr(archive, "PROJECTS", self.old))
        self.index = archive.Index(os.path.join(self.root.name, "index.json"))

    def transcript(self, n):
        uuid = f"{n:08d}-1111-4111-8111-111111111111"
        path = os.path.join(self.projects, "-opt-x", f"{uuid}.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            f.write(line({"type": "user", "timestamp": "2026-08-24T10:00:00Z", "cwd": "/opt/x",
                          "message": {"content": "hello"}}))
            f.write(line({"type": "assistant", "timestamp": "2026-08-24T10:00:01Z",
                          "message": {"model": "claude-opus-5", "usage": usage(1000)}}))
        return path

    def test_the_index_survives_being_written_while_it_is_being_filled(self):
        """A save that walks the index while another request adds to it used to raise.

        json.dump walks the very dictionaries a parallel request is adding to, and
        a dictionary that changes size mid-walk ends the whole answer: the panel
        shows that contour as unavailable and the page is simply lost. It takes
        two threads to see it, so it takes two threads to hold it.
        """
        paths = [self.transcript(n) for n in range(60)]
        for n in range(4000):
            self.index.scanned[f"old-{n}"] = {"sessionId": f"old-{n}", "size": n, "mtime": n,
                                              "profile": "personal", "slug": "-opt-x"}
        self.index.dirty = True

        failures = []
        stop = threading.Event()

        def fill():
            round_ = 0
            while not stop.is_set():
                round_ += 1
                for path in paths:
                    st = os.stat(path)
                    try:
                        self.index.entry(path, st.st_size, st.st_mtime + round_, "personal")
                        self.index.when(os.path.basename(path)[:-len(".jsonl")],
                                        path, st.st_size, st.st_mtime + round_)
                    except Exception as err:  # noqa: BLE001 — the point is what reaches the panel
                        failures.append(f"filling the index: {err!r}")
                        return

        worker = threading.Thread(target=fill, daemon=True)
        worker.start()
        try:
            for _ in range(60):
                try:
                    self.index.dirty = True
                    self.index.save()
                except Exception as err:  # noqa: BLE001
                    failures.append(f"saving the index: {err!r}")
                    break
        finally:
            stop.set()
            worker.join(10)

        self.assertEqual(failures, [], "the index broke under two threads — that is the answer the panel loses")
        with open(self.index.path, encoding="utf-8") as f:
            saved = json.load(f)
        self.assertGreaterEqual(len(saved["scanned"]), 4000, "the written index lost what it had")


class Prompts(unittest.TestCase):
    """What a card says the conversation was about: the person's own last words."""

    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)

    def scan(self, *records):
        path = os.path.join(self.dir.name, f"{UUID_A}.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            for record in records:
                f.write(line(record))
        return archive.scan(path)["prompts"]

    def said(self, text, **extra):
        return {"type": "user", "timestamp": "2026-09-27T10:00:00Z", "message": {"content": text}, **extra}

    def test_the_last_words_of_the_person_are_kept_in_order(self):
        got = self.scan(*(self.said(f"message number {n}") for n in range(6)))
        self.assertEqual(got, [f"message number {n}" for n in range(2, 6)],
                         "the card keeps the last four the person wrote, oldest first")

    def test_what_the_harness_wrote_is_not_the_person(self):
        got = self.scan(
            self.said("reshoot the landing scenes"),
            self.said("<command-name>/model</command-name>"),
            self.said("caveat", isMeta=True),
            self.said("the alarm fired", scheduledTaskId="t1"),
            self.said("a letter from a neighbour", origin={"kind": "peer"}),
            {"type": "user", "message": {"content": [{"type": "tool_result", "content": "ok"}]}},
            self.said("<system-reminder>be brief</system-reminder>"),
        )
        self.assertEqual(got, ["reshoot the landing scenes"])

    def test_text_blocks_are_joined_and_the_whitespace_folded(self):
        got = self.scan({"type": "user", "message": {"content": [
            {"type": "text", "text": "first\n\n  line"}, {"type": "image"}, {"type": "text", "text": "second"}]}})
        self.assertEqual(got, ["first line second"])

    def test_a_long_message_is_cut_with_a_mark(self):
        got = self.scan(self.said("x" * 1000))
        self.assertEqual(len(got[0]), archive.PROMPT_MAX)
        self.assertTrue(got[0].endswith("…"))


class Under(unittest.TestCase):
    """The archive of one project: the conversations that ran in its directory or below it."""

    def setUp(self):
        self.root = test_barrier.tmp_dir()
        self.addCleanup(self.root.cleanup)
        self.projects = os.path.join(self.root.name, "projects")
        self.old = archive.PROJECTS
        archive.PROJECTS = self.projects
        self.addCleanup(lambda: setattr(archive, "PROJECTS", self.old))
        self.index = archive.Index(os.path.join(self.root.name, "index.json"))

    def put(self, slug, uuid, cwd):
        os.makedirs(os.path.join(self.projects, slug), exist_ok=True)
        with open(os.path.join(self.projects, slug, f"{uuid}.jsonl"), "w", encoding="utf-8") as f:
            f.write(line({"type": "user", "timestamp": "2026-09-27T10:00:00Z", "cwd": cwd,
                          "message": {"content": "hello there"}}))

    def ids(self, under):
        page = self.index.page(limit=50, under=under)
        return sorted(r["sessionId"][:1] for r in page["rows"]), page["total"]

    def test_project_ownership_includes_worktrees_and_saved_conversations_before_paging(self):
        cases = [
            ("/srv/app", "/srv/app", 0, True),
            ("/srv/worktrees/fix", "/srv/worktrees/fix", 0, True),
            ("/srv/worktrees/fix/sub", "/srv/worktrees/fix/sub", 0, True),
            ("/srv/worktrees/removed", "/srv/worktrees/removed", 1, True),
            ("/srv/worktrees/unknown", "/srv/worktrees/unknown", 0, False),
            ("/srv/app/nested", "/srv/app/nested", 1, False),
            ("/srv/app/foreign-tree", "/srv/app/foreign-tree", 1, False),
            ("/srv/former", "/srv/former", 0, True),
            ("/srv/claimed", "/srv/claimed", 1, False),
            ("/srv/app", "/srv/unknown", 2, True),
            ("/srv/app", "/srv/other", 1, False),
            ("/srv/other-former", "/srv/other-former", 1, False),
            ("/home/u/unknown", "/home/u/unknown", 1, True),
            ("/srv/worktrees/former", "/srv/worktrees/former", 0, True),
        ]
        saved, expected = {}, []
        for n, (directory, cwd, project, included) in enumerate(cases, 1):
            sid = f"{n:08d}-1111-4111-8111-111111111111"
            self.put(archive.slug_of(directory), sid, cwd)
            if project:
                saved[sid] = project
            if included:
                expected.append(sid)
        self.addCleanup(setattr, chat_server, "_archive", chat_server._archive)
        chat_server._archive = self.index
        project = {"id": 1, "paths": [
            {"id": 1, "path": "/srv/app", "previousPaths": ["/srv/former", "/srv/claimed"]},
            {"id": 2, "path": "/srv/app/nested"},
            {"id": 2, "path": "/srv/other", "previousPaths": ["/srv/other-former"]},
            {"id": 2, "path": "/srv/claimed"},
            {"id": 3, "path": "/home/u"}],
            "worktrees": {"/srv/worktrees/fix": "/srv/app", "/srv/app/foreign-tree": "/srv/other",
                          "/srv/worktrees/former": "/srv/former"}, "saved": [sid for sid, p in saved.items() if p == 1]}
        request = {"project": project, "under": "/srv/app", "underPaths": ["/srv/app"],
                   "pathRoots": ["/srv", "/home/u"], "limit": 2}
        first = chat_server.answer({"archive": request})
        self.assertTrue(first["ok"], first.get("error"))
        self.assertEqual(first["archive"]["total"], len(expected))
        self.assertEqual(len(self.index.scanned), 2, "filtering must not parse every transcript in a cold archive")
        found = []
        for offset in range(0, len(expected), 2):
            page = chat_server.answer({"archive": dict(request, offset=offset)})["archive"]
            self.assertEqual(page["total"], len(expected))
            found.extend(r["sessionId"] for r in page["rows"])
        self.assertEqual(sorted(found), expected)

    def test_name_search_filters_the_page_and_total_case_insensitively(self):
        ids = [f"{n:08d}-1111-4111-8111-111111111111" for n in range(1, 5)]
        for sid, directory in zip(ids, ["/srv/app", "/srv/worktrees/nginx-docs", "/srv/other", "/srv/app"]):
            self.put(archive.slug_of(directory), sid, directory)
        self.index.names.update({ids[0]: "infra-NGINX-cve", ids[2]: "infra-redis", ids[3]: "infra-nginx-config"})
        self.addCleanup(setattr, chat_server, "_archive", chat_server._archive)
        chat_server._archive = self.index
        request = {"q": " NgInX ", "limit": 1}
        pages = [chat_server.answer({"archive": dict(request, offset=n)})["archive"] for n in range(3)]
        self.assertEqual([page["total"] for page in pages], [3, 3, 3])
        self.assertEqual(sorted(r["sessionId"] for page in pages for r in page["rows"]), [ids[0], ids[1], ids[3]])
        self.assertEqual(self.index.page(q="missing")["total"], 0)
        self.assertEqual(self.index.page(q="")["total"], 4)
        project = {"id": 1, "paths": [{"id": 1, "path": "/srv/app"}]}
        page = self.index.page(q="nginx", project=project, path_roots=["/srv"])
        self.assertEqual(page["total"], 2)
        self.assertEqual(sorted(r["sessionId"] for r in page["rows"]), [ids[0], ids[3]])

    def test_project_ownership_crosses_the_socket_as_one_complete_request(self):
        self.put("-srv-worktrees-removed", UUID_A, "/srv/worktrees/removed")
        self.index.names[UUID_A] = "infra-nginx-cve"
        self.addCleanup(setattr, chat_server, "_archive", chat_server._archive)
        chat_server._archive = self.index
        saved = [f"{n:08d}-1111-4111-8111-111111111111" for n in range(200)] + [UUID_A]
        request = {"archive": {"project": {"id": 1, "paths": [{"id": 1, "path": "/srv/app"}],
                                              "saved": saved}, "pathRoots": ["/srv"], "q": "NGINX"}}
        client, server = socket.socketpair()
        self.addCleanup(client.close)
        worker = threading.Thread(target=chat_server.handle, args=(server,))
        worker.start()
        raw = json.dumps(request).encode()
        self.assertGreater(len(raw), 4096)
        client.sendall(raw[:3000])
        client.sendall(raw[3000:])
        client.shutdown(socket.SHUT_WR)
        with client.makefile("rb") as stream:
            reply = json.load(stream)
        worker.join(timeout=2)
        self.assertFalse(worker.is_alive())
        self.assertTrue(reply["ok"], reply.get("error"))
        self.assertEqual(reply["archive"]["total"], 1)
        self.assertEqual(reply["archive"]["rows"][0]["sessionId"], UUID_A)

    def test_the_project_its_subdirectories_and_nothing_beside_it(self):
        self.put("-opt-p-api", "11111111-1111-4111-8111-111111111111", "/opt/p/api")
        self.put("-opt-p-api-docs", "22222222-2222-4222-8222-222222222222", "/opt/p/api/docs")
        self.put("-opt-p-api-x", "33333333-3333-4333-8333-333333333333", "/opt/p/api-x")
        self.put("-opt-p-other", "44444444-4444-4444-8444-444444444444", "/opt/p/other")
        self.assertEqual(self.ids("/opt/p/api"), (["1", "2"], 2),
                         "a sibling whose name starts the same came into the project, or its subdirectory stayed out")

    def test_the_directory_is_named_the_way_claude_names_it(self):
        self.put("-opt-Born-born-shop-ru", "55555555-5555-4555-8555-555555555555", "/opt/Born/born-shop.ru")
        self.assertEqual(self.ids("/opt/Born/born-shop.ru/"), (["5"], 1))

    def test_without_a_directory_the_whole_archive_is_returned(self):
        self.put("-opt-p-a", "11111111-1111-4111-8111-111111111111", "/opt/p/a")
        self.put("-opt-p-b", "22222222-2222-4222-8222-222222222222", "/opt/p/b")
        self.assertEqual(self.ids(None)[1], 2)

    def test_previous_paths_and_worktrees_belong_to_the_project_before_paging(self):
        cases = [
            ("/srv/current", "/srv/current"),
            ("/srv/former", "/srv/former"),
            ("/srv/former/.claude/worktrees/fix", "/srv/former/.claude/worktrees/fix"),
            ("/srv/current", "/srv/claimed"),
            ("/srv/claimed/.claude/worktrees/fix", "/srv/claimed/.claude/worktrees/fix"),
            ("/srv/former-other", "/srv/former-other"),
            ("/srv/current/nested", "/srv/current/nested"),
            ("/srv/current", ""),
        ]
        ids = []
        for n, (directory, cwd) in enumerate(cases, 1):
            uuid = f"{n:08d}-1111-4111-8111-111111111111"
            ids.append(uuid)
            self.put(archive.slug_of(directory), uuid, cwd)
        self.addCleanup(setattr, chat_server, "_archive", chat_server._archive)
        chat_server._archive = self.index
        request = {"under": "/srv/current", "underPaths": ["/srv/current", "/srv/former", "/srv/claimed"],
                   "excludePaths": ["/srv/claimed", "/srv/current/nested"], "limit": 2}
        reply = chat_server.answer({"archive": request})
        self.assertTrue(reply["ok"], reply.get("error"))
        self.assertEqual(reply["archive"]["total"], 4)
        rest = chat_server.answer({"archive": dict(request, offset=2)})["archive"]
        found = reply["archive"]["rows"] + rest["rows"]
        self.assertEqual(sorted(r["sessionId"] for r in found), [ids[n] for n in (0, 1, 2, 7)])

    def test_the_nearest_current_project_wins_over_former_roots(self):
        self.put("-srv-current", UUID_A, "/srv/current")
        self.put("-srv-former", UUID_B, "/srv/former")
        rows = self.index.page(under="/srv/current", under_paths=["/srv/current", "/srv/former"],
                               exclude_paths=["/srv"])["rows"]
        self.assertEqual([r["sessionId"] for r in rows], [UUID_A])

    def test_a_root_project_holds_its_session_without_claiming_former_subdirectories(self):
        self.put("-srv-current", UUID_A, "/srv/former/subdir")
        self.put("-srv-former", UUID_B, "/srv/former")
        page = self.index.page(under="/srv/current", under_paths=["/srv/current", "/srv/former"],
                               exclude_paths=["/srv/former"], path_roots=["/srv", "/srv/former"])
        self.assertEqual(page["rows"], [], "a root below another root is still a current project")
        page = self.index.page(under="/srv/current", under_paths=["/srv/current", "/srv/former"],
                               exclude_paths=["/srv/former"], path_roots=["/srv/current", "/srv/former"])
        self.assertEqual([r["sessionId"] for r in page["rows"]], [UUID_A])
        page = self.index.page(under="/srv/former", under_paths=["/srv/former"],
                               path_roots=["/srv/former"])
        self.assertEqual([r["sessionId"] for r in page["rows"]], [UUID_B])
