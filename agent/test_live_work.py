#!/usr/bin/env python3
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import notes  # noqa: E402
from collect import live  # noqa: E402


class WorkOfASession(unittest.TestCase):
    """The card of a session says what it is doing now.

    A shell that is over stays in the state so its output can still be read,
    and an agent that reported may never speak again; neither is work in
    progress, and counting them told the person about work that was done.
    """


    def test_a_finished_command_is_not_counted(self):
        got = live.work_of({"tasks": [{"done": True}, {"done": True}, {}], "agents": []})
        self.assertEqual(got, {"tasks": 1, "agents": 0})

    def test_a_reported_agent_is_not_counted(self):
        got = live.work_of({"tasks": [], "agents": [{"status": "reported"}, {"status": "active"}]})
        self.assertEqual(got, {"tasks": 0, "agents": 1})

    def test_a_wake_up_is_a_task_that_says_so(self):
        got = live.work_of({"tasks": [{"kind": "wake"}, {"kind": "bash"}, {"kind": "wake", "done": True}],
                            "agents": []})
        self.assertEqual(got, {"tasks": 2, "agents": 0, "wakes": 1},
                         "a restart waits for the background of a session, and a wake-up runs nothing")

    def test_a_job_of_the_cron_is_an_alarm_too(self):
        got = live.work_of({"tasks": [{"kind": "cron"}, {"kind": "wake"}, {"kind": "monitor"}],
                            "agents": []})
        self.assertEqual(got, {"tasks": 3, "agents": 0, "wakes": 2},
                         "a restart waited for a prompt on the cron that runs nothing until it fires")

    def test_a_running_workflow_is_work(self):
        got = live.work_of({"tasks": [], "agents": [],
                            "workflows": [{"status": "running"}, {"status": "completed"}]})
        self.assertEqual(got, {"tasks": 0, "agents": 0, "workflows": 1},
                         "a restart ended a workflow at work it did not see")

    def test_all_over_counts_nothing(self):
        got = live.work_of({"tasks": [{"done": True}], "agents": [{"status": "reported"}]})
        self.assertEqual(got, {"tasks": 0, "agents": 0})

    def test_work_names_collect_live_items_and_ignore_wakes_and_done_work(self):
        got = live.work_of(
            {
                "tasks": [
                    {"kind": "wake", "text": "sleep wake"},
                    {"kind": "cron", "text": "nightly cron"},
                    {"kind": "bash", "text": "npm run dev", "done": True},
                    {"kind": "bash", "text": "make check"},
                    {"kind": "monitor", "text": "CI watcher"},
                ],
                "agents": [
                    {"name": "done-agent", "status": "reported"},
                    {"name": "Researcher", "status": "active"},
                ],
                "workflows": [
                    {"name": "old-flow", "status": "completed"},
                    {"name": "audit-flow", "status": "running"},
                ],
            },
            {"observers": 1, "alarms": 1, "observerNames": ["deploy-log"]},
        )
        self.assertEqual(
            got.get("names"),
            ["make check", "CI watcher", "Researcher", "audit-flow", "deploy-log"],
        )


