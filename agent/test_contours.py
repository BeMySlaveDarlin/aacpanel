import importlib
import json
import os
import shutil
import sys
import time
import unittest
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import agent  # noqa: E402
import archive  # noqa: E402
import chat  # noqa: E402
import codex_archive  # noqa: E402
import contours  # noqa: E402
import held  # noqa: E402
import sesstate  # noqa: E402
import usage_link  # noqa: E402

UUID_A = "11111111-1111-1111-1111-111111111111"
UUID_B = "22222222-2222-2222-2222-222222222222"


class Contours(unittest.TestCase):
    def setUp(self):
        self.root = test_barrier.tmp_path(prefix="contours-")
        self.addCleanup(shutil.rmtree, self.root, True)
        self.home = os.path.join(self.root, ".claude")
        for name in ("sessions", "projects", "teams"):
            os.makedirs(os.path.join(self.home, name))
        self.reg = os.path.join(self.root, "registry.conf")

        for mod, name in ((contours, "HOME"), (contours, "REGISTRY"),
                          (agent, "CLAUDE_SESSIONS"), (agent, "LIMITS_PATH"),
                          (chat, "PROJECTS_DIR"), (archive, "PROJECTS"),
                          (archive, "LIVE"), (sesstate, "TEAMS_DIR")):
            self.addCleanup(setattr, mod, name, getattr(mod, name))
        contours.HOME = self.home
        contours.REGISTRY = self.reg
        for mod, name in ((agent, "CLAUDE_SESSIONS"), (agent, "LIMITS_PATH"),
                          (chat, "PROJECTS_DIR"), (archive, "PROJECTS"),
                          (archive, "LIVE"), (sesstate, "TEAMS_DIR")):
            setattr(mod, name, None)

    def contour(self, name="work"):
        d = os.path.join(self.root, name)
        for part in ("sessions", "projects", "teams"):
            os.makedirs(os.path.join(d, part))
        with open(self.reg, "w", encoding="utf-8") as f:
            f.write("# profile | prefix | config | token\n"
                    "%s | /srv/proj/Labs/ | %s | ~/.vault/%s.age\n"
                    "personal | * | %s | -\n" % (name, d, name, self.home))
        return d

    def test_directories_from_the_environment_come_first(self):
        work = self.contour("work")
        acme = os.path.join(self.root, "acme")
        os.makedirs(os.path.join(acme, "sessions"))
        os.environ["AACP_CLAUDE_HOME"] = os.pathsep.join([self.home, acme])
        self.addCleanup(os.environ.pop, "AACP_CLAUDE_HOME", None)

        self.assertEqual(contours.config_dirs(), [self.home, acme, work])

    def test_without_the_environment_the_registry_remains(self):
        os.environ.pop("AACP_CLAUDE_HOME", None)
        work = self.contour("work")
        self.assertEqual(contours.config_dirs(), [self.home, work])

    def test_a_contour_name_from_the_environment_is_derived_from_its_path(self):
        acme = os.path.join(self.root, "acme")
        os.makedirs(acme)
        os.environ["AACP_CLAUDE_HOME"] = os.pathsep.join([self.home, acme])
        self.addCleanup(os.environ.pop, "AACP_CLAUDE_HOME", None)

        self.assertEqual(contours.profiles(),
                         [("personal", self.home), ("acme", acme)])

    def test_without_a_registry_only_the_personal_contour_remains(self):
        self.assertEqual(contours.config_dirs(), [self.home])
        self.assertEqual(agent.sessions_dirs(),
                         [os.path.join(self.home, "sessions")])

    def test_the_registry_is_read_only_from_the_environment(self):
        env = dict(os.environ)
        self.addCleanup(lambda: (os.environ.clear(), os.environ.update(env),
                                 importlib.reload(contours)))
        os.environ.pop("AACP_CLAUDE_REGISTRY", None)
        self.assertEqual(importlib.reload(contours).REGISTRY, "",
                         "the registry path did not come from the environment")

        os.environ["AACP_CLAUDE_REGISTRY"] = self.reg
        self.assertEqual(importlib.reload(contours).REGISTRY, self.reg)

    def test_without_a_registry_path_only_the_environment_remains(self):
        self.contour()
        contours.REGISTRY = ""

        self.assertEqual(contours.config_dirs(), [self.home])
        self.assertEqual(contours.prefixes(), [])

    def test_a_contour_is_seen_without_restarting_the_service(self):
        before = agent.sessions_dirs()
        work = self.contour()
        self.assertEqual(before, [os.path.join(self.home, "sessions")])
        self.assertEqual(agent.sessions_dirs(),
                         [os.path.join(self.home, "sessions"),
                          os.path.join(work, "sessions")])

    def test_a_contour_without_its_directory_is_skipped(self):
        with open(self.reg, "w", encoding="utf-8") as f:
            f.write("acme | /srv/proj/Acme/ | %s | -\n"
                    % os.path.join(self.root, "no-such-dir"))
        self.assertEqual(contours.config_dirs(), [self.home])

    def test_comments_and_scraps_in_the_registry_do_not_break_the_parse(self):
        work = self.contour()
        with open(self.reg, "a", encoding="utf-8") as f:
            f.write("\n# tail\ngarbage with no fields\n")
        self.assertIn(work, contours.config_dirs())

    def test_a_substituted_directory_overrides_the_registry(self):
        self.contour()
        agent.CLAUDE_SESSIONS = os.path.join(self.root, "substituted")
        self.assertEqual(agent.sessions_dirs(),
                         [os.path.join(self.root, "substituted")])

    def test_the_personal_contour_comes_first(self):
        work = self.contour()
        self.assertEqual(agent.limits_paths(),
                         [os.path.join(self.home, "rate-limits.json"),
                          os.path.join(work, "rate-limits.json")])

    def registry(self, *rows):
        with open(self.reg, "w", encoding="utf-8") as f:
            f.write("# profile | prefix | config | token\n")
            for name, conf, token in rows:
                f.write("%s | /srv/proj/%s/ | %s | %s\n" % (name, name, conf, token))
            f.write("personal | * | %s | -\n" % self.home)

    def test_the_personal_profile_uses_the_built_in_authorization(self):
        self.registry()
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["personal"]["auth"], "builtin")

    def test_a_profile_with_its_own_token(self):
        work = self.contour()
        token = os.path.join(self.root, "work.age")
        open(token, "w").close()
        self.registry(("work", work, token))
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"]["auth"], "token")

    def test_a_token_that_is_declared_but_missing_is_trouble(self):
        work = self.contour()
        self.registry(("work", work, os.path.join(self.root, "no-such.age")))
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"]["auth"], "missing")

    def test_the_registry_says_which_accounts_it_routes_and_by_what(self):
        work = self.contour()
        acme = os.path.join(self.root, "acme")
        os.makedirs(os.path.join(acme, "sessions"))
        os.environ["AACP_CLAUDE_HOME"] = os.pathsep.join([self.home, acme])
        self.addCleanup(os.environ.pop, "AACP_CLAUDE_HOME", None)
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual((by["work"].get("routed"), by["work"].get("prefix")), (True, "/srv/proj/Labs/"))
        self.assertEqual((by["personal"].get("routed"), by["personal"].get("prefix")), (True, "*"))
        self.assertNotIn("routed", by["acme"], "a directory from the environment alone is not the router's")
        self.assertNotIn("prefix", by["acme"])
        self.assertEqual(by["work"]["configDir"], work)

    def test_without_a_registry_only_the_personal_one_is_described(self):
        self.assertEqual([(p["name"], p["configDir"], p["auth"]) for p in contours.described()],
                         [("personal", self.home, "builtin")])

    def test_a_profile_without_its_directory_is_not_described(self):
        self.registry(("acme", os.path.join(self.root, "no-such-directory"), "-"))
        self.assertEqual([p["name"] for p in contours.described()], ["personal"])

    def settings(self, config_dir, hooks):
        with open(os.path.join(config_dir, "settings.json"), "w", encoding="utf-8") as f:
            json.dump({"hooks": hooks}, f)

    def test_the_personal_contour_is_not_compared_with_itself(self):
        work = self.contour()
        self.settings(self.home, {"PreToolUse": "x"})
        self.settings(work, {"PreToolUse": "x"})
        self.registry(("work", work, "-"))
        by = {p["name"]: p for p in contours.described()}
        self.assertNotIn("hooks", by["personal"])

    def test_identical_hooks_are_same(self):
        work = self.contour()
        hooks = {"PreToolUse": [{"matcher": "AskUserQuestion", "hooks": [
            {"type": "command", "command": "python3 agent/ask-hook.py"}]}]}
        self.settings(self.home, hooks)
        self.settings(work, dict(hooks))
        self.registry(("work", work, "-"))
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"]["hooks"], "same")

    def test_hooks_that_differ_are_diverged(self):
        work = self.contour()
        self.settings(self.home, {"PreToolUse": [{"matcher": "AskUserQuestion", "hooks": [
            {"type": "command", "command": "python3 agent/ask-hook.py"}]}]})
        self.settings(work, {"PreToolUse": [{"matcher": "AskUserQuestion", "hooks": [
            {"type": "command", "command": "python3 agent/ask-hook-old.py"}]}]})
        self.registry(("work", work, "-"))
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"]["hooks"], "diverged")

    def test_a_profile_without_settings_json_is_unknown(self):
        work = self.contour()
        self.settings(self.home, {"PreToolUse": "x"})
        self.registry(("work", work, "-"))
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"]["hooks"], "unknown")

    def test_the_account_says_three_keys_and_never_its_environment(self):
        work = self.contour()
        with open(os.path.join(work, "settings.json"), "w", encoding="utf-8") as f:
            json.dump({"model": "opus[1m]", "effortLevel": "xhigh", "permissions": {"defaultMode": "auto"},
                       "env": {"CLAUDE_CODE_OAUTH_TOKEN": "secret"}, "theme": "dark"}, f)
        self.registry(("work", work, "-"))
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"]["account"], {"model": "opus[1m]", "effort": "xhigh", "permissionMode": "auto"})
        self.assertNotIn("secret", json.dumps(contours.described()))

    def test_a_broken_settings_json_of_a_profile_is_unknown(self):
        work = self.contour()
        self.settings(self.home, {"PreToolUse": "x"})
        with open(os.path.join(work, "settings.json"), "w", encoding="utf-8") as f:
            f.write("{not json")
        self.registry(("work", work, "-"))
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"]["hooks"], "unknown")

    def test_without_settings_json_the_personal_one_is_unknown_too(self):
        work = self.contour()
        self.settings(work, {"PreToolUse": "x"})
        self.registry(("work", work, "-"))
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"]["hooks"], "unknown")

    def codex_homes(self, *dirs):
        old = os.environ.get(contours.CODEX_ENV)
        self.addCleanup(lambda: os.environ.pop(contours.CODEX_ENV, None) if old is None
                        else os.environ.__setitem__(contours.CODEX_ENV, old))
        os.environ[contours.CODEX_ENV] = os.pathsep.join(dirs)

    def test_a_contour_carries_the_codex_home_named_after_it(self):
        work = self.contour()
        self.registry(("work", work, "-"))
        home = os.path.join(self.root, ".codex-profiles", "work")
        os.makedirs(home)
        self.codex_homes(os.path.join(self.root, ".codex"), home)
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"].get("codexHome"), home)
        self.assertNotIn("codexHome", by["personal"],
                         "the personal home is named but not on the disk: New would offer codex with no daemon to run it")

    def test_a_contour_no_codex_home_is_named_after_carries_none(self):
        work = self.contour()
        self.registry(("work", work, "-"))
        other = os.path.join(self.root, ".codex-profiles", "acme")
        os.makedirs(other)
        self.codex_homes(other)
        by = {p["name"]: p for p in contours.described()}
        self.assertNotIn("codexHome", by["work"])
        self.assertNotIn("codexHome", by["personal"])

    def account(self):
        """Returns the config directory of an account no registry names, ~/.claude-work, in AACP_CLAUDE_HOME."""
        work = os.path.join(self.root, ".claude-work")
        os.makedirs(work)
        os.environ["AACP_CLAUDE_HOME"] = os.pathsep.join([self.home, work])
        self.addCleanup(os.environ.pop, "AACP_CLAUDE_HOME", None)
        return work

    def codex_home(self, *parts):
        d = os.path.join(self.root, *parts)
        os.makedirs(d)
        return d

    def test_a_codex_home_pairs_by_the_accounts_name_or_the_maps(self):
        self.account()
        personal = self.codex_home(".codex")
        for name in ("claude-work", "work"):
            with self.subTest(home=name):
                home = self.codex_home(".codex-profiles", name)
                self.codex_homes(personal, home)
                self.assertEqual(contours.codex_homes(), [("personal", personal), ("claude-work", home)])
                by = {p["name"]: p for p in contours.described()}
                self.assertEqual(by["claude-work"].get("codexHome"), home,
                                 "New of the contour does not offer codex in its home")
                self.assertEqual(contours.codex_contour(home), "claude-work")

    def test_of_two_codex_homes_of_one_contour_the_accounts_name_wins(self):
        self.account()
        by_map, by_account = self.codex_home("a", "work"), self.codex_home("b", "claude-work")
        self.codex_homes(by_map, by_account)
        self.assertEqual(contours.codex_homes(), [("work", by_map), ("claude-work", by_account)],
                         "the home named after the account is not the contour's wherever it is listed")
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["claude-work"].get("codexHome"), by_account)

        second = self.codex_home("b", "work")
        self.codex_homes(by_map, second)
        self.assertEqual(contours.codex_homes(), [("claude-work", by_map), ("work", second)],
                         "of two homes named after the map the first listed is not the contour's")

    def test_a_codex_account_belongs_to_the_home_of_its_real_auth_file(self):
        self.account()
        personal = self.codex_home(".codex")
        owner = self.codex_home(".codex-profiles", "work")
        shared = self.codex_home(".codex-profiles", "shared")
        self.codex_homes(personal, owner, shared)
        auth = os.path.join(owner, "auth.json")
        with open(auth, "wb") as f:
            f.write(b"\xff")
        os.symlink(os.path.relpath(auth, personal), os.path.join(personal, "auth.json"))
        os.symlink(os.path.join(personal, "auth.json"), os.path.join(shared, "auth.json"))
        plain_open = open

        def metadata_only(path, *args, **kwargs):
            if os.path.basename(path) == "auth.json":
                self.fail("account discovery opened the credentials instead of resolving their path")
            return plain_open(path, *args, **kwargs)

        with patch("builtins.open", metadata_only), patch("io.open", metadata_only):
            for home in (owner, personal, shared):
                with self.subTest(home=home):
                    self.assertEqual(contours.codex_account(home),
                                     {"profile": "claude-work", "codexHome": owner})

    def test_a_codex_home_without_an_auth_file_has_no_account(self):
        missing = self.codex_home(".codex-profiles", "missing")
        dangling = self.codex_home(".codex-profiles", "dangling")
        directory = self.codex_home(".codex-profiles", "directory")
        os.symlink(os.path.join(missing, "auth.json"), os.path.join(dangling, "auth.json"))
        os.mkdir(os.path.join(directory, "auth.json"))
        for home in (missing, dangling, directory, ""):
            with self.subTest(home=home):
                self.assertIsNone(contours.codex_account(home))

    def rate(self, config, five, seven, at=None):
        import time
        with open(os.path.join(config, "rate-limits.json"), "w", encoding="utf-8") as f:
            json.dump({"at": at if at is not None else int(time.time()),
                       "fiveHour": {"pct": five}, "sevenDay": {"pct": seven}}, f)

    def test_limits_are_returned_per_contour(self):
        work = self.contour()
        self.rate(self.home, 12, 62)
        self.rate(work, 3, 40)

        got = agent.limits()
        self.assertEqual([c["profile"] for c in got["contours"]], ["personal", "work"])
        self.assertEqual([c["fiveHour"]["pct"] for c in got["contours"]], [12, 3])

    def test_limits_name_the_config_directory_of_the_contour(self):
        work = self.contour()
        self.rate(self.home, 12, 62)
        self.rate(work, 3, 40)

        by = {c["profile"]: c for c in agent.limits()["contours"]}
        self.assertEqual(by["personal"]["configDir"], self.home)
        self.assertEqual(by["work"]["configDir"], work)
        self.assertEqual(agent.limits()["configDir"], self.home)

    def test_a_snapshot_substituted_by_one_file_is_the_personal_contour(self):
        self.rate(self.home, 12, 62)
        agent.LIMITS_PATH = os.path.join(self.home, "rate-limits.json")

        got = agent.limits()
        self.assertEqual([c["profile"] for c in got["contours"]], ["personal"])
        self.assertEqual(got["contours"][0]["configDir"], self.home)

    def test_a_contour_without_a_limits_snapshot_is_not_shown(self):
        self.contour()
        self.rate(self.home, 12, 62)

        got = agent.limits()
        self.assertEqual([c["profile"] for c in got["contours"]], ["personal"])

    def test_the_first_contour_is_duplicated_at_the_root(self):
        work = self.contour()
        self.rate(self.home, 12, 62)
        self.rate(work, 3, 40)

        got = agent.limits()
        self.assertEqual(got["fiveHour"]["pct"], 12)
        self.assertEqual(got["sevenDay"]["pct"], 62)

    def test_the_age_is_counted_for_each_contour_on_its_own(self):
        import time
        work = self.contour()
        self.rate(self.home, 12, 62)
        self.rate(work, 3, 40, at=int(time.time()) - 7200)

        by = {c["profile"]: c for c in agent.limits()["contours"]}
        self.assertLess(by["personal"]["ageSec"], 60)
        self.assertGreater(by["work"]["ageSec"], 3000)

    def test_a_window_whose_reset_has_come_has_started_over(self):
        now = int(time.time())
        with open(os.path.join(self.home, "rate-limits.json"), "w", encoding="utf-8") as f:
            json.dump({"at": now - 600, "fiveHour": {"pct": 96, "resetsAt": now - 240},
                       "sevenDay": {"pct": 36, "resetsAt": now + 86400}}, f)

        got = agent.limits()
        self.assertEqual(got["contours"][0]["fiveHour"], {"pct": 0, "resetsAt": None},
                         "the share of a window that ended is shown past its reset")
        self.assertEqual(got["fiveHour"], {"pct": 0, "resetsAt": None})
        self.assertEqual(got["contours"][0]["sevenDay"], {"pct": 36, "resetsAt": now + 86400},
                         "a window still running is touched")

    def test_limits_with_no_snapshots_at_all_are_nothing(self):
        self.contour()
        self.assertIsNone(agent.limits())

    def codex_rate(self, contour, primary, secondary=None, **extra):
        """Writes the limits of a codex account the way the executor keeps them."""
        run = os.path.join(self.root, "run")
        old = os.environ.get("XDG_RUNTIME_DIR")
        self.addCleanup(lambda: os.environ.__setitem__("XDG_RUNTIME_DIR", old) if old is not None
                        else os.environ.pop("XDG_RUNTIME_DIR", None))
        os.environ["XDG_RUNTIME_DIR"] = run
        d = os.path.join(run, "aacpanel-stream", "codex-limits")
        os.makedirs(d, exist_ok=True)
        data = {"at": int(time.time()) - 30, "contour": contour, "codexHome": "/home/u/.codex-profiles/" + contour,
                "limitId": "codex", "plan": "pro", "primary": primary, "secondary": secondary, **extra}
        with open(os.path.join(d, contour + ".json"), "w", encoding="utf-8") as f:
            json.dump(data, f)

    def test_codex_limits_sit_beside_claudes_of_the_same_contour(self):
        work = self.contour()
        self.rate(self.home, 12, 62)
        self.rate(work, 3, 40)
        week = {"usedPercent": 50, "windowDurationMins": 10080, "resetsAt": 1791948832}
        self.codex_rate("work", week)

        by = {c["profile"]: c for c in agent.limits()["contours"]}
        codex = by["work"]["codex"]
        self.assertGreaterEqual(codex.pop("ageSec"), 30)
        self.assertIsInstance(codex.pop("at"), int)
        self.assertEqual(codex, {
            "codexHome": "/home/u/.codex-profiles/work", "plan": "pro",
            "windows": [{"pct": 50, "resetsAt": 1791948832, "windowMins": 10080}],
            "sevenDay": {"pct": 50, "resetsAt": 1791948832},
        })
        self.assertEqual(by["work"]["fiveHour"]["pct"], 3, "claude's limits of the contour stay as they were")
        self.assertNotIn("codex", by["personal"])

    def test_a_contour_with_codex_limits_alone_gets_a_row_of_its_own(self):
        work = self.contour()
        self.codex_rate("work", {"usedPercent": 7, "windowDurationMins": 10080, "resetsAt": None},
                        reached="rate_limit_reached")

        got = agent.limits()
        self.assertEqual([c["profile"] for c in got["contours"]], ["work"])
        row = got["contours"][0]
        self.assertEqual(row["configDir"], work)
        self.assertNotIn("fiveHour", row)
        self.assertEqual(row["codex"]["sevenDay"], {"pct": 7, "resetsAt": None})
        self.assertEqual(row["codex"]["reached"], "rate_limit_reached")

    def test_a_codex_window_that_is_not_a_week_is_no_seven_days(self):
        self.rate(self.home, 12, 62)
        self.codex_rate("personal", {"usedPercent": 20, "windowDurationMins": 300, "resetsAt": 1791000000},
                        {"usedPercent": 60, "windowDurationMins": 10080, "resetsAt": 1791948832})

        codex = agent.limits()["contours"][0]["codex"]
        self.assertEqual([w["windowMins"] for w in codex["windows"]], [300, 10080])
        self.assertEqual(codex["sevenDay"], {"pct": 60, "resetsAt": 1791948832},
                         "the week is the window that lasts a week, wherever codex puts it")

    def transcript(self, config, project, uuid, body="{}\n"):
        d = os.path.join(config, "projects", project)
        os.makedirs(d, exist_ok=True)
        path = os.path.join(d, uuid + ".jsonl")
        with open(path, "w", encoding="utf-8") as f:
            f.write(body)
        return path

    def test_the_feed_opens_a_conversation_of_a_work_contour(self):
        work = self.contour()
        want = self.transcript(work, "-srv-proj-Labs-site", UUID_A)
        self.assertEqual(chat.transcript_path(UUID_A), want)

    def test_the_archive_is_cut_by_profile(self):
        work = self.contour()
        self.transcript(self.home, "-home-u", UUID_A)
        self.transcript(work, "-srv-proj-Labs-site", UUID_B)
        index = archive.Index(os.path.join(self.root, "index.json"))
        personal_ids = {row["sessionId"] for row in index.page(limit=10, profile="personal")["rows"]}
        work_ids = {row["sessionId"] for row in index.page(limit=10, profile="work")["rows"]}
        every_id = {row["sessionId"] for row in index.page(limit=10)["rows"]}
        self.assertEqual(personal_ids, {UUID_A})
        self.assertEqual(work_ids, {UUID_B})
        self.assertEqual(every_id, {UUID_A, UUID_B},
                         "a request that names no contour asks for the archive of the machine")

    def test_the_name_of_a_live_session_of_a_work_contour_is_remembered(self):
        work = self.contour()
        with open(os.path.join(work, "sessions", "4242.json"), "w", encoding="utf-8") as f:
            json.dump({"sessionId": UUID_B, "name": "site", "cwd": "/srv/proj/Labs/site"}, f)
        index = archive.Index(os.path.join(self.root, "index.json"))
        index.observe()
        self.assertEqual(index.names.get(UUID_B), "site")

    def test_the_snapshot_names_the_contour_of_every_session(self):
        work = self.contour()
        self.transcript(work, "-srv-proj-Labs-site", UUID_B)
        with open(os.path.join(work, "sessions", "4247.json"), "w", encoding="utf-8") as f:
            json.dump({"sessionId": UUID_B, "name": "site", "cwd": "/srv/proj/Labs/site"}, f)

        transcript = os.path.join(work, "projects", "-srv-proj-Labs-site", UUID_B + ".jsonl")
        self.addCleanup(setattr, agent.ctx, "sessions", agent.ctx.sessions)
        agent.ctx.sessions = lambda: {
            "sessions": [{"session": "site", "sessionId": UUID_B, "transcript": transcript}],
            "notes": [],
        }

        found = agent.sessions()["sessions"]
        self.assertEqual([s.get("profile") for s in found], ["work"])

    def token_owner_session(self):
        work = self.contour()
        self.owner_pid, self.owner_start = 4247, 12345
        self.owners = os.path.join(self.root, "owners")
        os.makedirs(self.owners)
        environment = patch.dict(os.environ, {
            "AACP_TOKEN_OWNERS_DIR": self.owners,
            "XDG_RUNTIME_DIR": os.path.join(self.root, "run"),
            "XDG_STATE_HOME": os.path.join(self.root, "state"),
        })
        environment.start()
        self.addCleanup(environment.stop)
        self.addCleanup(setattr, agent.ctx, "PROC", agent.ctx.PROC)
        agent.ctx.PROC = os.path.join(self.root, "proc")
        proc = os.path.join(agent.ctx.PROC, str(self.owner_pid))
        os.makedirs(proc)
        with open(os.path.join(proc, "stat"), "w", encoding="utf-8") as f:
            f.write(f"{self.owner_pid} (claude (wrapper)) S " + "0 " * 18 + f"{self.owner_start}\n")
        with open(os.path.join(work, "sessions", f"{self.owner_pid}.json"), "w", encoding="utf-8") as f:
            json.dump({"pid": self.owner_pid, "procStart": self.owner_start, "sessionId": UUID_B,
                       "name": "site", "cwd": "/srv/proj/Labs/site"}, f)
        self.addCleanup(setattr, agent.ctx, "sessions", agent.ctx.sessions)
        agent.ctx.sessions = lambda: {
            "sessions": [{"session": "site", "sessionId": UUID_B}], "notes": [],
        }
        return work

    def owner_mark(self, **fields):
        data = {"pid": self.owner_pid, "procStart": self.owner_start, "profile": "work", "owner": "personal"}
        data.update(fields)
        with open(os.path.join(self.owners, f"{self.owner_pid}.json"), "w", encoding="utf-8") as f:
            json.dump(data, f)

    def test_a_borrowed_token_names_its_owner_without_moving_the_session(self):
        work = self.token_owner_session()
        self.owner_mark()

        row = agent.sessions()["sessions"][0]
        self.assertEqual(row.get("account"), {"profile": "personal", "configDir": self.home})
        self.assertEqual((row["profile"], row["configDir"]), ("work", work))

    def test_a_token_owner_follows_the_registry_config_directory(self):
        work = self.token_owner_session()
        self.registry(("renamed", work, "-"))
        self.owner_mark(owner="renamed")

        row = agent.sessions()["sessions"][0]
        self.assertEqual(row.get("account"), {"profile": "renamed", "configDir": work})

    def test_an_unlisted_token_owner_keeps_its_name(self):
        self.token_owner_session()
        self.owner_mark(owner="external")
        self.assertEqual(agent.sessions()["sessions"][0].get("account"), {"profile": "external"})

    def test_a_token_owner_mark_of_another_process_start_is_ignored(self):
        work = self.token_owner_session()
        self.owner_mark(procStart=self.owner_start - 1)

        row = agent.sessions()["sessions"][0]
        self.assertNotIn("account", row)
        self.assertEqual((row["profile"], row["configDir"]), ("work", work))

    def test_missing_and_invalid_token_owner_marks_keep_the_directory_account(self):
        work = self.token_owner_session()
        cases = [None, b"{", b"\xff", b"[]", b"null"]
        for fields in ({"pid": 42}, {"pid": True}, {"procStart": None}, {"owner": ""}, {"owner": []}):
            self.owner_mark(**fields)
            with open(os.path.join(self.owners, f"{self.owner_pid}.json"), "rb") as f:
                cases.append(f.read())
        path = os.path.join(self.owners, f"{self.owner_pid}.json")
        os.unlink(path)
        for raw in cases:
            with self.subTest(mark=raw):
                if raw is not None:
                    with open(path, "wb") as f:
                        f.write(raw)
                row = agent.sessions()["sessions"][0]
                self.assertNotIn("account", row)
                self.assertEqual((row["profile"], row["configDir"]), ("work", work))
                self.assertEqual(agent.sessions()["notes"], [])

    def test_an_empty_token_owners_parameter_disables_the_marks(self):
        work = self.token_owner_session()
        self.owner_mark()
        os.environ["AACP_TOKEN_OWNERS_DIR"] = ""

        row = agent.sessions()["sessions"][0]
        self.assertNotIn("account", row)
        self.assertEqual((row["profile"], row["configDir"]), ("work", work))

    def test_a_live_session_knows_its_contour(self):
        work = self.contour()
        with open(os.path.join(work, "sessions", "4244.json"), "w", encoding="utf-8") as f:
            json.dump({"sessionId": UUID_B, "name": "site", "cwd": "/srv/proj/Labs/site"}, f)
        with open(os.path.join(self.home, "sessions", "4245.json"), "w", encoding="utf-8") as f:
            json.dump({"sessionId": UUID_A, "name": "task", "cwd": "/srv/proj/Task/task"}, f)

        found = agent.session_profiles()
        self.assertEqual(found.get(UUID_B), ("work", work))
        self.assertEqual(found.get(UUID_A), ("personal", self.home))

    def test_a_contour_without_a_name_is_not_attached_to_a_session(self):
        agent.CLAUDE_SESSIONS = os.path.join(self.home, "sessions")
        with open(os.path.join(self.home, "sessions", "4246.json"), "w", encoding="utf-8") as f:
            json.dump({"sessionId": UUID_A, "name": "aacpanel", "cwd": "/opt/x"}, f)
        self.assertEqual(agent.session_profiles(), {})

    def test_the_team_roster_is_taken_from_the_contour_of_the_session(self):
        work = self.contour()
        team = os.path.join(work, "teams", "session-" + UUID_B[:8])
        os.makedirs(team)
        with open(os.path.join(team, "config.json"), "w", encoding="utf-8") as f:
            json.dump({"members": [{"name": "team-lead"}, {"name": "reviewer"}]}, f)
        path = self.transcript(work, "-srv-proj-Labs-site", UUID_B)
        self.assertEqual(sesstate.team_names(path), {"team-lead", "reviewer"})


