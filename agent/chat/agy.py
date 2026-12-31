"""agy (Gemini) transcripts: locating transcript_full.jsonl and parsing steps for the feed.

agy writes each conversation step as one JSON object per line in
<home>/antigravity-cli/brain/<uuid>/.system_generated/logs/transcript_full.jsonl:
  USER_INPUT        — human prompt wrapped in <USER_REQUEST> + metadata tags, plus optional media[]
  PLANNER_RESPONSE  — model thinking, assistant text, tool_calls[], model and token counts
  GENERIC           — tool execution result (matched positionally when no tool_call_id is present)
  SYSTEM_MESSAGE    — harness/system notices
  CHECKPOINT        — /compact compaction boundary

None of its upper-case step types overlaps with claude or codex record types, so
the feed parser dispatches records directly without extra out-of-band hints.
"""

import base64
import collections
import json
import os
import re
import stat
import threading
import urllib.parse

import contours
import held
import models
import sesstate

from . import harness, mail
from .cards import (BRIEF_TOOL, MAX_ASK_ANSWERS, MAX_ASK_QUESTIONS, MAX_ASK_TEXT,
                    NOTIFY_TOOL, REQUEST_TOOL, SECRET_TOOL, brief_card, call_card,
                    permit_card, permit_row, request_card, secret_call, secret_card,
                    sent_card)
from .limits import MAX_ARGS, MAX_RESULT, MAX_TEXT, cut
from .notices import notice
from .tools import SESSION_OPEN_TOOL, one_line, opened_session_name, session_target, tool_arg, tool_kind, tool_label

AGENT = "agy"
TRANSCRIPT = "transcript_full.jsonl"
KINDS = ("USER_INPUT", "PLANNER_RESPONSE", "GENERIC", "SYSTEM_MESSAGE", "CHECKPOINT")

UUID_RE = re.compile(r"^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$")

# State keys kept in the reader's state dict (shared with Piece.edge shallow copies,
# so values stored here are always replaced with fresh immutable tuples/frozensets).
CONV_DIR = "agy-conv-dir"
EXTRA_DIRS = "agy-extra-dirs"
PENDING = "agy-pending"
PERMITS_USED = "agy-permits-used"

# Dismiss sentinel sent by the holder when the person puts an ask_question away,
# plus agy's own skip sentinel when a headless run skips a question, which the
# holder also writes for a question of a round the person passed.
DISMISSED = "The person put the question away and will answer in the conversation."
SKIPPED = "User Skipped"

# Safe browser image MIME types; SVG stays excluded because it can execute script.
SAFE_IMAGE_MEDIA = frozenset({
    "image/png", "image/apng", "image/jpeg", "image/gif",
    "image/webp", "image/avif", "image/bmp",
})
_IMAGE_EXT_MEDIA = {
    ".png": "image/png",
    ".apng": "image/apng",
    ".jpg": "image/jpeg",
    ".jpeg": "image/jpeg",
    ".gif": "image/gif",
    ".webp": "image/webp",
    ".avif": "image/avif",
    ".bmp": "image/bmp",
}
MAX_MEDIA = 4 * 1024 * 1024

# Thinking level suffixes stripped from flat agy model ids (longest first).
EFFORT_SUFFIXES = ("-xhigh", "-medium", "-high", "-low", "-max")

# How far back context() reads before falling back to the whole transcript.
TAIL_STEPS = (64 * 1024, 1024 * 1024)

# How many records after a PLANNER_RESPONSE details() scans for its GENERIC result.
RESULT_LOOKAHEAD = 64

_USER_REQ_ANCHORED_RE = re.compile(
    r"\A<USER_REQUEST>\r?\n?(.*)\r?\n?</USER_REQUEST>(?:\r?\n<(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>|\s*\Z)",
    re.S,
)
_USER_REQ_RE = re.compile(r"<USER_REQUEST>\r?\n?(.*?)\r?\n?</USER_REQUEST>", re.S)
_META_TAG_RE = re.compile(
    r"<(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>.*?</(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>",
    re.S,
)
_HEADER_LINE_RE = re.compile(r"^(Created At|Completed At|Duration):\s*(.*)$")
_ASK_SLOT_RE = re.compile(r"(?m)^A(\d+):\s*")
_NUMBERED_LINE_RE = re.compile(r"^(\d+)[.:]\s*(.*)$")
_SYSTEM_NOTICE_RE = re.compile(r"content=\[Notice\]\s*(.*?)(?:\n</SYSTEM_MESSAGE>|\Z)", re.S)
_SYSTEM_INNER_RE = re.compile(r"<SYSTEM_MESSAGE>\s*(.*?)\s*</SYSTEM_MESSAGE>", re.S)
_GENERATED_IMAGE_RE = re.compile(r"^Generated image is saved at\s+(.+?)\.?\s*$", re.M)


def is_transcript(path):
    """Reports whether path points to an agy transcript_full.jsonl file."""
    return isinstance(path, str) and os.path.basename(path) == TRANSCRIPT


def is_record(record):
    """Reports whether a parsed JSON object is an agy transcript_full.jsonl step."""
    if not isinstance(record, dict):
        return False
    kind = record.get("type")
    if kind in KINDS:
        return True
    return isinstance(record.get("step_index"), int) and isinstance(kind, str) and kind.isupper()


def session_id(path):
    """Extracts the conversation UUID from an agy transcript path, or empty."""
    if not is_transcript(path):
        return ""
    logs = os.path.dirname(path)
    sysgen = os.path.dirname(logs)
    conv = os.path.dirname(sysgen)
    if os.path.basename(logs) == "logs" and os.path.basename(sysgen) == ".system_generated":
        sid = os.path.basename(conv)
        if UUID_RE.match(sid):
            return sid
    return ""


