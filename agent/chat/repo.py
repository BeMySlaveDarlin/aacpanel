#!/usr/bin/env python3
"""Reading a git repository for the panel: the agent runs git, nothing else does.

The service lives in a container with no rights on the host, and reading a
repository is reading — so it is the agent's work. What goes back is raw: a list
of changed files, the listing of one directory, one blob, the diff of one file.
Cutting a diff into hunks and colouring it happens in the service, where a
mistake costs a redraw rather than a shell command.

The files of a project are there whether git keeps them or not. The tree, a
file and a search by name are read off the disk when there is no repository;
what belongs to a branch — its changes, a diff, a base, a commit — has nothing
to be read from there and says so.

Every window carries the revision it was read at. A repository under an agent
that keeps writing moves between two requests, and a window answered from the
new state while the list came from the old one is a diff nobody can trust: the
answer is "stale" and the screen asks again.
"""

import hashlib
import os
import re
import select
import stat
import subprocess
import time
from collections import deque

from sesstate import inside, opens, secrets_dir

from .locate import conversation_of

# What one reply may carry. A file past the ceiling is not cut silently: the
# reply says how much there is and the screen says it out loud.
MAX_BLOB = 256 * 1024 * 1024
BLOB_CHUNK = 64 * 1024
MAX_OID = 2 * 1024 * 1024
MAX_LINE_BYTES = 64 * 1024
MAX_WINDOW_BYTES = 2 * 1024 * 1024
MAX_DIFF = 2 * 1024 * 1024
MAX_FILES = 3000
MAX_ENTRIES = 2000
MAX_FOUND = 60
MAX_LINES = 20000

SEARCH_MAX_FILES = 100
SEARCH_MAX_LINES = 50
SEARCH_MAX_CHARS = 240
SEARCH_TIMEOUT = 5.0
SEARCH_STDERR_CAP = 4096

GIT_TIMEOUT = 20

# How far a search walks a directory git does not keep. A repository names its
# files in one command; a plain directory is walked, and a project can be a
# home directory. The service stops waiting at ten seconds, so the walk stops
# well before that, and at a count of names that a local disk reads in a
# fraction of a second — a slow mount is what the clock is for.
MAX_WALKED = 50000
WALK_SECONDS = 3.0

# Directories a search does not walk into. A tool fills them, a person does not
# write them: tens of thousands of names nobody types, which would spend the
# ceiling above before the walk reached the files a person wrote. A repository
# answers the same question with its ignore list; a plain directory has none to
# read. The tree still lists them and opens them by hand.
UNWALKED = frozenset((".git", "node_modules", ".venv", "venv", "__pycache__"))

# The trailer a session leaves in the commits it writes. It is what ties a line
# of code to the conversation it was written in.
SESSION_TRAILER = "Claude-Session:"


class RepoError(Exception):
    """A refusal a person can act on: a bad directory, a name git will not take."""


def _run(cwd, *args, limit=MAX_DIFF):
    """Runs one git command in cwd and returns its output, or raises RepoError."""
    # The output of git is read, not shown: under the language of the host its
    # messages arrive translated, and a reply parsed by its words comes apart.
    # The panel also speaks one language of its own, and a refusal in another
    # one on its screen is a refusal from somewhere else.
    env = dict(os.environ, LC_ALL="C", LANG="C", GIT_PAGER="cat", GIT_OPTIONAL_LOCKS="0")
    try:
        done = subprocess.run(
            ("git", "-C", cwd, "--no-pager", *args),
            capture_output=True,
            timeout=GIT_TIMEOUT,
            env=env,
        )
    except subprocess.TimeoutExpired:
        raise RepoError(f"git {args[0]} did not finish in {GIT_TIMEOUT} seconds")
    except OSError as e:
        raise RepoError(f"git could not be run: {e}")
    if done.returncode != 0:
        why = done.stderr.decode("utf-8", "replace").strip().splitlines()
        raise RepoError(why[0] if why else f"git {args[0]} failed")
    out = done.stdout
    return out[:limit], len(out) > limit


def _text(raw):
    return raw.decode("utf-8", "replace")


class NotARepo(Exception):
    """A directory that simply is not a repository.

    Not a failure: a project can be a shelf of notes or a stand, and a panel
    that answers "fatal: not a git repository" to a directory that never
    claimed to be one is a panel shouting at its own screen.
    """

    def __init__(self, path):
        super().__init__(path)
        self.path = path


def _repo_dir(cwd):
    """Returns the working tree cwd belongs to, or raises when it is not one."""
    if not isinstance(cwd, str) or not cwd:
        raise RepoError("no directory was named")
    real = os.path.realpath(os.path.expanduser(cwd))
    if not os.path.isdir(real):
        raise RepoError("there is no such directory on the host")
    try:
        top, _ = _run(real, "rev-parse", "--show-toplevel")
    except RepoError:
        raise NotARepo(real)
    return _text(top).strip() or real


