// The sessions one session started, and the sessions out of the panel's
// reach. A session another had the panel open stands under that one, a step
// in, wherever its project is; one whose parent closed stands under what is
// left of the parent. A claude started by a run inside another session's work
// stands under that session, folded, rather than as a session of its own; one
// typed into a terminal by hand, or into a tmux on a socket of its own, stands
// on its own with an honest mark. None of these can be written to, moved or
// shown in a window. A claude typed into a terminal of the panel is not among
// them: the panel reaches the tmux of its terminals.

import { isAgy, isCodex } from "../../agent.js";

// placeOf names where a live session lives, for its mark. A codex thread
// lives on the app-server daemon of its codex home, not on the panel's
// stream, or on its own, out of the panel's reach; one with codex open on it
// in tmux is marked tmux, since that terminal is where the person goes on
// with it and where it is restarted. A Gemini session held on ACP lives on the
// stream, or outside when started on its own. Who runs it is said by the line
// of its model.
export function placeOf(s) {
    if (s.transport === "bg") return "background";
    if (isCodex(s)) return s.outside ? "outside" : s.transport === "tmux" ? "tmux" : "daemon";
    if (isAgy(s)) return s.outside ? "outside" : s.transport === "tmux" ? "tmux" : "stream";
    if (s.transport === "stream") return "stream";
    if (s.outside) return "outside";
    return "tmux";
}

// itemKey identifies a live or closed row inside layout trees without name
// collisions across archived runs that share a session name.
export function itemKey(s) {
    if (!s) return "";
    return s.closed ? `closed:${s.sessionId || s.session}` : s.session;
}

// kinOf splits sessions (live and closed) into those standing on their own
// and, under each of them, the sessions it started: the runs started inside
// its work and the sessions it had the panel open. kids keeps the immediate
// links keyed by itemKey(parent); one whose parent is not in the list stands
// on its own. rootOf is the eldest ancestor in the list, or the item itself.
// A chain that loops leaves each affected item on its own.
export function kinOf(list) {
    const byName = new Map();
    const byId = new Map();
    for (const s of list || []) {
        if (s.session && (!byName.has(s.session) || !s.closed)) byName.set(s.session, s);
        if (s.sessionId && (!byId.has(s.sessionId) || !s.closed)) byId.set(s.sessionId, s);
    }
    const parentOf = (s) => {
        if (!s || !s.parent) return null;
        const bySessionId = s.parent.sessionId ? byId.get(s.parent.sessionId) : null;
        if (bySessionId && bySessionId !== s) return bySessionId;
        const bySessionName = s.parent.session ? byName.get(s.parent.session) : null;
        if (bySessionName && bySessionName !== s) return bySessionName;
        return null;
    };
    const rootOf = (s) => {
        let at = s;
        const seen = new Set();
        for (;;) {
            const next = parentOf(at);
            if (!next) return at;
            const key = itemKey(at);
            if (seen.has(key)) return s;
            seen.add(key);
            at = next;
        }
    };
    const own = [];
    const kids = new Map();
    for (const s of list || []) {
        const parent = parentOf(s);
        if (rootOf(s) === s || !parent) {
            own.push(s);
            continue;
        }
        const pk = itemKey(parent);
        if (!kids.has(pk)) kids.set(pk, []);
        kids.get(pk).push(s);
    }
    return { own, kids, rootOf };
}

// openedBy is the name of the session that had the panel open this one; empty
// for a session a person opened, and for a run, whose parent is the session
// it runs inside the work of. The link is by name: a restart starts another
// conversation under the same name, and the child stays under it.
export function openedBy(s) {
    return s && !s.outside && s.parent && s.parent.session ? s.parent.session : "";
}

// branchesOf splits what a session started into the sessions it had the panel
// open, in the order they were opened, and the runs started inside its work.
export function branchesOf(kids) {
    const at = (s) => Date.parse(s.startedAt || s.lastAt || "") || 0;
    const opened = (kids || []).filter((s) => openedBy(s)).sort((a, b) => at(a) - at(b));
    const runs = (kids || []).filter((s) => !openedBy(s));
    return { opened, runs };
}

// openedLabel says what became of the sessions a session had the panel open,
// for the fold under it: the live ones are opened, the closed ones closed. A
// closed child counted as opened reads as one still at work.
export function openedLabel(kids) {
    const closed = (kids || []).filter((s) => s.closed).length;
    const opened = (kids || []).length - closed;
    if (closed === 0) return `${opened} opened`;
    if (opened === 0) return `${closed} closed`;
    return `${opened} opened · ${closed} closed`;
}

