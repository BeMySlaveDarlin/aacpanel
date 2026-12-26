"""One agy (Gemini) transcript_full.jsonl to the rows of an hourly aggregate.

agy writes per-call token counts on every PLANNER_RESPONSE (and optionally
CHECKPOINT) step with uncached input_tokens, separate cache_read_tokens, and
output_tokens (which already includes thinking tokens). Native subagent
conversations live under their own UUID and attach to their root conversation
from conversation_summaries.db when present.
"""

import datetime
import json
import os

import agy_archive
from chat import agy as agy_chat

from .parse import Parsed, _bucket, _cut, _event, _idle, _mark, _ms
from .scan import head_sum

LOOKBACK_STEPS = (64 << 10, 1 << 20)
LOOKBACK_MARKS = (b"PLANNER_RESPONSE", b"USER_INPUT", b"CHECKPOINT")
KNOWN_TYPES = frozenset({"USER_INPUT", "PLANNER_RESPONSE", "GENERIC", "SYSTEM_MESSAGE", "CHECKPOINT"})


def is_agy_transcript(path):
    """Reports whether path points to a Gemini transcript_full.jsonl file."""
    return os.path.basename(path or "") == agy_chat.TRANSCRIPT


def parse_agy_file(path, offset=0, contour=""):
    """Parses a Gemini transcript_full.jsonl from byte offset to its end."""
    own_id = agy_chat.session_id(path)
    home = agy_chat.home_of(path)
    meta = agy_archive.metadata(agy_chat.db_of(path)) if home and own_id else {}
    if not own_id:
        cand = _str(meta.get("conversationId"))
        if agy_chat.UUID_RE.match(cand):
            own_id = cand

    lin = agy_archive.lineage(home, own_id) if home and own_id else {}
    if lin.get("subagent"):
        root = _str(lin.get("root"))
        if agy_chat.UUID_RE.match(root) and root != own_id:
            session_id = root
        else:
            session_id = own_id
        agent = own_id
        agent_kind = _str(lin.get("agentName")) or "subagent"
        agents = [own_id] if own_id else []
    else:
        session_id = own_id
        agent = ""
        agent_kind = ""
        agents = [""]

    cwd = _str(meta.get("cwd"))
    if not cwd and lin.get("subagent") and home and session_id != own_id:
        root_db = os.path.join(home, "antigravity-cli", "conversations", f"{session_id}.db")
        cwd = _str(agy_archive.metadata(root_db).get("cwd"))
    created_at = _utc_stamp(_str(meta.get("createdAt")))

    session = {
        "sessionId": session_id,
        "agent": "agy",
        "contour": contour,
        "cwd": cwd,
        "gitBranch": "",
        "version": "",
        "startedAt": created_at,
        "endedAt": created_at,
        "agents": agents,
    }

    rows, tools, events, hours = {}, {}, {}, {}
    pending_tools = []
    last_model = ""
    last_user_ms = None
    last_answer_ms = None
    first_hour = ""
    records = 0
    complete_lines = 0
    json_dicts = 0
    known_records = 0
    done_planner = 0
    tokenized_planner = 0
    missing_stamp = 0
    pos = offset

    with open(path, "rb") as f:
        if offset:
            last_model, last_user_ms, last_answer_ms = _lookback(f, offset)
            f.seek(offset)
        for raw in f:
            start = pos
            pos += len(raw)
            if not raw.endswith(b"\n"):
                break
            if not raw.strip():
                continue
            complete_lines += 1
            try:
                r = json.loads(raw)
            except ValueError:
                continue
            if not isinstance(r, dict):
                continue
            json_dicts += 1
            records += 1

            kind = r.get("type")
            if kind not in KNOWN_TYPES:
                continue
            known_records += 1

            stamp = _utc_stamp(_str(r.get("created_at")))
            bucket = _bucket(stamp)
            if not first_hour and bucket:
                first_hour = bucket
            _touch_times(session, stamp)
            _mark(hours, bucket, start)

            if kind == "USER_INPUT":
                pending_tools = []
                ms = _ms(stamp) if stamp else None
                if bucket:
                    ev = _event(events, bucket, agent)
                    ev["messages"] += 1
                    if r.get("source") == "USER_EXPLICIT" and last_answer_ms is not None and ms is not None and ms >= last_answer_ms:
                        _idle(ev, ms - last_answer_ms)
                last_answer_ms = None
                if ms is not None:
                    last_user_ms = ms
                continue

            if kind == "PLANNER_RESPONSE":
                pending_tools = []
                if bucket:
                    _event(events, bucket, agent)["messages"] += 1
                status = _str(r.get("status"))
                if status == "ERROR":
                    # A call that failed midway is still paid for.
                    inp, out, cache, cache_wr, has_tokens = _tokens(r)
                    if bucket:
                        _event(events, bucket, agent)["apiErrors"] += 1
                        if has_tokens and (inp + out + cache + cache_wr) > 0:
                            model = agy_chat.split_model(_str(r.get("model")))[0] or last_model
                            _fold_step(rows, bucket, model, agent, agent_kind,
                                       inp, out, cache, cache_wr, False, None)
                    continue
                if status == "CANCELED" and bucket:
                    _event(events, bucket, agent)["interrupts"] += 1
                if stamp:
                    ms = _ms(stamp)
                    if ms is not None:
                        last_answer_ms = ms
                base_model = agy_chat.split_model(_str(r.get("model")))[0]
                if base_model:
                    last_model = base_model
                inp, out, cache, cache_wr, has_tokens = _tokens(r)
                if status in ("", "DONE"):
                    done_planner += 1
                if has_tokens:
                    tokenized_planner += 1
                    if not bucket:
                        missing_stamp += 1
                    else:
                        latency = None
                        if last_user_ms is not None:
                            ms = _ms(stamp)
                            if ms is not None and ms >= last_user_ms:
                                latency = ms - last_user_ms
                            last_user_ms = None
                        has_thinking = isinstance(r.get("thinking"), str) and bool(r["thinking"].strip())
                        _fold_step(rows, bucket, base_model or last_model, agent, agent_kind,
                                   inp, out, cache, cache_wr, has_thinking, latency)
                if status != "CANCELED" and bucket:
                    calls = r.get("tool_calls")
                    if isinstance(calls, list):
                        for tc in calls:
                            if not isinstance(tc, dict):
                                continue
                            raw_name = _str(tc.get("name")) or "?"
                            raw_args = tc.get("args") if isinstance(tc.get("args"), dict) else {}
                            norm = agy_chat.normalize_tool(raw_name, raw_args)[0]
                            key = _add_tool(tools, bucket, agent, norm)
                            explicit = _str(tc.get("id")) or _str(tc.get("tool_call_id"))
                            pending_tools.append((explicit, key))
                continue

            if kind == "GENERIC":
                key = _pop_tool(pending_tools, r)
                if key is not None and (_str(r.get("status")) in ("ERROR", "INVALID") or _str(r.get("error"))):
                    tools[key]["errors"] += 1
                continue

            if kind == "CHECKPOINT":
                pending_tools = []
                if bucket:
                    _event(events, bucket, agent)["compacts"] += 1
                inp, out, cache, cache_wr, has_tokens = _tokens(r)
                if has_tokens and (inp + out + cache + cache_wr) > 0 and bucket:
                    model = agy_chat.split_model(_str(r.get("model")))[0] or last_model
                    _fold_step(rows, bucket, model, agent, agent_kind,
                               inp, out, cache, cache_wr, False, None)
                continue

    if complete_lines > 0 and json_dicts == 0:
        raise ValueError("unrecognized Gemini transcript format: no JSON objects")
    if json_dicts > 0 and known_records == 0:
        raise ValueError("unrecognized Gemini transcript format: unknown step types")
    if done_planner > 0 and tokenized_planner == 0:
        raise ValueError("unrecognized Gemini transcript format: PLANNER_RESPONSE carries no token counts")
    if tokenized_planner > 0 and missing_stamp == tokenized_planner:
        raise ValueError("unrecognized Gemini transcript format: missing created_at timestamps")
    if complete_lines > 0 and not session_id:
        raise ValueError("unrecognized Gemini transcript path: missing conversation UUID")

    rewind = False
    if offset and first_hour:
        before = len(rows) + len(tools) + len(events)
        rows = {k: v for k, v in rows.items() if v["bucket"] >= first_hour}
        tools = {k: v for k, v in tools.items() if v["bucket"] >= first_hour}
        events = {k: v for k, v in events.items() if v["bucket"] >= first_hour}
        rewind = before != len(rows) + len(tools) + len(events)

    return Parsed(
        rows=sorted(rows.values(), key=lambda x: (x["bucket"], x["model"], x["agent"])),
        tools=sorted(tools.values(), key=lambda x: (x["bucket"], x["agent"], x["tool"])),
        events=sorted(events.values(), key=lambda x: (x["bucket"], x["agent"])),
        session=session,
        offset=_cut(hours, pos, offset),
        head_sum=head_sum(path),
        records=records,
        since=first_hour,
        rewind=rewind,
    )


