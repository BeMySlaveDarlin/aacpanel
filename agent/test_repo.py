import json
import os
import subprocess
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import chat  # noqa: E402
from chat import locate, repo  # noqa: E402


def git(cwd, *args):
    done = subprocess.run(("git", "-C", cwd, *args), capture_output=True)
    if done.returncode != 0:
        raise AssertionError(f"git {args}: {done.stderr.decode()}")
    return done.stdout.decode()


def write(cwd, path, text):
    full = os.path.join(cwd, path)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w") as f:
        f.write(text)
    return full


class Repo(unittest.TestCase):
    def setUp(self):
        self.dir = test_barrier.tmp_path(prefix="repo")
        self.addCleanup(subprocess.run, ("rm", "-rf", self.dir))
        git(self.dir, "init", "-q", "-b", "main")
        git(self.dir, "config", "user.email", "t@example.org")
        git(self.dir, "config", "user.name", "Test")
        write(self.dir, "keep.txt", "one\ntwo\nthree\n")
        write(self.dir, "pkg/mod.go", "package pkg\n")
        git(self.dir, "add", "-A")
        git(self.dir, "commit", "-qm", "first")


class Changes(Repo):
    def test_one_list_holds_the_commits_and_the_working_tree(self):
        # The tree on the screen and the run of diffs under it are the same set
        # of files. Counted twice they come apart, and the file a person taps is
        # not the file they were shown.
        git(self.dir, "checkout", "-qb", "work")
        write(self.dir, "keep.txt", "one\ntwo\nthree\nfour\n")
        git(self.dir, "commit", "-qam", "in a commit")
        write(self.dir, "pkg/mod.go", "package pkg\n\nfunc New() {}\n")
        write(self.dir, "fresh.md", "not tracked at all\n")

        out = repo.changes(self.dir, "main")
        by = {f["path"]: f for f in out["files"]}

        self.assertEqual(out["base"], "main")
        self.assertEqual(out["baseFrom"], "project")
        self.assertEqual(sorted(by), ["fresh.md", "keep.txt", "pkg/mod.go"])
        self.assertEqual(by["keep.txt"]["layer"], "committed",
                         "a file changed only by a commit is marked as not yet committed")
        self.assertEqual(by["pkg/mod.go"]["layer"], "worktree")
        self.assertEqual(by["fresh.md"]["layer"], "worktree")
        self.assertEqual(by["fresh.md"]["status"], "A",
                         "a file git does not know about yet is the most interesting thing in a review")

    def test_a_file_changed_again_after_its_commit_is_not_yet_committed(self):
        # Two layers meet on one file, and the mark has to say what is still
        # unanswered for rather than what happened first.
        git(self.dir, "checkout", "-qb", "work")
        write(self.dir, "keep.txt", "one\ntwo\nthree\nfour\n")
        git(self.dir, "commit", "-qam", "in a commit")
        write(self.dir, "keep.txt", "one\ntwo\nthree\nfour\nfive\n")

        by = {f["path"]: f for f in repo.changes(self.dir, "main")["files"]}
        self.assertEqual(by["keep.txt"]["layer"], "worktree")


class Base(Repo):
    def test_the_project_setting_wins_over_everything_git_knows(self):
        git(self.dir, "checkout", "-qb", "work")
        base, how = repo.base_of(self.dir, "work", "release/2026")
        self.assertEqual((base, how), ("release/2026", "project"))

    def test_without_a_setting_the_branch_says_where_it_points(self):
        git(self.dir, "checkout", "-qb", "work")
        git(self.dir, "branch", "--set-upstream-to=main", "work")
        base, how = repo.base_of(self.dir, "work")
        self.assertEqual((base, how), ("main", "upstream"))

    def test_the_reflog_remembers_what_the_branch_was_created_from(self):
        # Git keeps no record of where a branch came from; this line of the
        # reflog is the closest there is, until it is trimmed.
        git(self.dir, "checkout", "-qb", "feature")
        base, how = repo.base_of(self.dir, "feature")
        self.assertEqual(how, "reflog", f"the base came from {how} instead of the reflog")
        self.assertEqual(base, "main")

    def test_an_upstream_the_trunk_has_outgrown_gives_way_to_the_trunk(self):
        # The upstream was merged into the trunk and the branch was then
        # fast-forwarded onto it: measured from the upstream, every commit the
        # trunk made since would read as the branch's own work.
        git(self.dir, "branch", "pushed")
        write(self.dir, "keep.txt", "one\ntwo\nthree\nfour\n")
        git(self.dir, "commit", "-qam", "on the trunk since")
        git(self.dir, "checkout", "-qb", "work")
        git(self.dir, "branch", "--set-upstream-to=pushed", "work")
        base, how = repo.base_of(self.dir, "work")
        self.assertEqual((base, how), ("main", "trunk"))
        self.assertEqual(repo.changes(self.dir)["files"], [],
                         "a branch standing on the trunk has changed nothing of its own")

    def test_an_upstream_ahead_of_the_trunk_still_measures_the_branch(self):
        git(self.dir, "checkout", "-qb", "work")
        write(self.dir, "keep.txt", "one\ntwo\nthree\nfour\n")
        git(self.dir, "commit", "-qam", "pushed work")
        git(self.dir, "branch", "pushed")
        git(self.dir, "branch", "--set-upstream-to=pushed", "work")
        base, how = repo.base_of(self.dir, "work")
        self.assertEqual((base, how), ("pushed", "upstream"))

    def test_the_trunk_is_the_last_resort_and_says_so(self):
        # A reflog is trimmed by git itself in time, and then there is nothing
        # left to read the parent out of: both journals go, as they would after
        # ninety days.
        git(self.dir, "checkout", "-qb", "orphan")
        for log in (os.path.join(self.dir, ".git", "logs", "refs", "heads", "orphan"),
                    os.path.join(self.dir, ".git", "logs", "HEAD")):
            if os.path.exists(log):
                os.remove(log)
        base, how = repo.base_of(self.dir, "orphan")
        self.assertEqual((base, how), ("main", "trunk"))


