"""Subscription limits: claude's from the snapshots written by statusLine, codex's and agy's from the executor."""
import hashlib
import json
import os
import sys
import time

import contours
import held
import paths

import agent

from .forecast import History

# The window codex calls weekly, in minutes. Codex names its windows by how
# long they last and nothing else, and the week is the one the panel shows
# beside the seven days of claude.
CODEX_WEEK_MINUTES = 7 * 24 * 60
CODEX_FIVE_HOUR_MINUTES = 5 * 60


def limits_paths():
    """Returns the limit snapshots of every contour, the personal one first."""
    return contours.files("rate-limits.json", agent.LIMITS_PATH)


def limits_sources():
    """Returns triples of contour name, its config directory and its snapshot path.

    A home moved into a working contour that the host lists still — at its
    old place, a link to the home of an account, or at the home itself — is
    no contour's snapshot: it is the account's, and the row of the account
    carries it. Read under the contour too, it would show its windows twice
    and push its limits twice.
    """
    if agent.LIMITS_PATH:
        return [(contours.PERSONAL, contours.HOME, agent.LIMITS_PATH)]
    return [(name, d, os.path.join(d, "rate-limits.json")) for name, d in contours.profiles()
            if not contours.working_of(d)]


def _number(value):
    return isinstance(value, (int, float)) and not isinstance(value, bool)


def current(window, now):
    """Returns a window of claude's limits as it stands at now.

    A window whose reset has come has started over: the share the snapshot
    holds is of the window that ended, so until a new snapshot the window
    stands at nothing used, with no reset known.
    """
    if isinstance(window, dict) and _number(window.get("resetsAt")) and window["resetsAt"] <= now:
        return {"pct": 0, "resetsAt": None}
    return window


def _codex_sign_in(home):
    """Returns a stable short digest of a home's resolved auth.json path, or empty.

    Homes sharing auth.json through symlinks carry the same sign-in identity
    without reading credentials or exposing host paths.
    """
    if not home:
        return ""
    auth = os.path.realpath(os.path.join(home, "auth.json"))
    if not os.path.isfile(auth):
        return ""
    return hashlib.sha256(auth.encode("utf-8")).hexdigest()[:16]


def codex_block(data, now=None, home=None):
    """Returns the limits of a codex account as the snapshot carries them.

    Every window codex told goes in "windows"; the five-hour and weekly ones
    also have the names of claude's windows when codex told them.
    """
    windows = []
    for key in ("primary", "secondary"):
        w = data.get(key)
        if not isinstance(w, dict) or not _number(w.get("usedPercent")):
            continue
        windows.append({
            "pct": w["usedPercent"],
            "resetsAt": w.get("resetsAt") if _number(w.get("resetsAt")) else None,
            "windowMins": w.get("windowDurationMins") if _number(w.get("windowDurationMins")) else None,
        })
    at = data.get("at") if _number(data.get("at")) else None
    codex_home = data.get("codexHome") if isinstance(data.get("codexHome"), str) else ""
    block = {
        "at": at,
        "ageSec": max(0, int((now or time.time()) - at)) if at else None,
        "codexHome": codex_home,
        "plan": data.get("plan") if isinstance(data.get("plan"), str) else "",
        "windows": windows,
    }
    sign_in = _codex_sign_in(home) or _codex_sign_in(codex_home)
    if sign_in:
        block["signIn"] = sign_in
    for key, minutes in (("fiveHour", CODEX_FIVE_HOUR_MINUTES), ("sevenDay", CODEX_WEEK_MINUTES)):
        window = next((w for w in windows if w["windowMins"] == minutes), None)
        if window:
            block[key] = {"pct": window["pct"], "resetsAt": window["resetsAt"]}
    if isinstance(data.get("reached"), str) and data["reached"]:
        block["reached"] = data["reached"]
    return block


def gemini_block(data, now):
    """Returns agy's quota of the Gemini models as a block of a row, or None where there is none to show.

    The executor reads it with the host's sign-in, which every home of agy
    shares, and keeps its windows under the names of claude's. A host signed
    out of agy has no quota, and neither has one never polled. Every call
    builds its windows anew: a forecast is written into the window of the
    row it is made for.
    """
    if not isinstance(data, dict) or data.get("signedIn") is not True:
        return None
    at = data.get("at") if _number(data.get("at")) else None
    sign_in = data.get("signIn") if isinstance(data.get("signIn"), str) and data["signIn"] else "host"
    block = {"at": at, "ageSec": max(0, int(now - at)) if at else None, "signIn": sign_in}
    for key in ("fiveHour", "sevenDay"):
        window = data.get(key)
        if isinstance(window, dict) and _number(window.get("pct")):
            reset = window.get("resetsAt") if _number(window.get("resetsAt")) else None
            block[key] = current({"pct": window["pct"], "resetsAt": reset}, now)
    return block if "fiveHour" in block or "sevenDay" in block else None