def home_of(path):
    """Returns the agy home directory containing a transcript path, or empty."""
    sid = session_id(path)
    if not sid:
        return ""
    conv = os.path.dirname(os.path.dirname(os.path.dirname(path)))
    brain = os.path.dirname(conv)
    cli = os.path.dirname(brain)
    if os.path.basename(brain) == "brain" and os.path.basename(cli) == "antigravity-cli":
        return os.path.dirname(cli)
    return ""


def db_of(path):
    """Returns the SQLite metadata database path beside an agy transcript, or empty."""
    home, sid = home_of(path), session_id(path)
    if not home or not sid:
        return ""
    return os.path.join(home, "antigravity-cli", "conversations", f"{sid}.db")


def transcript_of(home, sid):
    """Returns where agy writes transcript_full.jsonl for a conversation under home."""
    return os.path.join(home, "antigravity-cli", "brain", sid, ".system_generated", "logs", TRANSCRIPT)


def transcript_path(sid, profile=None):
    """Returns the agy transcript_full.jsonl path for a conversation UUID, or empty."""
    if not UUID_RE.match(sid or ""):
        return ""
    data = held.summary(sid)
    if isinstance(data, dict) and data.get("agent") == AGENT:
        if not profile or data.get("contour") == profile:
            path = data.get("transcript")
            if isinstance(path, str) and os.path.isfile(path):
                return path
    for contour, home in contours.agy_homes():
        if profile and contour != profile:
            continue
        path = transcript_of(home, sid)
        if os.path.isfile(path):
            return path
    return ""


def cwd_of_transcript(path):
    """Returns the working directory of an agy conversation from holder state or SQLite metadata."""
    sid = session_id(path)
    if sid:
        data = held.summary(sid)
        if isinstance(data, dict) and data.get("agent") == AGENT:
            cwd = data.get("cwd")
            if isinstance(cwd, str) and cwd:
                return cwd
    db = db_of(path)
    if db and os.path.isfile(db):
        import agy_archive
        return agy_archive.metadata(db).get("cwd") or ""
    return ""


def reader(path, extra_dirs=()):
    """Returns the initial parser state for an agy transcript."""
    if not is_transcript(path):
        return {}
    if session_id(path):
        conv = os.path.dirname(os.path.dirname(os.path.dirname(path)))
    else:
        conv = os.path.dirname(path)
    state = {CONV_DIR: conv}
    extras = tuple(d for d in extra_dirs if isinstance(d, str) and d)
    if extras:
        state[EXTRA_DIRS] = extras
    return state


def split_model(model_id):
    """Splits a flat agy model id like 'gemini-4-neon-low' into (base_model, effort)."""
    if not isinstance(model_id, str):
        return "", ""
    text = model_id.strip()
    if not text:
        return "", ""
    lower = text.lower()
    if lower.startswith("gemini-"):
        for suffix in EFFORT_SUFFIXES:
            if lower.endswith(suffix) and len(text) > len(suffix):
                return text[:-len(suffix)], suffix[1:]
    return text, ""


def unwrap_user(content):
    """Extracts the person's text from a USER_INPUT step, dropping agy wrapper tags."""
    if not isinstance(content, str) or not content:
        return ""
    found = _USER_REQ_ANCHORED_RE.match(content) or _USER_REQ_RE.search(content)
    text = found.group(1) if found else _META_TAG_RE.sub("", content)
    return harness.strip_panel_note(harness.unwrap_pasted(text.strip())).strip()


def _media_path(uri):
    """Converts a media uri field (file:// URI or absolute path) to a local path."""
    if not isinstance(uri, str) or not uri.strip():
        return ""
    text = uri.strip()
    if text.startswith("file://"):
        parsed = urllib.parse.urlparse(text)
        if parsed.scheme == "file" and parsed.path:
            return urllib.parse.unquote(parsed.path)
        return ""
    return text if os.path.isabs(text) else ""


def _safe_media_file(conv_dir, uri):
    """Resolves a media attachment strictly inside the conversation's brain directory."""
    if not conv_dir:
        return None
    raw_path = _media_path(uri)
    if not raw_path:
        return None
    base = os.path.realpath(conv_dir)
    real = os.path.realpath(raw_path)
    if not real.startswith(base + os.sep):
        return None
    try:
        st = os.stat(real)
    except OSError:
        return None
    if not stat.S_ISREG(st.st_mode) or st.st_size <= 0 or st.st_size > MAX_MEDIA:
        return None
    return real, st.st_size


def _media_shots(media, conv_dir):
    """Returns image shot descriptors from a USER_INPUT media list."""
    if not isinstance(media, list):
        return []
    shots = []
    for index, entry in enumerate(media):
        if not isinstance(entry, dict):
            continue
        mime = entry.get("mime_type")
        if mime not in SAFE_IMAGE_MEDIA:
            continue
        uri = entry.get("uri")
        if not isinstance(uri, str) or not uri.strip():
            continue
        safe = _safe_media_file(conv_dir, uri)
        shots.append({"index": index, "media": mime, "bytes": safe[1] if safe else 0})
    return shots


def _image_media(uri):
    """Returns a safe browser image MIME type for uri by file extension, or empty."""
    raw_path = _media_path(uri)
    if not raw_path:
        return ""
    _, ext = os.path.splitext(raw_path)
    return _IMAGE_EXT_MEDIA.get(ext.lower(), "")


def _generated_image_paths(body):
    """Extracts saved image paths reported by a generate_image GENERIC result."""
    if not isinstance(body, str) or not body:
        return []
    return [m.group(1).strip() for m in _GENERATED_IMAGE_RE.finditer(body) if m.group(1).strip()]


def _safe_media_in(dirs, uri):
    """Resolves uri strictly inside one of the allowed conversation brain directories."""
    for base in dirs:
        safe = _safe_media_file(base, uri)
        if safe:
            return safe
    return None


