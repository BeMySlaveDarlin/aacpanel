// The conversation of a Gemini (agy) session: the shared Conversation screen
// with the parts Gemini supports on ACP and in tmux — feed and terminal views,
// ACP <-> tmux switching, host window control, queue take-back on ACP,
// structured ask/permission dialogs, model/effort/mode/commands pickers, MCP
// servers, rename, role, session messages, stop, restart and close.

import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { knows, whyNot } from "../../exec.js";
import { isRemote, nodeOf } from "../../nodes.js";
import { Icon } from "../../ui/icons.js";
import { useWide } from "../../ui/wide.js";
import { useAction } from "../../actions/gate.js";
import { closeParams, hostLabel } from "../../actions/registry.js";
import { AGY_CLOSE, AGY_NOTE, AGY_OUTSIDE_CLOSE, AGY_RESET, AGY_RESTART, AGY_STOP, agyResetWhy, agyRestartWhy, noTurn } from "../../agent.js";
import { Conversation } from "./conversation.js";
import { useCatalog } from "./catalog.js";
import { AgyCommandsPane, AgySheets, AgyStrip, useAgyCommands, useAgyPick } from "./agypick.js";
import { LOOK_NAMES } from "./look.js";
import { agyStopOptions, Work } from "./work.js";
import { McpSheet } from "./mcp.js";
import { RenameSheet, takenNames } from "./rename.js";
import { RoleSheet } from "./role.js";
import { IntentSheet } from "./intent.js";
import { ConvertLine, Move, OrCancel, PlaceLine, SessionLines, ToolRow, WindowLine } from "./sessiontools.js";
import { sidesOf, useMove, useSwitchWay } from "./switch.js";
import { useWindow } from "./window.js";
import { useViewPick } from "./viewpick.js";
import { outsideNote } from "../sessions/kin.js";
import { cancelOf } from "../sessions/prepare.js";
import { useTermAvailable } from "./term.js";

const OWN_LOOKS = {
    mcp: LOOK_NAMES.mcp,
    role: LOOK_NAMES.role,
    intent: LOOK_NAMES.intent,
    rename: LOOK_NAMES.rename,
    commands: "commands",
};