class Windows(Repo):
    def test_a_window_asked_for_under_an_old_revision_is_refused(self):
        # A repository under an agent that keeps writing moves between two
        # requests. A window answered from the new state while the list came
        # from the old one is a diff nobody can trust.
        first = repo.changes(self.dir)["rev"]
        window = repo.blob(self.dir, "keep.txt", rev=first)
        self.assertEqual(window["lines"], ["one", "two", "three"])

        write(self.dir, "keep.txt", "one\ntwo\nthree\nfour\n")
        git(self.dir, "add", "-A")
        second = repo.changes(self.dir)["rev"]
        self.assertNotEqual(first, second, "the revision did not move when a tracked file did")

        stale = repo.blob(self.dir, "keep.txt", rev=first)
        self.assertTrue(stale.get("stale"), "a window from an old revision was answered as if nothing moved")
        self.assertEqual(stale["rev"], second, "the refusal does not say which revision to ask again under")


class Revision(Repo):
    def test_an_unstaged_edit_moves_the_revision_and_stales_windows(self):
        first = repo.changes(self.dir)["rev"]
        write(self.dir, "keep.txt", "one\ntwo\nthree\nunstaged\n")
        second = repo.changes(self.dir)["rev"]
        self.assertNotEqual(first, second, "an unstaged edit did not move the revision")

        for name, call in (
            ("blob", lambda rev: repo.blob(self.dir, "keep.txt", rev=rev)),
            ("diff", lambda rev: repo.diff(self.dir, "keep.txt", rev=rev)),
            ("blame", lambda rev: repo.blame(self.dir, "keep.txt", rev=rev)),
        ):
            with self.subTest(op=name):
                stale = call(first)
                self.assertTrue(stale.get("stale"), f"{name} ignored an unstaged edit")
                self.assertEqual(stale["rev"], second)
                fresh = call(second)
                self.assertFalse(fresh.get("stale"), f"{name} rejected the current revision")
                self.assertEqual(fresh["rev"], second)

    def test_a_second_in_place_edit_of_a_dirty_file_moves_the_revision(self):
        full = write(self.dir, "keep.txt", "one\ntwo\nthree\naaaa\n")
        # Step mtime back so a fast same-size rewrite always moves stat metadata.
        t = os.stat(full).st_mtime - 1
        os.utime(full, (t, t))
        first = repo.changes(self.dir)["rev"]
        write(self.dir, "keep.txt", "one\ntwo\nthree\nbbbb\n")
        second = repo.changes(self.dir)["rev"]
        self.assertNotEqual(first, second, "a same-size in-place edit did not move the revision")

        stale = repo.blob(self.dir, "keep.txt", rev=first)
        self.assertTrue(stale.get("stale"))
        self.assertEqual(stale["rev"], second)

    def test_an_untracked_file_edit_moves_the_revision(self):
        full = write(self.dir, "fresh.txt", "alpha\n")
        t = os.stat(full).st_mtime - 1
        os.utime(full, (t, t))
        first = repo.changes(self.dir)["rev"]
        write(self.dir, "fresh.txt", "bravo\n")
        second = repo.changes(self.dir)["rev"]
        self.assertNotEqual(first, second, "editing an untracked file in place did not move the revision")

        stale = repo.blob(self.dir, "fresh.txt", rev=first)
        self.assertTrue(stale.get("stale"))
        self.assertEqual(stale["rev"], second)

    def test_a_chosen_base_shares_the_revision_with_blob_and_blame(self):
        git(self.dir, "branch", "other")
        write(self.dir, "keep.txt", "one\ntwo\nthree\nfour\n")
        git(self.dir, "commit", "-qam", "second")

        rev = repo.changes(self.dir, "other")["rev"]
        for name, out in (
            ("blob", repo.blob(self.dir, "keep.txt", rev=rev)),
            ("blame", repo.blame(self.dir, "keep.txt", rev=rev)),
            ("diff", repo.diff(self.dir, "keep.txt", "other", rev=rev)),
        ):
            with self.subTest(op=name):
                self.assertFalse(out.get("stale"), f"{name} disagreed with changes(base='other') on rev")
                self.assertEqual(out["rev"], rev)

    def test_a_window_is_counted_in_lines(self):
        write(self.dir, "long.txt", "".join(f"line {i}\n" for i in range(1, 101)))
        out = repo.blob(self.dir, "long.txt", first=10, lines=5)
        self.assertEqual(out["lines"], ["line 10", "line 11", "line 12", "line 13", "line 14"])
        self.assertEqual(out["total"], 100)
        self.assertTrue(out["more"])

    def test_a_path_outside_the_working_tree_is_refused(self):
        with self.assertRaises(repo.RepoError):
            repo.blob(self.dir, "../../etc/passwd")
        with self.assertRaises(repo.RepoError):
            repo.blob(self.dir, "/etc/passwd")

    def test_the_key_of_a_file_is_the_one_git_gives_it(self):
        # The service keeps coloured copies under this key, and the key is
        # counted without git so that a directory git does not keep has one too.
        write(self.dir, "keep.txt", "one\ntwo\nthree\nfour\n")
        want = git(self.dir, "hash-object", "keep.txt").strip()
        self.assertEqual(repo.blob(self.dir, "keep.txt")["oid"], want)

    def test_a_binary_file_is_named_rather_than_sent(self):
        with open(os.path.join(self.dir, "bin.dat"), "wb") as f:
            f.write(b"\x7fELF\x00\x00\x00\x00" + b"x" * 200)
        out = repo.blob(self.dir, "bin.dat")
        self.assertTrue(out.get("binary"))
        self.assertNotIn("lines", out)


