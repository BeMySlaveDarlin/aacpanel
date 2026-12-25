// What the service prepares a session for — a restart, a reset, a close, a
// wrap-up or a conversion — read off the phase of its row, and the one control
// that calls it off. Every place with buttons of a session draws the cancel
// from here, so its words, its reason and its press are the same in all of
// them; how a queued or a saving session reads is the vocabulary of state.js.
import { knows, whyNot } from "../../exec.js";
import { Icon } from "../../ui/icons.js";
import { holdOf, inText, shortText } from "./state.js";

const NAMES = { restart: "restart", reset: "reset", close: "close", finalize: "wrap-up", convert: "conversion" };
const HOLDS = { answer: "your answer", parent: "its parent's answer", pause: "its pause to end", turn: "its turn to end" };

// noteOf says for how long a preparation has been waiting and what for.
function noteOf(s, phase) {
    const since = Date.parse(phase.since || "");
    const long = since ? ` ${shortText((Date.now() - since) / 1000)}` : "";
    const hold = holdOf(s);
    const what = hold && (phase.phase === "queued" || hold !== "turn") ? HOLDS[hold]
        : phase.phase === "queued" ? "it to take the request" : "it to save its work";
    const force = Date.parse(phase.forceAt || "");
    return `waiting${long} for ${what}${force ? ` · goes ahead anyway ${inText(force)}` : ""}`;
}

// cancelOf is the cancel in a place that has the buttons named in has, or
// null while nothing is prepared. It stands in place of the button that asked
// for the preparation (at); where the place has no such button, in place of
// the restart, and of the close where it has no restart either.
export function cancelOf(s, exec, has) {
    const phase = s && s.restartPhase;
    if (!phase) return null;
    const finish = NAMES[phase.finish] ? phase.finish : "restart";
    return {
        at: [finish, "restart", "close"].find((key) => has.includes(key)),
        name: NAMES[finish],
        label: `Cancel the ${NAMES[finish]}`,
        lines: ["Cancel", NAMES[finish]],
        icon: Icon.limit,
        note: noteOf(s, phase),
        off: knows(exec, "session.prepare.cancel") ? "" : whyNot(exec, "session.prepare.cancel"),
    };
}

// cancelSector is the cancel as a sector of a pie.
export function cancelSector(run, s, cancel) {
    return { key: "cancel", icon: cancel.icon, word: "Cancel", lines: cancel.lines, title: cancel.label, note: cancel.note,
        off: cancel.off, pick: () => cancelPreparation(run, s) };
}

// cancelPreparation names the conversation as well: a session renamed or
// converted meanwhile shares its name with another.
export const cancelPreparation = (run, s) =>
    run("session.prepare.cancel", s.session, s.sessionId ? { conversation: s.sessionId } : {});
