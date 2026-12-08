// The tools of a session. What is done to it answers three questions: where
// it lives (the stream or tmux, the window on the host, the move
// between them with what stops on the way), Remote Control, and the session
// itself (its name and role, what it runs on, how to find it again, how it
// ends). The sections fill the sheet behind the header's button on a phone.
// Every line says in words why it cannot be done, when it cannot.

import { useState } from "preact/hooks";

import { BackgroundActions } from "./claudebg.js";
import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { useToast } from "../../ui/toasts.js";
import { useAction } from "../../actions/gate.js";
import { closeParams, convertTargets, hostLabel } from "../../actions/registry.js";
import { knows, whyNot } from "../../exec.js";
import { share, tokens } from "../../format.js";
import { claudeResetWhy, isAgy, isCodex } from "../../agent.js";
import { copyText } from "./copy.js";
import { shortPath } from "./head.js";
import { useRemote } from "./remote.js";
import { intentWhy } from "./intent.js";
import { roleWhy } from "./role.js";
import { PARENT_LABEL, PARENT_NOTE, parentWhy } from "./parent.js";
import { moveSession, stops } from "./switch.js";
import { openedBy, outsideNote } from "../sessions/kin.js";
import { pinGroup } from "../sessions/controls.js";
import { sessionPauseWhy } from "../sessions/pause.js";
import { pinOf } from "../sessions/pin.js";
import { windowOf } from "./window.js";

// MoreButton opens the tools of the session from the header on a phone.
export function MoreButton({ onOpen }) {
    return html`
        <button class="pmore" type="button" aria-label="tools of the session" onClick=${onOpen}>
            ${Icon.more()}
        </button>
    `;
}

// SessionTools fills the sheet on a phone and the drop-down panel on a wide
// screen: who the session is and where it works, finding in its conversation,
// what to look at it with, then the sections of what is done to it, which are
// its agent's own. When panel is true the desktop header already carries the
// session's identity, path, context and view tabs, so the drop-down renders
// the sections directly from the same component.
export function SessionTools(props) {
    const { name, live, archive, pct, spent, cwd, view, sides, sections: Sections = SessionSections,
        onFind, onPick, onDone, exec, snapshot, card = null, panel = false } = props;
    const toast = useToast();
    const where = cwd ? shortPath(cwd) : "";
    const body = live
        ? html`<${Sections} ...${props} />`
        : archive && html`<p class="cmdnote">The conversation is closed: it can be resumed from the history.</p>`;
    if (panel) {
        return html`
            <div class="cmdsheet tools dkpanel">
                ${live && card && html`<${CardSection} live=${live} exec=${exec} snapshot=${snapshot} card=${card} onDone=${onDone} />`}
                ${body}
            </div>
        `;
    }
    return html`
        <div class="cmdsheet tools">
            <div class="shead cmdtitle">
                <span class="cmdhead toolname">${name}</span>
            </div>
            ${where && html`
                <div class="toolpath">
                    <span class="toolwhere">${where}</span>
                    <button class="cmdcopy" type="button" aria-label="copy the directory of the session"
                            onClick=${() => copyText(cwd, toast, "Copied", "the directory")}>${Icon.copy()}</button>
                </div>
            `}
            <ul class="cmdrows mcpfacts">${facts(live, pct, spent)}</ul>
            <ul class="mcplist toollist">
                ${onFind && html`
                    <li><button type="button" class="mcprow toolrow" onClick=${onFind}>
                        <span class="toolicon">${Icon.search()}</span>
                        <span class="toollabel">Find in the conversation</span>
                    </button></li>
                `}
                ${live && sides.pair && html`<${Watch} view=${view} note=${sides.tip} onPick=${onPick} />`}
            </ul>
            ${body}
        </div>
    `;
}

// facts is what the sheet knows of how much the session took: the context of
// a live one, the peak of a closed one, and what a closed thread of codex
// spent (spent is null for any other) — the archive of codex keeps no fill.
function facts(live, pct, spent) {
    if (!live && spent != null) {
        return spent ? html`<li><span class="cmdname">Spent</span><span class="cmdtok">${spent}</span></li>` : null;
    }
    if (live) {
        const of = live.limit ? ` of ${tokens(live.limit)}` : "";
        return html`
            <li><span class="cmdname">Context</span>
                <span class="cmdtok">${pct == null ? "—" : share(pct)}${live.tokens ? ` · ${tokens(live.tokens)}${of}` : ""}</span></li>
        `;
    }
    return html`
        <li><span class="cmdname">Context peak</span><span class="cmdtok">${pct == null ? "—" : share(pct)}</span></li>
    `;
}