class BlobSize(Repo):
    def test_a_file_past_the_ceiling_is_refused_without_reading_it(self):
        import builtins
        target = write(self.dir, "huge.txt", "x" * 100)
        was = repo.MAX_BLOB
        repo.MAX_BLOB = 64
        self.addCleanup(setattr, repo, "MAX_BLOB", was)

        bytes_read = 0
        real_open = builtins.open

        class CountingFile:
            def __init__(self, f):
                self._f = f

            def read(self, *args, **kwargs):
                nonlocal bytes_read
                data = self._f.read(*args, **kwargs)
                bytes_read += len(data)
                return data

            def __getattr__(self, name):
                return getattr(self._f, name)

            def __enter__(self):
                self._f.__enter__()
                return self

            def __exit__(self, *args):
                return self._f.__exit__(*args)

        def fake_open(path, *args, **kwargs):
            f = real_open(path, *args, **kwargs)
            if os.path.realpath(path) == os.path.realpath(target):
                return CountingFile(f)
            return f

        builtins.open = fake_open
        self.addCleanup(setattr, builtins, "open", real_open)

        out = repo.blob(self.dir, "huge.txt")
        self.assertTrue(out.get("tooBig"))
        self.assertEqual(out["size"], 100)
        self.assertNotIn("oid", out)
        self.assertNotIn("lines", out)
        self.assertEqual(bytes_read, 0, f"oversized file read {bytes_read} bytes before refusal")

    def test_a_readable_file_is_opened_and_read_once(self):
        import builtins
        target = os.path.join(self.dir, "keep.txt")
        want_oid = git(self.dir, "hash-object", "keep.txt").strip()
        opens = 0
        real_open = builtins.open

        def fake_open(path, *args, **kwargs):
            nonlocal opens
            if os.path.realpath(path) == os.path.realpath(target):
                opens += 1
            return real_open(path, *args, **kwargs)

        builtins.open = fake_open
        self.addCleanup(setattr, builtins, "open", real_open)

        out = repo.blob(self.dir, "keep.txt")
        self.assertEqual(opens, 1, f"blob opened keep.txt {opens} times instead of once")
        self.assertEqual(out["lines"], ["one", "two", "three"])
        self.assertEqual(out["oid"], want_oid)

    def test_a_file_at_the_ceiling_is_read_and_one_byte_over_is_refused(self):
        write(self.dir, "exact.txt", "a" * 64)
        write(self.dir, "over.txt", "a" * 65)
        was = repo.MAX_BLOB
        repo.MAX_BLOB = 64
        self.addCleanup(setattr, repo, "MAX_BLOB", was)

        exact = repo.blob(self.dir, "exact.txt")
        self.assertFalse(exact.get("tooBig"))
        self.assertEqual(exact["size"], 64)
        self.assertEqual(exact["lines"], ["a" * 64])

        over = repo.blob(self.dir, "over.txt")
        self.assertTrue(over.get("tooBig"))
        self.assertEqual(over["size"], 65)
        self.assertNotIn("oid", over)


class Tree(Repo):
    def test_a_directory_shows_what_git_does_not_know_about(self):
        write(self.dir, "pkg/new.go", "package pkg\n")
        names = {e["name"]: e for e in repo.tree(self.dir, "pkg")["entries"]}
        self.assertIn("mod.go", names)
        self.assertIn("new.go", names)
        self.assertTrue(names["new.go"].get("untracked"))

    def test_the_git_directory_is_not_part_of_the_tree(self):
        names = [e["name"] for e in repo.tree(self.dir)["entries"]]
        self.assertNotIn(".git", names)


class Find(Repo):
    def test_a_name_finds_the_file_wherever_it_sits(self):
        # The point of finding by name: the file is known and where it sits is
        # not. A search that only looks in one directory answers the question
        # the tree already answers.
        write(self.dir, "deep/down/here/mod.go", "package here\n")
        paths = repo.find(self.dir, "mod.go")["paths"]
        self.assertIn("pkg/mod.go", paths)
        self.assertIn("deep/down/here/mod.go", paths)

    def test_find_scoped_to_a_folder_stays_inside_it(self):
        write(self.dir, "deep/down/here/mod.go", "package here\n")
        out = repo.find(self.dir, "mod.go", "deep/down")
        self.assertEqual(out["paths"], ["deep/down/here/mod.go"])
        self.assertEqual(out["path"], "deep/down")
        with self.assertRaises(repo.RepoError):
            repo.find(self.dir, "mod.go", "pkg/mod.go")
        with self.assertRaises(repo.RepoError):
            repo.find(self.dir, "mod.go", "../outside")

    def test_what_git_does_not_know_about_is_found_too(self):
        # A file written a minute ago is the most interesting one in a review,
        # and a search that skips it sends a person walking the tree by hand.
        write(self.dir, "fresh.txt", "new\n")
        self.assertIn("fresh.txt", repo.find(self.dir, "fresh")["paths"])

    def test_a_match_in_the_name_comes_before_a_match_in_the_path(self):
        # What is typed is a name. A directory that happens to carry the same
        # letters is an answer, but never the first one — and it wins on every
        # other measure here: its path is the shorter of the two.
        write(self.dir, "mod/a.go", "package a\n")
        write(self.dir, "pkg/deep/mod.go", "package deep\n")
        paths = repo.find(self.dir, "mod")["paths"]
        self.assertIn("mod/a.go", paths)
        named = [p for p in paths if os.path.basename(p).startswith("mod")]
        self.assertEqual(len(named), 2)
        self.assertLess(max(paths.index(p) for p in named), paths.index("mod/a.go"))

    def test_an_empty_search_answers_with_an_empty_list(self):
        # Not with everything: an empty box is a box nobody has typed in yet,
        # and answering it with the whole repository is a list nobody reads.
        out = repo.find(self.dir, "   ")
        self.assertEqual(out["paths"], [])
        self.assertEqual(out["total"], 0)

    def test_the_answer_says_it_is_a_list_even_when_nothing_matched(self):
        # A screen reads the length of what comes back. A missing list is not
        # an empty one: it dies in the middle of drawing.
        out = repo.find(self.dir, "nothing-here-carries-this")
        self.assertEqual(out["paths"], [])
        self.assertFalse(out["cut"])


class Commits(Repo):
    def test_a_commit_names_the_conversation_it_was_written_in(self):
        # The tie is not a guess: a session leaves its own name in a trailer,
        # and that name is the address of the conversation.
        write(self.dir, "keep.txt", "one\ntwo\nthree\nfour\n")
        git(self.dir, "commit", "-qam",
            "a change\n\nClaude-Session: https://claude.ai/code/session_01abc")
        sha = git(self.dir, "rev-parse", "HEAD").strip()

        out = repo.commit(self.dir, sha)
        self.assertEqual(out["session"], "https://claude.ai/code/session_01abc")
        self.assertEqual(out["subject"], "a change")

    def test_a_commit_written_by_hand_carries_no_conversation(self):
        # Most commits have no trailer, and inventing one would tie a line of
        # code to a conversation that never touched it.
        write(self.dir, "keep.txt", "one\ntwo\n")
        git(self.dir, "commit", "-qam", "by hand")
        out = repo.commit(self.dir, git(self.dir, "rev-parse", "HEAD").strip())
        self.assertEqual(out["session"], "")

    def test_a_name_that_is_not_a_commit_is_turned_away(self):
        with self.assertRaises(repo.RepoError):
            repo.commit(self.dir, "HEAD; rm -rf /")


class Plain(unittest.TestCase):
    def setUp(self):
        self.dir = test_barrier.tmp_path(prefix="plain")
        self.addCleanup(subprocess.run, ("rm", "-rf", self.dir))
        write(self.dir, "notes.md", "a shelf of notes, not a repository\n")


