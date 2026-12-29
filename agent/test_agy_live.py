import json
import os
import shutil
import sqlite3
import subprocess
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402
import agy_archive  # noqa: E402
import archive  # noqa: E402
import chat  # noqa: E402
import checklists  # noqa: E402
import contours  # noqa: E402
import ctx  # noqa: E402
import held  # noqa: E402
import notes  # noqa: E402
import paths  # noqa: E402
import roles  # noqa: E402
import sessionfile  # noqa: E402
from chat import agy  # noqa: E402
from collect import live  # noqa: E402
from test_agy_chat import encode_metadata, put_env  # noqa: E402

CLAUDE_PID, SHELL_PID, AGY_PID, HELD_PID, OTHER_PID = 5100100, 5100200, 5100300, 5100400, 5100500
CLAUDE_SID = "55555555-5555-4555-8555-555555555555"
HELD_SID = "66666666-6666-4666-8666-666666666666"
OUTSIDE_SID = "77777777-7777-4777-8777-777777777777"
PIDLOCK_SID = "88888888-8888-4888-8888-888888888888"

BOOT = 1791640000
TICKS = 600


class AgyHomes(unittest.TestCase):
    def setUp(self):
        self.root = os.path.realpath(test_barrier.tmp_path(prefix="agyhomes-"))
        self.addCleanup(shutil.rmtree, self.root, True)
        self.addCleanup(setattr, contours, "REGISTRY", contours.REGISTRY)
        contours.REGISTRY = ""
        put_env(self, contours.HOME_ENV, None)
        put_env(self, "HOME", self.root)

    def test_default_agy_home_is_personal_dot_gemini(self):
        put_env(self, contours.AGY_ENV, None)
        self.assertEqual(contours.agy_homes(), [("personal", os.path.join(self.root, ".gemini"))])

    def test_not_served_returns_no_agy_homes(self):
        put_env(self, contours.AGY_ENV, None)
        put_env(self, contours.AGENTS_ENV, "claude,codex")
        self.assertEqual(contours.agy_homes(), [])

    def test_working_contour_accounts_are_listed_and_resolved_to_their_contour(self):
        panel_root = os.path.join(self.root, "panel-root")
        acct = os.path.join(panel_root, "contours", "acme", "agy", "accounts", "main")
        os.makedirs(acct)
        os.makedirs(os.path.join(panel_root, "contours", "acme", "agy", "shared"))
        with open(os.path.join(panel_root, "layout"), "w", encoding="utf-8") as f:
            f.write("1\n")
        put_env(self, "AACP_ROOT", panel_root)
        put_env(self, contours.AGY_ENV, os.path.join(self.root, ".gemini"))

        self.assertEqual(contours.agy_homes(), [
            ("personal", os.path.join(self.root, ".gemini")),
            ("acme", acct),
        ])
        self.assertEqual(contours.agy_contour(acct), "acme")
        self.assertEqual(contours.agy_contour(os.path.join(self.root, ".gemini")), "personal")


