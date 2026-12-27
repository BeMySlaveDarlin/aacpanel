// The desktop session panel: a lifecycle bar across the top with destructive
// actions set apart on the right, two domain columns below ("Engine & host"
// and "Session & map") that stack into one on a narrow window, and a compact
// copy bar at the foot. Special session states (background, outside the panel,
// closed) keep their own short views without dead controls.

import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { useToast } from "../../ui/toasts.js";
import { useAction } from "../../actions/gate.js";
import { closeParams, convertTargets, hostLabel } from "../../actions/registry.js";
import { knows, whyNot } from "../../exec.js";
import { isRemote, nodeOf, stripKey } from "../../nodes.js";
import {
    AGY_CLOSE, AGY_OUTSIDE_CLOSE, AGY_RESET, AGY_RESTART, AGY_STOP,
    CODEX_CLOSE, CODEX_NOTE, CODEX_RESET, CODEX_RESTART, CODEX_STOP,
    agyResetWhy, agyRestartWhy, claudeResetWhy, codexResetWhy, codexRestartWhy,
    isAgy, isCodex, noTurn,
} from "../../agent.js";
import { BackgroundActions } from "./claudebg.js";
import { whereOf } from "./head.js";
import { intentWhy } from "./intent.js";
import { PARENT_LABEL, PARENT_NOTE, parentWhy } from "./parent.js";
import { useRemote } from "./remote.js";
import { roleWhy } from "./role.js";
import { moveSession, stops } from "./switch.js";
import { agyStopOptions } from "./work.js";
import { windowOf } from "./window.js";
import { openedBy, outsideNote } from "../sessions/kin.js";
import { pinGroup } from "../sessions/controls.js";
import { cancelOf, cancelPreparation } from "../sessions/prepare.js";
import { sessionPauseWhy } from "../sessions/pause.js";
import { pinOf } from "../sessions/pin.js";
import {
    DETACH, PlaceLine, ROLE_NONE, SessionLines, ToolRow,
    agyResumeOf, codexResumeOf, copyId, copyResume, detach, detachWhy,
    renameWhy, resumeOf,
} from "./sessiontools.js";

const AGENT_ICONS = { claude: Icon.claude, codex: Icon.openai, agy: Icon.gemini };
const CLAUDE_RESET = "save a handoff, wait for readiness, then clear context in the same process";
const CLAUDE_RESTART = "the conversation ends and a new one starts with an empty context";
const CLAUDE_CLOSE = "the process ends; the conversation stays in the history";
const CLAUDE_STOP = "interrupt the answer and drop the queue";

// hasActiveTurn reports whether the session currently has a running or waiting
// turn that Stop can interrupt. Idle sessions omit Stop rather than leaving a
// permanently disabled control in the top bar.
export function hasActiveTurn(live) {
    if (!live) return false;
    if (isCodex(live) || isAgy(live)) return !noTurn(live);
    return live.status === "busy" || live.status === "waiting";
}

