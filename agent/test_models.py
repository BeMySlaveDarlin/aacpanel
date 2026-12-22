#!/usr/bin/env python3
import http.client
import json
import os
import shutil
import socket
import sys
import unittest
import urllib.request
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import archive  # noqa: E402
import contours  # noqa: E402
import models  # noqa: E402
import paths  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))
# The menu as the holder writes it (internal/stream/catalog_test.go reads the
# same sample): where it lies for a config directory and what it holds.
SAMPLE = os.path.join(HERE, "..", "internal", "stream", "testdata", "catalog.json")

TOKEN = "sk-ant-oat01-secret-subscription-token"


class Base(unittest.TestCase):
    def setUp(self):
        self.root = test_barrier.tmp_path(prefix="models-")
        self.addCleanup(shutil.rmtree, self.root, True)

        self.home = os.path.join(self.root, ".claude")
        os.makedirs(self.home)
        self.reg = os.path.join(self.root, "registry.conf")

        for name in ("HOME", "REGISTRY"):
            self.addCleanup(setattr, contours, name, getattr(contours, name))
        contours.HOME = self.home
        contours.REGISTRY = self.reg
        env = mock.patch.dict(os.environ, {"XDG_STATE_HOME": os.path.join(self.root, "state")})
        env.start()
        self.addCleanup(env.stop)

    def contour(self, name="work"):
        d = os.path.join(self.root, name)
        os.makedirs(d, exist_ok=True)
        with open(self.reg, "a", encoding="utf-8") as f:
            f.write(f"{name} | /opt/{name} | {d} | {d}/token\n")
        return d

    def keep(self, config_dir, body):
        path = models.path_of(config_dir)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            f.write(body if isinstance(body, str) else json.dumps(body))

    def rows(self):
        return {c["profile"]: c for c in models.catalog()["contours"]}


MENU = {"at": 1797953291, "models": [
    {"value": "opus", "id": "claude-opus-5-5", "name": "Opus 5.5", "description": "Most capable for ambitious work"},
    {"value": "claude-fable-5-1", "id": "claude-fable-5-1", "name": "Fable 5.1"},
    {"value": "haiku", "id": "claude-haiku-4-5-20251001", "name": "Haiku 4.5"},
]}


class Catalog(Base):
    def test_the_menu_is_read_where_the_holder_keeps_it(self):
        with open(SAMPLE, encoding="utf-8") as f:
            sample = json.load(f)
        self.assertEqual(os.path.relpath(models.path_of(sample["configDir"]), paths.stream_dir()), sample["path"],
                         "the collector looks for the menu where the holder does not keep it")
        self.keep(sample["configDir"], sample["file"])
        self.assertEqual(models.menu(sample["configDir"]), {"at": sample["at"], "models": sample["collected"]})

    def test_a_contour_has_the_menu_of_its_account(self):
        self.keep(self.home, MENU)
        row = self.rows()["personal"]
        self.assertEqual(row["state"], "ok")
        self.assertEqual(row["at"], 1797953291)
        self.assertEqual([(m["value"], m["id"]) for m in row["models"]],
                         [("opus", "claude-opus-5-5"), ("claude-fable-5-1", "claude-fable-5-1"),
                          ("haiku", "claude-haiku-4-5-20251001")], "the order of claude's menu was not kept")
        self.assertEqual(row["models"][0]["window"], 1_000_000)
        self.assertEqual(row["models"][2]["window"], 200_000)

    def test_each_contour_reads_its_own_account(self):
        work = self.contour()
        self.keep(work, {"at": 5, "models": [{"value": "sonnet", "id": "claude-sonnet-5", "name": "Sonnet 5"}]})
        rows = self.rows()
        self.assertEqual(rows["personal"], {"profile": "personal", "state": "unknown"},
                         "a contour none of whose sessions has run on the stream has a menu")
        self.assertEqual([m["id"] for m in rows["work"]["models"]], ["claude-sonnet-5"])

    def test_a_home_reached_through_a_link_is_one_account(self):
        real = os.path.join(self.root, "account")
        os.makedirs(real)
        link = os.path.join(self.root, "linked")
        os.symlink(real, link)
        self.keep(real, MENU)
        self.assertIsNotNone(models.menu(link), "the menu of a home is not found by a path through a link")

    def test_a_broken_file_is_no_menu(self):
        for body in ("not json", "[]", '{"models": {}}', '{"models": [{"value": "opus"}, 7]}', '{"models": []}'):
            with self.subTest(body=body):
                self.keep(self.home, body)
                self.assertEqual(self.rows()["personal"], {"profile": "personal", "state": "unknown"})


