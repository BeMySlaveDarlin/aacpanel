"""Archive of sessions: claude's conversations straight from the transcripts, codex's threads and agy's conversations beside them."""

import contextlib
import datetime
import glob
import json
import os
import re
import threading
import time

import agy_archive
import codex_archive
import contours
import held
import models
import paths

PROJECTS = os.environ.get("AACP_CLAUDE_PROJECTS")
LIVE = os.environ.get("AACP_CLAUDE_SESSIONS")
_live_cache = threading.local()


@contextlib.contextmanager
def live_snapshot():
    """Caches parsed session JSON files per directory for one pass."""
    if getattr(_live_cache, "dirs", None) is not None:
        yield
        return
    _live_cache.dirs = {}
    try:
        yield
    finally:
        _live_cache.dirs = None


def live_entries(root):
    """Returns sorted (path, data) pairs for JSON files in root, cached during live_snapshot()."""
    key = os.path.normpath(root)
    dirs = getattr(_live_cache, "dirs", None)
    if dirs is not None and key in dirs:
        return dirs[key]
    out = []
    try:
        names = sorted(os.listdir(root))
    except OSError:
        names = []
    for name in names:
        if not name.endswith(".json"):
            continue
        path = os.path.join(root, name)
        try:
            with open(path, encoding="utf-8") as f:
                data = json.load(f)
        except (OSError, ValueError):
            continue
        if isinstance(data, dict):
            out.append((path, data))
    if dirs is not None:
        dirs[key] = out
    return out


def profile_dirs():
    """Returns pairs of profile and conversation directory, the personal one first."""
    if PROJECTS:
        return [("", PROJECTS)]
    return [(name, path) for name, _, path in contours.walked("projects")]


def resolve_profiles(profiles):
    """Returns profile and directory pairs for the requested contours, in registry order.

    Asked for nothing in particular, the archive answers for every contour of the
    machine. The panel names the contour it wants — a page per contour, so that a
    busy one does not push a quiet one off the screen — and what is left asking
    for nothing is a caller with no map of contours at all, which is exactly the
    caller that wants to see everything there is. The price is the size of the
    answer: a page over every contour is sorted by the time of the last message,
    so it is dominated by whichever contour was worked in last.
    """
    pairs = profile_dirs()
    if not pairs:
        return []
    if not profiles:
        return pairs
    wanted = {_named(p) for p in profiles}
    # A config directory names the conversations it reads, wherever they lie:
    # a home moved into a working contour leaves a link to the home of its
    # account at its old place, the map goes on naming the contour by it, and
    # the accounts of the contour share one directory of conversations, walked
    # under whichever config directory leads to it first.
    read = {os.path.realpath(os.path.join(p, "projects")) for p in profiles if not PROJECTS and p.startswith("/")}
    return [(name, d) for name, d in pairs if name in wanted or os.path.realpath(d) in read]


def _named(pick):
    """Returns the contour a pick names: a name as it is, a config directory by the contour the host lists it under.

    A home moved into a working contour leaves a link to the home of its
    account at its old place, which the host lists no more and the map goes on
    naming the contour by: it names the working contour it leads into, whose
    codex homes are named after it too.
    """
    if PROJECTS or not pick.startswith("/"):
        return pick
    want = os.path.normpath(pick)
    for name, d in contours.profiles():
        if os.path.normpath(d) == want:
            return name
    for name, d in contours.agy_homes():
        if os.path.normpath(d) == want:
            return name
    return contours.working_contour(os.path.realpath(want)) or pick


def live_dirs():
    """Returns the live session directories of every contour, the personal one first."""
    return contours.dirs("sessions", LIVE)


def daemon_helper(data):
    """Reports whether this is a helper process of the background daemon, such as an unclaimed spare, rather than a session."""
    return (data.get("kind") or "").startswith("bg-")


INDEX_PATH = os.environ.get("AACP_SESSIONS_INDEX", paths.state("sessions-index.json"))

HOME_SLUG = os.path.expanduser("~").replace("/", "-")

UUID_RE = re.compile(r"^[0-9a-fA-F-]{36}$")

DEFAULT_LIMIT = 20
MAX_LIMIT = 100

