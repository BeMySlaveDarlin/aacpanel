#!/usr/bin/env python3
"""Claude contours: several config directories instead of one."""

import json
import os
import stat
import unicodedata

import paths

REGISTRY = os.environ.get("AACP_CLAUDE_REGISTRY", "")
HOME_ENV = "AACP_CLAUDE_HOME"
PERSONAL = "personal"
AGENTS_ENV = "AACP_AGENTS"
HOME = os.path.expanduser(
    (os.environ.get(HOME_ENV) or "~/.claude").split(os.pathsep)[0].strip()
    or "~/.claude")


def agents():
    """Returns the agents the install chose for the panel to serve, as AACP_AGENTS names them, or None where it names none.

    The installer writes them apart by commas, claude,codex: names are words,
    not paths, and go the way its --agents takes them rather than with the
    colons of the lists of directories. No key, or one of blanks, is an install
    made before the choice, which serves every agent it finds.
    """
    raw = os.environ.get(AGENTS_ENV) or ""
    if not raw.strip():
        return None
    return [name.strip() for name in raw.split(",") if name.strip()]


def served(agent):
    """Says whether the host serves the agent: AACP_AGENTS names it, or is not set at all.

    Every list of an agent's contours and homes asks this first, so an agent
    taken off is offered nowhere, though the keys of its homes stay in
    host.env for the day it is chosen again. The executor reads the same rule
    (internal/contours, Serves).
    """
    chosen = agents()
    return chosen is None or agent in chosen


def _env_dirs():
    raw = os.environ.get(HOME_ENV)
    if raw is None or not raw.strip():
        return [HOME]
    out = []
    for part in raw.split(os.pathsep):
        d = os.path.expanduser(part.strip())
        if d and d not in out:
            out.append(d)
    if HOME not in out:
        out.insert(0, HOME)
    return out


def _name_of(config_dir, own=".claude"):
    name = os.path.basename(config_dir.rstrip("/")) or config_dir
    return PERSONAL if name == own else name.lstrip(".")


CODEX_ENV = "AACP_CODEX_HOMES"
CODEX_HOME = "~/.codex"

AGY_ENV = "AACP_AGY_HOMES"
AGY_HOME = "~/.gemini"


def agy_homes():
    """Returns every agy home of the host as pairs of contour name and directory.

    The homes of the contours the host lists come first, in the order named
    (~/.gemini when none is named), then the home of every agy account of a
    working contour, by contour and account, under the contour it lies in. A
    host that does not serve agy has none.
    """
    out = listed_agy_homes()
    listed = {d for _, d in out}
    return out + [(c, d) for c, d in account_homes("agy") if d not in listed]


def listed_agy_homes():
    """Returns the agy homes of the contours the host lists, as pairs of contour name and directory.

    A home is named the way a codex home is: ~/.gemini is the personal one,
    any other by its last part without the leading dot, paired with the claude
    contour of that name where one exists. A host that does not serve agy
    lists none, ~/.gemini included.
    """
    if not served("agy"):
        return []
    raw = os.environ.get(AGY_ENV) or ""
    out = []
    for part in (raw.split(os.pathsep) if raw.strip() else [AGY_HOME]):
        d = os.path.expanduser(part.strip())
        if d and d not in out:
            out.append(d)
    return list(zip(_paired([_name_of(d, ".gemini") for d in out]), out))


def agy_contour(home):
    """Returns the contour an agy home belongs to: the working contour it lies
    in or leads into, else the one it is listed under, else the name a listed
    home of that directory would have."""
    if not home or not home.strip():
        return PERSONAL
    home = os.path.normpath(os.path.expanduser(home.strip()))
    working = working_of(home)
    if working:
        return working
    for contour, listed in listed_agy_homes():
        if os.path.normpath(listed) == home:
            return contour
    return _name_of(home, ".gemini")


def codex_homes():
    """Returns every codex home of the host as pairs of contour name and directory.

    The homes of the contours the host lists come first, in the order named,
    then the home of every codex account of a working contour, by contour and
    account, under the contour it lies in; shared/ of a working contour is
    none of them, no daemon runs on it. A host that does not serve codex has
    none. The executor lists them by the same rule.
    """
    out = listed_codex_homes()
    listed = {d for _, d in out}
    return out + [(c, d) for c, d in account_homes("codex") if d not in listed]


