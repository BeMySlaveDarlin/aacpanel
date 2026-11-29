#!/usr/bin/env python3
"""Filesystem paths shared by the agent modules."""

import os

DEFAULT_STATE_DIR = "/var/lib/aacpanel"


def state_dir():
    """Returns the state directory of this machine."""
    return os.environ.get("AACP_STATE_DIR") or _path("host", DEFAULT_STATE_DIR)


def root():
    return os.environ.get("AACP_ROOT") or os.path.join(os.environ.get("HOME", ""), ".aacpanel")


def layout():
    try:
        with open(os.path.join(root(), "layout"), encoding="utf-8") as f:
            return 1 if f.read().strip() == "1" else 0
    except (OSError, UnicodeError):
        return 0


def _path(name, legacy):
    return os.path.join(root(), name) if layout() == 1 else legacy


def _xdg(key, fallback):
    return os.environ.get(key) or os.path.join(os.environ.get("HOME", ""), fallback)


def executor_state_dir():
    return _path("state", os.path.join(_xdg("XDG_STATE_HOME", ".local/state"), "aacpanel"))


def stream_dir():
    return _path("stream", os.path.join(_xdg("XDG_STATE_HOME", ".local/state"), "aacpanel-stream"))


def files_dir():
    if own := os.environ.get("AACP_FILES"):
        return os.path.normpath(own)
    if layout() == 1:
        return os.path.join(root(), "files")
    if not os.environ.get("HOME") and not os.environ.get("XDG_DATA_HOME"):
        return os.path.join(os.environ.get("TMPDIR") or "/tmp", f"aacpanel-exec-files-{os.getuid()}")
    return os.path.normpath(os.path.join(_xdg("XDG_DATA_HOME", ".local/share"), "aacpanel-exec", "files"))


def config_dir():
    return _path("config", os.path.join(_xdg("XDG_CONFIG_HOME", ".config"), "aacpanel"))


def cache_dir():
    return _path("cache", os.path.join(_xdg("XDG_CACHE_HOME", ".cache"), "aacpanel"))


def install_dir():
    return _path("install", os.path.join(_xdg("XDG_STATE_HOME", ".local/state"), "aacpanel-install"))


def install_cache_dir():
    return os.environ.get("AACP_INSTALL_CACHE") or _path(
        "cache/install", os.path.join(_xdg("XDG_CACHE_HOME", ".cache"), "aacpanel-install"))


def executor():
    return _path("bin/aacpanel-exec", os.path.join(os.environ.get("HOME", ""), "bin", "aacpanel-exec"))


def state(name):
    """Returns the path to a state file by its name."""
    return os.path.join(state_dir(), name)


def under(path, root):
    """Reports whether a directory is a root or lies below it, without reading the disk."""
    root = root.rstrip("/")
    return bool(root) and (path == root or path.startswith(root + "/"))