MODEL_LIMITS = models.MODEL_LIMITS
DEFAULT_LIMIT_TOKENS = models.DEFAULT_LIMIT_TOKENS
limit_for = models.limit_for


# How far back to look for the last stamp before reading the whole transcript.
TAIL_STEPS = (64 * 1024, 1024 * 1024)


def tail_stamp(path, size):
    """Returns the last stamp of a transcript, reading no more of its tail than it takes."""
    for back in TAIL_STEPS + (size,):
        start = max(0, size - back)
        out = ""
        try:
            with open(path, "rb") as f:
                f.seek(start)
                for line in f:
                    try:
                        record = json.loads(line)
                    except ValueError:
                        continue
                    if isinstance(record, dict) and record.get("timestamp"):
                        out = record["timestamp"]
        except OSError:
            return ""
        if out or start == 0:
            return out
    return ""


def seconds(stamp):
    """Returns the stamp in seconds, or None when it cannot be read."""
    if not isinstance(stamp, str) or not stamp:
        return None
    try:
        return datetime.datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp()
    except ValueError:
        return None


class Index:
    """Transcript parsing with memory: what is counted is not counted again.

    One index serves every request, and the requests arrive in threads of their
    own: the panel asks for each contour separately, so three pages are being
    built while a fourth is being written to disk. json.dump walks the very
    dictionaries the other threads are adding to, and a dictionary that changes
    size mid-walk raises — the answer is then lost and the panel shows that
    contour as unavailable. Everything that touches the three dictionaries holds
    the lock; reading a transcript, which is the slow part, does not.
    """

    def __init__(self, path=INDEX_PATH):
        self.path = path
        self.scanned = {}
        self.names = {}
        self.stamps = {}
        self.dirty = False
        self.lock = threading.RLock()
        self.load()

    def load(self):
        try:
            with open(self.path, encoding="utf-8") as f:
                saved = json.load(f)
        except (OSError, ValueError):
            return
        if not isinstance(saved, dict):
            return
        scanned = saved.get("scanned")
        names = saved.get("names")
        stamps = saved.get("stamps")
        if isinstance(scanned, dict):
            self.scanned = {k: v for k, v in scanned.items() if isinstance(v, dict)}
        if isinstance(names, dict):
            self.names = {k: v for k, v in names.items() if isinstance(v, str)}
        if isinstance(stamps, dict):
            self.stamps = {k: v for k, v in stamps.items() if isinstance(v, dict)}

    def save(self):
        """Writes the index atomically, with nothing changing under the writer."""
        with self.lock:
            if not self.dirty:
                return
            tmp = self.path + ".tmp"
            try:
                os.makedirs(os.path.dirname(self.path), exist_ok=True)
                with open(tmp, "w", encoding="utf-8") as f:
                    json.dump({"scanned": self.scanned, "names": self.names,
                               "stamps": self.stamps}, f)
                os.replace(tmp, self.path)
                self.dirty = False
            except OSError:
                pass

    def live_files(self):
        """Returns the live session files of every contour."""
        out = []
        for live in live_dirs():
            out.extend(glob.glob(os.path.join(live, "*.json")))
        return out

    def observe(self):
        """Remembers the names of live sessions while they are alive."""
        for root in live_dirs():
            for _, data in live_entries(root):
                sid, name = data.get("sessionId"), data.get("name")
                if not sid or not isinstance(name, str) or not name:
                    continue
                if name.startswith("tmp-"):
                    continue
                if daemon_helper(data):
                    continue
                with self.lock:
                    if self.names.get(sid) != name:
                        self.names[sid] = name
                        self.dirty = True
        for data in held.agy_sessions():
            sid, name = data.get("sessionId"), data.get("name")
            if not sid or not isinstance(name, str) or not name or name.startswith("tmp-"):
                continue
            with self.lock:
                if self.names.get(sid) != name:
                    self.names[sid] = name
                    self.dirty = True
        self.save()

    def entry(self, path, size, mtime, profile):
        """Returns the parse of one transcript, from memory or from disk."""
        sid = os.path.basename(path)[:-len(".jsonl")]
        with self.lock:
            was = self.scanned.get(sid)
            # Cached parses must carry the input timestamp as well as prompts.
            if was and was.get("size") == size and was.get("mtime") == mtime and "lastTurnAt" in was:
                if was.get("profile") != profile:
                    was["profile"] = profile
                    self.dirty = True
                return was
        # The transcript is read without the lock: it is the slow part, and two
        # threads reading the same one cost a repeated read, not a wrong answer.
        found = scan(path)
        found.update({"sessionId": sid, "size": size, "mtime": mtime, "profile": profile,
                      "slug": os.path.basename(os.path.dirname(path))})
        with self.lock:
            self.scanned[sid] = found
            self.stamps.pop(sid, None)
            self.dirty = True
        return found

    def when(self, sid, path, size, mtime):
        """Returns when the conversation last spoke: the stamp the card shows, in seconds.

        The time a file was touched is not it: claude appends a title or a mode to an old
        transcript long after the talk ended, and sorting by that throws a conversation of
        last spring over today's.
        """
        with self.lock:
            was = self.scanned.get(sid)
            if was and was.get("size") == size and was.get("mtime") == mtime:
                at = seconds(was.get("lastAt"))
                return mtime if at is None else at
            seen = self.stamps.get(sid)
            fresh = bool(seen) and seen.get("size") == size and seen.get("mtime") == mtime

        if not fresh:
            # Reading the tail of a transcript is disk work, so it happens with
            # the lock down, the same way a full parse does.
            seen = {"size": size, "mtime": mtime, "lastAt": tail_stamp(path, size)}
            with self.lock:
                self.stamps[sid] = seen
                self.dirty = True
        at = seconds(seen.get("lastAt"))
        return mtime if at is None else at

    def directory(self, sid, path, size, mtime):
        with self.lock:
            was = self.scanned.get(sid)
            if was and was.get("size") == size and was.get("mtime") == mtime:
                return was.get("cwd") or ""
        # Ownership needs only the first cwd, not the tokens of every transcript
        # in a cold archive. The full parse stays on the page being returned.
        from chat.locate import transcript_cwd
        return transcript_cwd(path)

    def agy_entry(self, conv):
        """Returns the parse of one agy conversation, from memory or from disk."""
        sid, path, db_path, size, mtime, profile = (
            conv["id"], conv["transcript"], conv["db"], conv["size"], conv["mtime"], conv["contour"],
        )
        with self.lock:
            was = self.scanned.get(sid)
            if (was and was.get("agent") == agy_archive.AGENT and was.get("size") == size
                    and was.get("mtime") == mtime and "lastTurnAt" in was):
                if was.get("profile") != profile:
                    was["profile"] = profile
                    self.dirty = True
                return was
        found = agy_archive.scan(path, db_path)
        found.update({"sessionId": sid, "size": size, "mtime": mtime, "profile": profile, "slug": ""})
        with self.lock:
            self.scanned[sid] = found
            self.stamps.pop(sid, None)
            self.dirty = True
        return found

    def agy_when(self, conv):
        """Returns when an agy conversation last spoke, in seconds."""
        sid, path, size, mtime = conv["id"], conv["transcript"], conv["size"], conv["mtime"]
        with self.lock:
            was = self.scanned.get(sid)
            if (was and was.get("agent") == agy_archive.AGENT
                    and was.get("size") == size and was.get("mtime") == mtime):
                at = seconds(was.get("lastAt"))
                return mtime if at is None else at
            seen = self.stamps.get(sid)
            fresh = bool(seen) and seen.get("size") == size and seen.get("mtime") == mtime

        if not fresh:
            seen = {"size": size, "mtime": mtime, "lastAt": agy_archive.tail_stamp(path, size)}
            with self.lock:
                self.stamps[sid] = seen
                self.dirty = True
        at = seconds(seen.get("lastAt"))
        return mtime if at is None else at

    def agy_directory(self, conv):
        sid, size, mtime = conv["id"], conv["size"], conv["mtime"]
        with self.lock:
            was = self.scanned.get(sid)
            if (was and was.get("agent") == agy_archive.AGENT
                    and was.get("size") == size and was.get("mtime") == mtime):
                return was.get("cwd") or ""
        return agy_archive.metadata(conv["db"]).get("cwd") or ""

    def page(self, limit=DEFAULT_LIMIT, offset=0, skip=(), profile=None, profiles=None, under=None, conversations=None,
             under_paths=None, exclude_paths=None, path_roots=None, project=None, q=""):
        """Returns a page of the archive for the named profiles, the freshest first.

        With a directory, only the conversations that ran in it or below it: the
        directory claude keeps a transcript under names the one it ran in, so a
        directory of the project itself is taken by its name, and one below it,
        whose name another directory beside the project could share, by what
        the transcript says.

        The threads of codex stand among the conversations of claude, by the
        time of their last change: a contour's codex home is the one named after
        it.
        """
        limit = max(1, min(int(limit or DEFAULT_LIMIT), MAX_LIMIT))
        offset = max(0, int(offset or 0))
        skip = set(skip or ())
        wanted_ids = set(conversations or ())
        def wanted_id(sid):
            return not wanted_ids or sid in wanted_ids or any(
                len(prefix) >= 8 and sid.startswith(prefix) for prefix in wanted_ids)

        wanted = [p for p in (profiles or ()) if p] or ([profile] if profile else [])
        picked = resolve_profiles(wanted)
        under = (under or "").rstrip("/")
        own = slug_of(under) if under else ""
        directories = tuple(dict.fromkeys(p.rstrip("/") for p in (under_paths or ())
                                          if isinstance(p, str) and p.rstrip("/")))
        excluded = tuple(p.rstrip("/") for p in (exclude_paths or ()) if isinstance(p, str) and p.rstrip("/"))
        roots = tuple(p.rstrip("/") for p in (path_roots or ()) if isinstance(p, str) and p.rstrip("/"))
        ownership = ProjectFilter(project, roots) if project else None
        query = q.strip().casefold()
        slugs = {}
        for directory in directories:
            slugs.setdefault(slug_of(directory), directory)

        # A conversation is the time it last spoke, the time its file was
        # touched, its file, and the thread of codex it is, None for claude's.
        files = []
        for thread in codex_archive.threads({_named(p) for p in wanted}, None if directories or ownership else under, skip):
            if not wanted_id(thread["id"]):
                continue
            if ownership:
                if not ownership.matches(thread["id"], thread["cwd"]):
                    continue
            elif directories and not project_directory(thread["cwd"], under, directories, excluded, roots):
                continue
            if query and query not in codex_archive.present(thread)["name"].casefold():
                continue
            at = thread["updatedMs"] / 1000
            files.append((at, at, thread["rollout"], 0, thread["contour"], thread))
        for conv in agy_archive.conversations({_named(p) for p in wanted}, skip):
            sid = conv["id"]
            if not wanted_id(sid):
                continue
            lin = agy_archive.lineage(conv["home"], sid)
            if lin["subagent"]:
                if not wanted_ids:
                    continue
                conv = dict(conv, lineage=lin)
            cwd = None
            if ownership:
                cwd = self.agy_directory(conv)
                if not ownership.matches(sid, cwd):
                    continue
            elif directories:
                cwd = self.agy_directory(conv).rstrip("/")
                if not project_directory(cwd, under, directories, excluded, roots):
                    continue
            elif under:
                cwd = self.agy_directory(conv)
                if not agy_archive.matches_under(cwd, under):
                    continue
            if query:
                if cwd is None:
                    cwd = self.agy_directory(conv)
                if query not in agy_archive.name_of(sid, cwd, self.names)[0].casefold():
                    continue
            files.append((self.agy_when(conv), conv["mtime"], conv["transcript"], conv["size"],
                          conv["contour"], conv))
        for contour, root in picked:
            for path in glob.glob(os.path.join(root, "*", "*.jsonl")):
                name = os.path.basename(path)
                if not UUID_RE.match(name[:-len(".jsonl")]):
                    continue
                if name[:-len(".jsonl")] in skip:
                    continue
                try:
                    st = os.stat(path)
                except OSError:
                    continue
                if st.st_size < 2:
                    continue
                sid = name[:-len(".jsonl")]
                if not wanted_id(sid):
                    continue
                cwd = None
                if ownership:
                    cwd = self.directory(sid, path, st.st_size, st.st_mtime)
                    slug = os.path.basename(os.path.dirname(path))
                    if not ownership.matches(sid, cwd, slug):
                        continue
                elif directories:
                    slug = os.path.basename(os.path.dirname(path))
                    if not any(slug == s or slug.startswith(s + "-") for s in slugs):
                        continue
                    # A moved transcript's slug names its new directory while
                    # its cwd can still belong to another current project.
                    cwd = (self.entry(path, st.st_size, st.st_mtime, contour).get("cwd") or slugs.get(slug, "")).rstrip("/")
                    if not project_directory(cwd, under, directories, excluded, roots):
                        continue
                elif own and not self.ran_under(path, st.st_size, st.st_mtime, contour, under, own):
                    continue
                if query:
                    if not self.names.get(sid) and cwd is None:
                        cwd = self.directory(sid, path, st.st_size, st.st_mtime)
                    if query not in name_of(sid, cwd or "", self.names)[0].casefold():
                        continue
                files.append((self.when(sid, path, st.st_size, st.st_mtime),
                              st.st_mtime, path, st.st_size, contour, None))
        files.sort(key=lambda f: (f[0], f[1], f[2]), reverse=True)

        rows = []
        for _, mtime, path, size, contour, extra in files[offset:]:
            if extra and "rollout" in extra:
                rows.append(codex_archive.present(extra))
            elif extra and "transcript" in extra:
                rows.append(agy_archive.present(self.agy_entry(extra), self.names, lineage=extra.get("lineage")))
            else:
                rows.append(present(self.entry(path, size, mtime, contour), self.names))
            if len(rows) >= limit:
                break
        self.save()
        return {"rows": rows, "total": len(files), "limit": limit, "offset": offset}

    def recent_names(self, days=7):
        """Returns the latest archived conversation per session name within days."""
        days = max(1, min(int(days or 7), 30))
        cutoff = time.time() - days * 86400
        best = {}

        def keep(name, sid, at, profile, alias=""):
            if not name or not sid or name.startswith("tmp-"):
                return
            was = best.get(name)
            if was is not None and (was[0], was[1]["id"]) >= (at, sid):
                return
            stamp = datetime.datetime.fromtimestamp(at, datetime.timezone.utc) \
                .isoformat(timespec="milliseconds").replace("+00:00", "Z")
            row = {"name": name, "id": sid, "lastAt": stamp, "profile": profile or ""}
            if alias and alias != name:
                row["alias"] = alias
            best[name] = (at, row)

        for thread in codex_archive.threads():
            at = thread["updatedMs"] / 1000
            if at < cutoff:
                continue
            name, _ = codex_archive.name_of(thread)
            addr = "codex-" + thread["id"].replace("-", "")[-8:]
            keep(name, thread["id"], at, thread["contour"], alias=addr)

        for conv in agy_archive.conversations():
            if conv["mtime"] < cutoff:
                continue
            sid = conv["id"]
            if agy_archive.lineage(conv["home"], sid)["subagent"]:
                continue
            at = self.agy_when(conv)
            if at < cutoff:
                continue
            cwd = self.agy_directory(conv)
            name, _ = agy_archive.name_of(sid, cwd, self.names)
            keep(name, sid, at, conv["contour"])

        for contour, root in resolve_profiles(None):
            for path in glob.glob(os.path.join(root, "*", "*.jsonl")):
                filename = os.path.basename(path)
                sid = filename[:-len(".jsonl")]
                if not UUID_RE.match(sid):
                    continue
                try:
                    st = os.stat(path)
                except OSError:
                    continue
                if st.st_size < 2 or st.st_mtime < cutoff:
                    continue
                at = self.when(sid, path, st.st_size, st.st_mtime)
                if at < cutoff:
                    continue
                cwd = self.directory(sid, path, st.st_size, st.st_mtime)
                name, _ = name_of(sid, cwd or "", self.names)
                keep(name, sid, at, contour)

        self.save()
        ordered = sorted(best.values(), key=lambda pair: (-pair[0], pair[1]["name"]))
        return [row for _, row in ordered]


    def ran_under(self, path, size, mtime, contour, under, own):
        """Reports whether a transcript ran in a directory or below it."""
        slug = os.path.basename(os.path.dirname(path))
        if slug == own:
            return True
        if not slug.startswith(own + "-"):
            return False
        cwd = (self.entry(path, size, mtime, contour).get("cwd") or "").rstrip("/")
        return paths.under(cwd, under)


