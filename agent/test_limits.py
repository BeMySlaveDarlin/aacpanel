import importlib
import io
import json
import os
import shutil
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import agent  # noqa: E402
import contours  # noqa: E402
from collect import limits as collected  # noqa: E402

NOW = 2_000_000_000


class Forecast(unittest.TestCase):
    def setUp(self):
        self.root = test_barrier.tmp_path(prefix="limit-forecast-")
        self.addCleanup(shutil.rmtree, self.root, True)
        self.state = os.path.join(self.root, "state")
        self.history = os.path.join(self.state, "limits-history.json")
        self.home = os.path.join(self.root, "personal")
        self.work = os.path.join(self.root, "work")
        os.makedirs(self.home)
        os.makedirs(self.work)
        self.registry = os.path.join(self.root, "registry.conf")
        with open(self.registry, "w", encoding="utf-8") as f:
            f.write(f"work | /srv/work/ | {self.work} | -\n")
        self.codex_dir = os.path.join(self.root, "run", "aacpanel-stream", "codex-limits")
        os.makedirs(self.codex_dir)
        for target, name, value in ((contours, "HOME", self.home), (contours, "REGISTRY", self.registry),
                                    (agent, "LIMITS_PATH", None)):
            self.enterContext(patch.object(target, name, value))
        self.enterContext(patch.dict(os.environ, {"AACP_STATE_DIR": self.state,
                                                 "XDG_RUNTIME_DIR": os.path.join(self.root, "run")}))

    def claude(self, at, pct, reset=NOW + 3600, seven=None, home=None):
        data = {"at": at, "fiveHour": {"pct": pct, "resetsAt": reset}}
        if seven is not None:
            data["sevenDay"] = {"pct": seven, "resetsAt": reset}
        with open(os.path.join(home or self.home, "rate-limits.json"), "w", encoding="utf-8") as f:
            json.dump(data, f)

    def codex(self, at, five, seven, contour="personal", reset=NOW + 3600):
        with open(os.path.join(self.codex_dir, contour + ".json"), "w", encoding="utf-8") as f:
            json.dump({"at": at, "contour": contour,
                       "primary": {"usedPercent": five, "windowDurationMins": 300, "resetsAt": reset},
                       "secondary": {"usedPercent": seven, "windowDurationMins": 10080, "resetsAt": reset}}, f)

    def collect(self, now=NOW):
        with patch.object(collected.time, "time", return_value=now):
            return collected.limits()

    def readings(self, samples, reset=NOW + 3600):
        for at, pct in samples:
            self.claude(at, pct, reset)
            got = self.collect(at)
        return got["fiveHour"]

    def test_pace_projects_out_tight_and_fine(self):
        for start, end, tone, projected in ((20, 40, "out", 160),
                                            (60, 65, "tight", 95), (20, 25, "fine", 55)):
            with self.subTest(tone=tone):
                window = self.readings([(NOW - 600, start), (NOW - 300, (start + end) / 2), (NOW, end)])
                forecast = window["forecast"]
                self.assertEqual(forecast["pace"], (end - start) * 6)
                self.assertEqual(forecast["pct"], projected)
                self.assertEqual(forecast["tone"], tone)
                if tone == "out":
                    self.assertEqual(forecast["runsOutAt"], NOW + 1800)
                else:
                    self.assertNotIn("runsOutAt", forecast)

    def test_running_out_exactly_at_reset_is_tight(self):
        window = self.readings([(NOW - 1200, 20), (NOW - 600, 30), (NOW, 40)])
        self.assertEqual(window["forecast"], {"pace": 60, "pct": 100, "tone": "tight"})

    def test_an_exhausted_window_is_out_even_without_pace(self):
        for pct in (100, 102):
            with self.subTest(pct=pct):
                window = self.readings([(NOW - 1200, pct), (NOW - 600, pct), (NOW, pct)])
                self.assertEqual(window["forecast"], {"pace": 0, "pct": pct, "tone": "out"})

    def test_fresh_readings_with_the_same_percentage_have_zero_pace(self):
        window = self.readings([(NOW - 1200, 20), (NOW - 600, 20), (NOW, 20)])
        self.assertEqual(window["forecast"], {"pace": 0, "pct": 20, "tone": "fine"})

    def test_three_distinct_snapshots_and_ten_minutes_are_required(self):
        cases = ([(NOW - 600, 10), (NOW, 20)],
                 [(NOW - 599, 10), (NOW - 300, 15), (NOW, 20)])
        for samples in cases:
            with self.subTest(samples=samples):
                shutil.rmtree(self.state, ignore_errors=True)
                self.assertNotIn("forecast", self.readings(samples))

    def test_rereading_one_snapshot_does_not_build_history(self):
        self.claude(NOW - 1200, 20)
        for now in (NOW - 1200, NOW - 600, NOW):
            self.assertNotIn("forecast", self.collect(now)["fiveHour"])

    def test_only_the_last_thirty_minutes_set_the_pace(self):
        window = self.readings([(NOW - 2400, 0), (NOW - 1800, 10), (NOW - 600, 20), (NOW, 40)])
        self.assertEqual(window["forecast"], {"pace": 60, "pct": 100, "tone": "tight"})

    def test_old_snapshots_cannot_keep_a_forecast_alive(self):
        self.readings([(NOW - 1200, 10), (NOW - 600, 15), (NOW, 20)], reset=NOW + 7200)
        self.assertNotIn("forecast", self.collect(NOW + 1801)["fiveHour"])

    def test_a_changed_reset_starts_a_new_history_even_when_usage_increases(self):
        self.readings([(NOW - 1200, 10), (NOW - 600, 20), (NOW, 30)])
        self.claude(NOW + 60, 40, reset=NOW + 7200)
        self.assertNotIn("forecast", self.collect(NOW + 60)["fiveHour"])
        with open(self.history, encoding="utf-8") as f:
            self.assertEqual(json.load(f)[0]["samples"], [[NOW + 60, 40]])

    def test_a_lower_percentage_starts_a_new_history_even_with_the_same_reset(self):
        self.readings([(NOW - 1200, 10), (NOW - 600, 20), (NOW, 30)])
        self.claude(NOW + 60, 15)
        self.assertNotIn("forecast", self.collect(NOW + 60)["fiveHour"])
        with open(self.history, encoding="utf-8") as f:
            self.assertEqual(json.load(f)[0]["samples"], [[NOW + 60, 15]])

    def test_history_survives_a_collector_restart(self):
        self.readings([(NOW - 1200, 10), (NOW - 600, 20)])
        importlib.reload(collected)
        self.claude(NOW, 30)
        self.assertEqual(self.collect()["fiveHour"]["forecast"],
                         {"pace": 60, "pct": 90, "tone": "fine"})

    def test_corrupt_history_does_not_break_collection(self):
        broken = (b"{", b"\xff", b"{}", b"[null]",
                  b'[{"key": ["personal", "claude", "fiveHour"], "resetsAt": 2000003600, "samples": [null]}]',
                  json.dumps([{"key": ["personal", "claude", "fiveHour"],
                               "resetsAt": 10 ** 400, "samples": [[NOW, 20]]}]).encode("utf-8"))
        os.makedirs(self.state)
        for content in broken:
            with self.subTest(content=content):
                with open(self.history, "wb") as f:
                    f.write(content)
                self.claude(NOW, 20)
                self.assertEqual(self.collect()["fiveHour"], {"pct": 20, "resetsAt": NOW + 3600})

    def test_the_saved_history_keeps_only_the_last_hour(self):
        self.readings([(NOW - 4200, 0), (NOW - 3600, 10), (NOW - 1800, 20), (NOW, 30)])
        with open(self.history, encoding="utf-8") as f:
            self.assertEqual(json.load(f)[0]["samples"],
                             [[NOW - 3600, 10], [NOW - 1800, 20], [NOW, 30]])

    def test_inactive_windows_are_pruned_from_the_file(self):
        self.readings([(NOW - 1200, 10), (NOW - 600, 20), (NOW, 30)], reset=NOW + 7200)
        os.unlink(os.path.join(self.home, "rate-limits.json"))
        self.assertIsNone(self.collect(NOW + 3601))
        with open(self.history, encoding="utf-8") as f:
            self.assertEqual(json.load(f), [])

    def test_failed_atomic_replacement_preserves_the_last_saved_history(self):
        self.readings([(NOW - 1200, 10), (NOW - 600, 20)])
        with open(self.history, encoding="utf-8") as f:
            before = f.read()
        self.claude(NOW, 30)
        with patch("collect.forecast.os.replace", side_effect=OSError("write refused")), \
                patch("sys.stderr", new_callable=io.StringIO) as stderr:
            self.assertEqual(self.collect()["fiveHour"]["forecast"]["pace"], 60)
            self.assertIn("could not write limit history", stderr.getvalue())
        with open(self.history, encoding="utf-8") as f:
            self.assertEqual(f.read(), before)

    def test_forecasts_are_independent_for_contours_providers_and_windows(self):
        for i, at in enumerate((NOW - 1200, NOW - 600, NOW)):
            self.claude(at, 10 + i * 10, seven=20 + i)
            self.claude(at, 10 + i, seven=30 + i * 2, home=self.work)
            self.codex(at, 40 + i * 5, 50 + i)
            self.codex(at, 20 + i * 2, 70 + i * 3, contour="work")
            got = self.collect(at)
        by = {row["profile"]: row for row in got["contours"]}
        for contour, claude_paces, codex_paces in (("personal", (60, 6), (30, 6)),
                                                   ("work", (6, 12), (12, 18))):
            row = by[contour]
            for key, pace in zip(("fiveHour", "sevenDay"), claude_paces):
                self.assertEqual(row[key]["forecast"]["pace"], pace)
            for key, window, pace in zip(("fiveHour", "sevenDay"), row["codex"]["windows"], codex_paces):
                self.assertEqual(window["forecast"]["pace"], pace)
                self.assertEqual(row["codex"][key]["forecast"], window["forecast"])
        self.assertEqual(got["fiveHour"]["forecast"], by["personal"]["fiveHour"]["forecast"])

    def test_codex_only_contours_also_get_forecasts(self):
        for i, at in enumerate((NOW - 1200, NOW - 600, NOW)):
            self.codex(at, 20 + i * 2, 30 + i, contour="work")
            got = self.collect(at)
        self.assertEqual(got["profile"], "work")
        self.assertEqual(got["codex"]["fiveHour"]["forecast"]["pace"], 12)

    def test_unknown_and_expired_windows_have_no_forecast(self):
        for reset in (None, NOW):
            with self.subTest(reset=reset):
                window = self.readings([(NOW - 1200, 10), (NOW - 600, 20), (NOW, 30)], reset=reset)
                self.assertNotIn("forecast", window)

    def test_unchanged_history_is_not_rewritten(self):
        self.claude(NOW, 20)
        self.collect(NOW)
        replaces = []
        real_replace = os.replace

        def spy(src, dst):
            replaces.append(dst)
            return real_replace(src, dst)

        with patch("collect.forecast.os.replace", spy):
            self.collect(NOW)
        self.assertEqual(replaces, [], "unchanged limits-history.json must not be rewritten")

        self.claude(NOW + 60, 25)
        with patch("collect.forecast.os.replace", spy):
            self.collect(NOW + 60)
        self.assertEqual(replaces, [self.history])