def _root(cwd):
    """Returns the directory the files are read from, and whether git keeps it.

    The files do not need git; only what is said about them does. A directory
    that is not a repository is read as it lies on the disk.
    """
    try:
        top, kept = _repo_dir(cwd), True
    except NotARepo as e:
        top, kept = e.path, False
    _no_secret(top)
    return top, kept


def _file(cwd, path):
    """Returns the absolute path of a file inside the working tree, or raises."""
    real = inside(path, cwd)
    if not real:
        raise RepoError("the path lies outside the working tree of this project")
    _no_secret(real)
    return real


def _no_secret(real):
    """Raises for a path in the directory of secrets, which the reader of the feed refuses as well.

    A session of the home directory has the secrets in its working tree, and
    the service worker keeps on the phone what the files of a project answered.
    """
    if opens(real, None) is None:
        raise RepoError("the panel does not open the directory of secrets")


# ---------------------------------------------------------------- the branch

def _upstream(cwd, branch):
    try:
        out, _ = _run(cwd, "rev-parse", "--abbrev-ref", f"{branch}@{{upstream}}")
    except RepoError:
        return ""
    return _text(out).strip()


def _created_from(cwd, branch):
    """Reads the branch this one was created from out of the reflog.

    Git keeps no record of where a branch came from. Its own reflog holds a
    line "branch: Created from ...", but that line names HEAD whenever the
    branch was cut from wherever the person already stood — which is nearly
    always. The name is in the reflog of HEAD instead, in the move that created
    it: "checkout: moving from <parent> to <branch>". The oldest such move is
    the one that made the branch; the later ones are comings and goings.
    """
    try:
        out, _ = _run(cwd, "reflog", "show", "--no-abbrev", branch)
    except RepoError:
        out = b""
    for line in _text(out).splitlines():
        marker = "branch: Created from "
        if marker in line:
            name = line.split(marker, 1)[1].strip()
            if name and name != "HEAD":
                return name

    try:
        out, _ = _run(cwd, "reflog", "show", "--no-abbrev", "HEAD")
    except RepoError:
        return ""
    moves = []
    for line in _text(out).splitlines():
        marker = "checkout: moving from "
        if marker not in line:
            continue
        move = line.split(marker, 1)[1].strip()
        parent, _, went = move.partition(" to ")
        if went == branch and parent and parent != branch:
            moves.append(parent)
    return moves[-1] if moves else ""


def _trunk(cwd, branch):
    """Returns the usual trunk of the repository other than the branch itself, or ""."""
    for trunk in ("main", "master"):
        try:
            _run(cwd, "rev-parse", "--verify", f"{trunk}^{{commit}}")
        except RepoError:
            continue
        if trunk != branch:
            return trunk
    return ""


def _trunk_holds_more(cwd, base, trunk, branch):
    """Says whether the trunk already holds commits of the branch that the base does not.

    A branch fast-forwarded onto the trunk after its upstream was merged keeps
    pointing at that old upstream, and measured from it every commit the trunk
    made since reads as the branch's own work.
    """
    if not trunk or base == trunk:
        return False
    from_base = _merge_base(cwd, base, branch)
    from_trunk = _merge_base(cwd, trunk, branch)
    if not from_base or not from_trunk or from_base == from_trunk:
        return False
    try:
        _run(cwd, "merge-base", "--is-ancestor", from_base, from_trunk)
    except RepoError:
        return False
    return True


def base_of(cwd, branch, named=""):
    """Returns the branch a review is measured against, and how it was chosen.

    The order is the one the panel promises: what the project says, then what
    the branch itself points at, then what the reflog remembers, then a merge
    base with the usual trunk. What git remembers gives way to the trunk when
    the trunk already holds more of the branch: commits the trunk has are not
    the branch's work. The choice is named out loud because it cannot be
    guessed right every time — the screen shows it and lets it be changed.
    """
    if named:
        return named, "project"
    trunk = _trunk(cwd, branch)
    remembered, how = _upstream(cwd, branch), "upstream"
    if not remembered:
        remembered, how = _created_from(cwd, branch), "reflog"
    if remembered and not _trunk_holds_more(cwd, remembered, trunk, branch):
        return remembered, how
    if trunk:
        return trunk, "trunk"
    return "", "none"


# ----------------------------------------------------------------- the state

def _head(cwd):
    """Returns the commit HEAD stands on, or "" in a repository with no commit yet.

    A repository just made with `git init` names a branch that does not exist
    yet. It is still a repository — its files are all new, and that is what
    the screen shows — not a refusal to open the directory.
    """
    try:
        out, _ = _run(cwd, "rev-parse", "--verify", "--quiet", "HEAD")
    except RepoError:
        return ""
    return _text(out).strip()


def _branch(cwd):
    """Returns the name of the branch HEAD is on, the unborn one included; "HEAD" when detached."""
    try:
        out, _ = _run(cwd, "symbolic-ref", "--quiet", "--short", "HEAD")
    except RepoError:
        return "HEAD"
    return _text(out).strip() or "HEAD"


def _against(cwd, head):
    """Returns what the working tree is measured against: HEAD, or nothing at all before the first commit."""
    if head:
        return head
    out, _ = _run(cwd, "hash-object", "-t", "tree", "/dev/null")
    return _text(out).strip()