export function AgyChat(props) {
    const { name, live, exec, snapshot, wait } = props;
    const remote = isRemote(name);
    const wide = useWide();
    const term = useTermAvailable();
    const run = useAction();
    const [open, setOpen] = useState("");
    const inTmux = Boolean(live) && !live.outside && live.transport === "tmux";
    const catalog = useCatalog(name, open, { eager: inTmux && !live.mode, onPerm: inTmux });
    const commands = useAgyCommands(name, open === "commands");
    const pick = useAgyPick(name, live, catalog);
    const canCompact = knows(exec, "session.command");
    const compact = () => (canCompact ? run("session.command", name, { command: "compact", arg: "" }) : Promise.resolve({ ok: false }));
    const finalize = () => (knows(exec, "session.finalize") && live?.prepareAvailable
        ? run("session.finalize", name, {})
        : Promise.resolve({ ok: false }));

    const canTerm = term.ok && Boolean(live) && !remote && !live.outside;
    const [picked, pickView] = useViewPick(name, canTerm, wide);
    const transport = (live && live.transport) || "";
    const managed = !remote && Boolean(live) && !live.outside;
    const way = useSwitchWay(managed ? name : "", transport);
    const [win, askWindow] = useWindow(managed ? name : "", transport);
    const sides = live
        ? (remote
            ? { view: "feed", pair: false, moves: "", tip: "", why: "" }
            : sidesOf({ live, way, held: win.kind === "open", picked, canTerm, exec }))
        : { view: picked, pair: false, moves: "", tip: "", why: "" };
    const move = useMove(wait, name, live, way);
    const onStream = Boolean(live) && live.transport === "stream";

    const insertCommand = (setInsert) => (cmd) => {
        if (setInsert && cmd && cmd.name) {
            setInsert({ command: true, text: `/${cmd.name} `, key: Date.now() });
        }
    };

    const parts = {
        term,
        place: { view: sides.view, sides, win, way, move, canTerm, pickView, onWindow: askWindow },
        toBackground: null,
        takesBack: onStream,
        askStream: onStream,
        work: ({ work, setLook }) => html`<${Work} work=${work} onOpen=${setLook} />`,
        sections: AgySections,
        // Keep Stop visible while Gemini waits on background work (as Claude does):
        // session/cancel still stops those tasks, gated via stopOptions.
        composer: ({ work }) => ({ ids: onStream, commands: true, agy: true, busy: live.status === "busy",
            stopOptions: agyStopOptions(live, work) }),
        strip: ({ wide, setInsert }) => html`<${AgyStrip} wide=${wide} exec=${exec} live=${live} now=${pick.now}
                                                          open=${open} onOpen=${setOpen} onCompact=${compact} onFinalize=${finalize}
                                                          onCommand=${insertCommand(setInsert)}
                                                          catalog=${catalog} commands=${commands} set=${pick.set} />`,
        look: (look, { setLook, setInsert }) => {
            if (!OWN_LOOKS[look.kind]) return null;
            if (remote && look.kind === "mcp") return null;
            const close = () => setLook(null);
            const node = look.kind === "role"
                ? html`<${RoleSheet} name=${name} live=${live} exec=${exec} onDone=${close} />`
                : look.kind === "intent"
                ? html`<${IntentSheet} name=${name} exec=${exec} onDone=${close} />`
                : look.kind === "rename"
                ? html`<${RenameSheet} name=${name} exec=${exec} taken=${takenNames(snapshot, name)} onDone=${close} />`
                : look.kind === "commands"
                ? html`<${AgyCommandsSheet} name=${name} live=${live} exec=${exec}
                                            onCompact=${() => { close(); compact(); }}
                                            onFinalize=${() => { close(); finalize(); }}
                                            onCommand=${(cmd) => { close(); insertCommand(setInsert)(cmd); }} />`
                : html`<${McpSheet} name=${name} exec=${exec} />`;
            return { label: OWN_LOOKS[look.kind], node };
        },
        sheets: ({ wide, setInsert }) => html`<${AgySheets} wide=${wide} exec=${exec} live=${live}
                                                            open=${open} onClose=${() => setOpen("")}
                                                            onCompact=${compact} onFinalize=${finalize} onCommand=${insertCommand(setInsert)}
                                                            now=${pick.now} catalog=${catalog}
                                                            commands=${commands} set=${pick.set} />`,
        aside: () => null,
    };
    return html`<${Conversation} ...${props} parts=${parts} />`;
}

// AgyCommandsSheet loads Gemini's slash commands when opened outside the strip
// (for example via QuickCommands -> All commands).
function AgyCommandsSheet({ name, live, exec, onCompact, onFinalize, onCommand }) {
    const commands = useAgyCommands(name, true);
    return html`<${AgyCommandsPane} exec=${exec} live=${live} commands=${commands} onCompact=${onCompact} onFinalize=${onFinalize} onCommand=${onCommand} />`;
}

