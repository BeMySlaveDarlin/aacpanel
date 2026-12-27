// The subscription limits on a profile page.

import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { alarmTime, plural, share } from "../../format.js";
import { pageNames, pickedPage } from "./pages.js";
import { contourOf } from "../../contour.js";
import { useContourChips } from "../../data/plugins.js";
import {
    ACCOUNT_AGENTS, accountsOn, agentLabel, contourAccounts, markOf, sessionsOf, windowsOf,
} from "../../accounts.js";
import { Icon } from "../../ui/icons.js";
import { knows } from "../../exec.js";
import { Popover } from "../../ui/popover.js";
import { Sheet } from "../../ui/sheet.js";
import { NewSessionList } from "./new.js";

const LIMITS_STALE_SEC = 900;
// A contour's row names agy's quota "gemini", after the models it is of; a
// group of accounts is named by the agent, "agy".
const LIMIT_ICONS = new Map([["claude", Icon.claude], ["codex", Icon.openai], ["gemini", Icon.gemini], ["agy", Icon.gemini]]);

// agoText renders how long ago the limits snapshot was taken.
export function agoText(sec) {
    if (typeof sec !== "number") return "at an unknown time";
    if (sec < 3600) return `${Math.max(1, Math.round(sec / 60))} min ago`;
    if (sec < 86400) return `${Math.round(sec / 3600)} h ago`;
    return `${Math.round(sec / 86400)} d ago`;
}

export function staleLimits(c) {
    return !c || typeof c.ageSec !== "number" || c.ageSec >= LIMITS_STALE_SEC;
}

function limitClass(pct) {
    if (pct >= 85) return "crit";
    if (pct >= 60) return "warn";
    return "ok";
}

// windowTone is the tone of one window of a limit. The collector forecasts a
// window from its recent pace: "out" when it runs out before its reset, "tight"
// when it reaches the reset nearly full, "fine" otherwise. A window it has no
// pace for yet — a fresh window, a collector just started — falls back to its
// share. One rule for every place that colours a limit: a column, a chip and a
// ring that disagree about the same window would be worse than none.
export function windowTone(data) {
    const tone = data && data.forecast && data.forecast.tone;
    if (tone === "out") return "crit";
    if (tone === "tight") return "warn";
    if (tone === "fine") return "ok";
    return limitClass(data && typeof data.pct === "number" ? data.pct : 0);
}

// timeLeft is how long until a window starts over, "97 h" or "15 min", and
// null once its time has come.
function timeLeft(resetsAt) {
    const left = resetsAt * 1000 - Date.now();
    if (left <= 0) return null;
    const hours = Math.floor(left / 3600000);
    if (hours >= 1) return `${hours} h`;
    return `${Math.max(1, Math.round(left / 60000))} min`;
}

function resetText(resetsAt) {
    if (!resetsAt) return "";
    const left = timeLeft(resetsAt);
    return left ? `resets in ${left}` : "resets any moment";
}

export { contourOf };

const TONE_RANK = { ok: 0, warn: 1, crit: 2 };

// openLimits returns the most pressing subscription limits of the contour the
// sessions page stands on across Claude, Codex, Gemini and (on layout 1) its
// accounts, or null when that contour has no numeric limit windows.
export function openLimits(snapshot) {
    const profiles = (snapshot && snapshot.profileMap) || [];
    const limits = (snapshot && snapshot.limits) || null;
    const name = pickedPage(pageNames(profiles, limits));
    const entry = profiles.find((p) => p.profile === name) || null;
    const c = contourOf(limits, name, (entry && entry.id) || 0);
    const candidates = [];
    if (accountsOn(snapshot) && entry) {
        for (const it of contourAccounts(entry, limits)) {
            if (it.limits) candidates.push([it.account.agent, it.limits]);
        }
    }
    if (candidates.length === 0 && c) {
        candidates.push(["claude", c]);
        if (c.codex) candidates.push(["codex", c.codex]);
        if (c.gemini) candidates.push(["agy", c.gemini]);
    }
    const part = (data) => (data && typeof data.pct === "number" ? data.pct : null);
    let best = null;
    for (const [agent, source] of candidates) {
        const five = part(source.fiveHour);
        const week = part(source.sevenDay);
        if (five === null && week === null) continue;
        const tone = windowTone(five !== null ? source.fiveHour : source.sevenDay);
        const stale = staleLimits(source);
        const peak = Math.max(five ?? -1, week ?? -1);
        const cand = { contour: name, agent, five, week, tone, stale, peak };
        if (!best
            || (best.stale && !cand.stale)
            || (best.stale === cand.stale && TONE_RANK[cand.tone] > TONE_RANK[best.tone])
            || (best.stale === cand.stale && TONE_RANK[cand.tone] === TONE_RANK[best.tone] && cand.peak > best.peak)) {
            best = cand;
        }
    }
    if (!best) return null;
    return { contour: best.contour, agent: best.agent, five: best.five, week: best.week, tone: best.tone, stale: best.stale };
}

