#!/usr/bin/env python3
"""Project directories on disk: what a project in the map can be made of."""

import os
import re
import stat
import time

import contours


def _scan_roots():
    named = os.environ.get("AACP_PROJECT_SCAN", "").strip()
    if named:
        return named

    home = os.path.expanduser("~")
    allowed = os.environ.get("AACP_PROJECT_ROOTS", "").strip()
    if allowed:
        outside = [r for r in allowed.split(":")
                   if r.strip() and os.path.normpath(os.path.expanduser(r.strip())) != os.path.normpath(home)]
        if outside:
            return ":".join(outside)
    return home


SCAN_ROOTS = _scan_roots()

DEPTH = 4

SKIP = frozenset({"node_modules", "vendor", "dist", "build", "target", "__pycache__"})

MARKERS = (".git", ".claude", "CLAUDE.md")


def roots():
    """Returns the walk roots, without duplicates and without the filesystem root."""
    out = []
    for raw in SCAN_ROOTS.split(":") + contours.prefixes():
        raw = raw.strip()
        if not raw:
            continue
        r = os.path.normpath(os.path.expanduser(raw))
        if r != "/" and os.path.isabs(r) and r not in out:
            out.append(r)
    return [r for r in out if not any(o != r and r.startswith(o + os.sep) for o in out)]


def slug(path):
    """Returns the name of the claude transcript directory for a working directory."""
    return re.sub(r"[^A-Za-z0-9]", "-", path)


def known_slugs():
    """Returns the slugs of directories claude has already been run in, across contours."""
    out = set()
    for d in contours.config_dirs():
        try:
            out.update(os.listdir(os.path.join(d, "projects")))
        except OSError:
            continue
    return out


def worktree_of(path):
    """Returns the main checkout of a git worktree, or "" for anything else.

    A worktree keeps a file named .git that points at its own directory inside
    the main repository; that directory names the repository's git directory in
    its commondir. A session started in a worktree belongs to the project of
    the main checkout, which is what the map knows.
    """
    try:
        with open(os.path.join(path, ".git"), encoding="utf-8") as f:
            line = f.readline().strip()
    except (OSError, UnicodeDecodeError):
        return ""
    if not line.startswith("gitdir:"):
        return ""
    gitdir = os.path.normpath(os.path.join(path, line[len("gitdir:"):].strip()))
    try:
        with open(os.path.join(gitdir, "commondir"), encoding="utf-8") as f:
            common = os.path.normpath(os.path.join(gitdir, f.readline().strip()))
    except (OSError, UnicodeDecodeError):
        return ""
    if os.path.basename(common) != ".git":
        return ""
    main = os.path.dirname(common)
    return main if main != path else ""


def checkout_of(cwd):
    """Returns the main checkout of the git worktree a directory lies in, or "".

    The directory may be deep inside the worktree: the climb stops at the
    nearest directory holding a .git, which is a file in a worktree and a
    directory in the repository itself.
    """
    if not cwd or not os.path.isabs(cwd):
        return ""
    d = os.path.normpath(cwd)
    while d != os.path.dirname(d):
        if os.path.lexists(os.path.join(d, ".git")):
            return worktree_of(d)
        d = os.path.dirname(d)
    return ""


# Cached .git file targets and HEAD parses, keyed by path and invalidated when
# the file's mtime, inode or size changes: the collector polls every few seconds
# and must not spawn git or re-read unchanged files on every tick.
_GITDIR_CACHE = {}
_HEAD_CACHE = {}
_BRANCH_CACHE_LIMIT = 256
_SHA_RE = re.compile(r"[0-9a-fA-F]{7,64}")


def _parse_head(line):
    """Returns the branch name or short commit SHA from the first line of HEAD."""
    if line.startswith("ref:"):
        ref = line[len("ref:"):].strip()
        if ref.startswith("refs/heads/"):
            return ref[len("refs/heads/"):]
        return ref
    if _SHA_RE.fullmatch(line):
        return line[:7].lower()
    return ""