def _lookback(f, offset):
    """Recovers last model and turn timestamps before offset on incremental reads."""
    for back in LOOKBACK_STEPS + (offset,):
        start = max(0, offset - back)
        model, last_user_ms, last_answer_ms, flags = _scan_prefix(f, start, offset)
        if start == 0:
            return model, last_user_ms, last_answer_ms
        user_ok = (flags["saw_user"] or flags["saw_tokenized"]) and not flags["first_cleared"]
        answer_ok = flags["saw_user"] or flags["saw_answer"]
        if model and user_ok and answer_ok:
            return model, last_user_ms, last_answer_ms
    return "", None, None


def _scan_prefix(f, start, offset):
    model = ""
    last_user_ms = None
    last_answer_ms = None
    flags = {"saw_user": False, "saw_answer": False, "saw_tokenized": False, "first_cleared": False}

    def feed(raw):
        nonlocal model, last_user_ms, last_answer_ms
        if not any(m in raw for m in LOOKBACK_MARKS):
            return
        try:
            r = json.loads(raw)
        except ValueError:
            return
        if not isinstance(r, dict):
            return
        kind = r.get("type")
        stamp = _utc_stamp(_str(r.get("created_at")))
        ms = _ms(stamp) if stamp else None
        if kind == "USER_INPUT":
            flags["saw_user"] = True
            last_answer_ms = None
            if ms is not None:
                last_user_ms = ms
            flags["first_cleared"] = False
            return
        if kind != "PLANNER_RESPONSE":
            return
        status = _str(r.get("status"))
        if status == "ERROR":
            return
        flags["saw_answer"] = True
        if ms is not None:
            last_answer_ms = ms
        base_model = agy_chat.split_model(_str(r.get("model")))[0]
        if base_model:
            model = base_model
        _, _, _, _, has_tokens = _tokens(r)
        if has_tokens:
            if not flags["saw_tokenized"] and not flags["saw_user"] and last_user_ms is not None:
                flags["first_cleared"] = True
            flags["saw_tokenized"] = True
            last_user_ms = None
            flags["first_cleared"] = False

    try:
        f.seek(start)
        if start > 0:
            chunk = f.read(offset - start)
            cut = chunk.find(b"\n")
            if cut < 0:
                return model, last_user_ms, last_answer_ms, flags
            for raw in chunk[cut + 1:].split(b"\n"):
                if raw:
                    feed(raw)
        else:
            pos = 0
            while pos < offset:
                raw = f.readline()
                if not raw or pos + len(raw) > offset or not raw.endswith(b"\n"):
                    break
                pos += len(raw)
                feed(raw)
    except OSError:
        pass
    return model, last_user_ms, last_answer_ms, flags