class CallOfASession(unittest.TestCase):
    """A call waits on the board for the panel, which takes it from the chat socket.

    The sessions pass keeps the board to the sessions that live; the card of a
    session does not carry the call, since the snapshot is read on a tick and a
    call is for now.
    """

    SESSION = "abcd1234-0000-4000-8000-000000000000"
    GONE = "abcd1234-0000-4000-8000-00000000dead"

    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)

        board = notes.Board(os.path.join(self.dir.name, "notes.json"))
        self.addCleanup(setattr, notes, "BOARD", notes.BOARD)
        notes.BOARD = board
        self.board = board

        rows = {"sessions": [{"session": "aacpanel", "sessionId": self.SESSION, "cwd": "/srv/proj/lab"}]}
        for name, value in (("sessions", lambda: rows), ("session_profiles", dict),
                            ("session_births", dict), ("live_session_waits", dict),
                            ("live_session_status", dict), ("live_session_status_at", dict)):
            holder = live.ctx if name == "sessions" else live
            self.addCleanup(setattr, holder, name, getattr(holder, name))
            setattr(holder, name, value)

    def only(self):
        return live.sessions()["sessions"][0]

    def put(self, session):
        ok, why = self.board.put(notes.clean({"sessionId": session, "text": "need you"}))
        self.assertTrue(ok, why)

    def test_the_call_of_a_live_session_stands_for_the_panel(self):
        self.put(self.SESSION)
        card = self.only()
        self.assertIsNotNone(self.board.of(self.SESSION),
                             "the sessions pass swept the call of a live session before the panel took it")
        self.assertNotIn("note", card, "the card carries a copy of the call that nobody reads")

    def test_the_call_of_a_session_gone_is_swept(self):
        self.put(self.GONE)
        self.only()
        self.assertIsNone(self.board.of(self.GONE),
                          "the call of a session that is gone stands on the board, and the panel pushes it")


class TheRepositoryOfALiveSession(unittest.TestCase):
    """A live session names the repository of the worktree it runs in.

    The walk of the projects stops at the first directory that looks like a
    project, so a folder of worktrees kept beside the repositories is not
    walked, and the service, which does not see the disk, would place a
    session there outside the map.
    """

    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)
        self.addCleanup(setattr, notes, "BOARD", notes.BOARD)
        notes.BOARD = notes.Board(os.path.join(self.dir.name, "notes.json"))

    def mk(self, *parts):
        path = os.path.join(self.dir.name, *parts)
        os.makedirs(path, exist_ok=True)
        return path

    def worktree(self, repo, name):
        admin = self.mk(repo, ".git", "worktrees", name)
        with open(os.path.join(admin, "commondir"), "w", encoding="utf-8") as f:
            f.write("../..\n")
        tree = self.mk("Acme", "worktrees", name)
        with open(os.path.join(tree, ".git"), "w", encoding="utf-8") as f:
            f.write(f"gitdir: {admin}\n")
        return tree

    def rows(self, cwds):
        rows = {"sessions": [{"session": f"s{i}", "sessionId": f"abcd1234-0000-4000-8000-00000000000{i}", "cwd": cwd}
                             for i, cwd in enumerate(cwds)]}
        for name, value in (("sessions", lambda: rows), ("session_profiles", dict),
                            ("session_births", dict), ("live_session_waits", dict),
                            ("live_session_status", dict), ("live_session_status_at", dict)):
            holder = live.ctx if name == "sessions" else live
            self.addCleanup(setattr, holder, name, getattr(holder, name))
            setattr(holder, name, value)
        return {s["cwd"]: s for s in live.sessions()["sessions"]}

    def test_a_session_in_a_worktree_names_its_repository(self):
        repo = os.path.join(self.dir.name, "Acme", "shop")
        tree = self.worktree(os.path.join("Acme", "shop"), "shop-fix")
        deep = self.mk("Acme", "worktrees", "shop-fix", "web")
        plain = self.mk("Acme", "notes")
        self.mk("Acme", "shop", "web")

        got = self.rows([tree, deep, repo, plain])
        self.assertEqual(got[tree].get("checkout"), repo,
                         "a session in a worktree kept beside its repository lands outside the map")
        self.assertEqual(got[deep].get("checkout"), repo)
        self.assertNotIn("checkout", got[repo], "the repository itself is not a worktree of itself")
        self.assertNotIn("checkout", got[plain])

    def test_every_agent_session_carries_its_git_branch(self):
        repo = os.path.join(self.dir.name, "Acme", "shop")
        self.mk("Acme", "shop", ".git")
        with open(os.path.join(repo, ".git", "HEAD"), "w", encoding="utf-8") as f:
            f.write("ref: refs/heads/main\n")
        wt_codex = self.worktree(os.path.join("Acme", "shop"), "codex-detached")
        with open(os.path.join(repo, ".git", "worktrees", "codex-detached", "HEAD"), "w", encoding="utf-8") as f:
            f.write("0bc0427c1234567890abcdef1234567890abcdef\n")
        wt_agy = self.worktree(os.path.join("Acme", "shop"), "shop-wt")
        with open(os.path.join(repo, ".git", "worktrees", "shop-wt", "HEAD"), "w", encoding="utf-8") as f:
            f.write("ref: refs/heads/feat/shop-wt\n")
        plain = self.mk("Acme", "notes")

        claude_rows = {"sessions": [
            {"session": "shop", "sessionId": "abcd1234-0000-4000-8000-000000000001", "cwd": repo},
            {"session": "notes", "sessionId": "abcd1234-0000-4000-8000-000000000002", "cwd": plain},
        ]}
        codex_rows = [{"session": "codex-1", "sessionId": "abcd1234-0000-4000-8000-000000000003",
                       "cwd": wt_codex, "agent": "codex"}]
        agy_rows = [{"session": "shop-wt", "sessionId": "abcd1234-0000-4000-8000-000000000004",
                     "cwd": wt_agy, "agent": "agy"}]
        for name, value in (("sessions", lambda: claude_rows),
                            ("codex_sessions", lambda held_by=None: list(codex_rows)),
                            ("agy_sessions", lambda held_by=None: list(agy_rows)),
                            ("session_profiles", dict), ("session_births", dict),
                            ("live_session_waits", dict), ("live_session_status", dict),
                            ("live_session_status_at", dict)):
            holder = live.ctx if name in ("sessions", "codex_sessions", "agy_sessions") else live
            self.addCleanup(setattr, holder, name, getattr(holder, name))
            setattr(holder, name, value)

        got = {s["session"]: s for s in live.sessions()["sessions"]}
        self.assertEqual(got["shop"].get("branch"), "main")
        self.assertNotIn("checkout", got["shop"])
        self.assertEqual(got["codex-1"].get("branch"), "0bc0427")
        self.assertEqual(got["codex-1"].get("checkout"), repo)
        self.assertEqual(got["shop-wt"].get("branch"), "feat/shop-wt")
        self.assertEqual(got["shop-wt"].get("checkout"), repo)
        self.assertNotIn("branch", got["notes"])


