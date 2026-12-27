// The menus of the sessions column and the home graph: a live session opens
// the same SessionTools list as the conversation header, with its card-only
// actions in a section of that list; a closed conversation and a project
// heading keep their short context menus. What the host is asked about the
// session — which way it can move, whether a window shows it — is asked as the
// list opens and not before.
import { html } from "../html.js";
import { whyNot } from "../exec.js";
import { useAction } from "../actions/gate.js";
import { useToast } from "../ui/toasts.js";
import { isRemote } from "../nodes.js";
import { MenuItem, MenuList, useMenuDone, useMenuLayer, useMenuSheet } from "../ui/menu.js";
import { isAgy, isCodex, shownName } from "../agent.js";
import { AgySections } from "../screens/chat/agy.js";
import { CodexSections } from "../screens/chat/codex.js";
import { RenamePane } from "../screens/chat/codexthread.js";
import { IntentSheet } from "../screens/chat/intent.js";
import { LOOK_NAMES } from "../screens/chat/look.js";
import { McpSheet } from "../screens/chat/mcp.js";
import { ParentSheet } from "../screens/chat/parent.js";
import { RenameSheet, takenNames } from "../screens/chat/rename.js";
import { RoleSheet } from "../screens/chat/role.js";
import { SessionSections, SessionTools, agyResumeOf, codexResumeOf, copyId, copyResume, resumeOf } from "../screens/chat/sessiontools.js";
import { SetupSheet } from "../screens/chat/setup.js";
import { StatusSheet } from "../screens/chat/status.js";
import { sidesOf, useSwitchWay } from "../screens/chat/switch.js";
import { useWindow } from "../screens/chat/window.js";
import { useTermJump } from "../screens/terms/jump.js";
import { projectOf, resume, startIn } from "../screens/sessions/actions.js";
import { stopsOf } from "../screens/sessions/blocks.js";
import { pauseWhy } from "../screens/sessions/pause.js";
import { PausePie } from "../screens/sessions/pausedial.js";

// What the close and the restart of a live session say while they are under
// way.
const UNDER_WAY = { close: "The session is already closing", restart: "The session is already restarting" };

// liveMenuOf is what a right click on a live session opens wherever the
// session is drawn — its card in the column, its node in the home graph: the
// same SessionTools list as the conversation header, plus the card's own
// actions. What the session's close or restart is doing it asks the waits of
// the panel (wait), what they would stop the snapshot. The settings of the
// session's project are in the menu of the project's heading.
export function liveMenuOf(s, { exec, snapshot, wait, onOpen, onTerm, profile = null }) {
    const closing = wait ? wait.of("close", s.session) : null;
    const restarting = wait ? wait.of("restart", s.session) : null;
    return [SessionCardTools, {
        s, exec, snapshot, wait, onOpen, onTerm, profile, lost: stopsOf(s),
        closing: closing ? UNDER_WAY.close : "", restarting: restarting || s.restarting ? UNDER_WAY.restart : "",
    }, `session ${shownName(s)}`, { modal: true }];
}

