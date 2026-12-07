// The conversation of a Gemini (agy) session: the shared Conversation screen
// with the parts Gemini supports on ACP — feed view, queue take-back,
// structured ask/permission dialogs, model/effort/mode/commands pickers, MCP
// servers (reconnect via reload), rename, role, session messages, stop,
// restart and close.

import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { knows, whyNot } from "../../exec.js";
import { Icon } from "../../ui/icons.js";
import { useAction } from "../../actions/gate.js";
import { AGY_CLOSE, AGY_NOTE, AGY_OUTSIDE_CLOSE, AGY_RESTART, AGY_STOP, agyRestartWhy, noTurn } from "../../agent.js";
import { Conversation } from "./conversation.js";
import { useCatalog } from "./catalog.js";
import { AgyCommandsPane, AgySheets, AgyStrip, useAgyCommands, useAgyPick } from "./agypick.js";
import { LOOK_NAMES } from "./look.js";
import { AgentsChip, HeldChip } from "./work.js";
import { McpSheet } from "./mcp.js";
import { RenameSheet, takenNames } from "./rename.js";
import { RoleSheet } from "./role.js";
import { IntentSheet } from "./intent.js";
import { PlaceLine, SessionLines, ToolRow } from "./sessiontools.js";
import { outsideNote } from "../sessions/kin.js";
import { useTermAvailable } from "./term.js";

// On ACP a Gemini session is watched as a feed alone; nothing about tmux
// switching or desktop windows is asked of the host.
const PLACE = {
    view: "feed",
    sides: { view: "feed", pair: false, moves: "", tip: "", why: "" },
    win: { kind: "none" },
    way: { to: "" },
    move: null,
    canTerm: false,
    pickView: () => {},
    onWindow: () => {},
};

const OWN_LOOKS = {
    mcp: LOOK_NAMES.mcp,
    role: LOOK_NAMES.role,
    intent: LOOK_NAMES.intent,
    rename: LOOK_NAMES.rename,
    commands: "commands",
};

export function AgyChat(props) {
    const { name, live, exec, snapshot } = props;
    const term = useTermAvailable();
    const run = useAction();
    const [open, setOpen] = useState("");
    const catalog = useCatalog(name, open);
    const commands = useAgyCommands(name, open === "commands");
    const pick = useAgyPick(name, live, catalog);
    const canCompact = knows(exec, "session.command");
    const compact = () => (canCompact ? run("session.command", name, { command: "compact", arg: "" }) : Promise.resolve({ ok: false }));

    const insertCommand = (setInsert) => (cmd) => {
        if (setInsert && cmd && cmd.name) {
            setInsert({ command: true, text: `/${cmd.name} `, key: Date.now() });
        }
    };

    const parts = {
        term,
        place: PLACE,
        toBackground: null,
        takesBack: true,
        askStream: true,
        work: ({ work, setLook }) => html`<${AgyWork} work=${work} onOpen=${setLook} />`,
        sections: AgySections,
        composer: () => ({ ids: true, commands: true, agy: true, busy: live.status === "busy" }),
        strip: ({ wide, setInsert }) => html`<${AgyStrip} wide=${wide} exec=${exec} now=${pick.now}
                                                          open=${open} onOpen=${setOpen} onCompact=${compact}
                                                          onCommand=${insertCommand(setInsert)}
                                                          catalog=${catalog} commands=${commands} set=${pick.set} />`,
        look: (look, { setLook, setInsert }) => {
            if (!OWN_LOOKS[look.kind]) return null;
            const close = () => setLook(null);
            const node = look.kind === "role"
                ? html`<${RoleSheet} name=${name} live=${live} exec=${exec} onDone=${close} />`
                : look.kind === "intent"
                ? html`<${IntentSheet} name=${name} exec=${exec} onDone=${close} />`
                : look.kind === "rename"
                ? html`<${RenameSheet} name=${name} exec=${exec} taken=${takenNames(snapshot)} onDone=${close} />`
                : look.kind === "commands"
                ? html`<${AgyCommandsSheet} name=${name} exec=${exec}
                                            onCompact=${() => { close(); compact(); }}
                                            onCommand=${(cmd) => { close(); insertCommand(setInsert)(cmd); }} />`
                : html`<${McpSheet} name=${name} exec=${exec} />`;
            return { label: OWN_LOOKS[look.kind], node };
        },
        sheets: ({ wide, setInsert }) => html`<${AgySheets} wide=${wide} exec=${exec}
                                                            open=${open} onClose=${() => setOpen("")}
                                                            onCompact=${compact} onCommand=${insertCommand(setInsert)}
                                                            now=${pick.now} catalog=${catalog}
                                                            commands=${commands} set=${pick.set} />`,
        aside: () => null,
    };
    return html`<${Conversation} ...${props} parts=${parts} />`;
}