// layoutOf lays the live and closed sessions of a list out as the rows a screen draws, in
// order, as entries of four kinds:
//   row  — a live or closed session: on its own, or a step in under the session that
//          opened it (branch "mid" or "last"), or on its own saying which
//          session opened it when that one stands elsewhere (from);
//   fold — the sessions a session had the panel open, under it: open unless
//          the person folded it, and then its sessions follow as rows;
//   runs — the runs started inside a session's work, under it;
//   stub — a parent that closed, over the live sessions it opened: they keep
//          standing together, under what is left of it.
// live is every live session the screen knows of, the other contours among
// them: a parent there is alive and elsewhere, one nowhere has closed. Without
// it a parent out of the list is only named. folded holds the parents whose
// fold the person closed. Every parent keeps its own fold; only the visual
// depth stops growing after level four. A second-level
// child with nothing under it stands before the sisters whose subtrees follow
// them, so a long branch does not push it down the screen; each kind keeps
// the order of opening. A trail keeps the branch of a second-level parent
// running past its subtree to its sister.
export function layoutOf(list, live = null, folded = new Set()) {
    const { own, kids } = kinOf(list);
    const here = new Set((list || []).map((s) => s.session));
    const alive = live ? new Set(live.map((s) => s.session)) : null;
    const out = [];
    const descendants = (s) => {
        const found = [];
        const seen = new Set([itemKey(s)]);
        const visit = (parent) => {
            for (const child of kids.get(itemKey(parent)) || []) {
                const ck = itemKey(child);
                if (seen.has(ck)) continue;
                seen.add(ck);
                found.push(child);
                visit(child);
            }
        };
        visit(s);
        return found;
    };
    const bareFirst = (sisters) => [...sisters.filter((k) => !kids.has(itemKey(k))),
        ...sisters.filter((k) => kids.has(itemKey(k)))];
    const under = (s, depth, trail = false) => {
        const family = (kids.get(itemKey(s)) || [])
            .flatMap((k) => k.outside ? [k, ...descendants(k)] : [k]);
        const { opened: byTime, runs } = branchesOf(family);
        const opened = depth < 2 ? bareFirst(byTime) : byTime;
        if (opened.length > 0) {
            const pk = itemKey(s);
            const open = !folded.has(pk);
            const hidden = opened.flatMap((k) => [k, ...descendants(k)]);
            out.push({ kind: "fold", parent: s, kids: opened, hidden, open, depth: Math.min(depth, 3), trail });
            if (open) opened.forEach((k, i) => {
                const branch = i === opened.length - 1 ? "last" : "mid";
                const next = Math.min(depth + 1, 4);
                out.push({ kind: "row", s: k, branch, depth: next, trail });
                under(k, next, branch === "mid");
            });
        }
        if (runs.length > 0) out.push({ kind: "runs", parent: s, kids: runs, depth: Math.min(depth, 3), trail });
    };
    const placed = new Set();
    for (const s of own) {
        if (placed.has(itemKey(s))) continue;
        const parent = openedBy(s);
        const away = parent && !here.has(parent);
        if (away && alive && !alive.has(parent)) {
            const orphans = bareFirst(branchesOf(own.filter((o) => openedBy(o) === parent)).opened);
            if (orphans.some((o) => !o.closed)) {
                out.push({ kind: "stub", parent, depth: 1 });
                orphans.forEach((o, i) => {
                    placed.add(itemKey(o));
                    const branch = i === orphans.length - 1 ? "last" : "mid";
                    out.push({ kind: "row", s: o, branch, depth: 2 });
                    under(o, 2, branch === "mid");
                });
                continue;
            }
        }
        placed.add(itemKey(s));
        out.push({ kind: "row", s, from: away ? parent : "", depth: 1 });
        under(s, 1);
    }
    return out;
}

// kinLabel says how many runs a session started, for the fold under it.
export function kinLabel(count) {
    return `${count} ${count === 1 ? "run" : "runs"} started by it`;
}

// outsideNote says why the panel only reads a session out of its reach.
export function outsideNote(s) {
    const only = "the panel reads this conversation and cannot write to it";
    if (isCodex(s)) return `a codex running on its own, with no daemon the panel is a client of — ${only}`;
    if (s.parent && s.parent.session) return `started by ${s.parent.session}, inside its work — ${only}`;
    if (isAgy(s)) return `a Gemini session running on its own, without a panel holder — ${only}`;
    if (s.tmuxServer) return `started in a tmux of its own (tmux ${s.tmuxServer}), which the panel does not reach — ${only}`;
    return `started outside the panel, in a terminal of its own — ${only}`;
}
