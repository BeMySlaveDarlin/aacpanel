// The alerts screen: what broke, what degraded, and the way to what of it
// reaches this device.
import { useState } from "preact/hooks";

import { html } from "../html.js";
import { BackHead } from "../ui/back.js";
import { ago, bytes, pct } from "../format.js";
import { Icon } from "../ui/icons.js";
import { Trouble } from "../ui/trouble.js";
import { SEVERITY } from "../alerts.js";
import { BASIS, METRIC, sinceText, subjectText, useDegradations } from "../degradations.js";
import { usePush } from "../push.js";
import { Notifications } from "./notifications.js";
import { useAction } from "../actions/gate.js";
import { actionName } from "../actions/registry.js";

export function Alerts({ alerts, onAction, onBack }) {
    const [tuning, setTuning] = useState(false);
    if (tuning) return html`<${Notifications} onBack=${() => setTuning(false)} />`;

    return html`
        <${BackHead} onBack=${onBack} label="to the settings">
            <h2>Alerts</h2>
            <span class="where">what broke and what of it reaches this device</span>
        <//>

        <${Door} onOpen=${() => setTuning(true)} />
        <${Services} state=${alerts} onAction=${onAction} />
        <${Engine} state=${alerts} onAction=${onAction} />
        <${Degradations} />
    `;
}

function linkHost(link) {
    if (typeof link !== "string" || !link.startsWith("https://")) return "";
    try {
        const parsed = new URL(link);
        return parsed.protocol === "https:" ? parsed.hostname : "";
    } catch {
        return "";
    }
}

function Services({ state, onAction }) {
    const run = useAction();
    const list = state.kind === "ready" ? (state.services || []) : [];
    if (list.length === 0) return null;

    return html`
        <div class="grouphead">from services</div>
        ${list.map((item) => {
            const host = linkHost(item.link);
            return html`
                <section
                    class="alert ${SEVERITY[item.level] || ""} ${item.ackedAt ? "acked" : ""}"
                    key=${`service-${item.id}`}
                >
                    <div>
                        <div class="t">${item.source}</div>
                        <div class="d pre">${item.body}</div>
                        <div class="when">${ago(new Date(item.at * 1000).toISOString())}</div>
                        <div class="act">
                            ${host && html`
                                <a class="btn primary" href=${item.link} target="_blank" rel="noopener noreferrer">Open ${host}</a>
                            `}
                            ${!item.ackedAt && html`
                                <button
                                    class="btn"
                                    type="button"
                                    onClick=${async () => {
                                        const result = await run("service-alert.ack", item.id, {});
                                        if (result.ok && onAction) onAction();
                                    }}
                                >Got it</button>
                            `}
                            ${item.ackedAt && html`
                                <span class="acked-mark">seen ${ago(new Date(item.ackedAt * 1000).toISOString())}</span>
                            `}
                        </div>
                    </div>
                </section>
            `;
        })}
    `;
}

function Engine({ state, onAction }) {
    const run = useAction();

    return html`
        <div class="grouphead">alerts</div>

        ${state.kind === "loading" && html`<p class="hint">Loading…</p>`}
        ${state.kind === "unavailable" && html`<p class="hint warn">${state.error}</p>`}
        ${state.kind === "failed" && html`<p class="hint crit">${state.error}</p>`}
        ${state.kind === "ready" && state.alerts.length === 0 && html`
            <p class="empty">There are no open alerts.</p>
        `}

        ${merged(state.alerts, state.older).map((alert) => html`
            <section
                class="alert ${SEVERITY[alert.severity] || ""} ${alert.closedAt ? "closed" : ""} ${!alert.closedAt && alert.ackedAt ? "acked" : ""}"
                key=${alert.id}
            >
                <div>
                    <div class="t">${alert.rule}</div>
                    <div class="d">
                        ${subjectText(alert.subject)}
                        ${alert.value != null && html` · now ${alert.value.toFixed(1)}`}
                        ${alert.worst != null && html` · peak ${alert.worst.toFixed(1)}`}
                    </div>
                    <div class="when">
                        ${alert.closedAt
                            ? `closed ${ago(new Date(alert.closedAt * 1000).toISOString())}`
                            : `opened ${ago(new Date(alert.openedAt * 1000).toISOString())}`}
                        ${rule(alert.payload) && ` · ${rule(alert.payload)}`}
                    </div>

                    ${!alert.closedAt && html`
                        <div class="act">
                            ${alert.suggested && html`
                                <button
                                    class="btn primary"
                                    type="button"
                                    onClick=${async () => {
                                        const result = await run(alert.suggested.kind, alert.suggested.target, {});
                                        if (result.ok && onAction) onAction();
                                    }}
                                >${actionLabel(alert.suggested)}</button>
                            `}
                            ${!alert.ackedAt && html`
                                <button
                                    class="btn"
                                    type="button"
                                    onClick=${async () => {
                                        const result = await run("alert.ack", alert.id, {});
                                        if (result.ok && onAction) onAction();
                                    }}
                                >Got it</button>
                            `}
                            ${alert.ackedAt && html`
                                <span class="acked-mark">seen ${ago(new Date(alert.ackedAt * 1000).toISOString())}</span>
                            `}
                        </div>
                    `}
                </div>
            </section>
        `)}

        ${state.kind === "ready" && state.alerts.length > 0 && html`
            <button class="ghost wide" type="button" onClick=${state.more}>show more</button>
        `}
    `;
}

