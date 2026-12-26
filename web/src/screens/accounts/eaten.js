// Who ate a window of an account: what was spent on the account since the
// window began, shared out among the projects whose sessions run on it now or
// left it for another account, each session under its project, and the rest
// as one part at the end — the sessions closed since, the subagents and the
// runs no session names. The usage of an account is that of the hours each
// conversation ran on its home, so a session that went on on another account
// still shows what it spent here, with where it went. The card collects what
// is new as it opens, and on a press, and reads the shares again after.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { ago, plural } from "../../format.js";
import { isAgy, isCodex, shownName } from "../../agent.js";
import { Chips } from "../../ui/chips.js";
import { BY_PROJECT, BY_SESSION, inboundOf, useUsageBreakdown, useUsageScan } from "../../data/usage.js";
import { Blank, Row, SEG_COLORS, SEG_REST, ShareBar, pctText, troubleOf } from "../../desktop/usage/parts.js";
import { agentLabel, windowsOf } from "../../accounts.js";

const EATEN_AGENTS = new Set(["claude", "codex", "agy"]);

const SPANS = [
    { id: "5h", label: "5h window", sec: 5 * 3600 },
    { id: "7d", label: "7d window", sec: 7 * 86400 },
];

const OUTSIDE = "outside the map";

// windowStart is when a window of an account began: its reset less its
// length, or its length back from now where no reset ahead is known.
export function windowStart(data, sec, now = Date.now() / 1000) {
    const reset = data && data.resetsAt;
    return Math.floor(reset && reset > now ? reset - sec : now - sec);
}

function words(n, one, many) {
    return `${n} ${plural(n, one, many)}`;
}

// eaters turns the breakdowns of a window into its parts. A session is its
// conversations under one name in one project, the subagents' share taken
// out. One that runs on the account now, or went on on another account,
// stands under its project; one that runs nowhere is closed, and closed
// sessions, the subagents of every session, the conversations no session
// names, the projects past the colours of the strip and what the breakdown
// by conversation left out make up the last part. Every part is a share of
// what was spent on the account in the window, so the parts make the whole.
export function eaters(projectRows, sessionRows, live, accountId) {
    const total = projectRows.reduce((sum, r) => sum + inboundOf(r), 0);
    const sessions = new Map();
    let subagents = 0;
    let runs = 0;
    for (const r of sessionRows) {
        const inbound = inboundOf(r);
        const sub = Math.min(inbound, r.subInbound || 0);
        subagents += sub;
        if (!r.name) {
            runs += inbound - sub;
            continue;
        }
        const match = live.find((l) => l.sessionId === r.key);
        const name = match && (isCodex(match) || isAgy(match)) ? shownName(match) : r.name;
        const key = `${r.project || ""}\n${name}`;
        const at = sessions.get(key) || {
            key, name, project: r.project || "", label: r.project ? r.label : OUTSIDE,
            inbound: 0, movedTo: "", movedAt: 0,
        };
        at.inbound += inbound - sub;
        if (r.movedTo && (r.movedAt || 0) >= at.movedAt) {
            at.movedTo = r.movedTo;
            at.movedAt = r.movedAt || 0;
        }
        sessions.set(key, at);
    }

    const groups = new Map();
    const closed = [];
    for (const s of sessions.values()) {
        if (s.inbound <= 0) continue;
        const here = live.some((l) => shownName(l) === s.name && l.accountId === accountId);
        if (!here && !s.movedTo) {
            closed.push(s);
            continue;
        }
        s.note = here ? "on this account"
            : `moved to ${s.movedTo}${s.movedAt ? ` · ${ago(new Date(s.movedAt * 1000).toISOString())}` : ""}`;
        const g = groups.get(s.project) || { key: s.project || "@outside", name: s.label, inbound: 0, sessions: [] };
        g.inbound += s.inbound;
        g.sessions.push(s);
        groups.set(s.project, g);
    }
    const ordered = [...groups.values()].sort((a, b) => b.inbound - a.inbound);
    for (const g of ordered) g.sessions.sort((a, b) => b.inbound - a.inbound);
    const shown = ordered.slice(0, SEG_COLORS.length).map((g, i) => ({ ...g, color: SEG_COLORS[i] }));
    const folded = ordered.slice(SEG_COLORS.length);

    const rest = [];
    const closedInbound = closed.reduce((sum, s) => sum + s.inbound, 0);
    if (closedInbound > 0) {
        rest.push({ key: "@closed", name: words(closed.length, "closed session", "closed sessions"), inbound: closedInbound });
    }
    if (subagents + runs > 0) {
        const name = subagents > 0 && runs > 0 ? "subagents and runs" : subagents > 0 ? "subagents" : "runs";
        rest.push({ key: "@sub", name, inbound: subagents + runs });
    }
    const foldedInbound = folded.reduce((sum, g) => sum + g.inbound, 0);
    if (foldedInbound > 0) {
        rest.push({ key: "@more", name: words(folded.length, "more project", "more projects"), inbound: foldedInbound });
    }
    const counted = shown.reduce((sum, g) => sum + g.inbound, 0) + rest.reduce((sum, r) => sum + r.inbound, 0);
    if (total - counted > 0) rest.push({ key: "@left", name: "other conversations", inbound: total - counted });
    const other = rest.length > 0
        ? { key: "@other", name: "other", color: SEG_REST, inbound: rest.reduce((sum, r) => sum + r.inbound, 0), sessions: rest }
        : null;
    return { total, groups: other ? [...shown, other] : shown };
}

