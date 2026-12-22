#!/usr/bin/env python3
"""Models of a contour: the menu claude gave its account, and the window of a model.

The collector asks no one which models an account has: claude alone talks to
Anthropic, and an account may reach it through an address of its own. At the
handshake of a session on the stream the holder keeps the menu claude named
for the account (internal/stream, CatalogPath); a contour none of whose
sessions has run on the stream has no menu yet.
"""

import hashlib
import json
import os

import contours
import paths

CATALOGS = "catalogs"


def path_of(config_dir):
    """Returns where the holders keep the menu of the account of a config directory.

    The file is named by a hash of the directory with its links resolved, as
    the holder names it: a home reached by two paths is one account, and the
    name says nothing of where the home lies.
    """
    key = hashlib.sha256(os.path.realpath(config_dir).encode("utf-8")).hexdigest()[:32]
    return os.path.join(paths.stream_dir(), CATALOGS, key + ".json")


def menu(config_dir):
    """Returns the menu of an account as the last of its sessions on the stream was given it, or None where there is none to read."""
    try:
        with open(path_of(config_dir), encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return None
    items = data.get("models") if isinstance(data, dict) else None
    if not isinstance(items, list):
        return None
    out = []
    for item in items:
        if not isinstance(item, dict):
            continue
        mid = item.get("id")
        if not isinstance(mid, str) or not mid:
            continue
        row = {"id": mid, "name": mid}
        for key in ("value", "name", "description"):
            if isinstance(item.get(key), str) and item[key]:
                row[key] = item[key]
        window, known = limit_for(mid)
        if known:
            row["window"] = window
        out.append(row)
    if not out:
        return None
    at = data.get("at")
    return {"at": at if isinstance(at, int) else 0, "models": out}


def catalog():
    """Returns the menu of every contour's account, as it goes into the snapshot."""
    out = []
    for name, config_dir in contours.profiles():
        found = menu(config_dir)
        if found is None:
            out.append({"profile": name, "state": "unknown"})
        else:
            out.append({"profile": name, "state": "ok", "at": found["at"], "models": found["models"]})
    return {"contours": out}


# The windows of the models: a substring of the id and its window, tried in
# order. claude names no window in its menu, so the table is the collector's
# own, and a model it does not name has the default, not known.
MODEL_LIMITS = (
    ("[1m]", 1_000_000),
    ("claude-opus-5", 1_000_000),
    ("claude-fable-5", 1_000_000),
    ("claude-sonnet-5", 1_000_000),
    ("claude-haiku-5", 1_000_000),
    ("claude-opus-4-8", 1_000_000),
    ("claude-opus-4-7", 1_000_000),
    ("claude-opus-4-6", 1_000_000),
    ("claude-sonnet-4-6", 1_000_000),
    ("claude-opus-4-5", 200_000),
    ("claude-sonnet-4-5", 200_000),
    ("claude-haiku-4-5", 200_000),
    ("gemini-4-", 1_048_576),
    ("gemini-pro-orchestrator", 1_048_576),
)
DEFAULT_LIMIT_TOKENS = 1_000_000


def limit_for(model):
    """Returns the context limit of a model and whether the model is known."""
    if not model:
        return DEFAULT_LIMIT_TOKENS, False
    for key, value in MODEL_LIMITS:
        if key in model:
            return value, True
    return DEFAULT_LIMIT_TOKENS, False
