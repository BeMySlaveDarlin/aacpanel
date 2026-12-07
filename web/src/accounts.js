// The accounts of the working contours: whether the host's root holds them,
// and what the screens say of one — its windows and where they are headed,
// its sessions, where the map binds it; beside them the personal contour's
// own subscriptions.
import { useEffect, useState } from "preact/hooks";

import { agentKey } from "./agent.js";
import { contourOf } from "./contour.js";
import { plural } from "./format.js";

// The agents an account signs in, in the order the screens list them.
export const ACCOUNT_AGENTS = [
    { id: "claude", label: "Claude" },
    { id: "codex", label: "Codex" },
    { id: "agy", label: "Gemini" },
];

// hostSignIn tells an agent that signs in once on the host rather than in the
// home of each account: agy keeps its sign-in in the Secret Service of the
// desktop, and every account of agy runs on that one.
export function hostSignIn(agent) {
    return agent === "agy";
}

export function agentLabel(agent) {
    return (ACCOUNT_AGENTS.find((a) => a.id === agent) || { label: agent }).label;
}

// accountsOn tells whether the root of the panel on the host is laid out for
// accounts: on any other layout no screen offers them.
export function accountsOn(snapshot) {
    return Boolean(snapshot && snapshot.host && snapshot.host.layout === 1);
}

// The pages of the map are opened from four places, none of which holds the
// snapshot: the layout the last snapshot said is kept here, as the registry
// keeps the map, and a page reads it through useAccountsOn.
let layoutOn = false;
const watchers = new Set();

export function setLayout(snapshot) {
    const on = accountsOn(snapshot);
    if (on === layoutOn) return;
    layoutOn = on;
    for (const watch of watchers) watch(on);
}

export function useAccountsOn() {
    const [on, setOn] = useState(layoutOn);
    useEffect(() => {
        watchers.add(setOn);
        setOn(layoutOn);
        return () => watchers.delete(setOn);
    }, []);
    return on;
}

// accountRows lists every account of the map with its contour: by agent, then
// in the order of the contours, then in each contour's own order of them.
export function accountRows(profiles) {
    const rows = [];
    (profiles || []).forEach((contour, at) => {
        for (const account of contour.accounts || []) rows.push({ account, contour, at });
    });
    const agent = (row) => {
        const i = ACCOUNT_AGENTS.findIndex((a) => a.id === row.account.agent);
        return i < 0 ? ACCOUNT_AGENTS.length : i;
    };
    return rows.sort((a, b) => agent(a) - agent(b) || a.at - b.at
        || a.account.sort - b.account.sort || a.account.id - b.account.id);
}

// OWN_LIMITS is where the personal contour's row of limits keeps the windows
// of each agent: claude's on the row itself, codex's and agy's in a block of
// it — agy's named after its models and read with the host's one sign-in.
const OWN_LIMITS = { claude: (c) => c, codex: (c) => c.codex, agy: (c) => c.gemini };

// ownRows are the subscriptions of the personal contour — the one the
// snapshot's map marks default — an agent each, where the snapshot has
// windows of it, with the live sessions of the agent on the contour's own
// homes. The personal contour holds no accounts: its claude and codex sign in
// in their own homes and agy on the host, so nothing of a row is the map's.
export function ownRows(snapshot) {
    const entry = ((snapshot && snapshot.profileMap) || []).find((p) => p.default);
    const c = entry ? contourOf(snapshot.limits, entry.profile, entry.id) : null;
    if (!c) return [];
    const sessions = snapshot.sessions || [];
    return ACCOUNT_AGENTS.map(({ id: agent }) => ({
        agent,
        name: entry.profile,
        limits: OWN_LIMITS[agent](c) || null,
        live: sessions.filter((s) => s.contour === entry.id && !s.accountId && agentKey(s) === agent),
    })).filter((row) => windowsOf(row.limits).length > 0);
}

// peersOf are the accounts of the same agent in the same contour, in their
// order: the place of an account is among them.
export function peersOf(contour, account) {
    return (contour.accounts || []).filter((a) => a.agent === account.agent)
        .sort((a, b) => a.sort - b.sort || a.id - b.id);
}