// DesktopSessionPanel renders the desktop header dropdown and desktop card
// context menu. Phone sheets keep SessionTools's vertical layout untouched.
export function DesktopSessionPanel(props) {
    const run = useAction();
    const toast = useToast();
    const {
        name, live, archive, exec, snapshot, cwd = "",
        sides = {}, win = { kind: "none" }, way = { to: "" },
        work, lost = "", closing = "", restarting = "",
        card = null, wait = null, onPause = null,
        onDone, onWindow, onLook, onTerm,
    } = props;

    if (!live) {
        return html`
            <div class="cmdsheet tools dkpanel dkp-compact">
                ${archive && html`<p class="cmdnote">The conversation is closed: it can be resumed from the history.</p>`}
            </div>
        `;
    }

    if (live.transport === "bg") {
        return html`
            <div class="cmdsheet tools dkpanel dkp-compact">
                ${card && card.onOpen && html`<${CardBar} live=${live} exec=${exec} card=${card} onDone=${onDone} />`}
                <${BackgroundActions} live=${live} exec=${exec} onTerm=${onTerm} />
            </div>
        `;
    }

    if (live.outside) {
        return html`<${OutsidePanel} name=${name} live=${live} exec=${exec} snapshot=${snapshot} cwd=${cwd}
                                     closing=${closing} restarting=${restarting} card=${card}
                                     onDone=${onDone} onLook=${onLook} />`;
    }

    const codex = isCodex(live);
    const agy = isAgy(live);
    const claude = !codex && !agy;
    const asleep = live.sleeping ? "sleeping" : "";
    const remote = isRemote(name);
    const mcpOff = asleep || (remote ? whyNot(exec, "session.mcp") : "");
    const statusOff = asleep || (remote ? whyNot(exec, "session.status") : "");
    const stopped = lost || stops(work);
    const withStops = (note) => (stopped ? `stops ${stopped} · ${note}` : note);

    const activeTurn = hasActiveTurn(live);
    const stopWhy = asleep || (knows(exec, "session.stop") ? "" : whyNot(exec, "session.stop"));
    const stopNote = codex ? CODEX_STOP : agy ? AGY_STOP : CLAUDE_STOP;

    const restartWhy = asleep
        || (codex ? codexRestartWhy(live) : agy ? agyRestartWhy(live) : "")
        || restarting || closing
        || (live.restarting ? "The session is already restarting" : "")
        || (knows(exec, "session.restart") ? "" : whyNot(exec, "session.restart"));
    const restartNote = codex ? CODEX_RESTART : agy ? AGY_RESTART : withStops(CLAUDE_RESTART);

    const resetWhy = asleep
        || (codex ? codexResetWhy(live) : agy ? agyResetWhy(live) : claudeResetWhy(live))
        || restarting || closing
        || (live.restarting ? "The session is already restarting" : "")
        || (knows(exec, "session.reset") ? "" : whyNot(exec, "session.reset"));
    const resetNote = codex ? CODEX_RESET : agy ? AGY_RESET : CLAUDE_RESET;

    const closeWhy = closing || restarting || (knows(exec, "session.close") ? "" : whyNot(exec, "session.close"));
    const closeNote = codex ? CODEX_CLOSE : agy ? AGY_CLOSE : withStops(CLAUDE_CLOSE);

    const slot = { name, live, onDone, cancel: cancelOf(live, exec, ["reset", "restart", "convert", !live.home && "close"]) };

    const pausePress = (card && card.onPause) || onPause;
    const project = live.project && live.project.id ? live.project : null;
    const pauseWhy = sessionPauseWhy(live, project, exec);
    const pauseLabel = live.pauseAlarm ? "Continue now" : "Pause…";
    const pauseNote = live.pauseAlarm
        ? "before its pause ends"
        : "pick its end on the dial, then confirm below";

    const sessions = (snapshot && snapshot.sessions) || [live];
    const pinWait = (card && card.wait) || wait;
    const pin = pinOf(live, sessions, pinWait);
    const pinOff = asleep || pin.why || (knows(exec, "session.pin") ? "" : whyNot(exec, "session.pin"));

    const parent = openedBy(live);
    const parentOff = asleep || parentWhy(exec, live, snapshot);
    const detachOff = asleep || detachWhy(exec);
    const renameOff = asleep || renameWhy(live, exec);
    const roleOff = asleep || roleWhy(exec);
    const intentOff = asleep || intentWhy(exec);

    const id = live.sessionId || "";
    const resume = codex ? codexResumeOf(live, snapshot) : agy ? agyResumeOf(live, snapshot) : resumeOf(id, cwd);
    const branch = whereOf(live, cwd).branch;

    const moveTo = !asleep && way && way.pending && card
        ? (live.transport === "stream" ? "console" : "stream")
        : sides.moves;
    const moveSides = !asleep && way && way.pending && card
        ? { ...sides, moves: moveTo, why: way.reason }
        : sides;

    const mcpNote = codex
        ? "what codex can reach, as it reports it"
        : agy
        ? "from config/mcp_config.json; reconnect reloads the session"
        : "MCP servers configured for this session";

    return html`
        <div class="cmdsheet tools dkpanel dkpanel-b">
            ${card && html`<${CardBar} live=${live} exec=${exec} card=${card} onDone=${onDone} />`}

            <div class="dkp-bar" role="group" aria-label="Session lifecycle">
                <div class="dkp-bar-left">
                    <${DeskOrCancel} at="restart" ...${slot}>
                        <button type="button" class="dkp-act primary"
                                aria-label="Restart the session"
                                title=${`Restart the session — ${restartWhy || restartNote}`}
                                data-why=${restartWhy || undefined}
                                data-note=${restartNote}
                                disabled=${Boolean(restartWhy)}
                                onClick=${() => { onDone(); run("session.restart", name, {}); }}>
                            <span class="dkp-ico">${Icon.refresh()}</span>
                            <span>Restart</span>
                        </button>
                    <//>
                    ${pausePress && html`
                        <button type="button" class="dkp-act"
                                aria-label=${pauseLabel}
                                title=${`${pauseLabel} — ${pauseWhy || pauseNote}`}
                                data-why=${pauseWhy || undefined}
                                data-note=${pauseNote}
                                disabled=${Boolean(pauseWhy)}
                                onClick=${(event) => { pausePress(event); onDone(); }}>
                            <span class="dkp-ico">${live.pauseAlarm ? Icon.play() : Icon.pause()}</span>
                            <span>${live.pauseAlarm ? "Continue" : "Pause"}</span>
                        </button>
                    `}
                    ${activeTurn && html`
                        <button type="button" class="dkp-act stop"
                                aria-label="Stop the turn"
                                title=${`Stop the turn — ${stopWhy || stopNote}`}
                                data-why=${stopWhy || undefined}
                                data-note=${stopNote}
                                disabled=${Boolean(stopWhy)}
                                onClick=${() => { onDone(); run("session.stop", name, {}, agyStopOptions(live, work)); }}>
                            <span class="dkp-ico">${Icon.stopsquare()}</span>
                            <span>Stop</span>
                        </button>
                    `}
                </div>
                <div class="dkp-bar-right">
                    <${DeskOrCancel} at="reset" ...${slot}>
                        <button type="button" class="dkp-act warn"
                                aria-label="Reset context"
                                title=${`Reset context — ${resetWhy || resetNote}`}
                                data-why=${resetWhy || undefined}
                                data-note=${resetNote}
                                disabled=${Boolean(resetWhy)}
                                onClick=${() => { onDone(); run("session.reset", name, {}); }}>
                            <span class="dkp-ico">${Icon.resume()}</span>
                            <span>Reset</span>
                        </button>
                    <//>
                    ${!live.home && html`
                        <${DeskOrCancel} at="close" ...${slot}>
                            <button type="button" class="dkp-act danger"
                                    aria-label="Close the session"
                                    title=${`Close the session — ${closeWhy || closeNote}`}
                                    data-why=${closeWhy || undefined}
                                    data-note=${closeNote}
                                    disabled=${Boolean(closeWhy)}
                                    onClick=${() => { onDone(); run("session.close", name, closeParams(live, snapshot)); }}>
                                <span class="dkp-ico">${Icon.stop()}</span>
                                <span>Close</span>
                            </button>
                        <//>
                    `}
                </div>
            </div>

            ${slot.cancel && html`<span class="toolnote">${slot.cancel.name} · ${slot.cancel.off || slot.cancel.note}</span>`}

            <div class="dkp-cols">
                <section class="dkp-col">
                    <div class="cmdsechead"><span>Engine & host</span></div>
                    <${DeskOrCancel} at="convert" ...${slot}>
                        <${DeskConvert} name=${name} live=${live} exec=${exec} snapshot=${snapshot}
                                        closing=${closing} restarting=${restarting} onDone=${onDone} />
                    <//>

                    <div class="dkp-sub">
                        <ul class="mcplist dkp-list">
                            <li>
                                <button type="button" class="dkp-row"
                                        aria-label="MCP servers"
                                        title=${mcpOff || mcpNote}
                                        data-why=${mcpOff || undefined}
                                        disabled=${Boolean(mcpOff)}
                                        onClick=${() => { onDone(); onLook("mcp"); }}>
                                    <span class="dkp-ico">${Icon.plug()}</span>
                                    <span class="dkp-grow">
                                        <span class="dkp-lbl">MCP servers</span>
                                        ${mcpOff && html`<span class="dkp-val why">${mcpOff}</span>`}
                                    </span>
                                    <span class="dkp-chev">${Icon.chevron()}</span>
                                </button>
                            </li>
                            ${codex && html`
                                <li>
                                    <button type="button" class="dkp-row"
                                            aria-label="Skills"
                                            title=${mcpOff || "read-only: set in codex's config"}
                                            data-why=${mcpOff || undefined}
                                            disabled=${Boolean(mcpOff)}
                                            onClick=${() => { onDone(); onLook("skills"); }}>
                                        <span class="dkp-ico">${Icon.skill()}</span>
                                        <span class="dkp-grow">
                                            <span class="dkp-lbl">Skills</span>
                                            <span class=${`dkp-val${mcpOff ? " why" : ""}`}>${mcpOff || "read-only"}</span>
                                        </span>
                                        <span class="dkp-chev">${Icon.chevron()}</span>
                                    </button>
                                </li>
                            `}
                            ${claude && html`
                                <li>
                                    <button type="button" class="dkp-row"
                                            aria-label="Session info"
                                            title=${statusOff || "the model, the context, the tokens in and out"}
                                            data-why=${statusOff || undefined}
                                            disabled=${Boolean(statusOff)}
                                            onClick=${() => { onDone(); onLook("status"); }}>
                                        <span class="dkp-ico">${Icon.info()}</span>
                                        <span class="dkp-grow">
                                            <span class="dkp-lbl">Session info</span>
                                            ${statusOff && html`<span class="dkp-val why">${statusOff}</span>`}
                                        </span>
                                        <span class="toolaside">/status</span>
                                        <span class="dkp-chev">${Icon.chevron()}</span>
                                    </button>
                                </li>
                            `}
                        </ul>
                    </div>

                    <div class="dkp-sub">
                        ${codex
                            ? html`
                                <div class="dkp-quiet" title=${CODEX_NOTE}>
                                    <span class="dkp-ico">${Icon.pin()}</span>
                                    <span>${live.transport === "tmux"
                                        ? "In tmux · managed from the Codex terminal"
                                        : "Codex daemon · no host window or bridge"}</span>
                                </div>
                            `
                            : html`
                                <${DeskHost} name=${name} live=${live} exec=${exec} snapshot=${snapshot}
                                             sides=${moveSides} win=${win} way=${way} work=${work}
                                             lost=${lost} claude=${claude} run=${run}
                                             onDone=${onDone} onWindow=${onWindow} />
                            `}
                    </div>
                </section>

                <section class="dkp-col">
                    <div class="cmdsechead"><span>Session & map</span></div>
                    <ul class="mcplist dkp-list">
                        <li>
                            <button type="button" class="dkp-row"
                                    aria-label=${pin.label}
                                    aria-pressed=${pin.on}
                                    title=${`${pin.label} — ${pinOff || pin.tip}`}
                                    data-why=${pinOff || undefined}
                                    disabled=${Boolean(pinOff)}
                                    onClick=${() => { onDone(); pinGroup(run, pin); }}>
                                <span class="dkp-ico">${Icon.thumbtack()}</span>
                                <span class="dkp-grow">
                                    <span class="dkp-lbl">${pin.on ? "Pinned" : "Pin"}</span>
                                    <span class=${`dkp-val${pinOff ? " why" : pin.on ? " on" : ""}`}>
                                        ${pinOff || (pin.root !== live ? `group of ${stripKey(pin.root.session)}` : pin.on ? "first in contour" : "off")}
                                    </span>
                                </span>
                                <span class=${`dkp-tag${pin.on ? " on" : ""}`}>${pin.on ? "Unpin" : "Pin"}</span>
                            </button>
                        </li>
                        ${parent
                            ? html`
                                <li class="dkp-split">
                                    <button type="button" class="dkp-row"
                                            aria-label=${PARENT_LABEL}
                                            title=${parentOff || PARENT_NOTE}
                                            data-why=${parentOff || undefined}
                                            disabled=${Boolean(parentOff)}
                                            onClick=${() => { onDone(); onLook("parent"); }}>
                                        <span class="dkp-ico">${Icon.flow()}</span>
                                        <span class="dkp-grow">
                                            <span class="dkp-lbl">Parent</span>
                                            <span class=${`dkp-val${parentOff ? " why" : ""}`}>${parentOff || `under ${stripKey(parent)}`}</span>
                                        </span>
                                    </button>
                                    <button type="button" class="dkp-mini"
                                            aria-label="Detach from parent"
                                            title=${detachOff || `under ${stripKey(parent)} · ${DETACH}`}
                                            data-why=${detachOff || undefined}
                                            data-note=${`under ${stripKey(parent)} · ${DETACH}`}
                                            disabled=${Boolean(detachOff)}
                                            onClick=${() => { onDone(); detach(run, name); }}>Detach</button>
                                </li>
                            `
                            : html`
                                <li>
                                    <button type="button" class="dkp-row"
                                            aria-label=${PARENT_LABEL}
                                            title=${parentOff || PARENT_NOTE}
                                            data-why=${parentOff || undefined}
                                            disabled=${Boolean(parentOff)}
                                            onClick=${() => { onDone(); onLook("parent"); }}>
                                        <span class="dkp-ico">${Icon.flow()}</span>
                                        <span class="dkp-grow">
                                            <span class="dkp-lbl">${PARENT_LABEL}</span>
                                            ${parentOff && html`<span class="dkp-val why">${parentOff}</span>`}
                                        </span>
                                        <span class="dkp-chev">${Icon.chevron()}</span>
                                    </button>
                                </li>
                            `}
                    </ul>

                    <div class="dkp-sub">
                        <ul class="mcplist dkp-list">
                            <li>
                                <button type="button" class="dkp-row"
                                        aria-label="Rename…"
                                        title=${renameOff || "Rename the session"}
                                        data-why=${renameOff || undefined}
                                        disabled=${Boolean(renameOff)}
                                        onClick=${() => { onDone(); onLook("rename"); }}>
                                    <span class="dkp-ico">${Icon.pencil()}</span>
                                    <span class="dkp-grow">
                                        <span class="dkp-lbl">Rename…</span>
                                        ${renameOff && html`<span class="dkp-val why">${renameOff}</span>`}
                                    </span>
                                    ${!renameOff && html`<span class="dkp-chev">${Icon.chevron()}</span>`}
                                </button>
                            </li>
                            <li>
                                <button type="button" class="dkp-row"
                                        aria-label="Role…"
                                        title=${roleOff || (live.role || ROLE_NONE)}
                                        data-why=${roleOff || undefined}
                                        data-note=${live.role || ROLE_NONE}
                                        disabled=${Boolean(roleOff)}
                                        onClick=${() => { onDone(); onLook("role"); }}>
                                    <span class="dkp-ico">${Icon.badge()}</span>
                                    <span class="dkp-grow">
                                        <span class="dkp-lbl">Role…</span>
                                        <span class=${`dkp-val${roleOff ? " why" : ""}`}>${roleOff || live.role || "not set"}</span>
                                    </span>
                                    <span class="dkp-chev">${Icon.chevron()}</span>
                                </button>
                            </li>
                            <li>
                                <button type="button" class="dkp-row"
                                        aria-label="Session messages…"
                                        title=${intentOff || "the first message and the message after a restart"}
                                        data-why=${intentOff || undefined}
                                        disabled=${Boolean(intentOff)}
                                        onClick=${() => { onDone(); onLook("intent"); }}>
                                    <span class="dkp-ico">${Icon.envelope()}</span>
                                    <span class="dkp-grow">
                                        <span class="dkp-lbl">Messages</span>
                                        <span class=${`dkp-val${intentOff ? " why" : ""}`}>${intentOff || "first & restart"}</span>
                                    </span>
                                    <span class="dkp-chev">${Icon.chevron()}</span>
                                </button>
                            </li>
                        </ul>
                    </div>
                </section>
            </div>

            ${(id || resume || branch) && html`
                <div class="dkp-cli">
                    ${id && html`
                        <button type="button" class="dkp-clibtn"
                                aria-label="Copy the session ID"
                                title="Copy the session ID"
                                onClick=${() => copyId(id, toast)}>
                            <span class="dkp-ico sm">${Icon.copy()}</span>
                            <span>Copy ID</span>
                            <code>${id.slice(0, 8)}</code>
                        </button>
                    `}
                    ${resume && html`
                        <button type="button" class="dkp-clibtn"
                                aria-label="Copy the resume command"
                                title=${resume}
                                onClick=${() => copyResume(resume, toast)}>
                            <span class="dkp-ico sm">${Icon.copy()}</span>
                            <span>Copy resume command</span>
                        </button>
                    `}
                    ${branch && html`<span class="dkp-branch" title=${branch}>${branch}</span>`}
                </div>
            `}
        </div>
    `;
}

