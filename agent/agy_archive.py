"""Archive and metadata of agy (Gemini) conversations.

agy writes each conversation's steps as NDJSON in
<home>/antigravity-cli/brain/<uuid>/.system_generated/logs/transcript_full.jsonl
and stores its workspace directory and creation time in a per-conversation
SQLite database <home>/antigravity-cli/conversations/<uuid>.db
(table trajectory_metadata_blob, row id='main', protobuf wire format).

The collector runs under ProtectHome=read-only, so SQLite databases are opened
read-only with a fallback to mode=ro&immutable=1 when no shared-memory file can
be created next to a WAL-mode database.
"""

import datetime
import json
import os
import re
import sqlite3
import sys
import threading
import urllib.parse

import contours
import held
import models
import paths

AGENT = "agy"
TRANSCRIPT = "transcript_full.jsonl"
UUID_RE = re.compile(r"^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$")

# How far back to look for the last created_at stamp before reading the whole
# transcript, matching Claude's archive tail scan.
TAIL_STEPS = (64 * 1024, 1024 * 1024)
PROMPTS_KEPT = 4
PROMPT_MAX = 240

_said = set()
_meta_cache = {}
_summaries_cache = {}
_summaries_lock = threading.Lock()
MAX_META_CACHE = 1024


def say(where, err):
    """Logs why an agy database was not read, once per reason."""
    line = f"{where}: {err}"
    if line in _said:
        return
    _said.add(line)
    print(f"aacpanel-agent: the agy archive of {line}", file=sys.stderr, flush=True)


def connect(path):
    """Opens a conversation SQLite database read-only, tolerating read-only filesystems.

    A live conversation in WAL mode already has a -shm file beside it, so
    mode=ro reads even uncheckpointed rows. On a read-only filesystem without a
    -shm file (such as an archived conversation under ProtectHome=read-only),
    mode=ro fails to create -shm; reopening with mode=ro&immutable=1 reads the
    database without touching the directory.
    """
    quoted = urllib.parse.quote(path, safe="/")
    db = sqlite3.connect(f"file:{quoted}?mode=ro", uri=True)
    try:
        db.execute("SELECT 1 FROM trajectory_metadata_blob LIMIT 1")
        return db
    except sqlite3.OperationalError:
        db.close()
    return sqlite3.connect(f"file:{quoted}?mode=ro&immutable=1", uri=True)


def _connect_ro(path, table):
    """Opens a SQLite database read-only, returning None when table is missing."""
    quoted = urllib.parse.quote(path, safe="/")
    db = sqlite3.connect(f"file:{quoted}?mode=ro", uri=True)
    try:
        db.execute(f"SELECT 1 FROM {table} LIMIT 1")
        return db
    except sqlite3.OperationalError as err:
        db.close()
        if "no such table" in str(err).lower():
            return None
    db = sqlite3.connect(f"file:{quoted}?mode=ro&immutable=1", uri=True)
    try:
        db.execute(f"SELECT 1 FROM {table} LIMIT 1")
        return db
    except sqlite3.OperationalError as err:
        db.close()
        if "no such table" in str(err).lower():
            return None
        raise


def summaries(home):
    """Reads conversation lineage rows from <home>/antigravity-cli/conversation_summaries.db."""
    if not home:
        return {}
    db_path = os.path.join(home, "antigravity-cli", "conversation_summaries.db")
    try:
        st = os.stat(db_path)
    except OSError:
        return {}
    try:
        wst = os.stat(db_path + "-wal")
        wal_key = (wst.st_size, wst.st_mtime_ns)
    except OSError:
        wal_key = (0, 0)
    key = (st.st_size, st.st_mtime_ns, wal_key[0], wal_key[1])
    with _summaries_lock:
        hit = _summaries_cache.get(db_path)
        if hit and hit[0] == key:
            return hit[1]
    try:
        db = _connect_ro(db_path, "conversation_summaries")
        if db is None:
            return {}
        try:
            rows = db.execute(
                "SELECT conversation_id, nesting_depth, parent_conversation_id, agent_name "
                "FROM conversation_summaries"
            ).fetchall()
        finally:
            db.close()
    except (sqlite3.Error, OSError) as e:
        say(db_path, e)
        return {}
    table = {}
    for cid, depth, parent, agent_name in rows:
        if not isinstance(cid, str) or not cid:
            continue
        table[cid] = (
            int(depth or 0),
            parent.strip() if isinstance(parent, str) else "",
            agent_name.strip() if isinstance(agent_name, str) else "",
        )
    with _summaries_lock:
        if len(_summaries_cache) >= MAX_META_CACHE:
            _summaries_cache.clear()
        _summaries_cache[db_path] = (key, table)
    return table