class AgyLiveBase(unittest.TestCase):
    def setUp(self):
        agy_archive._meta_cache.clear()
        self.root = os.path.realpath(test_barrier.tmp_path(prefix="agylive-"))
        self.addCleanup(shutil.rmtree, self.root, True)
        self.proc = os.path.join(self.root, "proc")
        os.makedirs(self.proc)
        with open(os.path.join(self.proc, "stat"), "w", encoding="utf-8") as f:
            f.write(f"cpu 0 0 0 0\nbtime {BOOT}\n")
        self.addCleanup(setattr, ctx, "PROC", ctx.PROC)
        ctx.PROC = self.proc
        self.lives = os.path.join(self.root, "claude-sessions")
        os.makedirs(self.lives)
        self.addCleanup(setattr, archive, "LIVE", archive.LIVE)
        archive.LIVE = self.lives
        projects = os.path.join(self.root, "projects")
        os.makedirs(projects)
        self.addCleanup(setattr, chat, "PROJECTS_DIR", chat.PROJECTS_DIR)
        chat.PROJECTS_DIR = projects
        self.addCleanup(setattr, notes, "BOARD", notes.BOARD)
        notes.BOARD = notes.Board(os.path.join(self.root, "notes.json"))

        put_env(self, "HOME", self.root)
        put_env(self, "XDG_RUNTIME_DIR", os.path.join(self.root, "run"))
        put_env(self, "XDG_STATE_HOME", os.path.join(self.root, "state"))
        os.makedirs(held.stream_dir(), exist_ok=True)
        self.personal = os.path.join(self.root, ".gemini")
        self.work = os.path.join(self.root, ".gemini-profiles", "work")
        put_env(self, contours.AGY_ENV, os.pathsep.join([self.personal, self.work]))

    def process(self, pid, comm, args, env=None, ppid=1, files=(), cwd=None):
        d = os.path.join(self.proc, str(pid))
        os.makedirs(os.path.join(d, "fd"))
        with open(os.path.join(d, "comm"), "w", encoding="utf-8") as f:
            f.write(comm + "\n")
        with open(os.path.join(d, "cmdline"), "wb") as f:
            f.write(b"\0".join(a.encode() for a in args) + b"\0")
        with open(os.path.join(d, "environ"), "wb") as f:
            f.write(b"".join(f"{k}={v}".encode() + b"\0" for k, v in (env or {}).items()))
        with open(os.path.join(d, "stat"), "w", encoding="utf-8") as f:
            f.write(f"{pid} ({comm}) S {ppid} " + " ".join(["0"] * 17) + f" {TICKS} 0 0\n")
        for n, path in enumerate(files):
            os.symlink(path, os.path.join(d, "fd", str(n + 3)))
        if cwd:
            os.symlink(cwd, os.path.join(d, "cwd"))

    def make_conv(self, home, sid, cwd="/srv/lab", lines=None):
        tpath = agy.transcript_of(home, sid)
        os.makedirs(os.path.dirname(tpath), exist_ok=True)
        if lines is None:
            lines = [
                {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
                 "created_at": "2026-10-10T12:00:00Z", "content": "<USER_REQUEST>\nhi\n</USER_REQUEST>"},
                {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
                 "created_at": "2026-10-10T12:00:05Z", "model": "gemini-4-neon-low",
                 "input_tokens": 20_000, "cache_read_tokens": 10_000, "output_tokens": 486,
                 "content": "hello"},
            ]
        with open(tpath, "w", encoding="utf-8") as f:
            for rec in lines:
                f.write(json.dumps(rec) + "\n")
        db_path = os.path.join(home, "antigravity-cli", "conversations", f"{sid}.db")
        os.makedirs(os.path.dirname(db_path), exist_ok=True)
        db = sqlite3.connect(db_path)
        db.execute("CREATE TABLE IF NOT EXISTS trajectory_metadata_blob (id TEXT PRIMARY KEY, data BLOB)")
        db.execute("INSERT OR REPLACE INTO trajectory_metadata_blob VALUES ('main', ?)",
                   (encode_metadata(cwd, 1791626400, sid),))
        db.commit()
        db.close()
        lock = os.path.join(home, "antigravity-cli", "presence", f"{sid}.lock")
        os.makedirs(os.path.dirname(lock), exist_ok=True)
        return tpath, lock

    def hold_agy(self, sid=HELD_SID, pid=HELD_PID, holder=None, home=None, **extra):
        home = home or self.personal
        tpath, _ = self.make_conv(home, sid, cwd=extra.get("cwd") or "/srv/lab")
        data = {
            "protocol": 1, "agent": "agy", "name": "gem-main", "sessionId": sid,
            "pid": pid, "holder": os.getpid() if holder is None else holder,
            "started": "2026-10-10T12:00:00Z", "busy": False,
            "model": "gemini-4-neon", "effort": "high", "mode": "accept-edits",
            "waiting": [], "waitingUses": [], "queue": 0, "queued": [], "tasks": 0,
            "updated": "2026-10-10T12:00:06Z",
            "cwd": "/srv/lab", "contour": "work",
            "agyHome": home, "transcript": tpath,
            "agentVersion": "1.5.25",
        }
        data.update(extra)
        with open(os.path.join(held.stream_dir(), f"{sid}.json"), "w", encoding="utf-8") as f:
            json.dump(data, f)
        return tpath