class AccountHomes(unittest.TestCase):
    """The homes of claude's accounts in the working contours of the panel's root."""

    transcript = Contours.transcript

    def setUp(self):
        Contours.setUp(self)
        self.panel = os.path.join(self.root, "panel")
        environment = patch.dict(os.environ, {"AACP_ROOT": self.panel})
        environment.start()
        self.addCleanup(environment.stop)

    def lay_out(self, case):
        for d in case["dirs"]:
            os.makedirs(os.path.join(self.panel, d))
        for f in case["files"]:
            open(os.path.join(self.panel, f), "w").close()
        for link, to in case["links"].items():
            os.symlink(os.path.join(self.panel, to), os.path.join(self.panel, link))
        if case["marker"] is not None:
            with open(os.path.join(self.panel, "layout"), "w", encoding="utf-8") as f:
                f.write(case["marker"])

    def test_the_homes_follow_the_table_the_executor_reads(self):
        fixture = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "internal", "contours",
                               "testdata", "accounts.json")
        with open(fixture, encoding="utf-8") as f:
            cases = json.load(f)
        for case in cases:
            with self.subTest(case["name"]):
                shutil.rmtree(self.panel, True)
                os.makedirs(self.panel)
                self.lay_out(case)
                self.assertEqual(contours.config_dirs(),
                                 [self.home] + [os.path.join(self.panel, h) for h in case["homes"]])
                self.assertEqual([d for _, d in contours.profiles()], [self.home],
                                 "the homes of accounts are no contours the host lists")
                for rel, name in case["contourOf"].items():
                    self.assertEqual(contours.contour_of(os.path.join(self.panel, rel)), name, rel)

    def test_the_codex_homes_follow_the_table_the_executor_reads(self):
        fixture = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "internal", "contours",
                               "testdata", "accounts.json")
        with open(fixture, encoding="utf-8") as f:
            cases = json.load(f)
        personal = os.path.join(self.root, ".codex")
        environment = patch.dict(os.environ, {contours.CODEX_ENV: personal})
        environment.start()
        self.addCleanup(environment.stop)
        for case in cases:
            with self.subTest(case["name"]):
                shutil.rmtree(self.panel, True)
                os.makedirs(self.panel)
                self.lay_out(case)
                self.assertEqual(contours.codex_homes(),
                                 [("personal", personal)] + [(c, os.path.join(self.panel, rel))
                                                             for c, _, rel in case["codexHomes"]])
                self.assertEqual(contours.listed_codex_homes(), [("personal", personal)],
                                 "the homes of accounts are no homes the host lists")
                for rel, name in case["codexContourOf"].items():
                    self.assertEqual(contours.codex_contour(os.path.join(self.panel, rel)), name, rel)

    def test_the_old_place_of_a_moved_home_is_marked_moved(self):
        os.makedirs(self.panel)
        with open(os.path.join(self.panel, "layout"), "w", encoding="utf-8") as f:
            f.write("1")
        home = os.path.join(self.panel, "contours", "work", "claude", "accounts", "work")
        os.makedirs(home)
        old = os.path.join(self.root, ".claude-work")
        os.symlink(home, old)
        kept = Contours.contour(self, "acme")
        Contours.registry(self, ("work", old, "-"), ("acme", kept, "-"))
        by = {p["name"]: p for p in contours.described()}
        self.assertTrue(by["work"].get("moved"), "a registry that names the old place of a moved home lists a link into the root")
        self.assertNotIn("moved", by["acme"], "a home the host keeps as its own is not moved")
        self.assertNotIn("moved", by["personal"])

    def test_a_contour_with_no_codex_home_of_its_own_carries_its_first_account(self):
        work = Contours.contour(self)
        Contours.registry(self, ("work", work, "-"), ("acme", Contours.contour(self, "acme"), "-"))
        Contours.codex_homes(self, os.path.join(self.root, ".codex-none"))
        os.makedirs(self.panel)
        with open(os.path.join(self.panel, "layout"), "w", encoding="utf-8") as f:
            f.write("1")
        accounts = os.path.join(self.panel, "contours", "work", "codex", "accounts")
        for name in ("b-two", "a-one"):
            os.makedirs(os.path.join(accounts, name))
        os.makedirs(os.path.join(self.panel, "contours", "work", "codex", "shared"))
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"].get("codexHome"), os.path.join(accounts, "a-one"))
        self.assertNotIn("codexHome", by["acme"], "a contour of no account of codex has no daemon to run codex in")
        listed = os.path.join(self.root, ".codex-profiles", "work")
        os.makedirs(listed)
        Contours.codex_homes(self, listed)
        by = {p["name"]: p for p in contours.described()}
        self.assertEqual(by["work"].get("codexHome"), listed, "the home the host lists for the contour comes first")

    def test_a_codex_home_no_claude_contour_carries_stands_alone(self):
        work = Contours.contour(self)
        Contours.registry(self, ("work", work, "-"))
        side = os.path.join(self.root, ".codex-profiles", "side")
        twin = os.path.join(self.root, ".codex-twin", "side")
        for d in (side, twin):
            os.makedirs(d)
        Contours.codex_homes(self, side, twin)
        os.makedirs(self.panel)
        with open(os.path.join(self.panel, "layout"), "w", encoding="utf-8") as f:
            f.write("1")
        team = os.path.join(self.panel, "contours", "team", "codex", "accounts", "c1")
        os.makedirs(team)
        rows = [(r["name"], r.get("configDir"), r.get("codexHome")) for r in contours.described()]
        self.assertEqual(rows, [("personal", self.home, None), ("work", work, None),
                                ("side", None, side), ("team", None, team)],
                         "a codex home no claude account pairs with, and a working contour of codex alone, stand "
                         "with their home and nothing of claude's, the first home of a name for it")

    def test_a_sign_in_follows_the_table_the_executor_reads(self):
        fixture = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "internal", "contourhome",
                               "testdata", "signin.json")
        with open(fixture, encoding="utf-8") as f:
            cases = json.load(f)
        for case in cases:
            with self.subTest(case["name"]):
                home = os.path.join(self.root, "home-" + str(cases.index(case)))
                os.makedirs(home)
                for name, body in case["files"].items():
                    with open(os.path.join(home, name), "w", encoding="utf-8") as f:
                        f.write(body)
                self.assertEqual(contours.sign_in(case["agent"], home), (case["signedIn"], case["who"]))

    def test_the_snapshot_says_the_sign_in_of_every_home_by_its_names(self):
        os.makedirs(self.panel)
        with open(os.path.join(self.panel, "layout"), "w", encoding="utf-8") as f:
            f.write("1")
        accounts = os.path.join(self.panel, "contours", "work")
        for rel in ("claude/accounts/one", "claude/accounts/two", "codex/accounts/c1"):
            os.makedirs(os.path.join(accounts, rel))
        with open(os.path.join(accounts, "claude/accounts/one/.credentials.json"), "w", encoding="utf-8") as f:
            json.dump({"claudeAiOauth": {"accessToken": "sk-ant-oat-secret"}}, f)
        with open(os.path.join(accounts, "claude/accounts/one/.claude.json"), "w", encoding="utf-8") as f:
            json.dump({"oauthAccount": {"emailAddress": "someone@example.invalid"}}, f)
        with open(os.path.join(accounts, "codex/accounts/c1/auth.json"), "w", encoding="utf-8") as f:
            json.dump({"tokens": {"access_token": "codex-secret"}}, f)
        rows = contours.sign_ins()
        self.assertEqual(rows, [
            {"profile": "work", "agent": "claude", "account": "one", "signedIn": True, "who": "someone@example.invalid"},
            {"profile": "work", "agent": "claude", "account": "two", "signedIn": False, "who": ""},
            {"profile": "work", "agent": "codex", "account": "c1", "signedIn": True, "who": ""},
        ])
        said = json.dumps(rows)
        for secret in ("sk-ant-oat-secret", "codex-secret", self.panel):
            self.assertNotIn(secret, said)

    def accounts(self, *names):
        """Lays out contour work with accounts sharing their conversations and sessions through links."""
        os.makedirs(self.panel)
        with open(os.path.join(self.panel, "layout"), "w", encoding="utf-8") as f:
            f.write("1")
        agent_dir = os.path.join(self.panel, "contours", "work", "claude")
        shared = os.path.join(agent_dir, "shared")
        for part in ("projects", "sessions"):
            os.makedirs(os.path.join(shared, part))
        homes = []
        for name in names:
            home = os.path.join(agent_dir, "accounts", name)
            os.makedirs(home)
            for part in ("projects", "sessions"):
                os.symlink(os.path.join(shared, part), os.path.join(home, part))
            homes.append(home)
        return shared, homes

    def test_a_conversation_of_accounts_is_seen_once_under_their_contour(self):
        shared, (one, two) = self.accounts("one", "two")
        self.transcript(shared, "-srv-proj-Labs-site", UUID_B)
        self.transcript(self.home, "-home-u", UUID_A)

        self.assertEqual([name for name, _ in archive.profile_dirs()], ["personal", "work"])
        index = archive.Index(os.path.join(self.root, "index.json"))
        rows = index.page(limit=10)["rows"]
        self.assertEqual(sorted(row["sessionId"] for row in rows), [UUID_A, UUID_B])
        work = index.page(limit=10, profile="work")["rows"]
        self.assertEqual([row["sessionId"] for row in work], [UUID_B])
        self.assertEqual(chat.transcript_path(UUID_B),
                         os.path.join(one, "projects", "-srv-proj-Labs-site", UUID_B + ".jsonl"))

    def test_a_live_session_on_an_account_is_one_session_of_its_own_account(self):
        shared, (one, two) = self.accounts("one", "two")
        self.addCleanup(setattr, agent.ctx, "PROC", agent.ctx.PROC)
        agent.ctx.PROC = os.path.join(self.root, "proc")
        os.makedirs(os.path.join(agent.ctx.PROC, "4248"))
        with open(os.path.join(agent.ctx.PROC, "4248", "environ"), "wb") as f:
            f.write(b"HOME=/home/u\0CLAUDE_CONFIG_DIR=" + two.encode() + b"\0")
        with open(os.path.join(shared, "sessions", "4248.json"), "w", encoding="utf-8") as f:
            json.dump({"pid": 4248, "sessionId": UUID_B, "name": "site", "cwd": "/srv/proj/Labs/site"}, f)

        files = [(p, d) for p, d, data in agent.session_files() if data["sessionId"] == UUID_B]
        self.assertEqual(files, [("work", two)])
        self.assertEqual(agent.session_profiles().get(UUID_B), ("work", two))

    def test_a_live_session_at_the_old_place_of_a_home_is_one_of_its_account(self):
        shared, (one, two) = self.accounts("one", "two")
        old = os.path.join(self.root, ".claude-work")
        os.symlink(one, old)
        self.addCleanup(setattr, agent.ctx, "PROC", agent.ctx.PROC)
        agent.ctx.PROC = os.path.join(self.root, "proc")
        os.makedirs(os.path.join(agent.ctx.PROC, "4248"))
        with open(os.path.join(agent.ctx.PROC, "4248", "environ"), "wb") as f:
            f.write(b"HOME=/home/u\0CLAUDE_CONFIG_DIR=" + old.encode() + b"\0")
        with open(os.path.join(shared, "sessions", "4248.json"), "w", encoding="utf-8") as f:
            json.dump({"pid": 4248, "sessionId": UUID_B, "name": "site", "cwd": "/srv/proj/Labs/site"}, f)

        for listed in ([], [self.home, old]):
            with self.subTest(listed=listed), patch.dict(os.environ, {"AACP_CLAUDE_HOME": os.pathsep.join(listed)}):
                if not listed:
                    del os.environ["AACP_CLAUDE_HOME"]
                files = [d for _, d, data in agent.session_files() if data["sessionId"] == UUID_B]
                self.assertEqual(files, [old])
                self.assertEqual(agent.session_profiles().get(UUID_B, (None, None))[1], one)


