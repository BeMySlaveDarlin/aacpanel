"""What is accumulated and how one record is spread across the sources."""

import collections
import os
import re

import archive

from .artifacts import (ARTIFACT_URL_RE, DOC_TOOLS, SENT_TOOLS, _artifact, _document,
                        _sent, result_text)
from .limits import MAX_ITEMS, _short
from .subagents import AGENT_ID_RE, _lose, _prune_reported_agents
from .tasks import (MAYBE_BACKGROUND, NOTIF_BLOCK_RE, STOPPERS, _notify_tasks, _task,
                    finish, left_behind)
from . import background, calls, runs
from .wake import WAKE_ID, _wake, cancelled, fired, is_wakeup, scheduled
from . import workflows


# The records claude writes when a turn is over.
TURN_ENDS = ("turn_duration", "stop_hook_summary")


class State:
    """State of one transcript, accumulated as it is read."""

    def __init__(self):
        self.tasks = {}
        self.agents = {}
        self.bg = {}
        self.pending = {}
        self.task_ids = {}
        self.answered = collections.deque(maxlen=100)
        # When the conversation last ended a turn: a question asked before it
        # is no longer waiting.
        self.ended = ""
        # When the person last sent a prompt: a question asked before it is
        # not waiting either — a real one holds the turn until it is answered.
        self.prompted = ""
        self.limit_hit = None
        self.flows = {}
        self.flow_ids = {}
        self.arts = {}
        self.docs = {}
        self.sent = {}
        # The calls whose result has not come, by the id of the call, the
        # oldest first: what a permission dialog is about.
        self.open_calls = {}
        # The calls that may have started a run of codex exec, by the id of
        # the call, the oldest first.
        self.codex = {}
        # The last time the conversation or one of its agents wrote: a call
        # that never came back was out no longer than that.
        self.heard = ""
        self.cwd = ""
        self.pos = 0
        self.scan = archive.empty_scan(with_prompts=False)
        self.scan_tail = None
        self.sig = None
        self.head = b""
        self.edge = b""
        self.talk_dirty = False
        self.subs = {}
        self.born = None

    def summary(self):
        """Returns the transcript context summary, including a valid trailing line without a newline."""
        return dict(self.scan_tail or self.scan)

    def snapshot(self):
        """Returns what goes outside: the live first, then the finished, each newest first."""
        tasks = _live_first(self.tasks.values(), lambda t: not t.get("done"), _task_seen)
        # A teammate and an agent sent off to the background are one list: the
        # session holds both as its agents, and each opens its conversation.
        agents = ordered_agents([*self.agents.values(), *self.bg.values()])
        arts = sorted(self.arts.values(), key=lambda a: a.get("at") or "", reverse=True)
        docs = sorted(self.docs.values(), key=lambda d: d.get("at") or "", reverse=True)
        sent = sorted(self.sent.values(), key=lambda s: s.get("at") or "", reverse=True)
        flows = _live_first(self.flows.values(),
                            lambda f: f.get("status") == "running", workflows.seen)
        return {
            "tasks": tasks[:MAX_ITEMS],
            "agents": agents[:MAX_ITEMS],
            "workflows": [workflows.outside(f) for f in flows[:MAX_ITEMS]],
            "artifacts": [dict(a, title=a.get("title") or a["file"]) for a in arts[:MAX_ITEMS]],
            "docs": [d for d in docs[:MAX_ITEMS] if os.path.isfile(d["path"])],
            "sent": [s for s in sent[:MAX_ITEMS] if os.path.isfile(s["path"])],
            **({"limitHit": dict(self.limit_hit)} if self.limit_hit else {}),
        }


# A list goes out with what is still running on top and, within each half,
# the freshest first: the row the eye is after is the one still at work, and
# among the finished ones the one that ended last is the one just asked about.
# The cut at MAX_ITEMS then takes the finished ones nobody has looked at for
# the longest. Fresh is the last thing known about an item — its start, its
# last event, its end — whichever came last.
def _live_first(items, live, seen):
    newest = sorted(items, key=seen, reverse=True)
    return sorted(newest, key=lambda item: not live(item))


def ordered_agents(agents):
    """Returns agents in the order the state lists them: the ones at work first, then the freshest."""
    return _live_first(agents, lambda a: a.get("status") == background.ACTIVE, _agent_seen)


def _task_seen(task):
    return max(task.get("at") or "", task.get("event") or "", task.get("doneAt") or "")


def _agent_seen(agent):
    return max(agent.get("at") or "", agent.get("reportedAt") or "", agent.get("last") or "",
               agent.get("doneAt") or "")


