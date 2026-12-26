"""Live child sessions opened through session_open, matched against the panel snapshot.

The executor keeps an ownership record in <kept_dir>/opened/<key>.json for each
session_open child, naming the parent conversation in "conversation". Records
outlive closed children, so only children currently present in the collector's
live snapshot are returned for the subagents list — matching crew_status and
keeping the list short.
"""

import datetime as dt
import json
import os
import threading

import held
from sesstate.background import ACTIVE
from sesstate.feed import _agent_seen
from sesstate.limits import MAX_ITEMS

_cache_lock = threading.Lock()
_cache_root = ""
_dir_mtime_ns = None
_file_cache = {}
_by_parent = {}

_live_lock = threading.Lock()
_live_rows = []


def opened_dir():
    """Returns the directory where the executor writes session_open ownership records."""
    return os.path.join(held.kept_dir(), "opened")


def set_live(rows):
    """Publishes the latest collected live session rows for chat state lookups."""
    snap = [dict(r) for r in (rows or ()) if isinstance(r, dict)]
    with _live_lock:
        global _live_rows
        _live_rows = snap


def live_rows():
    """Returns the most recently collected live session rows."""
    with _live_lock:
        return list(_live_rows)


def _utc_iso(stamp):
    if not isinstance(stamp, str) or not stamp:
        return ""
    try:
        ts = dt.datetime.fromisoformat(stamp.replace("Z", "+00:00")).timestamp()
    except ValueError:
        return stamp
    return dt.datetime.fromtimestamp(ts, dt.timezone.utc).isoformat().replace("+00:00", "Z")


def _ms_iso(value):
    if isinstance(value, bool) or not isinstance(value, (int, float)) or value <= 0:
        return ""
    try:
        return dt.datetime.fromtimestamp(value / 1000.0, dt.timezone.utc).isoformat().replace("+00:00", "Z")
    except (ValueError, OverflowError, OSError):
        return ""


def _records_by_parent():
    """Returns opening records grouped by parent conversation UUID, cached per file mtime/size."""
    global _cache_root, _dir_mtime_ns, _file_cache, _by_parent
    root = opened_dir()
    try:
        dir_st = os.stat(root)
    except OSError:
        with _cache_lock:
            if _cache_root == root:
                _dir_mtime_ns = None
                _file_cache = {}
                _by_parent = {}
        return {}

    with _cache_lock:
        if _cache_root != root:
            _cache_root = root
            _dir_mtime_ns = None
            _file_cache = {}
            _by_parent = {}
        # stream.Keep writes a temp file and renames it into opened/, which
        # bumps the directory mtime on every create, update or owner transfer;
        # skip scanning thousands of unchanged files on warm lookups.
        elif _dir_mtime_ns == dir_st.st_mtime_ns and len(_file_cache) > 64:
            return _by_parent
        cached = dict(_file_cache)

    try:
        entries = list(os.scandir(root))
    except OSError:
        return {}

    next_cache = {}
    changed = False
    for entry in entries:
        name = entry.name
        if not name.endswith(".json") or name.startswith("."):
            continue
        try:
            st = entry.stat(follow_symlinks=True)
        except OSError:
            continue
        sig = (st.st_mtime_ns, st.st_size)
        hit = cached.get(name)
        if hit is not None and hit[0] == sig:
            next_cache[name] = hit
            continue
        changed = True
        try:
            with open(entry.path, encoding="utf-8") as f:
                data = json.load(f)
        except (OSError, ValueError):
            data = None
        rec = None
        if isinstance(data, dict):
            conv = data.get("conversation")
            if isinstance(conv, str) and conv:
                rec = {
                    "key": name[:-len(".json")],
                    "conversation": conv,
                    "session": data.get("session") if isinstance(data.get("session"), str) else "",
                    "sessionId": data.get("sessionId") if isinstance(data.get("sessionId"), str) else "",
                    "agent": data.get("agent") if isinstance(data.get("agent"), str) else "",
                }
        next_cache[name] = (sig, rec)

    if len(next_cache) != len(cached):
        changed = True

    if changed:
        grouped = {}
        for _, rec in next_cache.values():
            if rec is not None:
                grouped.setdefault(rec["conversation"], []).append(rec)
        with _cache_lock:
            if _cache_root == root:
                _dir_mtime_ns = dir_st.st_mtime_ns
                _file_cache = next_cache
                _by_parent = grouped
            return grouped

    with _cache_lock:
        if _cache_root == root:
            _dir_mtime_ns = dir_st.st_mtime_ns
            return _by_parent
        return {}