def listed_codex_homes():
    """Returns the codex homes of the contours the host lists, as pairs of contour name and directory, in the order named.

    A home is named the way a claude config directory is: ~/.codex is the
    personal one, any other by its last part without the leading dot. It pairs
    with the claude contour whose account bears that name —
    ~/.codex-profiles/claude-work with the account of ~/.claude-work — and,
    failing that, with the contour the installer puts on the map under that
    name: ~/.codex-profiles/work with the same account, which the installer
    offers to call work. Either way the home stands under the account's name,
    so the archive, the runs and New of the contour find it the same.

    A contour pairs with one home: the one named after the account wins over
    the one named after the map, and of two of one name the first listed. A
    home left over, like one that claims no contour, stands as a contour of
    its own name. The executor pairs them by the same rule.

    A host that does not serve codex lists none, ~/.codex included, which is
    otherwise there by default. One that does not serve claude has no claude
    account to pair a home with: every home stands under its own name, the
    one the installer gives its contour on the map.
    """
    if not served("codex"):
        return []
    raw = os.environ.get(CODEX_ENV) or ""
    out = []
    for part in (raw.split(os.pathsep) if raw.strip() else [CODEX_HOME]):
        d = os.path.expanduser(part.strip())
        if d and d not in out:
            out.append(d)
    return list(zip(_paired([_name_of(d, ".codex") for d in out]), out))


def _suggested_name(config_dir):
    """Returns the name the installer offers for the contour of a claude config
    directory on the map: personal for ~/.claude, any other its last part
    without a leading .claude- or dot, in lower case — ~/.claude-work is work."""
    name = os.path.basename(config_dir.rstrip("/")) or config_dir
    if name == ".claude":
        return PERSONAL
    if name.startswith(".claude-"):
        name = name[len(".claude-"):]
    if name.startswith("."):
        name = name[1:]
    return name.lower()


def _paired(names):
    """Returns the contour each codex home of these names stands under, in their
    order: every home named after an account first, wherever it is listed,
    then the homes named after the map."""
    accounts = [(name, _suggested_name(d)) for name, d, _ in _rows()]
    own = {name for name, _ in accounts}
    out, claimed = [None] * len(names), set()
    for i, name in enumerate(names):
        if name in own and name not in claimed:
            out[i] = name
            claimed.add(name)
    for i, name in enumerate(names):
        if out[i] is not None:
            continue
        account = next((a for a, suggested in accounts if suggested == name), None)
        if account is not None and account not in claimed:
            out[i] = account
            claimed.add(account)
        else:
            out[i] = name
    return out


def codex_contour(home):
    """Returns the contour a codex home belongs to: the working contour it lies
    in or leads into, else the one it is listed under, else the name a listed
    home of that directory would have."""
    home = os.path.normpath(home)
    working = working_of(home)
    if working:
        return working
    for contour, listed in listed_codex_homes():
        if os.path.normpath(listed) == home:
            return contour
    return _name_of(home, ".codex")


def codex_account(home):
    """Returns the contour owning a home's auth file, without opening the credentials.

    Several homes can share an account through symlinks: the file's home
    pays for all of them, independently of the contour a thread runs in.
    The listed home lets the screen find its label in the profile map.
    """
    if not home:
        return None
    auth = os.path.realpath(os.path.join(home, "auth.json"))
    if not os.path.isfile(auth):
        return None
    owner = os.path.dirname(auth)
    owner = next((listed for _, listed in codex_homes() if os.path.realpath(listed) == owner), owner)
    return {"profile": codex_contour(owner), "codexHome": owner}