// Watch picks what this session is watched with on this device. Nothing
// moves: the session stays where it lives.
function Watch({ view, note, onPick }) {
    const one = (id, label, icon) => html`
        <button type="button" class=${`toolseg${view === id ? " on" : ""}`} aria-pressed=${view === id}
                onClick=${() => onPick(id)}>${icon()}<span>${label}</span></button>
    `;
    return html`
        <li class="toolline">
            <span class="toolicon">${Icon.feed()}</span>
            <span class="toolbody">
                <span class="toollabel">Watch with</span>
                ${note && html`<span class="toolnote">${note}</span>`}
            </span>
            <span class="toolsegs" role="group" aria-label="what to watch the session with">
                ${one("feed", "Feed", Icon.feed)}
                ${one("term", "Terminal", Icon.terminal)}
            </span>
        </li>
    `;
}

// CardSection holds the actions that belong to a session card or graph node
// rather than an open conversation header: opening the conversation, jumping
// to the project's terminal, pinning the group and pausing or continuing it.
function CardSection({ live, exec, snapshot, card, onDone }) {
    const run = useAction();
    const asleep = live.sleeping ? "sleeping" : "";
    const sessions = (snapshot && snapshot.sessions) || [live];
    const pin = !live.outside ? pinOf(live, sessions, card.wait) : null;
    const pinOff = pin ? (asleep || pin.why || (knows(exec, "session.pin") ? "" : whyNot(exec, "session.pin"))) : "";
    const project = live.project && live.project.id ? live.project : null;
    const pauseWhy = !live.outside ? sessionPauseWhy(live, project, exec) : "";
    return html`
        <section class="toolsec">
            <ul class="mcplist toollist">
                ${card.onOpen && html`
                    <${ToolRow} icon=${Icon.feed} label="Open" note="open the conversation"
                                onPress=${() => { onDone(); card.onOpen(); }} />
                `}
                ${!live.outside && card.onTerm && html`
                    <${ToolRow} icon=${Icon.prompt} label="Terminal of the project"
                                note="the one typed into last, or a new one"
                                off=${asleep || whyNot(exec, "term.start")}
                                onPress=${() => { onDone(); card.onTerm(); }} />
                `}
                ${pin && html`
                    <${ToolRow} icon=${Icon.thumbtack} label=${pin.label} note=${pin.tip}
                                off=${pinOff}
                                onPress=${() => { onDone(); pinGroup(run, pin); }} />
                `}
                ${!live.outside && card.onPause && html`
                    <${ToolRow} icon=${live.pauseAlarm ? Icon.play : Icon.pause}
                                label=${live.pauseAlarm ? "Continue now" : "Pause…"}
                                note=${live.pauseAlarm ? "before its pause ends" : "pick its end on the dial, then confirm below"}
                                off=${pauseWhy}
                                onPress=${(event) => { card.onPause(event); onDone(); }} />
                `}
            </ul>
        </section>
    `;
}