// Claude's snapshot is the contour itself; other providers carry the same
// windows in nested records. The views consume one list for both shapes.
export function limitGroups(contour, stale = false) {
    if (!contour) return [];
    const sources = [["claude", contour], ...Object.entries(contour).filter(([, source]) =>
        source && typeof source === "object" && (source.fiveHour || source.sevenDay || source.day))];
    return sources.map(([agent, source]) => ({
        agent, old: stale || staleLimits(source), ageSec: source.ageSec, reached: source.reached,
        windows: [
            { span: "5h", full: `${agent[0].toUpperCase() + agent.slice(1)}, 5 hours`, data: source.fiveHour },
            { span: "7d", full: `${agent[0].toUpperCase() + agent.slice(1)}, 7 days`, data: source.sevenDay },
            { span: "day", full: `${agent[0].toUpperCase() + agent.slice(1)}, day`, data: source.day },
        ].filter((window) => window.data),
    })).filter((group) => group.windows.length > 0);
}

// accountGroups are the limits of a contour with accounts in the shape of
// limitGroups: a group an agent, and a reading every window of every account —
// the five hours beside the week, as a contour without accounts shows them —
// under the account's mark where the agent has several in the contour. An
// account nothing was read from yet has no reading. The bubble of a reading is
// the account's: both its windows, the sessions on its home and the way to
// its card.
export function accountGroups(accounts, sessions, stale = false) {
    return ACCOUNT_AGENTS.map(({ id: agent, label }) => {
        const own = accounts.filter((it) => it.account.agent === agent);
        const peers = own.map((it) => it.account);
        const windows = own.flatMap(({ account, limits }) => {
            const mark = own.length > 1 ? markOf(account, peers) : "";
            const live = sessionsOf(account, sessions).map((s) => s.session);
            return windowsOf(limits).map((win) => ({
                key: `account:${account.id}:${win.span}`, span: win.span, full: `${label} · ${account.name}, ${win.name}`,
                data: win.data, mark, account, limits, live,
            }));
        });
        const rows = windows.map((w) => w.limits);
        return {
            agent, windows, old: stale || (rows.length > 0 && rows.every((row) => staleLimits(row))),
            ageSec: Math.max(...rows.map((row) => (typeof row.ageSec === "number" ? row.ageSec : 0))),
        };
    }).filter((group) => group.windows.length > 0);
}

export function LimitNotes({ contour, groups, stale, compact }) {
    const codex = contour && contour.codex;
    const ages = codex && !codex.sevenDay && !groups.some((group) => group.agent === "codex")
        ? [...groups, { agent: "codex", old: staleLimits(codex), ageSec: codex.ageSec }]
        : groups;
    const gemini = ": the executor reads them from agy on the host, while agy is signed in there";
    const renewal = {
        claude: ": they are renewed when a claude session of the contour answers",
        codex: ": they are renewed every five minutes while the codex daemon of the contour runs",
        gemini,
        agy: gemini,
    };
    return html`
        ${codex && !codex.sevenDay && html`<p class="limits-note calm">${CODEX_NO_WEEK}</p>`}
        ${codex && codex.reached && html`<p class="limits-note">${CODEX_REACHED}</p>`}
        ${stale && html`<p class="limits-note">the limits are the last known ones, the agent is silent</p>`}
        ${!stale && ages.filter((group) => group.old && (!compact || !groups.includes(group))).map((group) => html`
            <p class="limits-note calm" key=${group.agent}>${compact ? `${group.agent}: ${agoText(group.ageSec)}` : `${group.agent}'s numbers are from ${agoText(group.ageSec)}${renewal[group.agent] || ""}`}</p>
        `)}
    `;
}