// CardBar sits over the desktop panel only when opened from a session card or
// graph node: opening the conversation and jumping to the project's terminal.
function CardBar({ live, exec, card, onDone }) {
    const asleep = live.sleeping ? "sleeping" : "";
    const termOff = asleep || whyNot(exec, "term.start");
    const hasTerm = !live.outside && Boolean(card.onTerm);
    if (!card.onOpen && !hasTerm) return null;
    return html`
        <div class="dkp-cardbar" role="group" aria-label="Card navigation">
            ${card.onOpen && html`
                <button type="button" class="dkp-cardbtn"
                        aria-label="Open"
                        title="Open the conversation"
                        onClick=${() => { onDone(); card.onOpen(); }}>
                    <span class="dkp-ico sm">${Icon.feed()}</span>
                    <span>Open</span>
                </button>
            `}
            ${hasTerm && html`
                <button type="button" class="dkp-cardbtn"
                        aria-label="Terminal of the project"
                        title=${termOff || "the one typed into last, or a new one"}
                        data-why=${termOff || undefined}
                        disabled=${Boolean(termOff)}
                        onClick=${() => { onDone(); card.onTerm(); }}>
                    <span class="dkp-ico sm">${Icon.prompt()}</span>
                    <span>Project terminal</span>
                </button>
            `}
        </div>
    `;
}