class NoRepository(Plain):
    def test_a_directory_without_a_repository_is_a_state_and_not_a_failure(self):
        # A project can be a shelf of notes or a stand. Answering it with what
        # git shouted is the panel shouting at its own screen.
        out = repo.answer({"op": "changes", "cwd": self.dir})
        self.assertTrue(out["ok"], f"a plain directory came back as a failure: {out}")
        self.assertTrue(out["repo"].get("noRepo"), out)
        self.assertEqual(out["repo"].get("root"), os.path.realpath(self.dir))
        self.assertNotIn("error", out)

    def test_every_operation_of_a_branch_answers_the_same_way(self):
        for op in ("refs", "changes", "diff", "commit"):
            with self.subTest(op=op):
                out = repo.answer({"op": op, "cwd": self.dir, "path": "notes.md", "hash": "HEAD"})
                self.assertTrue(out["ok"], f"{op} on a plain directory: {out}")
                self.assertTrue(out["repo"].get("noRepo"), f"{op}: {out}")

    def test_the_files_are_read_without_git(self):
        # The files of a project are there whether git keeps them or not. A
        # screen told "no repository" for a tree, a file or a search is a
        # catalogue shut because of a question nobody asked it.
        for op, extra in (("tree", {}), ("blob", {"path": "notes.md"}), ("find", {"query": "notes"})):
            with self.subTest(op=op):
                out = repo.answer({"op": op, "cwd": self.dir, **extra})
                self.assertTrue(out["ok"], f"{op} on a plain directory: {out}")
                self.assertFalse(out["repo"].get("noRepo"), f"{op} answered as if there were nothing to read: {out}")


class PlainTree(Plain):
    def test_a_directory_is_listed_as_the_disk_has_it(self):
        write(self.dir, "pkg/mod.go", "package pkg\n")
        out = repo.tree(self.dir)
        names = {e["name"]: e for e in out["entries"]}
        self.assertEqual(sorted(names), ["notes.md", "pkg"])
        self.assertTrue(names["pkg"]["dir"])
        self.assertEqual(out["root"], os.path.realpath(self.dir))

        inner = [e["name"] for e in repo.tree(self.dir, "pkg")["entries"]]
        self.assertEqual(inner, ["mod.go"])

    def test_nothing_is_marked_untracked_where_nothing_tracks(self):
        # The mark says "git does not know about this yet". Without git every
        # file would carry it, and a mark on everything says nothing.
        for e in repo.tree(self.dir)["entries"]:
            self.assertNotIn("untracked", e, f"{e['name']} is marked untracked in a directory nothing tracks")

    def test_a_path_outside_the_directory_is_refused(self):
        for path in ("..", "../..", "/etc"):
            with self.subTest(path=path):
                with self.assertRaises(repo.RepoError):
                    repo.tree(self.dir, path)

    def test_a_link_out_of_the_directory_is_refused(self):
        os.symlink("/etc", os.path.join(self.dir, "out"))
        with self.assertRaises(repo.RepoError):
            repo.tree(self.dir, "out")
        with self.assertRaises(repo.RepoError):
            repo.blob(self.dir, "out/hostname")


class PlainBlob(Plain):
    def test_a_file_is_read_with_no_revision_to_fall_behind(self):
        out = repo.blob(self.dir, "notes.md")
        self.assertEqual(out["lines"], ["a shelf of notes, not a repository"])
        self.assertFalse(out.get("rev"), "a directory without git has no revision, and one was invented")

    def test_a_revision_asked_for_is_not_a_reason_to_refuse(self):
        # Nothing here was read under a revision, so nothing can be stale: a
        # window refused for it is a file that never opens.
        out = repo.blob(self.dir, "notes.md", rev="0123456789abcdef")
        self.assertFalse(out.get("stale"))
        self.assertEqual(out["lines"], ["a shelf of notes, not a repository"])

    def test_the_key_of_a_file_is_the_one_git_would_give_it(self):
        # The service keeps coloured copies under this key. The same content
        # reads under the same key with a repository or without one.
        want = subprocess.run(("git", "hash-object", os.path.join(self.dir, "notes.md")),
                              capture_output=True).stdout.decode().strip()
        self.assertEqual(repo.blob(self.dir, "notes.md")["oid"], want)

    def test_a_path_outside_the_directory_is_refused(self):
        for path in ("../../etc/passwd", "/etc/passwd"):
            with self.subTest(path=path):
                with self.assertRaises(repo.RepoError):
                    repo.blob(self.dir, path)


class PlainFind(Plain):
    def test_a_name_finds_the_file_wherever_it_sits(self):
        write(self.dir, "deep/down/here/mod.go", "package here\n")
        write(self.dir, "pkg/mod.go", "package pkg\n")
        out = repo.find(self.dir, "mod.go")
        self.assertEqual(out["paths"], ["pkg/mod.go", "deep/down/here/mod.go"])
        self.assertFalse(out["cut"])
        self.assertNotIn("partial", out)
        scoped = repo.find(self.dir, "mod.go", "deep")
        self.assertEqual(scoped["paths"], ["deep/down/here/mod.go"])
        self.assertEqual(scoped["path"], "deep")

    def test_what_a_tool_filled_is_not_walked(self):
        # Directories a tool fills hold names nobody types, and enough of them
        # to spend the ceiling of the walk before it reaches what a person wrote.
        for skipped in ("node_modules/lib", ".venv/lib", "venv/lib", "pkg/__pycache__"):
            write(self.dir, f"{skipped}/notes.py", "x\n")
        write(self.dir, "pkg/notes.py", "x\n")
        self.assertEqual(repo.find(self.dir, "notes.py")["paths"], ["pkg/notes.py"])
        names = [e["name"] for e in repo.tree(self.dir)["entries"]]
        self.assertIn("node_modules", names, "the tree hides what the search skips — it cannot be opened by hand either")

    def test_a_link_to_a_directory_is_not_walked(self):
        # A link can lead out of the project, or back into itself: followed,
        # the second one is a walk that never ends.
        os.symlink(".", os.path.join(self.dir, "loop"))
        out = repo.find(self.dir, "notes")
        self.assertEqual(out["paths"], ["notes.md"])
        # Nor is it offered as a file: opening it would find no file there.
        self.assertEqual(repo.find(self.dir, "loop")["paths"], [])

    def test_a_walk_past_its_ceiling_says_it_stopped(self):
        # Breadth first: what the ceiling leaves out is the deepest part, and
        # the answer says it did not look everywhere rather than passing the
        # walked part off as the whole directory.
        for i in range(6):
            write(self.dir, f"d{i}/deep/notes-{i}.md", "x\n")
        was = repo.MAX_WALKED
        repo.MAX_WALKED = 8
        try:
            out = repo.find(self.dir, "notes")
        finally:
            repo.MAX_WALKED = was
        self.assertTrue(out["cut"], f"the walk stopped at its ceiling and the answer reads as whole: {out}")
        self.assertTrue(out.get("partial"), f"the answer does not say the walk stopped short: {out}")
        self.assertIn("notes.md", out["paths"], "the top of the directory was left out for the sake of its depths")

    def test_a_walk_past_its_time_says_it_stopped(self):
        write(self.dir, "sub/notes-deep.md", "x\n")
        was = repo.WALK_SECONDS
        repo.WALK_SECONDS = 0
        try:
            out = repo.find(self.dir, "notes")
        finally:
            repo.WALK_SECONDS = was
        self.assertTrue(out.get("partial"), f"the walk ran out of time and the answer reads as whole: {out}")
        self.assertEqual(out["paths"], ["notes.md"], "the directory asked about was not read before the clock")

    def test_a_directory_walked_whole_is_not_cut(self):
        write(self.dir, "sub/notes-deep.md", "x\n")
        out = repo.find(self.dir, "notes")
        self.assertFalse(out["cut"])
        self.assertEqual(out["paths"], ["notes.md", "sub/notes-deep.md"])


