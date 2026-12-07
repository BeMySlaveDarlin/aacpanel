"""One codex rollout to the rows of an hourly aggregate.

Codex writes cumulative token totals in event_msg records of type token_count
and repeats the last total on status updates and after compaction. This parser
tracks the delta between consecutive totals and looks back before offset on
incremental reads so neither repeated events nor multi-round scans count any
tokens twice.
"""

import json
import os
import re

from .parse import Parsed, _bucket, _cut, _event, _idle, _mark, _ms
from .scan import head_sum

UUID_RE = re.compile(r"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

# session_meta carries base instructions that can run to tens of kilobytes.
HEAD_LIMIT = 1 << 20
HEAD_LINES = 16

LOOKBACK_STEPS = (64 << 10, 1 << 20)
LOOKBACK_MARKS = (b"token_count", b"turn_context", b"token_usage_record",
                  b"UserMessage", b"AgentMessage", b"user_message", b"agent_message")

FAILED = ("failed", "declined")
AGENT_CALLS = {
    "spawn_agent": "Agent",
    "send_input": "SendInput",
    "resume_agent": "ResumeAgent",
    "wait": "Wait",
    "wait_agent": "Wait",
    "close_agent": "CloseAgent",
    "send_message": "SendMessage",
    "followup_task": "FollowupTask",
    "interrupt_agent": "InterruptAgent",
    "list_agents": "ListAgents",
}


def is_codex_rollout(path):
    """Reports whether a path is a codex rollout rather than a claude transcript."""
    name = os.path.basename(path or "")
    return name.startswith("rollout-") and name.endswith(".jsonl")


def parse_codex_file(path, offset=0, contour=""):
    """Parses a codex rollout from byte offset to its end."""
    head = _read_head(path)
    own_id = head["ownId"]
    parent_id = head["parentId"]
    agent_kind = head["agentKind"]

    if parent_id and parent_id != own_id:
        session_id = parent_id
        agent = own_id
        agents = [own_id] if own_id else []
    else:
        session_id = own_id
        agent = ""
        agents = [""]

    session = {
        "sessionId": session_id,
        "agent": "codex",
        "contour": contour,
        "cwd": head["cwd"],
        "gitBranch": head["gitBranch"],
        "version": head["version"],
        "startedAt": head["startedAt"],
        "endedAt": head["startedAt"],
        "agents": agents,
    }

    rows, tools, events = {}, {}, {}
    hours = {}
    prev_total = None
    model = ""
    tier = ""
    last_user_ms = None
    last_answer_ms = None
    first_hour = ""
    records = 0
    seen_meta = False
    pos = offset

    with open(path, "rb") as f:
        if offset:
            seen_meta = True
            prev_total, model, tier, last_user_ms, last_answer_ms = _lookback(f, offset, own_id)
            f.seek(offset)
        for raw in f:
            start = pos
            pos += len(raw)
            if not raw.endswith(b"\n"):
                break
            try:
                r = json.loads(raw)
            except ValueError:
                continue
            if not isinstance(r, dict):
                continue
            records += 1

            kind = r.get("type")
            payload = r.get("payload")
            if not isinstance(payload, dict):
                payload = {}

            # Forked subagent rollouts copy the parent's session_meta after
            # their own. Only the first session_meta belongs to this thread.
            if kind == "session_meta":
                if seen_meta:
                    continue
                seen_meta = True
                stamp = _str(r.get("timestamp")) or _str(payload.get("timestamp"))
                bucket = _bucket(stamp)
                if not first_hour and bucket:
                    first_hour = bucket
                _touch_times(session, stamp)
                _mark(hours, bucket, start)
                continue

            stamp = _str(r.get("timestamp"))
            bucket = _bucket(stamp)
            if not first_hour and bucket:
                first_hour = bucket
            _touch_times(session, stamp)
            _mark(hours, bucket, start)

            if kind == "turn_context":
                m = _str(payload.get("model"))
                if m:
                    model = m
                st = payload.get("service_tier")
                if isinstance(st, str):
                    tier = st
                elif "service_tier" in payload and st is None:
                    tier = ""
                continue

            if kind == "token_usage_record":
                m = _str(payload.get("model"))
                if m:
                    model = m
                continue

            if kind == "compacted":
                if bucket:
                    _event(events, bucket, agent)["compacts"] += 1
                continue

            if kind != "event_msg":
                continue

            ptype = payload.get("type")
            if ptype == "token_count":
                info = payload.get("info")
                if not isinstance(info, dict):
                    continue
                cur = _totals(info.get("total_token_usage"))
                if cur is None:
                    continue
                delta, prev_total = _advance(cur, prev_total, info)
                if delta is None or (delta[0] == 0 and delta[3] == 0):
                    continue
                latency = None
                if last_user_ms is not None:
                    ms = _ms(stamp) if stamp else None
                    if ms is not None and ms >= last_user_ms:
                        latency = ms - last_user_ms
                    last_user_ms = None
                if bucket:
                    _fold_delta(rows, bucket, model, agent, tier, agent_kind, delta, latency)
                continue

            if ptype == "turn_aborted":
                if payload.get("reason") == "interrupted" and bucket:
                    _event(events, bucket, agent)["interrupts"] += 1
                continue

            if ptype == "user_message":
                last_user_ms, last_answer_ms = _on_user(
                    events, bucket, agent, stamp, last_user_ms, last_answer_ms)
                continue

            if ptype == "agent_message":
                last_answer_ms = _on_answer(events, bucket, agent, stamp, last_answer_ms)
                continue

            if ptype == "item_completed":
                tid = _str(payload.get("thread_id"))
                if own_id and tid and tid != own_id:
                    continue
                item = payload.get("item")
                if not isinstance(item, dict):
                    continue
                ikind = item.get("type")
                if ikind == "UserMessage":
                    last_user_ms, last_answer_ms = _on_user(
                        events, bucket, agent, stamp, last_user_ms, last_answer_ms)
                elif ikind == "AgentMessage":
                    last_answer_ms = _on_answer(events, bucket, agent, stamp, last_answer_ms)
                elif bucket:
                    _record_tool(tools, bucket, agent, item)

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


def _read_head(path):
    out = {"ownId": "", "parentId": "", "agentKind": "",
           "cwd": "", "gitBranch": "", "version": "", "startedAt": ""}
    try:
        with open(path, "rb") as f:
            for _ in range(HEAD_LINES):
                raw = f.readline(HEAD_LIMIT)
                if not raw:
                    break
                if not raw.endswith(b"\n"):
                    continue
                try:
                    r = json.loads(raw)
                except ValueError:
                    continue
                if not isinstance(r, dict) or r.get("type") != "session_meta":
                    continue
                payload = r.get("payload")
                if not isinstance(payload, dict):
                    continue
                out["ownId"] = _str(payload.get("id"))
                out["parentId"], out["agentKind"] = _subagent(payload)
                out["cwd"] = _str(payload.get("cwd"))
                git = payload.get("git")
                if isinstance(git, dict):
                    out["gitBranch"] = _str(git.get("branch"))
                out["version"] = _str(payload.get("cli_version"))
                out["startedAt"] = _str(r.get("timestamp")) or _str(payload.get("timestamp"))
                break
    except OSError:
        pass
    if not out["ownId"]:
        out["ownId"] = _id_from_name(path)
    return out


def _id_from_name(path):
    name = os.path.basename(path or "")
    if not (name.startswith("rollout-") and name.endswith(".jsonl")):
        return ""
    tail = name[:-len(".jsonl")][-36:]
    return tail if UUID_RE.match(tail) else ""


def _subagent(payload):
    source = payload.get("source")
    if isinstance(source, dict) and "subagent" in source:
        sub = source["subagent"]
        if isinstance(sub, dict):
            spawn = sub.get("thread_spawn")
            spawn = spawn if isinstance(spawn, dict) else {}
            parent = _str(spawn.get("parent_thread_id")) or _str(payload.get("parent_thread_id"))
            role = _str(spawn.get("agent_role")) or _str(payload.get("agent_role")) or _str(sub.get("other"))
            return parent, role or "subagent"
        if isinstance(sub, str):
            parent = _str(payload.get("parent_thread_id"))
            role = _str(payload.get("agent_role")) or sub
            return parent, role
    if payload.get("thread_source") == "subagent":
        parent = _str(payload.get("parent_thread_id"))
        role = _str(payload.get("agent_role"))
        return parent, role or "subagent"
    return "", ""


def _lookback(f, offset, own_id):
    """Recovers cumulative token state, model and message timestamps just before offset.

    Reads widening tails before falling back to a streaming scan from byte 0 so
    a large tool output before offset cannot drop the previous token_count total
    and cause cumulative counts to be billed twice.
    """
    for back in LOOKBACK_STEPS + (offset,):
        start = max(0, offset - back)
        state = _scan_prefix(f, start, offset, own_id)
        prev_total, model, tier, last_user_ms, last_answer_ms, flags = state
        if start == 0:
            return prev_total, model, tier, last_user_ms, last_answer_ms
        user_ok = (flags["saw_user"] or flags["distinct_tokens"] >= 2) and not flags["first_cleared"]
        answer_ok = flags["saw_user"] or flags["saw_answer"]
        if prev_total is not None and flags["saw_context"] and model and user_ok and answer_ok:
            return prev_total, model, tier, last_user_ms, last_answer_ms
    return None, "", "", None, None


def _scan_prefix(f, start, offset, own_id):
    prev_total = None
    model = ""
    tier = ""
    last_user_ms = None
    last_answer_ms = None
    flags = {"saw_context": False, "saw_user": False, "saw_answer": False,
             "distinct_tokens": 0, "first_cleared": False}

    def feed(raw):
        nonlocal prev_total, model, tier, last_user_ms, last_answer_ms
        if not any(m in raw for m in LOOKBACK_MARKS):
            return
        try:
            r = json.loads(raw)
        except ValueError:
            return
        if not isinstance(r, dict):
            return
        kind = r.get("type")
        payload = r.get("payload")
        if not isinstance(payload, dict):
            return
        if kind == "turn_context":
            flags["saw_context"] = True
            m = _str(payload.get("model"))
            if m:
                model = m
            st = payload.get("service_tier")
            if isinstance(st, str):
                tier = st
            elif "service_tier" in payload and st is None:
                tier = ""
            return
        if kind == "token_usage_record":
            m = _str(payload.get("model"))
            if m:
                model = m
            return
        if kind != "event_msg":
            return
        ptype = payload.get("type")
        stamp = _str(r.get("timestamp"))
        if ptype == "token_count":
            info = payload.get("info")
            if not isinstance(info, dict):
                return
            cur = _totals(info.get("total_token_usage"))
            if cur is None:
                return
            if prev_total is None:
                prev_total = cur
                flags["distinct_tokens"] = 1
                if last_user_ms is not None:
                    last_user_ms = None
                    flags["first_cleared"] = True
            elif cur != prev_total:
                delta, prev_total = _advance(cur, prev_total, info)
                flags["distinct_tokens"] += 1
                if delta is not None and (delta[0] > 0 or delta[3] > 0):
                    last_user_ms = None
                    flags["first_cleared"] = False
            return
        if ptype == "user_message":
            flags["saw_user"] = True
            last_answer_ms = None
            if stamp:
                last_user_ms = _ms(stamp)
            flags["first_cleared"] = False
            return
        if ptype == "agent_message":
            flags["saw_answer"] = True
            if stamp:
                last_answer_ms = _ms(stamp) or last_answer_ms
            return
        if ptype == "item_completed":
            tid = _str(payload.get("thread_id"))
            if own_id and tid and tid != own_id:
                return
            item = payload.get("item")
            if not isinstance(item, dict):
                return
            ikind = item.get("type")
            if ikind == "UserMessage":
                flags["saw_user"] = True
                last_answer_ms = None
                if stamp:
                    last_user_ms = _ms(stamp)
                flags["first_cleared"] = False
            elif ikind == "AgentMessage":
                flags["saw_answer"] = True
                if stamp:
                    last_answer_ms = _ms(stamp) or last_answer_ms

    try:
        f.seek(start)
        if start > 0:
            chunk = f.read(offset - start)
            cut = chunk.find(b"\n")
            if cut < 0:
                return prev_total, model, tier, last_user_ms, last_answer_ms, flags
            for raw in chunk[cut + 1:].split(b"\n"):
                if raw:
                    feed(raw)
        else:
            pos = 0
            while pos < offset:
                raw = f.readline()
                if not raw:
                    break
                if pos + len(raw) > offset or not raw.endswith(b"\n"):
                    break
                pos += len(raw)
                feed(raw)
    except OSError:
        pass
    return prev_total, model, tier, last_user_ms, last_answer_ms, flags


def _totals(usage):
    if not isinstance(usage, dict):
        return None
    inp = _int(usage.get("input_tokens"))
    out = _int(usage.get("output_tokens"))
    if inp is None and out is None:
        return None
    return (
        inp or 0,
        _int(usage.get("cached_input_tokens")) or 0,
        _int(usage.get("cache_creation_input_tokens")) or 0,
        out or 0,
        _int(usage.get("reasoning_output_tokens")) or 0,
    )


def _advance(cur, prev, info):
    if prev is None:
        return cur, cur
    if cur == prev:
        return None, prev
    if cur[0] >= prev[0] and cur[3] >= prev[3]:
        delta = (
            cur[0] - prev[0],
            max(0, cur[1] - prev[1]),
            max(0, cur[2] - prev[2]),
            cur[3] - prev[3],
            max(0, cur[4] - prev[4]),
        )
        return delta, cur
    # Counter reset: fall back to last_token_usage when available.
    last = _totals(info.get("last_token_usage"))
    return (last if last is not None else cur), cur


def _fold_delta(rows, bucket, model, agent, tier, agent_kind, delta, latency):
    d_in, d_cached, d_write, d_out, d_reason = delta
    # Codex counts cached input inside input_tokens, while usage_1h sums
    # input_tokens + cache_read + cache_creation for inbound tokens.
    cache_read = min(d_cached, d_in)
    cache_creation = min(d_write, d_in - cache_read)
    fresh_in = d_in - cache_read - cache_creation

    key = (bucket, model, agent, "", tier)
    row = rows.get(key)
    if row is None:
        row = rows[key] = {
            "bucket": bucket, "model": model, "agent": agent,
            "speed": "", "serviceTier": tier, "agentKind": agent_kind,
            "answers": 0, "inputTokens": 0, "outputTokens": 0,
            "cacheRead": 0, "cacheCreation": 0, "cache1h": 0, "cache5m": 0,
            "iterations": 0, "thinking": 0,
            "latencyMsSum": 0, "latencyMsMax": 0,
        }
    row["answers"] += 1
    row["inputTokens"] += fresh_in
    row["outputTokens"] += d_out
    row["cacheRead"] += cache_read
    row["cacheCreation"] += cache_creation
    if d_reason > 0:
        row["thinking"] += 1
    if latency is not None:
        row["latencyMsSum"] += latency
        row["latencyMsMax"] = max(row["latencyMsMax"], latency)


def _on_user(events, bucket, agent, stamp, last_user_ms, last_answer_ms):
    ms = _ms(stamp) if stamp else None
    if bucket:
        ev = _event(events, bucket, agent)
        ev["messages"] += 1
        if last_answer_ms is not None and ms is not None and ms >= last_answer_ms:
            _idle(ev, ms - last_answer_ms)
    last_answer_ms = None
    if ms is not None:
        last_user_ms = ms
    return last_user_ms, last_answer_ms


def _on_answer(events, bucket, agent, stamp, last_answer_ms):
    if bucket:
        _event(events, bucket, agent)["messages"] += 1
    if stamp:
        ms = _ms(stamp)
        if ms is not None:
            last_answer_ms = ms
    return last_answer_ms


def _record_tool(tools, bucket, agent, item):
    kind = item.get("type")
    failed = item.get("status") in FAILED
    if kind == "CommandExecution":
        if item.get("source") == "user_shell":
            return
        _add_tool(tools, bucket, agent, "Bash", 1, failed)
    elif kind == "FileChange":
        changes = item.get("changes")
        count = len(changes) if isinstance(changes, dict) and changes else 1
        _add_tool(tools, bucket, agent, "Edit", count, failed)
    elif kind == "McpToolCall":
        server, tool = _str(item.get("server")), _str(item.get("tool"))
        if not server or not tool:
            return
        result = item.get("result")
        is_err = failed or bool(isinstance(result, dict) and result.get("isError"))
        _add_tool(tools, bucket, agent, f"mcp__{server}__{tool}", 1, is_err)
    elif kind == "Extension":
        ext = item.get("kind")
        if ext == "web.search":
            _add_tool(tools, bucket, agent, "WebSearch", 1, failed)
        elif ext == "clock.sleep":
            _add_tool(tools, bucket, agent, "Sleep", 1, failed)
    elif kind == "ImageView":
        _add_tool(tools, bucket, agent, "ViewImage", 1, failed)
    elif kind == "CollabAgentToolCall":
        name = AGENT_CALLS.get(_str(item.get("tool")))
        if name:
            _add_tool(tools, bucket, agent, name, 1, failed)


def _add_tool(tools, bucket, agent, name, count, failed):
    key = (bucket, agent, name)
    row = tools.get(key)
    if row is None:
        row = tools[key] = {"bucket": bucket, "agent": agent,
                            "tool": name, "calls": 0, "errors": 0}
    row["calls"] += count
    if failed:
        row["errors"] += count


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
