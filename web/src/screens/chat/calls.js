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
import { useOptionalToast, useToast } from "../../ui/toasts.js";
import * as codecopy from "./copy.js";
import { copyText } from "./copy.js";
import { callPlace, PlaceContext } from "./place.js";
import { render } from "../../md.js";
import { plural } from "../../format.js";
import { CutNotice, useFullText } from "./fulltext.js";

const isThink = (call) => call.kind === "think" || Boolean(call.still);

function thinkKey(call, n) {
    if (call.role === "mind") return `think-${call.pos}-m${call.nth || 0}-${n}`;
    return `think-${call.pos}-${call.seq ?? n}`;
}

function thinkLead(text) {
    const line = String(text || "").split("\n").map((s) => s.trim()).find(Boolean) || "";
    return line.replace(/^[#>*\-\s]+/, "").replace(/\*\*/g, "").trim() || line;
}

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
    const toast = useOptionalToast();
    const firstAt = () => {
        if (!first) return null;
        const n = calls.findIndex((call) => !isThink(call) && call.pos === first.pos
            && (call.index || 0) === (first.index || 0));
        return n >= 0 ? n : null;
    };
    const [pick, setPick] = useState(firstAt);
    // A new list or a new first call picks again, in the same pass as the
    // drawing: an effect after the frame would undo a row pressed before it.
    useLayoutEffect(() => setPick(firstAt()), [calls, first]);
    const real = calls.filter((call) => !isThink(call));
    const thoughts = calls.filter(isThink);
    const allThoughts = calls.length > 0 && real.length === 0;
    const thinkingOnly = allThoughts && !turn;
    const thinkTokens = thoughts.reduce((n, c) => n + (c.tokens || 0), 0);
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

    const onListClick = (event) => {
        if (codecopy.fromClick(event, toast)) return;
        if (codecopy.fromInline(event)) return;
        const hit = event.target.closest && event.target.closest(".path");
        if (hit && onFile) onFile({ path: hit.dataset.path });
    };

    return html`
        <div class="sheethead">
            <div class="chatwho">
                <h2>${thinkingOnly ? "Thinking" : "Calls"}</h2>
                <div class="chatsub">
                    ${thinkingOnly
                        ? html`
                            <span>${thoughts.length} ${plural(thoughts.length, "thought", "thoughts")}</span>
                            ${thinkTokens > 0 && html`<span class="sep">·</span><span>${shortTokens(thinkTokens)} ${tokenWord(thinkTokens)}</span>`}
                        `
                        : html`
                            <span>${countCalls(real.length)}</span>
                            ${turn && html`<span class="sep">·</span><span class="calltook">${turnTook(turn)}</span>`}
                            ${turn && turn.at && html`<span class="sep">·</span><span>${stampText(turn.at)}</span>`}
                        `}
                </div>
                ${turn && turnLeft(turn) && html`<div class="chatsub"><span class="callleft">${turnLeft(turn)}</span></div>`}
            </div>
        </div>
        ${turn && calls.length === 0 && html`<p class="hint">The turn made no calls: it was an answer and nothing else.</p>`}

        <div class="calltime" onClick=${onListClick}>
            ${calls.map((call, n) => (isThink(call) && call.text ? html`
                <${ThinkNode} key=${thinkKey(call, n)} call=${call} session=${session} id=${id}
                              defaultOpen=${allThoughts} />
            ` : isThink(call) ? html`
                <div class="callnode still" key=${thinkKey(call, n)}>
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

// ThinkNode shows one recorded thought in the timeline of a run: open at once
// when the sheet holds only thoughts, folded to its first line beside tool
// calls and expanding inline with the same markdown and on-demand full text as
// an answer.
function ThinkNode({ call, session, id, defaultOpen }) {
    const [open, setOpen] = useState(defaultOpen);
    useLayoutEffect(() => setOpen(defaultOpen), [defaultOpen, call.pos, call.nth]);
    const full = useFullText(session, id, call);
    const body = full.ready ? full.ready.text : call.text;
    const sub = open ? stampText(call.at) : thinkLead(body);
    return html`
        <div class="callthink">
            <button class=${`callnode think${open ? " open" : ""}`} type="button"
                    aria-expanded=${open ? "true" : "false"} onClick=${() => setOpen((v) => !v)}>
                <span class="cnmark think">${Icon.thinking()}</span>
                <span class="cnbody">
                    <span class="cnname">thinking</span>
                    ${sub && html`<span class="cnarg">${sub}</span>`}
                </span>
                <span class="crgo">${Icon.chevron()}</span>
            </button>
            ${open && html`
                <div class="msg ai thinkbody">
                    ${render(body)}
                    ${call.cut && html`<${CutNotice} item=${call} full=${full} kind="thinking" />`}
                </div>
            `}
        </div>
    `;
}

function CallNode({ call, session, id, parent = "", onOpen }) {
    const ref = useRef(null);
    const places = useContext(PlaceContext);
    const menu = useHoldMenu(ref, CallMenu, { call, session, id, onOpen, onAsk: places && places.ask }, call.name);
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
