#!/usr/bin/env python3
import json
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import notes  # noqa: E402
import roles  # noqa: E402
import sessionfile  # noqa: E402
from collect import live  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))
CASES = os.path.join(HERE, "testdata", "role-repos.json")

SESSION = "abcd1234-0000-4000-8000-000000000000"
BESIDE = "0123cdef-2222-4222-8222-222222222222"
CONFIG = "/srv/claude"


class Layout(unittest.TestCase):
    """The shared layout of checkouts, worktrees and plain directories, made afresh for every test."""

    def setUp(self):
        self.dir = test_barrier.tmp_dir()
        self.addCleanup(self.dir.cleanup)
        self.root = os.path.realpath(self.dir.name)
        with open(CASES, encoding="utf-8") as f:
            self.cases = json.load(f)
        for path in self.cases["dirs"]:
            os.makedirs(os.path.join(self.root, path), exist_ok=True)
        for path, body in self.cases["files"].items():
            with open(os.path.join(self.root, path), "w", encoding="utf-8") as f:
                f.write(body.replace("{root}", self.root))

    def at(self, path):
        return os.path.join(self.root, path)


class Repo(Layout):
    def test_the_repo_of_a_directory_is_the_one_the_executor_finds(self):
        self.assertTrue(self.cases["repos"], "the shared cases are empty: the test checks nothing")
        for path, want in self.cases["repos"]:
            self.assertEqual(roles.repo(self.at(path)), self.at(want), path)

    def test_a_directory_written_another_way_works_in_the_same_repo(self):
        self.assertEqual(roles.repo(self.at("lab") + "//./src/../"), self.at("lab/.git"))

    def test_a_path_that_is_not_one_has_no_repo(self):
        for path in (None, "", "srv/proj", 7):
            self.assertIsNone(roles.repo(path), repr(path))

    def test_the_role_of_a_checkout_and_of_its_worktree_lie_in_one_file(self):
        lab = roles.file_name(CONFIG, self.at("lab"), "lead")
        self.assertEqual(roles.file_name(CONFIG, self.at("worktrees/lab-fix"), "lead"), lab)
        self.assertEqual(lab, sessionfile.file_name(CONFIG, self.at("lab/.git"), "lead"))
        self.assertNotEqual(roles.file_name(CONFIG, self.at("shop"), "lead"), lab,
                            "two repositories keep the role of lead in one file")