class AccountLimits(unittest.TestCase):
    """The limits of the homes of accounts in the working contours of the panel's root."""

    claude = Forecast.claude
    collect = Forecast.collect

    def setUp(self):
        Forecast.setUp(self)
        self.panel = os.path.join(self.root, "panel")
        os.makedirs(self.panel)
        self.layout("1")
        self.enterContext(patch.dict(os.environ, {"AACP_ROOT": self.panel}))
        self.homes = {}
        for agent_name in ("claude", "codex"):
            for account in ("one", "two"):
                home = os.path.join(self.panel, "contours", "work", agent_name, "accounts", account)
                os.makedirs(home)
                self.homes[agent_name, account] = home
        os.makedirs(os.path.join(self.codex_dir, "work"))

    def layout(self, marker):
        with open(os.path.join(self.panel, "layout"), "w", encoding="utf-8") as f:
            f.write(marker)

    def codex(self, at, five, seven, name, reset=NOW + 3600):
        with open(os.path.join(self.codex_dir, name + ".json"), "w", encoding="utf-8") as f:
            json.dump({"at": at, "contour": name.split("/")[0], "codexHome": "/elsewhere/" + name,
                       "primary": {"usedPercent": five, "windowDurationMins": 300, "resetsAt": reset},
                       "secondary": {"usedPercent": seven, "windowDurationMins": 10080, "resetsAt": reset}}, f)

    def accounts(self, got):
        return {(row["agent"], row["account"]): row for row in got["accounts"]}

    def test_the_homes_of_accounts_give_rows_of_their_own_with_forecasts(self):
        for i, at in enumerate((NOW - 1200, NOW - 600, NOW)):
            self.claude(at, 10 + i * 10, seven=20 + i, home=self.homes["claude", "one"])
            self.claude(at, 30 + i, seven=40 + i * 2, home=self.homes["claude", "two"])
            self.codex(at, 50 + i * 5, 60 + i, "work/one")
            self.codex(at, 5 + i * 2, 70 + i * 3, "work/two")
            got = self.collect(at)
        by = self.accounts(got)
        self.assertEqual(sorted(by), [("claude", "one"), ("claude", "two"), ("codex", "one"), ("codex", "two")])
        for (agent_name, account), paces in ((("claude", "one"), (60, 6)), (("claude", "two"), (6, 12)),
                                             (("codex", "one"), (30, 6)), (("codex", "two"), (12, 18))):
            row = by[agent_name, account]
            self.assertEqual((row["profile"], row["configDir"]), ("work", self.homes[agent_name, account]))
            self.assertEqual(row["at"], NOW)
            for key, pace in zip(("fiveHour", "sevenDay"), paces):
                self.assertEqual(row[key]["forecast"]["pace"], pace, (agent_name, account, key))
        self.assertEqual(by["codex", "one"]["windows"][0]["pct"], 60)
        self.assertEqual(by["codex", "one"]["windows"][0]["forecast"]["pace"], 30)
        self.assertEqual(got["contours"], [], "the homes of accounts are no contours")

    def test_the_codex_accounts_of_one_contour_stay_apart(self):
        self.codex(NOW, 10, 20, "work")
        self.codex(NOW, 30, 40, "work/one")
        self.codex(NOW, 50, 60, "work/two")
        got = self.collect()
        by = self.accounts(got)
        self.assertEqual(by["codex", "one"]["fiveHour"]["pct"], 30)
        self.assertEqual(by["codex", "two"]["fiveHour"]["pct"], 50)
        self.assertEqual([row["codex"]["fiveHour"]["pct"] for row in got["contours"]], [10],
                         "the accounts are merged into the row of their contour")

    def test_an_account_whose_home_has_told_nothing_has_no_row(self):
        self.claude(NOW, 10, home=self.homes["claude", "one"])
        self.assertEqual([(row["agent"], row["account"]) for row in self.collect()["accounts"]], [("claude", "one")])

    def test_the_snapshot_of_a_host_without_a_root_of_its_own_is_as_it_was(self):
        self.claude(NOW, 10, seven=20)
        self.claude(NOW, 30, home=self.work)
        self.codex(NOW, 40, 50, "personal")
        self.claude(NOW, 70, home=self.homes["claude", "one"])
        self.codex(NOW, 80, 90, "work/one")
        self.layout("0")
        got = json.dumps(self.collect())
        self.assertEqual(got, json.dumps({
            "at": NOW, "fiveHour": {"pct": 10, "resetsAt": NOW + 3600}, "sevenDay": {"pct": 20, "resetsAt": NOW + 3600},
            "ageSec": 0, "profile": "personal", "configDir": self.home,
            "codex": {"at": NOW, "ageSec": 0, "codexHome": "/elsewhere/personal", "plan": "",
                      "windows": [{"pct": 40, "resetsAt": NOW + 3600, "windowMins": 300},
                                  {"pct": 50, "resetsAt": NOW + 3600, "windowMins": 10080}],
                      "fiveHour": {"pct": 40, "resetsAt": NOW + 3600},
                      "sevenDay": {"pct": 50, "resetsAt": NOW + 3600}},
            "contours": [
                {"at": NOW, "fiveHour": {"pct": 10, "resetsAt": NOW + 3600},
                 "sevenDay": {"pct": 20, "resetsAt": NOW + 3600}, "ageSec": 0, "profile": "personal",
                 "configDir": self.home,
                 "codex": {"at": NOW, "ageSec": 0, "codexHome": "/elsewhere/personal", "plan": "",
                           "windows": [{"pct": 40, "resetsAt": NOW + 3600, "windowMins": 300},
                                       {"pct": 50, "resetsAt": NOW + 3600, "windowMins": 10080}],
                           "fiveHour": {"pct": 40, "resetsAt": NOW + 3600},
                           "sevenDay": {"pct": 50, "resetsAt": NOW + 3600}}},
                {"at": NOW, "fiveHour": {"pct": 30, "resetsAt": NOW + 3600}, "ageSec": 0, "profile": "work",
                 "configDir": self.work}]}))
        self.layout("1")
        laid_out = self.collect()
        self.assertEqual(json.dumps(laid_out["contours"]), json.dumps(json.loads(got)["contours"]),
                         "the rows of the contours change on a root of the panel's own")
        self.assertEqual([(row["agent"], row["account"]) for row in laid_out["accounts"]],
                         [("claude", "one"), ("codex", "one")])

    def test_the_history_of_a_contour_outlives_the_accounts(self):
        os.makedirs(self.state)
        with open(self.history, "w", encoding="utf-8") as f:
            json.dump([{"key": ["work", "claude", "fiveHour"], "resetsAt": NOW + 3600,
                        "samples": [[NOW - 1200, 10], [NOW - 600, 20]]}], f)
        self.claude(NOW, 30, home=self.work)
        self.claude(NOW - 1200, 50, home=self.homes["claude", "one"])
        self.collect()
        self.claude(NOW, 51, home=self.homes["claude", "one"])
        got = self.collect()
        self.assertEqual(got["contours"][0]["fiveHour"]["forecast"]["pace"], 60,
                         "the history the contour had before the accounts is lost")
        self.assertNotIn("forecast", self.accounts(got)["claude", "one"]["fiveHour"],
                         "an account forecasts from the samples of its contour")
        with open(self.history, encoding="utf-8") as f:
            keys = sorted(tuple(row["key"]) for row in json.load(f))
        self.assertEqual(keys, [("work", "claude", "fiveHour"), ("work", "claude", "one", "fiveHour")])


