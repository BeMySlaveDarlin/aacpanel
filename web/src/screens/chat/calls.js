// The calls sheet: the run of one badge as a list, and one call in full.

import { useContext, useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { BackHead, useBackClose } from "../../ui/back.js";
import { FileCard, fileOfCall } from "./files.js";
import { saverOf } from "./look.js";
import { Icon } from "../../ui/icons.js";
import { idParam } from "./api.js";
import { Shots, shotSrc, Thumb } from "./shots.js";
import { countCalls, kindIcon, shortTokens, stampText, tokenWord, turnLeft, turnTook } from "./labels.js";
import { aims, inForeground, ToBackground } from "./tobg.js";
import { MenuItem, MenuList, useHoldMenu } from "../../ui/menu.js";
import { useToast } from "../../ui/toasts.js";
import { copyText } from "./copy.js";
import { callPlace, PlaceContext } from "./place.js";
import { LinkContext, SessionRef } from "../../links.js";

// Calls renders the page listing the calls of one badge. Opened from the end
// of a turn, it lists every call of the turn and says how long it took. With
// to — the live session on the stream — a call the turn waits on goes to the
// background from its row and from the call itself.
//
// With first — a call of the list, the one the bar above the composer names —
// the page opens on that call, and its way back leads to the list, as if the
// call had been picked from it. A page given another list or another first
// call starts over from them.
export function Calls({ session, id, parent = "", calls, turn, onFile, to, first }) {
    const firstAt = () => {
        if (!first) return null;
        const n = calls.findIndex((call) => !call.still && call.pos === first.pos
            && (call.index || 0) === (first.index || 0));
        return n >= 0 ? n : null;
    };
    const [pick, setPick] = useState(firstAt);
    // A new list or a new first call picks again, in the same pass as the
    // drawing: an effect after the frame would undo a row pressed before it.
    useLayoutEffect(() => setPick(firstAt()), [calls, first]);
    const real = calls.filter((call) => !call.still);
    const place = (n) => real.indexOf(calls[n]) + 1;

    if (pick != null) {
        return html`<${CallView}
            session=${session}
            id=${id}
            parent=${parent}
            call=${calls[pick]}
            place=${`${place(pick)} of ${real.length}`}
            onBack=${() => setPick(null)}
            onFile=${onFile}
            to=${to}
        />`;
    }

    // A row opens its call; a call the turn waits on gets the button under
    // its row, not inside the button the row is.
    const node = (call, n) => html`<${CallNode} key=${`${call.pos}-${call.index}`} call=${call}
        session=${session} id=${id} parent=${parent} onOpen=${() => setPick(n)} />`;

    return html`
        <div class="sheethead">
            <div class="chatwho">
                <h2>Calls</h2>
                <div class="chatsub">
                    <span>${countCalls(real.length)}</span>
                    ${turn && html`<span class="sep">·</span><span class="calltook">${turnTook(turn)}</span>`}
                    ${turn && turn.at && html`<span class="sep">·</span><span>${stampText(turn.at)}</span>`}
                </div>
                ${turn && turnLeft(turn) && html`<div class="chatsub"><span class="callleft">${turnLeft(turn)}</span></div>`}
            </div>
        </div>
        ${turn && calls.length === 0 && html`<p class="hint">The turn made no calls: it was an answer and nothing else.</p>`}

        <div class="calltime">
            ${calls.map((call, n) => (call.still ? html`
                <div class="callnode still" key=${`think-${call.pos}-${call.seq}`}>
                    <span class="cnmark think">${Icon.thinking()}</span>
                    <span class="cnbody">
                        <span class="cnname">thinking</span>
                        <span class="cnarg">
                            ${call.tokens > 0 ? `${shortTokens(call.tokens)} ${tokenWord(call.tokens)} · ` : ""}text not recorded
                        </span>
                    </span>
                </div>
            ` : aims(to) && inForeground(call) ? html`
                <div class="callrow" key=${`${call.pos}-${call.index}`}>
                    ${node(call, n)}
                    <${ToBackground} to=${to} call=${call} />
                </div>
            ` : node(call, n)))}
        </div>
    `;
}

function CallNode({ call, session, id, parent = "", onOpen }) {
    const ref = useRef(null);
    const places = useContext(PlaceContext);
    const links = useContext(LinkContext);
    const menu = useHoldMenu(ref, CallMenu, { call, session, id, onOpen, onAsk: places && places.ask }, call.name);
    const target = call.session && links && links.openSession ? links.session(call.session) : null;
    if (target) {
        return html`
            <div class=${`callnode callnode-split${call.shots && call.shots.length ? " pic" : ""}`}
                 ref=${ref} ...${menu}
                 onClick=${(event) => {
                     if (event.target.closest("a.sesref, button.cnopen")) return;
                     onOpen();
                 }}>
                <span class=${`cnmark k-${call.kind || "other"}`}>${kindIcon(call.kind)}</span>
                <span class="cnbody">
                    <button type="button" class="cnopen" onClick=${onOpen}>
                        <span class="cnname">${call.name}</span>
                    </button>
                    <span class="cnarg"><${SessionRef} name=${call.session} /></span>
                    ${call.done && html`
                        <span class=${`cndone ${doneKind(call.done.status)}`}>
                            ${doneText(call.done)}
                        </span>
                    `}
                </span>
                ${call.shots && call.shots.length > 0 && html`
                    <${Thumb} src=${shotSrc(session, id, call.pos, call.shots[0], parent)} />
                `}
                <span class="crgo">${Icon.chevron()}</span>
            </div>
        `;
    }
    return html`
        <button class=${`callnode${call.shots && call.shots.length ? " pic" : ""}`} type="button"
                ref=${ref} ...${menu} onClick=${onOpen}>
            <span class=${`cnmark k-${call.kind || "other"}`}>${kindIcon(call.kind)}</span>
            <span class="cnbody">
                <span class="cnname">${call.name}</span>
                ${call.arg && html`<span class="cnarg">${call.arg}</span>`}
                ${call.done && html`
                    <span class=${`cndone ${doneKind(call.done.status)}`}>
                        ${doneText(call.done)}
                    </span>
                `}
            </span>
            ${call.shots && call.shots.length > 0 && html`
                <${Thumb} src=${shotSrc(session, id, call.pos, call.shots[0], parent)} />
            `}
            <span class="crgo">${Icon.chevron()}</span>
        </button>
    `;
}

function doneKind(status) {
    if (status === "completed") return "ok";
    if (status === "killed") return "warn";
    return "crit";
}

function doneText(done) {
    const word = { completed: "finished", failed: "failed", killed: "stopped" }[done.status]
        || done.status;
    const code = /exit code (\d+)/.exec(done.summary || "");
    return code ? `${word} · code ${code[1]}` : word;
}

function fetchCall(session, id, at) {
    return fetch(`/api/chat/call?session=${encodeURIComponent(session)}${idParam(id)}&pos=${at.pos}&i=${at.index || 0}`)
        .then(async (r) => {
            if (!r.ok) throw new Error((await r.text()).trim() || `response ${r.status}`);
            return r.json();
        });
}

function CallMenu({ call, session, id, onOpen, onAsk }) {
    const toast = useToast();
    const read = async (pick) => {
        try {
            pick(await fetchCall(session, id, call));
        } catch (e) {
            toast("The call could not be read", String(e.message || e), true);
        }
    };
    const off = !call.use ? "This call has no address to quote" : "";
    return html`<${MenuList} groups=${[[
        onAsk && html`<${MenuItem} key="ask" label="Ask about this" off=${off}
            onPick=${() => read((data) => onAsk(callPlace(call, data)))} />`,
        html`<${MenuItem} key="copy" label="Copy the output" onPick=${() => read((data) => copyText(data.result || "", toast))} />`,
        html`<${MenuItem} key="open" label="Open" onPick=${onOpen} />`,
    ]]} />`;
}

function CallView({ session, id, parent = "", call, place, onBack, onFile, to }) {
    const links = useContext(LinkContext);
    const [state, setState] = useState({ kind: "loading" });

    // The call joins the back gesture a render after it is drawn. Opened
    // together with its sheet, it would join first — effects run child first —
    // and stand under the sheet, so a back would close the sheet rather than
    // lead to the list of the calls.
    const [drawn, setDrawn] = useState(false);
    useEffect(() => setDrawn(true), []);
    useBackClose(drawn, onBack);

    useEffect(() => {
        let alive = true;
        setState({ kind: "loading" });
        fetchCall(session, id, call)
            .then((data) => alive && setState({ kind: "ready", ...data }))
            .catch((e) => alive && setState({ kind: "failed", error: String(e.message || e) }));
        return () => { alive = false; };
    // A call still open is read again once it closes: its answer, or the
    // word that it went to the background, comes only then.
    }, [session, id, call.pos, call.index, call.open]);

    const took = tookText(state.at, state.resultAt);
    const callSession = call.session || "";
    const sessionTarget = callSession && links && links.openSession ? links.session(callSession) : null;

    return html`
        <${BackHead} back onBack=${onBack} label="to the calls">
            <div class="chatwho">
                <h2>${call.name}</h2>
                <div class="chatsub">
                    <span>${place}</span>
                    ${state.tool && state.tool !== call.name && html`<span class="sep">·</span><span>${state.tool}</span>`}
                    ${took && html`<span class="sep">·</span><span>${took}</span>`}
                </div>
            </div>
        <//>

        <div class="callbody">
            ${aims(to) && inForeground(call) && html`
                <div class="callbg">
                    <span class="hint">The turn waits on this call.</span>
                    <${ToBackground} to=${to} call=${call} />
                </div>
            `}
            ${state.kind === "loading" && html`<p class="hint">Reading the call…</p>`}
            ${state.kind === "failed" && html`<p class="hint crit">${state.error}</p>`}
            ${state.kind === "ready" && html`
                <h3 class="callcap">what it was called with</h3>
                ${onFile && fileOfCall(state.args) && html`
                    <${FileCard} file=${fileOfCall(state.args)} onOpen=${onFile} onSave=${saverOf(session, id)} />
                `}
                ${sessionTarget && html`
                    <div class="mflist">
                        <button class=${`mfile${sessionTarget.live ? "" : " closed"}`} type="button"
                                aria-label=${sessionTarget.live ? `Open session ${callSession}` : `Open closed session ${callSession}`}
                                onClick=${() => links.openSession(sessionTarget)}>
                            <span class="mfico">${Icon.sessions()}</span>
                            <span class="mfname">Open ${callSession}${sessionTarget.live ? "" : " (closed)"}</span>
                            <span class="crgo">${Icon.chevron()}</span>
                        </button>
                    </div>
                `}
                <pre class="callpre">${state.args || "no arguments"}</pre>
                ${state.argsCut && html`<p class="hint warn">The arguments are longer than shown — cut.</p>`}

                <h3 class="callcap">${state.failed ? "returned an error" : "what came out"}</h3>
                <${Shots} shots=${call.shots} session=${session} id=${id} pos=${call.pos} parent=${parent} />
                ${state.pending && call.open
                    ? html`<p class="hint">No answer yet: the call is still running.</p>`
                    : state.pending
                    ? html`<p class="hint warn">There is no answer: the call never finished — the session was
                        interrupted or the window was closed before it came back.</p>`
                    : html`<pre class=${`callpre${state.failed ? " failed" : ""}`}>${state.result || "empty"}</pre>`}
                ${state.resultCut && html`<p class="hint warn">The output is longer than shown — cut.</p>`}
            `}
        </div>
    `;
}

function tookText(from, to) {
    if (!from || !to) return "";
    const ms = Date.parse(to) - Date.parse(from);
    if (!Number.isFinite(ms) || ms < 0) return "";
    if (ms < 1000) return `${ms} ms`;
    if (ms < 60000) return `${(ms / 1000).toFixed(1)} s`;
    return `${Math.round(ms / 60000)} min`;
}