// Full groups carry their vendor on the frame. Past the row, the compact
// readings keep that meaning in their accessible labels and leave the actions
// available without taking the list's room for the full columns. A contour
// with accounts reads them in place of its own windows, a column an account
// (see accountGroups); onAccount opens one in the page of the accounts.
export function ProfileLimits({ limits, profile, label = "", contour, stale, entry, snapshot, exec, remote = null, onTasks, onSettings, onAccount, onPlugins }) {
    const [newSession, setNewSession] = useState(false);
    const [opened, setOpened] = useState(null);
    const box = useRef(null);
    const bar = useRef(null);
    const { tucked, stuck } = useFold(box, bar, profile);
    const pluginChips = useContourChips(remote ? 0 : contour, remote ? "" : profile, { passive: true });
    const hasPluginAlert = pluginChips.some((chip) => chip.tone === "bad");
    // Folding moves and shrinks the controls, so a bubble cannot keep its anchor.
    useEffect(() => setOpened(null), [tucked, stuck, profile]);
    const toggleLimit = (key, event) => {
        const reading = event.currentTarget.getBoundingClientRect();
        const row = event.currentTarget.closest(".pflimitrow").getBoundingClientRect();
        setOpened((current) => current && current.key === key ? null : { key, x: reading.left + reading.width / 2 - row.left });
    };
    const closeLimit = () => setOpened(null);
    const accounts = !remote && accountsOn(snapshot) ? contourAccounts(entry, limits) : [];
    const c = accounts.length > 0 ? null : contourOf(limits, profile, contour);
    const groups = accounts.length > 0 ? accountGroups(accounts, snapshot && snapshot.sessions, stale) : limitGroups(c, stale);
    const shownLabel = label || profile;
    const canNew = Boolean(entry && !entry.placeholder && (!remote || knows(exec, "session.open")));
    return html`
        <div class=${`pflimits${tucked ? " tucked" : ""}${stuck ? " stuck" : ""}`} ref=${box}>
            <div class="pfbar" ref=${bar}>
                <div class="pflimitrow" role="group" aria-label="Contour limits and actions">
                    ${groups.map((group) => html`<${LimitGroup} key=${group.agent} group=${group}
                        opened=${opened} onToggle=${toggleLimit} onClose=${closeLimit} onAccount=${onAccount} />`)}
                    <div class="pfactions" role="group" aria-label=${`${shownLabel} actions`}>
                        ${remote
                            ? html`<a class="pfaction pfopen" href=${remote.address} target="_blank" rel="noopener noreferrer"
                                      aria-label=${`Open ${remote.name}`} title=${`Open ${remote.name}`}>
                                ${Icon.globe()}<span>Open ${remote.name}</span>
                            </a>`
                            : html`
                                <button class="pfaction plg-btn" type="button" aria-label="Plugins" title="Plugins"
                                        onClick=${() => onPlugins && onPlugins({ contour, name: profile })}>
                                    ${Icon.plug()}
                                    ${hasPluginAlert && html`<span class="plg-dot-alert" aria-hidden="true"></span>`}
                                </button>
                                <button class="pfaction" type="button" aria-label="Tasks" title="Tasks" disabled=${!contour}
                                        onClick=${onTasks}>${Icon.checklist()}</button>
                                <button class="pfaction" type="button" aria-label="Profile" title="Profile" disabled=${!contour}
                                        onClick=${() => onSettings(contour)}>${Icon.badge()}</button>
                            `}
                        <button class="pfaction" type="button" aria-label="New session" title="New session" disabled=${!canNew}
                                onClick=${() => setNewSession(true)}>${Icon.plus()}</button>
                    </div>
                </div>
            </div>
        </div>
        ${!c && accounts.length === 0 && !(entry && entry.placeholder) && html`<p class="limits-note calm">nobody has worked in this profile yet</p>`}
        <${LimitNotes} contour=${c} groups=${groups} stale=${stale} />
        <${Sheet} open=${newSession} onClose=${() => setNewSession(false)} label="New session">
            <div class="shead"><span class="stitle">A new session in ${shownLabel}</span></div>
            <${NewSessionList} entry=${entry} snapshot=${snapshot} exec=${exec} onClose=${() => setNewSession(false)} />
        <//>
    `;
}

function ringLeft(resetsAt) {
    if (!resetsAt) return "";
    const left = resetsAt * 1000 - Date.now();
    if (left <= 0) return "0m";
    if (left >= 86400000) return `${Math.floor(left / 86400000)}d`;
    if (left >= 3600000) return `${Math.floor(left / 3600000)}h`;
    return `${Math.max(1, Math.round(left / 60000))}m`;
}