class AgyQuota(unittest.TestCase):
    """agy's quota of the Gemini models: one for the host's sign-in, shown wherever agy runs on it."""

    claude = Forecast.claude
    collect = Forecast.collect
    layout = AccountLimits.layout

    def setUp(self):
        AccountLimits.setUp(self)
        self.enterContext(patch.dict(os.environ, {contours.AGENTS_ENV: ""}))
        for contour, account in (("work", "gem"), ("lab", "g1"), ("lab", "g2")):
            home = os.path.join(self.panel, "contours", contour, "agy", "accounts", account)
            os.makedirs(home)
            self.homes["agy", contour, account] = home
        self.agy_dir = os.path.join(self.root, "run", "aacpanel-stream", "agy-limits")
        os.makedirs(self.agy_dir)

    def poll(self, at, five=60, seven=25, signed_in=True, reset=NOW + 3600):
        data = {"at": at, "signedIn": signed_in}
        if signed_in:
            data.update({"fiveHour": {"pct": five, "resetsAt": reset}, "sevenDay": {"pct": seven, "resetsAt": reset + 86400}})
        with open(os.path.join(self.agy_dir, "host.json"), "w", encoding="utf-8") as f:
            json.dump(data, f)

    def gemini(self, got):
        return {row["profile"]: row.get("gemini") for row in got["contours"]}

    def agy(self, got):
        return {(row["profile"], row["account"]): row for row in got["accounts"] if row["agent"] == "agy"}

    def test_the_quota_reaches_the_personal_contour_and_every_contour_with_a_home_of_agy(self):
        self.claude(NOW, 10, seven=20)
        self.claude(NOW, 30, home=self.work)
        self.poll(NOW - 90)
        got = self.collect()
        block = {"at": NOW - 90, "ageSec": 90, "signIn": "host", "fiveHour": {"pct": 60, "resetsAt": NOW + 3600},
                 "sevenDay": {"pct": 25, "resetsAt": NOW + 3600 + 86400}}
        self.assertEqual(self.gemini(got), {"personal": block, "work": block, "lab": block})
        lab = next(row for row in got["contours"] if row["profile"] == "lab")
        self.assertEqual(sorted(lab), ["gemini", "profile"], "a contour with homes of agy alone gets a row of its own")
        self.assertEqual(got["gemini"], block, "the head is the personal contour's row")
        rows = self.agy(got)
        self.assertEqual(sorted(rows), [("lab", "g1"), ("lab", "g2"), ("work", "gem")])
        for (contour, account), row in rows.items():
            self.assertEqual(row, {"profile": contour, "agent": "agy", "account": account,
                                   "configDir": self.homes["agy", contour, account], **block})

    def test_a_window_whose_reset_has_come_stands_at_nothing_used(self):
        self.poll(NOW - 7200, reset=NOW - 60)
        got = self.collect()
        self.assertEqual(self.gemini(got)["personal"]["fiveHour"], {"pct": 0, "resetsAt": None})
        self.assertEqual(self.agy(got)["work", "gem"]["fiveHour"], {"pct": 0, "resetsAt": None})

    def test_the_windows_of_agy_are_forecast_apart_from_claudes(self):
        for i, at in enumerate((NOW - 1200, NOW - 600, NOW)):
            self.claude(at, 10, seven=20)
            self.poll(at, five=30 + i * 10)
            got = self.collect(at)
        self.assertEqual(self.gemini(got)["personal"]["fiveHour"]["forecast"]["pace"], 60)
        self.assertEqual(got["contours"][0]["fiveHour"]["forecast"]["pace"], 0, "claude's flat five hours took agy's pace")
        for row in self.agy(got).values():
            self.assertEqual(row["fiveHour"]["forecast"]["pace"], 60, row["account"])

    def test_a_host_signed_out_of_agy_or_never_polled_shows_no_quota(self):
        self.claude(NOW, 10, seven=20)
        for name, poll in (("never polled", lambda: None), ("signed out", lambda: self.poll(NOW, signed_in=False))):
            with self.subTest(name):
                poll()
                got = self.collect()
                self.assertEqual(self.gemini(got), {"personal": None})
                self.assertEqual(self.agy(got), {})

    def test_a_host_that_does_not_serve_agy_shows_no_quota(self):
        self.claude(NOW, 10, seven=20)
        self.poll(NOW)
        os.environ[contours.AGENTS_ENV] = "claude,codex"
        got = self.collect()
        self.assertEqual(self.gemini(got), {"personal": None})
        self.assertEqual(self.agy(got), {})

    def sign_ins(self):
        return {(row["profile"], row["account"]): (row["signedIn"], row["who"])
                for row in contours.sign_ins() if row["agent"] == "agy"}

    def test_every_home_of_agy_has_the_sign_in_of_the_host(self):
        self.assertEqual(self.sign_ins(), {}, "before the first poll a home of agy reads as signed out")
        claude = [row for row in contours.sign_ins() if row["agent"] == "claude"]
        self.assertEqual(len(claude), 2, "the homes of claude are read as they were")
        self.poll(NOW, signed_in=False)
        self.assertEqual(self.sign_ins(), {("work", "gem"): (False, ""), ("lab", "g1"): (False, ""),
                                           ("lab", "g2"): (False, "")})
        self.poll(NOW)
        self.assertEqual(set(self.sign_ins().values()), {(True, "")})