class RoleOnTheCard(Layout):
    """The executor writes the role; the collector reads it into the row of the session."""

    def setUp(self):
        super().setUp()
        old = os.environ.get("XDG_STATE_HOME")
        os.environ["XDG_STATE_HOME"] = self.at("state")
        self.addCleanup(lambda: os.environ.pop("XDG_STATE_HOME", None) if old is None
                        else os.environ.__setitem__("XDG_STATE_HOME", old))
        board = notes.Board(self.at("notes.json"))
        self.addCleanup(setattr, notes, "BOARD", notes.BOARD)
        notes.BOARD = board
        self.rows = {"sessions": [{"session": "lead", "sessionId": SESSION, "cwd": self.at("lab")}]}
        self.places = {SESSION: (CONFIG, self.at("lab"), "lead")}
        for name, value in (("sessions", lambda: self.rows), ("session_profiles", dict),
                            ("session_births", dict), ("live_session_waits", dict),
                            ("live_session_status", dict), ("live_session_status_at", dict),
                            ("live_session_places", lambda: self.places)):
            holder = live.ctx if name == "sessions" else live
            self.addCleanup(setattr, holder, name, getattr(holder, name))
            setattr(holder, name, value)

    def put(self, text, cwd="lab", name="lead", **over):
        data = {"configDir": CONFIG, "repo": roles.repo(self.at(cwd)), "dir": self.at(cwd), "name": name,
                "role": text, "by": "person", "at": "2026-10-19T03:00:00Z", **over}
        os.makedirs(roles.roles_dir(), exist_ok=True)
        with open(os.path.join(roles.roles_dir(), roles.file_name(CONFIG, self.at(cwd), name)), "w",
                  encoding="utf-8") as f:
            json.dump(data, f)

    def rows_by_name(self):
        return {s["session"]: s.get("role") for s in live.sessions()["sessions"]}

    def test_a_session_with_a_role_carries_it(self):
        self.put("  the lead of the db split \n")
        self.assertEqual(live.sessions()["sessions"][0].get("role"), "the lead of the db split")

    def test_a_session_without_a_role_carries_none(self):
        self.assertNotIn("role", live.sessions()["sessions"][0], "an empty role on every card draws a line of nothing")
        self.put("   ")
        self.assertNotIn("role", live.sessions()["sessions"][0], "a blank role was carried")

    def only(self):
        """The row of the one session, read afresh: the snapshot adds to the rows it is handed."""
        self.rows = {"sessions": [{"session": "lead", "sessionId": SESSION, "cwd": self.at("lab")}]}
        return live.sessions()["sessions"][0]

    def test_a_session_in_a_worktree_carries_the_role_set_in_the_checkout(self):
        self.put("the lead of the db split")
        self.places = {SESSION: (CONFIG, self.at("worktrees/lab-fix/sub"), "lead")}
        self.assertEqual(live.sessions()["sessions"][0].get("role"), "the lead of the db split")

    def test_sessions_of_one_directory_carry_roles_of_their_own(self):
        self.put("the lead of the db split")
        self.put("watches the work queue", name="lead-watch")

        def both():
            self.rows = {"sessions": [{"session": "lead", "sessionId": SESSION, "cwd": self.at("lab")},
                                      {"session": "lead-watch", "sessionId": BESIDE, "cwd": self.at("lab")}]}
        both()
        self.places = {SESSION: (CONFIG, self.at("lab"), "lead"), BESIDE: (CONFIG, self.at("lab"), "lead-watch")}
        self.assertEqual(self.rows_by_name(), {"lead": "the lead of the db split", "lead-watch": "watches the work queue"})
        both()
        self.places = {SESSION: (CONFIG, self.at("shop"), "lead"), BESIDE: (CONFIG, self.at("lab"), "lead-review")}
        self.assertEqual(self.rows_by_name(), {"lead": None, "lead-watch": None},
                         "a session of another repository or under another name carried a role")

    def test_a_file_naming_another_session_is_not_its_role(self):
        self.put("the lead of the db split")
        self.assertEqual(self.only().get("role"), "the lead of the db split")
        for over in ({"configDir": "/srv/other"}, {"repo": "/srv/elsewhere"}, {"name": "lead-review"}):
            self.put("the lead of the db split", **over)
            self.assertNotIn("role", self.only(), over)


    def test_the_pin_follows_the_name_through_a_close_and_a_new_conversation(self):
        stamp = "2026-01-01T01:02:03.000000004Z"
        path = os.path.join(sessionfile.state_dir("pins"), roles.file_name(CONFIG, self.at("lab"), "lead"))
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            json.dump({"configDir": CONFIG, "repo": roles.repo(self.at("lab")), "name": "lead", "at": stamp}, f)
        self.assertEqual(self.only().get("pinnedAt"), stamp)
        self.rows = {"sessions": []}
        self.assertEqual(live.sessions()["sessions"], [])
        self.rows = {"sessions": [{"session": "lead", "sessionId": BESIDE, "cwd": self.at("worktrees/lab-fix")}]}
        self.places = {BESIDE: (CONFIG, self.at("worktrees/lab-fix"), "lead")}
        self.assertEqual(live.sessions()["sessions"][0].get("pinnedAt"), stamp)
        os.remove(path)
        self.rows = {"sessions": [{"session": "lead", "sessionId": BESIDE, "cwd": self.at("worktrees/lab-fix")}]}
        self.assertNotIn("pinnedAt", live.sessions()["sessions"][0])

    def test_a_pin_is_not_inherited_from_another_account_repository_or_name(self):
        import pins
        path = os.path.join(sessionfile.state_dir("pins"), roles.file_name(CONFIG, self.at("lab"), "lead"))
        os.makedirs(os.path.dirname(path), exist_ok=True)
        for over in ({"configDir": "/srv/other"}, {"repo": self.at("shop")}, {"name": "review"}):
            with open(path, "w", encoding="utf-8") as f:
                json.dump({"configDir": CONFIG, "repo": roles.repo(self.at("lab")), "name": "lead",
                           "at": "2026-01-01T01:02:03.000000004Z", **over}, f)
            self.assertIsNone(pins.of(CONFIG, self.at("lab"), "lead"))

    def test_the_accounts_of_a_contour_share_what_is_kept_of_a_session(self):
        """The executor keys the place of an account by the shared/ of its contour: a role, a checklist and
        a pin kept for a session on one account are those of the session on another account of the
        contour, and of none of another contour."""
        import checklists
        import pins
        base = "/srv/root/contours"
        one, two, other = (base + "/work/claude/accounts/one", base + "/work/claude/accounts/two",
                           base + "/acme/claude/accounts/one")
        kept = {"configDir": base + "/work/claude/shared", "repo": roles.repo(self.at("lab")), "dir": self.at("lab"),
                "name": "lead", "at": "2026-01-01T01:02:03.000000004Z"}
        for kind, extra in (("roles", {"role": "the lead of the db split", "by": "person"}),
                            ("checklists", {"items": [{"text": "ship", "status": "active"}]}), ("pins", {})):
            path = os.path.join(sessionfile.state_dir(kind), roles.file_name(one, self.at("lab"), "lead"))
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "w", encoding="utf-8") as f:
                json.dump({**kept, **extra}, f)

        self.places = {SESSION: (two, self.at("lab"), "lead")}
        row = self.only()
        self.assertEqual((row.get("role"), row.get("pinnedAt")), ("the lead of the db split", kept["at"]))
        self.assertEqual(checklists.of(two, self.at("lab"), "lead")["items"], [{"text": "ship", "status": "active"}])
        self.assertEqual(pins.of(one, self.at("lab"), "lead"), kept["at"])

        self.places = {SESSION: (other, self.at("lab"), "lead")}
        row = self.only()
        self.assertEqual((row.get("role"), row.get("pinnedAt")), (None, None))
        self.assertIsNone(checklists.of(other, self.at("lab"), "lead"))

    def test_a_session_at_the_old_place_of_a_moved_home_carries_what_its_contour_keeps(self):
        """The move of a home names what was kept of its sessions by shared/ of the contour, and its old place
        is a link to the home of the first account: a session a wrapper starts there carries the role, the
        checklist and the pin the sessions of the account carry."""
        import checklists
        import pins
        agent_dir = self.at("panel/contours/Office/claude")
        home = os.path.join(agent_dir, "accounts", "office")
        os.makedirs(home)
        os.makedirs(os.path.join(agent_dir, "shared"))
        old = self.at(".claude-office")
        os.symlink(home, old)
        kept = {"configDir": os.path.join(agent_dir, "shared"), "repo": roles.repo(self.at("lab")),
                "dir": self.at("lab"), "name": "lead", "at": "2026-01-01T01:02:03.000000004Z"}
        for kind, extra in (("roles", {"role": "the lead of the db split", "by": "person"}),
                            ("checklists", {"items": [{"text": "ship", "status": "active"}]}), ("pins", {})):
            path = os.path.join(sessionfile.state_dir(kind), roles.file_name(home, self.at("lab"), "lead"))
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "w", encoding="utf-8") as f:
                json.dump({**kept, **extra}, f)

        self.places = {SESSION: (old, self.at("lab"), "lead")}
        row = self.only()
        self.assertEqual((row.get("role"), row.get("pinnedAt")), ("the lead of the db split", kept["at"]))
        self.assertEqual(checklists.of(old, self.at("lab"), "lead")["items"], [{"text": "ship", "status": "active"}])
        self.assertEqual(pins.of(old, self.at("lab"), "lead"), kept["at"])


