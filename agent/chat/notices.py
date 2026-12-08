"""What claude and its hooks tell the person beside the conversation.

A terminal prints these as lines of their own — a warning of claude, the
recap after an absence, the length of a turn, a hook's message — and the
transcript keeps them as records nobody wrote. A blocking error of a hook is
not among them: claude hands it back as a prompt, and the feed shows that as
a letter from the hook.
"""
import os
import re

from .limits import MAX_NOTE, MAX_TEXT, cut
from .tools import one_line

# What claude writes when the model turned a message down and says no more.
REFUSED = "the model refused to answer this message"


def notice(text, source, level, at, pos):
    """Returns a line of the feed: what was said, by whom, and how loud."""
    body, trimmed = cut(str(text or "").strip(), MAX_TEXT)
    if not body:
        return []
    item = {"role": "notice", "text": body, "level": level, "at": at, "pos": pos}
    if source:
        item["from"] = source
    if trimmed:
        item["cut"] = True
    return [item]


def system_notice(record, at, pos):
    """Returns the lines of a system record the terminal shows, or None for one it does not."""
    subtype = record.get("subtype")
    content = record.get("content") if isinstance(record.get("content"), str) else ""
    if subtype == "turn_duration":
        ms = record.get("durationMs")
        if isinstance(ms, bool) or not isinstance(ms, (int, float)) or ms <= 0:
            return []
        item = {"role": "turn", "ms": int(ms), "at": at, "pos": pos}
        # A turn can end with agents still at work in the background: the
        # session is not done then, it waits for them.
        agents = record.get("pendingBackgroundAgentCount")
        if isinstance(agents, int) and not isinstance(agents, bool) and agents > 0:
            item["agents"] = agents
        return [item]
    if subtype == "away_summary":
        return notice(content, "while you were away", "info", at, pos)
    if subtype == "informational":
        return notice(content, "", "warn" if record.get("level") == "warning" else "info", at, pos)
    if subtype in ("model_refusal_fallback", "model_refusal_no_fallback"):
        return notice(content or REFUSED, "safeguards", "crit", at, pos)
    return None


def hook_said(block):
    """Returns what a hook told the person as (hook, text, failed), or None for any other attachment."""
    kind = block.get("type") if isinstance(block, dict) else None
    hook = str(block.get("hookName") or "").strip() if kind else ""
    who = f"{hook} hook" if hook else "hook"
    if kind == "hook_system_message":
        text = str(block.get("content") or "").strip()
        return (who, text, False) if text else None
    if kind == "hook_non_blocking_error":
        return who, str(block.get("stderr") or "").strip() or "the hook failed", True
    if kind == "hook_cancelled":
        return who, "the hook was cancelled", True
    return None


def hook_call(block, at, pos):
    """Returns what a hook said as a call of the run it arrived in.

    A hook's message rarely means much on its own, and a busy harness says
    one after every call: as a line each it would split every run it lands
    in. As a call it adds to a badge, and the text is a tap away.
    """
    said = hook_said(block)
    if not said:
        return []
    who, text, _ = said
    return [{"role": "tool", "name": who, "kind": "hook", "arg": one_line(text),
             "at": at, "use": "", "pos": pos, "index": 0}]


_HOME_RE = re.compile(r"^/(?:home|Users)/[^/]+(?=/|$)")
_ENTER_TEXT_RE = re.compile(r'Entered worktree at [“"]([^”"]+)[”"](?: on branch [“"]([^”"]+)[”"])?')
_EXIT_TEXT_RE = re.compile(r'Session is now back in [“"]([^”"]+)[”"]')


def _short_dir(path):
    return _HOME_RE.sub("~", path.rstrip("/") or "/")


def worktree_note(action, result, text, subject, at, pos):
    """Returns a single-line feed note for a completed EnterWorktree or ExitWorktree call.

    Built from the tool call's result rather than worktree-state or relocated
    records, which claude writes repeatedly without timestamps as checkpoints.
    """
    data = result if isinstance(result, dict) else {}
    if action == "enter":
        path = data.get("worktreePath") if isinstance(data.get("worktreePath"), str) else ""
        branch = data.get("worktreeBranch") if isinstance(data.get("worktreeBranch"), str) else ""
        name = data.get("worktreeName") if isinstance(data.get("worktreeName"), str) else ""
        if not path and not name:
            found = _ENTER_TEXT_RE.search(text or "")
            if found:
                path = found.group(1) or ""
                branch = branch or (found.group(2) or "")
        if not name:
            raw = (path or subject or "").strip().rstrip("/")
            name = os.path.basename(raw) if raw else ""
        branch = branch.strip()
        if name and branch:
            said = f"entered worktree {name} on branch {branch}"
        elif name:
            said = f"entered worktree {name}"
        elif branch:
            said = f"entered worktree on branch {branch}"
        else:
            said = "entered worktree"
    elif action == "exit":
        dest = ""
        for key in ("restoredCwd", "originalCwd"):
            val = data.get(key)
            if isinstance(val, str) and val.strip():
                dest = val.strip()
                break
        if not dest:
            found = _EXIT_TEXT_RE.search(text or "")
            if found:
                dest = (found.group(1) or "").strip()
        said = f"exited worktree to {_short_dir(dest)}" if dest else "exited worktree"
    else:
        return None
    body, trimmed = cut(said, MAX_NOTE)
    return {"role": "note", "text": body + "…" if trimmed else body, "at": at, "pos": pos}