def _generated_image_shots(body, allowed_dirs, pos, index):
    """Returns call shot descriptors for generate_image outputs inside allowed_dirs."""
    shots = []
    for part, uri in enumerate(_generated_image_paths(body)):
        mime = _image_media(uri)
        if mime not in SAFE_IMAGE_MEDIA:
            continue
        safe = _safe_media_in(allowed_dirs, uri)
        if not safe:
            continue
        shots.append({"index": index, "pos": pos, "part": part, "media": mime, "bytes": safe[1]})
    return shots


def _read_media_file(allowed_dirs, uri, mime):
    if mime not in SAFE_IMAGE_MEDIA:
        return None
    dirs = (allowed_dirs,) if isinstance(allowed_dirs, str) else allowed_dirs
    safe = _safe_media_in(dirs, uri)
    if not safe:
        return None
    with open(safe[0], "rb") as f:
        raw = f.read(MAX_MEDIA + 1)
    if not raw or len(raw) > MAX_MEDIA:
        return None
    return {"media": mime, "data": base64.b64encode(raw).decode("ascii")}


def image(path, record, index, part=None, f=None, extra_dirs=()):
    """Reads one image from a USER_INPUT media list or generate_image call inside allowed brain dirs."""
    if not isinstance(record, dict):
        return None
    conv_dir = reader(path).get(CONV_DIR, "")
    if part is not None:
        if record.get("type") != "PLANNER_RESPONSE" or f is None:
            return None
        tool_calls = record.get("tool_calls")
        if not isinstance(tool_calls, list) or not (0 <= index < len(tool_calls)):
            return None
        tc = tool_calls[index]
        if not isinstance(tc, dict) or tc.get("name") != "generate_image":
            return None
        explicit_id = tc.get("id") or tc.get("tool_call_id") or ""
        rec = _find_generic(f, index, explicit_id)
        if not isinstance(rec, dict):
            return None
        if rec.get("status") in ("ERROR", "INVALID", "CANCELED") or rec.get("error"):
            return None
        body, _ = strip_result_headers(rec.get("content") or "")
        paths = _generated_image_paths(body)
        if not (0 <= part < len(paths)):
            return None
        uri = paths[part]
        allowed = (conv_dir, *(d for d in extra_dirs if isinstance(d, str) and d))
        return _read_media_file(allowed, uri, _image_media(uri))
    media = record.get("media")
    if not isinstance(media, list) or not (0 <= index < len(media)):
        return None
    entry = media[index]
    if not isinstance(entry, dict):
        return None
    return _read_media_file(conv_dir, entry.get("uri"), entry.get("mime_type"))


def _first_str(data, *keys):
    if not isinstance(data, dict):
        return ""
    for key in keys:
        val = data.get(key)
        if isinstance(val, str) and val.strip():
            return val.strip()
    return ""


def parse_steps(args):
    """Returns the step list from update_steps args, accepting either a list or a JSON string."""
    raw = args.get("steps") if isinstance(args, dict) else None
    if isinstance(raw, str):
        try:
            raw = json.loads(raw)
        except ValueError:
            return None
    return raw if isinstance(raw, list) else None


def _steps_arg(args):
    """Formats an update_steps call argument as one readable summary line."""
    steps = parse_steps(args)
    if not steps:
        return ""
    done = sum(1 for s in steps if isinstance(s, dict) and s.get("status") == "done")
    active = next((s.get("title").strip() for s in steps
                   if isinstance(s, dict) and s.get("status") == "in_progress"
                   and isinstance(s.get("title"), str) and s["title"].strip()), "")
    first = next((s.get("title").strip() for s in steps
                  if isinstance(s, dict) and isinstance(s.get("title"), str) and s["title"].strip()), "")
    title = active or first
    if title:
        return one_line(f"{title} ({done}/{len(steps)})")
    return f"{done}/{len(steps)} steps"