def _merge_base(cwd, base, head):
    if not base:
        return ""
    try:
        out, _ = _run(cwd, "merge-base", base, head)
    except RepoError:
        return ""
    return _text(out).strip()


def _worktree_stamp(digest, full):
    """Adds working-tree stat metadata to digest so edits to dirty files move rev."""
    digest.update(b"\0")
    try:
        st = os.lstat(full)
    except OSError:
        digest.update(b"missing")
        return
    digest.update(f"{st.st_mode}:{st.st_size}:{st.st_mtime_ns}:{st.st_ctime_ns}:{st.st_ino}".encode())


def revision(cwd):
    """Returns a short name for the state a window was read at.

    One read-only status call covers HEAD, the branch, the index, and
    working-tree changes independently of any comparison base, so changes,
    blob, diff, and blame agree even when the user picked another base.
    """
    out, cut = _run(
        cwd,
        "status", "--no-renames", "--porcelain=v2", "-z", "-uall", "--branch",
        limit=8 * 1024 * 1024,
    )
    digest = hashlib.sha256()
    digest.update(out)
    if cut:
        digest.update(b"\1")
    records = out.split(b"\0")
    i = 0
    while i < len(records):
        rec = records[i]
        i += 1
        if not rec:
            continue
        rel = None
        if rec.startswith(b"1 "):
            parts = rec.split(b" ", 8)
            if len(parts) == 9 and len(parts[1]) >= 2 and parts[1][1:2] != b".":
                rel = parts[8]
        elif rec.startswith(b"2 "):
            parts = rec.split(b" ", 9)
            i += 1
            if len(parts) == 10 and len(parts[1]) >= 2 and parts[1][1:2] != b".":
                rel = parts[9]
        elif rec.startswith(b"u "):
            parts = rec.split(b" ", 10)
            if len(parts) == 11:
                rel = parts[10]
        elif rec.startswith(b"? "):
            rel = rec[2:]
        if rel:
            _worktree_stamp(digest, os.path.join(cwd, os.fsdecode(rel)))
    return digest.hexdigest()[:16]


# ------------------------------------------------------------- the operations

def refs(cwd):
    """Returns the branches of the repository, its worktrees and where it stands."""
    top = _repo_dir(cwd)
    out, _ = _run(top, "for-each-ref", "--format=%(refname:short)%09%(upstream:short)", "refs/heads")
    branches = []
    for line in _text(out).splitlines():
        name, _, up = line.partition("\t")
        if name:
            branches.append({"name": name, "upstream": up})

    out, _ = _run(top, "worktree", "list", "--porcelain")
    trees, current = [], {}
    for line in _text(out).splitlines():
        if line.startswith("worktree "):
            if current:
                trees.append(current)
            current = {"path": line[len("worktree "):]}
        elif line.startswith("branch "):
            current["branch"] = line[len("branch "):].replace("refs/heads/", "")
        elif line.strip() == "detached":
            current["branch"] = ""
    if current:
        trees.append(current)

    return {"root": top, "branch": _branch(top), "branches": branches, "worktrees": trees}


def changes(cwd, base_named=""):
    """Returns every file this branch changed, in one list.

    Three questions make it: what the commits of the branch changed against the
    base, what the working tree changed against the commits, and what is not
    tracked at all. They are one list because the tree on the screen and the
    run of diffs under it are the same set of files — counted twice they come
    apart, and the file a person taps is not the file they were shown.
    """
    top = _repo_dir(cwd)
    head = _head(top)
    branch = _branch(top)
    base, how = base_of(top, branch, base_named)

    files = {}

    def put(path, layer, add=0, delete=0, status=""):
        row = files.setdefault(path, {"path": path, "layer": layer, "add": 0, "delete": 0, "status": status})
        # The working tree wins the label: a file in a commit and changed again
        # since is not yet in a commit, and that is what the mark has to say.
        if layer == "worktree":
            row["layer"] = "worktree"
        row["add"] += add
        row["delete"] += delete
        if status:
            row["status"] = status

    def numstat(layer, *args):
        out, _ = _run(top, "diff", "--numstat", "-z", "--no-renames", *args, limit=4 * 1024 * 1024)
        fields = _text(out).split("\0")
        i = 0
        while i + 2 < len(fields) + 1:
            row = fields[i]
            i += 1
            if not row:
                continue
            add, _, rest = row.partition("\t")
            delete, _, path = rest.partition("\t")
            if not path:
                # A rename arrives as three fields; --no-renames keeps them
                # apart, so a path missing here is the end of the list.
                continue
            put(path, layer,
                add=int(add) if add.isdigit() else 0,
                delete=int(delete) if delete.isdigit() else 0,
                status="M")

    # A branch with no commit has committed nothing, whatever the base.
    if base and head:
        numstat("committed", f"{base}...HEAD")
    numstat("worktree", _against(top, head))

    out, _ = _run(top, "ls-files", "--others", "--exclude-standard", "-z")
    for path in _text(out).split("\0"):
        if path:
            put(path, "worktree", status="A")

    rows = sorted(files.values(), key=lambda r: r["path"])
    cut = len(rows) > MAX_FILES
    return {
        "root": top,
        "branch": branch,
        "base": base,
        "baseFrom": how,
        "head": head,
        "rev": revision(top),
        "files": rows[:MAX_FILES],
        "total": len(rows),
        "cut": cut,
    }


