// The conversation archive in the right-hand panel of the Sessions section.
import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { pct, plural, tokens } from "../../format.js";
import { agentKey, agentName, isAgy, isCodex } from "../../agent.js";
import { knows, whyNot } from "../../exec.js";
import { useAction } from "../../actions/gate.js";
import { useMenu } from "../../ui/menu.js";
import { ago, modelShort, useJSON } from "./util.js";
import { projectOf, resume, startIn } from "../../screens/sessions/actions.js";
import { ClosedMenu } from "../sessionmenu.js";

// How many conversations a contour shows at once. Contours are paged apart, so
// the number is what fits beside its neighbours rather than what fits in the
// panel; with a single contour on screen the whole panel is its.
const PER_CONTOUR = 5;

const PER_ALONE = 24;

// contourQuery asks for one contour the way the archive understands it.
//
// A pick is a label of the map, and the map is free to call a contour anything: the
// collector knows it by the directory it lives in, so the label goes out as the id of
// its map entry. A contour the map does not know keeps its own name — that name came
// from the collector in the first place.
function contourQuery(name, profiles) {
    const byName = new Map(((profiles && profiles.profiles) || []).map((p) => [p.name || p.profile, p.id]));
    if (!name) return "";
    return byName.has(name)
        ? `&contour=${encodeURIComponent(byName.get(name))}`
        : `&profile=${encodeURIComponent(name)}`;
}

// ContourPick is the filter of the archive: a button a contour, each pressed
// on and off by itself, and with none pressed every contour is shown. It
// looks like the switch of the sessions column beside it and works apart from
// it: the archive is read across contours at once, the column one at a time.
function ContourPick({ names, picks, onToggle }) {
    return html`
        <div class="dkpick" role="group" aria-label="contours">
            ${names.map((name) => html`
                <button class="dkpickbtn" key=${name} type="button" title=${name} aria-label=${name}
                        aria-pressed=${picks.includes(name) ? "true" : "false"}
                        onClick=${() => onToggle(name)}>
                    <span class="dkpickname">${name}</span>
                </button>
            `)}
        </div>
    `;
}

// Row is one conversation of the archive. A thread of codex has no fill of its
// context in the archive: it says the tokens it spent, and the word of its
// agent before its model. A right click opens the menu a closed conversation
// has on the shelf.
function Row({ r, exec, onOpen, run, snapshot }) {
    const menu = useMenu();
    const codex = isCodex(r);
    const open = () => onOpen({ name: r.name, id: r.sessionId, archived: true, row: r });
    return html`
        <div class="dkarch" onClick=${open}
             onContextMenu=${menu && menu(ClosedMenu, { row: r, exec, onOpen: open, snapshot }, `conversation ${r.name}`)}>
            <span class="dkarchtop">
                <span class="dkname" title=${r.cwd}>${r.name}</span>
                <span class="dknum">${codex ? tokens(r.tokensUsed) : pct(r.pctMax)}</span>
                <span class="dkwhen">${ago(r.lastAt)}</span>
            </span>
            <span class="dkarchsub">
                <span class="dkgroup">${r.project ? r.project.group : "off the map"}</span>
                <span class="dklast">${r.project ? r.project.name : r.cwd}</span>
                <span class="dkarchmodel">${(codex || isAgy(r)) && html`<span class="agentword" data-agent=${agentKey(r)}>${agentName(r)}</span> `}${modelShort(r.model)}</span>
            </span>
            <span class="dkacts" onClick=${(e) => e.stopPropagation()}>
                ${r.sessionId && html`
                    <i
                        class=${`dkact${knows(exec, "session.resume") ? "" : " off"}`}
                        data-tip=${knows(exec, "session.resume") ? undefined : whyNot(exec, "session.resume")}
                        data-tipside="left"
                        onClick=${() => resume(run, r, exec)}
                    ><${Icon.resume} /></i>
                `}
                ${(r.project || projectOf(r)) && html`
                    <i
                        class=${`dkact${knows(exec, "session.open") ? "" : " off"}`}
                        data-tip=${knows(exec, "session.open") ? undefined : whyNot(exec, "session.open")}
                        data-tipside="left"
                        onClick=${() => startIn(run, r, exec)}
                    ><${Icon.plus} /></i>
                `}
            </span>
        </div>
    `;
}

// Contour is one contour's slice of the archive, paged on its own.
//
// One list over all of them cannot show them: a page comes back sorted by the
// time of the last message, so the contour being worked in fills the first
// pages and a quieter one starts somewhere on page four — asked for together,
// the quiet contours are simply not on the screen. Asked apart, every contour
// shows its own latest conversations whatever the neighbours have been doing.
function Contour({ name, profiles, per, exec, onOpen, run, snapshot }) {
    const [page, setPage] = useState(0);
    const query = contourQuery(name, profiles);
    useEffect(() => setPage(0), [query, per]);
    const { data, error } = useJSON(`/api/sessions/archive?limit=${per}&offset=${page * per}${query}`);
    const rows = (data && data.rows) || [];
    const total = (data && data.total) || 0;
    const offset = (data && data.offset) || 0;

    return html`
        <section>
            <div class="dkcontour">
                <span class="dkcontourname">${name || "the archive"}</span>
                <span class="dkcontournum">
                    ${error ? "unavailable" : `${total} ${plural(total, "conversation", "conversations")}`}
                </span>
            </div>
            ${error && html`<p class="dkempty">the archive is unavailable: ${error}</p>`}
            ${!error && data && rows.length === 0 && html`<p class="dkempty">there are no conversations</p>`}
            ${rows.map((r) => html`<${Row} key=${r.sessionId} r=${r} exec=${exec} onOpen=${onOpen} run=${run} snapshot=${snapshot} />`)}
            ${total > per && html`
                <div class="dkpager">
                    <button
                        class="dkpagebtn"
                        type="button"
                        disabled=${page === 0}
                        onClick=${() => setPage((p) => Math.max(0, p - 1))}
                    ><${Icon.chevron} /></button>
                    <span class="dkpagenum">
                        ${rows.length ? offset + 1 : 0}–${offset + rows.length}
                        <span class="dkpagetotal">of ${total}</span>
                    </span>
                    <button
                        class="dkpagebtn next"
                        type="button"
                        disabled=${offset + rows.length >= total}
                        onClick=${() => setPage((p) => p + 1)}
                    ><${Icon.chevron} /></button>
                </div>
            `}
        </section>
    `;
}

// Archive lists the conversations of the shown contours, every contour apart.
export function Archive({ profiles, names, picks, setPicks, onOpen, exec, snapshot }) {
    const run = useAction();
    const known = names || [];
    const shown = picks.length ? known.filter((n) => picks.includes(n)) : known;
    const per = shown.length > 1 ? PER_CONTOUR : PER_ALONE;

    return html`
        <div class="dkarchive">
            ${known.length > 1 && html`
                <${ContourPick}
                    names=${known}
                    picks=${picks}
                    onToggle=${(name) => setPicks((prev) => (prev.includes(name) ? prev.filter((x) => x !== name) : [...prev, name]))}
                />
            `}
            <div class="dkscroll">
                ${shown.map((name) => html`
                    <${Contour}
                        key=${name}
                        name=${name}
                        profiles=${profiles}
                        per=${per}
                        exec=${exec}
                        onOpen=${onOpen}
                        run=${run}
                        snapshot=${snapshot}
                    />
                `)}
                ${shown.length === 0 && html`
                    <${Contour} name="" profiles=${profiles} per=${PER_ALONE} exec=${exec} onOpen=${onOpen} run=${run} snapshot=${snapshot} />
                `}
            </div>
        </div>
    `;
}