function SessionCardTools({ s, exec, snapshot, wait, onOpen, onTerm, profile, lost, closing, restarting }) {
    const done = useMenuDone();
    const sheet = useMenuSheet();
    const layer = useMenuLayer();
    const codex = isCodex(s);
    const agy = isAgy(s);
    const name = s.session;
    const remote = isRemote(name);
    const queryHost = !remote && !codex && !s.outside && !s.sleeping && s.transport !== "bg";
    const way = useSwitchWay(queryHost ? name : "", s.transport);
    const [win, askWindow] = useWindow(queryHost ? name : "", s.transport);
    const sides = queryHost
        ? sidesOf({ live: s, way, held: win.kind === "open", picked: "feed", canTerm: false, exec })
        : { view: "feed", pair: false, moves: "", tip: "", why: "" };
    const place = remote ? "" : ((s.project && s.project.path) || s.cwd || "");
    const jump = useTermJump(place, exec, remote ? null : onTerm);
    const project = s.project && s.project.id ? s.project : null;
    const sections = codex ? CodexSections : agy ? AgySections : SessionSections;
    const closeMenu = done || (() => {});

    const openLook = (kind) => {
        if (!sheet) return;
        switch (kind) {
        case "rename":
            sheet(LOOK_NAMES.rename, (close) => (codex
                ? html`<div class="cmdsheet"><${RenamePane} name=${name} live=${s} exec=${exec} onDone=${close} /></div>`
                : html`<${RenameSheet} name=${name} exec=${exec} onDone=${close} taken=${takenNames(snapshot, name)} />`));
            break;
        case "role":
            sheet(LOOK_NAMES.role, (close) => html`
                <${RoleSheet} name=${name} live=${s} exec=${exec} onDone=${close} />
            `);
            break;
        case "intent":
            sheet(LOOK_NAMES.intent, (close) => html`
                <${IntentSheet} name=${name} exec=${exec} onDone=${close} />
            `);
            break;
        case "status":
            sheet(LOOK_NAMES.status, () => html`<${StatusSheet} name=${name} live=${s} />`);
            break;
        case "parent":
            sheet(LOOK_NAMES.parent, (close) => html`
                <${ParentSheet} name=${name} live=${s} snapshot=${snapshot} exec=${exec} onDone=${close} />
            `);
            break;
        case "mcp":
            sheet(LOOK_NAMES.mcp, () => html`<${McpSheet} name=${name} exec=${exec} />`);
            break;
        case "skills":
            sheet("skills", () => html`
                <${SetupSheet} name=${name} part="skills"
                               readNote="Read-only: a skill is turned on or off in codex's config." />
            `);
            break;
        default:
            break;
        }
    };

    const onPause = layer ? (event) => layer((close, spot) => html`
        <${PausePie} project=${project} profile=${profile} sessions=${snapshot?.sessions || [s]}
                     session=${s} exec=${exec} spot=${spot} onClose=${close} />
    `, event) : null;

    return html`
        <${SessionTools}
            panel
            name=${name}
            live=${s}
            exec=${exec}
            snapshot=${snapshot}
            cwd=${s.cwd || ""}
            sides=${sides}
            win=${win}
            way=${way}
            lost=${lost}
            closing=${closing}
            restarting=${restarting}
            sections=${sections}
            onWindow=${askWindow}
            onTerm=${remote ? null : onTerm}
            onLook=${openLook}
            onDone=${closeMenu}
            card=${{
                onOpen,
                onTerm: !remote && onTerm && place && !codex ? jump.press : null,
                wait,
                profile,
                onPause,
            }}
        />
    `;
}

// copies are the two ways to find a closed conversation again: its id and the
// command that resumes it in a terminal of its agent.
function copies(row, toast, snapshot) {
    const id = row.sessionId;
    const codex = isCodex(row);
    const agy = isAgy(row);
    const resumeLine = codex ? codexResumeOf(row, snapshot) : agy ? agyResumeOf(row, snapshot) : resumeOf(id, row.cwd);
    return [
        id && html`<${MenuItem} key="id" label=${codex ? "Copy the thread ID" : "Copy the session ID"}
                                onPick=${() => copyId(id, toast)} />`,
        resumeLine && html`<${MenuItem} key="resume" label="Copy the resume command"
                                        onPick=${() => copyResume(resumeLine, toast)} />`,
    ];
}

// ClosedMenu is the menu of a closed conversation, on the shelf or in the
// archive: opened as its row opens (onOpen), resumed as Resume resumes it, a
// new session started where the archive starts one, and the ways to find it
// again, through the command of the conversation's own agent.
export function ClosedMenu({ row, exec, onOpen, snapshot }) {
    const run = useAction();
    const toast = useToast();
    return html`<${MenuList} groups=${[
        [
            html`<${MenuItem} key="open" label="Open" onPick=${onOpen} />`,
            row.sessionId && html`<${MenuItem} key="resume" label="Resume" off=${whyNot(exec, "session.resume")}
                                               onPick=${() => resume(run, row, exec)} />`,
            (row.project || projectOf(row)) && html`
                <${MenuItem} key="new" label="New session in the project" off=${whyNot(exec, "session.open")}
                             onPick=${() => startIn(run, row, exec)} />`,
        ],
        copies(row, toast, snapshot),
    ]} />`;
}

// ProjectMenu is the menu of a project's heading in the column: a new session
// in it as its plus starts one (onNew, none for the home project), its
// terminal, and its page in the settings of the map.
export function ProjectMenu({ project, profile, sessions, exec, onNew, onTerm, onSettings }) {
    const jump = useTermJump(project.path, exec, onTerm);
    const layer = useMenuLayer();
    return html`<${MenuList} groups=${[
        [
            html`<${MenuItem} key="pause" label="Pause…" off=${pauseWhy(project, profile, sessions, exec)}
                onPick=${(event) => layer((close, spot) => html`<${PausePie} project=${project} profile=${profile} sessions=${sessions} exec=${exec} spot=${spot} onClose=${close} />`, event)} />`,
            onNew && html`<${MenuItem} key="new" label="New session" off=${whyNot(exec, "session.open")} onPick=${onNew} />`,
            onTerm && project.path && html`
                <${MenuItem} key="term" label="Terminal of the project" off=${whyNot(exec, "term.start")} onPick=${jump.press} />`,
        ],
        [onSettings && html`<${MenuItem} key="settings" label="Settings of the project" onPick=${onSettings} />`],
    ]} />`;
}
