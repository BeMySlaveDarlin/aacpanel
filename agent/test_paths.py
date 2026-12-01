import ast
import json
import os
import pathlib
import unittest
from unittest.mock import patch

import test_barrier  # noqa: F401
import paths


class PathEnvironment(unittest.TestCase):
    def setUp(self):
        self.home = self.enterContext(test_barrier.tmp_dir())
        environment = {k: v for k, v in os.environ.items()
                       if not k.startswith(("AACP_", "XDG_")) or k == test_barrier.TMPDIR_VAR}
        environment["HOME"] = self.home
        self.enterContext(patch.dict(os.environ, environment, clear=True))


class StateDir(PathEnvironment):

    def test_default_matches_what_was_hardcoded(self):
        os.environ.pop("AACP_STATE_DIR", None)
        self.assertEqual(paths.state("state.json"), "/var/lib/aacpanel/state.json")

    def test_env_moves_every_file(self):
        os.environ["AACP_STATE_DIR"] = "/srv/state/aacpanel"
        self.assertEqual(paths.state("asked.json"), "/srv/state/aacpanel/asked.json")
        self.assertEqual(paths.state("chat"), "/srv/state/aacpanel/chat")

    def test_nobody_keeps_own_copy_of_the_path(self):
        here = pathlib.Path(__file__).parent
        bad = []
        for path in sorted(here.glob("*.py")):
            if path.name == "paths.py" or path.name.startswith("test_"):
                continue
            tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
            for node in ast.walk(tree):
                if isinstance(node, ast.Constant) and isinstance(node.value, str):
                    if node.value.startswith(paths.DEFAULT_STATE_DIR):
                        bad.append("%s:%d %r" % (path.name, node.lineno, node.value))
        self.assertEqual(bad, [], "the state directory path is hardcoded around paths.state()")


class Layouts(PathEnvironment):
    def test_shared_path_table(self):
        fixture = pathlib.Path(__file__).resolve().parents[1] / "internal/hostpaths/testdata/layouts.json"
        cases = json.loads(fixture.read_text(encoding="utf-8"))
        for case in cases:
            with self.subTest(case["name"]), test_barrier.tmp_dir() as home:
                environment = {k: v for k, v in os.environ.items()
                               if not k.startswith(("AACP_", "XDG_")) or k == test_barrier.TMPDIR_VAR}
                expand = lambda value: value.replace("${home}", home)
                environment.update({k: expand(v) for k, v in case["env"].items()})
                environment["HOME"] = home
                with patch.dict(os.environ, environment, clear=True):
                    if case["marker"] is not None:
                        os.makedirs(paths.root())
                        pathlib.Path(paths.root(), "layout").write_text(case["marker"], encoding="utf-8")
                    self.assertEqual(paths.layout(), case["layout"])
                    got = {"root": paths.root(), "host": paths.state_dir(),
                           "host_env": paths.host_env(), "tls_answers": paths.tls_answers(),
                           "lego": paths.lego_dir(), "state": paths.executor_state_dir(),
                           "stream": paths.stream_dir(), "files": paths.files_dir(),
                           "cache": paths.cache_dir(), "install": paths.install_dir(),
                           "install_cache": paths.install_cache_dir(), "executor": paths.executor()}
                    want = {k: expand(v) for k, v in case["want"].items()}
                    self.assertEqual(got, want)
                    import held
                    import observers
                    import sessionfile
                    from chat import uploads
                    from sesstate import artifacts
                    self.assertEqual(held.kept_dir(), want["stream"])
                    self.assertEqual(observers.observers_dir(), os.path.join(want["state"], "observers"))
                    self.assertEqual(sessionfile.state_dir("roles"), os.path.join(want["state"], "roles"))
                    self.assertEqual(artifacts.secrets_dir(), os.path.join(want["state"], "secrets"))
                    self.assertEqual(uploads.files_dir(), want["files"])

    def test_brief_guide_stays_outside_the_root(self):
        legacy = paths.brief_guide()
        os.makedirs(paths.root())
        pathlib.Path(paths.root(), "layout").write_text("1\n", encoding="utf-8")
        self.assertEqual(paths.layout(), 1)
        self.assertEqual(paths.brief_guide(), legacy)
        self.assertEqual(legacy, os.path.join(self.home, ".config", "aacpanel", "brief-guide.md"))

    def test_directory_is_not_a_marker(self):
        os.makedirs(os.path.join(paths.root(), "layout"))
        self.assertEqual(paths.layout(), 0)

    def test_resolving_creates_nothing(self):
        paths.state_dir()
        paths.executor_state_dir()
        paths.stream_dir()
        paths.files_dir()
        paths.host_env()
        paths.tls_answers()
        paths.lego_dir()
        paths.brief_guide()
        paths.cache_dir()
        paths.install_dir()
        paths.install_cache_dir()
        paths.executor()
        self.assertEqual(os.listdir(self.home), [])


if __name__ == "__main__":
    unittest.main()