class HeldSessions(AgyLiveBase):
    def test_dead_holder_is_ignored_and_live_holder_builds_snapshot_row(self):
        dead = subprocess.Popen(["true"])
        dead.wait()
        self.hold_agy(sid=OUTSIDE_SID, holder=dead.pid)
        # A live codex state file beside agy must never be returned by held.agy_sessions().
        codex_state = os.path.join(held.stream_dir(), f"{CLAUDE_SID}.json")
        with open(codex_state, "w", encoding="utf-8") as f:
            json.dump({"protocol": 1, "agent": "codex", "sessionId": CLAUDE_SID,
                       "holder": os.getpid(), "pid": 0, "cwd": "/srv/other"}, f)
        self.assertEqual([d["sessionId"] for d in held.agy_sessions()], [])
        os.unlink(codex_state)
        self.process(HELD_PID, "agy", ["agy", "acp", "--gemini-dir", self.personal])
        self.hold_agy(
            sid=HELD_SID, pid=HELD_PID,
            context={"tokens": 104_858, "window": 1_048_576, "at": "2026-10-10T12:01:00Z"},
            title="Gemini helper", parent="lead", queue=2,
            compacting="2026-10-10T12:01:05Z", limitHit="2026-10-10T12:01:06Z",
        )
        # Put role, pin and checklist under the agy home + cwd + name.
        os.makedirs(roles.roles_dir(), exist_ok=True)
        with open(os.path.join(roles.roles_dir(), roles.file_name(self.personal, "/srv/lab", "gem-main")),
                  "w", encoding="utf-8") as f:
            json.dump({"configDir": self.personal, "repo": "/srv/lab", "name": "gem-main",
                       "role": "verifier"}, f)
        os.makedirs(sessionfile.state_dir("pins"), exist_ok=True)
        with open(os.path.join(sessionfile.state_dir("pins"),
                               roles.file_name(self.personal, "/srv/lab", "gem-main")),
                  "w", encoding="utf-8") as f:
            json.dump({"configDir": self.personal, "repo": "/srv/lab", "name": "gem-main",
                       "at": "2026-10-10T12:00:30Z"}, f)
        os.makedirs(checklists.checklists_dir(), exist_ok=True)
        with open(os.path.join(checklists.checklists_dir(),
                               checklists.name_of(self.personal, "/srv/lab", "gem-main")),
                  "w", encoding="utf-8") as f:
            json.dump({"configDir": self.personal, "repo": "/srv/lab", "name": "gem-main",
                       "sessionId": HELD_SID, "at": "2026-10-10T12:00:40Z",
                       "items": [{"text": "Verify feed", "status": "active"}]}, f)

        rows = live.sessions()["sessions"]
        self.assertEqual([r["sessionId"] for r in rows], [HELD_SID],
                         "dead holder must be skipped")
        row = rows[0]
        self.assertEqual((row["agent"], row["transport"], row["session"]), ("agy", "stream", "gem-main"))
        self.assertEqual(row["profile"], "work",
                         "holder contour wins even when agyHome falls back to personal ~/.gemini")
        self.assertEqual((row["model"], row["effort"], row["mode"]), ("gemini-4-neon", "high", "accept-edits"))
        self.assertEqual((row["tokens"], row["limit"], row["pct"], row["limitKnown"]),
                         (104_858, 1_048_576, 10.0, True))
        self.assertEqual(row["lastTurnAt"], "2026-10-10T12:00:00Z")
        self.assertNotIn("title", row, "the title agy made up is not the session's name")
        self.assertEqual(row["parent"], {"session": "lead"})
        self.assertEqual(row["version"], "1.5.25")
        self.assertEqual(row["queued"], 2)
        self.assertEqual(row["compacting"], "2026-10-10T12:01:05Z")
        self.assertEqual(row["limitHit"], {"at": "2026-10-10T12:01:06Z", "window": ""})
        self.assertEqual(row["openedKey"], f"process-{HELD_PID}-{TICKS}")
        self.assertEqual(row["role"], "verifier")
        self.assertEqual(row["pinnedAt"], "2026-10-10T12:00:30Z")
        self.assertEqual(row["checklist"]["items"][0]["text"], "Verify feed")
        self.assertNotIn("home", row, "agy rows must not claim the host's unclosable main session mark")

    def test_orchestrator_without_effort_does_not_inherit_earlier_transcript_effort(self):
        self.hold_agy(model="gemini-pro-orchestrator-neon", effort="")
        row = ctx.agy_sessions()[0]
        self.assertEqual((row["model"], row["effort"]), ("gemini-pro-orchestrator-neon", ""))

    def test_waiting_permission_and_ask_question_states(self):
        self.hold_agy(waiting=["run_command"], waitingUses=["call_1"])
        row = ctx.agy_sessions()[0]
        self.assertEqual((row["status"], row["waitingFor"]), ("waiting", "dialog open"))
        self.assertEqual(row["permission"], {"tool": "Bash", "head": "", "use": "call_1"})

        self.hold_agy(waiting=["run_command"], waitingUses=[])
        row = ctx.agy_sessions()[0]
        self.assertEqual(row["permission"], {"tool": "Bash", "head": ""})

        ask = {
            "sessionId": HELD_SID, "toolUseId": "call_ask", "cwd": "/srv/lab",
            "at": "2026-10-10T12:02:00Z",
            "questions": [{"id": "q1", "text": "Which branch?", "header": "Git",
                           "multi": False, "options": [{"label": "main"}], "other": True}],
        }
        self.hold_agy(waiting=["AskUserQuestion"], waitingUses=["call_ask"], ask=ask)
        row = ctx.agy_sessions()[0]
        self.assertEqual((row["status"], row["waitingFor"]), ("waiting", "input needed"))
        self.assertEqual(row["ask"], {
            "header": "Git", "text": "Which branch?", "count": 1,
            "at": "2026-10-10T12:02:00Z", "toolUseId": "call_ask",
        })
        self.assertNotIn("permission", row)

    def test_fresher_transcript_beats_older_holder_context(self):
        self.hold_agy(context={"tokens": 5000, "window": 1_048_576, "at": "2026-10-10T11:00:00Z"})
        row = ctx.agy_sessions()[0]
        self.assertEqual((row["tokens"], row["lastRequestAt"]), (30_486, "2026-10-10T12:00:05Z"))