class Places(unittest.TestCase):
    def test_a_place_is_keyed_as_the_executor_keys_it(self):
        with open(os.path.join(HERE, "..", "internal", "mcp", "testdata", "places.json"), encoding="utf-8") as f:
            cases = json.load(f)
        self.assertTrue(cases, "the shared cases are empty: the test checks nothing")
        for case in cases:
            self.assertEqual(sessionfile.config_key(case["configDir"]), case["key"], case["name"])
            self.assertEqual(sessionfile.file_name(case["configDir"], "/srv/proj/lab", "lead"), case["file"],
                             case["name"])

    def test_the_old_place_of_a_moved_home_is_keyed_by_its_contour(self):
        tmp = test_barrier.tmp_dir()
        self.addCleanup(tmp.cleanup)
        base = os.path.realpath(tmp.name)
        agent = os.path.join(base, "root", "contours", "Office", "claude")
        home = os.path.join(agent, "accounts", "office")
        elsewhere = os.path.join(base, "elsewhere")
        for d in (home, elsewhere, os.path.join(agent, "shared")):
            os.makedirs(d)
        old, near, other = (os.path.join(base, n) for n in (".claude-office", ".claude-near", ".claude-other"))
        os.symlink(home, old)
        os.symlink("root/contours/Office/claude/accounts/office", near)
        os.symlink(elsewhere, other)
        shared = os.path.join(agent, "shared")
        for config, want in ((old, shared), (old + "/", shared), (near, shared), (home, shared),
                             (other, other), (elsewhere, elsewhere)):
            self.assertEqual(sessionfile.config_key(config), want, config)
        self.assertEqual(sessionfile.file_name(old, "/srv/proj/lab", "lead"),
                         sessionfile.file_name(home, "/srv/proj/lab", "lead"))


if __name__ == "__main__":
    unittest.main()