// SessionSections lists what is done to a live session. Every press that asks
// for a confirmation puts the list down first: the confirmation is a sheet of
// its own, and two layers over the run fight for the way back.
export function SessionSections({ name, live, exec, snapshot, cwd, sides = {}, win = { kind: "none" }, way = { to: "" },
    work, lost = "", closing = "", restarting = "", card = null, onDone, onWindow, onLook, onTerm }) {
    const run = useAction();
    // A claude the panel did not start is only read: it has no side to move
    // from, no window, no bridge, and the panel does not end what it did not
    // begin.
    if (live.transport === "bg") return html`<${BackgroundActions} live=${live} exec=${exec} onTerm=${onTerm} />`;
    if (live.outside) {
        return html`
            <section class="toolsec">
                <div class="cmdsechead"><span>Where it lives</span></div>
                <ul class="mcplist toollist"><${Place} live=${live} win=${win} /></ul>
            </section>
            <section class="toolsec">
                <div class="cmdsechead"><span>Session</span></div>
                <ul class="mcplist toollist">
                    <${SessionLines} name=${name} live=${live} exec=${exec} snapshot=${snapshot} cwd=${cwd}
                                     onDone=${onDone} onLook=${onLook} />
                </ul>
            </section>
        `;
    }
    const moveTo = !live.sleeping && way && way.pending && card
        ? (live.transport === "stream" ? "console" : "stream")
        : sides.moves;
    const moveSides = !live.sleeping && way && way.pending && card
        ? { ...sides, moves: moveTo, why: way.reason }
        : sides;
    return html`
        <section class="toolsec">
            <div class="cmdsechead"><span>Where it lives</span></div>
            <ul class="mcplist toollist">
                <${Place} live=${live} win=${win} />
                <${WindowLine} name=${name} live=${live} work=${work} exec=${exec} win=${win} way=${way}
                               run=${run} onDone=${onDone} onChange=${onWindow} />
            </ul>
            ${moveSides.moves && html`<${Move} name=${name} live=${live} exec=${exec} sides=${moveSides} work=${work}
                                               lost=${lost} win=${win} way=${way} run=${run} onDone=${onDone} />`}
        </section>
        <section class="toolsec">
            <div class="cmdsechead"><span>Remote Control</span></div>
            <ul class="mcplist toollist">
                <${RemoteLine} name=${name} live=${live} exec=${exec} snapshot=${snapshot} />
            </ul>
        </section>
        <section class="toolsec">
            <div class="cmdsechead"><span>Session</span></div>
            <ul class="mcplist toollist">
                <${SessionLines} name=${name} live=${live} exec=${exec} snapshot=${snapshot} cwd=${cwd}
                                 onDone=${onDone} onLook=${onLook} />
            </ul>
        </section>
        <section class="toolsec toolend">
            <ul class="mcplist toollist">
                <${ResetLine} name=${name} live=${live} exec=${exec} closing=${closing} restarting=${restarting}
                              run=${run} onDone=${onDone} />
                <${ConvertLine} name=${name} live=${live} exec=${exec} snapshot=${snapshot}
                                closing=${closing} restarting=${restarting} onDone=${onDone} />
                <${EndLine} name=${name} live=${live} exec=${exec} snapshot=${snapshot} work=${work} lost=${lost}
                            closing=${closing} restarting=${restarting} card=${card} run=${run} onDone=${onDone} />
            </ul>
        </section>
    `;
}

// Place says where the session lives now.
function Place({ live, win }) {
    const stream = live.transport === "stream";
    const note = live.outside ? outsideNote(live)
        : stream ? `claude -p held by the panel: no terminal and no window on ${hostLabel()}`
        : `a terminal on ${hostLabel()}${win.kind === "open" ? " · a window shows it" : ""}`;
    const label = live.outside ? "Outside the panel" : stream ? "On the stream" : "In tmux";
    return html`<${PlaceLine} label=${label} note=${note} />`;
}

// PlaceLine is the line that says where a session lives, in its agent's words.
export function PlaceLine({ label, note }) {
    return html`
        <li class="toolline">
            <span class="toolicon">${Icon.pin()}</span>
            <span class="toolbody">
                <span class="toollabel">${label}</span>
                <span class="toolnote">${note}</span>
            </span>
        </li>
    `;
}

// WindowLine opens and closes the window on the host. A session on the
// stream has no window of its own: that way goes through the move.
export function WindowLine({ name, live, work, exec, win, way, run, onDone, onChange }) {
    const it = windowOf({ name, live, work, exec, win, way, run, onChange });
    if (it.moves || live.transport === "stream") return null;
    const why = (live.sleeping ? "sleeping" : "") || it.why;
    const state = win.kind === "open" ? "open" : win.kind === "unknown" ? "" : "closed";
    return html`
        <li class="toolline">
            <span class="toolicon">${Icon.monitor()}</span>
            <span class="toolbody">
                <span class="toollabel">Window on ${hostLabel()}</span>
                <span class=${`toolnote${why ? " why" : ""}`}>${why || state}</span>
            </span>
            <button type="button" class="btn toolbtn" disabled=${Boolean(why)}
                    onClick=${() => { onDone(); it.press(); }}>${it.open ? "Close" : "Open"}</button>
        </li>
    `;
}