class Offline(Base):
    """The collector asks nobody which models an account has: claude alone
    talks to Anthropic. A sign-in and the list of the old way are on the disk,
    and any connection fails the test."""

    def test_the_catalog_asks_nobody_and_reads_no_old_list(self):
        work = self.contour()
        for config_dir in (self.home, work):
            with open(os.path.join(config_dir, ".credentials.json"), "w", encoding="utf-8") as f:
                json.dump({"claudeAiOauth": {"accessToken": TOKEN}}, f)
        old = {"contours": {"personal": {"at": 1, "models": [{"id": "claude-opus-5", "window": 1_000_000}]}}}
        cache = paths.state("models.json")
        with open(cache, "w", encoding="utf-8") as f:
            json.dump(old, f)
        self.addCleanup(os.remove, cache)
        self.keep(work, MENU)

        asked = []

        def refuse(*args, **kwargs):
            asked.append(args[:2])
            raise AssertionError("the collector went to the network for the models")

        with mock.patch.object(socket.socket, "connect", refuse), \
                mock.patch.object(socket, "create_connection", refuse), \
                mock.patch.object(socket, "getaddrinfo", refuse), \
                mock.patch.object(http.client.HTTPConnection, "connect", refuse), \
                mock.patch.object(urllib.request, "urlopen", refuse):
            rows = {c["profile"]: c for c in models.catalog()["contours"]}
            limit, known = models.limit_for("claude-opus-5-5")

        self.assertEqual(asked, [])
        self.assertEqual(rows["personal"], {"profile": "personal", "state": "unknown"},
                         "the list of the old way stood in for the menu of an account")
        self.assertEqual(rows["work"]["state"], "ok")
        self.assertEqual((limit, known), (1_000_000, True))
        self.assertNotIn(TOKEN, json.dumps(rows))


class Windows(unittest.TestCase):
    def test_the_models_claude_offers_have_their_windows(self):
        for model, window in (
            ("claude-opus-5-6", 1_000_000), ("claude-opus-5-5", 1_000_000), ("claude-opus-5", 1_000_000),
            ("claude-fable-5-2", 1_000_000), ("claude-fable-5-1", 1_000_000), ("claude-fable-5", 1_000_000),
            ("claude-sonnet-5-6", 1_000_000), ("claude-sonnet-5-5", 1_000_000), ("claude-sonnet-5", 1_000_000),
            ("claude-haiku-5-5", 1_000_000),
            ("claude-opus-4-8", 1_000_000), ("claude-opus-4-7", 1_000_000), ("claude-opus-4-6", 1_000_000),
            ("claude-sonnet-4-6", 1_000_000),
            ("claude-opus-4-5-20251101", 200_000), ("claude-sonnet-4-5-20250929", 200_000),
            ("claude-haiku-4-5-20251001", 200_000),
            ("claude-opus-5-5[1m]", 1_000_000), ("claude-sonnet-5[1m]", 1_000_000),
        ):
            with self.subTest(model=model):
                self.assertEqual(models.limit_for(model), (window, True))

    def test_a_model_the_table_does_not_name_is_not_known(self):
        self.assertEqual(archive.limit_for("something-of-our-own"), (archive.DEFAULT_LIMIT_TOKENS, False))
        self.assertEqual(archive.limit_for(""), (archive.DEFAULT_LIMIT_TOKENS, False))


if __name__ == "__main__":
    unittest.main()