def find(cwd, query, path=""):
    """Returns the paths of the working tree whose names carry what was typed.

    The whole tree by name, where the tree above is one directory at a time: a
    name is what a person has in their head when they know the file and not
    where it sits, and walking down to it by hand is the thing this answers
    instead of. When path names a subdirectory, results stay inside it.
    """
    top, kept = _root(cwd)
    where = path.strip("/")
    if where:
        real = _file(top, where)
        if not os.path.isdir(real):
            raise RepoError("that path is not a directory")
        rel_where = os.path.relpath(real, top)
        where = "" if rel_where == "." else rel_where
    want = query.strip().lower()
    if not want:
        out = {"root": top, "query": "", "paths": [], "total": 0, "cut": False}
        if where:
            out["path"] = where
        return out

    partial = False
    if kept:
        out_b, _ = _run(top, "ls-files", "-z", limit=8 * 1024 * 1024)
        paths = [p for p in _text(out_b).split("\0") if p]
        out_b, _ = _run(top, "ls-files", "--others", "--exclude-standard", "-z")
        paths += [p for p in _text(out_b).split("\0") if p]
        if where:
            prefix = where + "/"
            paths = [p for p in paths if p.startswith(prefix)]
    else:
        paths, partial = _walk(top, start=where)

    hits = [p for p in dict.fromkeys(paths) if want in p.lower()]
    # What was typed is a name, so a file whose own name carries it comes
    # before one that only matches somewhere up its directories; after that the
    # shorter path is the likelier answer.
    hits.sort(key=lambda p: (want not in os.path.basename(p).lower(), len(p), p))
    out = {"root": top, "query": query, "paths": hits[:MAX_FOUND],
           "total": len(hits), "cut": len(hits) > MAX_FOUND or partial}
    if where:
        out["path"] = where
    if partial:
        out["partial"] = True
    return out


def _walk(top, start=""):
    """Returns the files under a directory git does not keep, and whether the walk stopped short.

    Breadth first: when a ceiling stops the walk, what is left out is the
    deepest part of the tree rather than whichever directory happened to sort
    last, and the shallow path is the likelier answer anyway. Links to
    directories are not followed — a link can lead out of the project or back
    into itself, and the tree refuses the first one on its own.
    """
    paths = []
    queue = deque([start])
    seen = 0
    deadline = time.monotonic() + WALK_SECONDS
    secrets = os.path.realpath(secrets_dir())
    while queue:
        rel = queue.popleft()
        try:
            with os.scandir(os.path.join(top, rel) if rel else top) as found:
                entries = sorted(found, key=lambda e: e.name)
        except OSError as e:
            if not rel:
                raise RepoError(f"the directory was not read: {e.strerror or e}")
            # A directory the agent may not read is one the tree cannot open
            # either: there is nothing in it a person could be sent to.
            continue
        for entry in entries:
            if seen >= MAX_WALKED:
                return paths, True
            seen += 1
            path = f"{rel}/{entry.name}" if rel else entry.name
            try:
                if entry.is_dir(follow_symlinks=False):
                    if entry.name not in UNWALKED and os.path.join(top, path) != secrets:
                        queue.append(path)
                    continue
                if entry.is_dir():
                    # A link to a directory: not walked, and not a file either
                    # — opened, it would find no file there.
                    continue
            except OSError:
                continue
            paths.append(path)
        if queue and time.monotonic() > deadline:
            return paths, True
    return paths, False


def tree(cwd, path=""):
    """Returns the entries of one directory of the working tree.

    One directory at a time, not the repository flattened into a window: a tree
    is walked by opening what is asked for, and a listing of everything is a
    number nobody reads and a reply nobody needs.
    """
    top, kept = _root(cwd)
    where = path.strip("/")
    real = _file(top, where) if where else top
    if not os.path.isdir(real):
        raise RepoError("that path is not a directory")
    if not kept:
        return _listing(top, where, real)

    spec = f"{where}/" if where else ""
    out = b""
    if _head(top):
        args = ("ls-tree", "--name-only", "-z", "HEAD") + ((spec,) if spec else ())
        out, _ = _run(top, *args)
    entries = {}
    for name in _text(out).split("\0"):
        if not name:
            continue
        short = name[len(spec):] if spec and name.startswith(spec) else name
        if not short:
            continue
        full = os.path.join(real, short)
        entries[short] = {"name": short, "dir": os.path.isdir(full)}

    # What git does not know about yet is still on the screen: a new file is
    # the most interesting thing in a review, and a tree that hides it lies.
    try:
        for name in sorted(os.listdir(real)):
            if name == ".git" or name in entries:
                continue
            full = os.path.join(real, name)
            entries[name] = {"name": name, "dir": os.path.isdir(full), "untracked": True}
    except OSError:
        pass

    return _entries(top, where, entries)


