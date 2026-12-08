import importlib
import os
import shutil
import sys
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import contours  # noqa: E402
import projects  # noqa: E402


class Scan(unittest.TestCase):
    def setUp(self):
        self.tmp = test_barrier.tmp_path(prefix="projects-")
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.root = os.path.join(self.tmp, "proj")
        os.makedirs(self.root)
        self.home = os.path.join(self.tmp, ".claude")
        os.makedirs(os.path.join(self.home, "projects"))
        self.reg = os.path.join(self.tmp, "registry.conf")
        for mod, name in ((contours, "HOME"), (contours, "REGISTRY"),
                          (projects, "SCAN_ROOTS")):
            self.addCleanup(setattr, mod, name, getattr(mod, name))
        contours.HOME = self.home
        contours.REGISTRY = self.reg
        projects.SCAN_ROOTS = self.root

    def mk(self, *parts, file=None):
        path = os.path.join(self.root, *parts)
        os.makedirs(path, exist_ok=True)
        if file:
            with open(os.path.join(path, file), "w", encoding="utf-8") as f:
                f.write("")
        return path

    def kinds(self):
        return {d["path"]: d["kind"] for d in projects.scan()["dirs"]}

    def test_a_marker_on_disk_makes_a_directory_a_project(self):
        git = self.mk("Labs", "site", ".git")
        site = os.path.dirname(git)
        wt = self.mk("Beta", "wt", file=".git")
        mon = self.mk("Beta", "service", "aacpanel", file="CLAUDE.md")
        dot = os.path.dirname(self.mk("Beta", "dot", ".claude"))
        self.mk("Labs", "site", "sub", ".git")

        kinds = self.kinds()
        for path in (site, wt, mon, dot):
            self.assertEqual(kinds.get(path), "project", path)
        self.assertNotIn(os.path.join(site, "sub"), kinds)
        self.assertEqual(kinds.get(os.path.join(self.root, "Beta", "service")), "folder")

    def test_the_flags_say_what_the_directory_was_recognised_by(self):
        git = os.path.dirname(self.mk("Labs", "site", ".git"))
        site = self.mk("Demo", "site.example")
        os.makedirs(os.path.join(self.home, "projects", projects.slug(site)))

        rows = {d["path"]: d for d in projects.scan()["dirs"]}
        self.assertTrue(rows[git]["git"])
        self.assertFalse(rows[git]["claude"])
        self.assertEqual(rows[site]["kind"], "project",
                         "a transcripts directory is no worse a marker than .git: claude has already been run there")
        self.assertTrue(rows[site]["claude"])
        self.assertFalse(rows[site]["git"])

    def test_a_git_worktree_names_its_main_checkout(self):
        main = os.path.dirname(self.mk("Beta", "shop", ".git"))
        admin = self.mk("Beta", "shop", ".git", "worktrees", "shop-fix")
        with open(os.path.join(admin, "commondir"), "w", encoding="utf-8") as f:
            f.write("../..\n")
        sister = self.mk("Beta", "shop-fix")
        with open(os.path.join(sister, ".git"), "w", encoding="utf-8") as f:
            f.write(f"gitdir: {admin}\n")
        broken = self.mk("Beta", "orphan")
        with open(os.path.join(broken, ".git"), "w", encoding="utf-8") as f:
            f.write("gitdir: /nowhere/.git/worktrees/orphan\n")

        rows = {d["path"]: d for d in projects.scan()["dirs"]}
        self.assertEqual(rows[sister].get("worktreeOf"), main,
                         "a session in the worktree could not find the project of its repository")
        self.assertNotIn("worktreeOf", rows[main], "the main checkout is not a worktree of itself")
        self.assertNotIn("worktreeOf", rows[broken], "a worktree whose repository is gone names nothing")

    def test_a_directory_deep_in_a_worktree_names_the_main_checkout(self):
        main = os.path.dirname(self.mk("Beta", "shop", ".git"))
        admin = self.mk("Beta", "shop", ".git", "worktrees", "shop-fix")
        with open(os.path.join(admin, "commondir"), "w", encoding="utf-8") as f:
            f.write("../..\n")
        sister = self.mk("Beta", "shop-fix")
        with open(os.path.join(sister, ".git"), "w", encoding="utf-8") as f:
            f.write(f"gitdir: {admin}\n")
        deep = self.mk("Beta", "shop-fix", "web", "src")
        inside = self.mk("Beta", "shop", "web")
        plain = self.mk("Beta", "notes")

        self.assertEqual(projects.checkout_of(deep), main,
                         "usage of a session deep in the worktree lands outside the map")
        self.assertEqual(projects.checkout_of(sister + "/"), main)
        self.assertEqual(projects.checkout_of(inside), "",
                         "a directory of the repository itself is not a worktree of it")
        self.assertEqual(projects.checkout_of(plain), "")
        self.assertEqual(projects.checkout_of(os.path.join(sister, "gone", "away")), main,
                         "a directory that no longer exists is still inside its worktree")
        self.assertEqual(projects.checkout_of("relative/path"), "")
        self.assertEqual(projects.checkout_of(""), "")

    def test_slug_repeats_the_rule_of_claude(self):
        self.assertEqual(projects.slug("/srv/proj/web-shop.example"), "-srv-proj-web-shop-example")
        self.assertEqual(projects.slug("/home/u/.cache"), "-home-u--cache")

    def test_hidden_directories_and_dependencies_are_skipped(self):
        self.mk("Beta", ".hidden", "x", ".git")
        self.mk("Beta", "node_modules", "dep", ".git")
        self.mk("Beta", "vendor", "lib", ".git")
        kinds = self.kinds()
        for name in (".hidden", "node_modules", "vendor"):
            self.assertFalse(any(f"/{name}/" in p or p.endswith(f"/{name}") for p in kinds),
                             f"{name} got into the walk: {sorted(kinds)}")

    def test_a_symlink_is_visible_but_not_followed(self):
        target = os.path.dirname(self.mk("Labs", "site", ".git"))
        link = os.path.join(self.root, "Link")
        os.symlink(target, link)
        kinds = self.kinds()
        self.assertEqual(kinds.get(link), "link")
        self.assertFalse(any(p.startswith(link + "/") for p in kinds))

    def test_the_depth_is_limited(self):
        self.mk("a", "b", "c", "d", "e", ".git")
        self.mk("a", "b", "c", "p", ".git")
        kinds = self.kinds()
        self.assertEqual(kinds.get(os.path.join(self.root, "a", "b", "c")), "folder")
        self.assertEqual(kinds.get(os.path.join(self.root, "a", "b", "c", "p")), "project")
        self.assertNotIn(os.path.join(self.root, "a", "b", "c", "d"), kinds)
        self.assertNotIn(os.path.join(self.root, "a", "b", "c", "d", "e"), kinds)

    def test_roots_from_the_environment_and_from_the_registry(self):
        other = os.path.join(self.tmp, "work")
        os.makedirs(os.path.join(other, "site", ".git"))
        gone = os.path.join(self.tmp, "gone")
        with open(self.reg, "w", encoding="utf-8") as f:
            f.write("# profile | prefix | config | token\n"
                    f"work | {other}/ | {self.home} | -\n"
                    f"old | {gone}/ | {self.home} | -\n"
                    f"personal | * | {self.home} | -\n")

        snap = projects.scan()
        self.assertEqual(snap["roots"], [self.root, other, gone],
                         "the registry prefixes come after their own roots, `*` is not a root")
        self.assertEqual({d["path"] for d in snap["dirs"]}, {os.path.join(other, "site")},
                         "a root that does not exist is skipped silently instead of breaking the walk")

    def test_a_root_inside_a_root_is_not_walked_twice(self):
        inner = os.path.join(self.root, "Labs")
        os.makedirs(os.path.join(inner, "site", ".git"))
        with open(self.reg, "w", encoding="utf-8") as f:
            f.write(f"work | {inner}/ | {self.home} | -\n")
        snap = projects.scan()
        self.assertEqual(snap["roots"], [self.root])
        paths = [d["path"] for d in snap["dirs"]]
        self.assertEqual(paths, sorted(set(paths)), "the directories arrived twice")

    def test_the_precedence_of_the_scan_roots(self):
        env = dict(os.environ)
        self.addCleanup(lambda: (os.environ.clear(), os.environ.update(env),
                                 importlib.reload(projects)))
        os.environ.pop("AACP_PROJECT_SCAN", None)
        os.environ.pop("AACP_PROJECT_ROOTS", None)
        self.assertEqual(importlib.reload(projects).SCAN_ROOTS,
                         os.path.expanduser("~"), "without the environment the walk goes over the home directory")

        os.environ["AACP_PROJECT_ROOTS"] = "/srv/proj:/srv/work"
        self.assertEqual(importlib.reload(projects).SCAN_ROOTS,
                         "/srv/proj:/srv/work", "the project roots beat the home directory")

        os.environ["AACP_PROJECT_SCAN"] = "/srv/scan"
        self.assertEqual(importlib.reload(projects).SCAN_ROOTS, "/srv/scan",
                         "its own variable beats the project roots: the walk and the "
                         "permission to open sessions are different questions")

        os.environ["AACP_PROJECT_SCAN"] = "   "
        self.assertEqual(importlib.reload(projects).SCAN_ROOTS, "/srv/proj:/srv/work",
                         "an empty value means 'no answer', not 'nothing to walk'")

    def test_the_home_directory_is_dropped_from_the_project_roots(self):
        env = dict(os.environ)
        self.addCleanup(lambda: (os.environ.clear(), os.environ.update(env),
                                 importlib.reload(projects)))
        os.environ.pop("AACP_PROJECT_SCAN", None)
        os.environ["HOME"] = "/home/u"

        os.environ["AACP_PROJECT_ROOTS"] = "/srv/proj:/home/u"
        self.assertEqual(importlib.reload(projects).SCAN_ROOTS, "/srv/proj",
                         "the home directory stayed among the scan roots — everything ever downloaded goes into the list")

        os.environ["AACP_PROJECT_ROOTS"] = "/home/u/"
        self.assertEqual(importlib.reload(projects).SCAN_ROOTS, "/home/u",
                         "there are no roots besides the home directory — an empty list "
                         "reads as 'I have no projects', and that is worse than a long one")

    def test_an_empty_variable_does_not_mean_walk_everything(self):
        projects.SCAN_ROOTS = ""
        self.assertEqual(projects.roots(), [])
        projects.SCAN_ROOTS = "/"
        self.assertEqual(projects.roots(), [], "the filesystem root is never a scan root")

    def test_the_snapshot_names_the_time_the_roots_and_the_depth(self):
        snap = projects.scan()
        self.assertGreater(snap["at"], 0)
        self.assertEqual(snap["roots"], [self.root])
        self.assertEqual(snap["depth"], projects.DEPTH)
        self.assertEqual(snap["dirs"], [])