class MovedHomes(unittest.TestCase):
    """A home of claude moved into a working contour the map calls Office, which the registry calls office."""

    def setUp(self):
        Contours.setUp(self)
        self.panel = os.path.join(self.root, "root")
        self.agent_dir = os.path.join(self.panel, "contours", "Office", "claude")
        self.account = os.path.join(self.agent_dir, "accounts", "office")
        self.old = os.path.join(self.root, ".claude-office")
        self.codex = os.path.join(self.root, ".codex-profiles", "office")
        self.run_dir = os.path.join(self.root, "run")
        for d in (self.account, os.path.join(self.agent_dir, "shared", "projects"), os.path.join(self.root, ".claude-kept"),
                  self.codex):
            os.makedirs(d, exist_ok=True)
        os.symlink(os.path.join(self.agent_dir, "shared", "projects"), os.path.join(self.account, "projects"))
        os.symlink(self.account, self.old)
        with open(os.path.join(self.panel, "layout"), "w", encoding="utf-8") as f:
            f.write("1")
        environment = patch.dict(os.environ, {
            "AACP_ROOT": self.panel, "XDG_RUNTIME_DIR": self.run_dir,
            contours.CODEX_ENV: os.pathsep.join([os.path.join(self.root, ".codex"), self.codex])})
        environment.start()
        self.addCleanup(environment.stop)
        os.environ.pop(contours.HOME_ENV, None)

    def listed(self, *rows):
        with open(self.reg, "w", encoding="utf-8") as f:
            for name, conf in rows:
                f.write("%s | * | %s | -\n" % (name, conf))

    def test_a_moved_home_is_named_as_the_executor_names_it(self):
        fixture = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "internal", "contours",
                               "testdata", "moved.json")
        with open(fixture, encoding="utf-8") as f:
            cases = json.load(f)
        self.assertTrue(cases, "the shared cases are empty: the test checks nothing")

        def at(path):
            return path.replace("{home}", self.root).replace("{root}", self.panel)
        for case in cases:
            with self.subTest(case["name"]):
                self.listed(*[(name, at(conf)) for name, conf in case["registry"]])
                self.assertEqual(contours.profiles(), [(name, at(d)) for name, d in case["contours"]])
                self.assertEqual(contours.listed_codex_homes(), [(name, at(d)) for name, d in case["codexHomes"]])

    def test_the_contour_of_a_moved_home_reads_as_one_while_the_registry_names_it(self):
        """The conversations, the codex home New offers and the archive of codex threads of the contour stand under
        the map's name, as the executor's link of the codex home does, while the registry names the moved home at
        its old place or at the home of its account."""
        for listed in (self.old, self.account):
            with self.subTest(listed=listed):
                self.listed(("office", listed))
                self.assertIn(("Office", listed, os.path.join(listed, "projects")), contours.walked("projects"))
                by = {p["name"]: p for p in contours.described()}
                self.assertNotIn("office", by)
                self.assertEqual(by["Office"].get("codexHome"), self.codex)
                self.assertEqual(archive._named(self.old), "Office")
                self.assertEqual(codex_archive.homes({archive._named(self.old)}), [("Office", self.codex)])
                self.assertEqual(agent.ctx._account("Office"), listed)

    def test_what_the_executor_keeps_of_a_codex_home_is_read_by_its_name(self):
        """After the codex home of Office moved into the home of its account office, the executor keeps the queue of
        a thread and the release of the daemon by the name Office/office, and the collector reads them there; the
        names are those the executor gives the same homes (internal/contours, testdata/codex-names.json)."""
        fixture = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "internal", "contours",
                               "testdata", "codex-names.json")
        with open(fixture, encoding="utf-8") as f:
            names = json.load(f)

        def at(path):
            return path.replace("{home}", self.root).replace("{root}", self.panel)
        account = os.path.join(self.panel, "contours", "Office", "codex", "accounts", "office")
        os.makedirs(account)
        os.rmdir(self.codex)
        os.symlink(account, self.codex)
        self.listed(*[(name, at(conf)) for name, conf in names["registry"]])
        state = os.path.join(self.root, "state")
        environment = patch.dict(os.environ, {contours.CODEX_ENV: os.pathsep.join(at(d) for d in names["listed"]),
                                              "XDG_STATE_HOME": state})
        environment.start()
        self.addCleanup(environment.stop)
        self.assertTrue(names["homes"], "the shared cases are empty: the test checks nothing")
        releases = []
        for i, home in enumerate(names["homes"]):
            with self.subTest(home=home["name"]):
                sid = "019a0000-0000-7000-8000-%012d" % i
                self.assertEqual(held.codex_home_name(home["contour"], at(home["dir"])), home["name"])
                os.makedirs(held.stream_dir(), exist_ok=True)
                with open(os.path.join(held.stream_dir(), sid + ".json"), "w", encoding="utf-8") as f:
                    json.dump({"sessionId": sid, "agent": "codex", "holder": os.getpid(), "contour": home["contour"],
                               "codexHome": at(home["dir"])}, f)
                outbox = os.path.join(held.stream_dir(), "codex-outbox", *home["name"].split("/"))
                os.makedirs(outbox, exist_ok=True)
                with open(os.path.join(outbox, sid + ".json"), "w", encoding="utf-8") as f:
                    json.dump({"queue": [{"id": "m1", "text": "the next task", "since": "2026-01-01T00:00:00Z"}]}, f)
                self.assertEqual([m["text"] for m in held.queue(sid)["messages"]], ["the next task"])
                release = os.path.join(held.kept_dir(), "codex-release", *home["name"].split("/")) + ".json"
                os.makedirs(os.path.dirname(release), exist_ok=True)
                body = {"at": 1, "contour": home["contour"], "codexHome": at(home["dir"]), "release": "0.163.0",
                        "reference": "0.162.1"}
                with open(release, "w", encoding="utf-8") as f:
                    json.dump(body, f)
                releases.append(body)
        self.assertCountEqual(held.codex_releases(), releases)

    def test_the_usage_of_a_moved_home_is_renamed_to_its_contour(self):
        """The list of transcripts carries the rename of the registry's name of a moved home to its working contour,
        which the service puts the sessions collected before the move under; a home the registry lists under the
        map's name, or one the host keeps, is renamed to nothing."""
        for listed in (self.old, self.account):
            with self.subTest(listed=listed):
                self.listed(("office", listed))
                self.assertEqual(contours.renamed(), [("office", "Office")])
                replies = list(usage_link.answer({"op": "list"}))
                self.assertIn({"renamed": {"from": "office", "to": "Office"}}, replies)
                self.assertEqual(replies[-1], {"renamed": {"from": "office", "to": "Office"}})
        for rows in ([("Office", self.old)], [("office", os.path.join(self.root, ".claude-kept"))],
                     [("office", self.old), ("office", os.path.join(self.root, ".claude-kept"))]):
            with self.subTest(rows=rows):
                self.listed(*rows)
                self.assertEqual(contours.renamed(), [])
                self.assertNotIn("renamed", [k for reply in usage_link.answer({"op": "list"}) for k in reply])

    def test_the_limits_of_a_moved_home_are_its_accounts_once(self):
        """The snapshot of the account is read once, on the row of the account, and the limits of the contour's
        codex home go on the row of the contour, which the map knows by the old place."""
        now = int(time.time())
        with open(os.path.join(self.account, "rate-limits.json"), "w", encoding="utf-8") as f:
            json.dump({"at": now, "fiveHour": {"pct": 30}, "sevenDay": {"pct": 40}}, f)
        with open(os.path.join(self.home, "rate-limits.json"), "w", encoding="utf-8") as f:
            json.dump({"at": now, "fiveHour": {"pct": 1}, "sevenDay": {"pct": 2}}, f)
        codex_limits = os.path.join(self.run_dir, "aacpanel-stream", "codex-limits")
        os.makedirs(codex_limits)
        with open(os.path.join(codex_limits, "Office.json"), "w", encoding="utf-8") as f:
            json.dump({"at": now, "contour": "Office", "codexHome": self.codex, "plan": "pro",
                       "primary": {"usedPercent": 9, "windowDurationMins": 300, "resetsAt": None}}, f)
        for listed in (self.old, self.account):
            with self.subTest(listed=listed):
                self.listed(("office", listed))
                got = agent.limits()
                rows = [(r["profile"], r.get("configDir"), r.get("fiveHour", {}).get("pct"), "codex" in r)
                        for r in got["contours"]]
                self.assertEqual(rows, [("personal", self.home, 1, False), ("Office", listed, None, True)])
                self.assertEqual([(r["profile"], r["account"], r["fiveHour"]["pct"]) for r in got["accounts"]],
                                 [("Office", "office", 30)])