function forecastText(data) {
    const forecast = data.forecast;
    if (!forecast) return "";
    if (data.pct >= 100) return "limit reached";
    if (forecast.runsOutAt) {
        const minutes = Math.max(1, Math.round((forecast.runsOutAt * 1000 - Date.now()) / 60000));
        const hours = Math.floor(minutes / 60);
        const rest = minutes % 60;
        const duration = [hours && `${hours} h`, rest && `${rest} min`].filter(Boolean).join(" ");
        return `runs out in ~${duration}`;
    }
    if (forecast.tone === "tight") return `tight: ~${Math.round(forecast.pct)}% at reset`;
    return "lasts until reset";
}

function limitShares(data) {
    const value = Math.max(0, Number(data.pct) || 0);
    const pct = Math.min(100, value);
    const whole = value < 100 ? Math.min(99, Math.round(value)) : Math.round(value);
    const forecast = data.forecast && Number(data.forecast.pct);
    const fore = Number.isFinite(forecast) ? Math.max(pct, Math.min(100, forecast)) : pct;
    return { whole, style: `--share:${pct};--forecast:${fore}` };
}

function ForecastBar({ data }) {
    return html`<span class="limit-bar" aria-hidden="true" style=${limitShares(data).style}>
        <span class="limit-used"></span>
        ${data.forecast && html`<span class="limit-ghost"></span>`}
    </span>`;
}

// LimitGroup draws a group of limitGroups or of accountGroups alike: a
// reading of an account carries its key, its mark and the account, and
// onAccount opens the account in the screens of the accounts.
export function LimitGroup({ group, chip, opened, onToggle, onClose, onAccount = null }) {
    const VendorIcon = LIMIT_ICONS.get(group.agent) || Icon.limit;
    if (chip) {
        const windows = group.windows.map((window) => {
            const key = `${group.agent}:${window.key || window.span}`;
            return html`<${LimitWindow} ...${window} key=${window.key || window.span} group=${group}
                opened=${opened && opened.key === key ? opened : null}
                onToggle=${(event) => onToggle(key, event)} onClose=${onClose} onAccount=${onAccount} />`;
        });
        return html`<div class=${`limit-group limit-chip-group${group.old ? " old" : ""}`} data-agent=${group.agent}
                        role="group" aria-label=${`${group.agent} limits`} style=${`--limit-windows:${group.windows.length}`}>
            <span class="limit-vendor agentword" data-agent=${group.agent} aria-hidden="true"><${VendorIcon} /></span>
            ${windows}
        </div>`;
    }
    return html`<fieldset class="limit-group limit-columns" data-agent=${group.agent} aria-label=${`${group.agent} limits`}>
        <legend><span class="limit-vendor agentword" data-agent=${group.agent} aria-hidden="true"><${VendorIcon} /></span></legend>
        <div class="limit-accounts">
            ${group.windows.map((window, i) => {
                const key = `${group.agent}:${window.key || window.span}`;
                return html`<${LimitColumn} ...${window} key=${window.key || window.span} group=${group}
                    clock=${group.old && i === group.windows.length - 1} opened=${opened && opened.key === key ? opened : null}
                    onToggle=${(event) => onToggle(key, event)} onClose=${onClose} onAccount=${onAccount} />`;
            })}
        </div>
    </fieldset>`;
}

// A column is one window of an account, and its own gauge: the share fills it
// from the bottom, the forecast to the reset is hatched over the share, and
// the share in words and the time to the reset stand over both, as on a chip
// at a desk; the span is in its label and in the bubble. Every window stands
// as a column of its own, so the five hours stay in sight beside the week. A
// column of an account says the account's mark before the time where its
// agent has several in the contour: an account's windows stand side by side,
// told apart by the time, and the accounts by the mark.
// Folded over the list, a column keeps its share alone: the rest stays in
// place and fades, so the open height of the row never changes.
function LimitColumn({ group, full, data, clock, mark = "", account = null, limits = null, live = [], opened, onToggle, onClose, onAccount }) {
    const { whole, style } = limitShares(data);
    const label = [full, share(data.pct), resetText(data.resetsAt), forecastText(data), group.old && "last known numbers"].filter(Boolean).join(", ");
    return html`<span class="limit-anchor" style=${opened ? `--limit-anchor:${opened.x}px` : undefined}>
        <button class=${`limit-reading limit-column ${windowTone(data)}${data.forecast ? " forecast" : ""}${group.old ? " old" : ""}`}
                    data-agent=${group.agent} type="button" aria-label=${label} title=${label} style=${style}
                    aria-expanded=${Boolean(opened)} aria-haspopup="dialog" onClick=${onToggle}>
            ${data.forecast && data.forecast.pct > 100 && html`<span class="limit-cap" aria-hidden="true">▲</span>`}
            <span class="limit-percent">${whole}<small>%</small></span>
            <span class="limit-window limit-left">${mark ? `${mark} ${ringLeft(data.resetsAt)}` : ringLeft(data.resetsAt)}</span>
            ${clock && html`<span class="limit-old" aria-hidden="true">${Icon.clock()}</span>`}
        </button>
        <${LimitPopover} group=${group} opened=${opened} onClose=${onClose} account=${account} limits=${limits} live=${live}
            onAccount=${onAccount} />
    </span>`;
}