// Polling refreshes the first page while older pages stay. Its current rows
// replace any older copies, so a row crossing the cursor is drawn once.
function merged(alerts, older) {
    const shown = new Set((alerts || []).map((alert) => alert.id));
    return [...(alerts || []), ...(older || []).filter((alert) => !shown.has(alert.id))];
}

function rule(payload) {
    if (!payload || payload.threshold === undefined) return "";
    const sign = { ">": "above", ">=": "above", "<": "below", "<=": "below", "=": "equals" }[payload.op] || payload.op;
    const unitLabel = { "%": "%", days: " days", bytes: " bytes", "байты": " bytes", flag: "", "флаг": "" }[payload.unit];
    const unit = unitLabel === undefined ? payload.unit || "" : unitLabel;
    const forSec = payload.forSec ? ` longer than ${payload.forSec >= 60 ? `${Math.round(payload.forSec / 60)} min` : `${payload.forSec} s`}` : "";
    return `${sign} ${payload.threshold}${unit}${forSec}`;
}

function actionLabel(suggested) {
    return `${actionName(suggested.kind)} ${suggested.target}`;
}

function Degradations() {
    const state = useDegradations();

    return html`
        <div class="grouphead">degradations</div>

        ${state.kind === "loading" && html`<p class="hint">Loading…</p>`}
        ${state.kind === "unavailable" && html`<p class="hint warn">${state.error}</p>`}
        ${state.kind === "failed" && html`<p class="hint crit">${state.error}</p>`}
        ${state.kind === "ready" && state.items.length === 0 && html`
            <p class="empty">Nothing stands out from the usual.</p>
        `}

        ${state.kind === "ready" && state.items.map((item) => html`
            <section class="alert warn" key=${`${item.subject}:${item.metric}`}>
                <div>
                    <div class="t">
                        ${subjectText(item.subject)} — ${METRIC[item.metric] || item.metric}
                        is ${item.ratio.toFixed(1)} times more than usual
                    </div>
                    <div class="d">
                        now ${value(item.metric, item.current)}, usually ${value(item.metric, item.norm)}
                        · lasting ${sinceText(item.since)}
                    </div>
                    <div class="when">${BASIS[item.basis] || item.basis} · ${item.samples} samples</div>
                </div>
            </section>
        `)}
    `;
}

function value(metric, n) {
    if (metric === "mem") return bytes(n);
    if (metric === "load") return n.toFixed(2);
    return pct(n);
}

const PUSH_STATE = {
    on: { tone: "ok", said: "on for this device" },
    off: { tone: "off", said: "off on this device" },
    denied: { tone: "crit", said: "blocked in this browser" },
    unsupported: { tone: "off", said: "this browser cannot get them" },
};

// Door leads to the notifications screen and says how this device stands, so
// whether a failure will be heard is answered where the failures are listed.
function Door({ onOpen }) {
    const push = usePush();
    const { tone, said } = PUSH_STATE[push.state] || PUSH_STATE.off;

    return html`
        <div class="grouphead">notifications</div>
        <button class="card nfdoor" type="button" onClick=${onOpen}>
            <span class="nfbody">
                <span class="nftitle"><span class=${`dot ${tone}`}></span>${said}</span>
                <span class="nfsub">choose what reaches this device</span>
            </span>
            <span class="chev">${Icon.chevron()}</span>
        </button>
    `;
}