// DeskOrCancel draws a control that ends or replaces the session, or the
// cancel in its place while what it does is being prepared.
function DeskOrCancel({ at, cancel, name, live, onDone, children }) {
    const run = useAction();
    if (!cancel || cancel.at !== at) return children;
    return html`
        <button type="button" class="dkp-act primary"
                aria-label=${cancel.label}
                title=${`${cancel.label} — ${cancel.off || cancel.note}`}
                data-why=${cancel.off || undefined}
                data-note=${cancel.note}
                disabled=${Boolean(cancel.off)}
                onClick=${() => { onDone(); cancelPreparation(run, { ...live, session: name }); }}>
            <span class="dkp-ico">${cancel.icon()}</span>
            <span>${cancel.label}</span>
        </button>
    `;
}

// DeskConvert puts the two other agents at the top of the Engine & host column.
function DeskConvert({ name, live, exec, snapshot, closing = "", restarting = "", onDone }) {
    const run = useAction();
    const busy = (live.sleeping ? "sleeping" : "") || closing || restarting || (live.restarting ? "The session is already restarting" : "");
    const hostOff = knows(exec, "session.convert") ? "" : whyNot(exec, "session.convert");
    const info = convertTargets(live, snapshot, busy || hostOff);
    const unavailable = info.sessionWhy
        ? info.sessionWhy
        : info.targets.filter((t) => t.off).map((t) => `${t.label}: ${t.off}`).join(" · ");
    return html`
        <div class="dkp-conv toolconvert">
            <span class="dkp-conv-lbl toollabel">Convert to</span>
            <div class="dkp-conv-grid convertsegs" role="group" aria-label="Convert session target agent">
                ${info.targets.map((t) => {
                    const AgIcon = AGENT_ICONS[t.value] || Icon.refresh;
                    return html`
                        <button type="button" key=${t.value} class="convertseg dkp-pill" data-target=${t.value}
                                aria-label=${`Convert to ${t.label}`}
                                data-why=${t.off || undefined}
                                disabled=${Boolean(t.off)} title=${t.off ? `Convert to ${t.label} — ${t.off}` : `Convert to ${t.label}`}
                                onClick=${() => { onDone(); run("session.convert", name, { agent: t.value }); }}>
                            <span class=${`dkp-ico sm ag-${t.value}`}>${AgIcon()}</span>
                            <span>${t.label}</span>
                        </button>
                    `;
                })}
            </div>
            ${unavailable && html`<span class="toolnote why">${unavailable}</span>`}
        </div>
    `;
}