def _claude_row(path, now):
    """Returns the snapshot of claude's limits at path as a row, or None where there is none to read."""
    try:
        with open(path, encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return None
    if not isinstance(data, dict):
        return None
    at = data.get("at")
    data["ageSec"] = max(0, int(now - at)) if isinstance(at, (int, float)) else None
    for key in ("fiveHour", "sevenDay"):
        if key in data:
            data[key] = current(data[key], now)
    return data


def account_rows(now):
    """Returns a row of limits for the home of every account of a working contour that has told them.

    The homes are the host's, as the disk has them: claude's from the
    snapshot the home keeps, codex's from the file its daemon's link keeps
    by the contour and the account, agy's from the quota of the host's
    sign-in, which every home of agy runs on. A row names the contour, the
    agent, the account and the home, and carries the windows as the row of a
    contour does: claude's and agy's five hours and week, codex's windows as
    codex_block says them.
    """
    rows = []
    agy = held.agy_limits()
    for contour, home in contours.account_homes("claude"):
        row = _claude_row(os.path.join(home, "rate-limits.json"), now)
        if row is not None:
            row.update({"profile": contour, "agent": "claude", "account": os.path.basename(home), "configDir": home})
            rows.append(row)
    for contour, home in contours.account_homes("codex"):
        account = os.path.basename(home)
        data = held.codex_account_limits(contour, account)
        if data is not None:
            rows.append({"profile": contour, "agent": "codex", "account": account, "configDir": home,
                         **codex_block(data, now, home=home)})
    for contour, home in contours.account_homes("agy"):
        block = gemini_block(agy, now)
        if block is not None:
            rows.append({"profile": contour, "agent": "agy", "account": os.path.basename(home), "configDir": home,
                         **block})
    return rows


def _forecast_claude(history, key, row):
    for window in ("fiveHour", "sevenDay"):
        history.window(key + (window,), row.get(window), row.get("at"))


def _forecast_codex(history, key, block):
    for i, window in enumerate(block["windows"]):
        name = str(window["windowMins"]) if window["windowMins"] else f"unknown-{i}"
        history.window(key + (name,), window, block["at"])
    for name, minutes in (("fiveHour", CODEX_FIVE_HOUR_MINUTES), ("sevenDay", CODEX_WEEK_MINUTES)):
        window = next((w for w in block["windows"] if w["windowMins"] == minutes), None)
        if window and "forecast" in window:
            block[name]["forecast"] = dict(window["forecast"])


def _put_gemini(found, agy, accounts, now):
    """Gives agy's quota to the rows of the contours agy runs in: the personal one, on the owner's ~/.gemini, and every
    working contour with a home of agy. They all run on the host's one sign-in; a contour with no row yet gets one."""
    if gemini_block(agy, now) is None:
        return
    wanted = [contours.PERSONAL]
    for contour, _ in contours.account_homes("agy"):
        if contour not in wanted:
            wanted.append(contour)
    rows = {row["profile"]: row for row in found}
    for contour in wanted:
        row = rows.get(contour)
        if row is None:
            row = {"profile": contour}
            if accounts.get(contour):
                row["configDir"] = accounts[contour]
            found.append(row)
        row["gemini"] = gemini_block(agy, now)


def limits():
    """Returns the subscription limits of every contour: claude's, codex's where its account told them, and agy's.

    A contour's row carries codex's limits under "codex"; a contour with codex
    limits and no snapshot of claude's gets a row of its own with codex's alone.
    agy's quota of the Gemini models goes under "gemini" the same way (see
    _put_gemini).
    On a root of the panel's own the limits of the homes of accounts go in
    "accounts", a row a home, and the rows of the contours stay as they are.
    """
    found = []
    now = time.time()
    for name, config_dir, path in limits_sources():
        data = _claude_row(path, now)
        if data is None:
            continue
        data["profile"] = name
        data["configDir"] = config_dir
        found.append(data)
    codex = {data["contour"]: data for data in held.codex_limits()}
    for row in found:
        if row["profile"] in codex:
            row["codex"] = codex_block(codex.pop(row["profile"]))
    accounts = dict(contours.profiles())
    for contour, data in codex.items():
        row = {"profile": contour, "codex": codex_block(data)}
        if accounts.get(contour):
            row["configDir"] = accounts[contour]
        found.append(row)
    _put_gemini(found, held.agy_limits(), accounts, now)
    homes = account_rows(now) if paths.layout() == 1 else None
    history = History(paths.state("limits-history.json"), now)
    for row in found:
        _forecast_claude(history, (row["profile"], "claude"), row)
        block = row.get("codex")
        if block:
            _forecast_codex(history, (row["profile"], "codex"), block)
        block = row.get("gemini")
        if block:
            _forecast_claude(history, (row["profile"], "gemini"), block)
    # An account's key names the account beside the contour: the keys of the
    # contours stay as they were, and so does their history.
    for row in homes or []:
        key = (row["profile"], row["agent"], row["account"])
        if row["agent"] == "codex":
            _forecast_codex(history, key, row)
        else:
            _forecast_claude(history, key, row)
    try:
        history.save()
    except OSError as e:
        print(f"aacpanel-agent: could not write limit history to {history.path}: {e}", file=sys.stderr, flush=True)
    if not found and not homes:
        return None
    head = dict(found[0]) if found else {}
    head["contours"] = found
    if homes is not None:
        head["accounts"] = homes
    return head