def _is_prompt(record):
    """Says whether a user record is a message rather than a tool's result."""
    content = (record.get("message") or {}).get("content")
    if isinstance(content, str):
        return bool(content.strip())
    if not isinstance(content, list):
        return False
    kinds = {b.get("type") for b in content if isinstance(b, dict)}
    return "text" in kinds and "tool_result" not in kinds


def _limit_hit(record):
    if not record.get("isApiErrorMessage") or not (
            record.get("error") == "rate_limit" or record.get("apiError") == "usage_limit_reached"):
        return None
    content = (record.get("message") or {}).get("content") or []
    text = " ".join(b.get("text") or "" for b in content
                    if isinstance(b, dict) and b.get("type") == "text").lower()
    window = "7d" if re.search(r"\b(weekly|week|7[- ]day)\b", text) else (
        "5h" if re.search(r"\b(session limit|5[- ]hour|five[- ]hour)\b", text) else "")
    return {"at": record.get("timestamp") or "", "window": window}


def _feed_record(state, record, raw):
    kind = record.get("type")
    # User prompts and background notifications can follow a failed answer
    # without lifting the limit; only the next assistant record replaces it.
    if kind == "assistant" and not record.get("isSidechain"):
        state.limit_hit = _limit_hit(record)

    if not state.cwd:
        cwd = record.get("cwd")
        if isinstance(cwd, str) and cwd:
            state.cwd = cwd

    at = record.get("timestamp") or ""
    if at > state.heard:
        state.heard = at

    if kind == "system" and record.get("subtype") in TURN_ENDS and at > state.ended:
        state.ended = at
        calls.turn_over(state)

    if kind == "user" and not record.get("isSidechain") and at > state.prompted and _is_prompt(record):
        state.prompted = at

    if is_wakeup(record):
        fired(state, record)

    if "<task-notification>" in raw:
        content = record.get("content")
        if not isinstance(content, str):
            content = raw
        for body in NOTIF_BLOCK_RE.findall(content):
            _notify_tasks(state, body, at)
            workflows.notified(state, body, at)
            runs.notified(state, body, at)

    message = record.get("message") or {}
    blocks = message.get("content")
    if not isinstance(blocks, list):
        blocks = []

    for block in blocks:
        if not isinstance(block, dict):
            continue

        if block.get("type") == "tool_use":
            calls.opened(state, block, at, bool(record.get("isSidechain")))
            name = block.get("name") or ""
            data = block.get("input") or {}
            if not isinstance(data, dict):
                data = {}
            if name in STOPPERS:
                finish(state, data.get("task_id") or data.get("shell_id") or "", at,
                       background.STOPPED)
                continue
            if name == "Artifact":
                _artifact(state, data, block.get("id"), at)
                continue
            if name in DOC_TOOLS:
                _document(state, data, at)
                continue
            if name in SENT_TOOLS:
                state.pending[block.get("id")] = {"kind": "sent"}
                continue
            if name == "ScheduleWakeup":
                if data.get("stop"):
                    state.tasks.pop(WAKE_ID, None)
                    continue
                state.pending[block.get("id")] = {
                    "kind": "wake", "at": at,
                    "text": _short(data.get("reason") or data.get("prompt") or "wake-up"),
                }
                continue
            if name == "CronCreate":
                state.pending[block.get("id")] = {"kind": "cron", "at": at, "data": data}
                continue
            if name == "CronDelete":
                state.pending[block.get("id")] = {"kind": "uncron"}
                continue
            if name == workflows.WORKFLOW_TOOL:
                state.pending[block.get("id")] = workflows.started_of(data, at)
                continue
            label = _short(data.get("description") or data.get("command") or data.get("prompt"))
            if name == "Agent":
                state.pending[block.get("id")] = {
                    "kind": "agent",
                    "name": _short(data.get("name") or data.get("subagent_type") or "agent"),
                    "called": _short(data.get("name")),
                    "text": label,
                    "at": at,
                }
            elif name in MAYBE_BACKGROUND:
                state.pending[block.get("id")] = _may_go_background(name, data, at)
                runs.called(state, name, data, block.get("id"), record, at)
            elif name == "SendMessage":
                was = background.woken(state, data.get("to"))
                agent = state.agents.get(data.get("to"))
                if agent is not None:
                    agent["status"] = "active"
                state.pending[block.get("id")] = {"kind": "mail", "to": data.get("to"),
                                                  "teammate": agent is not None, "was": was}
            continue

        if block.get("type") != "tool_result":
            continue

        calls.closed(state, block.get("tool_use_id"))
        if block.get("tool_use_id") and block["tool_use_id"] not in state.answered:
            state.answered.append(block["tool_use_id"])
        runs.answered(state, block.get("tool_use_id"), at, record.get("toolUseResult"), block)
        started = state.pending.pop(block.get("tool_use_id"), None)
        if started is None:
            continue
        if started["kind"] == "art":
            found = ARTIFACT_URL_RE.search(result_text(block))
            art = state.arts.get(started["key"])
            if art is not None and found:
                art["url"] = found.group(1)
            continue
        result = record.get("toolUseResult")
        if started["kind"] == "wake":
            _wake(state, started, result, at)
            continue
        if started["kind"] == "task":
            _task_left(state, block, result, started)
            continue
        if started["kind"] == "sent":
            if not block.get("is_error"):
                _sent(state, result, at)
            continue
        if not isinstance(result, dict):
            continue
        if started["kind"] == "cron":
            scheduled(state, started, result)
            continue
        if started["kind"] == "uncron":
            cancelled(state, result)
            continue
        if started["kind"] == "mail":
            # The only letter the tool refuses to an agent of this session is one
            # to an agent that is gone.
            if result.get("success") is False and started.get("teammate"):
                _lose(state, started["to"])
            if result.get("success") is False:
                background.unwoken(state, started.get("was"))
            # A letter that resumed an agent says which one, whatever the
            # letter called it.
            if result.get("resumedAgentId"):
                background.woken(state, result["resumedAgentId"])
            continue
        if started["kind"] == "flow":
            if result.get("status") == "async_launched":
                workflows.launched(state, block.get("tool_use_id"), result, started)
            continue
        if started["kind"] == "agent":
            status = result.get("status")
            if status == "async_launched":
                background.launched(state, block.get("tool_use_id"), result.get("agentId"),
                                    started, _short(result.get("description")))
                continue
            if status != "teammate_spawned":
                continue
            found = AGENT_ID_RE.search(raw)
            name = found.group(1) if found else started["name"]
            state.agents[name] = {
                "name": name, "text": started["text"], "at": started["at"],
                "status": "active", "reportedAt": "",
            }
            _prune_reported_agents(state)
            continue