def _child_status(row):
    if (row.get("status") == "waiting" or row.get("waitingFor")
            or row.get("ask") or row.get("permission")):
        return "waiting"
    if row.get("status") == "busy" or row.get("compacting"):
        return ACTIVE
    return "idle"


def _child_at(row, status):
    if status == "waiting":
        ask = row.get("ask")
        if isinstance(ask, dict) and isinstance(ask.get("at"), str) and ask["at"]:
            return _utc_iso(ask["at"])
    if status in (ACTIVE, "waiting"):
        stamp = _ms_iso(row.get("statusUpdatedAt"))
        if stamp:
            return stamp
    return _utc_iso(row.get("startedAt") or "") or _ms_iso(row.get("statusUpdatedAt"))


def children_of(parent_sid, live=None):
    """Returns live session_open children of parent_sid in WorkAgent shape."""
    if not isinstance(parent_sid, str) or not parent_sid:
        return []
    rows = list(live) if live is not None else live_rows()
    if not rows:
        return []
    records = _records_by_parent().get(parent_sid)
    if not records:
        return []

    by_key = {}
    by_sid_no_key = {}
    by_agent_sid = {}
    for row in rows:
        if not isinstance(row, dict):
            continue
        okey = row.get("openedKey") or ""
        sid = row.get("sessionId") or ""
        if okey:
            by_key[okey] = row
        elif sid:
            by_sid_no_key[sid] = row
        if row.get("agent") in ("codex", "agy") and sid:
            by_agent_sid[sid] = row

    out = []
    seen = set()
    for rec in records:
        key = rec["key"]
        rec_sid = rec["sessionId"]
        # Match using the same rule as internal/session/crew.go crewLive.
        row = (by_key.get(key)
               or (by_sid_no_key.get(rec_sid) if rec_sid else None)
               or by_agent_sid.get(key))
        if row is None:
            continue
        child_sid = row.get("sessionId") or ""
        if child_sid == parent_sid:
            continue
        session_name = row.get("session") or ""
        if not session_name:
            continue
        dedup = (child_sid, session_name)
        if dedup in seen:
            continue
        seen.add(dedup)

        agent_kind = row.get("agent") or "claude"
        name = (row.get("title") or session_name) if agent_kind == "codex" else session_name
        status = _child_status(row)
        item = {
            "kind": "session",
            "agent": agent_kind,
            "session": session_name,
            "name": name,
            "status": status,
            "at": _child_at(row, status),
        }
        if child_sid:
            item["id"] = child_sid
        if isinstance(row.get("role"), str) and row["role"]:
            item["text"] = row["role"]
        if isinstance(row.get("model"), str) and row["model"]:
            item["model"] = row["model"]
        if row.get("tokens"):
            item["tokens"] = row["tokens"]
            item["limit"] = row.get("limit") or 0
            item["limitKnown"] = bool(row.get("limitKnown"))
        last = _utc_iso(row.get("lastRequestAt") or "") or _ms_iso(row.get("statusUpdatedAt"))
        if last:
            item["last"] = last
        out.append(item)
    return out


def helper_identities():
    """Returns (keys, session_ids) of every session_open ownership record."""
    keys, sids = set(), set()
    for records in _records_by_parent().values():
        for rec in records:
            if rec["key"]:
                keys.add(rec["key"])
            if rec["sessionId"]:
                sids.add(rec["sessionId"])
    return keys, sids


def is_helper(row, keys, sids):
    """Reports whether a live session row matches a session_open ownership record."""
    okey = row.get("openedKey") or ""
    sid = row.get("sessionId") or ""
    if okey and okey in keys:
        return True
    if sid and (sid in keys or (not okey and sid in sids)):
        return True
    return False


def merge_agents(native, children):
    """Merges live session_open children with native subagents.

    Working entries stay first; live waiting/idle child sessions stand ahead of
    finished native subagents so long-lived leads do not lose live children to
    the MAX_ITEMS cap.
    """
    native = list(native or ())
    children = list(children or ())
    if not children:
        return native
    combined = native + children
    active = sorted((a for a in combined if a.get("status") == ACTIVE), key=_agent_seen, reverse=True)
    live_children = sorted(
        (a for a in children if a.get("status") != ACTIVE), key=_agent_seen, reverse=True
    )
    rest_native = sorted(
        (a for a in native if a.get("status") != ACTIVE), key=_agent_seen, reverse=True
    )
    return (active + live_children + rest_native)[:MAX_ITEMS]