class OutsideProcesses(AgyLiveBase):
    def test_external_agy_in_terminal_becomes_readonly_outside_row_and_opens_feed(self):
        custom = os.path.join(self.root, ".gemini-custom")
        tpath, lock = self.make_conv(custom, OUTSIDE_SID, cwd="/srv/external", lines=[
            {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
             "created_at": "2026-10-10T12:00:00Z", "content": "<USER_REQUEST>\nWorking\n</USER_REQUEST>"},
            {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T12:00:02Z", "model": "gemini-4-neon-medium",
             "input_tokens": 50_000, "cache_read_tokens": 2_429, "output_tokens": 0,
             "tool_calls": [{"name": "run_command", "args": {"CommandLine": "sleep 10"}}]},
        ])
        with open(lock, "w", encoding="utf-8") as f:
            f.write("")
        self.process(AGY_PID, "agy", ["agy", f"--gemini_dir={custom}"], files=[lock])

        rows = live.sessions()["sessions"]
        self.assertEqual(len(rows), 1)
        row = rows[0]
        self.assertEqual((row["agent"], row["outside"], row["sessionId"]), ("agy", True, OUTSIDE_SID))
        self.assertEqual(row["session"], f"agy-{OUTSIDE_SID[-8:]}")
        self.assertEqual((row["cwd"], row["profile"], row["agyHome"]), ("/srv/external", "gemini-custom", custom))
        self.assertEqual((row["model"], row["effort"], row["status"]), ("gemini-4-neon", "medium", "busy"))
        self.assertEqual((row["tokens"], row["limit"], row["pct"], row["limitKnown"]),
                         (52_429, 1_048_576, 5.0, True))
        # Even though custom home is not in AACP_AGY_HOMES, the feed locates it via the live process.
        self.assertEqual(chat.transcript_path(OUTSIDE_SID), tpath)

    def test_pid_inside_lock_file_works_when_fd_not_held_open(self):
        tpath, lock = self.make_conv(self.personal, PIDLOCK_SID, cwd="/srv/konsole")
        with open(lock, "w", encoding="utf-8") as f:
            json.dump({"pid": AGY_PID}, f)
        self.process(AGY_PID, "agy", ["agy"], files=[])

        rows = live.sessions()["sessions"]
        self.assertEqual([(r["sessionId"], r["outside"], r["status"]) for r in rows],
                         [(PIDLOCK_SID, True, "idle")])

    def test_held_agy_process_is_not_duplicated_as_outside(self):
        _, lock = self.make_conv(self.personal, HELD_SID, cwd="/srv/lab")
        _, sub_lock = self.make_conv(self.personal, OUTSIDE_SID, cwd="/srv/lab")
        with open(lock, "w", encoding="utf-8") as f:
            f.write(str(HELD_PID))
        with open(sub_lock, "w", encoding="utf-8") as f:
            f.write(str(HELD_PID))
        self.process(HELD_PID, "agy", ["agy", "acp", "--gemini-dir", self.personal], files=[lock, sub_lock])
        # Another process naming the already-held sessionId is also skipped by sessionId.
        self.process(OTHER_PID, "agy", ["agy", "--gemini-dir", self.personal], files=[lock])
        self.hold_agy(sid=HELD_SID, pid=HELD_PID, home=self.personal)

        rows = live.sessions()["sessions"]
        self.assertEqual(len(rows), 1)
        self.assertNotIn("outside", rows[0])
        self.assertEqual(rows[0]["transport"], "stream")

    def test_outside_agy_under_live_claude_session_carries_parent(self):
        self.process(CLAUDE_PID, "claude", ["claude"])
        with open(os.path.join(self.lives, f"{CLAUDE_PID}.json"), "w", encoding="utf-8") as f:
            json.dump({"pid": CLAUDE_PID, "sessionId": CLAUDE_SID, "cwd": "/srv/lab",
                       "name": "lead", "procStart": str(TICKS)}, f)
        self.process(SHELL_PID, "bash", ["bash"], ppid=CLAUDE_PID)
        _, lock = self.make_conv(self.personal, OUTSIDE_SID, cwd="/srv/lab")
        with open(lock, "w", encoding="utf-8") as f:
            f.write("")
        self.process(AGY_PID, "agy", ["agy"], ppid=SHELL_PID, files=[lock])

        rows = {r["sessionId"]: r for r in live.sessions()["sessions"]}
        self.assertEqual(rows[OUTSIDE_SID]["parent"], {"session": "lead", "sessionId": CLAUDE_SID})

    def test_open_conversation_db_detects_external_acp_without_presence_lock(self):
        self.make_conv(self.personal, OUTSIDE_SID, cwd="/srv/ide")
        db_path = os.path.join(self.personal, "antigravity-cli", "conversations", f"{OUTSIDE_SID}.db")
        self.process(AGY_PID, "agy", ["agy", "acp", "--gemini-dir", self.personal], files=[db_path])
        # A helper subcommand touching the same database is skipped.
        self.process(OTHER_PID, "agy", ["agy", "--gemini_dir", self.personal, "conversations", "list"],
                     files=[db_path])

        found = ctx.agy_processes()
        self.assertEqual([(p["pid"], p["sessionId"], p["cwd"]) for p in found],
                         [(AGY_PID, OUTSIDE_SID, "/srv/ide")])

    def test_one_shot_run_of_the_panel_is_no_session(self):
        for pid, sid, home in ((OTHER_PID, HELD_SID, os.path.join(self.root, "aacp-summary-agy-17", "home")),
                               (AGY_PID, OUTSIDE_SID, self.personal)):
            self.make_conv(home, sid, cwd="/srv/ide")
            db_path = os.path.join(home, "antigravity-cli", "conversations", f"{sid}.db")
            self.process(pid, "agy", ["agy", "acp", f"--gemini_dir={home}"], files=[db_path])

        self.assertEqual([r["sessionId"] for r in live.sessions()["sessions"]], [OUTSIDE_SID])

    def test_helper_command_without_lock_and_unserved_host_produce_no_outside_rows(self):
        self.process(OTHER_PID, "agy", ["agy", "usage", "--json"], files=[])
        self.assertEqual(ctx.agy_processes(), [])

        _, lock = self.make_conv(self.personal, OUTSIDE_SID, cwd="/srv/lab")
        with open(lock, "w", encoding="utf-8") as f:
            f.write("")
        self.process(AGY_PID, "agy", ["agy"], files=[lock])
        put_env(self, contours.AGENTS_ENV, "claude")
        self.assertEqual(ctx.agy_processes(), [])