// RemoteLine is the bridge to the Claude app and claude.ai. Where the contour
// signs in with an account of its own the bridge would open where the phone
// does not look, and a session on a token has none at all: there is nothing
// to press — the line says so instead.
export function RemoteLine({ name, live, exec, snapshot }) {
    const rc = useRemote({ name, live, exec, snapshot });
    const asleep = live.sleeping ? "sleeping" : "";
    const where = live.remote ? live.remote.replace(/^https:\/\//, "") : "";
    const note = asleep || (rc.contour
        ? `not available: contour ${rc.contour} signs in with an account of its own`
        : rc.why || (rc.shown ? `on${where ? ` · ${where}` : ""}` : "off"));
    return html`
        <li class="toolline">
            <span class="toolicon">${Icon.remote()}</span>
            <span class="toolbody">
                <span class="toollabel">Remote Control</span>
                <span class=${`toolnote${asleep || rc.why ? " why" : rc.shown ? " on" : ""}`}>${note}</span>
            </span>
            ${!rc.contour && !rc.bridge && html`
                <button type="button" class="btn toolbtn" disabled=${Boolean(asleep) || rc.off} aria-pressed=${rc.shown}
                        onClick=${rc.press}>${rc.shown ? "Turn off" : "Turn on"}</button>
            `}
        </li>
        ${!asleep && rc.shown && live.remote && html`
            <li><a class="mcprow toolrow" href=${live.remote} target="_blank" rel="noopener">
                <span class="toolicon">${Icon.globe()}</span>
                <span class="toollabel">Open in claude.ai</span>
                <span class="crgo">${Icon.chevron()}</span>
            </a></li>
        `}
    `;
}

// ToolRow is a line of the tools that does something on a press: its icon,
// what it does, and under it a note, or why it cannot be done when it cannot.
// A note of the person's own words is clamped to two lines.
export function ToolRow({ icon, label, note = "", aside = "", off = "", stop = false, more = false, clamp = false, onPress }) {
    return html`
        <li><button type="button" class=${`mcprow toolrow${stop ? " toolstop" : ""}`} disabled=${Boolean(off)} onClick=${onPress}>
            <span class="toolicon">${icon()}</span>
            <span class="toolbody">
                <span class="toollabel">${label}</span>
                ${(off || note) && html`<span class=${`toolnote${off ? " why" : clamp ? " clamp" : ""}`}>${off || note}</span>`}
            </span>
            ${aside && html`<span class="toolaside">${aside}</span>`}
            ${more && html`<span class="crgo">${Icon.chevron()}</span>`}
        </button></li>
    `;
}

// copyId copies the id a session is found again by.
export function copyId(id, toast) {
    return copyText(id, toast, "Copied", "Session ID");
}

// resumeOf is the command that brings a conversation of claude back in a
// terminal: in its directory, by its id; nothing without an id.
export function resumeOf(id, cwd) {
    return id ? `${cwd ? `cd ${cwd} && ` : ""}claude --resume ${id}` : "";
}

// The browser cannot infer the host's home from a path ending in .codex.
// Keep an explicit home unless the snapshot identifies it as the default.
export function codexResumeOf(row, snapshot) {
    if (!row.sessionId) return "";
    const contour = snapshot?.profileMap?.find((c) => (row.contour != null && c.id === row.contour)
        || (row.profile && c.profile === row.profile));
    const home = row.codexHome || contour?.codexHome || "";
    const personal = snapshot?.host?.home ? `${snapshot.host.home}/.codex` : "~/.codex";
    const env = home && home !== personal && home !== "~/.codex" ? `CODEX_HOME=${shellPath(home)} ` : "";
    return `${row.cwd ? `cd ${shellPath(row.cwd)} && ` : ""}${env}codex resume ${shellWord(row.sessionId)}`;
}

// agyResumeOf is the command that resumes a Gemini conversation in a terminal,
// naming its --gemini_dir whenever it lives outside ~/.gemini.
export function agyResumeOf(row, snapshot) {
    if (!row.sessionId) return "";
    const home = row.agyHome || "";
    const personal = snapshot?.host?.home ? `${snapshot.host.home}/.gemini` : "~/.gemini";
    const dir = home && home !== personal && home !== "~/.gemini" ? `--gemini_dir=${shellPath(home)} ` : "";
    return `${row.cwd ? `cd ${shellPath(row.cwd)} && ` : ""}agy ${dir}--conversation ${shellWord(row.sessionId)}`;
}

function shellPath(path) {
    return path.startsWith("~/") ? `"$HOME"/${shellWord(path.slice(2))}` : shellWord(path);
}

function shellWord(word) {
    return /^[a-zA-Z0-9_./:@%+=,-]+$/.test(word) ? word : `'${word.replace(/'/g, "'\\''")}'`;
}

// copyResume copies that command.
export function copyResume(command, toast) {
    return copyText(command, toast, "Copied", "the resume command");
}

// renameWhy says why the session cannot be renamed from the panel, or
// nothing when it can: only a session the panel holds on the stream is.
export function renameWhy(live, exec) {
    if (live.outside) return "the panel did not start this session and cannot rename it";
    if (live.transport !== "stream") return "a session in tmux is renamed on its own screen, /rename with keys";
    return knows(exec, "session.rename") ? "" : whyNot(exec, "session.rename");
}

// DETACH says what taking a session from under its parent does, on the item
// of the menu and on the line of the tools alike.
export const DETACH = "the session stands on its own in the list; its conversation goes on as it is";

// detach takes a live session from under the session it stands under.
export function detach(run, name) {
    return run("session.detach", name, {});
}

// detachWhy says why the session cannot be taken from under its parent now,
// or nothing when it can.
export function detachWhy(exec) {
    return knows(exec, "session.detach") ? "" : whyNot(exec, "session.detach");
}

// ROLE_NONE is what the line of the role says while the session has none.
export const ROLE_NONE = "none: a sentence that tells this session from the others of its repository";

// sessionItems lists what is done to a live session itself — its name, its
// role and messages, what it reports of itself, how it is found again and
// whom it stands under — for the lines of its tools and the items of its pie
// alike. An item opens a sheet of its own (look), does what it does at once
// (act) or copies (copy); one that cannot be done now says why (off). A
// thread of codex is named from the thread and reports nothing of claude's;
// a session the panel did not start stands under nobody.
export function sessionItems({ name, live, exec, snapshot, cwd = "", run, toast }) {
    const codex = isCodex(live);
    const agy = isAgy(live);
    const asleep = live.sleeping ? "sleeping" : "";
    const id = live.sessionId || "";
    const resume = codex ? codexResumeOf(live, snapshot) : agy ? agyResumeOf(live, snapshot) : resumeOf(id, cwd);
    const parent = openedBy(live);
    return [
        !codex && { key: "rename", icon: Icon.pencil, label: "Rename…", off: asleep || renameWhy(live, exec), look: "rename" },
        { key: "role", icon: Icon.badge, label: "Role…", note: live.role || ROLE_NONE, clamp: true, off: asleep || roleWhy(exec), look: "role" },
        { key: "intent", icon: Icon.pencil, label: "Session messages…", note: "the first message and the message after a restart",
          off: asleep || intentWhy(exec), look: "intent" },
        !codex && !agy && { key: "status", icon: Icon.info, label: "Session info", note: "the model, the context, the tokens in and out",
                            aside: "/status", off: asleep, look: "status" },
        id && { key: "id", icon: Icon.copy, label: "Copy the session ID", aside: id.slice(0, 8), copy: () => copyId(id, toast) },
        resume && { key: "resume", icon: Icon.copy, label: "Copy the resume command",
                    note: codex || agy ? resume : `claude --resume ${id.slice(0, 8)}…`, copy: () => copyResume(resume, toast) },
        parent && { key: "detach", icon: Icon.flow, label: "Detach from parent", note: `under ${parent} · ${DETACH}`,
                    off: asleep || detachWhy(exec), act: () => detach(run, name) },
        !live.outside && { key: "parent", icon: Icon.flow, label: PARENT_LABEL, note: PARENT_NOTE, more: true,
                           off: asleep || parentWhy(exec, live, snapshot), look: "parent" },
    ].filter(Boolean);
}

// SessionLines are the lines of what sessionItems lists, those of keep where
// it is given. A line that opens a sheet or acts puts the tools down first; a
// copy leaves them open.
export function SessionLines({ name, live, exec, snapshot, cwd, keep = null, onDone, onLook }) {
    const run = useAction();
    const toast = useToast();
    const press = (it) => {
        if (it.copy) {
            it.copy();
            return;
        }
        onDone();
        if (it.look) onLook(it.look);
        else it.act();
    };
    return sessionItems({ name, live, exec, snapshot, cwd, run, toast })
        .filter((it) => !keep || keep.includes(it.key))
        .map((it) => html`<${ToolRow} key=${it.key} icon=${it.icon} label=${it.label} note=${it.note || ""} aside=${it.aside || ""}
                                      off=${it.off || ""} clamp=${Boolean(it.clamp)} more=${Boolean(it.more)}
                                      onPress=${() => press(it)} />`);
}

// ResetLine clears the session's context with a handoff inside the same process.
function ResetLine({ name, live, exec, closing = "", restarting = "", run, onDone }) {
    const why = (live.sleeping ? "sleeping" : "")
        || claudeResetWhy(live)
        || restarting || closing
        || (live.restarting ? "The session is already restarting" : "")
        || (knows(exec, "session.reset") ? "" : whyNot(exec, "session.reset"));
    return html`
        <${ToolRow} icon=${Icon.resume} label="Reset context"
                    note="save a handoff, wait for readiness, then clear context in the same process" off=${why}
                    onPress=${() => { onDone(); run("session.reset", name, {}); }} />
    `;
}

// ConvertLine switches a live session to another agent through the save-ready
// cycle. Each unavailable target stays disabled with the reason shown.
export function ConvertLine({ name, live, exec, snapshot, closing = "", restarting = "", onDone }) {
    const run = useAction();
    const busy = (live.sleeping ? "sleeping" : "") || closing || restarting || (live.restarting ? "The session is already restarting" : "");
    const hostOff = knows(exec, "session.convert") ? "" : whyNot(exec, "session.convert");
    const info = convertTargets(live, snapshot, busy || hostOff);
    const unavailable = info.sessionWhy
        ? info.sessionWhy
        : info.targets.filter((t) => t.off).map((t) => `${t.label}: ${t.off}`).join(" · ");
    return html`
        <li class="toolline toolconvert">
            <span class="toolicon">${Icon.refresh()}</span>
            <span class="toolbody">
                <span class="toollabel">Convert session</span>
                <span class=${`toolnote${unavailable ? " why" : ""}`}>
                    ${unavailable || "Save a handoff and switch this session to another agent"}
                </span>
            </span>
            <span class="convertsegs" role="group" aria-label="Convert session target agent">
                ${info.targets.map((t) => html`
                    <button type="button" key=${t.value} class="convertseg" data-target=${t.value}
                            disabled=${Boolean(t.off)} title=${t.off || `Convert to ${t.label}`}
                            onClick=${() => { onDone(); run("session.convert", name, { agent: t.value }); }}>
                        <span>${t.label}</span>
                    </button>
                `)}
            </span>
        </li>
    `;
}

// EndLine ends the session: a session of its own home starts over, any other
// closes and leaves its conversation to the history. On a card or graph node
// there is no composer stop button and any managed session can restart from
// scratch, while the home session never offers close.
function EndLine({ name, live, exec, snapshot, work, lost = "", closing = "", restarting = "", card = null, run, onDone }) {
    const stopped = lost || stops(work);
    const asleep = live.sleeping ? "sleeping" : "";
    const restartNote = "the conversation ends and a new one starts with an empty context";
    const closeNote = "the process ends; the conversation stays in the history";
    if (card) {
        const stopWhy = asleep || (knows(exec, "session.stop") ? "" : whyNot(exec, "session.stop"));
        const restartWhy = asleep || restarting || closing
            || (live.restarting ? "The session is already restarting" : "")
            || (knows(exec, "session.restart") ? "" : whyNot(exec, "session.restart"));
        const closeWhy = closing || restarting || (knows(exec, "session.close") ? "" : whyNot(exec, "session.close"));
        return html`
            ${live.status === "busy" && html`
                <${ToolRow} icon=${Icon.stopsquare} stop label="Stop the turn"
                            note="interrupt the answer and drop the queue" off=${stopWhy}
                            onPress=${() => { onDone(); run("session.stop", name, {}); }} />
            `}
            <${ToolRow} icon=${Icon.refresh} stop label="Restart the session"
                        note=${stopped ? `stops ${stopped} · ${restartNote}` : restartNote} off=${restartWhy}
                        onPress=${() => { onDone(); run("session.restart", name, {}); }} />
            ${!live.home && html`
                <${ToolRow} icon=${Icon.stop} stop label="Close the session"
                            note=${stopped ? `stops ${stopped} · ${closeNote}` : closeNote} off=${closeWhy}
                            onPress=${() => { onDone(); run("session.close", name, closeParams(live, snapshot)); }} />
            `}
        `;
    }
    const kind = live.home ? "session.restart" : "session.close";
    const why = (live.home ? asleep : "") || closing || restarting || (knows(exec, kind) ? "" : whyNot(exec, kind));
    const note = live.home ? restartNote : closeNote;
    return html`
        <${ToolRow} icon=${live.home ? Icon.refresh : Icon.stop} stop
                    label=${live.home ? "Restart the session" : "Close the session"}
                    note=${stopped ? `stops ${stopped} · ${note}` : note} off=${why}
                    onPress=${() => { onDone(); run(kind, name, kind === "session.close" ? closeParams(live, snapshot) : {}); }} />
    `;
}

// Move takes the session to the other place it can live in: the process
// closes and the conversation is resumed there. What runs inside the process
// ends with it, and the line names it before the press, not after. A window on
// the host comes with a move to tmux, or not at all: on the stream there is
// nothing for it to show.
export function Move({ name, live, exec, sides, work, lost = "", win, way, run, onDone }) {
    const [withWindow, setWithWindow] = useState(false);
    const to = sides.moves;
    const stopped = lost || stops(work);
    const why = (live.sleeping ? "sleeping" : "") || sides.why;
    const off = Boolean(why);
    const windowWhy = whyNot(exec, "window.open");
    const go = () => {
        onDone();
        if (to === "console" && withWindow) {
            windowOf({ name, live, work, exec, win, way, run }).press();
            return;
        }
        moveSession({ run, exec, name, to, work, lost: stopped });
    };
    return html`
        <div class="toolmove">
            <button type="button" class="btn toolgo" disabled=${off} onClick=${go}>
                ${Icon.exit()}<span>${to === "console" ? "Move to tmux" : "Move to the stream"}</span>
            </button>
            ${to === "console" && html`
                <label class=${`toolcheck${windowWhy ? " off" : ""}`} title=${windowWhy || undefined}>
                    <input type="checkbox" checked=${withWindow} disabled=${off || Boolean(windowWhy)}
                           onChange=${(e) => setWithWindow(e.target.checked)} />
                    <span>Open a window on ${hostLabel()} after the move</span>
                </label>
            `}
            ${off && html`<span class="toolnote why">Not now: ${why}</span>`}
            ${stopped && html`<span class="toolnote stops">Stops ${stopped} — they do not come back after the move</span>`}
        </div>
    `;
}

// ViewTabs is what the wide screen looks at the conversation with: the feed,
// the terminal. A view never moves the session: a
// session in tmux is watched either way and stays where it is, and the
// terminal of a session on the stream is tmux, reached only by a move — its tab
// opens the session panel on the move instead, and is marked for it.
export function ViewTabs({ view, sides, canTerm, onView, onMove }) {
    const moving = (id) => id !== sides.view && !sides.pair && Boolean(sides.moves);
    const tab = (id, label, press, shown = true) => shown && html`
        <button type="button" class=${`dktab${view === id ? " on" : ""}${moving(id) ? " moves" : ""}`}
                aria-pressed=${view === id}
                data-tip=${moving(id)
                    ? "The session is on the stream: move it to tmux first"
                    : (id !== view && sides.tip) || undefined}
                onClick=${press}>${label}${moving(id) ? html`<span class="dktabgo" aria-hidden="true">⇢</span>` : ""}</button>
    `;
    // The view already shown is no choice: pressing it keeps nothing for the
    // session.
    const pick = (id) => () => (moving(id) ? onMove() : id !== view && onView(id));
    return html`
        <span class="dktabs" role="group" aria-label="what to look at the conversation with">
            ${tab("feed", "Feed", pick("feed"))}
            ${tab("term", "Terminal", pick("term"), canTerm || sides.moves === "console")}
        </span>
    `;
}