def _read_gitdir(root, dotgit, st):
    """Resolves a worktree .git file to its git directory, cached by stat."""
    stamp = (st.st_mtime_ns, st.st_ino, st.st_size)
    cached = _GITDIR_CACHE.get(dotgit)
    if cached is not None and cached[0] == stamp:
        return cached[1]
    try:
        with open(dotgit, encoding="utf-8") as f:
            line = f.readline().strip()
    except (OSError, UnicodeDecodeError):
        _GITDIR_CACHE.pop(dotgit, None)
        return ""
    gitdir = ""
    if line.startswith("gitdir:"):
        raw = line[len("gitdir:"):].strip()
        if raw:
            gitdir = os.path.normpath(os.path.join(root, raw))
    if dotgit not in _GITDIR_CACHE and len(_GITDIR_CACHE) >= _BRANCH_CACHE_LIMIT:
        _GITDIR_CACHE.clear()
    _GITDIR_CACHE[dotgit] = (stamp, gitdir)
    return gitdir


def _read_head(head):
    """Returns the branch or short SHA from a HEAD file, cached by stat, or None when absent."""
    try:
        st = os.stat(head)
    except FileNotFoundError:
        _HEAD_CACHE.pop(head, None)
        return None
    except OSError:
        _HEAD_CACHE.pop(head, None)
        return ""
    stamp = (st.st_mtime_ns, st.st_ino, st.st_size)
    cached = _HEAD_CACHE.get(head)
    if cached is not None and cached[0] == stamp:
        return cached[1]
    try:
        with open(head, encoding="utf-8") as f:
            line = f.readline().strip()
    except (OSError, UnicodeDecodeError):
        _HEAD_CACHE.pop(head, None)
        return ""
    branch = _parse_head(line)
    if head not in _HEAD_CACHE and len(_HEAD_CACHE) >= _BRANCH_CACHE_LIMIT:
        _HEAD_CACHE.clear()
    _HEAD_CACHE[head] = (stamp, branch)
    return branch


def branch_of(cwd):
    """Returns the active git branch or short SHA for cwd, or "" outside git.

    Reads git metadata directly (.git -> gitdir for a worktree -> HEAD) with an
    mtime-keyed cache so snapshot collection never spawns git. A .git directory
    with no HEAD in it is not treated as a repository and the climb continues.
    """
    if not cwd or not os.path.isabs(cwd):
        return ""
    d = os.path.normpath(cwd)
    while d != os.path.dirname(d):
        dotgit = os.path.join(d, ".git")
        try:
            st = os.stat(dotgit)
        except FileNotFoundError:
            d = os.path.dirname(d)
            continue
        except OSError:
            return ""
        if stat.S_ISDIR(st.st_mode):
            branch = _read_head(os.path.join(dotgit, "HEAD"))
            if branch is not None:
                return branch
        elif stat.S_ISREG(st.st_mode):
            gitdir = _read_gitdir(d, dotgit, st)
            if not gitdir:
                return ""
            return _read_head(os.path.join(gitdir, "HEAD")) or ""
        else:
            return ""
        d = os.path.dirname(d)
    return ""


def scan():
    """Returns a snapshot of directories: roots, depth and everything the walk saw."""
    seen = known_slugs()
    found = roots()
    dirs = []
    for root in found:
        if not os.path.isdir(root):
            continue
        _walk(root, 0, seen, dirs)
    return {"at": int(time.time()), "roots": found, "depth": DEPTH, "dirs": dirs}


def _walk(path, depth, seen, dirs):
    try:
        names = os.listdir(path)
    except OSError:
        return
    if depth > 0:
        git = ".git" in names
        claude = slug(path) in seen
        if git or claude or any(m in names for m in MARKERS):
            row = {"path": path, "kind": "project", "git": git, "claude": claude}
            main = worktree_of(path) if git else ""
            if main:
                row["worktreeOf"] = main
            dirs.append(row)
            return
        if depth >= DEPTH:
            return
        dirs.append({"path": path, "kind": "folder"})
    for name in sorted(names):
        if name.startswith(".") or name in SKIP:
            continue
        child = os.path.join(path, name)
        if os.path.islink(child):
            if os.path.isdir(child):
                dirs.append({"path": child, "kind": "link"})
            continue
        if os.path.isdir(child):
            _walk(child, depth + 1, seen, dirs)