def _listing(top, where, real):
    """Returns one directory of a project git does not keep, as the disk has it.

    Nothing in it is marked untracked: there is nothing here that tracks. And
    a directory that cannot be read is a refusal rather than an empty listing,
    since the disk is the only listing there is.
    """
    try:
        names = os.listdir(real)
    except OSError as e:
        raise RepoError(f"the directory was not read: {e.strerror or e}")
    entries = {}
    for name in names:
        if name == ".git":
            continue
        entries[name] = {"name": name, "dir": os.path.isdir(os.path.join(real, name))}
    return _entries(top, where, entries)


def _entries(top, where, entries):
    """Returns the rows of one directory, directories first, under the ceiling."""
    rows = sorted(entries.values(), key=lambda r: (not r["dir"], r["name"]))
    return {"root": top, "path": where, "entries": rows[:MAX_ENTRIES], "total": len(rows),
            "cut": len(rows) > MAX_ENTRIES}


def _snippet(text, want, limit=SEARCH_MAX_CHARS):
    """Returns text trimmed to limit characters around the first literal match."""
    if len(text) <= limit:
        return text
    hit = re.search(re.escape(want), text, re.IGNORECASE)
    if not hit:
        return text[:limit - 1] + "\u2026"
    span = hit.end() - hit.start()
    if span >= limit - 2:
        start = hit.start()
        left = "\u2026" if start > 0 else ""
        room = limit - len(left)
        if start + room < len(text):
            room -= 1
            return left + text[start:start + room] + "\u2026"
        return left + text[start:start + room]
    pad = (limit - span) // 2
    start = max(0, hit.start() - pad)
    end = min(len(text), start + limit)
    if end == len(text):
        start = max(0, end - limit)
    left = start > 0
    right = end < len(text)
    if left:
        if start < hit.start():
            start += 1
        elif right:
            end -= 1
    if right:
        if end > hit.end():
            end -= 1
        elif left and start < hit.start():
            start += 1
    return ("\u2026" if left else "") + text[start:end] + ("\u2026" if right else "")


def _parse_grep_records(buf, eof=False):
    """Parses NUL-delimited git grep records: <path>\\0<line>\\0<text>\\n."""
    records = []
    pos = 0
    n = len(buf)
    while pos < n:
        z1 = buf.find(b"\0", pos)
        if z1 < 0:
            break
        z2 = buf.find(b"\0", z1 + 1)
        if z2 < 0:
            break
        nl = buf.find(b"\n", z2 + 1)
        if nl < 0:
            if not eof:
                break
            nl = n
        rel = buf[pos:z1]
        num_b = buf[z1 + 1:z2]
        line_b = buf[z2 + 1:nl]
        pos = nl + 1 if nl < n else n
        try:
            lineno = int(num_b)
        except ValueError:
            continue
        records.append((os.fsdecode(rel), lineno, line_b))
    return records, buf[pos:]