// DeskHost renders transport movement (including the optional window checkbox on
// stream -> tmux), the tmux host window button, and Claude's Remote Control.
function DeskHost({ name, live, exec, snapshot, sides, win, way, work, lost, claude, run, onDone, onWindow }) {
    const [withWindow, setWithWindow] = useState(false);
    const asleep = live.sleeping ? "sleeping" : "";
    const whereHost = (nodeOf(name) && nodeOf(name).name) || hostLabel();
    const stream = live.transport === "stream";
    const to = sides && sides.moves;
    const stopped = lost || stops(work);
    const moveWhy = asleep || (sides && sides.why) || "";
    const moveOff = Boolean(moveWhy);
    const windowWhy = whyNot(exec, "window.open");
    const goMove = () => {
        onDone();
        if (to === "console" && withWindow) {
            windowOf({ name, live, work, exec, win, way, run }).press();
            return;
        }
        moveSession({ run, exec, name, to, work, lost: stopped });
    };

    const winInfo = !stream ? windowOf({ name, live, work, exec, win, way, run, onChange: onWindow }) : null;
    const winWhy = winInfo ? (asleep || winInfo.why) : "";
    const winState = win.kind === "open" ? "open" : win.kind === "unknown" ? "" : "closed";

    return html`
        <div class="dkp-host">
            ${to
                ? html`
                    <div class="toolmove dkp-move">
                        <div class="toolline dkp-item">
                            <span class="dkp-ico">${stream ? Icon.pin() : Icon.terminal()}</span>
                            <span class="dkp-grow">
                                <span class="dkp-lbl toollabel">${stream ? "On the stream" : "In tmux"}</span>
                            </span>
                            <button type="button" class="dkp-mini toolgo"
                                    aria-label=${to === "console" ? "Move to tmux" : "Move to the stream"}
                                    title=${moveWhy || (to === "console" ? "Move to tmux" : "Move to the stream")}
                                    data-why=${moveWhy || undefined}
                                    disabled=${moveOff} onClick=${goMove}>
                                ${to === "console" ? "Move to tmux" : "Move to the stream"}
                            </button>
                        </div>
                        ${to === "console" && html`
                            <label class=${`toolcheck dkp-check${windowWhy ? " off" : ""}`} title=${windowWhy || undefined}>
                                <input type="checkbox" checked=${withWindow} disabled=${moveOff || Boolean(windowWhy)}
                                       onChange=${(e) => setWithWindow(e.target.checked)} />
                                <span>Open a window on ${whereHost} after the move</span>
                            </label>
                        `}
                        ${moveOff && html`<span class="toolnote why">Not now: ${moveWhy}</span>`}
                        ${stopped && html`<span class="toolnote stops">Stops ${stopped} — they do not come back after the move</span>`}
                    </div>
                `
                : html`
                    <div class="toolline dkp-item">
                        <span class="dkp-ico">${stream ? Icon.pin() : Icon.terminal()}</span>
                        <span class="dkp-grow">
                            <span class="dkp-lbl toollabel">${stream ? "On the stream" : "In tmux"}</span>
                            ${!stream && win.kind === "open" && html`<span class="dkp-val">window open</span>`}
                        </span>
                    </div>
                `}

            ${winInfo && !winInfo.moves && html`
                <div class="toolline dkp-item">
                    <span class="dkp-ico">${Icon.monitor()}</span>
                    <span class="dkp-grow">
                        <span class="dkp-lbl toollabel">Window on ${whereHost}</span>
                        <span class=${`dkp-val toolnote${winWhy ? " why" : ""}`}>${winWhy || winState}</span>
                    </span>
                    <button type="button" class="dkp-mini toolbtn"
                            aria-label=${`Window on ${whereHost} — ${winInfo.open ? "Close" : "Open"}`}
                            title=${winWhy || winState}
                            data-why=${winWhy || undefined}
                            disabled=${Boolean(winWhy)}
                            onClick=${() => { onDone(); winInfo.press(); }}>
                        ${winInfo.open ? "Close" : "Open"}
                    </button>
                </div>
            `}

            ${claude && html`<${DeskRemote} name=${name} live=${live} exec=${exec} snapshot=${snapshot} />`}
        </div>
    `;
}