class CodexSignIn(unittest.TestCase):
    layout = AccountLimits.layout

    def setUp(self):
        AccountLimits.setUp(self)
        self.enterContext(patch.dict(os.environ, {contours.AGENTS_ENV: ""}))

    def _write_auth(self, path):
        with open(path, "w", encoding="utf-8") as f:
            f.write("{}")

    def test_codex_sign_in_identifies_shared_auth_json(self):
        shared_dir = os.path.join(self.root, "codex-shared")
        peer_dir = os.path.join(self.root, "codex-peer")
        solo_dir = os.path.join(self.root, "codex-solo")
        empty_dir = os.path.join(self.root, "codex-empty")
        for d in (shared_dir, peer_dir, solo_dir, empty_dir):
            os.makedirs(d)
        shared_auth = os.path.join(shared_dir, "auth.json")
        self._write_auth(shared_auth)
        os.symlink(shared_auth, os.path.join(peer_dir, "auth.json"))
        os.symlink(shared_auth, os.path.join(self.homes["codex", "one"], "auth.json"))
        self._write_auth(os.path.join(solo_dir, "auth.json"))

        shared = collected.codex_block({"at": NOW, "codexHome": shared_dir}, NOW)
        peer = collected.codex_block({"at": NOW, "codexHome": peer_dir}, NOW)
        acct = collected.codex_block({"at": NOW, "codexHome": "/ignored/path"}, NOW, home=self.homes["codex", "one"])
        solo = collected.codex_block({"at": NOW, "codexHome": solo_dir}, NOW)
        empty = collected.codex_block({"at": NOW, "codexHome": empty_dir}, NOW)

        self.assertEqual(len(shared["signIn"]), 16)
        self.assertNotIn(shared_dir, shared["signIn"])
        self.assertNotIn("auth.json", shared["signIn"])
        int(shared["signIn"], 16)
        self.assertEqual(peer["signIn"], shared["signIn"])
        self.assertEqual(acct["signIn"], shared["signIn"])
        self.assertNotEqual(solo["signIn"], shared["signIn"])
        self.assertNotIn("signIn", empty)


if __name__ == "__main__":
    unittest.main()