def project_directory(cwd, current, directories, excluded, roots):
    """Current project paths win over every former path, nearest current root first."""
    def holds(directory):
        return cwd == directory or paths.under(cwd, directory) and (
            not roots or any(p != directory and paths.under(directory, p) for p in roots))

    claimed = max((p for p in excluded if holds(p)), key=len, default="")
    if claimed:
        return holds(current) and len(current) > len(claimed)
    return holds(current) or any(paths.under(cwd, p) for p in directories if p != current)


class ProjectFilter:
    """The map's directory ownership, then transcript slugs, then the saved census."""

    def __init__(self, project, roots):
        self.id = project["id"]
        self.roots = roots
        self.worktrees = project.get("worktrees") or {}
        self.saved = set(project.get("saved") or ())
        self.current, self.previous, self.slugs = {}, {}, {}
        for p in project["paths"]:
            self.current.setdefault(p["path"].rstrip("/"), p["id"])
            self.slugs.setdefault(slug_of(p["path"]), p["id"])
            for old in p.get("previousPaths") or ():
                self.previous.setdefault(old, p["id"])

    def owning(self, directory, previous=False, worktrees=True):
        def climb():
            return (os.path.isabs(directory) and directory != "/") if previous else any(
                directory.startswith(root + "/") for root in self.roots)

        while climb():
            found = self.previous.get(directory) if previous else self.current.get(directory)
            if previous and directory in self.current:
                found = None
            if found:
                return found
            main = self.worktrees.get(directory) if worktrees else None
            if main:
                found = self.owning(main, previous, worktrees=False)
                if found:
                    return found
            directory = os.path.dirname(directory)
        return None

    def matches(self, sid, cwd, slug=""):
        directory = cwd.strip().rstrip("/")
        found = None
        if directory:
            found = self.current.get(directory) or self.owning(os.path.normpath(directory))
            if not found:
                clean = os.path.normpath(directory)
                if clean not in self.current:
                    found = self.previous.get(clean)
                found = found or self.owning(clean, previous=True)
        found = found or (self.slugs.get(slug) if slug else None)
        return found == self.id if found else sid in self.saved