def _task_left(state, block, result, started):
    """Adds the work a call left in the background, if it left any."""
    found = left_behind(result, result_text(block))
    if found:
        _task(state, block.get("tool_use_id"), found[0], started, kind=found[1])


def _may_go_background(name, data, at, agent=""):
    """What a call that can end up in the background leaves behind until its result comes."""
    started = {
        "kind": "task",
        "text": _short(data.get("description") or data.get("command")) or name,
        "at": at,
        "cmd": _short(data.get("command")),
        "desc": _short(data.get("description")),
    }
    if agent:
        started["agent"] = agent
    return started


def _sub_record(state, record, raw, agent):
    """Reads one record of a subagent's transcript: the background work and the runs of codex, nothing else.

    A shell an agent sends to the background belongs to the session — the
    screen of the session lists it among its own and stops it the same way —
    but the record of it lands in the transcript of the agent, where the
    session reader never goes. So does a run of codex exec the agent started,
    which stands among the session's agents. Everything else an agent does is
    read on its card, so nothing else is taken from here.
    """
    at = record.get("timestamp") or ""
    if at > state.heard:
        state.heard = at

    if "<task-notification>" in raw:
        content = record.get("content")
        if not isinstance(content, str):
            content = raw
        for body in NOTIF_BLOCK_RE.findall(content):
            _notify_tasks(state, body, at)
            workflows.notified(state, body, at)
            runs.notified(state, body, at)

    message = record.get("message") or {}
    blocks = message.get("content")
    if not isinstance(blocks, list):
        return

    for block in blocks:
        if not isinstance(block, dict):
            continue

        if block.get("type") == "tool_use":
            calls.opened(state, block, at, True)
            name = block.get("name") or ""
            data = block.get("input") or {}
            if not isinstance(data, dict):
                data = {}
            if name in STOPPERS:
                finish(state, data.get("task_id") or data.get("shell_id") or "", at)
            elif name in MAYBE_BACKGROUND:
                state.pending[block.get("id")] = _may_go_background(name, data, at, agent)
                runs.called(state, name, data, block.get("id"), record, at)
            continue

        if block.get("type") != "tool_result":
            continue
        calls.closed(state, block.get("tool_use_id"))
        runs.answered(state, block.get("tool_use_id"), at, record.get("toolUseResult"), block)
        started = state.pending.pop(block.get("tool_use_id"), None)
        if started is None or started.get("kind") != "task":
            continue
        _task_left(state, block, record.get("toolUseResult"), started)