def lineage(home, sid):
    """Returns subagent status, depth, agentName and root ancestor id for sid in home."""
    empty = {"subagent": False, "depth": 0, "agentName": "", "root": ""}
    if not home or not sid:
        return empty
    rows = summaries(home)
    row = rows.get(sid)
    if row is None:
        return empty
    depth, parent, agent_name = row
    if depth <= 0 and not parent:
        return {"subagent": False, "depth": depth, "agentName": agent_name, "root": ""}
    cur = parent
    seen = {sid}
    root = ""
    for _ in range(64):
        if not cur or cur in seen:
            root = ""
            break
        seen.add(cur)
        prow = rows.get(cur)
        if prow is None:
            root = cur
            break
        pdepth, pparent, _ = prow
        if pdepth == 0 and not pparent:
            root = cur
            break
        if not pparent or pparent in seen:
            root = ""
            break
        cur = pparent
    return {
        "subagent": True,
        "depth": depth,
        "agentName": agent_name,
        "root": root,
    }


def _varint(buf, pos):
    """Reads one unsigned base-128 protobuf varint starting at pos."""
    value, shift = 0, 0
    end = len(buf)
    while pos < end and shift < 70:
        byte = buf[pos]
        pos += 1
        value |= (byte & 0x7F) << shift
        if not (byte & 0x80):
            return value, pos
        shift += 7
    return None, end


def _fields(buf):
    """Yields (field_number, wire_type, value) from a protobuf wire-format buffer."""
    pos, end = 0, len(buf)
    while pos < end:
        tag, pos = _varint(buf, pos)
        if tag is None:
            break
        field, wire = tag >> 3, tag & 7
        if field == 0:
            break
        if wire == 0:
            val, pos = _varint(buf, pos)
            if val is None:
                break
            yield field, wire, val
        elif wire == 1:
            if pos + 8 > end:
                break
            yield field, wire, buf[pos:pos + 8]
            pos += 8
        elif wire == 2:
            length, pos = _varint(buf, pos)
            if length is None or pos + length > end:
                break
            yield field, wire, buf[pos:pos + length]
            pos += length
        elif wire == 5:
            if pos + 4 > end:
                break
            yield field, wire, buf[pos:pos + 4]
            pos += 4
        else:
            break


def _uri_to_path(raw):
    """Converts a file:// workspace URI or absolute path into a filesystem path."""
    if not isinstance(raw, str):
        return ""
    text = raw.strip()
    if text.startswith("file://"):
        parsed = urllib.parse.urlparse(text)
        if parsed.scheme == "file" and parsed.path:
            return urllib.parse.unquote(parsed.path)
        return ""
    return text if os.path.isabs(text) else ""


def _utc_seconds(ts):
    if not isinstance(ts, int) or isinstance(ts, bool) or ts <= 0:
        return ""
    try:
        return datetime.datetime.fromtimestamp(ts, datetime.timezone.utc) \
            .isoformat(timespec="seconds").replace("+00:00", "Z")
    except (OverflowError, OSError, ValueError):
        return ""