def search(cwd, query, path=""):
    """Searches file contents in a git repository with literal, case-insensitive git grep.

    Plain directories are not walked: searching a whole home directory would
    stall the collector. Secrets and symlinks pointing into the secrets
    directory are excluded before matches leave the collector.
    """
    if isinstance(cwd, str) and cwd:
        _no_secret(os.path.realpath(os.path.expanduser(cwd)))
    top, kept = _root(cwd)
    if not kept:
        raise NotARepo(top)
    where = path.strip("/")
    if where:
        real = _file(top, where)
        if not os.path.isdir(real):
            raise RepoError("that path is not a directory")
        rel_where = os.path.relpath(real, top)
        where = "" if rel_where == "." else rel_where
    want = query.strip()
    if len(want) < 2 or "\0" in want:
        return {"root": top, "query": query, "path": where, "matches": [], "total": 0, "cut": False}

    # C.UTF-8 folds Cyrillic case while keeping git diagnostics in English.
    env = dict(os.environ, LC_ALL="C.UTF-8", LANG="C.UTF-8", GIT_PAGER="cat", GIT_OPTIONAL_LOCKS="0")
    args = [
        "git", "-C", top, "-c", "grep.threads=2", "--no-pager", "grep",
        "--untracked", "-I", "-n", "-i", "-F", "-z",
        f"--max-count={SEARCH_MAX_LINES + 1}",
        "-e", want,
        "--",
        f":(literal){where or '.'}",
    ]
    sec = os.path.realpath(secrets_dir())
    try:
        if os.path.commonpath([sec, top]) == top:
            rel_sec = os.path.relpath(sec, top)
            if rel_sec == ".":
                raise RepoError("the panel does not open the directory of secrets")
            args.append(f":(exclude,literal){rel_sec}")
    except ValueError:
        pass

    try:
        proc = subprocess.Popen(args, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env)
    except OSError as e:
        raise RepoError(f"git could not be run: {e}")

    deadline = time.monotonic() + SEARCH_TIMEOUT
    out_fd = proc.stdout.fileno()
    err_fd = proc.stderr.fileno()
    open_fds = [out_fd, err_fd]
    buf = b""
    err_buf = bytearray()
    files = []
    by_path = {}
    allowed = {}
    total_lines = 0
    cut = False
    stopped = False

    def ingest(records):
        nonlocal total_lines, cut, stopped
        for rel_path, lineno, line_b in records:
            ok = allowed.get(rel_path)
            if ok is None:
                ok = opens(os.path.join(top, rel_path), None) is not None
                allowed[rel_path] = ok
            if not ok:
                continue
            entry = by_path.get(rel_path)
            if entry is None:
                if len(files) >= SEARCH_MAX_FILES:
                    cut = True
                    stopped = True
                    return
                entry = {"path": rel_path, "lines": []}
                by_path[rel_path] = entry
                files.append(entry)
            if len(entry["lines"]) >= SEARCH_MAX_LINES:
                entry["cut"] = True
                cut = True
                continue
            raw_text = line_b.decode("utf-8", "replace").rstrip("\r")
            entry["lines"].append({"line": lineno, "text": _snippet(raw_text, want)})
            total_lines += 1

    try:
        while open_fds and not stopped:
            left = deadline - time.monotonic()
            if left <= 0:
                cut = True
                stopped = True
                break
            try:
                ready, _, _ = select.select(open_fds, [], [], left)
            except OSError:
                break
            if not ready:
                cut = True
                stopped = True
                break
            for fd in ready:
                chunk = os.read(fd, BLOB_CHUNK)
                if not chunk:
                    open_fds.remove(fd)
                    continue
                if fd == err_fd:
                    if len(err_buf) < SEARCH_STDERR_CAP:
                        err_buf.extend(chunk[:SEARCH_STDERR_CAP - len(err_buf)])
                    continue
                buf += chunk
                records, buf = _parse_grep_records(buf, eof=False)
                ingest(records)
                if stopped:
                    break
        if not stopped and buf:
            records, _ = _parse_grep_records(buf, eof=True)
            ingest(records)
    finally:
        if stopped:
            proc.kill()
        try:
            rc = proc.wait(timeout=1)
        except subprocess.TimeoutExpired:
            proc.kill()
            rc = proc.wait()
        proc.stdout.close()
        proc.stderr.close()

    if not stopped and rc not in (0, 1):
        why = err_buf.decode("utf-8", "replace").strip().splitlines()
        raise RepoError(why[0] if why else "git grep failed")

    return {"root": top, "query": query, "path": where, "matches": files, "total": total_lines, "cut": cut}


def _trim_utf8(data):
    """Returns data without an incomplete UTF-8 character at its end."""
    for back in range(1, min(4, len(data)) + 1):
        byte = data[-back]
        if byte < 0x80:
            return data
        if byte >= 0xC0:
            need = 2 if byte < 0xE0 else (3 if byte < 0xF0 else 4)
            return data if back >= need else data[:-back]
    return data


def _blob_lines(f, size, want, lo, hi, tail):
    """Streams raw lines from f in chunks, capping line length and reply size."""
    digest = hashlib.sha1(b"blob %d\0" % size) if size <= MAX_OID else None
    head = bytearray()
    ring = deque(maxlen=want) if tail else None
    window_raw = [] if not tail else None
    carry = bytearray()
    carry_cut = False
    win_bytes = 0
    total = 0
    has_tail = False
    read_total = 0

    def append_carry(part):
        nonlocal carry_cut
        if carry_cut:
            return
        room = MAX_LINE_BYTES - len(carry)
        if len(part) > room:
            if room > 0:
                carry.extend(part[:room])
            carry_cut = True
        else:
            carry.extend(part)

    def push_line(raw_bytes, is_cut):
        nonlocal hi, win_bytes
        if tail:
            ring.append((raw_bytes, is_cut))
            return
        if lo <= total < hi:
            cost = len(raw_bytes) + 1
            if window_raw and win_bytes + cost > MAX_WINDOW_BYTES:
                hi = total
                return
            window_raw.append((raw_bytes, is_cut))
            win_bytes += cost

    while True:
        chunk = f.read(BLOB_CHUNK)
        if not chunk:
            break
        read_total += len(chunk)
        if read_total > MAX_BLOB:
            return {"tooBig": True, "size": max(size, read_total)}
        if len(head) < 8000:
            head.extend(chunk[:8000 - len(head)])
            if b"\0" in head:
                return {"binary": True, "size": size}
        if digest is not None:
            digest.update(chunk)
        if b"\n" not in chunk:
            has_tail = True
            if tail or lo <= total < hi:
                append_carry(chunk)
            continue
        if not tail and total >= hi:
            total += chunk.count(b"\n")
            has_tail = chunk[-1] != 10
            continue
        parts = chunk.split(b"\n")
        if tail or lo <= total < hi:
            append_carry(parts[0])
            push_line(bytes(carry), carry_cut)
        carry.clear()
        carry_cut = False
        total += 1
        mids = parts[1:-1]
        if tail and len(mids) > want:
            skip = len(mids) - want
            total += skip
            mids = mids[skip:]
        for mid in mids:
            if tail or lo <= total < hi:
                if len(mid) > MAX_LINE_BYTES:
                    push_line(mid[:MAX_LINE_BYTES], True)
                else:
                    push_line(mid, False)
            total += 1
        last_part = parts[-1]
        has_tail = bool(last_part)
        if has_tail and (tail or lo <= total < hi):
            append_carry(last_part)
    if has_tail:
        if tail or lo <= total < hi:
            push_line(bytes(carry), carry_cut)
        total += 1
    oid = digest.hexdigest() if digest is not None and read_total == size else ""
    if tail:
        kept = []
        acc = 0
        for item in reversed(ring):
            cost = len(item[0]) + 1
            if kept and acc + cost > MAX_WINDOW_BYTES:
                break
            kept.append(item)
            acc += cost
        kept.reverse()
    else:
        kept = window_raw
    return {"oid": oid, "size": read_total, "total": total, "items": kept}


