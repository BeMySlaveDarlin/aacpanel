// Who ate a window of an account: what was spent on the account since the
// window began, shared out by project and by session. The usage of an account
// is that of the hours each conversation ran on its home, so a session that
// went on on another account still shows what it spent here, with where it
// went. The numbers are those of the last collection of the usage, said
// under them, since it runs when asked for.
import { useMemo, useState } from "preact/hooks";

import { html } from "../../html.js";
import { ago } from "../../format.js";
import { Chips } from "../../ui/chips.js";
import { BY_PROJECT, BY_SESSION, inboundOf, scanState, useUsage, useUsageBreakdown } from "../../data/usage.js";
import { Blank, Legend, Row, SEG_COLORS, SEG_REST, ShareBar, pctText, troubleOf } from "../../desktop/usage/parts.js";
import { windowsOf } from "../../accounts.js";

const SPANS = [
    { id: "5h", label: "5h window", sec: 5 * 3600 },
    { id: "7d", label: "7d window", sec: 7 * 86400 },
];

const PROJECT_PARTS = SEG_COLORS.length;

const SESSION_ROWS = 6;

const OUTSIDE = "outside the map";

// windowStart is when a window of an account began: its reset less its
// length, or its length back from now where no reset ahead is known.
export function windowStart(data, sec, now = Date.now() / 1000) {
    const reset = data && data.resetsAt;
    return Math.floor(reset && reset > now ? reset - sec : now - sec);
}

// eaters turns the breakdowns of a window into the parts of the strip, one a
// project and the rest as one, and the sessions, the conversations of one
// session in one project summed, the largest first.
export function eaters(projectRows, sessionRows, live, accountId) {
    const total = projectRows.reduce((sum, r) => sum + inboundOf(r), 0);
    const named = projectRows.filter((r) => inboundOf(r) > 0)
        .sort((a, b) => inboundOf(b) - inboundOf(a));
    const top = named.slice(0, PROJECT_PARTS);
    const rest = named.slice(PROJECT_PARTS).reduce((sum, r) => sum + inboundOf(r), 0);
    const parts = top.map((r, i) => ({
        key: r.outside ? "@outside" : r.key,
        color: SEG_COLORS[i],
        value: inboundOf(r),
        label: r.outside ? OUTSIDE : r.label,
        note: pctText(inboundOf(r), total),
    }));
    if (rest > 0) parts.push({ key: "@rest", color: SEG_REST, value: rest, label: "other", note: pctText(rest, total) });

    const sessions = new Map();
    for (const r of sessionRows) {
        const name = r.name || r.label;
        const key = `${r.project || ""}\n${name}`;
        const at = sessions.get(key) || { key, name, project: r.project ? r.label : OUTSIDE, inbound: 0, movedTo: "", movedAt: 0 };
        at.inbound += inboundOf(r);
        if (r.movedTo && (r.movedAt || 0) >= at.movedAt) {
            at.movedTo = r.movedTo;
            at.movedAt = r.movedAt || 0;
        }
        sessions.set(key, at);
    }
    const list = [...sessions.values()].filter((s) => s.inbound > 0).sort((a, b) => b.inbound - a.inbound);
    for (const s of list) {
        const here = live.some((l) => l.session === s.name && l.accountId === accountId);
        s.note = s.movedTo && !here
            ? `${s.project} · moved to ${s.movedTo}${s.movedAt ? ` · ${ago(new Date(s.movedAt * 1000).toISOString())}` : ""}`
            : here ? `${s.project} · on this account` : s.project;
    }
    return { total, parts, sessions: list };
}

// WhoAte is the part of the card of an account that says who ate its
// windows, a tab a window. The usage of codex's sessions is not collected,
// and the card of a codex account says so in its place.
export function WhoAte({ account, sessions }) {
    if (account.agent !== "claude") {
        return html`
            <div class="aceaten">
                <div class="aceatenhead"><span>who ate it</span></div>
                <p class="acnone">The panel collects the usage of claude's sessions alone, so it cannot say who ate the windows of a codex account.</p>
            </div>
        `;
    }
    return html`<${Eaten} account=${account} sessions=${sessions} />`;
}

function Eaten({ account, sessions }) {
    const [span, setSpan] = useState(SPANS[0].id);
    const tab = SPANS.find((s) => s.id === span);
    const win = windowsOf(account.limits).find((w) => w.span === span);
    const reset = win && win.data ? win.data.resetsAt : 0;
    const from = useMemo(() => windowStart(win && win.data, tab.sec), [span, reset]);
    const filter = { account: account.id, from };
    const collected = useUsage(() => scanState({ estimate: false }), [account.id]);
    const projects = useUsageBreakdown(filter, BY_PROJECT, 0, 0);
    const rows = useUsageBreakdown(filter, BY_SESSION, 200, 0);

    const ready = projects.kind === "ready" && rows.kind === "ready";
    const got = ready ? eaters(projects.data.rows || [], rows.data.rows || [], sessions, account.id) : null;
    const shown = got ? got.sessions.slice(0, SESSION_ROWS) : [];
    const more = got ? got.sessions.slice(SESSION_ROWS) : [];
    const moreInbound = more.reduce((sum, s) => sum + s.inbound, 0);
    const scannedAt = collected.kind === "ready" ? collected.data.scannedAt : 0;
    return html`
        <div class="aceaten">
            <div class="aceatenhead">
                <span>who ate it</span>
                <${Chips} items=${SPANS} current=${span} onSelect=${setSpan} />
            </div>
            ${troubleOf(projects.kind !== "ready" ? projects : rows) || (got.total === 0
                ? html`<${Blank}>Nothing was spent on this account in this window yet.<//>`
                : html`
                    <${ShareBar} parts=${got.parts} total=${got.total} />
                    <${Legend} parts=${got.parts} />
                    <div class="aceatenlist">
                        ${shown.map((s) => html`
                            <${Row} key=${s.key} name=${s.name} sub=${s.note} value=${pctText(s.inbound, got.total)}
                                share=${(s.inbound / got.total) * 100} />
                        `)}
                        ${more.length > 0 && html`
                            <${Row} name=${`${more.length} more ${more.length === 1 ? "session" : "sessions"}`}
                                value=${pctText(moreInbound, got.total)} share=${(moreInbound / got.total) * 100} tone="dim" />
                        `}
                    </div>
                `)}
            <p class="acpace aceatenfoot">${scannedAt
                ? `Shares of the tokens spent on the account since the window began, as collected ${ago(new Date(scannedAt * 1000).toISOString())}.`
                : "The usage has not been collected yet: Usage collects it."}</p>
        </div>
    `;
}