// windowsOf are the windows of an account's own row of limits that the
// collector named: the five hours and the week, claude's and codex's alike.
export function windowsOf(limits) {
    if (!limits) return [];
    return [
        { span: "5h", name: "5 hours", data: limits.fiveHour },
        { span: "7d", name: "7 days", data: limits.sevenDay },
    ].filter((w) => w.data && typeof w.data.pct === "number");
}

// toneOf is where a window is headed at its recent pace, as the collector
// forecast it: "out" before its reset, "tight" nearly full at it, "fine"
// otherwise, and "" where it has no pace yet.
export function toneOf(data) {
    const tone = data && data.forecast && data.forecast.tone;
    return tone === "out" || tone === "tight" || tone === "fine" ? tone : "";
}

const WORST = ["out", "tight", "fine"];

// accountTone is the tone of an account's worst window, "" where no window
// has a forecast.
export function accountTone(limits) {
    const tones = windowsOf(limits).map((w) => toneOf(w.data)).filter(Boolean);
    return WORST.find((t) => tones.includes(t)) || "";
}

// soonestWindow is the window of an account that runs out first: of those
// forecast to run out before their reset the one that does it soonest, else
// the one that gets furthest by its reset at its pace; null where the account
// has no window. The column of an account and its chip show this one.
export function soonestWindow(limits) {
    const wins = windowsOf(limits);
    const outAt = (data) => (data.pct >= 100 ? 0 : data.forecast.runsOutAt || data.resetsAt || Infinity);
    const outs = wins.filter((w) => toneOf(w.data) === "out").sort((a, b) => outAt(a.data) - outAt(b.data));
    if (outs.length > 0) return outs[0];
    let best = null;
    for (const w of wins) {
        if (!best || ghostOf(w.data) > ghostOf(best.data)
            || (ghostOf(w.data) === ghostOf(best.data) && w.data.pct > best.data.pct)) best = w;
    }
    return best;
}

// contourAccounts are the accounts of a contour of the snapshot's map, by
// agent and in their place, each with the row of the limits the snapshot
// carries for its home, null where none was read.
export function contourAccounts(entry, limits) {
    const rows = (limits && limits.accounts) || [];
    const agent = (a) => {
        const i = ACCOUNT_AGENTS.findIndex((it) => it.id === a.agent);
        return i < 0 ? ACCOUNT_AGENTS.length : i;
    };
    return [...((entry && entry.accounts) || [])]
        .sort((a, b) => agent(a) - agent(b) || a.sort - b.sort || a.id - b.id)
        .map((account) => ({ account, limits: rows.find((r) => r.accountId === account.id) || null }));
}

// usageAccounts are the accounts Usage can be narrowed to: claude's and
// codex's, whose transcripts and rollouts the usage is read from, ordered by
// agent then contour and sort order. Each is named by its name, qualified by
// its contour and/or agent when another account shares that name. None on a
// root not laid out for accounts.
const USAGE_AGENTS = ["claude", "codex"];

export function usageAccounts(snapshot) {
    if (!accountsOn(snapshot)) return [];
    const all = [];
    for (const agent of USAGE_AGENTS) {
        for (const entry of (snapshot && snapshot.profileMap) || []) {
            const own = (entry.accounts || []).filter((a) => a.agent === agent)
                .sort((a, b) => a.sort - b.sort || a.id - b.id);
            for (const a of own) all.push({ id: a.id, agent, name: a.name, contour: entry.profile });
        }
    }
    return all.map((a) => {
        const peers = all.filter((b) => b !== a && b.name === a.name);
        let label = a.name;
        if (peers.length > 0) {
            const otherContour = peers.some((b) => b.contour !== a.contour);
            const otherAgent = peers.some((b) => b.agent !== a.agent);
            if (otherContour && otherAgent) label = `${a.contour} · ${agentLabel(a.agent)} · ${a.name}`;
            else if (otherContour) label = `${a.contour} · ${a.name}`;
            else label = `${agentLabel(a.agent)} · ${a.name}`;
        }
        return { id: a.id, agent: a.agent, label };
    });
}