class BranchOf(unittest.TestCase):
    """Reading the active git branch directly from .git and HEAD without spawning git."""

    def setUp(self):
        self.tmp = test_barrier.tmp_path(prefix="branch-")
        self.addCleanup(shutil.rmtree, self.tmp, True)
        projects._GITDIR_CACHE.clear()
        projects._HEAD_CACHE.clear()

    def write(self, path, text):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)
        return path

    def test_regular_repo_and_nested_directory(self):
        repo = os.path.join(self.tmp, "shop")
        self.write(os.path.join(repo, ".git", "HEAD"), "ref: refs/heads/feat/worktree-head\n")
        nested = os.path.join(repo, "web", "src")
        os.makedirs(nested)
        # A .git directory with no HEAD is not a repository; the climb continues.
        fake_sub = os.path.join(nested, "sub")
        os.makedirs(os.path.join(fake_sub, ".git"))

        self.assertEqual(projects.branch_of(repo), "feat/worktree-head")
        self.assertEqual(projects.branch_of(nested), "feat/worktree-head")
        self.assertEqual(projects.branch_of(fake_sub), "feat/worktree-head")

    def test_worktree_with_absolute_and_relative_gitdir(self):
        repo = os.path.join(self.tmp, "shop")
        self.write(os.path.join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")

        admin_abs = os.path.join(repo, ".git", "worktrees", "wt-abs")
        self.write(os.path.join(admin_abs, "commondir"), "../..\n")
        self.write(os.path.join(admin_abs, "HEAD"), "ref: refs/heads/fix/abs\n")
        wt_abs = os.path.join(self.tmp, "worktrees", "wt-abs")
        self.write(os.path.join(wt_abs, ".git"), f"gitdir: {admin_abs}\n")
        wt_nested = os.path.join(wt_abs, "pkg", "api")
        os.makedirs(wt_nested)

        admin_rel = os.path.join(repo, ".git", "worktrees", "wt-rel")
        self.write(os.path.join(admin_rel, "commondir"), "../..\n")
        self.write(os.path.join(admin_rel, "HEAD"), "ref: refs/heads/fix/rel\n")
        wt_rel = os.path.join(self.tmp, "wt-rel")
        self.write(os.path.join(wt_rel, ".git"), "gitdir: ../shop/.git/worktrees/wt-rel\n")

        # A broken worktree inside a repository must not fall back to the parent repo's branch.
        broken = os.path.join(repo, ".claude", "worktrees", "broken")
        self.write(os.path.join(broken, ".git"), "gitdir: /nowhere/.git/worktrees/broken\n")

        self.assertEqual(projects.branch_of(wt_abs), "fix/abs")
        self.assertEqual(projects.branch_of(wt_nested), "fix/abs")
        self.assertEqual(projects.branch_of(wt_rel), "fix/rel")
        self.assertEqual(projects.branch_of(broken), "")

    def test_detached_head_returns_short_sha(self):
        repo = os.path.join(self.tmp, "detached")
        self.write(os.path.join(repo, ".git", "HEAD"),
                   "0BC0427C1234567890ABCDEF1234567890ABCDEF\n")
        admin = os.path.join(repo, ".git", "worktrees", "wt")
        self.write(os.path.join(admin, "HEAD"), "deadbeef1234567890abcdef1234567890abcdef\n")
        wt = os.path.join(self.tmp, "wt")
        self.write(os.path.join(wt, ".git"), f"gitdir: {admin}\n")

        self.assertEqual(projects.branch_of(repo), "0bc0427")
        self.assertEqual(projects.branch_of(wt), "deadbee")

    def test_non_git_and_invalid_paths_return_empty(self):
        plain = os.path.join(self.tmp, "notes")
        os.makedirs(plain)
        bad = os.path.join(self.tmp, "corrupt")
        self.write(os.path.join(bad, ".git", "HEAD"), "not-a-branch\n")

        self.assertEqual(projects.branch_of(plain), "")
        self.assertEqual(projects.branch_of(bad), "")
        self.assertEqual(projects.branch_of("relative/path"), "")
        self.assertEqual(projects.branch_of(""), "")

    def test_cache_reuses_unchanged_files_and_invalidates_on_mtime_change(self):
        repo = os.path.join(self.tmp, "cached")
        admin = os.path.join(repo, ".git", "worktrees", "wt")
        head = self.write(os.path.join(admin, "HEAD"), "ref: refs/heads/first\n")
        wt = os.path.join(self.tmp, "wt-cached")
        dotgit = self.write(os.path.join(wt, ".git"), f"gitdir: {admin}\n")

        opened = []
        real_open = open

        def spy(path, mode="r", *args, **kwargs):
            if "r" in mode:
                opened.append(os.path.normpath(str(path)))
            return real_open(path, mode, *args, **kwargs)

        with mock.patch("builtins.open", side_effect=spy):
            self.assertEqual(projects.branch_of(wt), "first")
            self.assertEqual(projects.branch_of(wt), "first")
            self.assertEqual(opened.count(head), 1, "HEAD was re-read even though its stat did not change")
            self.assertEqual(opened.count(dotgit), 1, ".git was re-read even though its stat did not change")

            st = os.stat(head)
            self.write(head, "ref: refs/heads/second\n")
            os.utime(head, ns=(st.st_atime_ns, st.st_mtime_ns + 2_000_000_000))
            self.assertEqual(projects.branch_of(wt), "second")
            self.assertEqual(opened.count(head), 2, "HEAD was not re-read after mtime changed")
            self.assertEqual(opened.count(dotgit), 1, ".git was needlessly re-read when only HEAD changed")

        os.remove(head)
        self.assertEqual(projects.branch_of(wt), "")


if __name__ == "__main__":
    unittest.main()