def normalize_tool(raw_name, raw_args):
    """Maps an agy tool call into panel feed fields: (norm, label, kind, arg, edited, eff_args)."""
    raw_name = raw_name if isinstance(raw_name, str) and raw_name else "?"
    args = raw_args if isinstance(raw_args, dict) else {}

    if raw_name == "run_command":
        cmd = _first_str(args, "CommandLine", "command")
        return "Bash", "Bash", "bash", one_line(cmd), "", args
    if raw_name in ("read_file", "view_file", "view_file_outline", "view_code_item"):
        p = _first_str(args, "Path", "AbsolutePath", "File", "file_path")
        return "Read", "Read", "files", one_line(p), "", args
    if raw_name in ("write_file", "edit_file", "replace_file_content", "multi_replace_file_content"):
        p = _first_str(args, "Path", "TargetFile", "file_path")
        return "Edit", "Edit", "files", one_line(p), p, args
    if raw_name == "grep_search":
        q = _first_str(args, "Query", "Pattern", "SearchPath")
        return "Grep", "Grep", "files", one_line(q), "", args
    if raw_name == "find_by_name":
        q = _first_str(args, "Pattern", "SearchDirectory")
        return "Glob", "Glob", "files", one_line(q), "", args
    if raw_name == "list_dir":
        p = _first_str(args, "DirectoryPath", "Path")
        return "Glob", "Glob", "files", one_line(p), "", args
    if raw_name == "search_web":
        q = _first_str(args, "query", "Query")
        return "WebSearch", "WebSearch", "web", one_line(q), "", args
    if raw_name in ("read_url_content", "fetch_url"):
        u = _first_str(args, "Url", "url")
        return "WebFetch", "WebFetch", "web", one_line(u), "", args
    if raw_name == "update_steps":
        return "TodoWrite", "TodoWrite", "other", _steps_arg(args), "", args
    if raw_name == "enter_plan_mode":
        return "EnterPlanMode", "EnterPlanMode", "other", one_line(_first_str(args, "reason")), "", args
    if raw_name == "exit_plan_mode":
        return "ExitPlanMode", "ExitPlanMode", "other", "", "", args
    if raw_name == "generate_image":
        return "generate_image", "generate_image", "other", one_line(_first_str(args, "ImageName", "Prompt")), "", args
    if raw_name == "ask_question":
        return "AskUserQuestion", "AskUserQuestion", "ask", "", "", args
    if raw_name in ("invoke_subagent", "define_subagent", "manage_subagents", "run_workflow"):
        arg = _first_str(args, "Role", "Name", "Description", "Action", "Prompt")
        return "Agent", "Agent", "agents", one_line(arg), "", args
    if raw_name == "send_message":
        arg = _first_str(args, "Recipient", "to")
        return "SendMessage", "SendMessage", "agents", one_line(arg), "", args
    if raw_name == "manage_task":
        action = _first_str(args, "Action")
        norm = "TaskStop" if action == "kill" else "TaskOutput"
        arg = _first_str(args, "TaskId", "Action")
        return norm, norm, "bash", one_line(arg), "", args
    if raw_name == "schedule":
        cron = _first_str(args, "CronExpression")
        norm = "CronCreate" if cron else "ScheduleWakeup"
        arg = cron or _first_str(args, "Prompt") or (
            f"{args['DurationSeconds']}s" if isinstance(args.get("DurationSeconds"), (int, float)) else "")
        return norm, norm, "time", one_line(arg), "", args
    if raw_name == "call_mcp_tool":
        server = _first_str(args, "ServerName")
        tool = _first_str(args, "ToolName")
        mcp_args = args.get("Arguments") if isinstance(args.get("Arguments"), dict) else {}
        if server and tool:
            norm = f"mcp__{server}__{tool}"
            return norm, tool_label(norm, mcp_args), tool_kind(norm), tool_arg(mcp_args, norm), "", mcp_args
        return raw_name, "MCP", "mcp", tool_arg(args), "", args
    if raw_name.startswith("mcp_aacpanel_"):
        norm = "mcp__aacpanel__" + raw_name[len("mcp_aacpanel_"):]
        return norm, tool_label(norm, args), tool_kind(norm), tool_arg(args, norm), "", args
    if raw_name.startswith("mcp_") and not raw_name.startswith("mcp__"):
        return raw_name, raw_name[len("mcp_"):], "mcp", tool_arg(args, raw_name), "", args
    return raw_name, tool_label(raw_name, args), tool_kind(raw_name), tool_arg(args, raw_name), "", args


def permission_label(raw_name):
    """Returns the panel tool label for a waiting permission recorded by the agy holder."""
    return normalize_tool(raw_name, {})[1]


def strip_result_headers(content):
    """Strips leading Created At / Completed At / Duration lines from a GENERIC result.

    Returns (body, completed_at).
    """
    if not isinstance(content, str) or not content:
        return "", ""
    lines = content.splitlines()
    idx = 0
    completed = ""
    while idx < len(lines):
        match = _HEADER_LINE_RE.match(lines[idx])
        if not match:
            break
        if match.group(1) == "Completed At":
            completed = match.group(2).strip()
        idx += 1
    body = "\n".join(lines[idx:]).strip()
    return body, completed


def _cutoff(state, at, pos):
    """Emits CUTOFF marks for any unclosed calls left in state and clears the pending queue."""
    from .records import CUTOFF
    pending = state.get(PENDING) or ()
    if not pending:
        return []
    state[PENDING] = ()
    return [{"role": CUTOFF, "use": call["use"], "at": at, "pos": pos}
            for call in pending if call.get("use") and not call.get("ask") and not call.get("plan")]


def _parse_ask_answers(body, questions):
    """Parses A1:/A2: slots from an ask_question GENERIC result into per-question answers.

    Under ACP, a multi-question reply sent as one numbered prompt is copied by
    agy into every A1..Ak slot identically. When all slots match and contain
    numbered lines (1. ... / 1: ...), each question receives its own line.
    """
    if not body:
        return {}, False
    matches = list(_ASK_SLOT_RE.finditer(body))
    slots = {}
    if matches:
        for i, m in enumerate(matches):
            start = m.end()
            end = matches[i + 1].start() if i + 1 < len(matches) else len(body)
            slots[int(m.group(1))] = body[start:end].strip()
    else:
        slots[1] = body.strip()

    values = [v for v in slots.values() if v]
    if values and all(v in (DISMISSED, SKIPPED) for v in values):
        return {}, True

    if len(slots) >= 2 and len(set(slots.values())) == 1:
        numbered = {}
        for line in next(iter(slots.values())).splitlines():
            m = _NUMBERED_LINE_RE.match(line.strip())
            if m:
                numbered[int(m.group(1))] = m.group(2).strip()
        if numbered:
            out = {}
            for i, q in enumerate(questions, 1):
                ans = numbered.get(i, "")
                qtext = str(q.get("question") or "").strip() if isinstance(q, dict) else ""
                if qtext and ans.startswith(qtext + ":"):
                    ans = ans[len(qtext) + 1:].strip()
                if ans and ans != SKIPPED:
                    out[i] = [ans]
            if out:
                return out, False

    out = {}
    for idx, val in slots.items():
        if not val or val in (DISMISSED, SKIPPED):
            continue
        lines = [line.strip() for line in val.splitlines() if line.strip()]
        if lines:
            out[idx] = lines
    return out, False