class ChosenAgents(unittest.TestCase):
    """The agents the install chose are the only ones whose contours, homes and limits the host lists."""

    def setUp(self):
        Contours.setUp(self)
        import held
        self.held = held
        self.work = os.path.join(self.root, ".claude-work")
        self.codex = os.path.join(self.root, ".codex")
        self.codex_work = os.path.join(self.root, ".codex-profiles", "work")
        panel = os.path.join(self.root, "panel")
        self.claude_one = os.path.join(panel, "contours", "team", "claude", "accounts", "one")
        self.codex_one = os.path.join(panel, "contours", "team", "codex", "accounts", "c1")
        self.agy_one = os.path.join(panel, "contours", "team", "agy", "accounts", "g1")
        run = os.path.join(self.root, "run")
        limits = os.path.join(run, "aacpanel-stream", "codex-limits")
        for d in (self.work, self.codex, self.codex_work, self.claude_one, self.codex_one, self.agy_one, limits):
            os.makedirs(d)
        with open(os.path.join(panel, "layout"), "w", encoding="utf-8") as f:
            f.write("1")
        with open(os.path.join(limits, "personal.json"), "w", encoding="utf-8") as f:
            json.dump({"at": int(time.time()), "contour": "personal", "codexHome": self.codex}, f)
        environment = patch.dict(os.environ, {
            "AACP_ROOT": panel, "XDG_RUNTIME_DIR": run,
            contours.HOME_ENV: os.pathsep.join([self.home, self.work]),
            contours.CODEX_ENV: os.pathsep.join([self.codex, self.codex_work]),
        })
        environment.start()
        self.addCleanup(environment.stop)

    def test_only_the_agents_chosen_have_contours_homes_and_limits(self):
        fixture = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "internal", "contours",
                               "testdata", "agents.json")
        with open(fixture, encoding="utf-8") as f:
            cases = json.load(f)
        for case in cases:
            with self.subTest(case["name"]):
                os.environ.pop(contours.AGENTS_ENV, None)
                if case["agents"] is not None:
                    os.environ[contours.AGENTS_ENV] = case["agents"]
                serves = case["serves"]
                for name in ("claude", "codex", "agy"):
                    self.assertEqual(contours.served(name), name in serves, name)

                claude, codex = "claude" in serves, "codex" in serves
                self.assertEqual([d for _, d in contours.profiles()], [self.home, self.work] if claude else [],
                                 "the claude contours, the personal one among them")
                self.assertEqual(contours.config_dirs(), [self.home, self.work, self.claude_one] if claude else [])
                self.assertEqual(contours.account_homes("claude"), [("team", self.claude_one)] if claude else [])

                paired = "claude-work" if claude else "work"
                homes = [("personal", self.codex), (paired, self.codex_work), ("team", self.codex_one)]
                self.assertEqual(contours.codex_homes(), homes if codex else [])
                self.assertEqual(contours.account_homes("codex"), [("team", self.codex_one)] if codex else [])
                self.assertEqual([d["contour"] for d in self.held.codex_limits()], ["personal"] if codex else [],
                                 "the codex limits the executor's links left behind")
                self.assertEqual(contours.account_homes("agy"), [("team", self.agy_one)] if "agy" in serves else [])

                rows = [(r["name"], r.get("configDir"), r.get("codexHome"), r.get("agyHome")) for r in contours.described()]
                want = []
                if claude:
                    want = [("personal", self.home, self.codex if codex else None, None),
                            ("claude-work", self.work, self.codex_work if codex else None, None)]
                elif codex:
                    want = [("personal", None, self.codex, None), ("work", None, self.codex_work, None)]
                if codex:
                    want.append(("team", None, self.codex_one, self.agy_one if "agy" in serves else None))
                elif "agy" in serves:
                    want.append(("team", None, None, self.agy_one))
                self.assertEqual(rows, want, "the profiles of the snapshot: unpaired codex and agy homes carry "
                                             "their home, and nothing of claude's")

    def test_unpaired_agy_homes_are_described_without_claude(self):
        gem_home = os.path.join(self.root, ".gemini-side")
        os.makedirs(gem_home)
        with patch.dict(os.environ, {contours.AGENTS_ENV: "agy", contours.AGY_ENV: gem_home}):
            rows = [(r["name"], r.get("configDir"), r.get("codexHome"), r.get("agyHome")) for r in contours.described()]
        self.assertEqual(rows, [("gemini-side", None, None, gem_home), ("team", None, None, self.agy_one)])


if __name__ == "__main__":
    unittest.main()
