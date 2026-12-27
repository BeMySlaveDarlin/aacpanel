// The commands the panel does itself, gathered behind one button under the
// composer: the screens it answers with, the pickers of how the session runs,
// the commands that go to the session about its conversation and those that
// have it read its plugins and skills again. Each does what typing it does —
// the list is read from the same registry the composer reads, so it cannot
// offer what the composer would refuse.

import { useRef } from "preact/hooks";

import { html } from "../../html.js";
import { useAction } from "../../actions/gate.js";
import { knows, whyNot } from "../../exec.js";
import { WRAP_UP_NOTE, finalizeWhy } from "../sessions/prepare.js";
import { COMMANDS, SCREENS } from "../../actions/registry.js";
import { Icon } from "../../ui/icons.js";
import { useHold } from "../../ui/pie.js";
import { WIDE } from "../../ui/wide.js";
import { modelTitle } from "./head.js";
import { isAgy, isCodex } from "../../agent.js";
import { isRemote } from "../../nodes.js";
import { freshPages } from "./work.js";
import { effortName, modeName } from "./picker.js";

// SENT are the commands of the list that go to the session about its
// conversation, in the order a person reaches for them.
const SENT = ["context", "usage", "compact"];

// RELOADS have the session read again what it loaded at its start. They leave
// the conversation alone, so they stand in a group of their own after it.
const RELOADS = ["reload-plugins", "reload-skills"];

// commandRows returns the rows of commands that go to the session, without
// the ones the stream does not take.
function commandRows(ids, stream) {
    return ids.filter((id) => COMMANDS[id] && !(stream && COMMANDS[id].console))
        .map((id) => ({ id, line: `/${id}`, note: COMMANDS[id].name, kind: "command" }));
}

// panelCommands lays out what the panel does itself for a session, by group.
// A screen claude keeps to its own keys is left out of a session in tmux,
// and so is a command the stream does not take.
export function panelCommands({ stream, live, pick, side, remote = false }) {
    const screens = Object.keys(SCREENS)
        .filter((id) => (stream || SCREENS[id].console) && (!remote || id === "rename"))
        .map((id) => ({ id, line: `/${id}`, note: SCREENS[id].name, kind: "screen" }));
    const session = pick ? [
        { id: "model", line: "/model", note: live && live.model ? modelTitle(live.model) : "Model", kind: "pick" },
        { id: "effort", line: "/effort", note: live && live.effort ? effortName(live.effort) : "Effort", kind: "pick" },
        { id: "mode", line: "Mode", note: live && live.mode ? modeName(live.mode) : "Permission mode", kind: "pick" },
    ] : [];
    const talk = [
        ...(side ? [{ id: "btw", line: "/btw", note: "A question aside", kind: "side" }] : []),
        ...commandRows(SENT, stream),
        { id: "finalize", line: "Wrap up", note: WRAP_UP_NOTE, kind: "finalize", action: "session.finalize" },
    ];
    return [
        { title: "Screens", rows: screens },
        { title: "How the session runs", rows: session },
        { title: "The conversation", rows: talk },
        { title: "Plugins and skills", rows: commandRows(RELOADS, stream) },
    ].filter((g) => g.rows.length);
}

// A held press keeps its pointer so the ring can take its release.
export function CommandsChip({ onOpen }) {
    const ref = useRef(null);
    const open = (press, keyboard = false) => {
        const el = ref.current;
        const r = el.getBoundingClientRect();
        onOpen({ lift: el, press, keyboard, spot: matchMedia(WIDE).matches ? { x: r.left + r.width / 2, y: r.top, centered: true } : null });
    };
    const hold = useHold(ref, (press, event) => open(press, Boolean(event && !event.clientX && !event.clientY)));
    return html`
        <button class="pkcmds" type="button" aria-label="commands of the panel" aria-haspopup="menu" ref=${ref}
                ...${hold} onClick=${(event) => open(null, event.detail === 0)}>
            ${Icon.command()}
        </button>
    `;
}

// CommandsSheet is the list itself. A row opens its screen or its picker, puts
// a question aside in front of what is typed, or sends its command through the
// same confirmation the composer's would pass. A host whose executor cannot
// send commands shows those rows with the reason instead.
export function CommandsSheet({ name, live, exec, onScreen, onPicker, onSide, onDone, work, pages, onWork }) {
    const run = useAction();
    const remote = isRemote(name);
    const stream = Boolean(live) && live.transport === "stream";
    const canSend = knows(exec, "session.command");
    const why = canSend ? "" : whyNot(exec, "session.command");
    const fresh = freshPages(work, pages);
    const groups = isCodex(live) || isAgy(live) ? [] : panelCommands({ stream, live, pick: Boolean(onPicker), side: Boolean(onSide), remote });

    if (onWork && !remote) groups.unshift({ title: "Work", rows: [
        { id: "arts", line: "Pages", note: fresh ? `${fresh} unread` : "All opened", kind: "work" },
        { id: "workflows", line: "Workflows", note: `${(work?.workflows || []).filter((flow) => flow.status === "running").length} running`, kind: "work" },
    ] });
    const finalizeErr = finalizeWhy(live, exec);
    const canFinalize = !finalizeErr;

    const press = async (row) => {
        if (row.kind === "finalize") {
            if (!canFinalize) return undefined;
            const result = await run(row.action, name, {});
            if (result?.ok) onDone();
            return undefined;
        }
        if (row.kind === "work") return onWork({ kind: row.id });
        if (row.kind === "screen") return onScreen(row.id);
        if (row.kind === "command" && !canSend) return undefined;
        if (row.kind === "pick") return onPicker(row.id);
        if (row.kind === "side") return onSide();
        const result = await run("session.command", name, { command: row.id, arg: "" });
        if (result && result.ok) onDone();
        return undefined;
    };

    return html`
        <div class="cmdsheet">
            <div class="shead cmdtitle"><span class="cmdhead">Commands</span></div>
            <p class="cmdnote">What the panel does itself in this session: each works as typing it in the composer does.</p>
            ${groups.map((g) => html`
                <section key=${g.title} class="cmdsec">
                    <div class="cmdsechead"><span>${g.title}</span></div>
                    <ul class="mcplist">
                        ${g.rows.map((row) => {
                            const off = row.kind === "command" && !canSend || row.kind === "finalize" && !canFinalize;
                            return html`
                            <li key=${row.id}>
                                <button type="button" class="mcprow" onClick=${() => press(row)} disabled=${off}>
                                    <span class="cmdname">${row.line}</span>
                                    <span class="cmdrownote">${off ? row.kind === "finalize" ? finalizeErr : why : row.note}</span>
                                    <span class="crgo">${Icon.chevron()}</span>
                                </button>
                            </li>
                        `;
                        })}
                    </ul>
                </section>
            `)}
        </div>
    `;
}