// WhoAte is the part of the card of an account that says who ate its
// windows, a tab a window. Usage is collected for claude, codex and agy
// accounts; any other agent says so in its place.
export function WhoAte({ account, sessions }) {
    if (!EATEN_AGENTS.has(account.agent)) {
        return html`
            <div class="aceaten">
                <div class="aceatenhead"><span>who ate it</span></div>
                <p class="acnone">The panel does not collect usage for ${agentLabel(account.agent)} sessions, so it cannot say who ate the windows of a ${agentLabel(account.agent)} account.</p>
            </div>
        `;
    }
    return html`<${Eaten} account=${account} sessions=${sessions} />`;
}

// Eaten asks for the shares once the state of the collection is known, and
// again whenever a round brought something new; as it opens it starts a
// round of what is new where the usage was collected before — the first
// round of all is Usage's, which names its price.
function Eaten({ account, sessions }) {
    const scan = useUsageScan({ estimate: false });
    const known = scan.kind !== "loading";
    const state = scan.kind === "ready" ? scan.scan : {};
    const asked = useRef(false);
    useEffect(() => {
        if (!known || asked.current) return;
        asked.current = true;
        if (scan.collected && !scan.running) scan.start().catch(() => {});
    }, [known]);

    return html`
        <div class="aceaten">
            ${known
                ? html`<${Shares} account=${account} sessions=${sessions} round=${state.scannedAt || 0} />`
                : html`<div class="aceatenhead"><span>who ate it</span></div><${Blank}>Loading…<//>`}
            <div class="aceatenfoot">
                <p class="acpace">${state.scannedAt
                    ? `Shares of the tokens spent on the account since the window began, as collected ${ago(new Date(state.scannedAt * 1000).toISOString())}.`
                    : "The usage has not been collected yet: Usage collects it."}</p>
                ${scan.collected && html`
                    <button class="btn acollect" type="button" disabled=${scan.running || scan.starting}
                            onClick=${() => scan.start().catch(() => {})}>${scan.running ? "Collecting…" : "Collect"}</button>
                `}
            </div>
        </div>
    `;
}

function Shares({ account, sessions, round }) {
    // The card opens on the first window the account has: on one it has not,
    // it would say nothing was spent while the other window holds the spend.
    const [span, setSpan] = useState(() => {
        const has = windowsOf(account.limits).map((w) => w.span);
        return (SPANS.find((s) => has.includes(s.id)) || SPANS[0]).id;
    });
    const tab = SPANS.find((s) => s.id === span);
    const win = windowsOf(account.limits).find((w) => w.span === span);
    const reset = win && win.data ? win.data.resetsAt : 0;
    const from = useMemo(() => windowStart(win && win.data, tab.sec), [span, reset]);
    const filter = { account: account.id, from };
    const projects = useUsageBreakdown(filter, BY_PROJECT, 0, round);
    const rows = useUsageBreakdown(filter, BY_SESSION, 200, round);
    const ready = projects.kind === "ready" && rows.kind === "ready";
    const got = ready ? eaters(projects.data.rows || [], rows.data.rows || [], sessions, account.id) : null;
    const share = (inbound) => (got.total ? (inbound / got.total) * 100 : 0);

    return html`
        <div class="aceatenhead">
            <span>who ate it</span>
            <${Chips} items=${SPANS} current=${span} onSelect=${setSpan} />
        </div>
        ${troubleOf(projects.kind !== "ready" ? projects : rows) || (got.total === 0
            ? html`<${Blank}>Nothing was spent on this account in this window yet.<//>`
            : html`
                <${ShareBar} parts=${got.groups.map((g) => ({ key: g.key, color: g.color, value: g.inbound }))} total=${got.total} />
                <div class="aceatenlist">
                    ${got.groups.map((g) => html`
                        <div class="aceatenproj" key=${g.key}>
                            <${Row} name=${g.name} value=${pctText(g.inbound, got.total)} share=${share(g.inbound)} color=${g.color} />
                            <div class="aceatensess">
                                ${g.sessions.map((s) => html`
                                    <${Row} key=${s.key} name=${s.name} sub=${s.note} value=${pctText(s.inbound, got.total)} />
                                `)}
                            </div>
                        </div>
                    `)}
                </div>
            `)}
    `;
}