def claude_account(pid, start):
    """Returns the token owner a wrapper recorded for this exact process, or None.

    A contour can borrow another account's token. Its launch mark follows the
    process, since changing the wrapper's routing does not change a running
    session's credentials. Reused pids must not inherit an earlier owner's mark.
    """
    directory = os.environ.get("AACP_TOKEN_OWNERS_DIR")
    if not directory or not start or type(pid) is not int or pid <= 0:
        return None
    try:
        with open(os.path.join(os.path.expanduser(directory), f"{pid}.json"), encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return None
    if (not isinstance(data, dict) or type(data.get("pid")) is not int
            or data["pid"] != pid or str(data.get("procStart")) != start):
        return None
    owner = data.get("owner")
    if not isinstance(owner, str) or not owner.strip():
        return None
    account = {"profile": owner}
    # The wrapper names the owner as its registry does, which a home moved
    # into a working contour outlives.
    for name, config_dir, _, _ in _listed_rows():
        if name == owner and os.path.isdir(config_dir):
            account["configDir"] = config_dir
            break
    return account


def config_dirs():
    """Returns every config directory claude runs with on this host.

    Those of the contours the host lists come first, the personal one first,
    then the home of every claude account of a working contour, by contour and
    account; shared/ of a working contour is none of them, no session starts
    on it. The executor lists them by the same rule.
    """
    out = [d for _, d in profiles()]
    return out + [d for _, d in account_homes("claude") if d not in out]


# The directory of the working contours in the panel's root.
CONTOURS = "contours"


def account_homes(agent="claude"):
    """Returns the homes of the agent's accounts in the working contours, as pairs of contour and directory.

    They lie in contours/<contour>/<agent>/accounts/<account> of the panel's
    root, by contour and account, as the disk has them: the host does not
    read the map. A host whose panel has no root of its own yet has none, and
    neither has one that does not serve the agent.
    """
    if paths.layout() != 1 or not served(agent):
        return []
    base = os.path.join(paths.root(), CONTOURS)
    out = []
    for contour in _entries_of(base):
        accounts = os.path.join(base, contour, agent, "accounts")
        out.extend((contour, os.path.join(accounts, account)) for account in _entries_of(accounts))
    return out


def sign_in(agent, home):
    """Says whether the home of an account holds a sign-in of its agent, and who it is where the agent names them.

    claude's sign-in is the claude.ai one of .credentials.json, and who signed
    in is the e-mail .claude.json keeps of the account; codex's is its
    auth.json, and codex names nobody without reading the tokens. Nothing of a
    token leaves here. The executor reads the same rule
    (internal/contourhome/testdata/signin.json).
    """
    if agent == "claude":
        creds = _json_of(os.path.join(home, ".credentials.json"))
        oauth = creds.get("claudeAiOauth") if isinstance(creds, dict) else None
        if not isinstance(oauth, dict) or not isinstance(oauth.get("accessToken"), str) or not oauth["accessToken"]:
            return False, ""
        config = _json_of(os.path.join(home, ".claude.json"))
        account = config.get("oauthAccount") if isinstance(config, dict) else None
        who = account.get("emailAddress") if isinstance(account, dict) else None
        return True, who if isinstance(who, str) else ""
    if agent == "codex":
        try:
            st = os.stat(os.path.join(home, "auth.json"))
        except OSError:
            return False, ""
        return stat.S_ISREG(st.st_mode) and st.st_size > 0, ""
    return False, ""


def _json_of(path):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f)
    except (OSError, ValueError):
        return None


def sign_ins():
    """Returns whether the home of every account of a working contour is signed in, a row a home.

    A row names the contour, the agent and the account, never the home: the
    map's answer carries it to the screens. agy signs in on the host and not
    in a home, so every home of agy has the host's sign-in as the executor's
    poll last found it; before the first poll its homes have no row, which
    the screens read as not known yet rather than as signed out.
    """
    rows = []
    for agent in ACCOUNT_AGENTS:
        homes = account_homes(agent)
        host = _host_signed_in() if agent == "agy" and homes else None
        for contour, home in homes:
            if agent == "agy":
                if host is None:
                    continue
                signed, who = host, ""
            else:
                signed, who = sign_in(agent, home)
            rows.append({"profile": contour, "agent": agent, "account": os.path.basename(home),
                         "signedIn": signed, "who": who})
    return rows


def token_sign_ins():
    """Returns how the last probe of the limits went on the token of every claude account on its token, a row an account.

    The executor writes a status a probe, by contour and account, beside the
    quota of agy (internal/executor/limits.go, TokenStatus): when the probe
    ran, the print of the token it was given — none where the host kept no
    token to give — whether claude took it, and why not. Nothing of the token
    is there. Which accounts run on a token is the map's to say: the service
    takes a row for an account the map has on its token, and for no other.
    """
    import held  # held imports this module: at the top of both they would import each other
    base = os.path.join(held.stream_dir(), "claude-tokens")
    rows = []
    for contour in _names_in(base):
        for name in _names_in(os.path.join(base, contour), ".json"):
            data = _json_of(os.path.join(base, contour, name + ".json"))
            if not isinstance(data, dict) or not isinstance(data.get("signedIn"), bool):
                continue
            at, print_, error = data.get("at"), data.get("print"), data.get("error")
            rows.append({"profile": contour, "account": name, "signedIn": data["signedIn"],
                         "at": at if isinstance(at, int) else 0,
                         "print": print_ if isinstance(print_, str) else "",
                         "error": error if isinstance(error, str) else ""})
    return rows


