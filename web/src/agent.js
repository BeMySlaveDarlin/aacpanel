// The agent a live session runs. Most sessions are claude; codex threads and
// Gemini (agy) sessions stand on the same lists and their conversations are
// read the same way, while each is offered only the controls its host supports.
import { stripKey } from "./nodes.js";

// Stream and agy holder protocol floors for OpReset. Holders started before a
// deploy stay on an older protocol and cannot switch conversation ids in place.
export const STREAM_RESET_SINCE = 3;
export const AGY_RESET_SINCE = 2;

export function claudeResetWhy(s) {
    if (s.outside) return "the panel did not start this session and cannot reset it";
    if (s.transport === "stream" && (s.holderProtocol || 0) < STREAM_RESET_SINCE) {
        return "this session runs on an older stream holder; restart the session once to enable context reset";
    }
    return "";
}

// CODEX_NOTE says what the panel does to a codex thread, for its mark and
// for the line that says where it lives.
export const CODEX_NOTE = "a codex thread: the panel writes to it, sets how it thinks and what it may do, "
    + "stops its turn, answers what it asks and closes it";

// CODEX_CLOSE says what a close does to a codex thread, beside every button
// that closes one. There is no process of the panel's to end: the thread is
// the daemon's, and only the panel's hold on it goes.
export const CODEX_CLOSE = "the turn at work breaks off and the panel lets the thread go: the daemon unloads it "
    + "once no client is left, codex resume brings it back, and codex in tmux closes with its tmux session";

export const CODEX_RESTART = "Choose a fresh thread in the same directory and under the same parent, "
    + "or reload this thread with its conversation. Preparation saves work before a fresh thread gets its restart message.";

export const CODEX_RESET = "Save work and handoff, wait for readiness, then start a fresh thread on the same daemon "
    + "with the handoff and unload the old one";

// CODEX_STOP says what the stop of a turn does to a codex thread.
export const CODEX_STOP = "codex breaks off the turn it is running; the thread stays";

export function codexRestartWhy(s) {
    if (s.outside) return "the panel did not start this thread and cannot restart it";
    return s.transport !== "stream" ? "restart from the Codex terminal: this thread runs in tmux" : "";
}

export function codexResetWhy(s) {
    if (s.outside) return "the panel did not start this thread and cannot reset it";
    return s.transport !== "stream" ? "reset from the Codex terminal: this thread runs in tmux" : "";
}

// AGY_NOTE says what the panel does to a Gemini session, for its mark and
// for the line that says where it lives.
export const AGY_NOTE = "a Gemini session: the panel writes to it, sets its model, effort and permission mode, "
    + "runs its commands, stops its turn, answers what it asks and closes it";

// AGY_CLOSE says what a close does to a Gemini session, beside every button
// that closes one.
export const AGY_CLOSE = "the turn at work breaks off and the panel closes the Gemini session; "
    + "the conversation stays in the archive and can be resumed";

// AGY_OUTSIDE_CLOSE says what closing a Gemini session started outside the
// panel does: it ends that external process and leaves the conversation in
// the archive.
export const AGY_OUTSIDE_CLOSE = "ends the agy process started outside the panel; "
    + "the conversation stays in the archive and can be resumed";

export const AGY_RESTART = "Choose a fresh conversation in the same directory and under the same parent, "
    + "or reload this conversation. Preparation saves work before a fresh conversation gets its restart message.";

export const AGY_RESET = "Save work and handoff, wait for readiness, then start a fresh conversation "
    + "in the same Gemini process with the handoff";

// AGY_STOP says what the stop of a turn does to a Gemini session.
export const AGY_STOP = "Gemini breaks off the turn and stops its running background commands and subagents; the session stays";

export function agyRestartWhy(s) {
    if (s.outside) return "the panel did not start this session and cannot restart it";
    return "";
}

export function agyResetWhy(s) {
    if (s.outside) return "the panel did not start this session and cannot reset it";
    if (s.transport !== "stream") return "move to the stream to reset context, or restart the session";
    if ((s.holderProtocol || 0) < AGY_RESET_SINCE) {
        return "this session runs on an older Gemini holder; restart the session once to enable context reset";
    }
    return "";
}

// isCodex reports whether a live session is a codex thread.
export function isCodex(s) {
    return Boolean(s) && s.agent === "codex";
}

// isAgy reports whether a live session is a Gemini (agy) session.
export function isAgy(s) {
    return Boolean(s) && s.agent === "agy";
}

// canCloseOutside reports whether a session started outside the panel offers
// the single panel action to close its process.
export function canCloseOutside(s) {
    return Boolean(s && s.outside && isAgy(s));
}

// agentKey and agentName say who runs a live session: the key its word is
// painted by, and the word that opens the line of its model. agentName also
// accepts a bare agent id ("claude", "codex", "agy").
export function agentKey(s) {
    return isCodex(s) ? "codex" : isAgy(s) ? "agy" : "claude";
}

export function agentName(s) {
    const id = typeof s === "string" ? s : s && s.agent;
    return id === "codex" ? "Codex" : id === "agy" ? "Gemini" : "Claude";
}

// shownName is the name a person reads for a live session. A codex thread
// reads by the name the panel gave it, while codex still calls the thread by
// it, and by the session of its project otherwise, as a claude session there
// reads; the name the panel finds the session by is left for a thread no
// project holds. A Gemini session reads by its title when one is set, or its
// project session when it still carries a generated agy- id. The session keeps
// its session field as its address all the same: actions, links and keys go by it.
export function shownName(s, fallback = "") {
    const cleanSession = stripKey((s && s.session) || "");
    const cleanProjectSession = stripKey((s && s.project && s.project.session) || "");
    if (isCodex(s) && s.title) return s.title;
    if (isCodex(s) && cleanProjectSession) return cleanProjectSession;
    if (isAgy(s) && s.title) return s.title;
    if (isAgy(s) && cleanProjectSession && /^agy-[0-9a-f]{8}$/i.test(cleanSession)) {
        return cleanProjectSession;
    }
    return cleanSession || stripKey(fallback);
}

// An archived conversation says whose it is the way a live session does: an
// archive row carries agent "codex" or "agy", and isCodex, isAgy, agentKey and
// agentName read it as they read a live session.

// resumeParams is what the resume of an archived conversation says beside the
// conversation id: the agent and contour for codex and Gemini, nothing for claude.
export function resumeParams(row) {
    if (isCodex(row)) return { agent: "codex", contour: row.profile || "" };
    if (isAgy(row)) return { agent: "agy", contour: row.profile || "" };
    return {};
}

export const codexResume = resumeParams;

// spoke says whether an archived conversation has anything in it: claude and
// Gemini count their messages, and codex the tokens its thread spent — the
// archive of codex reads no rollout and counts no messages.
export function spoke(row) {
    return isCodex(row) ? (row.tokensUsed || 0) > 0 : (row.messages || 0) > 0;
}

// noTurn says why a codex or Gemini session has no turn to stop, or nothing
// when it has one: a turn runs while it works or waits on what it asked. A
// codex thread busy with its agents alone has its own turn over.
export function noTurn(s) {
    if (isAgy(s)) return s.status === "busy" || s.status === "waiting" ? "" : "Gemini is not running a turn";
    if (s.status === "busy" && s.turnOver) return "the turn is over, the thread's agents work on";
    return s.status === "busy" || s.status === "waiting" ? "" : "codex is not running a turn";
}
