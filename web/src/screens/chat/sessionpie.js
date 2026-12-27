import { Icon } from "../../ui/icons.js";
import { knows, whyNot } from "../../exec.js";
import { stripKey } from "../../nodes.js";
import { convertTargets } from "../../actions/registry.js";
import { AGY_STOP, CODEX_STOP, isAgy, isCodex, noTurn } from "../../agent.js";
import { closeSession, restartSession } from "../sessions/controls.js";
import { openedBy } from "../sessions/kin.js";
import { cancelOf, cancelSector } from "../sessions/prepare.js";
import { sessionItems } from "./sessiontools.js";
import { moveSession, sidesOf } from "./switch.js";
import { agyStopOptions } from "./work.js";

const SECTORS = {
    rename: { icon: Icon.pencil, word: "Rename" },
    role: { icon: Icon.badge, word: "Role" },
    intent: { icon: Icon.envelope, word: "Messages" },
    status: { icon: Icon.info, word: "Info" },
    parent: { icon: Icon.flow, word: "Stand under", lines: ["Stand", "under"] },
    detach: { icon: Icon.exit, word: "Detach", note: (s) => `under ${stripKey(openedBy(s))}` },
    id: { icon: Icon.copy, word: "Copy ID" },
    resume: { icon: Icon.resume, word: "Resume cmd", lines: ["Resume", "cmd"] },
};

// Sectors for the phone card pie's second ring (More): who the session is,
// where it lives, whose it is and how to find it again.
export function sessionSectors({ name, live, exec, snapshot, cwd, run, toast, onLook, remote, way, win, lost = "" }) {
    const codex = isCodex(live);
    const agy = isAgy(live);
    const tools = Object.fromEntries(sessionItems({ name, live, exec, snapshot, cwd, run, toast }).map((it) => {
        const { note, ...sector } = SECTORS[it.key];
        return [it.key, {
            key: it.key, ...sector, title: it.label, note: note ? note(live) : it.note, off: it.off,
            pick: it.look ? () => onLook(it.look) : it.act || it.copy,
        }];
    }));

    // Keep the move's slot dimmed while the panel answers, so it never
    // appears under a pointer already choosing another sector.
    const sides = sidesOf({ live, way, held: win.kind === "open", picked: "feed", canTerm: false, exec });
    const to = way.pending || !sides.moves ? (live.transport === "stream" ? "console" : "stream") : sides.moves;
    const note = lost ? `stops ${lost}` : "";
    const move = !codex && {
        key: "move", icon: Icon.terminal, word: to === "console" ? "To tmux" : "To stream",
        title: to === "console" ? "Move to tmux" : "Move to the stream", note,
        off: way.pending ? way.reason : sides.moves ? sides.why : (sides.tip || way.reason || "the session cannot move from where it lives"),
        pick: () => moveSession({ run, exec, name, to, lost }),
    };
    const rc = !codex && !agy && {
        key: "remote", icon: Icon.remote, word: "RC", on: remote.shown,
        title: remote.shown ? "Turn Remote Control off" : "Turn Remote Control on",
        note: remote.shown ? "on: the session is open on claude.ai too" : "off",
        off: remote.why, pick: remote.press,
    };
    return [tools.rename, tools.role, tools.intent, tools.status, move, rc,
        tools.parent, tools.detach, tools.id, tools.resume].filter(Boolean);
}

const AGENT_ICONS = { claude: Icon.claude, codex: Icon.openai, agy: Icon.gemini };

// sessionEndSectors are the sectors that end, replace or stop a session, by
// the slot each stands in. While one of them is prepared its slot holds the
// cancel; the home session has no close to hold one.
export function sessionEndSectors({ name, live, exec, snapshot = null, run, ends }) {
    const turn = isCodex(live) || isAgy(live) ? noTurn(live) : live.status === "busy" ? "" : "No turn is running";
    const convertHostOff = knows(exec, "session.convert") ? "" : whyNot(exec, "session.convert");
    const convertInfo = convertTargets(live, snapshot, convertHostOff);
    const sectors = {
        close: { key: "close", icon: Icon.close, word: "Close", title: "Close the session", note: ends.closeNote,
            off: ends.closeWhy, danger: true, pick: () => closeSession(run, { ...live, session: name }) },
        restart: { key: "restart", icon: Icon.refresh, word: "Restart", title: "Restart the session", note: ends.restartNote,
            off: ends.restartWhy, pick: () => restartSession(run, { ...live, session: name }) },
        convert: { key: "convert", icon: Icon.refresh, word: "Convert", title: "Convert session",
            note: "Save a handoff and switch this session to another agent",
            off: convertInfo.why,
            items: convertInfo.targets.map((t) => ({
                key: `convert-${t.value}`,
                icon: AGENT_ICONS[t.value] || Icon.refresh,
                word: t.label,
                title: `Convert to ${t.label}`,
                note: `Save a handoff and switch to ${t.label}`,
                off: t.off,
                pick: () => run("session.convert", name, { agent: t.value }),
            })) },
        stop: { key: "stop", icon: Icon.stopsquare, word: "Stop", title: "Stop the turn",
            note: isCodex(live) ? CODEX_STOP : isAgy(live) ? AGY_STOP : "breaks off the answer it is writing; the session stays",
            off: turn || (knows(exec, "session.stop") ? "" : whyNot(exec, "session.stop")), short: turn ? "no turn" : "", danger: true,
            pick: () => run("session.stop", name, {}, agyStopOptions(live)) },
    };
    const cancel = cancelOf(live, exec, live.home ? ["restart", "convert"] : ["close", "restart", "convert"]);
    if (cancel) sectors[cancel.at] = cancelSector(run, { ...live, session: name }, cancel);
    return sectors;
}