def _ask_card(data, body, failed, use, at, pos):
    """Builds an 'asked' feed card from an ask_question call and its GENERIC result."""
    questions = data.get("questions") if isinstance(data, dict) else None
    if not isinstance(questions, list) or not questions:
        return None
    answers, dismissed = _parse_ask_answers(body, questions)
    rows = []
    for idx, item in enumerate(questions[:MAX_ASK_QUESTIONS], 1):
        if not isinstance(item, dict):
            continue
        text = cut(" ".join(str(item.get("question") or "").split()), MAX_ASK_TEXT)[0]
        if not text:
            continue
        row = {"text": text}
        header = cut(" ".join(str(item.get("header") or "").split()), 60)[0]
        if header:
            row["header"] = header
        picked = answers.get(idx) or []
        ans = [cut(" ".join(str(one).split()), MAX_ASK_TEXT)[0] for one in picked[:MAX_ASK_ANSWERS]]
        ans = [one for one in ans if one]
        if ans:
            row["answer"] = ans
        rows.append(row)
    if not rows:
        return None
    card = {"role": "asked", "use": use or "", "asked": rows, "at": at, "pos": pos}
    if dismissed:
        card["status"] = "rejected"
    elif failed:
        card["status"] = "rejected" if "denied" in body.lower() or "reject" in body.lower() else "failed"
    return card


def _is_denial(failed, error_text, body):
    if not failed:
        return False
    low = f"{error_text}\n{body}".lower()
    return "denied" in low or "permission check failed" in low or "rejected" in low


def _take_permit(entry, failed, error_text, body, permits, state):
    """Matches one permit decision from permits/<sid>.json to a settled tool call."""
    if not permits:
        return None
    used = state.get(PERMITS_USED) or frozenset()
    use = entry.get("use") or ""
    if use and use in permits and use not in used:
        state[PERMITS_USED] = used | {use}
        return permits[use]
    denied = _is_denial(failed, error_text, body)
    want_tools = {entry.get("raw_name") or "", entry.get("norm") or "", entry.get("label") or ""}
    want_tools.discard("")
    for key, answer in permits.items():
        if key in used:
            continue
        ptool = str(answer.get("tool") or "")
        if ptool not in want_tools and permission_label(ptool) != entry.get("label"):
            continue
        decision = answer.get("decision")
        if decision == "deny" and not failed:
            continue
        if decision == "allow" and denied:
            continue
        state[PERMITS_USED] = used | {key}
        return answer
    return None


def _planner_rows(record, pos, at, state, text_limit=MAX_TEXT):
    """Parses one PLANNER_RESPONSE record into thinking, text, tool calls and stop/error notes."""
    out = _cutoff(state, at, pos)

    thinking = record.get("thinking")
    if isinstance(thinking, str) and thinking.strip():
        body, trimmed = cut(thinking.strip(), text_limit)
        out.append({"role": "mind", "text": body, "cut": trimmed, "at": at, "pos": pos})

    content = record.get("content")
    if isinstance(content, str) and content.strip():
        body, trimmed = cut(content.strip(), text_limit)
        out.append({"role": "ai", "text": body, "cut": trimmed, "at": at, "pos": pos})

    tool_calls = record.get("tool_calls")
    next_pending = []
    if isinstance(tool_calls, list):
        for index, tc in enumerate(tool_calls):
            if not isinstance(tc, dict):
                continue
            raw_name = tc.get("name") or "?"
            raw_args = tc.get("args") if isinstance(tc.get("args"), dict) else {}
            explicit_id = tc.get("id") or tc.get("tool_call_id") or ""
            use = explicit_id if isinstance(explicit_id, str) and explicit_id else f"agy-{pos}-{index}"

            norm, label, kind, arg, edited, eff_args = normalize_tool(raw_name, raw_args)
            entry = {
                "use": use, "raw_name": raw_name, "norm": norm,
                "label": label, "subject": arg, "pos": pos, "index": index,
            }

            if raw_name == "ask_question":
                qs = eff_args.get("questions") if isinstance(eff_args, dict) else None
                if isinstance(qs, list) and qs:
                    entry["ask"] = eff_args
                    next_pending.append(entry)
                    continue

            if raw_name == "exit_plan_mode":
                plan = eff_args.get("plan") if isinstance(eff_args, dict) else None
                if isinstance(plan, str) and plan.strip():
                    body, trimmed = cut(plan.strip(), text_limit)
                    entry["plan"] = True
                    next_pending.append(entry)
                    out.append({"role": "plan", "text": body, "cut": trimmed, "at": at, "pos": pos})
                    continue

            if norm == NOTIFY_TOOL:
                card = call_card(eff_args, use, at, pos)
                if card:
                    card["open"] = True
                    entry["notify"] = True
                    next_pending.append(entry)
                    out.append(card)
                    continue

            if norm == mail.LETTER_TOOL:
                said = eff_args.get("text") or eff_args.get("message") or eff_args.get("content") or ""
                body, trimmed = cut(str(said).strip(), MAX_TEXT)
                if body:
                    to = str(eff_args.get("to") or eff_args.get("recipient") or "")
                    letter = {
                        "role": "mail", "dir": "out", "from": mail.peer_name(to),
                        "source": "session", "text": body, "cut": trimmed,
                        "use": use, "at": at, "pos": pos, "open": True,
                    }
                    if eff_args.get("re"):
                        letter.update(re=eff_args["re"], outcome=eff_args.get("outcome") or "reply")
                    entry["letter"] = True
                    entry["claiming"] = bool(eff_args.get("expects"))
                    next_pending.append(entry)
                    out.append(letter)
                    continue

            if norm == BRIEF_TOOL:
                entry["brief"] = "tool"
            elif norm == "Bash":
                entry["brief"] = "shell"
            elif norm == REQUEST_TOOL:
                entry["request"] = eff_args
            elif norm == SECRET_TOOL:
                entry["secret"] = secret_call(eff_args)
            elif norm in sesstate.SENT_TOOLS:
                entry["sent"] = True
            elif raw_name == "generate_image":
                entry["image"] = (pos, index)
            elif norm == SESSION_OPEN_TOOL:
                entry["session_open"] = True

            call = {
                "role": "tool", "name": label, "kind": kind, "arg": arg,
                "at": at, "use": use, "pos": pos, "index": index, "open": True,
            }
            if edited:
                call["edited"] = edited
            if norm != SESSION_OPEN_TOOL:
                target = session_target(norm, eff_args)
                if target:
                    call["session"] = target
            next_pending.append(entry)
            out.append(call)

    if next_pending:
        state[PENDING] = tuple(next_pending)

    status = record.get("status")
    if status == "CANCELED":
        out.append({"role": "note", "text": harness.STOPPED, "at": at, "pos": pos})
        out += _cutoff(state, at, pos)
    elif status == "ERROR":
        err = record.get("error")
        if isinstance(err, str) and err.strip():
            out += notice(err, "gemini", "warn", at, pos)
        out += _cutoff(state, at, pos)
    return out