def slug_of(directory):
    """Returns the name claude keeps the transcripts of a directory under."""
    return re.sub(r"[/._]", "-", directory.rstrip("/"))


# How many of the person's last messages a card keeps, and how much of each:
# the screen names the conversation by the last one that says something, and
# the very last is often a short "go on".
PROMPTS_KEPT = 4
PROMPT_MAX = 240


def prompt_of(record):
    """Returns what the person wrote in a record, or an empty string."""
    # Imported here: the feed imports the archive, and the other way round at
    # the top of the file would be a circle.
    from chat.harness import strip_panel_note, unwrap_pasted

    if record.get("type") != "user" or record.get("isMeta") or record.get("scheduledTaskId"):
        return ""
    if (record.get("origin") or {}).get("kind") == "peer":
        return ""
    content = (record.get("message") or {}).get("content")
    if isinstance(content, list):
        if any(isinstance(b, dict) and b.get("type") == "tool_result" for b in content):
            return ""
        content = " ".join(b.get("text") or "" for b in content if isinstance(b, dict) and b.get("type") == "text")
    if not isinstance(content, str):
        return ""
    text = strip_panel_note(unwrap_pasted(content.strip())).strip()
    if not text or text.startswith("<") or "system-reminder" in text[:200] or text.startswith("[Request interrupted"):
        return ""
    text = " ".join(text.split())
    return text if len(text) <= PROMPT_MAX else text[:PROMPT_MAX - 1].rstrip() + "…"


