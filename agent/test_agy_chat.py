import base64
import json
import os
import shutil
import sqlite3
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402
import agy_archive  # noqa: E402
import chat  # noqa: E402
import contours  # noqa: E402
import held  # noqa: E402
from chat import agy, harness, search, tail, waiting  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))
FIXTURE = os.path.join(HERE, "testdata", "agy-transcript.jsonl")

SID = "11111111-2222-4333-8444-555555555555"
OTHER = "22222222-3333-4444-8555-666666666666"

# 1x1 transparent PNG.
PNG_BYTES = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="
)


def put_env(test, name, value):
    old = os.environ.get(name)
    test.addCleanup(lambda: os.environ.pop(name, None) if old is None
                    else os.environ.__setitem__(name, old))
    if value is None:
        os.environ.pop(name, None)
    else:
        os.environ[name] = value


def _varint(n):
    out = bytearray()
    while True:
        b = n & 0x7F
        n >>= 7
        if n:
            out.append(b | 0x80)
        else:
            out.append(b)
            return bytes(out)


def _ld(field, payload):
    return _varint((field << 3) | 2) + _varint(len(payload)) + payload


def encode_metadata(cwd="", created_sec=0, conv_id=""):
    buf = bytearray()
    if cwd:
        uri = ("file://" + cwd).encode("utf-8")
        buf += _ld(1, _ld(1, uri))
        buf += _ld(7, uri)
    if created_sec:
        buf += _ld(2, _varint((1 << 3) | 0) + _varint(created_sec))
    if conv_id:
        buf += _ld(6, conv_id.encode("utf-8"))
    return bytes(buf)


class AgyChatBase(unittest.TestCase):
    def setUp(self):
        tail.PIECES.forget()
        agy_archive._meta_cache.clear()
        self.root = os.path.realpath(test_barrier.tmp_path(prefix="agychat-"))
        self.addCleanup(shutil.rmtree, self.root, True)
        put_env(self, "XDG_RUNTIME_DIR", os.path.join(self.root, "run"))
        put_env(self, "XDG_STATE_HOME", os.path.join(self.root, "state"))
        os.makedirs(held.stream_dir(), exist_ok=True)
        self.home = os.path.join(self.root, ".gemini")
        put_env(self, contours.AGY_ENV, self.home)
        projects = os.path.join(self.root, "projects")
        os.makedirs(projects, exist_ok=True)
        self.addCleanup(setattr, chat, "PROJECTS_DIR", chat.PROJECTS_DIR)
        chat.PROJECTS_DIR = projects

    def write_transcript(self, sid=SID, lines=None, home=None, cwd="/srv/demo", created=1791626400):
        home = home or self.home
        path = agy.transcript_of(home, sid)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        if lines is None:
            shutil.copy(FIXTURE, path)
        else:
            with open(path, "w", encoding="utf-8") as f:
                for rec in lines:
                    f.write(json.dumps(rec) + "\n")
        if cwd or created:
            db_path = os.path.join(home, "antigravity-cli", "conversations", f"{sid}.db")
            os.makedirs(os.path.dirname(db_path), exist_ok=True)
            db = sqlite3.connect(db_path)
            db.execute("CREATE TABLE IF NOT EXISTS trajectory_metadata_blob (id TEXT PRIMARY KEY, data BLOB)")
            db.execute("INSERT OR REPLACE INTO trajectory_metadata_blob VALUES ('main', ?)",
                       (encode_metadata(cwd, created, sid),))
            db.commit()
            db.close()
        return path

    def hold(self, sid=SID, **extra):
        path = agy.transcript_of(self.home, sid)
        data = {
            "protocol": 1, "agent": "agy", "name": "gemini-dev", "sessionId": sid,
            "pid": os.getpid(), "holder": os.getpid(),
            "started": "2026-10-10T10:00:00Z", "busy": False,
            "model": "gemini-4-neon", "effort": "low", "mode": "default",
            "waiting": [], "waitingUses": [], "queue": 0, "queued": [], "tasks": 0,
            "updated": "2026-10-10T10:00:05Z",
            "cwd": "/srv/demo", "contour": "personal",
            "agyHome": self.home, "transcript": path,
        }
        data.update(extra)
        with open(os.path.join(held.stream_dir(), f"{sid}.json"), "w", encoding="utf-8") as f:
            json.dump(data, f)