class TmuxPanelSessions(AgyLiveBase):
    TMUX_PID = 5100600
    FOREIGN_TMUX_PID = 5100601
    TMUX_AGY_PID = 5100610
    CHILD_SH_PID = 5100611
    CHILD_AGY_PID = 5100612
    TMUX_SID = "99999999-9999-4999-8999-999999999999"

    def test_panel_tmux_agy_builds_transport_tmux_row_and_is_not_outside(self):
        self.process(self.TMUX_PID, "tmux: server", ["tmux", "new-session", "-d"])
        tpath, lock = self.make_conv(self.work, self.TMUX_SID, cwd="/srv/proj", lines=[
            {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
             "created_at": "2026-10-10T12:00:00Z", "content": "<USER_REQUEST>\nPick one\n</USER_REQUEST>"},
            {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T12:00:04Z", "model": "gemini-4-neon-low",
             "input_tokens": 10_000, "cache_read_tokens": 5_000, "output_tokens": 120,
             "tool_calls": [{"name": "ask_question", "args": {"questions": [
                 {"question": "Pick a color", "options": ["Red", "Blue"], "is_multi_select": False},
             ]}}]},
        ])
        with open(lock, "w", encoding="utf-8") as f:
            f.write("")
        self.process(
            self.TMUX_AGY_PID, "agy",
            ["agy", f"--gemini_dir={self.work}", "--model", "gemini-4-neon", "--effort", "low",
             "--mode", "accept-edits", "--remote-control"],
            env={"AACP_SESSION": "gem-tmux", "AACP_CONTOUR": "work", "AACP_PARENT": "lead"},
            ppid=self.TMUX_PID, files=[lock], cwd="/srv/proj",
        )
        os.makedirs(roles.roles_dir(), exist_ok=True)
        with open(os.path.join(roles.roles_dir(), roles.file_name(self.work, "/srv/proj", "gem-tmux")),
                  "w", encoding="utf-8") as f:
            json.dump({"configDir": self.work, "repo": "/srv/proj", "name": "gem-tmux", "role": "terminal helper"}, f)

        rows = live.sessions()["sessions"]
        self.assertEqual(len(rows), 1, "panel tmux agy must not be duplicated as outside")
        row = rows[0]
        self.assertEqual((row["agent"], row["transport"], row["session"], row["sessionId"]),
                         ("agy", "tmux", "gem-tmux", self.TMUX_SID))
        self.assertNotIn("outside", row)
        self.assertEqual((row["profile"], row["agyHome"], row["cwd"]), ("work", self.work, "/srv/proj"))
        self.assertEqual((row["model"], row["effort"]), ("gemini-4-neon", "low"))
        self.assertNotIn("mode", row)
        self.assertTrue(row["remoteControl"])
        self.assertEqual(row["parent"], {"session": "lead"})
        self.assertEqual(row["role"], "terminal helper")
        self.assertEqual((row["status"], row["waitingFor"]), ("waiting", "input needed"))
        self.assertEqual(row["ask"]["text"], "Pick a color")
        self.assertEqual(row["ask"]["toolUseId"], "agy-ask-1")
        # Transcript lookup finds tmux agy transcript even if outside AACP_AGY_HOMES.
        self.assertEqual(ctx.live_agy_transcript(self.TMUX_SID), tpath)

        # Pending ask clears once a matching GENERIC result lands.
        with open(tpath, "a", encoding="utf-8") as f:
            f.write(json.dumps({
                "step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE",
                "created_at": "2026-10-10T12:00:10Z", "content": "A1: Blue",
            }) + "\n")
        self.assertIsNone(agy.pending_ask(tpath))

    def test_fresh_panel_tmux_agy_before_first_turn_still_appears(self):
        self.process(self.TMUX_PID, "tmux: server", ["tmux", "new-session", "-d"])
        proj = os.path.join(self.root, "proj")
        os.makedirs(proj)
        self.process(
            self.TMUX_AGY_PID, "agy",
            ["agy", f"--gemini_dir={self.personal}", "--model", "gemini-4-neon", "--effort", "high", "--mode", "plan"],
            env={"AACP_SESSION": "gem-fresh", "AACP_CONTOUR": "personal"},
            ppid=self.TMUX_PID, files=[], cwd=proj,
        )
        rows = live.sessions()["sessions"]
        self.assertEqual(len(rows), 1)
        row = rows[0]
        self.assertEqual((row["agent"], row["transport"], row["session"], row["sessionId"]),
                         ("agy", "tmux", "gem-fresh", ""))
        self.assertEqual((row["model"], row["effort"], row["status"]),
                         ("gemini-4-neon", "high", "idle"))
        self.assertNotIn("mode", row)
        self.assertTrue(row["noRequests"])

    def test_nested_child_foreign_tmux_and_unmarked_agy_stay_outside(self):
        self.process(self.TMUX_PID, "tmux: server", ["tmux", "new-session", "-d"])
        self.process(self.FOREIGN_TMUX_PID, "tmux: server", ["tmux", "-L", "other-sock", "new-session", "-d"])

        # 1. Nested agy inside a shell inheriting AACP_SESSION must stay outside.
        _, lock1 = self.make_conv(self.personal, OUTSIDE_SID, cwd="/srv/a")
        with open(lock1, "w", encoding="utf-8") as f:
            f.write("")
        self.process(self.CHILD_SH_PID, "bash", ["bash"], ppid=self.TMUX_PID)
        self.process(self.CHILD_AGY_PID, "agy", ["agy", f"--gemini_dir={self.personal}"],
                     env={"AACP_SESSION": "gem-tmux"}, ppid=self.CHILD_SH_PID, files=[lock1], cwd="/srv/a")

        # 2. agy on a foreign tmux socket even with AACP_SESSION must stay outside.
        _, lock2 = self.make_conv(self.personal, PIDLOCK_SID, cwd="/srv/b")
        with open(lock2, "w", encoding="utf-8") as f:
            f.write("")
        self.process(self.TMUX_AGY_PID, "agy", ["agy", f"--gemini_dir={self.personal}"],
                     env={"AACP_SESSION": "gem-foreign"}, ppid=self.FOREIGN_TMUX_PID, files=[lock2], cwd="/srv/b")

        # 3. Hand-started agy in user's tmux without AACP_SESSION must stay outside.
        _, lock3 = self.make_conv(self.personal, self.TMUX_SID, cwd="/srv/c")
        with open(lock3, "w", encoding="utf-8") as f:
            f.write("")
        self.process(AGY_PID, "agy", ["agy", f"--gemini_dir={self.personal}"],
                     env={}, ppid=self.TMUX_PID, files=[lock3], cwd="/srv/c")

        self.assertEqual(ctx.agy_tmux_processes(), [])
        rows = live.sessions()["sessions"]
        self.assertEqual({r["sessionId"]: r.get("outside") for r in rows},
                         {OUTSIDE_SID: True, PIDLOCK_SID: True, self.TMUX_SID: True})