def _names_in(d, suffix=""):
    """Returns the names in d a contour or an account may be named by, the suffix cut, in order of name."""
    try:
        names = sorted(os.listdir(d))
    except OSError:
        return []
    out = []
    for n in names:
        if suffix:
            if not n.endswith(suffix) or not os.path.isfile(os.path.join(d, n)):
                continue
            n = n[:-len(suffix)]
        elif not os.path.isdir(os.path.join(d, n)):
            continue
        if plain(n):
            out.append(n)
    return out


def _host_signed_in():
    """Says whether agy is signed in on the host, as the executor's poll last found, or None before it has."""
    import held  # held imports this module: at the top of both they would import each other
    data = held.agy_limits()
    return data["signedIn"] if data else None


def _entries_of(d):
    """Returns the directories in d a contour or an account may be named by, in order of name."""
    try:
        names = sorted(os.listdir(d))
    except OSError:
        return []
    return [n for n in names if plain(n) and not os.path.islink(os.path.join(d, n))
            and os.path.isdir(os.path.join(d, n))]


# The agents whose accounts have homes in a working contour.
ACCOUNT_AGENTS = ("claude", "codex", "agy")


def plain(name):
    """Says whether a name is one plain entry of a directory, as a contour and an account are named:
    letters, digits, spaces, dashes, underscores and dots, no dot first, no two in a row, no space at either end."""
    if not name or len(name.encode("utf-8", "surrogatepass")) > 255 or name.startswith(".") or ".." in name:
        return False
    if name.strip() != name:
        return False
    for ch in name:
        kind = unicodedata.category(ch)
        if kind[0] not in "LM" and kind != "Nd" and ch not in " -_.":
            return False
    return True


def working_contour(path):
    """Returns the working contour a path lies in, or None: anything under contours/<contour>/ of the panel's root is its."""
    if paths.layout() != 1 or not os.path.isabs(path or ""):
        return None
    return _contour_under(os.path.join(paths.root(), CONTOURS), os.path.normpath(path))


def working_of(path):
    """Returns the working contour a path lies in or leads into, or None.

    The old place of a home moved into a working contour is a link to the
    home of its account, and a session started there runs on that account:
    named after the link, it would be a contour the map does not have.
    """
    working = working_contour(path)
    if working or paths.layout() != 1 or not os.path.isabs(path or ""):
        return working
    return _contour_under(os.path.realpath(os.path.join(paths.root(), CONTOURS)), os.path.realpath(path))


def account_home(config_dir):
    """Returns the home of the account a config directory leads to, or the directory as it is.

    The old place of a home moved into a working contour is a link to the
    home of its account, and a session started there runs on that account:
    the service names the account by the path of its home, which the link
    does not carry. The home is said under the panel's root, as the homes of
    accounts are listed.
    """
    if not config_dir or paths.layout() != 1 or not os.path.isabs(config_dir) or working_contour(config_dir):
        return config_dir
    base = os.path.join(paths.root(), CONTOURS)
    parts = os.path.relpath(os.path.realpath(config_dir), os.path.realpath(base)).split(os.sep)
    if (len(parts) != 4 or parts[1] not in ACCOUNT_AGENTS or parts[2] != "accounts"
            or not plain(parts[0]) or not plain(parts[3])):
        return config_dir
    return os.path.join(base, *parts)


def _contour_under(base, path):
    name = os.path.relpath(path, base).split(os.sep)[0]
    return name if plain(name) else None


def contour_of(config_dir):
    """Returns the contour of a claude config directory, as the executor names it.

    The working contour it lies in or leads into, else the name the host lists
    it under, else its own name; no directory is the personal one.
    """
    if not config_dir or not config_dir.strip():
        return PERSONAL
    d = os.path.normpath(os.path.expanduser(config_dir.strip()))
    working = working_of(d)
    if working:
        return working
    for name, listed, _ in _rows():
        if os.path.normpath(listed) == d:
            return name
    return _name_of(d)


def walked(name):
    """Returns the named directory of every config directory as triples of contour, config directory and path, each directory once.

    The accounts of a working contour share their conversations and their
    live sessions through links to one directory: walked through each
    account, one conversation would be seen once an account, under as many
    paths. A directory is told by its real path, and the first config
    directory leading to it keeps it.
    """
    out, seen = [], set()
    for contour, d in profiles() + account_homes("claude"):
        path = os.path.join(d, name)
        real = os.path.realpath(path)
        if real in seen:
            continue
        seen.add(real)
        out.append((contour, d, path))
    return out