def _sent_payload(text):
    """Parses a file_send MCP JSON receipt string into a dict for sent_card."""
    if not isinstance(text, str) or not text.strip():
        return None
    try:
        parsed = json.loads(text)
    except ValueError:
        return None
    return parsed if isinstance(parsed, dict) else None


def _generic_rows(record, pos, at, state, shelf, permits):
    """Matches one GENERIC tool result to its pending call and emits cards + RESULT mark."""
    from .records import RESULT
    pending = state.get(PENDING) or ()
    if not pending:
        return []

    explicit = record.get("tool_call_id") or record.get("call_id") or ""
    idx = 0
    if isinstance(explicit, str) and explicit:
        for i, item in enumerate(pending):
            if item.get("use") == explicit:
                idx = i
                break
    entry = pending[idx]
    state[PENDING] = pending[:idx] + pending[idx + 1:]

    body, completed = strip_result_headers(record.get("content") or "")
    error_text = record.get("error") if isinstance(record.get("error"), str) else ""
    failed = record.get("status") == "ERROR" or bool(error_text)
    result_text = body or error_text

    out = []
    answer = _take_permit(entry, failed, error_text, body, permits, state)
    if answer is not None:
        out.append(permit_card([permit_row(answer, dict(entry, tool=entry["label"]))], at, pos))

    use = entry["use"]
    if entry.get("ask"):
        card = _ask_card(entry["ask"], result_text, failed, use, at, pos)
        if card:
            out.append(card)
        return out
    if entry.get("plan"):
        return out

    card = None
    if entry.get("sent") and not failed:
        card = sent_card(_sent_payload(result_text), use, at, pos)
    elif entry.get("request") is not None:
        card = request_card(result_text, entry["request"], use, at, pos)
    elif entry.get("secret") is not None:
        card = secret_card(result_text, entry["secret"], use, at, pos)
    elif entry.get("brief"):
        card = brief_card(result_text, entry["brief"], shelf, use, at, pos)
    if card:
        out.append(card)
    else:
        found = sesstate.ARTIFACT_URL_RE.search(result_text)
        if found:
            out.append({"role": "artifactlink", "use": use, "url": found.group(1), "at": at, "pos": pos})

    mark = {"role": RESULT, "use": use, "at": completed or at, "pos": pos}
    if failed:
        mark["failed"] = True
    elif entry.get("image") and record.get("status") not in ("INVALID", "CANCELED"):
        call_pos, call_index = entry["image"]
        allowed = (state.get(CONV_DIR, ""), *state.get(EXTRA_DIRS, ()))
        shots = _generated_image_shots(body, allowed, call_pos, call_index)
        if shots:
            mark["shots"] = shots
    if entry.get("letter") or entry.get("notify"):
        lost = mail.undelivered(result_text, failed)
        if lost:
            mark["undelivered"] = lost
        elif entry.get("claiming"):
            claim = mail.sent_claim(result_text)
            if claim:
                mark["claim"] = claim
    if entry.get("session_open") and not failed:
        given = opened_session_name(result_text)
        if given:
            mark["arg"] = given
            mark["session"] = given
    out.append(mark)
    return out


def _system_rows(record, pos, at):
    """Extracts user-visible system notices from a SYSTEM_MESSAGE step."""
    content = record.get("content")
    if not isinstance(content, str) or not content.strip():
        return []
    inner = _SYSTEM_INNER_RE.search(content)
    text = inner.group(1).strip() if inner else content.strip()
    inserted = harness.service(text, at, pos)
    if inserted is not None:
        return inserted
    found = _SYSTEM_NOTICE_RE.search(content)
    if found:
        return notice(found.group(1).strip(), "system", "info", at, pos)
    return []


def rows(record, pos, state=None, shelf=None, permits=None, text_limit=MAX_TEXT):
    """Returns the feed items of one agy transcript_full.jsonl step."""
    if not isinstance(record, dict):
        return []
    state = state if state is not None else {}
    kind = record.get("type")
    at = record.get("created_at") or ""

    if kind == "USER_INPUT":
        out = _cutoff(state, at, pos)
        shots = _media_shots(record.get("media"), state.get(CONV_DIR, ""))
        if shots:
            out.append({"role": "shots", "at": at, "pos": pos, "shots": shots})
        text = unwrap_user(record.get("content") or "")
        if not text:
            return out
        inserted = harness.service(text, at, pos)
        if inserted is not None:
            return out + inserted
        body, trimmed = cut(text, text_limit)
        out.append({"role": "me", "text": body, "cut": trimmed, "at": at, "pos": pos})
        return out

    if kind == "PLANNER_RESPONSE":
        return _planner_rows(record, pos, at, state, text_limit)

    if kind == "GENERIC":
        return _generic_rows(record, pos, at, state, shelf, permits)

    if kind == "CHECKPOINT":
        return [{"role": "note", "text": harness.COMPACTED, "at": at, "pos": pos}] + _cutoff(state, at, pos)

    if kind == "SYSTEM_MESSAGE":
        return _system_rows(record, pos, at)

    return []