class TranscriptCache(AgyLiveBase):
    def test_unchanged_transcript_hits_cache_and_resolves_fresh_limits(self):
        import builtins
        from unittest.mock import patch
        import models

        lines = [
            {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
             "created_at": "2026-10-10T12:00:00Z", "content": "<USER_REQUEST>\nhi\n</USER_REQUEST>"},
            {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
             "created_at": "2026-10-10T12:00:05Z", "model": "gemini-4-neon-low",
             "input_tokens": 20_000, "cache_read_tokens": 10_000, "output_tokens": 486, "content": "ok"},
        ]
        # Pad past 1 MiB without another USER_INPUT so context() expands to the whole file on first read.
        filler = {"step_index": 2, "source": "MODEL", "type": "GENERIC", "status": "DONE",
                  "created_at": "2026-10-10T12:01:00Z", "content": "log " * 300}
        lines.extend([filler] * 1000)
        tpath, _ = self.make_conv(self.personal, OUTSIDE_SID, lines=lines)

        agy.begin_pass()
        first = agy.context(tpath)
        ask_first = agy.pending_ask(tpath)
        opens = []
        real_open = builtins.open

        def spy(file, *args, **kwargs):
            if os.fspath(file) == tpath:
                opens.append(file)
            return real_open(file, *args, **kwargs)

        with patch.object(builtins, "open", spy):
            self.assertEqual(agy.context(tpath), first)
            self.assertEqual(agy.pending_ask(tpath), ask_first)
        self.assertEqual(opens, [], "unchanged agy transcript must hit both caches")

        # Limit lookup must stay dynamic after a cache hit.
        with patch.object(models, "limit_for", return_value=(512_000, True)):
            refreshed = agy.context(tpath)
        self.assertEqual((refreshed["limit"], refreshed["limitKnown"]), (512_000, True))

        # Replacing the file invalidates cached facts.
        tmp = tpath + ".new"
        with open(tmp, "w", encoding="utf-8") as f:
            f.write(json.dumps({"step_index": 0, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
                                "created_at": "2026-10-10T12:05:00Z", "model": "gemini-4-neon-low",
                                "input_tokens": 99_000, "cache_read_tokens": 0, "output_tokens": 0,
                                "content": "new"}) + "\n")
        os.replace(tmp, tpath)
        self.assertEqual(agy.context(tpath)["tokens"], 99_000)

        agy.begin_pass()
        agy.sweep()
        self.assertNotIn(tpath, agy._context_cache)
        self.assertNotIn(tpath, agy._ask_cache)


if __name__ == "__main__":
    unittest.main()
