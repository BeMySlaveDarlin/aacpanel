#!/usr/bin/env python3
"""Filesystem paths shared by the agent modules."""

import os

DEFAULT_STATE_DIR = "/var/lib/aacpanel"


def state_dir():
    """Returns the state directory of this machine."""
    return os.environ.get("AACP_STATE_DIR") or DEFAULT_STATE_DIR


def root():
    return os.environ.get("AACP_ROOT") or os.path.join(os.environ.get("HOME", ""), ".aacpanel")


def layout():
    try:
        with open(os.path.join(root(), "layout"), encoding="utf-8") as f:
            return 1 if f.read().strip() == "1" else 0
    except (OSError, UnicodeError):
        return 0


def _xdg(key, fallback):
    return os.environ.get(key) or os.path.join(os.environ.get("HOME", ""), fallback)


def _config(consumer):
    """Only configuration moves into the root, a directory per consumer."""
    return os.path.join(root(), "config", consumer)


def _legacy_config():
    return os.path.join(_xdg("XDG_CONFIG_HOME", ".config"), "aacpanel")


def host_env():
    """Returns the host description; AACP_HOSTCFG names the file itself."""
    if own := os.environ.get("AACP_HOSTCFG"):
        return own
    if layout() == 1:
        return os.path.join(_config("host"), "host.env")
    return os.path.join(state_dir(), "host.env")


def tls_answers():
    if layout() == 1:
        return os.path.join(_config("tls"), "lan-tls.json")
    return os.path.join(_legacy_config(), "lan-tls.json")


def lego_dir():
    if layout() == 1:
        return _config("lego")
    return os.path.join(_legacy_config(), "lego")


def brief_guide():
    """The old attachment to briefs stays outside the root in every layout."""
    return os.path.join(_legacy_config(), "brief-guide.md")


def executor_state_dir():
    return os.path.join(_xdg("XDG_STATE_HOME", ".local/state"), "aacpanel")


def stream_dir():
    return os.path.join(_xdg("XDG_STATE_HOME", ".local/state"), "aacpanel-stream")


def files_dir():
    if own := os.environ.get("AACP_FILES"):
        return os.path.normpath(own)
    if not os.environ.get("HOME") and not os.environ.get("XDG_DATA_HOME"):
        return os.path.join(os.environ.get("TMPDIR") or "/tmp", f"aacpanel-exec-files-{os.getuid()}")
    return os.path.normpath(os.path.join(_xdg("XDG_DATA_HOME", ".local/share"), "aacpanel-exec", "files"))


def cache_dir():
    return os.path.join(_xdg("XDG_CACHE_HOME", ".cache"), "aacpanel")


def install_dir():
    return os.path.join(_xdg("XDG_STATE_HOME", ".local/state"), "aacpanel-install")


def install_cache_dir():
    return os.environ.get("AACP_INSTALL_CACHE") or os.path.join(_xdg("XDG_CACHE_HOME", ".cache"), "aacpanel-install")


def executor():
    return os.path.join(os.environ.get("HOME", ""), "bin", "aacpanel-exec")


def state(name):
    """Returns the path to a state file by its name."""
    return os.path.join(state_dir(), name)


def under(path, root):
    """Reports whether a directory is a root or lies below it, without reading the disk."""
    root = root.rstrip("/")
    return bool(root) and (path == root or path.startswith(root + "/"))