def details(record, index, f=None):
    """Returns one agy tool call whole (arguments and matched GENERIC result), or None."""
    if not isinstance(record, dict) or record.get("type") != "PLANNER_RESPONSE":
        return None
    tool_calls = record.get("tool_calls")
    if not isinstance(tool_calls, list) or not (0 <= index < len(tool_calls)):
        return None
    tc = tool_calls[index]
    if not isinstance(tc, dict):
        return None

    raw_name = tc.get("name") or "?"
    raw_args = tc.get("args") if isinstance(tc.get("args"), dict) else {}
    explicit_id = tc.get("id") or tc.get("tool_call_id") or ""
    norm, label, _, _, _, eff_args = normalize_tool(raw_name, raw_args)

    shown = json.dumps(eff_args, ensure_ascii=False, indent=2, sort_keys=True) if eff_args else ""
    args, args_cut = cut(shown, MAX_ARGS)
    at = record.get("created_at") or ""
    out = {
        "tool": norm if norm.startswith("mcp__") else label,
        "args": args, "argsCut": args_cut, "at": at,
        "result": "", "resultCut": False, "failed": False, "resultAt": "",
    }
    found = _find_result(f, index, explicit_id) if f is not None else None
    if found is None:
        if record.get("status") != "CANCELED":
            out["pending"] = True
        return out
    out.update(found)
    return out


def _find_generic(f, index, explicit_id=""):
    """Scans forward from a PLANNER_RESPONSE for the matching GENERIC record."""
    seen = 0
    for _ in range(RESULT_LOOKAHEAD):
        raw = f.readline()
        if not raw:
            return None
        try:
            rec = json.loads(raw.decode("utf-8", "replace"))
        except ValueError:
            continue
        if not isinstance(rec, dict):
            continue
        kind = rec.get("type")
        if kind in ("PLANNER_RESPONSE", "USER_INPUT", "CHECKPOINT"):
            return None
        if kind != "GENERIC":
            continue
        rec_id = rec.get("tool_call_id") or rec.get("call_id") or ""
        matched = (bool(explicit_id) and rec_id == explicit_id) or (not explicit_id and seen == index)
        seen += 1
        if matched:
            return rec
    return None


def _find_result(f, index, explicit_id=""):
    """Scans forward from a PLANNER_RESPONSE for the matching GENERIC result."""
    rec = _find_generic(f, index, explicit_id)
    if rec is None:
        return None
    body, completed = strip_result_headers(rec.get("content") or "")
    err = rec.get("error") if isinstance(rec.get("error"), str) else ""
    failed = rec.get("status") == "ERROR" or bool(err)
    text, trimmed = cut(body or err, MAX_RESULT)
    return {
        "result": text, "resultCut": trimmed, "failed": failed,
        "resultAt": completed or rec.get("created_at") or "",
    }


def _count(value):
    return value if isinstance(value, int) and not isinstance(value, bool) and value >= 0 else 0


def step_tokens(record):
    """Returns (total, input_sum, output) for a PLANNER_RESPONSE, matching ACP usage_update.used."""
    inp = _count(record.get("input_tokens"))
    cache = _count(record.get("cache_read_tokens"))
    out = _count(record.get("output_tokens"))
    total = inp + cache + out
    return total, inp + cache, out


def _turn_busy(record, prev_busy):
    """Updates whether an outside agy session appears mid-turn from one step."""
    kind = record.get("type")
    if kind == "USER_INPUT":
        return True
    if kind == "PLANNER_RESPONSE":
        status = record.get("status")
        calls = record.get("tool_calls") if isinstance(record.get("tool_calls"), list) else []
        if status in ("CANCELED", "ERROR") or not calls:
            return False
        if all(isinstance(c, dict) and c.get("name") == "ask_question" for c in calls):
            return False
        return True
    if kind == "GENERIC":
        status = record.get("status")
        if status == "CANCELED":
            return False
        if status == "ERROR":
            body, _ = strip_result_headers(record.get("content") or "")
            if _is_denial(True, str(record.get("error") or ""), body):
                return False
        return True
    if kind == "CHECKPOINT":
        return False
    return prev_busy


# Cached context facts and pending asks keyed by transcript path and file signature.
_context_cache = collections.OrderedDict()
_ask_cache = collections.OrderedDict()
_cache_lock = threading.Lock()
_touched = set()
_ask_touched = set()
MAX_CONTEXTS = 256


def begin_pass():
    """Starts tracking which agy transcripts are visited in the current collection pass."""
    with _cache_lock:
        _touched.clear()
        _ask_touched.clear()


def sweep():
    """Drops cached agy entries not visited since begin_pass()."""
    with _cache_lock:
        for cache, keep in ((_context_cache, _touched), (_ask_cache, _ask_touched)):
            for path in list(cache):
                if path not in keep:
                    del cache[path]
            keep.clear()


def _present_context(facts):
    """Builds a context response from raw facts, resolving model limits from the current catalog."""
    raw_model = facts["rawModel"]
    model, effort = split_model(raw_model)
    limit, known = models.limit_for(raw_model) if raw_model else (0, False)
    return {
        "tokens": facts["tokens"], "limit": limit, "limitKnown": known,
        "at": facts["at"], "lastTurnAt": facts["lastTurnAt"],
        "model": model, "effort": effort,
        "stale": facts["stale"], "busy": facts["busy"],
    }


def _cached(cache, keep, path, load):
    try:
        st = os.stat(path)
    except OSError:
        with _cache_lock:
            cache.pop(path, None)
        return False, None
    sig = (st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns)
    with _cache_lock:
        hit = cache.get(path)
        if hit and hit[0] == sig:
            cache.move_to_end(path)
            keep.add(path)
            return True, hit[1]
    try:
        value = load(st.st_size)
    except OSError:
        with _cache_lock:
            cache.pop(path, None)
        return False, None
    with _cache_lock:
        cache[path] = (sig, value)
        cache.move_to_end(path)
        keep.add(path)
        while len(cache) > MAX_CONTEXTS:
            cache.popitem(last=False)
    return True, value


