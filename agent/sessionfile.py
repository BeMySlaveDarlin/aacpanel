"""The names of the files the panel keeps of a session on the host: its checklist, its role.

A session is told by the account it runs in — the config directory of claude —
by where it works and by its name. The name of the file is a hash of the two
paths and the name of the session, or of the paths alone for a session without
a name: the one the executor computes in internal/sessionfile. What "where" is
belongs to the file: a checklist and a role are kept by the repository, and a
checklist kept by the directory is read until its session writes it again.
"""
import hashlib
import os
import posixpath

import contours
import paths


def state_dir(kind):
    """Returns where the executor keeps the files of one kind: the owner's state."""
    return os.path.join(paths.executor_state_dir(), kind)


def clean(path):
    """Returns a path in the form the executor names the file by, or None when it is not absolute.

    The form is Go's filepath.Clean: posixpath keeps a leading double slash,
    Go does not.
    """
    if not isinstance(path, str) or not path.startswith("/"):
        return None
    path = posixpath.normpath(path)
    return "/" + path.lstrip("/") if path.startswith("//") else path


def config_key(config_dir):
    """Returns the config directory a session is keyed by, or None when it is not absolute.

    What is kept of a session by its place is the contour's, not the
    account's: the home of an account of a working contour,
    <...>/contours/<contour>/<agent>/accounts/<account>, is named by the
    shared/ of its agent, so the sessions of the accounts of a contour in one
    directory see one another's. The form is a key and is not opened. The
    executor names places by the same rule (mcp.Place.Clean).
    """
    config_dir = clean(config_dir)
    if config_dir is None:
        return None
    parts = config_dir.split("/")
    if (len(parts) >= 6 and parts[-2] == "accounts" and parts[-5] == contours.CONTOURS
            and parts[-3] in contours.ACCOUNT_AGENTS and contours.plain(parts[-4]) and contours.plain(parts[-1])):
        return "/".join(parts[:-2] + ["shared"])
    return config_dir


def name(value):
    """Returns the name of a session, empty for one without a name."""
    return value if isinstance(value, str) and value else ""


def file_name(config_dir, where, session=None):
    """Returns the name of the file kept of a session, or None for a place that is not one."""
    config_dir, where = config_key(config_dir), clean(where)
    if config_dir is None or where is None:
        return None
    key = os.fsencode(config_dir) + b"\0" + os.fsencode(where)
    if name(session):
        key += b"\0" + os.fsencode(session)
    return hashlib.sha256(key).hexdigest()[:32] + ".json"