def _tokens(r):
    inp = _int(r.get("input_tokens"))
    out = _int(r.get("output_tokens"))
    if inp is None and out is None:
        return 0, 0, 0, 0, False
    cache = _int(r.get("cache_read_tokens")) or 0
    cache_wr = _int(r.get("cache_creation_tokens"))
    if cache_wr is None:
        cache_wr = _int(r.get("cache_write_tokens")) or 0
    return inp or 0, out or 0, cache, cache_wr, True


def _fold_step(rows, bucket, model, agent, agent_kind, inp, out, cache, cache_wr, thinking, latency):
    key = (bucket, model, agent, "", "")
    row = rows.get(key)
    if row is None:
        row = rows[key] = {
            "bucket": bucket, "model": model, "agent": agent,
            "speed": "", "serviceTier": "", "agentKind": agent_kind,
            "answers": 0, "inputTokens": 0, "outputTokens": 0,
            "cacheRead": 0, "cacheCreation": 0, "cache1h": 0, "cache5m": 0,
            "iterations": 0, "thinking": 0,
            "latencyMsSum": 0, "latencyMsMax": 0,
        }
    row["answers"] += 1
    row["inputTokens"] += inp
    row["outputTokens"] += out
    row["cacheRead"] += cache
    row["cacheCreation"] += cache_wr
    if thinking:
        row["thinking"] += 1
    if latency is not None:
        row["latencyMsSum"] += latency
        row["latencyMsMax"] = max(row["latencyMsMax"], latency)


def _add_tool(tools, bucket, agent, name):
    key = (bucket, agent, name)
    row = tools.get(key)
    if row is None:
        row = tools[key] = {"bucket": bucket, "agent": agent, "tool": name, "calls": 0, "errors": 0}
    row["calls"] += 1
    return key


def _pop_tool(pending, record):
    if not pending:
        return None
    explicit = _str(record.get("tool_call_id")) or _str(record.get("call_id"))
    if explicit:
        for i, (cid, key) in enumerate(pending):
            if cid == explicit:
                pending.pop(i)
                return key
    return pending.pop(0)[1]


def _utc_stamp(stamp):
    if not stamp:
        return ""
    if stamp.endswith("Z"):
        return stamp
    try:
        dt = datetime.datetime.fromisoformat(stamp)
    except ValueError:
        return stamp
    if dt.tzinfo is None:
        return stamp
    return dt.astimezone(datetime.timezone.utc).isoformat().replace("+00:00", "Z")


def _touch_times(session, stamp):
    if not stamp:
        return
    if not session["startedAt"] or stamp < session["startedAt"]:
        session["startedAt"] = stamp
    if stamp > session["endedAt"]:
        session["endedAt"] = stamp


def _str(v):
    return v if isinstance(v, str) else ""


def _int(v):
    if isinstance(v, bool) or not isinstance(v, int) or v < 0:
        return None
    return v