// AgyCommandsSheet loads Gemini's slash commands when opened outside the strip
// (for example via QuickCommands -> All commands).
function AgyCommandsSheet({ name, exec, onCompact, onCommand }) {
    const commands = useAgyCommands(name, true);
    return html`<${AgyCommandsPane} exec=${exec} commands=${commands} onCompact=${onCompact} onCommand=${onCommand} />`;
}

function AgyWork({ work, onOpen }) {
    return html`
        <div class="wchips">
            <${HeldChip} work=${work} onOpen=${onOpen} />
            <${AgentsChip} work=${work} onOpen=${onOpen} />
        </div>
    `;
}

// AgySections fills the session tools sheet on phones: where the session lives,
// its MCP servers, identity and lineage lines, and Stop / Restart / Close.
export function AgySections({ name, live, exec, snapshot, cwd, onDone, onLook }) {
    const run = useAction();
    const lines = (keep = null) => html`<${SessionLines} name=${name} live=${live} exec=${exec} snapshot=${snapshot}
                                                        cwd=${cwd} keep=${keep} onDone=${onDone} onLook=${onLook} />`;
    const closeWhy = knows(exec, "session.close") ? "" : whyNot(exec, "session.close");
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
            <section class="toolsec toolend">
                <ul class="mcplist toollist">
                    <${ToolRow} icon=${Icon.stop} stop label="Close the session" off=${closeWhy} note=${AGY_OUTSIDE_CLOSE}
                                onPress=${() => { onDone(); run("session.close", name, {}); }} />
                </ul>
            </section>
        `;
    }
    const stopWhy = noTurn(live) || (knows(exec, "session.stop") ? "" : whyNot(exec, "session.stop"));
    const restartWhy = agyRestartWhy(live) || (live.restarting ? "The session is already restarting" : "")
        || (knows(exec, "session.restart") ? "" : whyNot(exec, "session.restart"));
    return html`
        <section class="toolsec">
            <div class="cmdsechead"><span>Where it lives</span></div>
            <ul class="mcplist toollist"><${PlaceLine} label="With Gemini" note=${AGY_NOTE} /></ul>
        </section>
        <section class="toolsec">
            <div class="cmdsechead"><span>What it has</span></div>
            <ul class="mcplist toollist">
                <${ToolRow} icon=${Icon.plug} label="MCP servers" note="from config/mcp_config.json; reconnect reloads the session"
                            more onPress=${() => { onDone(); onLook("mcp"); }} />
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
                            onPress=${() => { onDone(); run("session.stop", name, {}); }} />
                <${ToolRow} icon=${Icon.refresh} stop label="Restart the session" off=${restartWhy} note=${AGY_RESTART}
                            onPress=${() => { onDone(); run("session.restart", name, {}); }} />
                <${ToolRow} icon=${Icon.stop} stop label="Close the session" off=${closeWhy} note=${AGY_CLOSE}
                            onPress=${() => { onDone(); run("session.close", name, {}); }} />
            </ul>
        </section>
    `;
}