class Unborn(unittest.TestCase):
    """A repository made with git init and not committed to yet."""

    def setUp(self):
        self.dir = test_barrier.tmp_path(prefix="repo")
        self.addCleanup(subprocess.run, ("rm", "-rf", self.dir))
        git(self.dir, "init", "-q", "-b", "main")
        write(self.dir, "staged.go", "package main\n")
        write(self.dir, "loose.txt", "not added\n")
        git(self.dir, "add", "staged.go")

    def test_every_operation_answers_before_the_first_commit(self):
        for op, extra in (("refs", {}), ("changes", {}), ("tree", {}), ("find", {"query": "go"}),
                          ("blob", {"path": "staged.go"}), ("diff", {"path": "staged.go"})):
            with self.subTest(op=op):
                out = repo.answer({"op": op, "cwd": self.dir, **extra})
                self.assertTrue(out["ok"], f"{op}: {out}")
                self.assertFalse(out["repo"].get("noRepo"), f"{op} took a repository for a plain directory")

    def test_the_changes_are_every_file_on_the_unborn_branch(self):
        out = repo.changes(self.dir)
        self.assertEqual(out["branch"], "main")
        self.assertEqual(out["head"], "")
        by = {f["path"]: f for f in out["files"]}
        self.assertEqual(sorted(by), ["loose.txt", "staged.go"])
        self.assertEqual(by["staged.go"]["add"], 1, "the staged file is not counted as added")

    def test_the_tree_lists_the_disk(self):
        names = [e["name"] for e in repo.tree(self.dir)["entries"]]
        self.assertEqual(names, ["loose.txt", "staged.go"])

    def test_a_staged_file_diffs_as_added(self):
        out = repo.diff(self.dir, "staged.go", layer="worktree")
        self.assertIn("+package main", out["worktree"])
        self.assertNotIn("committed", out)


class Language(Repo):
    def test_git_is_read_in_one_language_whatever_the_host_speaks(self):
        # The output of git is read, not shown. Under the language of the host
        # its messages arrive translated and a reply parsed by its words comes
        # apart — and a refusal in another language on an english screen reads
        # as a refusal from somewhere else.
        import os as _os
        was = _os.environ.get("LANG")
        _os.environ["LANG"] = "ru_RU.UTF-8"
        _os.environ["LC_ALL"] = "ru_RU.UTF-8"
        try:
            out = repo.answer({"op": "commit", "cwd": self.dir, "hash": "definitely-not-a-commit"})
        finally:
            _os.environ.pop("LC_ALL", None)
            if was is None:
                _os.environ.pop("LANG", None)
            else:
                _os.environ["LANG"] = was
        self.assertFalse(out["ok"])
        for letter in out["error"]:
            self.assertLess(ord(letter), 0x400,
                            f"the refusal came back in the language of the host: {out['error']!r}")


BRIDGE = "https://claude.ai/code/session_01abcdefghijk"


class Blame(Repo):
    def setUp(self):
        super().setUp()
        write(self.dir, "keep.txt", "one\nTWO\nthree\n")
        git(self.dir, "commit", "-qam", f"a change\n\nClaude-Session: {BRIDGE}")
        self.first = git(self.dir, "rev-parse", "HEAD~1").strip()
        self.second = git(self.dir, "rev-parse", "HEAD").strip()

    def test_each_line_names_the_commit_that_last_wrote_it(self):
        write(self.dir, "keep.txt", "one\nTWO\nTHREE\n")
        out = repo.blame(self.dir, "keep.txt")
        self.assertEqual(out["blame"], [self.first, self.second, ""],
                         "a line nobody committed yet is the working tree's, not a commit's")
        self.assertEqual(out["commits"][self.second]["session"], BRIDGE)
        self.assertEqual(out["commits"][self.second]["subject"], "a change")
        self.assertEqual(out["commits"][self.first]["session"], "",
                         "a commit written by hand was given a conversation")
        self.assertEqual(out["total"], 3)

    def test_the_window_is_the_one_the_viewer_reads(self):
        out = repo.blame(self.dir, "keep.txt", first=2, lines=1)
        self.assertEqual((out["first"], out["blame"]), (2, [self.second]))
        self.assertEqual(list(out["commits"]), [self.second])

    def test_a_window_past_the_end_is_empty(self):
        out = repo.blame(self.dir, "keep.txt", first=9, lines=5)
        self.assertEqual((out["blame"], out["commits"]), ([], {}))

    def test_the_last_line_without_a_newline_is_a_line(self):
        write(self.dir, "keep.txt", "one\nTWO\nthree")
        git(self.dir, "commit", "-qam", "no newline")
        out = repo.blame(self.dir, "keep.txt")
        self.assertEqual((out["total"], len(out["blame"])), (3, 3))

    def test_a_window_read_under_another_revision_is_stale(self):
        out = repo.blame(self.dir, "keep.txt", rev="not-the-revision")
        self.assertTrue(out["stale"])

    def test_blame_is_an_operation_of_its_own(self):
        out = repo.answer({"op": "blame", "cwd": self.dir, "path": "keep.txt"})
        self.assertTrue(out["ok"])
        self.assertEqual(out["repo"]["blame"][1], self.second)


