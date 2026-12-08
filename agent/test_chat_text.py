"""On-demand full text reading for cut messages and thinking across Claude, Codex and Gemini (agy)."""
import json
import os
import shutil
import unittest

import test_barrier

import chat
import contours
import held
from chat import agy, search, spots, tail


CLAUDE_ID = "11111111-2222-4333-8444-555555555551"
CODEX_ID = "11111111-2222-4333-8444-555555555552"
CODEX_EXEC_ID = "11111111-2222-4333-8444-555555555553"
AGY_ID = "11111111-2222-4333-8444-555555555554"
SUBAGENT_ID = "aworker-0123456789abcdef"


def put_env(test, name, value):
    old = os.environ.get(name)
    test.addCleanup(lambda: os.environ.pop(name, None) if old is None
                    else os.environ.__setitem__(name, old))
    if value is None:
        os.environ.pop(name, None)
    else:
        os.environ[name] = value


def long_body(prefix, tail_marker, extra=2048):
    """Builds a body strictly longer than MAX_TEXT with distinct head and tail markers."""
    filler = "0123456789abcdef " * ((chat.MAX_TEXT + extra) // 17 + 1)
    return f"{prefix}\n{filler}\n{tail_marker}"


def req_for(item, session, subagent=""):
    """Builds the socket request the panel sends for a cut feed row."""
    want = {"pos": item["pos"], "role": item["role"], "head": item["text"][:128]}
    if item.get("nth"):
        want["nth"] = item["nth"]
    if item.get("at"):
        want["at"] = item["at"]
    req = {"session": session, "text": want}
    if subagent:
        req["subagent"] = subagent
    return req


class ChatTextBase(unittest.TestCase):
    def setUp(self):
        tail.PIECES.forget()
        self.root = os.path.realpath(test_barrier.tmp_path(prefix="chattext-"))
        self.addCleanup(shutil.rmtree, self.root, True)
        put_env(self, "XDG_RUNTIME_DIR", os.path.join(self.root, "run"))
        put_env(self, "XDG_STATE_HOME", os.path.join(self.root, "state"))
        os.makedirs(held.stream_dir(), exist_ok=True)

        self.projects = os.path.join(self.root, "projects")
        os.makedirs(os.path.join(self.projects, "-srv-demo"), exist_ok=True)
        self.addCleanup(setattr, chat, "PROJECTS_DIR", chat.PROJECTS_DIR)
        chat.PROJECTS_DIR = self.projects

        self.codex_home = os.path.join(self.root, "codex")
        os.makedirs(os.path.join(self.codex_home, "sessions", "2026", "10", "10"), exist_ok=True)
        put_env(self, contours.CODEX_ENV, self.codex_home)

        self.agy_home = os.path.join(self.root, "gemini")
        os.makedirs(self.agy_home, exist_ok=True)
        put_env(self, contours.AGY_ENV, self.agy_home)

    def write_jsonl(self, path, records):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            for rec in records:
                f.write(json.dumps(rec, ensure_ascii=False) + "\n")
        return path

    def claude_path(self, sid=CLAUDE_ID):
        return os.path.join(self.projects, "-srv-demo", f"{sid}.jsonl")

    def subagent_path(self, sid=CLAUDE_ID, agent=SUBAGENT_ID):
        return os.path.join(self.projects, "-srv-demo", sid, "subagents", f"agent-{agent}.jsonl")

    def codex_path(self, sid=CODEX_ID):
        return os.path.join(self.codex_home, "sessions", "2026", "10", "10",
                            f"rollout-2026-10-10T10-00-00-{sid}.jsonl")

    def agy_path(self, sid=AGY_ID):
        return agy.transcript_of(self.agy_home, sid)


class ClaudeFullText(ChatTextBase):
    def test_claude_cut_me_mind_and_multiple_ai_blocks_return_whole(self):
        me_full = long_body("USER_HEAD: explain the cut", "USER_TAIL_END")
        mind_a = long_body("MIND_PART_1: checking transcript", "MIND_PART_1_END")
        mind_b = "MIND_PART_2: final verification."
        mind_full = f"{mind_a}\n\n{mind_b}"
        ai0_full = long_body("AI_FIRST: opening analysis", "AI_FIRST_TAIL")
        ai1_full = long_body("AI_SECOND: closing conclusion", "AI_SECOND_TAIL")

        self.write_jsonl(self.claude_path(), [
            {"type": "user", "timestamp": "2026-10-10T10:00:00Z", "cwd": "/srv/demo",
             "message": {"content": me_full}},
            {"type": "assistant", "timestamp": "2026-10-10T10:00:05Z", "cwd": "/srv/demo",
             "message": {"content": [
                 {"type": "thinking", "thinking": mind_a},
                 {"type": "thinking", "thinking": mind_b},
                 {"type": "text", "text": ai0_full},
                 {"type": "tool_use", "id": "t1", "name": "Read", "input": {"file_path": "/srv/demo/a.py"}},
                 {"type": "text", "text": ai1_full},
             ]}},
        ])

        feed = chat.answer({"session": CLAUDE_ID, "limit": 20})
        self.assertTrue(feed["ok"], feed)
        by_key = {(i["role"], i.get("nth", 0)): i for i in feed["items"] if i["role"] in ("me", "mind", "ai")}

        for key, expected in (
            (("me", 0), me_full),
            (("mind", 0), mind_full),
            (("ai", 0), ai0_full),
            (("ai", 1), ai1_full),
        ):
            item = by_key[key]
            self.assertTrue(item["cut"], key)
            self.assertEqual(len(item["text"]), chat.MAX_TEXT, key)
            self.assertNotIn(expected[-20:], item["text"], key)

            got = chat.answer(req_for(item, CLAUDE_ID))
            self.assertTrue(got["ok"], (key, got))
            self.assertEqual(got["kind"], "text")
            self.assertFalse(got["cut"])
            self.assertEqual(got["text"], expected)

        # Asking for nth=0 with nth=1's prefix must be refused.
        bad = req_for(by_key[("ai", 0)], CLAUDE_ID)
        bad["text"]["head"] = by_key[("ai", 1)]["text"][:128]
        refused = chat.answer(bad)
        self.assertFalse(refused["ok"])

    def test_claude_queued_message_and_queued_skill_return_whole(self):
        queued_msg = long_body("QUEUED_MSG: while busy", "QUEUED_MSG_TAIL")
        skill_args = long_body("SKILL_ARGS: long prompt", "SKILL_ARGS_TAIL")
        skill_typed = f"/review {skill_args}"

        self.write_jsonl(self.claude_path(), [
            {"type": "queue-operation", "operation": "enqueue",
             "content": queued_msg, "timestamp": "2026-10-10T10:01:00Z"},
            {"type": "user", "promptSource": "queued", "timestamp": "2026-10-10T10:01:02Z",
             "message": {"content": queued_msg}},
            {"type": "queue-operation", "operation": "enqueue",
             "content": skill_typed, "timestamp": "2026-10-10T10:02:00Z"},
            {"type": "queue-operation", "operation": "dequeue",
             "content": skill_typed, "timestamp": "2026-10-10T10:02:01Z"},
            {"type": "user", "timestamp": "2026-10-10T10:02:02Z",
             "message": {"content": f"<command-message>review</command-message>\n"
                                    f"<command-name>/review</command-name>\n"
                                    f"<command-args>{skill_args}</command-args>"}},
        ])

        feed = chat.answer({"session": CLAUDE_ID, "limit": 20})
        self.assertTrue(feed["ok"], feed)
        mes = [i for i in feed["items"] if i["role"] == "me"]
        self.assertEqual(len(mes), 2)

        for item, expected in zip(mes, (queued_msg, skill_typed)):
            self.assertTrue(item["cut"])
            got = chat.answer(req_for(item, CLAUDE_ID))
            self.assertTrue(got["ok"], got)
            self.assertEqual(got["text"], expected)
            self.assertFalse(got["cut"])

    def test_claude_subagent_sidechain_row_returns_whole(self):
        self.write_jsonl(self.claude_path(), [
            {"type": "user", "timestamp": "2026-10-10T10:00:00Z", "message": {"content": "parent"}},
        ])
        sub_full = long_body("SUBAGENT_REPORT: findings", "SUBAGENT_TAIL")
        self.write_jsonl(self.subagent_path(), [
            {"type": "assistant", "isSidechain": True, "timestamp": "2026-10-10T10:00:10Z",
             "message": {"content": [{"type": "text", "text": sub_full}]}},
        ])

        feed = chat.answer({"session": CLAUDE_ID, "subagent": SUBAGENT_ID, "limit": 20})
        self.assertTrue(feed["ok"], feed)
        item = next(i for i in feed["items"] if i["role"] == "ai")
        self.assertTrue(item["cut"])

        got = chat.answer(req_for(item, CLAUDE_ID, subagent=SUBAGENT_ID))
        self.assertTrue(got["ok"], got)
        self.assertEqual(got["subagent"], SUBAGENT_ID)
        self.assertEqual(got["text"], sub_full)
        self.assertFalse(got["cut"])

        # Reading the same sidechain record without sidechain=True must refuse.
        self.assertIsNone(spots.text(self.subagent_path(), item["pos"], "ai",
                                     head=item["text"][:64], at=item["at"], sidechain=False))


class CodexFullText(ChatTextBase):
    def test_codex_cut_user_reasoning_and_agent_messages_return_whole(self):
        me_full = long_body("CODEX_USER: please refactor", "CODEX_USER_TAIL")
        mind_full = long_body("CODEX_REASON: step one", "CODEX_REASON_TAIL")
        ai_full = long_body("CODEX_AI: completed refactor", "CODEX_AI_TAIL")

        self.write_jsonl(self.codex_path(CODEX_ID), [
            {"timestamp": "2026-10-10T10:00:00Z", "type": "session_meta",
             "payload": {"id": CODEX_ID, "cwd": "/srv/demo"}},
            {"timestamp": "2026-10-10T10:00:01Z", "type": "event_msg",
             "payload": {"type": "item_completed", "thread_id": CODEX_ID,
                         "item": {"type": "UserMessage", "id": "u1",
                                  "content": [{"type": "text", "text": me_full}]}}},
            {"timestamp": "2026-10-10T10:00:02Z", "type": "event_msg",
             "payload": {"type": "item_completed", "thread_id": CODEX_ID,
                         "item": {"type": "Reasoning", "id": "r1",
                                  "summary_text": [mind_full]}}},
            {"timestamp": "2026-10-10T10:00:03Z", "type": "event_msg",
             "payload": {"type": "item_completed", "thread_id": CODEX_ID,
                         "item": {"type": "AgentMessage", "id": "a1",
                                  "content": [{"type": "Text", "text": ai_full}]}}},
        ])

        feed = chat.answer({"session": CODEX_ID, "limit": 20})
        self.assertTrue(feed["ok"], feed)
        by_role = {i["role"]: i for i in feed["items"]}

        for role, expected in (("me", me_full), ("mind", mind_full), ("ai", ai_full)):
            item = by_role[role]
            self.assertTrue(item["cut"], role)
            self.assertEqual(len(item["text"]), chat.MAX_TEXT, role)
            got = chat.answer(req_for(item, CODEX_ID))
            self.assertTrue(got["ok"], (role, got))
            self.assertEqual(got["kind"], "text")
            self.assertEqual(got["text"], expected)
            self.assertFalse(got["cut"])

    def test_codex_cut_plan_returns_whole(self):
        plan_full = long_body("## Codex Plan\n\n1. Step one", "CODEX_PLAN_TAIL")
        self.write_jsonl(self.codex_path(CODEX_ID), [
            {"timestamp": "2026-10-10T10:00:00Z", "type": "session_meta",
             "payload": {"id": CODEX_ID, "cwd": "/srv/demo"}},
            {"timestamp": "2026-10-10T10:00:01Z", "type": "event_msg",
             "payload": {"type": "item_completed", "thread_id": CODEX_ID,
                         "item": {"type": "Plan", "id": "p1", "text": plan_full}}},
        ])

        feed = chat.answer({"session": CODEX_ID, "limit": 20})
        self.assertTrue(feed["ok"], feed)
        item = next(i for i in feed["items"] if i["role"] == "plan")
        self.assertTrue(item["cut"])
        self.assertEqual(len(item["text"]), chat.MAX_TEXT)

        got = chat.answer(req_for(item, CODEX_ID))
        self.assertTrue(got["ok"], got)
        self.assertEqual(got["text"], plan_full)
        self.assertFalse(got["cut"])

    def test_codex_driven_task_is_not_returned_as_me(self):
        task_full = long_body("EXEC_TASK: run audit", "EXEC_TASK_TAIL")
        self.write_jsonl(self.codex_path(CODEX_EXEC_ID), [
            {"timestamp": "2026-10-10T10:00:00Z", "type": "session_meta",
             "payload": {"id": CODEX_EXEC_ID, "cwd": "/srv/demo", "source": "exec"}},
            {"timestamp": "2026-10-10T10:00:01Z", "type": "event_msg",
             "payload": {"type": "item_completed", "thread_id": CODEX_EXEC_ID,
                         "item": {"type": "UserMessage", "id": "u1",
                                  "content": [{"type": "text", "text": task_full}]}}},
        ])

        feed = chat.answer({"session": CODEX_EXEC_ID, "limit": 20})
        self.assertTrue(feed["ok"], feed)
        task_item = feed["items"][0]
        self.assertEqual(task_item["role"], "task")
        refused = chat.answer({"session": CODEX_EXEC_ID, "text": {
            "pos": task_item["pos"], "role": "me", "head": task_full[:64], "at": task_item["at"],
        }})
        self.assertFalse(refused["ok"])


class AgyFullText(ChatTextBase):
    def test_agy_cut_user_thinking_and_reply_on_same_step_return_whole(self):
        me_full = long_body("AGY_USER: analyze book1", "AGY_USER_TAIL")
        mind_full = long_body("AGY_MIND: reasoning about book1", "AGY_MIND_TAIL")
        ai_full = long_body("AGY_AI: complete book1 answer", "AGY_AI_TAIL")

        self.write_jsonl(self.agy_path(AGY_ID), [
            {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z",
             "content": f"<USER_REQUEST>\n{me_full}\n</USER_REQUEST>\n"
                        f"<ADDITIONAL_METADATA>\nnow\n</ADDITIONAL_METADATA>"},
            {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:05Z",
             "thinking": mind_full,
             "content": ai_full},
        ])

        feed = chat.answer({"session": AGY_ID, "limit": 20})
        self.assertTrue(feed["ok"], feed)
        by_role = {i["role"]: i for i in feed["items"]}
        # Thinking and reply come from the same PLANNER_RESPONSE record at one byte offset.
        self.assertEqual(by_role["mind"]["pos"], by_role["ai"]["pos"])

        for role, expected in (("me", me_full), ("mind", mind_full), ("ai", ai_full)):
            item = by_role[role]
            self.assertTrue(item["cut"], role)
            self.assertEqual(len(item["text"]), chat.MAX_TEXT, role)
            got = chat.answer(req_for(item, AGY_ID))
            self.assertTrue(got["ok"], (role, got))
            self.assertEqual(got["kind"], "text")
            self.assertEqual(got["text"], expected)
            self.assertFalse(got["cut"])

    def test_agy_cut_plan_returns_whole(self):
        plan_full = long_body("## Gemini Plan\n\n1. Inspect feed", "AGY_PLAN_TAIL")
        self.write_jsonl(self.agy_path(AGY_ID), [
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:05Z",
             "tool_calls": [{"name": "exit_plan_mode", "args": {"plan": plan_full}}]},
            {"step_index": 1, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:06Z", "content": "Created At: 2026-10-10T10:00:06Z\nPlan mode is off."},
        ])

        feed = chat.answer({"session": AGY_ID, "limit": 20})
        self.assertTrue(feed["ok"], feed)
        item = next(i for i in feed["items"] if i["role"] == "plan")
        self.assertTrue(item["cut"])
        self.assertEqual(len(item["text"]), chat.MAX_TEXT)

        got = chat.answer(req_for(item, AGY_ID))
        self.assertTrue(got["ok"], got)
        self.assertEqual(got["kind"], "text")
        self.assertEqual(got["text"], plan_full)
        self.assertFalse(got["cut"])


class FullTextLimitsAndSafety(ChatTextBase):
    def test_ceiling_cuts_honestly_at_max_full_text(self):
        huge = "H" * (chat.MAX_FULL_TEXT + 500)
        self.write_jsonl(self.claude_path(), [
            {"type": "assistant", "timestamp": "2026-10-10T10:00:00Z",
             "message": {"content": [{"type": "text", "text": huge}]}},
        ])

        feed = chat.answer({"session": CLAUDE_ID, "limit": 10})
        item = feed["items"][0]
        self.assertTrue(item["cut"])
        self.assertEqual(len(item["text"]), chat.MAX_TEXT)

        got = chat.answer(req_for(item, CLAUDE_ID))
        self.assertTrue(got["ok"], got)
        self.assertTrue(got["cut"], "exceeding MAX_FULL_TEXT must report cut=True honestly")
        self.assertEqual(len(got["text"]), chat.MAX_FULL_TEXT)
        self.assertEqual(got["text"], huge[:chat.MAX_FULL_TEXT])

    def test_shifted_rewritten_and_mismatched_addresses_refuse_without_foreign_text(self):
        first = long_body("FIRST_MSG: alpha", "FIRST_TAIL")
        second = long_body("SECOND_MSG: beta", "SECOND_TAIL")
        path = self.write_jsonl(self.claude_path(), [
            {"type": "user", "timestamp": "2026-10-10T10:00:00Z", "message": {"content": first}},
            {"type": "assistant", "timestamp": "2026-10-10T10:00:05Z",
             "message": {"content": [{"type": "text", "text": second}]}},
        ])
        feed = chat.answer({"session": CLAUDE_ID, "limit": 10})
        me_item = next(i for i in feed["items"] if i["role"] == "me")
        ai_item = next(i for i in feed["items"] if i["role"] == "ai")

        # Mid-line byte offset must refuse.
        mid = req_for(ai_item, CLAUDE_ID)
        mid["text"]["pos"] = ai_item["pos"] + 5
        self.assertFalse(chat.answer(mid)["ok"])

        # Past-EOF offset must refuse.
        eof = req_for(ai_item, CLAUDE_ID)
        eof["text"]["pos"] = os.path.getsize(path) + 100
        self.assertFalse(chat.answer(eof)["ok"])

        # Wrong role at a valid record offset must refuse.
        wrong_role = req_for(ai_item, CLAUDE_ID)
        wrong_role["text"]["role"] = "me"
        self.assertFalse(chat.answer(wrong_role)["ok"])

        # Timestamp mismatch on an otherwise identical text must refuse.
        wrong_at = req_for(ai_item, CLAUDE_ID)
        wrong_at["text"]["at"] = "2026-10-10T10:99:99Z"
        self.assertFalse(chat.answer(wrong_at)["ok"])

        # Unsupported role or empty head must refuse.
        self.assertFalse(chat.answer({"session": CLAUDE_ID, "text": {
            "pos": ai_item["pos"], "role": "note", "head": ai_item["text"][:32],
        }})["ok"])
        self.assertFalse(chat.answer({"session": CLAUDE_ID, "text": {
            "pos": ai_item["pos"], "role": "ai", "head": "",
        }})["ok"])
        self.assertFalse(chat.answer({"session": CLAUDE_ID, "text": {
            "pos": True, "role": "ai", "head": ai_item["text"][:32],
        }})["ok"])

        # Rewriting/compacting the transcript so the old pos now holds a
        # different assistant message must refuse instead of returning foreign text.
        replacement = long_body("COMPACTED_OTHER: completely different reply", "OTHER_TAIL")
        self.write_jsonl(path, [
            {"type": "assistant", "timestamp": "2026-10-10T10:00:00Z",
             "message": {"content": [{"type": "text", "text": replacement}]}},
        ])
        stale = req_for(me_item, CLAUDE_ID)
        res = chat.answer(stale)
        self.assertFalse(res["ok"])
        self.assertNotIn("COMPACTED_OTHER", json.dumps(res))

        # Even if pos=0 has the same role "ai" after rewrite, prefix mismatch refuses.
        stale_ai = {"session": CLAUDE_ID, "text": {
            "pos": 0, "role": "ai", "head": ai_item["text"][:64], "at": "2026-10-10T10:00:00Z",
        }}
        res_ai = chat.answer(stale_ai)
        self.assertFalse(res_ai["ok"])
        self.assertNotIn("COMPACTED_OTHER", json.dumps(res_ai))

    def test_search_still_sees_only_feed_truncated_text(self):
        body = long_body("SEARCH_HEAD_TOKEN", "ONLY_BEYOND_16K_MARKER")
        path = self.write_jsonl(self.claude_path(), [
            {"type": "assistant", "timestamp": "2026-10-10T10:00:00Z",
             "message": {"content": [{"type": "text", "text": body}]}},
        ])
        self.assertEqual(search.search(path, "SEARCH_HEAD_TOKEN")["total"], 1)
        self.assertEqual(search.search(path, "ONLY_BEYOND_16K_MARKER")["total"], 0)


if __name__ == "__main__":
    unittest.main()