def codex_walked(name):
    """Returns the named directory of every codex home as triples of contour, home and path, each directory once.

    The accounts of a working contour share their sessions directory through
    links to shared/sessions: walked through each account, one rollout would
    be seen once an account, under as many paths. A directory is told by its
    real path, and the first home leading to it keeps it.
    """
    out, seen = [], set()
    for contour, d in codex_homes():
        if not os.path.isdir(d):
            continue
        path = os.path.join(d, name)
        real = os.path.realpath(path)
        if real in seen:
            continue
        seen.add(real)
        out.append((working_of(d) or contour, d, path))
    return out


def agy_walked(name):
    """Returns the named directory of every agy home as triples of contour, home and path, each directory once.

    Accounts of a working contour may reach the same brain directory through
    links: deduplicating by real path keeps each real directory once.
    """
    out, seen = [], set()
    for contour, d in agy_homes():
        if not os.path.isdir(d):
            continue
        path = os.path.join(d, name)
        real = os.path.realpath(path)
        if real in seen:
            continue
        seen.add(real)
        out.append((working_of(d) or contour, d, path))
    return out


def _rows():
    return [(name, d, token) for name, d, token, _ in _routed_rows()]


def _routed_rows():
    """Returns the contours with the registry's word on each: the directory
    prefix it routes by, or None for one the registry does not hold.

    A home moved into a working contour, listed at its old place or at the
    home of its account, stands under the name of its working contour, as the
    executor names it (internal/contours, ContourOf): what the registry calls
    it is the name of before the move, and under it the collector and the
    executor would tell one contour as two."""
    return [(working_of(d) or name, d, token, prefix) for name, d, token, prefix in _listed_rows()]


def renamed():
    """Returns the names the host's registry gives homes moved into a working contour, each with the contour's name.

    The collector names such a home by its working contour, and what it
    collected of the home before the move stands under the registry's name:
    the service renames it by these pairs, so the usage of one contour is not
    shown as two. A name the registry gives a home it keeps as well, or homes
    of two working contours, is renamed to nothing: its sessions are not all
    the one contour's.
    """
    working, kept = {}, set()
    for name, d, _, _ in _listed_rows():
        contour = working_of(d)
        if not contour:
            kept.add(name)
        elif contour != name:
            working.setdefault(name, set()).add(contour)
    return [(name, next(iter(to))) for name, to in working.items() if len(to) == 1 and name not in kept]


def _listed_rows():
    """Returns the contours as the host lists them, each under the name its registry gives it.

    A host that does not serve claude has no claude contour, ~/.claude
    included, which is otherwise there by default."""
    if not served("claude"):
        return []
    reg, order = {}, []
    for parts in _entries():
        d = os.path.expanduser(parts[2])
        if d in reg:
            continue
        reg[d] = (parts[0], parts[3] if len(parts) > 3 else "", parts[1])
        order.append(d)

    rows, seen = [], set()

    def put(d, name, token, prefix):
        if d in seen:
            return
        seen.add(d)
        rows.append((name, d, token, prefix))

    for d in _env_dirs():
        name, token, prefix = reg.get(d, (_name_of(d), "-", None))
        put(d, name, token, prefix)
    for d in order:
        name, token, prefix = reg[d]
        put(d, name, token, prefix)
    return rows