// DeskRemote is Claude's Remote Control switch and live claude.ai link.
// Mounted only for Claude so Codex and Gemini never run remote-bridge checks.
function DeskRemote({ name, live, exec, snapshot }) {
    const rc = useRemote({ name, live, exec, snapshot });
    const asleep = live.sleeping ? "sleeping" : "";
    const where = live.remote ? live.remote.replace(/^https:\/\//, "") : "";
    const note = asleep || (rc.contour
        ? `not available: contour ${rc.contour} signs in with an account of its own`
        : rc.why || (rc.shown ? `on${where ? ` · ${where}` : ""}` : "off"));
    const rcOff = Boolean(asleep) || rc.off;
    return html`
        <div class="toolline dkp-item">
            <span class="dkp-ico">${Icon.remote()}</span>
            <span class="dkp-grow">
                <span class="dkp-lbl toollabel">Remote Control</span>
                <span class=${`dkp-val toolnote${asleep || rc.why ? " why" : rc.shown ? " on" : ""}`} title=${note}>${note}</span>
            </span>
            ${!rc.contour && !rc.bridge && html`
                <button type="button" class="dkp-mini toolbtn"
                        aria-label=${rc.shown ? "Turn Remote Control off" : "Turn Remote Control on"}
                        title=${note}
                        data-why=${asleep || rc.why || undefined}
                        disabled=${rcOff} aria-pressed=${rc.shown}
                        onClick=${rc.press}>
                    ${rc.shown ? "Turn off" : "Turn on"}
                </button>
            `}
        </div>
        ${!asleep && rc.shown && live.remote && html`
            <a class="dkp-row toolrow" href=${live.remote} target="_blank" rel="noopener">
                <span class="dkp-ico">${Icon.globe()}</span>
                <span class="dkp-grow"><span class="dkp-lbl toollabel">Open in claude.ai</span></span>
                <span class="dkp-chev">${Icon.chevron()}</span>
            </a>
        `}
    `;
}

// OutsidePanel keeps the compact single-column view for sessions the panel did
// not start: copy helpers, read-only metadata for Claude, and Close for Gemini.
function OutsidePanel({ name, live, exec, snapshot, cwd, closing, restarting, card, onDone, onLook }) {
    const run = useAction();
    const codex = isCodex(live);
    const agy = isAgy(live);
    const keep = codex || agy ? ["id", "resume"] : null;
    const closeWhy = closing || restarting || (knows(exec, "session.close") ? "" : whyNot(exec, "session.close"));
    return html`
        <div class="cmdsheet tools dkpanel dkp-compact">
            ${card && card.onOpen && html`<${CardBar} live=${live} exec=${exec} card=${card} onDone=${onDone} />`}
            <section class="toolsec">
                <div class="cmdsechead"><span>Where it lives</span></div>
                <ul class="mcplist toollist"><${PlaceLine} label="Outside the panel" note=${outsideNote(live)} /></ul>
            </section>
            <section class="toolsec">
                <div class="cmdsechead"><span>Session</span></div>
                <ul class="mcplist toollist">
                    <${SessionLines} name=${name} live=${live} exec=${exec} snapshot=${snapshot} cwd=${cwd}
                                     keep=${keep} onDone=${onDone} onLook=${onLook} />
                </ul>
            </section>
            ${agy && !live.home && html`
                <section class="toolsec toolend">
                    <ul class="mcplist toollist">
                        <${ToolRow} icon=${Icon.stop} stop label="Close the session" off=${closeWhy} note=${AGY_OUTSIDE_CLOSE}
                                    onPress=${() => { onDone(); run("session.close", name, {}); }} />
                    </ul>
                </section>
            `}
        </div>
    `;
}