// A chip opens its bubble, as a column does; the bubble of an account leads
// on to its card in the page of the accounts.
function LimitWindow({ group, full, data, mark = "", account = null, limits = null, live = [], opened, onToggle, onClose, onAccount }) {
    const { whole } = limitShares(data);
    const pct = Math.min(100, Math.max(0, Number(data.pct) || 0));
    const label = [full, share(data.pct), resetText(data.resetsAt), group.old && "last known numbers"].filter(Boolean).join(", ");
    return html`<span class="limit-anchor" style=${opened ? `--limit-anchor:${opened.x}px` : undefined}>
        <button class=${`limit-reading limit-chip ${windowTone(data)}`}
                    data-agent=${group.agent} type="button" aria-label=${label} title=${label} style=${`--share:${pct}`}
                    aria-expanded=${Boolean(opened)} aria-haspopup="dialog"
                    onClick=${onToggle}>
            ${mark && html`<span class="limit-window">${mark}</span>`}
            <span class="limit-percent">${whole}<small>%</small></span>
            <span class="limit-window limit-left">${ringLeft(data.resetsAt)}</span>
        </button>
        <${LimitPopover} group=${group} opened=${opened} onClose=${onClose} account=${account} limits=${limits} live=${live}
            onAccount=${onAccount} />
    </span>`;
}

// LimitPopover is the bubble of a group, or of one account of it: then both
// windows of the account, the sessions on its home (live) and the way to its
// card (onAccount).
function LimitPopover({ group, opened, onClose, account = null, limits = null, live = [], onAccount = null }) {
    const name = account ? `${agentLabel(account.agent)} · ${account.name}` : `${group.agent[0].toUpperCase() + group.agent.slice(1)} limits`;
    const windows = account
        ? windowsOf(limits).map((w) => ({ span: w.span, full: `${agentLabel(account.agent)}, ${w.name}`, data: w.data }))
        : group.windows;
    return html`<${Popover} open=${Boolean(opened)} onClose=${onClose} label=${name} className="limit-popover">
        <strong>${name}</strong>
        ${windows.map(({ span, full, data }) => html`<div class=${`limit-detail ${windowTone(data)}`} key=${span}>
            <div class="limit-detail-reading" aria-label=${full}>
                <span class="limit-window">${span}</span><${ForecastBar} data=${data} /><span class="limit-detail-percent">${share(data.pct)} used</span>
            </div>
            ${data.forecast && html`<span class="limit-forecast">${forecastText(data)}</span>`}
            ${Boolean(data.resetsAt) && html`<span class="limit-reset"><time dateTime=${new Date(data.resetsAt * 1000).toISOString()}>${alarmTime(data.resetsAt * 1000, true)}</time> · ${resetText(data.resetsAt)}</span>`}
        </div>`)}
        ${account && html`<span>${live.length > 0
            ? `${live.length} ${plural(live.length, "session", "sessions")} now: ${live.join(", ")}`
            : "no sessions now"}</span>`}
        <span>Updated ${agoText(account ? limits.ageSec : group.ageSec)}</span>
        ${group.old && html`<span>last known numbers</span>`}
        ${group.agent === "codex" && group.reached && html`<span>${CODEX_REACHED}</span>`}
        ${account && onAccount && html`
            <button class="btn" type="button" onClick=${() => { onClose(); onAccount(account.id); }}>Open in Accounts</button>
        `}
    <//>`;
}