class Conversations(Repo):
    """A commit leads to the conversation it names, not to a guess."""

    UUID = "1a5f36fb-1187-4f80-a9bf-50a2c2eec482"

    def setUp(self):
        super().setUp()
        self.projects = test_barrier.tmp_path(prefix="projects")
        self.addCleanup(subprocess.run, ("rm", "-rf", self.projects))
        for name, value in (("PROJECTS_DIR", self.projects),):
            self.addCleanup(setattr, chat, name, getattr(chat, name))
            setattr(chat, name, value)
        self.addCleanup(setattr, locate, "_live_files", locate._live_files)
        locate._live_files = lambda: []
        locate._closed.clear()
        self.addCleanup(locate._closed.clear)

    def transcript(self, slug, sid, *records):
        folder = os.path.join(self.projects, slug)
        os.makedirs(folder, exist_ok=True)
        with open(os.path.join(folder, f"{sid}.jsonl"), "w") as f:
            # Claude writes its records without a space after a colon.
            for r in records:
                f.write(json.dumps(r, separators=(",", ":")) + "\n")

    def bridge_record(self):
        return {"type": "system", "subtype": "bridge_status", "url": BRIDGE,
                "content": f"/remote-control is active · Continue here, on your phone, or at {BRIDGE}"}

    def test_a_closed_conversation_is_found_by_the_record_of_its_bridge(self):
        self.transcript("-srv-proj", self.UUID, {"type": "user", "cwd": "/srv/proj"}, self.bridge_record(),
                        {"type": "custom-title", "customTitle": "panel"})
        self.assertEqual(locate.conversation_of(BRIDGE, near="/srv/proj"),
                         {"id": self.UUID, "name": "panel", "live": False})

    def test_a_conversation_that_only_quotes_the_address_is_not_taken(self):
        self.transcript("-srv-proj", self.UUID,
                        {"type": "user", "message": {"content": f'the commit says "url":"{BRIDGE}"'}})
        self.assertIsNone(locate.conversation_of(BRIDGE, near="/srv/proj"))

    def test_a_live_session_is_found_by_its_file(self):
        locate._live_files = lambda: [{"bridgeSessionId": "session_01abcdefghijk",
                                       "sessionId": self.UUID, "name": "aacpanel"}]
        self.assertEqual(locate.conversation_of(BRIDGE),
                         {"id": self.UUID, "name": "aacpanel", "live": True})

    def test_an_address_that_is_no_bridge_asks_nothing(self):
        self.transcript("-srv-proj", self.UUID, self.bridge_record())
        self.assertIsNone(locate.conversation_of("https://example.org/session_01abcdefghijk"))

    def test_the_commit_carries_the_conversation(self):
        write(self.dir, "keep.txt", "one\n")
        git(self.dir, "commit", "-qam", f"a change\n\nClaude-Session: {BRIDGE}")
        self.transcript("-elsewhere", self.UUID, self.bridge_record())
        out = repo.commit(self.dir, git(self.dir, "rev-parse", "HEAD").strip())
        self.assertEqual(out["conversation"]["id"], self.UUID)


class Dispatch(Repo):
    def test_every_reply_says_which_operation_it_answers(self):
        out = repo.answer({"op": "refs", "cwd": self.dir})
        self.assertTrue(out["ok"])
        self.assertEqual(out["op"], "refs")
        self.assertEqual(out["repo"]["branch"], "main")

    def test_a_directory_that_does_not_exist_is_refused_with_a_reason(self):
        # A directory that is not a repository is a state, not a failure — that
        # is the case above. One that is not there at all is a failure, and the
        # refusal has to say so rather than come back empty.
        out = repo.answer({"op": "changes", "cwd": os.path.join(self.dir, "nowhere")})
        self.assertFalse(out["ok"])
        self.assertTrue(out["error"], "the refusal is empty, so the screen has nothing to show")

    def test_an_unknown_operation_names_itself(self):
        out = repo.answer({"op": "rm", "cwd": self.dir})
        self.assertFalse(out["ok"])
        self.assertIn("rm", out["error"])


