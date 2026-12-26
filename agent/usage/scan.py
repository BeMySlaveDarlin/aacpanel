"""What lies on disk: the transcripts of every contour and the order they are handed out in."""

import glob
import hashlib
import os

import contours

PROJECTS = os.environ.get("AACP_CLAUDE_PROJECTS")

HEAD_BYTES = 4096

_MISSING = object()


def roots():
    """Returns pairs of contour and conversation directory, the personal one first."""
    if PROJECTS:
        return [("", PROJECTS)]
    return [(name, path) for name, _, path in contours.walked("projects")]


def codex_roots():
    """Returns pairs of contour and codex sessions directory, each real directory once."""
    return [(name, path) for name, _, path in contours.codex_walked("sessions")]


def agy_roots():
    """Returns pairs of contour and agy brain directory, each real directory once."""
    return [(name, path) for name, _, path in contours.agy_walked(os.path.join("antigravity-cli", "brain"))]


def scan_list(pairs=None, heads=False):
    """Returns every transcript of every contour: path, contour, inode and size."""
    out = []
    for contour, root in (pairs if pairs is not None else roots()):
        found = glob.glob(os.path.join(root, "*", "*.jsonl"))
        found += glob.glob(os.path.join(root, "*", "*", "subagents", "*.jsonl"))
        for path in found:
            try:
                st = os.stat(path)
            except OSError:
                continue
            row = {"path": path, "contour": contour,
                   "inode": st.st_ino, "size": st.st_size}
            if heads:
                row["head"] = head_sum(path)
                row["first"] = first_stamp(path)
            out.append(row)
    return out


def scan_codex(pairs=None, heads=False):
    """Returns every codex rollout of every contour: path, contour, inode and size."""
    out = []
    for contour, root in (pairs if pairs is not None else codex_roots()):
        found = glob.glob(os.path.join(glob.escape(root), "*", "*", "*", "rollout-*.jsonl"))
        for path in found:
            try:
                st = os.stat(path)
            except OSError:
                continue
            row = {"path": path, "contour": contour,
                   "inode": st.st_ino, "size": st.st_size}
            if heads:
                row["head"] = head_sum(path)
                row["first"] = first_stamp(path)
            out.append(row)
    return out


def scan_agy(pairs=None, heads=False):
    """Returns every agy transcript_full.jsonl of every contour, each real file once."""
    from chat import agy as agy_chat

    out, seen = [], set()
    for contour, root in (pairs if pairs is not None else agy_roots()):
        pattern = os.path.join(glob.escape(root), "*", ".system_generated", "logs", agy_chat.TRANSCRIPT)
        for path in sorted(glob.glob(pattern)):
            if not agy_chat.session_id(path):
                continue
            real = os.path.realpath(path)
            if real in seen:
                continue
            try:
                st = os.stat(path)
            except OSError:
                continue
            seen.add(real)
            row = {"path": path, "contour": contour,
                   "inode": st.st_ino, "size": st.st_size}
            if heads:
                row["head"] = head_sum(path)
                row["first"] = first_stamp(path)
            out.append(row)
    return out


def first_stamp(path):
    """Returns the time of the first record of a file, empty when there is none."""
    try:
        with open(path, "rb") as f:
            head = f.read(HEAD_BYTES)
    except OSError:
        return ""
    for key in (b'"timestamp"', b'"created_at"'):
        i = head.find(key)
        if i < 0:
            continue
        i = head.find(b":", i + len(key))
        if i < 0:
            continue
        i = head.find(b'"', i)
        if i < 0:
            continue
        j = head.find(b'"', i + 1)
        if j < 0:
            continue
        return head[i + 1:j].decode("utf-8", "replace")
    return ""


def order_by_first_record(items):
    """Returns the same list ordered by the time of the first record."""
    def key(it):
        stamp = it.get("first", _MISSING)
        if stamp is _MISSING:
            stamp = first_stamp(it["path"])
        return (not stamp, stamp)

    return sorted(items, key=key)


def head_sum(path, size=HEAD_BYTES):
    """Returns the hash of the file head as bytes."""
    try:
        with open(path, "rb") as f:
            return hashlib.sha256(f.read(size)).digest()
    except OSError:
        return b""