def empty_scan(with_prompts=True):
    """Returns an empty transcript summary dict."""
    out = {
        "cwd": "", "model": "", "effort": "", "mode": "",
        "startedAt": "", "lastAt": "", "lastRequestAt": "", "lastTurnAt": "",
        "tokens": 0, "tokensMax": 0, "tokensIn": 0, "tokensOut": 0,
        "messages": 0, "compacts": 0,
        "stale": False,
    }
    if with_prompts:
        out["prompts"] = []
    return out


def take_record(out, record, with_prompts=True):
    """Folds one parsed transcript record into a summary dict from empty_scan()."""
    stamp = record.get("timestamp")
    if stamp:
        if not out["startedAt"]:
            out["startedAt"] = stamp
        out["lastAt"] = stamp
    if not out["cwd"] and record.get("cwd"):
        out["cwd"] = record["cwd"]
    if record.get("isCompactSummary"):
        out["compacts"] += 1
        out["stale"] = out["tokens"] > 0
    if record.get("type") in ("user", "assistant"):
        out["messages"] += 1
    if with_prompts:
        said = prompt_of(record)
        if said:
            out["prompts"] = (out["prompts"] + [said])[-PROMPTS_KEPT:]
    out["effort"] = record.get("effort") or out["effort"]
    out["mode"] = record.get("permissionMode") or out["mode"]
    message = record.get("message") or {}
    content = message.get("content")
    # Tool results and compact summaries continue the current turn;
    # messages, including panel instructions and pictures, start one.
    if (record.get("type") == "user" and not record.get("isMeta")
            and not record.get("isCompactSummary")
            and (isinstance(content, str) and content.strip()
                 or isinstance(content, list) and any(
                     isinstance(b, dict) and b.get("type") in ("text", "image") for b in content)
                 and not any(isinstance(b, dict) and b.get("type") == "tool_result" for b in content))):
        out["lastTurnAt"] = stamp or out["lastTurnAt"]
    usage = message.get("usage")
    if not usage or message.get("model") == "<synthetic>":
        return
    total = (usage.get("input_tokens", 0)
             + usage.get("cache_creation_input_tokens", 0)
             + usage.get("cache_read_input_tokens", 0))
    out["tokens"] = total
    out["tokensMax"] = max(out["tokensMax"], total)
    out["tokensIn"] += total
    out["tokensOut"] += usage.get("output_tokens", 0)
    out["lastRequestAt"] = stamp or out["lastRequestAt"]
    out["model"] = message.get("model") or out["model"]
    out["stale"] = False