// sessionAccount is the account of the snapshot's map a session runs on, with
// its row of the limits, null for a session on no account's home.
export function sessionAccount(s, profiles, limits) {
    if (!s || !s.accountId) return null;
    for (const entry of profiles || []) {
        const account = (entry.accounts || []).find((a) => a.id === s.accountId);
        if (account) {
            const rows = (limits && limits.accounts) || [];
            return { account, limits: rows.find((r) => r.accountId === account.id) || null };
        }
    }
    return null;
}

// markOf is the short name of an account where its agent has several in the
// contour, narrow enough for the label of a column: two characters of the
// first word of its name, then each further word by its number or its first
// letter — "ev1" for evirma-1, "evl" for evirma-lab — or its last three
// characters where that would not tell it from another of peers.
export function markOf(account, peers) {
    const short = (name) => name.split(/[^\p{L}\p{N}]+/u).filter(Boolean)
        .map((word, i) => (i === 0 ? [...word].slice(0, 2).join("") : /^\p{N}+$/u.test(word) ? word : [...word][0]))
        .join("");
    const mark = short(account.name);
    const twin = peers.some((p) => p.id !== account.id && short(p.name) === mark);
    return twin || !mark ? [...account.name].slice(-3).join("") : mark;
}

// inTime says how long until a moment, in the two largest units that matter:
// "in 2 d 3 h", "in 3 h 10 min", "in 20 min".
function inTime(at) {
    const sec = at - Date.now() / 1000;
    if (sec <= 0) return "now";
    const min = Math.round(sec / 60);
    if (min < 60) return `in ${Math.max(1, min)} min`;
    const hours = Math.floor(min / 60);
    if (hours < 24) return `in ${hours} h${min % 60 ? ` ${min % 60} min` : ""}`;
    const days = Math.floor(hours / 24);
    return `in ${days} d${hours % 24 ? ` ${hours % 24} h` : ""}`;
}

// forecastWords says where a window is headed, null where it has no forecast.
export function forecastWords(data) {
    const tone = toneOf(data);
    const f = tone ? data.forecast : null;
    if (tone === "out") {
        if (data.pct >= 100) return { tone, text: "used up" };
        if (f.runsOutAt) return { tone, text: `runs out ${inTime(f.runsOutAt).replace(/^in /, "in ~")}` };
        return { tone, text: "runs out before reset" };
    }
    if (tone === "tight") return { tone, text: `tight: ~${Math.round(f.pct)}% at reset` };
    if (tone === "fine") return { tone, text: "lasts until reset" };
    return null;
}

// resetWords says when a window starts over, "" where the collector did not
// learn it.
export function resetWords(data) {
    return data && data.resetsAt ? `resets ${inTime(data.resetsAt)}` : "";
}

// ghostOf is how far along its window an account gets by the reset at its
// pace: the bar draws it past what is used.
export function ghostOf(data) {
    const f = data && data.forecast;
    const fore = f && typeof f.pct === "number" ? f.pct : data.pct;
    return Math.max(data.pct, Math.min(100, fore));
}

// sessionsOf are the live sessions on the account's home, as the service
// names the account of each.
export function sessionsOf(account, sessions) {
    return (sessions || []).filter((s) => s.accountId === account.id);
}

// boundAt lists where the map binds the account: its contour, its groups,
// its projects.
export function boundAt(contour, account) {
    const out = [];
    const bound = (owner) => owner && owner.bindings && owner.bindings[account.agent] === account.id;
    if (bound(contour)) out.push({ level: "contour", name: contour.name });
    for (const group of contour.groups || []) {
        if (bound(group)) out.push({ level: "group", name: group.name });
        for (const project of group.projects || []) {
            if (bound(project)) out.push({ level: "project", name: project.name });
        }
    }
    return out;
}

// inherited is the binding an entry of the map takes from above it for an
// agent: the group's for a project, else the contour's; null where nothing
// above binds one.
export function inherited(level, agent, contour, group) {
    const of = (owner) => (owner && owner.bindings && owner.bindings[agent]) || 0;
    if (level === "project" && of(group)) return { from: "group", name: group.name, id: of(group) };
    if (level !== "contour" && of(contour)) return { from: "contour", name: contour.name, id: of(contour) };
    return null;
}