def decode_metadata(blob):
    """Extracts cwd, createdAt (ISO UTC) and conversationId from a trajectory_metadata_blob.

    Observed protobuf layout of trajectory_metadata_blob (id='main'):
      field 1 (message): workspace entry; sub-field 1 is a file:// URI.
      field 2 (message): Timestamp; sub-field 1 is epoch seconds.
      field 6 (string):  conversation UUID.
      field 7 (string):  fallback workspace file:// URI.
    """
    if not isinstance(blob, (bytes, bytearray, memoryview)) or not blob:
        return {"cwd": "", "createdAt": "", "conversationId": ""}
    buf = bytes(blob)
    cwd, fallback_cwd, created_sec, conv_id = "", "", 0, ""
    for field, wire, val in _fields(buf):
        if field == 1 and wire == 2 and not cwd:
            for sub_field, sub_wire, sub_val in _fields(val):
                if sub_field == 1 and sub_wire == 2:
                    found = _uri_to_path(sub_val.decode("utf-8", "replace"))
                    if found:
                        cwd = found
                        break
        elif field == 2 and wire == 2 and not created_sec:
            for sub_field, sub_wire, sub_val in _fields(val):
                if sub_field == 1 and sub_wire == 0 and sub_val > 0:
                    created_sec = sub_val
                    break
        elif field == 6 and wire == 2 and not conv_id:
            conv_id = val.decode("utf-8", "replace").strip()
        elif field == 7 and wire == 2 and not fallback_cwd:
            fallback_cwd = _uri_to_path(val.decode("utf-8", "replace"))
    return {
        "cwd": cwd or fallback_cwd,
        "createdAt": _utc_seconds(created_sec),
        "conversationId": conv_id,
    }


def metadata(db_path):
    """Reads cwd and createdAt from conversations/<uuid>.db, cached by stat."""
    empty = {"cwd": "", "createdAt": "", "conversationId": ""}
    if not db_path:
        return empty
    try:
        st = os.stat(db_path)
    except OSError:
        return empty
    key = (st.st_size, st.st_mtime_ns)
    hit = _meta_cache.get(db_path)
    if hit and hit[0] == key:
        return dict(hit[1])
    try:
        db = connect(db_path)
        try:
            row = db.execute("SELECT data FROM trajectory_metadata_blob WHERE id = 'main'").fetchone()
        finally:
            db.close()
    except (sqlite3.Error, OSError) as e:
        say(db_path, e)
        return empty
    found = decode_metadata(row[0]) if row and row[0] else empty
    if len(_meta_cache) >= MAX_META_CACHE:
        _meta_cache.clear()
    _meta_cache[db_path] = (key, found)
    return dict(found)


def tail_stamp(path, size):
    """Returns the last created_at stamp of an agy transcript, reading the tail first."""
    for back in TAIL_STEPS + (size,):
        start = max(0, size - back)
        out = ""
        try:
            with open(path, "rb") as f:
                f.seek(start)
                for raw in f:
                    try:
                        record = json.loads(raw)
                    except ValueError:
                        continue
                    if isinstance(record, dict) and isinstance(record.get("created_at"), str) and record["created_at"]:
                        out = record["created_at"]
        except OSError:
            return ""
        if out or start == 0:
            return out
    return ""


def homes(wanted=None):
    """Returns the agy homes of the named contours, every one without names, as pairs of contour and directory."""
    pairs = contours.agy_homes()
    if not wanted:
        return pairs
    return [(contour, home) for contour, home in pairs if contour in wanted]


def conversations(wanted=None, skip=()):
    """Yields archived agy conversation descriptors across agy homes.

    Each descriptor carries id, contour, home, transcript, db, size and mtime.
    Duplicate directories reached through symlinks are walked once.
    """
    skip = set(skip or ())
    seen_brains, seen_ids = set(), set()
    for contour, home in homes(wanted):
        brain = os.path.join(home, "antigravity-cli", "brain")
        real = os.path.realpath(brain)
        if real in seen_brains or not os.path.isdir(brain):
            continue
        seen_brains.add(real)
        try:
            entries = sorted(os.listdir(brain))
        except OSError:
            continue
        for sid in entries:
            if not UUID_RE.match(sid) or sid in skip or sid in seen_ids:
                continue
            transcript = os.path.join(brain, sid, ".system_generated", "logs", TRANSCRIPT)
            try:
                st = os.stat(transcript)
            except OSError:
                continue
            if st.st_size < 2:
                continue
            seen_ids.add(sid)
            db_path = os.path.join(home, "antigravity-cli", "conversations", f"{sid}.db")
            yield {
                "id": sid,
                "contour": contour,
                "home": home,
                "transcript": transcript,
                "db": db_path if os.path.isfile(db_path) else "",
                "size": st.st_size,
                "mtime": st.st_mtime,
            }