// AgySections fills the session tools sheet on phones: where the session lives,
// host window and ACP <-> tmux switching, MCP servers, identity and lineage
// lines, and Stop / Restart / Close.
export function AgySections({ name, live, exec, snapshot, cwd, sides = {}, win = { kind: "none" }, way = { to: "" },
    work, lost = "", closing = "", restarting = "", card = null, onDone, onWindow, onLook }) {
    const run = useAction();
    const lines = (keep = null) => html`<${SessionLines} name=${name} live=${live} exec=${exec} snapshot=${snapshot}
                                                        cwd=${cwd} keep=${keep} onDone=${onDone} onLook=${onLook} />`;
    const closeWhy = closing || restarting || (knows(exec, "session.close") ? "" : whyNot(exec, "session.close"));
    if (live.outside) {
        return html`
            <section class="toolsec">
                <div class="cmdsechead"><span>Where it lives</span></div>
                <ul class="mcplist toollist"><${PlaceLine} label="Outside the panel" note=${outsideNote(live)} /></ul>
            </section>
            <section class="toolsec">
                <div class="cmdsechead"><span>Session</span></div>
                <ul class="mcplist toollist">${lines(["id", "resume"])}</ul>
            </section>
            ${!live.home && html`
                <section class="toolsec toolend">
                    <ul class="mcplist toollist">
                        <${ToolRow} icon=${Icon.stop} stop label="Close the session" off=${closeWhy} note=${AGY_OUTSIDE_CLOSE}
                                    onPress=${() => { onDone(); run("session.close", name, {}); }} />
                    </ul>
                </section>
            `}
        `;
    }
    const remote = isRemote(name);
    const whereHost = (nodeOf(name) && nodeOf(name).name) || hostLabel();
    const asleep = live.sleeping ? "sleeping" : "";
    const mcpOff = asleep || (remote ? whyNot(exec, "session.mcp") : "");
    const inTmux = live.transport === "tmux";
    const placeLabel = inTmux ? "In tmux" : "With Gemini";
    const placeNote = inTmux
        ? `a Gemini terminal on ${whereHost}${win && win.kind === "open" ? " · a window shows it" : ""}${live.remoteControl ? " · Remote Control on" : ""}`
        : AGY_NOTE;
    const stopWhy = asleep || noTurn(live) || (knows(exec, "session.stop") ? "" : whyNot(exec, "session.stop"));
    const resetWhy = asleep || agyResetWhy(live) || restarting || closing
        || (live.restarting ? "The session is already restarting" : "")
        || (knows(exec, "session.reset") ? "" : whyNot(exec, "session.reset"));
    const restartWhy = asleep || agyRestartWhy(live) || restarting || closing
        || (live.restarting ? "The session is already restarting" : "")
        || (knows(exec, "session.restart") ? "" : whyNot(exec, "session.restart"));
    const slot = { name, live, onDone, cancel: cancelOf(live, exec, ["reset", "restart", "convert", !live.home && "close"]) };
    const moveTo = !asleep && way && way.pending && card
        ? (live.transport === "stream" ? "console" : "stream")
        : sides.moves;
    const moveSides = !asleep && way && way.pending && card
        ? { ...sides, moves: moveTo, why: way.reason }
        : sides;
    return html`
        <section class="toolsec">
            <div class="cmdsechead"><span>Where it lives</span></div>
            <ul class="mcplist toollist">
                <${PlaceLine} label=${placeLabel} note=${placeNote} />
                ${inTmux && !remote && html`<${WindowLine} name=${name} live=${live} work=${work} exec=${exec} win=${win} way=${way}
                                                run=${run} onDone=${onDone} onChange=${onWindow} />`}
            </ul>
            ${moveSides && moveSides.moves && html`<${Move} name=${name} live=${live} exec=${exec} sides=${moveSides}
                                                            work=${work} lost=${lost} win=${win} way=${way} run=${run} onDone=${onDone} />`}
        </section>
        <section class="toolsec">
            <div class="cmdsechead"><span>What it has</span></div>
            <ul class="mcplist toollist">
                <${ToolRow} icon=${Icon.plug} label="MCP servers" note="from config/mcp_config.json; reconnect reloads the session"
                            off=${mcpOff} more onPress=${() => { onDone(); onLook("mcp"); }} />
            </ul>
        </section>
        <section class="toolsec">
            <div class="cmdsechead"><span>Session</span></div>
            <ul class="mcplist toollist">${lines()}</ul>
        </section>
        <section class="toolsec toolend">
            <ul class="mcplist toollist">
                <${ToolRow} icon=${Icon.stopsquare} stop label="Stop the turn" off=${stopWhy}
                            note=${AGY_STOP}
                            onPress=${() => { onDone(); run("session.stop", name, {}, agyStopOptions(live, work)); }} />
                <${OrCancel} at="reset" ...${slot}>
                    <${ToolRow} icon=${Icon.resume} label="Reset context" off=${resetWhy} note=${AGY_RESET}
                                onPress=${() => { onDone(); run("session.reset", name, {}); }} />
                <//>
                <${OrCancel} at="restart" ...${slot}>
                    <${ToolRow} icon=${Icon.refresh} stop label="Restart the session" off=${restartWhy} note=${AGY_RESTART}
                                onPress=${() => { onDone(); run("session.restart", name, {}); }} />
                <//>
                <${OrCancel} at="convert" ...${slot}>
                    <${ConvertLine} name=${name} live=${live} exec=${exec} snapshot=${snapshot}
                                    closing=${closing} restarting=${restarting} onDone=${onDone} />
                <//>
                ${!live.home && html`
                    <${OrCancel} at="close" ...${slot}>
                        <${ToolRow} icon=${Icon.stop} stop label="Close the session" off=${closeWhy} note=${AGY_CLOSE}
                                    onPress=${() => { onDone(); run("session.close", name, closeParams(live, snapshot)); }} />
                    <//>
                `}
            </ul>
        </section>
    `;
}