def blob(cwd, path, rev="", first=1, lines=MAX_LINES, tail=False):
    """Returns a window of one file of the working tree.

    The window is lines, not bytes: the screen counts in lines, and a window
    that ends mid-line has to be stitched by whoever draws it. Streaming keeps
    multi-megabyte logs out of memory while counting true line numbers.
    """
    top, kept = _root(cwd)
    real = _file(top, path)
    if not os.path.isfile(real):
        raise RepoError("there is no such file in the working tree")
    # A directory git does not keep has no revision: no list of changes was
    # read from it, so there is nothing a window could have fallen behind.
    now = ""
    if kept:
        now = revision(top)
        if rev and rev != now:
            return {"stale": True, "rev": now}

    want = max(1, min(int(lines or MAX_LINES), MAX_LINES))
    start = max(1, int(first or 1))
    lo = start - 1
    hi = lo + want
    with open(real, "rb") as f:
        st = os.fstat(f.fileno())
        size = st.st_size
        mode = stat.filemode(st.st_mode)
        if size > MAX_BLOB:
            return {"rev": now, "path": path, "size": size, "mode": mode, "tooBig": True}
        scanned = _blob_lines(f, size, want, lo, hi, bool(tail))
    if scanned.get("tooBig"):
        return {"rev": now, "path": path, "size": scanned["size"], "mode": mode, "tooBig": True}
    if scanned.get("binary"):
        return {"rev": now, "path": path, "size": scanned["size"], "mode": mode, "binary": True}

    raw_items = scanned["items"]
    total = scanned["total"]
    actual_first = (total - len(raw_items) + 1) if tail and raw_items else (1 if tail else start)
    window = []
    cut_lines = []
    for i, (raw_line, is_cut) in enumerate(raw_items):
        if is_cut:
            window.append(_trim_utf8(raw_line).decode("utf-8", "replace") + "\u2026")
            cut_lines.append(actual_first + i)
        else:
            window.append(raw_line.decode("utf-8", "replace"))
    out = {
        "rev": now,
        "path": path,
        "size": scanned["size"],
        "mode": mode,
        "first": actual_first,
        "lines": window,
        "total": total,
        "more": actual_first - 1 + len(window) < total,
    }
    if cut_lines:
        out["cutLines"] = cut_lines
    if scanned["oid"]:
        out["oid"] = scanned["oid"]
    return out


def diff(cwd, path, base_named="", rev="", layer=""):
    """Returns the unified diff of one file, as text, for the service to cut up.

    Two diffs make the picture: what the commits of the branch did, and what
    the working tree has done since. They are asked for separately because a
    person reviewing needs to know which is which — "already in a commit" and
    "not yet" are different things to answer for.
    """
    top = _repo_dir(cwd)
    _file(top, path)
    head = _head(top)
    base, how = base_of(top, _branch(top), base_named)
    now = revision(top)
    if rev and rev != now:
        return {"stale": True, "rev": now}

    out = {"rev": now, "path": path, "base": base, "baseFrom": how}
    if layer in ("", "committed") and base and head:
        raw, cut = _run(top, "diff", "--full-index", f"{base}...HEAD", "--", path)
        out["committed"] = _text(raw)
        out["committedCut"] = cut
    if layer in ("", "worktree"):
        raw, cut = _run(top, "diff", "--full-index", _against(top, head), "--", path)
        text = _text(raw)
        if not text.strip():
            # An untracked file has nothing to diff against; git shows it only
            # when told to treat it as added.
            try:
                raw, cut = _run(top, "diff", "--full-index", "--no-index", "/dev/null", os.path.join(top, path))
            except RepoError:
                cut = False
            else:
                text = _text(raw)
        out["worktree"] = text
        out["worktreeCut"] = cut
    return out