class TheMainSessionOfTheHost(unittest.TestCase):
    """One session of the home directory is the host's main one.

    The panel does not close the main session, and every session started in
    the home directory used to pass for it: a second one there could not be
    closed at all.
    """

    def homes(self, *names):
        return [{"session": n, "home": True} for n in names] + [{"session": "shop", "home": False}]

    def test_the_one_under_the_host_name_is_the_main_one(self):
        rows = self.homes("atlas", "Chibi")
        live.main_of_home(rows, "atlas")
        self.assertEqual([(r["session"], r["home"]) for r in rows],
                         [("atlas", True), ("Chibi", False), ("shop", False)])

    def test_a_lone_session_at_home_is_the_main_one_whatever_its_name(self):
        rows = self.homes("host")
        live.main_of_home(rows, "atlas")
        self.assertTrue(rows[0]["home"])

    def test_with_none_under_the_host_name_they_all_stay(self):
        rows = self.homes("one", "two")
        live.main_of_home(rows, "atlas")
        self.assertEqual([r["home"] for r in rows], [True, True, False])

    def test_the_rows_of_the_collector_carry_one_main_session(self):
        dir = test_barrier.tmp_dir()
        self.addCleanup(dir.cleanup)
        self.addCleanup(setattr, notes, "BOARD", notes.BOARD)
        notes.BOARD = notes.Board(os.path.join(dir.name, "notes.json"))
        slug = os.path.expanduser("~").replace("/", "-")
        home = os.path.expanduser("~")
        rows = {"sessions": [
            {"session": n, "sessionId": f"abcd1234-0000-4000-8000-00000000000{i}", "cwd": home,
             "transcript": f"/x/projects/{slug}/{i}.jsonl"} for i, n in enumerate(("atlas", "Chibi"))]}
        for name, value in (("sessions", lambda: rows), ("session_profiles", dict),
                            ("session_births", dict), ("live_session_waits", dict),
                            ("live_session_status", dict), ("live_session_status_at", dict)):
            holder = live.ctx if name == "sessions" else live
            self.addCleanup(setattr, holder, name, getattr(holder, name))
            setattr(holder, name, value)
        old = os.environ.get("AACP_HOME_SESSION")
        os.environ["AACP_HOME_SESSION"] = "atlas"
        self.addCleanup(lambda: os.environ.pop("AACP_HOME_SESSION") if old is None
                        else os.environ.__setitem__("AACP_HOME_SESSION", old))
        got = {s["session"]: s["home"] for s in live.sessions()["sessions"]}
        self.assertEqual(got, {"atlas": True, "Chibi": False},
                         "a second session of the home directory passes for the host's main one and cannot be closed")

    def test_the_name_is_matched_whatever_its_case(self):
        rows = self.homes("Atlas", "Chibi")
        live.main_of_home(rows, "atlas")
        self.assertEqual([r["home"] for r in rows[:2]], [True, False])

    def test_codex_and_agy_home_detection_excludes_helpers_and_breaks_ties(self):
        dir = test_barrier.tmp_dir()
        self.addCleanup(dir.cleanup)
        self.addCleanup(setattr, notes, "BOARD", notes.BOARD)
        notes.BOARD = notes.Board(os.path.join(dir.name, "notes.json"))
        home = os.path.expanduser("~")
        codex_rows = [
            {"session": "codex-1111aaaa", "title": "atlas", "sessionId": "cx-main", "agent": "codex", "cwd": home},
            {"session": "codex-2222bbbb", "sessionId": "cx-helper", "agent": "codex", "cwd": home},
            {"session": "codex-3333cccc", "sessionId": "cx-proj", "agent": "codex", "cwd": "/srv/proj"},
        ]
        agy_rows = [
            {"session": "gem-home", "sessionId": "ag-main", "agent": "agy", "cwd": home},
            {"session": "gem-helper", "sessionId": "ag-helper", "agent": "agy", "cwd": home, "openedKey": "process-99-1"},
        ]
        for mod, name, value in (
            (live.ctx, "sessions", lambda: {"sessions": []}),
            (live.ctx, "codex_sessions", lambda held_by=None: [dict(r) for r in codex_rows]),
            (live.ctx, "agy_sessions", lambda held_by=None: [dict(r) for r in agy_rows]),
            (live, "session_profiles", dict),
            (live, "session_births", dict),
            (live, "live_session_waits", dict),
            (live, "live_session_status", dict),
            (live, "live_session_status_at", dict),
            (live.opened, "helper_identities", lambda: ({"cx-helper", "process-99-1"}, set())),
        ):
            self.addCleanup(setattr, mod, name, getattr(mod, name))
            setattr(mod, name, value)
        old = os.environ.get("AACP_HOME_SESSION")
        os.environ["AACP_HOME_SESSION"] = "atlas"
        self.addCleanup(lambda: os.environ.pop("AACP_HOME_SESSION") if old is None
                        else os.environ.__setitem__("AACP_HOME_SESSION", old))
        got = {s["session"]: s.get("home") for s in live.sessions()["sessions"]}
        self.assertEqual(got, {
            "codex-1111aaaa": True,
            "codex-2222bbbb": None,
            "codex-3333cccc": None,
            "gem-home": False,
            "gem-helper": None,
        })

    def test_codex_row_infers_profile_from_codex_home(self):
        import ctx
        from unittest import mock
        with mock.patch.object(ctx.contours, "codex_contour", return_value="personal"), \
             mock.patch.object(ctx.codex, "rollout_path", return_value=""), \
             mock.patch.object(ctx, "_account", return_value=None):
            row = ctx.codex_row({"sessionId": "019a0000-0000-7000-8000-000000001234", "codexHome": "/home/u/.codex", "cwd": "/srv/p"})
        self.assertEqual(row["profile"], "personal")
        self.assertNotIn("configDir", row)


if __name__ == "__main__":
    unittest.main()