def context(path):
    """Returns context fill, model, effort, timestamps and busy flag from an agy transcript tail."""
    def load(size):
        out = None
        for back in TAIL_STEPS + (size,):
            start = max(0, size - back)
            cur = {"tokens": 0, "at": "", "lastTurnAt": "", "rawModel": "", "stale": False, "busy": False}
            with open(path, "rb") as f:
                if start:
                    f.seek(start)
                    f.readline()
                for raw in f:
                    try:
                        rec = json.loads(raw)
                    except ValueError:
                        continue
                    if not isinstance(rec, dict):
                        continue
                    kind = rec.get("type")
                    at = rec.get("created_at") if isinstance(rec.get("created_at"), str) else ""
                    if kind == "USER_INPUT" and at:
                        cur["lastTurnAt"] = at
                    elif kind == "CHECKPOINT":
                        cur["stale"] = cur["tokens"] > 0
                    elif kind == "PLANNER_RESPONSE":
                        raw_model = rec.get("model") if isinstance(rec.get("model"), str) else ""
                        if raw_model:
                            cur["rawModel"] = raw_model
                        total, _, _ = step_tokens(rec)
                        if total > 0:
                            cur["tokens"] = total
                            cur["at"] = at or cur["at"]
                            cur["stale"] = False
                        elif at and not cur["at"]:
                            cur["at"] = at
                    cur["busy"] = _turn_busy(rec, cur["busy"])
            out = cur
            if (cur["at"] and cur["rawModel"] and cur["lastTurnAt"]) or start == 0:
                break
        return out

    ok, facts = _cached(_context_cache, _touched, path, load)
    return _present_context(facts) if ok and facts is not None else None


def _normalize_ask_questions(raw_questions):
    """Normalizes ask_question tool call args into the panel's Ask sheet shape."""
    if not isinstance(raw_questions, list):
        return []
    out = []
    for index, q in enumerate(raw_questions):
        if not isinstance(q, dict):
            continue
        text = q.get("question") or q.get("text") or ""
        if not isinstance(text, str) or not text.strip():
            continue
        raw_opts = q.get("options") if isinstance(q.get("options"), list) else []
        opts = []
        for opt in raw_opts:
            if isinstance(opt, str) and opt.strip():
                opts.append({"label": opt.strip()})
            elif isinstance(opt, dict) and isinstance(opt.get("label"), str) and opt["label"].strip():
                item = {"label": opt["label"].strip()}
                if isinstance(opt.get("description"), str) and opt["description"].strip():
                    item["description"] = opt["description"].strip()
                opts.append(item)
        header = q.get("header") if isinstance(q.get("header"), str) else ""
        out.append({
            "id": q.get("id") if isinstance(q.get("id"), str) and q["id"] else f"q{index + 1}",
            "text": text.strip(),
            "header": header.strip(),
            "multi": bool(q.get("is_multi_select") or q.get("multi")),
            "options": opts,
            "other": True,
        })
    return out


def pending_ask(path):
    """Returns an unanswered ask_question from an agy transcript tail, or None.

    Interactive tmux agy writes the PLANNER_RESPONSE with ask_question into
    transcript_full.jsonl as soon as it displays the Question dialog, and writes
    its GENERIC result once answered or skipped. Reading the tail lets the panel
    show the interactive Ask card without installing hooks into the agy home.
    """
    def load(size):
        start = max(0, size - TAIL_STEPS[1])
        pending = None
        pending_index = -1
        pending_id = ""
        seen_generics = 0
        with open(path, "rb") as f:
            if start:
                f.seek(start)
                f.readline()
            for raw in f:
                try:
                    rec = json.loads(raw)
                except ValueError:
                    continue
                if not isinstance(rec, dict):
                    continue
                kind = rec.get("type")
                if kind in ("USER_INPUT", "CHECKPOINT"):
                    pending = None
                    continue
                if kind == "PLANNER_RESPONSE":
                    pending = None
                    pending_index = -1
                    pending_id = ""
                    seen_generics = 0
                    if rec.get("status") in ("CANCELED", "ERROR"):
                        continue
                    calls = rec.get("tool_calls") if isinstance(rec.get("tool_calls"), list) else []
                    for idx, tc in enumerate(calls):
                        if not isinstance(tc, dict) or tc.get("name") != "ask_question":
                            continue
                        args = tc.get("args") if isinstance(tc.get("args"), dict) else {}
                        questions = _normalize_ask_questions(args.get("questions"))
                        if not questions:
                            continue
                        explicit_id = tc.get("id") or tc.get("tool_call_id") or ""
                        step = rec.get("step_index")
                        tool_use_id = explicit_id if isinstance(explicit_id, str) and explicit_id else f"agy-ask-{step}"
                        pending = {
                            "sessionId": session_id(path),
                            "toolUseId": tool_use_id,
                            "cwd": cwd_of_transcript(path),
                            "at": rec.get("created_at") if isinstance(rec.get("created_at"), str) else "",
                            "questions": questions,
                        }
                        pending_index = idx
                        pending_id = explicit_id if isinstance(explicit_id, str) else ""
                        break
                elif kind == "GENERIC" and pending is not None:
                    rec_id = rec.get("tool_call_id") or rec.get("call_id") or ""
                    matched = (bool(pending_id) and rec_id == pending_id) or (not pending_id and seen_generics == pending_index)
                    seen_generics += 1
                    if matched:
                        pending = None
        return dict(pending) if pending is not None else None

    ok, pending = _cached(_ask_cache, _ask_touched, path, load)
    return dict(pending) if ok and pending is not None else None