// TOKEN_WARN_DAYS is how many days before its term the token of an account
// turns amber on the screens: the days of the rule account.token,
// whose alert and push say the same at the same time.
export const TOKEN_WARN_DAYS = 14;

// tokenTerm says until when the token of an account is good and in what tone:
// amber in its last days, red past its term; nothing where there is no token.
export function tokenTerm(token, now = Date.now()) {
    if (!token) return null;
    const date = new Date(token.until * 1000).toLocaleDateString();
    const days = (token.until * 1000 - now) / 86400000;
    if (days <= 0) return { tone: "crit", text: `ran out on ${date}: put a new one` };
    const left = Math.ceil(days);
    return { tone: days <= TOKEN_WARN_DAYS ? "warn" : "", text: `until ${date} · ${left} ${plural(left, "day", "days")} left` };
}

// tokenSigned words the sign-in of an account on its token, by the token
// alone as the last probe of its limits tried it: the e-mail its home holds
// is the home's sign-in, not the owner of the token.
export function tokenSigned(account) {
    if (!account.token) return "no token on the host: its sessions do not start";
    if (account.signedIn === true) return "signed in on its token";
    if (account.signedIn === false) {
        const why = account.tokenProbe && account.tokenProbe.error;
        return why ? `claude refused the token: ${why}` : "claude refused the token";
    }
    return "on its token, not tried yet";
}

// NO_BRIDGE is why a session on a token has no Remote Control: claude.ai
// opens its bridge to a sign-in of its own, which a token is not.
export const NO_BRIDGE = "an account on a token has no bridge to claude.ai";

// bridgeless says why the claude sessions of an entry of the map have no
// bridge to claude.ai — no Remote Control, no connectors — and is empty where
// they have one. A session on an account runs on what the account runs on, its
// token or the sign-in of its home; an entry no claude account is bound to
// runs on its contour's route, which the wrapper of the host signs in by a
// token or not. The account bound nearest wins, as it does at a start: the
// question is one, and it is asked here alone. accounts says the host is laid
// out for accounts: on any other layout no binding starts a session.
export function bridgeless(accounts, contour, group, project) {
    const of = (owner) => (accounts && owner && owner.bindings && owner.bindings.claude) || 0;
    const id = of(project) || of(group) || of(contour);
    const account = id ? (contour.accounts || []).find((a) => a.id === id) : null;
    const auth = account ? account.auth : contour.auth;
    return auth === "token" ? NO_BRIDGE : "";
}

// liveBridgeless is bridgeless for a session that runs: the account it runs on
// where it runs on one, its contour's route where not.
export function liveBridgeless(live, snapshot) {
    const on = sessionAccount(live, snapshot && snapshot.profileMap);
    if (on) return on.account.auth === "token" ? NO_BRIDGE : "";
    const contour = ((snapshot && snapshot.profiles) || []).find((p) => p.name === live.profile);
    return contour && contour.auth === "token" ? NO_BRIDGE : "";
}

const NAME_MAX = 255;
const POOL_MAX = 200;

// nameProblem is why the host would refuse a name for the home of an account,
// by the rule of the host's own: one entry of a directory, never hidden.
export function nameProblem(name) {
    if (name === "") return "the account needs a name: it is the name of its home on the host";
    if (new TextEncoder().encode(name).length > NAME_MAX) return `the name is longer than the ${NAME_MAX} bytes a directory takes`;
    if (name.startsWith(".") || name.includes("..")) return "the name starts with a dot or holds two: a hidden entry or a way up, not a directory";
    if (name.trim() !== name) return "the name starts or ends with a space";
    const bad = [...name].find((ch) => !/[\p{L}\p{M}\p{Nd} \-_.]/u.test(ch));
    if (bad) return `the name holds "${bad}": a home takes letters, digits, spaces, dashes, underscores and dots`;
    return "";
}

export function poolProblem(pool) {
    return [...pool.trim()].length > POOL_MAX ? `the pool is longer than ${POOL_MAX} characters` : "";
}