def commit(cwd, sha):
    """Returns who wrote a commit and which conversation it was written in.

    The tie is not a guess: a session leaves its own name in a trailer of the
    commits it writes, and that name is the address of the conversation. A
    commit without the trailer was written by hand, and no conversation is
    made up for it.
    """
    top = _repo_dir(cwd)
    if not isinstance(sha, str) or not sha or any(c in sha for c in " \t\n:;|&"):
        raise RepoError("that is not a commit name")
    raw, _ = _run(top, "show", "-s", "--format=%H%n%an%n%aI%n%s%n%b", sha)
    text = _text(raw).split("\n")
    if len(text) < 4:
        raise RepoError("there is no such commit")
    session = ""
    for line in text[4:]:
        if line.startswith(SESSION_TRAILER):
            session = line[len(SESSION_TRAILER):].strip()
            break
    out = {"hash": text[0], "author": text[1], "at": text[2], "subject": text[3], "session": session}
    found = conversation_of(session, near=top) if session else None
    if found:
        out["conversation"] = found
    return out


BLAME_HEAD_RE = re.compile(r"^([0-9a-f]{40}) \d+ \d+")
UNCOMMITTED = "0" * 40
# One show for every commit of a window: the unit and record separators keep a
# subject with a newline or a trailer with a comma from splitting a record.
BLAME_FORMAT = "%H%x1f%an%x1f%aI%x1f%s%x1f%(trailers:key=Claude-Session,valueonly,separator=%x2C)%x1e"


def blame(cwd, path, rev="", first=1, lines=MAX_LINES):
    """Returns which commit last wrote each line of a window of one file.

    The window is the one the viewer reads the file by. A line the working
    tree wrote and nobody has committed belongs to no commit. The commits come
    once each, with the conversation they name; which conversation that is, is
    looked up when a line is opened, not for the whole window.
    """
    top = _repo_dir(cwd)
    real = _file(top, path)
    if not os.path.isfile(real):
        raise RepoError("there is no such file in the working tree")
    now = revision(top)
    if rev and rev != now:
        return {"stale": True, "rev": now}

    with open(real, "rb") as f:
        if os.fstat(f.fileno()).st_size > MAX_BLOB:
            raise RepoError("the file is too large to blame")
        total = 0
        last_byte = b""
        while True:
            chunk = f.read(BLOB_CHUNK)
            if not chunk:
                break
            total += chunk.count(b"\n")
            last_byte = chunk[-1:]
    if last_byte and last_byte != b"\n":
        total += 1
    start = max(1, int(first or 1))
    want = max(1, min(int(lines or MAX_LINES), MAX_LINES))
    if start > max(total, 1):
        return {"rev": now, "path": path, "first": start, "blame": [], "commits": {}, "total": total}
    last = min(start + want - 1, max(total, 1))

    raw, _ = _run(top, "blame", "--porcelain", "-L", f"{start},{last}", "--", path)
    shas = []
    for line in _text(raw).split("\n"):
        found = BLAME_HEAD_RE.match(line)
        if found:
            shas.append(found.group(1))

    commits = {}
    known = sorted({s for s in shas if s != UNCOMMITTED})
    if known:
        raw, _ = _run(top, "show", "-s", "--no-patch", f"--format={BLAME_FORMAT}", *known)
        for record in _text(raw).split("\x1e"):
            parts = record.strip("\n").split("\x1f")
            if len(parts) != 5:
                continue
            sha, author, at, subject, session = parts
            commits[sha] = {"author": author, "at": at, "subject": subject,
                            "session": session.split(",")[0].strip()}
    return {
        "rev": now,
        "path": path,
        "first": start,
        "blame": ["" if s == UNCOMMITTED else s for s in shas],
        "commits": commits,
        "total": total,
    }


def answer(request):
    """Dispatches one repo request. Every reply says which operation it answers."""
    if not isinstance(request, dict):
        return {"ok": False, "error": "the repo request is not an object"}
    op = request.get("op")
    cwd = request.get("cwd")
    try:
        if op == "refs":
            out = refs(cwd)
        elif op == "changes":
            out = changes(cwd, str(request.get("base") or ""))
        elif op == "tree":
            out = tree(cwd, str(request.get("path") or ""))
        elif op == "find":
            out = find(cwd, str(request.get("query") or ""), str(request.get("path") or ""))
        elif op == "search":
            out = search(cwd, str(request.get("query") or ""), str(request.get("path") or ""))
        elif op == "blob":
            out = blob(cwd, str(request.get("path") or ""), str(request.get("rev") or ""),
                       request.get("first") or 1, request.get("lines") or MAX_LINES,
                       bool(request.get("tail")))
        elif op == "diff":
            out = diff(cwd, str(request.get("path") or ""), str(request.get("base") or ""),
                       str(request.get("rev") or ""), str(request.get("layer") or ""))
        elif op == "commit":
            out = commit(cwd, str(request.get("hash") or ""))
        elif op == "blame":
            out = blame(cwd, str(request.get("path") or ""), str(request.get("rev") or ""),
                        request.get("first") or 1, request.get("lines") or MAX_LINES)
        else:
            return {"ok": False, "error": f"there is no such repo operation: {op!r}"}
    except NotARepo as e:
        return {"ok": True, "op": op, "repo": {"noRepo": True, "root": e.path}}
    except RepoError as e:
        return {"ok": False, "error": str(e)}
    except (OSError, ValueError) as e:
        return {"ok": False, "error": f"the repository was not read: {e}"}
    return {"ok": True, "op": op, "repo": out}