class BigBlobAndTail(Repo):
    def test_a_file_larger_than_two_megabytes_streams_by_window_and_tail(self):
        line_text = "x" * 95
        total_lines = 24000
        # 24000 * 102 bytes is over 2.4 MiB, past the former 2 MiB ceiling.
        body = "".join(f"{i:05d} {line_text}\n" for i in range(1, total_lines + 1))
        write(self.dir, "big.log", body)
        head = repo.blob(self.dir, "big.log", first=1, lines=5)
        self.assertFalse(head.get("tooBig"))
        self.assertGreater(head["size"], 2 * 1024 * 1024)
        self.assertNotIn("oid", head)
        self.assertEqual(head["first"], 1)
        self.assertEqual(head["total"], total_lines)
        self.assertTrue(head["more"])
        self.assertEqual(head["lines"][0], f"00001 {line_text}")
        self.assertTrue(head["mode"].startswith("-"))

        mid = repo.blob(self.dir, "big.log", first=12000, lines=3)
        self.assertEqual(mid["first"], 12000)
        self.assertEqual(mid["total"], total_lines)
        self.assertEqual(mid["lines"], [f"{n:05d} {line_text}" for n in (12000, 12001, 12002)])

        end = repo.blob(self.dir, "big.log", lines=4, tail=True)
        self.assertEqual(end["first"], total_lines - 3)
        self.assertEqual(end["total"], total_lines)
        self.assertFalse(end["more"])
        self.assertEqual(end["lines"], [f"{n:05d} {line_text}" for n in range(total_lines - 3, total_lines + 1)])

    def test_tail_with_fewer_lines_than_requested_starts_at_one(self):
        out = repo.blob(self.dir, "keep.txt", lines=200, tail=True)
        self.assertEqual(out["first"], 1)
        self.assertEqual(out["total"], 3)
        self.assertFalse(out["more"])
        self.assertEqual(out["lines"], ["one", "two", "three"])

    def test_subdirectory_cwd_resolves_paths_from_git_root(self):
        write(self.dir, "sub/a.go", "package sub\n")
        sub = os.path.join(self.dir, "sub")
        top = os.path.realpath(self.dir)
        self.assertEqual(repo.changes(sub)["root"], top)
        self.assertEqual(repo.tree(sub)["root"], top)
        self.assertEqual(repo.blob(sub, "sub/a.go")["lines"], ["package sub"])
        with self.assertRaises(repo.RepoError):
            repo.blob(sub, "a.go")

    def test_a_file_without_a_trailing_newline_counts_its_last_line(self):
        write(self.dir, "nonl.txt", "alpha\nbeta\ngamma")
        head = repo.blob(self.dir, "nonl.txt", first=1, lines=2)
        self.assertEqual(head["total"], 3)
        self.assertTrue(head["more"])
        self.assertEqual(head["lines"], ["alpha", "beta"])

        last = repo.blob(self.dir, "nonl.txt", first=3, lines=2)
        self.assertEqual(last["total"], 3)
        self.assertFalse(last["more"])
        self.assertEqual(last["lines"], ["gamma"])

        end = repo.blob(self.dir, "nonl.txt", lines=2, tail=True)
        self.assertEqual(end["first"], 2)
        self.assertEqual(end["total"], 3)
        self.assertEqual(end["lines"], ["beta", "gamma"])

    def test_an_empty_file_works_from_start_and_end(self):
        write(self.dir, "empty.txt", "")
        for tail in (False, True):
            with self.subTest(tail=tail):
                out = repo.blob(self.dir, "empty.txt", lines=10, tail=tail)
                self.assertEqual(out["first"], 1)
                self.assertEqual(out["total"], 0)
                self.assertEqual(out["lines"], [])
                self.assertFalse(out["more"])

    def test_mode_is_present_on_binary_and_toobig_replies(self):
        bin_path = os.path.join(self.dir, "bin.dat")
        with open(bin_path, "wb") as f:
            f.write(b"\x00\x01\x02")
        self.assertTrue(repo.blob(self.dir, "bin.dat")["mode"].startswith("-"))

        write(self.dir, "huge.txt", "x" * 100)
        was = repo.MAX_BLOB
        repo.MAX_BLOB = 64
        self.addCleanup(setattr, repo, "MAX_BLOB", was)
        out = repo.blob(self.dir, "huge.txt")
        self.assertTrue(out.get("tooBig"))
        self.assertTrue(out["mode"].startswith("-"))

    def test_a_hundred_megabyte_single_line_is_capped_fast(self):
        import time as _time
        path = os.path.join(self.dir, "oneline.txt")
        block = b"a" * (1024 * 1024)
        with open(path, "wb") as f:
            for _ in range(100):
                f.write(block)
        for tail in (False, True):
            with self.subTest(tail=tail):
                t0 = _time.monotonic()
                out = repo.blob(self.dir, "oneline.txt", lines=200, tail=tail)
                elapsed = _time.monotonic() - t0
                self.assertLess(elapsed, 2.0, f"100 MB single line took {elapsed:.2f}s")
                self.assertEqual(out["total"], 1)
                self.assertFalse(out["more"])
                self.assertEqual(out["cutLines"], [1])
                self.assertEqual(len(out["lines"]), 1)
                self.assertEqual(len(out["lines"][0]), repo.MAX_LINE_BYTES + 1)
                self.assertTrue(out["lines"][0].endswith("\u2026"))

    def test_response_window_stops_at_two_megabytes_with_honest_more(self):
        line = "b" * (50 * 1024)
        total = 60
        write(self.dir, "wide.log", "".join(f"{line}\n" for _ in range(total)))

        head = repo.blob(self.dir, "wide.log", first=1, lines=200)
        self.assertEqual(head["total"], total)
        self.assertTrue(head["more"])
        self.assertLess(len(head["lines"]), total)
        head_bytes = sum(len(x.encode("utf-8")) + 1 for x in head["lines"])
        self.assertLessEqual(head_bytes, repo.MAX_WINDOW_BYTES)

        rest = repo.blob(self.dir, "wide.log", first=1 + len(head["lines"]), lines=200)
        self.assertEqual(rest["first"], 1 + len(head["lines"]))
        self.assertEqual(rest["total"], total)

        end = repo.blob(self.dir, "wide.log", lines=200, tail=True)
        self.assertEqual(end["total"], total)
        self.assertFalse(end["more"])
        self.assertLess(len(end["lines"]), total)
        self.assertEqual(end["first"], total - len(end["lines"]) + 1)
        end_bytes = sum(len(x.encode("utf-8")) + 1 for x in end["lines"])
        self.assertLessEqual(end_bytes, repo.MAX_WINDOW_BYTES)