// useFold folds the row with the finger. The row keeps its open height in
// the list, so nothing under it moves but by the scroll, and its bar shrinks
// from the open readings to the folded ones by the share of that height
// scrolled: the bar folds over the distance the open row would take to leave.
// The share lives in --fold, written on every scroll and never through a
// render; tucked and stuck change only at the two ends.
function useFold(boxRef, barRef, profile) {
    const [state, setState] = useState({ tucked: false, stuck: false });
    const shape = useRef(null);
    const remeasure = useRef(null);
    useLayoutEffect(() => {
        const box = boxRef.current;
        const list = box && box.closest(".pfpage, .body");
        if (!list) return undefined;
        let ends = { tucked: false, stuck: false };
        const fold = () => {
            const open = shape.current ? shape.current.open : 0;
            const k = open > 0 ? Math.min(1, Math.max(0, list.scrollTop / open)) : 0;
            box.style.setProperty("--fold", String(k));
            const next = { tucked: k >= 1, stuck: k > 0 };
            if (next.tucked === ends.tucked && next.stuck === ends.stuck) return;
            ends = next;
            setState(next);
        };
        const measure = () => {
            shape.current = measureFold(box, barRef.current);
            fold();
        };
        remeasure.current = measure;
        measure();
        list.addEventListener("scroll", fold, { passive: true });
        window.addEventListener("resize", measure);
        return () => {
            list.removeEventListener("scroll", fold);
            window.removeEventListener("resize", measure);
            remeasure.current = null;
        };
    }, [profile]);
    // A new reading can change the height of either end.
    useLayoutEffect(() => { if (remeasure.current) remeasure.current(); });
    return state;
}

// measureFold reads the bar at both ends, open and folded, laid in the list
// for the moment of reading, and holds the open height and the distance
// between them on the row.
function measureFold(box, bar) {
    if (!box || !bar) return null;
    const was = box.style.getPropertyValue("--fold");
    box.dataset.fold = "measuring";
    box.style.setProperty("--fold", "0");
    const open = bar.getBoundingClientRect().height;
    box.style.setProperty("--fold", "1");
    const shut = bar.getBoundingClientRect().height;
    box.style.setProperty("--fold", was || "0");
    const span = Math.max(0, open - shut);
    box.style.setProperty("--fold-open", `${open}px`);
    box.style.setProperty("--fold-span", `${span}px`);
    box.dataset.fold = "on";
    return { open, span };
}

// What codex has not told, or has run into, in the same words wherever its
// week is shown.
export const CODEX_NO_WEEK = "codex has told no weekly window yet";
export const CODEX_REACHED = "codex says the limit is reached";
const CODEX_NO_WEEK_SHORT = "no week yet";

// CodexWeek is the weekly window of a codex account, the one window of
// codex's the panel shows: a window as claude's are, headed by name and a
// plate under span as Limit is, or, while the account has told no week, a
// line saying so in place of an empty bar, headed by head where one is
// given. A short line, a third of a phone wide, says it in three words where
// a plate has its last line and carries the whole in its title.
export function CodexWeek({ codex, name, head, span, full, short }) {
    if (codex.sevenDay) return html`<${Limit} name=${name} data=${codex.sevenDay} agent="codex" span=${span} full=${full} />`;
    return html`
        <div class="limit lempty" data-agent="codex" title=${short ? CODEX_NO_WEEK : undefined}>
            ${head && html`<div class="lrow"><span class="lname">${head}</span></div>`}
            <span class="lsub">${short ? CODEX_NO_WEEK_SHORT : CODEX_NO_WEEK}</span>
        </div>
    `;
}

// Limit is one window of a limit: its share, a bar and when it starts over.
// Agent marks a window that is not claude's. A window given a span is a
// plate, as narrow as a third of a phone: name and the share over the bar,
// the span of the window and the time to its reset without the word under
// it, and the whole window in its title, under full.
export function Limit({ name, data, agent, span, full }) {
    if (!data) return null;
    const kind = windowTone(data);
    const reset = resetText(data.resetsAt);
    const title = span ? [`${full}: ${share(data.pct)}`, reset].filter(Boolean).join(", ") : undefined;
    return html`
        <div class="limit" data-agent=${agent} title=${title}>
            <div class="lrow">
                <span class="lname">${name}</span>
                <span class="lval ${kind}">${share(data.pct)}</span>
            </div>
            <div class="track"><div class="fill ${kind}" style=${`width:${Math.min(100, data.pct)}%`}></div></div>
            ${span
                ? html`
                    <div class="lrow">
                        <span class="lname">${span}</span>
                        <span class="lsub">${data.resetsAt ? timeLeft(data.resetsAt) || "any moment" : ""}</span>
                    </div>
                `
                : html`<span class="lsub">${reset}</span>`}
        </div>
    `;
}