class FeedParsing(AgyChatBase):
    def test_full_fixture_parses_messages_thinking_tools_ask_cancel_and_compact(self):
        path = self.write_transcript()
        self.assertEqual(chat.transcript_path(SID), path)

        reply = chat.answer({"session": SID, "limit": 50})
        self.assertTrue(reply["ok"], reply)
        items = reply["items"]

        me_texts = [i["text"] for i in items if i["role"] == "me"]
        self.assertEqual(me_texts, [
            "Check the project status and run echo ok.",
            "Plan two steps, call ping, and write note.txt.",
            "Run a denied command and ask color and size.",
            "Write a long essay.",
            "/compact",
        ], "USER_INPUT must strip <USER_REQUEST>, <ADDITIONAL_METADATA> and <USER_SETTINGS_CHANGE>")

        minds = [i["text"] for i in items if i["role"] == "mind"]
        self.assertEqual(minds, ["Inspecting the repository before running the command."])

        ais = [i["text"] for i in items if i["role"] == "ai"]
        self.assertIn("Ran `echo ok` and saw `ok`.", ais)
        self.assertIn("Prime numbers are the", ais, "partial answer before cancellation stays visible")

        notes = [i["text"] for i in items if i["role"] == "note"]
        self.assertIn(harness.STOPPED, notes)
        self.assertIn(harness.COMPACTED, notes)

        notices = [i for i in items if i["role"] == "notice"]
        self.assertEqual(len(notices), 1)
        self.assertIn("Subagents were stopped", notices[0]["text"])

        asked = [i for i in items if i["role"] == "asked"]
        self.assertEqual(len(asked), 1)
        self.assertEqual(asked[0]["asked"], [
            {"text": "Color?", "answer": ["Red"]},
            {"text": "Size?", "answer": ["L"]},
        ], "multi-question ACP duplicated A1/A2 slots must split into per-question answers")

        tool_calls = [c for i in items if i["role"] == "tools" for c in i["calls"]]
        names = [c["name"] for c in tool_calls]
        self.assertEqual(names, ["Bash", "TodoWrite", "probe_mcp: probe_ping", "Edit", "Bash"])
        # The first 4 calls succeeded; the 5th (denied run_command) failed and none remain open.
        self.assertEqual([bool(c.get("open")) for c in tool_calls], [False] * 5)
        self.assertEqual([bool(c.get("failed")) for c in tool_calls], [False, False, False, False, True])
        edit_call = next(c for c in tool_calls if c["name"] == "Edit")
        self.assertEqual(edit_call.get("edited"), "/srv/demo/note.txt")
        todo_call = next(c for c in tool_calls if c["name"] == "TodoWrite")
        self.assertIn("Write note", todo_call["arg"])

    def test_parallel_tool_details_open_each_positional_generic_result(self):
        self.write_transcript()
        reply = chat.answer({"session": SID, "limit": 50})
        tools = [c for i in reply["items"] if i["role"] == "tools" for c in i["calls"]]
        # Parallel batch: TodoWrite (idx 0), probe_mcp: probe_ping (idx 1), Edit (idx 2).
        todo, ping, edit, denied = tools[1], tools[2], tools[3], tools[4]

        d_ping = chat.answer({"session": SID, "call": {"pos": ping["pos"], "index": ping["index"]}})
        self.assertTrue(d_ping["ok"], d_ping)
        self.assertEqual(d_ping["tool"], "mcp__probe_mcp__probe_ping")
        self.assertEqual(d_ping["result"], "pong from probe_mcp")
        self.assertEqual(d_ping["resultAt"], "2026-10-10T10:00:13Z")
        self.assertFalse(d_ping["failed"])
        self.assertIn('"note": "hi"', d_ping["args"])

        d_edit = chat.answer({"session": SID, "call": {"pos": edit["pos"], "index": edit["index"]}})
        self.assertTrue(d_edit["ok"], d_edit)
        self.assertEqual(d_edit["tool"], "Edit")
        self.assertEqual(d_edit["result"], "Created file.")
        self.assertFalse(d_edit["failed"])

        d_todo = chat.answer({"session": SID, "call": {"pos": todo["pos"], "index": todo["index"]}})
        self.assertTrue(d_todo["ok"], d_todo)
        self.assertEqual(d_todo["tool"], "TodoWrite")
        self.assertEqual(d_todo["result"], "OK")

        d_denied = chat.answer({"session": SID, "call": {"pos": denied["pos"], "index": denied["index"]}})
        self.assertTrue(d_denied["ok"], d_denied)
        self.assertTrue(d_denied["failed"])
        self.assertIn("user denied permission", d_denied["result"])

    def test_user_prompt_quoting_closing_tag_is_preserved(self):
        lines = [{
            "step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT",
            "status": "DONE", "created_at": "2026-10-10T10:00:00Z",
            "content": "<USER_REQUEST>\nExplain </USER_REQUEST> handling.\n</USER_REQUEST>\n"
                       "<ADDITIONAL_METADATA>\nnow\n</ADDITIONAL_METADATA>",
        }]
        self.write_transcript(lines=lines)
        items = chat.answer({"session": SID, "limit": 10})["items"]
        self.assertEqual(items[0]["text"], "Explain </USER_REQUEST> handling.")

    def test_panel_message_in_user_input_becomes_panel_mail_card(self):
        lines = [{
            "step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT",
            "status": "DONE", "created_at": "2026-10-10T10:00:00Z",
            "content": '<USER_REQUEST>\n<panel-message from="context restart">Save handoff now.</panel-message>\n'
                       '</USER_REQUEST>\n<ADDITIONAL_METADATA>\nnow\n</ADDITIONAL_METADATA>',
        }]
        self.write_transcript(lines=lines)
        items = chat.answer({"session": SID, "limit": 10})["items"]
        self.assertEqual(len(items), 1)
        self.assertEqual(items[0]["role"], "mail")
        self.assertEqual(items[0]["source"], "panel")
        self.assertEqual(items[0]["from"], "context restart")
        self.assertEqual(items[0]["text"], "Save handoff now.")

    def test_ask_question_variants_single_numbered_and_dismissed(self):
        lines = [
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z",
             "tool_calls": [{"name": "ask_question", "args": {"questions": [
                 {"question": "Deploy target?", "options": ["Staging", "Prod"]},
                 {"question": "Run migrations?", "options": ["Yes", "No"]},
             ]}}]},
            {"step_index": 1, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": "Created At: 2026-10-10T10:00:01Z\nCompleted At: 2026-10-10T10:00:01Z\n"
                        "A1: 1. Deploy target?: Staging\n2. Run migrations?: Yes\n"
                        "A2: 1. Deploy target?: Staging\n2. Run migrations?: Yes"},
            {"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:05Z",
             "tool_calls": [{"name": "ask_question", "args": {"questions": [
                 {"question": "Continue?", "options": ["Yes", "No"]},
             ]}}]},
            {"step_index": 3, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:06Z",
             "content": f"Created At: 2026-10-10T10:00:06Z\nA1: {agy.DISMISSED}"},
            {"step_index": 4, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:08Z",
             "tool_calls": [{"name": "ask_question", "args": {"questions": [
                 {"question": "Colour?", "options": ["Red", "Blue"]},
                 {"question": "Size?", "options": ["S", "L"]},
             ]}}]},
            {"step_index": 5, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:09Z",
             "content": "Created At: 2026-10-10T10:00:09Z\n"
                        "A1: 1: Red\n2: User Skipped\nA2: 1: Red\n2: User Skipped"},
        ]
        self.write_transcript(lines=lines)
        asked = [i for i in chat.answer({"session": SID, "limit": 20})["items"] if i["role"] == "asked"]
        self.assertEqual(len(asked), 3)
        self.assertEqual(asked[2]["asked"], [{"text": "Colour?", "answer": ["Red"]}, {"text": "Size?"}],
                         "a question skipped must not show the marker as its answer")
        self.assertEqual(asked[0]["asked"], [
            {"text": "Deploy target?", "answer": ["Staging"]},
            {"text": "Run migrations?", "answer": ["Yes"]},
        ])
        self.assertNotIn("status", asked[0])
        self.assertEqual(asked[1]["status"], "rejected")
        self.assertNotIn("answer", asked[1]["asked"][0], "dismiss sentinel must not show as an answer")

    def test_panel_mcp_tools_draw_brief_secret_request_notify_letter_and_sent_cards(self):
        lines = [
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z",
             "tool_calls": [
                 {"name": "call_mcp_tool", "args": {
                     "ServerName": "aacpanel", "ToolName": "brief_publish", "Arguments": {"file": "plan.json"}}},
                 {"name": "mcp_aacpanel_secret_ask", "args": {
                     "title": "API key", "template": "KEY="}},
                 {"name": "call_mcp_tool", "args": {
                     "ServerName": "aacpanel", "ToolName": "request",
                     "Arguments": {"title": "Approve deploy", "steps": "run deploy.sh", "blocking": True}}},
                 {"name": "mcp_aacpanel_notify", "args": {"text": "Build finished"}},
                 {"name": "call_mcp_tool", "args": {
                     "ServerName": "aacpanel", "ToolName": "send_to_session",
                     "Arguments": {"to": "reviewer", "text": "Please check PR", "expects": "reply"}}},
                 {"name": "mcp_aacpanel_file_send", "args": {"files": ["/srv/demo/out.txt"]}},
             ]},
            {"step_index": 1, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": "Created At: 2026-10-10T10:00:01Z\nPublished as plan-1: ok"},
            {"step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": "Created At: 2026-10-10T10:00:01Z\nAsked as api-key (act 0123456789abcdef0123456789abcdef)."},
            {"step_index": 3, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": "Created At: 2026-10-10T10:00:01Z\nRequested as fedcba9876543210fedcba9876543210."},
            {"step_index": 4, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": "Created At: 2026-10-10T10:00:01Z\nNotified."},
            {"step_index": 5, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": "Created At: 2026-10-10T10:00:01Z\nSent as claim 11112222333344445555666677778888: delivered"},
            {"step_index": 6, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": 'Created At: 2026-10-10T10:00:01Z\n{"attachments":[{"path":"/srv/demo/out.txt","size":12}],"caption":"Done"}'},
        ]
        path = self.write_transcript(lines=lines)
        items = chat.answer({"session": SID, "limit": 50})["items"]
        roles = [i["role"] for i in items]
        self.assertIn("brief", roles)
        self.assertIn("secret", roles)
        self.assertIn("request", roles)
        self.assertIn("call", roles)
        self.assertIn("mail", roles)
        self.assertIn("sent", roles)

        brief = next(i for i in items if i["role"] == "brief")
        self.assertEqual(brief["id"], "plan-1")
        secret = next(i for i in items if i["role"] == "secret")
        self.assertEqual(secret["name"], "api-key")
        req = next(i for i in items if i["role"] == "request")
        self.assertEqual(req["title"], "Approve deploy")
        mail = next(i for i in items if i["role"] == "mail")
        self.assertEqual((mail["dir"], mail["from"], mail.get("claim")),
                         ("out", "reviewer", "11112222333344445555666677778888"))
        # file_send call is dropped once its sent card is drawn.
        tool_names = [c["name"] for i in items if i["role"] == "tools" for c in i["calls"]]
        self.assertNotIn("aacpanel: file_send", tool_names)

        # waiting.cards() picks up actionable cards through the same parser.
        cards = waiting.cards(path)
        self.assertEqual({c["role"] for c in cards}, {"brief", "secret", "request", "call"})

    def test_media_images_are_served_only_inside_conversation_dir_and_never_svg(self):
        path = self.write_transcript(lines=[])
        conv_dir = os.path.dirname(os.path.dirname(os.path.dirname(path)))
        upload_dir = os.path.join(conv_dir, ".user_uploaded")
        os.makedirs(upload_dir, exist_ok=True)
        good_png = os.path.join(upload_dir, "shot.png")
        with open(good_png, "wb") as f:
            f.write(PNG_BYTES)
        svg_file = os.path.join(upload_dir, "bad.svg")
        with open(svg_file, "w", encoding="utf-8") as f:
            f.write("<svg></svg>")
        outside = os.path.join(self.root, "secret.png")
        with open(outside, "wb") as f:
            f.write(PNG_BYTES)

        rec = {
            "step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT",
            "status": "DONE", "created_at": "2026-10-10T10:00:00Z",
            "content": "<USER_REQUEST>\nSee attached\n</USER_REQUEST>",
            "media": [
                {"mime_type": "image/png", "uri": good_png},
                {"mime_type": "image/svg+xml", "uri": svg_file},
                {"mime_type": "image/png", "uri": outside},
            ],
        }
        self.write_transcript(lines=[rec])
        items = chat.answer({"session": SID, "limit": 10})["items"]
        self.assertEqual([i["role"] for i in items], ["shots", "me"])
        # SVG is filtered out of shots; PNG entries keep their original indices.
        self.assertEqual([s["index"] for s in items[0]["shots"]], [0, 2])
        self.assertEqual(items[0]["shots"][0]["bytes"], len(PNG_BYTES))
        self.assertEqual(items[0]["shots"][1]["bytes"], 0)

        ok_img = chat.answer({"session": SID, "image": {"pos": 0, "index": 0}})
        self.assertTrue(ok_img["ok"], ok_img)
        self.assertEqual(ok_img["media"], "image/png")
        self.assertEqual(base64.b64decode(ok_img["data"]), PNG_BYTES)

        bad_svg = chat.answer({"session": SID, "image": {"pos": 0, "index": 1}})
        self.assertFalse(bad_svg["ok"], "SVG must never be served as a feed image")

        bad_out = chat.answer({"session": SID, "image": {"pos": 0, "index": 2}})
        self.assertFalse(bad_out["ok"], "a media URI outside the conversation brain dir must be refused")

    def test_permits_cards_match_tool_and_decision_without_misattributing_deny(self):
        self.write_transcript()
        permits_file = held.permits_path(SID)
        os.makedirs(os.path.dirname(permits_file), exist_ok=True)
        # Only the second run_command was denied; the first ran in auto mode without a permit entry.
        with open(permits_file, "w", encoding="utf-8") as f:
            json.dump([{"use": "call_999", "tool": "run_command", "decision": "deny"}], f)

        items = chat.answer({"session": SID, "limit": 50})["items"]
        permitted = [i for i in items if i["role"] == "permitted"]
        self.assertEqual(len(permitted), 1)
        row = {k: v for k, v in permitted[0]["rows"][0].items() if k not in ("pos", "index")}
        self.assertEqual(row, {"tool": "Bash", "decision": "deny", "subject": "rm -rf /tmp/nope"},
                         "a deny permit must match the denied error step, never the earlier succeeded run_command")

    def test_permits_allow_and_deny_both_attach_in_order(self):
        self.write_transcript()
        permits_file = held.permits_path(SID)
        os.makedirs(os.path.dirname(permits_file), exist_ok=True)
        with open(permits_file, "w", encoding="utf-8") as f:
            json.dump([
                {"use": "call_1", "tool": "run_command", "decision": "allow"},
                {"use": "call_2", "tool": "run_command", "decision": "deny"},
            ], f)
        items = chat.answer({"session": SID, "limit": 50})["items"]
        permitted = [i for i in items if i["role"] == "permitted"]
        self.assertEqual([(p["rows"][0]["decision"], p["rows"][0]["subject"]) for p in permitted], [
            ("allow", "echo ok"),
            ("deny", "rm -rf /tmp/nope"),
        ])
        for row in (p["rows"][0] for p in permitted):
            whole = chat.answer({"session": SID, "call": {"pos": row["pos"], "index": row["index"]}})
            self.assertIn(row["subject"], json.loads(whole["args"]).values(), "a row opens its own call")

    def test_state_reply_returns_holder_ask_checklist_and_queue(self):
        self.write_transcript()
        ask = {
            "sessionId": SID, "toolUseId": "call_ask_1", "cwd": "/srv/demo",
            "at": "2026-10-10T10:01:00Z",
            "questions": [{"id": "q1", "text": "Proceed?", "header": "", "multi": False,
                           "options": [{"label": "Yes"}, {"label": "No"}], "other": True}],
        }
        self.hold(
            ask=ask, waiting=["AskUserQuestion"], waitingUses=["call_ask_1"],
            queue=1, queued=[{"messageId": "m1", "fingerprint": "abc", "since": "2026-10-10T10:01:01Z"}],
        )
        import checklists
        os.makedirs(checklists.checklists_dir(), exist_ok=True)
        cfile = checklists.name_of(self.home, "/srv/demo", "gemini-dev")
        with open(os.path.join(checklists.checklists_dir(), cfile), "w", encoding="utf-8") as f:
            json.dump({
                "configDir": self.home, "repo": "/srv/demo", "dir": "/srv/demo",
                "name": "gemini-dev", "sessionId": SID, "at": "2026-10-10T10:00:50Z",
                "items": [{"text": "Ship stage 3", "status": "active", "since": "2026-10-10T10:00:50Z"}],
            }, f)

        reply = chat.answer({"session": SID, "limit": 20, "state": True})
        self.assertTrue(reply["ok"], reply)
        st = reply["state"]
        self.assertEqual(st["ask"], ask)
        self.assertEqual(st["checklist"]["items"][0]["text"], "Ship stage 3")
        self.assertEqual(st["queue"]["messages"][0]["messageId"], "m1")

    def test_search_and_incremental_tail_growth_and_edge_isolation(self):
        lines = [
            {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z", "content": "<USER_REQUEST>\nFind needlealpha\n</USER_REQUEST>"},
            {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z", "model": "gemini-4-neon-low",
             "tool_calls": [{"name": "run_command", "args": {"CommandLine": "ls"}}]},
        ]
        path = self.write_transcript(lines=lines)
        found = search.search(path, "needlealpha")
        self.assertEqual(found["total"], 1)
        self.assertEqual(found["matches"][0]["role"], "me")

        first = chat.answer({"session": SID, "limit": 20})
        last_pos = first["last"]
        tools = [c for i in first["items"] if i["role"] == "tools" for c in i["calls"]]
        self.assertTrue(tools[0].get("open"), "call without GENERIC result yet must stay open")

        # Append a partial line (no trailing newline) so Piece.edge() runs on a shallow copy
        # of asks/state without mutating Piece.asks.
        result_rec = {
            "step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE",
            "created_at": "2026-10-10T10:00:02Z", "content": "Created At: 2026-10-10T10:00:02Z\nok",
        }
        with open(path, "a", encoding="utf-8") as f:
            f.write(json.dumps(result_rec))
        mid = chat.answer({"session": SID, "limit": 20})
        mid_tools = [c for i in mid["items"] if i["role"] == "tools" for c in i["calls"]]
        self.assertFalse(mid_tools[0].get("open"), "edge read settles open call")

        # Complete the newline: Piece.read_on parses the same record cleanly from untouched state.
        with open(path, "a", encoding="utf-8") as f:
            f.write("\n")
        after = chat.answer({"session": SID, "limit": 20, "after": last_pos})
        after_tools = [c for i in after["items"] if i["role"] == "tools" for c in i["calls"]]
        self.assertEqual(len(after_tools), 1)
        self.assertFalse(after_tools[0].get("open"), "after= incremental poll re-emits settled call group")

    def test_transcript_cwd_uses_sqlite_metadata_and_attaches_project_files(self):
        project = os.path.join(self.root, "repo")
        os.makedirs(project)
        note = os.path.join(project, "readme.txt")
        with open(note, "w", encoding="utf-8") as f:
            f.write("project documentation\n")
        lines = [
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z", "model": "gemini-4-neon-low",
             "content": "See `readme.txt` for details."},
        ]
        path = self.write_transcript(lines=lines, cwd=project)
        self.assertEqual(chat.transcript_cwd(path), project)
        items = chat.answer({"session": SID, "limit": 10})["items"]
        self.assertEqual(items[0]["files"][0]["name"], "readme.txt")

        read_reply = chat.answer({"session": SID, "file": "readme.txt"})
        self.assertTrue(read_reply["ok"], read_reply)
        self.assertIn("project documentation", read_reply["text"])

    def test_withdrawn_messages_are_marked_in_agy_feed(self):
        lines = [{
            "step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT",
            "status": "DONE", "created_at": "2026-10-10T10:00:00Z",
            "content": "<USER_REQUEST>\nCancel this prompt\n</USER_REQUEST>",
        }]
        self.write_transcript(lines=lines)
        wpath = held.withdrawn_path(SID)
        os.makedirs(os.path.dirname(wpath), exist_ok=True)
        with open(wpath, "w", encoding="utf-8") as f:
            json.dump([held.fingerprint("Cancel this prompt")], f)
        items = chat.answer({"session": SID, "limit": 10})["items"]
        self.assertEqual(items[0].get("state"), "withdrawn")

    def test_update_steps_json_string_formats_todo_arg_and_handles_invalid_json(self):
        steps = [
            {"title": "Read transcript", "status": "done"},
            {"title": "Skip old path", "status": "skipped"},
            {"title": "Broken probe", "status": "failed"},
            {"title": "Wire checklist", "status": "in_progress"},
            {"title": "Run checks", "status": "pending"},
        ]
        lines = [
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z",
             "tool_calls": [
                 {"name": "update_steps", "args": {"steps": json.dumps(steps)}},
                 {"name": "update_steps", "args": {"steps": "{broken json"}},
             ]},
            {"step_index": 1, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z", "content": "Created At: 2026-10-10T10:00:01Z\nOK"},
            {"step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:02Z", "content": "Created At: 2026-10-10T10:00:02Z\nOK"},
        ]
        self.write_transcript(lines=lines)
        items = chat.answer({"session": SID, "limit": 20})["items"]
        calls = [c for i in items if i["role"] == "tools" for c in i["calls"]]
        self.assertEqual([c["name"] for c in calls], ["TodoWrite", "TodoWrite"])
        self.assertEqual(calls[0]["arg"], "Wire checklist (1/5)")
        self.assertEqual(calls[1]["arg"], "")

    def test_enter_and_exit_plan_mode_cards_and_positional_matching(self):
        plan_md = "## Rollout Plan\n\n1. Update parser\n2. Add tests"
        lines = [
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z",
             "tool_calls": [{"name": "enter_plan_mode", "args": {"reason": "Inspect layout\nSecond line"}}]},
            {"step_index": 1, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z", "content": "Created At: 2026-10-10T10:00:01Z\nPlan mode is on."},
            {"step_index": 2, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:05Z",
             "tool_calls": [
                 {"name": "exit_plan_mode", "args": {"plan": plan_md}},
                 {"name": "read_file", "args": {"Path": "/srv/demo/app.py"}},
             ]},
            {"step_index": 3, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:06Z", "content": "Created At: 2026-10-10T10:00:06Z\nPlan mode is off."},
            {"step_index": 4, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:07Z", "content": "Created At: 2026-10-10T10:00:07Z\napp.py body"},
            {"step_index": 5, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:09Z",
             "tool_calls": [{"name": "exit_plan_mode", "args": {"plan": "   "}}]},
            {"step_index": 6, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:10Z", "content": "Created At: 2026-10-10T10:00:10Z\nPlan mode is off."},
        ]
        self.write_transcript(lines=lines)
        items = chat.answer({"session": SID, "limit": 50})["items"]

        plans = [i for i in items if i["role"] == "plan"]
        self.assertEqual(len(plans), 1)
        self.assertEqual(plans[0]["text"], plan_md)
        self.assertFalse(plans[0]["cut"])

        calls = [c for i in items if i["role"] == "tools" for c in i["calls"]]
        self.assertEqual([c["name"] for c in calls], ["EnterPlanMode", "Read", "ExitPlanMode"])
        self.assertEqual(calls[0]["arg"], "Inspect layout ⏎ Second line")
        self.assertFalse(calls[1].get("open"), "sibling call after exit_plan_mode must still match its GENERIC result")

        enter_details = chat.answer({"session": SID, "call": {"pos": calls[0]["pos"], "index": calls[0]["index"]}})
        self.assertTrue(enter_details["ok"], enter_details)
        self.assertEqual(enter_details["result"], "Plan mode is on.")
        self.assertIn("Second line", enter_details["args"])

        read_details = chat.answer({"session": SID, "call": {"pos": calls[1]["pos"], "index": calls[1]["index"]}})
        self.assertTrue(read_details["ok"], read_details)
        self.assertEqual(read_details["result"], "app.py body")

    def test_generate_image_attaches_and_serves_shots_strictly_inside_conv_dir(self):
        path = self.write_transcript(lines=[])
        conv_dir = os.path.dirname(os.path.dirname(os.path.dirname(path)))
        good_png = os.path.join(conv_dir, "mockup.png")
        with open(good_png, "wb") as f:
            f.write(PNG_BYTES)
        svg_file = os.path.join(conv_dir, "vector.svg")
        with open(svg_file, "w", encoding="utf-8") as f:
            f.write("<svg></svg>")
        outside = os.path.join(self.root, "outside.png")
        with open(outside, "wb") as f:
            f.write(PNG_BYTES)
        sibling_dir = os.path.join(os.path.dirname(conv_dir), OTHER)
        os.makedirs(sibling_dir, exist_ok=True)
        sibling_png = os.path.join(sibling_dir, "other.png")
        with open(sibling_png, "wb") as f:
            f.write(PNG_BYTES)
        escape_link = os.path.join(conv_dir, "escape.png")
        os.symlink(outside, escape_link)
        traversal = os.path.join(conv_dir, "..", OTHER, "other.png")

        lines = [
            # 0: valid generate_image inside brain/<conv>/ (with double timestamps and trailing period)
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z",
             "tool_calls": [
                 {"name": "generate_image", "args": {"ImageName": "hero_card", "Prompt": "Draw card"}},
                 {"name": "generate_image", "args": {"Prompt": "Outside dir"}},
                 {"name": "generate_image", "args": {"Prompt": "Symlink escape"}},
                 {"name": "generate_image", "args": {"Prompt": "Traversal"}},
                 {"name": "generate_image", "args": {"Prompt": "SVG refused"}},
                 {"name": "generate_image", "args": {"Prompt": "Failed call"}},
                 {"name": "run_command", "args": {"CommandLine": "echo fake"}},
             ]},
            {"step_index": 1, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": f"Created At: 2026-10-10T10:00:00Z\nCompleted At: 2026-10-10T10:00:01Z\n"
                        f"Created At: 2026-10-10T10:00:00Z\nCompleted At: 2026-10-10T10:00:01Z\n"
                        f"Generated image is saved at {good_png}."},
            {"step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:02Z",
             "content": f"Created At: 2026-10-10T10:00:02Z\nGenerated image is saved at {outside}."},
            {"step_index": 3, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:03Z",
             "content": f"Created At: 2026-10-10T10:00:03Z\nGenerated image is saved at {escape_link}."},
            {"step_index": 4, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:04Z",
             "content": f"Created At: 2026-10-10T10:00:04Z\nGenerated image is saved at {traversal}."},
            {"step_index": 5, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:05Z",
             "content": f"Created At: 2026-10-10T10:00:05Z\nGenerated image is saved at {svg_file}."},
            {"step_index": 6, "source": "MODEL", "type": "GENERIC", "status": "ERROR",
             "created_at": "2026-10-10T10:00:06Z", "error": "quota exceeded",
             "content": f"Created At: 2026-10-10T10:00:06Z\nGenerated image is saved at {good_png}."},
            {"step_index": 7, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:07Z",
             "content": f"Created At: 2026-10-10T10:00:07Z\nGenerated image is saved at {good_png}."},
        ]
        self.write_transcript(lines=lines)
        items = chat.answer({"session": SID, "limit": 20})["items"]
        calls = [c for i in items if i["role"] == "tools" for c in i["calls"]]
        self.assertEqual(len(calls), 7)

        valid = calls[0]
        self.assertEqual(valid["name"], "generate_image")
        self.assertEqual(valid["arg"], "hero_card")
        self.assertEqual(valid.get("shots"), [{
            "index": 0, "pos": valid["pos"], "part": 0,
            "media": "image/png", "bytes": len(PNG_BYTES),
        }])
        img = chat.answer({"session": SID, "image": {"pos": valid["pos"], "index": 0, "part": 0}})
        self.assertTrue(img["ok"], img)
        self.assertEqual(img["media"], "image/png")
        self.assertEqual(base64.b64decode(img["data"]), PNG_BYTES)

        for idx, rejected in enumerate(calls[1:], start=1):
            self.assertNotIn("shots", rejected, f"call {idx} ({rejected['arg']}) must not attach a shot")
            res = chat.answer({"session": SID, "image": {"pos": rejected["pos"], "index": idx, "part": 0}})
            self.assertFalse(res["ok"], f"direct image read for call {idx} ({rejected['arg']}) must be refused")

    def test_subagent_generate_image_in_parent_dir_requires_proved_link(self):
        parent_id = "33333333-4444-4555-8666-777777777777"
        fake_parent_id = "44444444-5555-4666-8777-888888888888"

        sub_path = self.write_transcript(sid=SID, lines=[])
        parent_path = self.write_transcript(sid=parent_id, lines=[
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z",
             "tool_calls": [{"name": "invoke_subagent", "args": {"Role": "Image Generator", "TypeName": "image-generator", "Prompt": "Draw"}}]},
            {"step_index": 1, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": "Created At: 2026-10-10T10:00:00Z\nCompleted At: 2026-10-10T10:00:01Z\n"
                        "Created At: 2026-10-10T10:00:00Z\nCompleted At: 2026-10-10T10:00:01Z\n"
                        "Created the following subagent:\n"
                        + json.dumps({"conversationId": SID}) + "\nWait for it."},
        ])
        # Fake parent did NOT invoke SID; even a run_command printing the spawn line must not prove the link.
        fake_path = self.write_transcript(sid=fake_parent_id, lines=[
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z",
             "tool_calls": [{"name": "run_command", "args": {"CommandLine": "echo spoof"}}]},
            {"step_index": 1, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:01Z",
             "content": "Created At: 2026-10-10T10:00:01Z\nCreated the following subagent:\n"
                        + json.dumps({"conversationId": SID})},
        ])
        other_path = self.write_transcript(sid=OTHER, lines=[])

        sub_dir = os.path.dirname(os.path.dirname(os.path.dirname(sub_path)))
        parent_dir = os.path.dirname(os.path.dirname(os.path.dirname(parent_path)))
        fake_dir = os.path.dirname(os.path.dirname(os.path.dirname(fake_path)))
        other_dir = os.path.dirname(os.path.dirname(os.path.dirname(other_path)))

        parent_png = os.path.join(parent_dir, "hero_parent.png")
        own_png = os.path.join(sub_dir, "own_sub.png")
        fake_png = os.path.join(fake_dir, "fake_parent.png")
        other_png = os.path.join(other_dir, "foreign.png")
        outside_png = os.path.join(self.root, "secret_outside.png")
        parent_svg = os.path.join(parent_dir, "vector.svg")
        parent_escape = os.path.join(parent_dir, "escape_link.png")
        parent_traversal = os.path.join(parent_dir, "..", OTHER, "foreign.png")

        for p in (parent_png, own_png, fake_png, other_png, outside_png):
            with open(p, "wb") as f:
                f.write(PNG_BYTES)
        with open(parent_svg, "w", encoding="utf-8") as f:
            f.write("<svg></svg>")
        os.symlink(outside_png, parent_escape)

        sub_lines = [
            {"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:05Z",
             "tool_calls": [
                 {"name": "generate_image", "args": {"ImageName": "in-parent"}},
                 {"name": "generate_image", "args": {"ImageName": "in-own"}},
                 {"name": "generate_image", "args": {"ImageName": "in-fake-parent"}},
                 {"name": "generate_image", "args": {"ImageName": "in-foreign"}},
                 {"name": "generate_image", "args": {"ImageName": "parent-symlink"}},
                 {"name": "generate_image", "args": {"ImageName": "parent-traversal"}},
                 {"name": "generate_image", "args": {"ImageName": "parent-svg"}},
                 {"name": "generate_image", "args": {"ImageName": "parent-failed"}},
                 {"name": "run_command", "args": {"CommandLine": "echo spoof"}},
             ]},
            {"step_index": 1, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:06Z",
             "content": f"Created At: 2026-10-10T10:00:05Z\nCompleted At: 2026-10-10T10:00:06Z\n"
                        f"Created At: 2026-10-10T10:00:05Z\nCompleted At: 2026-10-10T10:00:06Z\n"
                        f"Generated image is saved at {parent_png}."},
            {"step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:07Z",
             "content": f"Created At: 2026-10-10T10:00:07Z\nGenerated image is saved at {own_png}."},
            {"step_index": 3, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:08Z",
             "content": f"Created At: 2026-10-10T10:00:08Z\nGenerated image is saved at {fake_png}."},
            {"step_index": 4, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:09Z",
             "content": f"Created At: 2026-10-10T10:00:09Z\nGenerated image is saved at {other_png}."},
            {"step_index": 5, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:10Z",
             "content": f"Created At: 2026-10-10T10:00:10Z\nGenerated image is saved at {parent_escape}."},
            {"step_index": 6, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:11Z",
             "content": f"Created At: 2026-10-10T10:00:11Z\nGenerated image is saved at {parent_traversal}."},
            {"step_index": 7, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:12Z",
             "content": f"Created At: 2026-10-10T10:00:12Z\nGenerated image is saved at {parent_svg}."},
            {"step_index": 8, "source": "MODEL", "type": "GENERIC", "status": "ERROR",
             "created_at": "2026-10-10T10:00:13Z", "error": "quota exceeded",
             "content": f"Created At: 2026-10-10T10:00:13Z\nGenerated image is saved at {parent_png}."},
            {"step_index": 9, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:14Z",
             "content": f"Created At: 2026-10-10T10:00:14Z\nGenerated image is saved at {parent_png}."},
        ]
        self.write_transcript(sid=SID, lines=sub_lines)

        def calls_of(extra=None):
            req = {"session": SID, "limit": 20}
            if extra:
                req.update(extra)
            items = chat.answer(req)["items"]
            return [c for i in items if i["role"] == "tools" for c in i["calls"]]

        # 1. Without a parent, only the subagent's own brain/<sub_id>/ image is attached.
        standalone = calls_of()
        self.assertNotIn("shots", standalone[0])
        self.assertEqual(len(standalone[1].get("shots") or []), 1)
        self.assertFalse(chat.answer({"session": SID, "image": {"pos": standalone[0]["pos"], "index": 0, "part": 0}})["ok"])

        # 2. With the proved parent, both brain/<parent>/ and brain/<sub_id>/ shots show and serve;
        # foreign dir, symlink escape, traversal, SVG, errored call, and non-generate_image stay refused.
        proved = calls_of({"parent": parent_id})
        self.assertEqual(proved[0].get("shots"), [{
            "index": 0, "pos": proved[0]["pos"], "part": 0,
            "media": "image/png", "bytes": len(PNG_BYTES),
        }])
        self.assertEqual(len(proved[1].get("shots") or []), 1)
        img_parent = chat.answer({"session": SID, "parent": parent_id,
                                  "image": {"pos": proved[0]["pos"], "index": 0, "part": 0}})
        self.assertTrue(img_parent["ok"], img_parent)
        self.assertEqual(img_parent["media"], "image/png")
        self.assertEqual(base64.b64decode(img_parent["data"]), PNG_BYTES)

        for idx in range(2, len(proved)):
            self.assertNotIn("shots", proved[idx], f"call {idx} ({proved[idx]['arg']}) must not attach a shot")
            res = chat.answer({"session": SID, "parent": parent_id,
                               "image": {"pos": proved[idx]["pos"], "index": idx, "part": 0}})
            self.assertFalse(res["ok"], f"direct read for call {idx} ({proved[idx]['arg']}) must be refused")

        # 3. Piece cache stays isolated: standalone request after proved request still omits parent shot.
        standalone_after = calls_of()
        self.assertNotIn("shots", standalone_after[0])

        # 4. Spoofed parent (not spawning SID) cannot expose brain/<fake_parent>/ or brain/<parent>/.
        spoofed = calls_of({"parent": fake_parent_id})
        self.assertNotIn("shots", spoofed[0])
        self.assertNotIn("shots", spoofed[2], "spoofed parent without invoke_subagent proof must not expose its brain dir")
        self.assertFalse(chat.answer({"session": SID, "parent": fake_parent_id,
                                      "image": {"pos": spoofed[2]["pos"], "index": 2, "part": 0}})["ok"])
        self.assertFalse(chat.answer({"session": SID, "parent": fake_parent_id,
                                      "image": {"pos": spoofed[0]["pos"], "index": 0, "part": 0}})["ok"])

    def test_settled_batch_records_completed_at_in_end_without_changing_at(self):
        # A batch of edits starts at PLANNER_RESPONSE created_at and settles at each
        # GENERIC record's Completed At: at stays the call start while end carries
        # the completion time (both on full reads and on after= polls).
        lines = [
            {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
             "created_at": "2026-10-10T10:00:00Z", "content": "<USER_REQUEST>\nEdit three files\n</USER_REQUEST>"},
            {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T10:00:02Z", "model": "gemini-4-neon-xhigh",
             "tool_calls": [
                 {"name": "edit_file", "args": {"Path": "/srv/proj/a.py", "Target": "a", "Replacement": "b"}},
                 {"name": "edit_file", "args": {"Path": "/srv/proj/b.py", "Target": "a", "Replacement": "b"}},
                 {"name": "edit_file", "args": {"Path": "/srv/proj/c.py", "Target": "a", "Replacement": "b"}},
             ]},
        ]
        path = self.write_transcript(lines=lines)
        first = chat.answer({"session": SID, "limit": 20})
        first_calls = [c for i in first["items"] if i["role"] == "tools" for c in i["calls"]]
        self.assertEqual([bool(c.get("open")) for c in first_calls], [True, True, True])
        self.assertTrue(all("end" not in c for c in first_calls))

        results = [
            {"step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:08Z",
             "content": "Created At: 2026-10-10T10:00:08Z\nCompleted At: 2026-10-10T10:00:45Z\nMade 1 replacement"},
            {"step_index": 3, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:33Z",
             "content": "Created At: 2026-10-10T10:00:33Z\nCompleted At: 2026-10-10T10:00:46Z\nMade 1 replacement"},
            {"step_index": 4, "source": "MODEL", "type": "GENERIC", "status": "DONE",
             "created_at": "2026-10-10T10:00:44Z",
             "content": "Created At: 2026-10-10T10:00:44Z\nCompleted At: 2026-10-10T10:00:47Z\nMade 1 replacement"},
        ]
        with open(path, "a", encoding="utf-8") as f:
            for rec in results:
                f.write(json.dumps(rec) + "\n")

        after = chat.answer({"session": SID, "limit": 20, "after": first["last"]})
        after_calls = [c for i in after["items"] if i["role"] == "tools" for c in i["calls"]]
        self.assertEqual(len(after_calls), 3)
        self.assertEqual([c.get("open") for c in after_calls], [None, None, None])
        self.assertEqual([c["at"] for c in after_calls], ["2026-10-10T10:00:02Z"] * 3)
        self.assertEqual([c.get("end") for c in after_calls],
                         ["2026-10-10T10:00:45Z", "2026-10-10T10:00:46Z", "2026-10-10T10:00:47Z"])

        full = chat.answer({"session": SID, "limit": 20})
        full_calls = [c for i in full["items"] if i["role"] == "tools" for c in i["calls"]]
        self.assertEqual([c["at"] for c in full_calls], ["2026-10-10T10:00:02Z"] * 3)
        self.assertEqual([c.get("end") for c in full_calls],
                         ["2026-10-10T10:00:45Z", "2026-10-10T10:00:46Z", "2026-10-10T10:00:47Z"])


if __name__ == "__main__":
    unittest.main()