class Search(Repo):
    def test_matches_literally_and_case_insensitively_including_cyrillic(self):
        write(self.dir, "notes.txt", "-needle a.*b[0] line\n\u041f\u0440\u0438\u0432\u0435\u0442 \u043c\u0438\u0440\n")
        git(self.dir, "add", "notes.txt")

        flag_like = repo.search(self.dir, "-NEEDLE")
        self.assertEqual([m["path"] for m in flag_like["matches"]], ["notes.txt"])
        self.assertEqual(flag_like["matches"][0]["lines"][0]["line"], 1)

        meta = repo.search(self.dir, "A.*B[0]")
        self.assertEqual([m["path"] for m in meta["matches"]], ["notes.txt"])
        self.assertEqual(repo.search(self.dir, "axxb0")["matches"], [])

        cyr = repo.search(self.dir, "\u043f\u0440\u0438\u0432\u0435\u0442")
        self.assertEqual([m["path"] for m in cyr["matches"]], ["notes.txt"])
        self.assertEqual(cyr["matches"][0]["lines"][0]["line"], 2)

    def test_includes_untracked_skips_ignored_and_binary_and_short_queries(self):
        write(self.dir, ".gitignore", "ignored.txt\n")
        write(self.dir, "ignored.txt", "beacon ignored\n")
        write(self.dir, "fresh.txt", "BEACON untracked\n")
        with open(os.path.join(self.dir, "raw.bin"), "wb") as f:
            f.write(b"\x00\x01beacon\n")
        git(self.dir, "add", ".gitignore", "raw.bin")

        out = repo.search(self.dir, "beacon")
        self.assertEqual([m["path"] for m in out["matches"]], ["fresh.txt"])
        self.assertEqual(repo.search(self.dir, "b")["matches"], [])
        self.assertEqual(repo.search(self.dir, "  ")["matches"], [])

    def test_excludes_secrets_directory_and_symlinks_into_it(self):
        sec = os.path.join(self.dir, ".local", "state", "aacpanel", "secrets")
        os.makedirs(sec)
        secret_file = os.path.join(sec, "tok.env")
        with open(secret_file, "w") as f:
            f.write("SECRET_NEEDLE=1\n")
        os.symlink(secret_file, os.path.join(self.dir, "tok-link.env"))
        git(self.dir, "add", "tok-link.env")
        write(self.dir, "ok.txt", "SECRET_NEEDLE in code\n")

        old_state = os.environ.get("XDG_STATE_HOME")
        os.environ["XDG_STATE_HOME"] = os.path.join(self.dir, ".local", "state")
        try:
            out = repo.search(self.dir, "SECRET_NEEDLE")
            self.assertEqual([m["path"] for m in out["matches"]], ["ok.txt"])
            with self.assertRaises(repo.RepoError):
                repo.search(sec, "SECRET_NEEDLE")
            with self.assertRaises(repo.RepoError):
                repo.search(self.dir, "SECRET_NEEDLE", path=".local/state/aacpanel/secrets")
        finally:
            if old_state is None:
                os.environ.pop("XDG_STATE_HOME", None)
            else:
                os.environ["XDG_STATE_HOME"] = old_state

    def test_scopes_to_subdirectory_and_refuses_traversal(self):
        write(self.dir, "sub/in.txt", "scope_token\n")
        write(self.dir, "other/out.txt", "scope_token\n")
        out = repo.search(self.dir, "scope_token", path="sub")
        self.assertEqual([m["path"] for m in out["matches"]], ["sub/in.txt"])
        self.assertEqual(out["path"], "sub")
        with self.assertRaises(repo.RepoError):
            repo.search(self.dir, "scope_token", path="../")

    def test_filename_with_space_and_newline_is_parsed(self):
        weird = "has space\nline.txt"
        write(self.dir, weird, "alpha\nweird_needle here\n")
        out = repo.search(self.dir, "weird_needle")
        self.assertEqual(len(out["matches"]), 1)
        self.assertEqual(out["matches"][0]["path"], weird)
        self.assertEqual(out["matches"][0]["lines"][0]["line"], 2)

    def test_enforces_file_line_and_char_ceilings(self):
        for i in range(4):
            write(self.dir, f"f{i}.txt", "cap_hit\n" * 6)
        write(self.dir, "long.txt", ("a" * 500) + "long_needle" + ("b" * 500) + "\n")

        was_files, was_lines = repo.SEARCH_MAX_FILES, repo.SEARCH_MAX_LINES
        repo.SEARCH_MAX_FILES, repo.SEARCH_MAX_LINES = 2, 3
        self.addCleanup(setattr, repo, "SEARCH_MAX_FILES", was_files)
        self.addCleanup(setattr, repo, "SEARCH_MAX_LINES", was_lines)

        out = repo.search(self.dir, "cap_hit")
        self.assertTrue(out["cut"])
        self.assertEqual(len(out["matches"]), 2)
        for m in out["matches"]:
            self.assertEqual(len(m["lines"]), 3)
            self.assertTrue(m.get("cut"))

        snippet = repo.search(self.dir, "long_needle")["matches"][0]["lines"][0]["text"]
        self.assertLessEqual(len(snippet), repo.SEARCH_MAX_CHARS)
        self.assertIn("long_needle", snippet)

    def test_timeout_returns_matches_collected_so_far_marked_cut(self):
        import time as _time
        write(self.dir, "a.txt", "slow_needle\n")
        was_timeout = repo.SEARCH_TIMEOUT
        repo.SEARCH_TIMEOUT = 0.05
        self.addCleanup(setattr, repo, "SEARCH_TIMEOUT", was_timeout)

        r_out, w_out = os.pipe()
        r_err, w_err = os.pipe()
        os.write(w_out, b"a.txt\x001\x00slow_needle\n")
        self.addCleanup(os.close, w_out)
        self.addCleanup(os.close, w_err)

        class FakeProc:
            def __init__(self):
                self.stdout = os.fdopen(r_out, "rb", buffering=0)
                self.stderr = os.fdopen(r_err, "rb", buffering=0)
                self.killed = False

            def kill(self):
                self.killed = True

            def wait(self, timeout=None):
                return -9 if self.killed else 0

        fake = FakeProc()
        real_popen = repo.subprocess.Popen
        real_select = repo.select.select
        calls = 0

        def fake_popen(args, **kwargs):
            if "grep" in args:
                return fake
            return real_popen(args, **kwargs)

        def slow_select(rlist, wlist, xlist, timeout=None):
            nonlocal calls
            calls += 1
            if calls == 1:
                return real_select(rlist, wlist, xlist, timeout)
            _time.sleep(0.06)
            return [], [], []

        repo.subprocess.Popen = fake_popen
        repo.select.select = slow_select
        self.addCleanup(setattr, repo.subprocess, "Popen", real_popen)
        self.addCleanup(setattr, repo.select, "select", real_select)

        out = repo.search(self.dir, "slow_needle")
        self.assertTrue(fake.killed)
        self.assertTrue(out["cut"])
        self.assertEqual([m["path"] for m in out["matches"]], ["a.txt"])

    def test_plain_directory_returns_no_repo(self):
        plain = test_barrier.tmp_path(prefix="plainsearch")
        self.addCleanup(subprocess.run, ("rm", "-rf", plain))
        write(plain, "note.txt", "anything\n")
        out = repo.answer({"op": "search", "cwd": plain, "query": "anything"})
        self.assertTrue(out["ok"])
        self.assertTrue(out["repo"].get("noRepo"))

    def test_git_grep_caps_threads_at_two(self):
        write(self.dir, "t.txt", "thread_needle\n")
        seen = []
        real_popen = repo.subprocess.Popen

        def spy_popen(args, **kwargs):
            if "grep" in args:
                seen.append(list(args))
            return real_popen(args, **kwargs)

        repo.subprocess.Popen = spy_popen
        self.addCleanup(setattr, repo.subprocess, "Popen", real_popen)
        out = repo.search(self.dir, "thread_needle")
        self.assertEqual(len(out["matches"]), 1)
        self.assertEqual(len(seen), 1)
        idx = seen[0].index("grep.threads=2")
        self.assertEqual(seen[0][idx - 1], "-c")


if __name__ == "__main__":
    unittest.main()