def scan(path):
    """Returns everything the archive card needs, in one pass over the transcript."""
    out = empty_scan(with_prompts=True)
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            try:
                record = json.loads(line)
            except ValueError:
                continue
            if not isinstance(record, dict):
                continue
            take_record(out, record, with_prompts=True)
    return out


def present(found, names):
    """Returns the archive row the panel expects, built from a parse."""
    sid = found["sessionId"]
    cwd = found.get("cwd") or ""
    name, guessed = name_of(sid, cwd, names)

    limit, known = limit_for(found.get("model"))
    tokens = found.get("tokens") or 0
    peak = found.get("tokensMax") or 0
    if peak > limit:
        limit, known = DEFAULT_LIMIT_TOKENS, False
    return {
        "sessionId": sid,
        "name": name,
        "nameGuessed": guessed,
        "cwd": cwd,
        "profile": found.get("profile") or "",
        "slug": found.get("slug") or "",
        "home": bool(cwd) and cwd.rstrip("/") == os.path.expanduser("~"),
        "model": found.get("model") or "",
        "effort": found.get("effort") or "",
        "pct": round(tokens / limit * 100, 1) if limit else 0.0,
        "pctMax": round(peak / limit * 100, 1) if limit else 0.0,
        "tokens": tokens,
        "tokensMax": peak,
        "limit": limit,
        "limitKnown": known,
        "messages": found.get("messages") or 0,
        "compacts": found.get("compacts") or 0,
        "stale": bool(found.get("stale")),
        "startedAt": found.get("startedAt") or "",
        "lastAt": found.get("lastAt") or "",
        "lastRequestAt": found.get("lastRequestAt") or "",
        "noRequests": not found.get("lastRequestAt"),
        "prompts": list(found.get("prompts") or []),
    }


def name_of(sid, cwd, names):
    name = names.get(sid)
    return (name, False) if name else (os.path.basename(cwd.rstrip("/")) or cwd or sid[:8], True)