def _prompt_of(record, agy_chat, harness):
    """Returns the human prompt summary of a USER_INPUT step, or empty."""
    if record.get("type") != "USER_INPUT":
        return ""
    text = agy_chat.unwrap_user(record.get("content") or "")
    if not text or harness.service(text, "", 0) is not None or text.startswith("<"):
        return ""
    text = " ".join(text.split())
    return text if len(text) <= PROMPT_MAX else text[:PROMPT_MAX - 1].rstrip() + "…"


def _scan_transcript(path):
    """Returns all archive metrics of an agy transcript in one pass."""
    from chat import agy as agy_chat, harness

    out = {
        "model": "", "effort": "",
        "startedAt": "", "lastAt": "", "lastRequestAt": "", "lastTurnAt": "",
        "tokens": 0, "tokensMax": 0, "tokensIn": 0, "tokensOut": 0,
        "messages": 0, "compacts": 0,
        "stale": False, "prompts": [],
    }
    raw_model = ""
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            try:
                rec = json.loads(line)
            except ValueError:
                continue
            if not isinstance(rec, dict):
                continue
            kind = rec.get("type")
            stamp = rec.get("created_at") if isinstance(rec.get("created_at"), str) else ""
            if stamp:
                if not out["startedAt"]:
                    out["startedAt"] = stamp
                out["lastAt"] = stamp
            if kind == "CHECKPOINT":
                out["compacts"] += 1
                out["stale"] = out["tokens"] > 0
            elif kind == "USER_INPUT":
                out["messages"] += 1
                if stamp:
                    out["lastTurnAt"] = stamp
                said = _prompt_of(rec, agy_chat, harness)
                if said:
                    out["prompts"] = (out["prompts"] + [said])[-PROMPTS_KEPT:]
            elif kind == "PLANNER_RESPONSE":
                out["messages"] += 1
                if isinstance(rec.get("model"), str) and rec["model"]:
                    raw_model = rec["model"]
                total, tin, tout = agy_chat.step_tokens(rec)
                if total > 0:
                    out["tokens"] = total
                    out["tokensMax"] = max(out["tokensMax"], total)
                    out["tokensIn"] += tin
                    out["tokensOut"] += tout
                    out["lastRequestAt"] = stamp or out["lastRequestAt"]
                    out["stale"] = False
    out["model"], out["effort"] = agy_chat.split_model(raw_model)
    return out


def scan(transcript_path, db_path=""):
    """Returns the archive fields of one agy conversation from its transcript and SQLite metadata."""
    found = _scan_transcript(transcript_path)
    meta = metadata(db_path) if db_path else {"cwd": "", "createdAt": ""}
    cwd = meta.get("cwd") or ""
    started = found.get("startedAt") or ""
    created = meta.get("createdAt") or ""
    if created and (not started or created < started):
        started = created
    found["cwd"] = cwd
    found["startedAt"] = started
    found["agent"] = AGENT
    return found


def name_of(sid, cwd, names):
    """Returns the display name of an archived agy conversation and whether it was guessed."""
    name = names.get(sid) or held.given_name(sid)
    if name:
        return name, False
    return os.path.basename((cwd or "").rstrip("/")) or cwd or f"agy-{sid[-8:]}", True


def present(found, names, lineage=None):
    """Returns the archive row of an agy conversation, in the shape of a claude conversation's."""
    sid = found["sessionId"]
    cwd = found.get("cwd") or ""
    name, guessed = name_of(sid, cwd, names)

    model = found.get("model") or ""
    limit, known = models.limit_for(model)
    tokens = found.get("tokens") or 0
    peak = found.get("tokensMax") or 0
    if peak > limit:
        limit, known = models.DEFAULT_LIMIT_TOKENS, False
    row = {
        "sessionId": sid,
        "agent": AGENT,
        "name": name,
        "nameGuessed": guessed,
        "cwd": cwd,
        "profile": found.get("profile") or "",
        "slug": "",
        "home": bool(cwd) and cwd.rstrip("/") == os.path.expanduser("~"),
        "model": model,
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
    if lineage and lineage.get("subagent"):
        row["subagent"] = True
        if lineage.get("root"):
            row["subagentOf"] = lineage["root"]
        if lineage.get("agentName"):
            row["subagentName"] = lineage["agentName"]
    return row


def matches_under(cwd, under):
    """Reports whether cwd lies in or below under."""
    return bool(cwd) and paths.under(cwd.rstrip("/"), (under or "").rstrip("/"))