def _entries():
    try:
        with open(REGISTRY, encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if not line or line.startswith("#"):
                    continue
                parts = [x.strip() for x in line.split("|")]
                if len(parts) >= 3:
                    yield parts
    except OSError:
        return


def prefixes():
    """Returns the directory prefixes of work contours, without * and without duplicates."""
    out = []
    for parts in _entries():
        prefix = parts[1]
        if prefix in ("", "*"):
            continue
        p = os.path.expanduser(prefix)
        if p not in out:
            out.append(p)
    return out


def profiles():
    """Returns contours as pairs of profile name and config directory, the personal one first."""
    return [(name, d) for name, d, _ in _rows() if os.path.isdir(d)]


def _settings_of(config_dir):
    path = os.path.join(config_dir, "settings.json")
    try:
        with open(path, encoding="utf-8") as f:
            data = json.load(f)
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


def _hooks_of(config_dir):
    data = _settings_of(config_dir)
    return data.get("hooks") if data is not None else None


def _account_of(settings):
    """Returns what the account starts a session with, in the map's words.

    Three keys and nothing else: the settings hold the environment of the account,
    tokens among it, and the panel has no business carrying that anywhere.
    """
    out = {}
    for key, value in (("model", settings.get("model")),
                       ("effort", settings.get("effortLevel")),
                       ("permissionMode", (settings.get("permissions") or {}).get("defaultMode"))):
        if isinstance(value, str) and value:
            out[key] = value
    return out


def _hooks_state(base, config_dir):
    if base is None:
        return "unknown"
    hooks = _hooks_of(config_dir)
    if hooks is None:
        return "unknown"
    return "same" if hooks == base else "diverged"


def _codex_home_of(name):
    """Returns the codex home of a contour: the one the host lists that pairs
    with it, as the executor pairs it, or None where its directory is not
    there; a contour none pairs with has the home of the first of its accounts
    of codex, as the executor asks the models of such a contour, and None with
    no account either. The host does not read the map, so the account the
    contour is bound to is the service's to know."""
    for contour, d in listed_codex_homes():
        if contour == name:
            return d if os.path.isdir(d) else None
    for contour, d in account_homes("codex"):
        if contour == name:
            return d
    return None


def _agy_home_of(name):
    """Returns the agy home of a contour: the listed one when its directory exists,
    else the first agy account home of that contour, or None."""
    for contour, d in listed_agy_homes():
        if contour == name:
            return d if os.path.isdir(d) else None
    for contour, d in account_homes("agy"):
        if contour == name:
            return d
    return None


def described():
    """Returns the profiles with the state of their authorization and hooks.

    A claude contour carries the codex and agy homes New offers them by. A
    contour of codex or agy no claude contour carries stands alone, with its
    home and nothing of claude's, under the name the installer gives it on the
    map: every one on a host that does not serve claude, and on one that does
    a home no claude account pairs with, and a working contour whose name no
    claude contour bears, by the home of its first account. The first home of
    a name stands for it, as the executor pairs them.
    """
    out = _claude_described() if served("claude") else []
    named = {row["name"] for row in out}
    for contour, d in codex_homes():
        if contour in named or not os.path.isdir(d):
            continue
        named.add(contour)
        row = {"name": contour, "codexHome": d}
        agy = _agy_home_of(contour)
        if agy is not None:
            row["agyHome"] = agy
        out.append(row)
    for contour, d in agy_homes():
        if contour in named or not os.path.isdir(d):
            continue
        named.add(contour)
        out.append({"name": contour, "agyHome": d})
    return out


def _claude_described():
    """Returns the claude contours with the state of their authorization and hooks."""
    base = _hooks_of(HOME)
    out = []
    for name, conf, token, prefix in _routed_rows():
        if not os.path.isdir(conf):
            continue
        if not token or token == "-":
            auth = "builtin"
        else:
            auth = "token" if os.path.isfile(os.path.expanduser(token)) else "missing"
        row = {"name": name, "configDir": conf, "auth": auth}
        # The old place of a home moved into the panel's root is a link to the
        # home of its account, which a wrapper's registry may name still: the
        # panel binds accounts to the contour of a moved home alone.
        if os.path.islink(conf) and working_contour(os.path.realpath(conf)):
            row["moved"] = True
        # The registry of the router holds the account: the directory a
        # session starts in picks it, by this prefix ("*" for the rest).
        if prefix is not None:
            row["routed"] = True
            row["prefix"] = prefix
        if conf != HOME:
            row["hooks"] = _hooks_state(base, conf)
        settings = _settings_of(conf)
        if settings is not None:
            row["account"] = _account_of(settings)
        # New offers codex only in a contour with a home of its own: without
        # one the executor has no daemon to start the thread in.
        codex = _codex_home_of(name)
        if codex is not None:
            row["codexHome"] = codex
        agy = _agy_home_of(name)
        if agy is not None:
            row["agyHome"] = agy
        out.append(row)
    return out


def dirs(name, only=None):
    """Returns the named directory of every config directory, each directory once."""
    if only:
        return [only]
    return [path for _, _, path in walked(name)]


def files(name, only=None):
    """Returns the named file in every contour the host lists, the personal one first.

    An account of a working contour keeps such a file of its own, and is not
    a contour of its own.
    """
    if only:
        return [only]
    return [os.path.join(d, name) for _, d in profiles()]
