// Assembling the conversation feed: what folds into what before it is shown.

import { panelSaid } from "./panelsaid.js";

// Rows that settle another row and are not drawn themselves: the address of a
// page settles its card, how the agents of codex stand after a call to them
// settles the cards they were started with.
const HIDDEN = new Set(["artifactlink", "agentstates"]);

// LINES are what arrives beside the conversation — a background task done, a
// hook's message, a warning of claude. One that arrives inside a run of calls
// does not end it: it hangs under the run's badges.
const LINES = new Set(["taskdone", "notice"]);

const CHIP = /^(?:\s*\[Image #\d+\])+/;

// bare returns the message text without the harness additions.
export function bare(text) {
    return String(text || "").replace(CHIP, "").trim();
}

// withoutPaths drops the file paths the host puts after a caption: a message
// sent with files reaches the session as its words and then one path a line.
function withoutPaths(text, count) {
    const lines = String(text || "").split("\n");
    let n = count;
    while (n > 0 && lines.length && /^\/\S+$/.test(lines[lines.length - 1].trim())) {
        lines.pop();
        n -= 1;
    }
    return lines.join("\n");
}

// sameReply reports whether a transcript message and a locally shown one are the same.
export function sameReply(text, local) {
    const mine = bare(local.sent !== undefined ? local.sent : local.text);
    const files = (local.from && local.from.files) || 0;
    const theirs = bare(files ? withoutPaths(text, files) : text);
    if (mine !== theirs) return false;
    return mine !== "" || theirs !== String(text || "").trim();
}

// sameShell reports whether a shell command the session ran is the one shown
// locally: the person typed it with the "!" that runs it, the transcript keeps
// the command alone.
export function sameShell(command, local) {
    const mine = bare(local.sent !== undefined ? local.sent : local.text).replace(/^!\s*/, "");
    return mine !== "" && mine === String(command || "").trim();
}

// arrived reports whether the feed already carries a row shown locally: the
// transcript echoes a message as it was sent, a command claude runs as the
// card of the command, and a shell command as the command alone. A row that
// failed or is held has not gone anywhere yet. Only what the transcript wrote
// after the row was sent is its echo: the same command run a second time is
// not over because the first run is.
export function arrived(items, local) {
    if (local.state === "failed" || local.state === "held") return false;
    const after = (item) => local.after === undefined || item.pos > local.after;
    return items.some((item) => after(item)
        && (((item.role === "me" || item.role === "command") && sameReply(item.text, local))
            || (item.role === "shell" && sameShell(item.text, local))));
}

// lastPos is where the feed ends now: a row sent from here on is echoed past it.
export function lastPos(items) {
    return (items || []).reduce((top, item) => (typeof item.pos === "number" && item.pos > top ? item.pos : top), -1);
}

// unarrived returns the local rows the feed has not echoed yet, in the order
// they were sent: these are the ones drawn after the feed. It is read at
// render time, so the echo and the local row never share a frame.
export function unarrived(local, items) {
    return local.filter((row) => !arrived(items, row));
}

// queuedRows joins the transcript to the owner's queue. Claude does not keep
// the input UUID in queued_command records, so only an exact fingerprint of
// the full input and a unique occurrence after it was sent may supply an ID.
// Repeated, ambiguous words keep no cancel button: it could cancel a neighbour.
export function queuedRows(items, queue, taken = new Set()) {
    if (!queue) return items;
    const matches = (item, message) => item.role === "me"
        && item.fingerprint && item.fingerprint === message.fingerprint
        && (!message.since || Date.parse(item.at) >= Date.parse(message.since));
    const withdrawn = [...(queue.withdrawn || [])];
    return items.map((item) => {
        if (item.role !== "me" || !item.fingerprint) return item;
        const waiting = queue.messages.filter((message) => matches(item, message));
        const message = waiting.length === 1 && items.filter((row) => matches(row, waiting[0])).length === 1
            ? waiting[0] : null;
        const mark = withdrawn.indexOf(item.fingerprint);
        // The transcript settles pending input at an assistant record; the
        // holder knows whether that input was actually taken. A withdrawn
        // fingerprint can also belong to an older copy outside this window.
        const gone = (message && taken.has(message.messageId))
            || (!waiting.length && (mark >= 0 || item.state === "withdrawn"));
        if (mark >= 0 && !waiting.length) withdrawn.splice(mark, 1);
        return { ...item, state: gone ? "withdrawn" : waiting.length ? "queued" : undefined,
            messageId: message && !gone ? message.messageId : undefined };
    });
}

// queuedLocal settles an optimistic row once a queue that held it lets it go.
// A snapshot from before the send cannot pronounce a new message delivered.
export function queuedLocal(local, queue) {
    if (!queue) return local;
    return local.map((row) => {
        if (!row.messageId) return row;
        if (queue.messages.some((message) => message.messageId === row.messageId)) {
            return row.queueSeen ? row : { ...row, queueSeen: true };
        }
        return row.queueSeen && row.state === "queued" ? { ...row, state: undefined } : row;
    });
}

// Codex writes no transcript row until a turn takes the input. Its outbox is
// the feed's waiting tail on every device, including a freshly opened page.
function queueText(message) {
    return [message.text, ...(message.images || [])].filter(Boolean).join("\n");
}

export function outboxRows(queue, local, taken, items) {
    return (queue ? queue.messages : []).filter((message) => message.text !== undefined
        && !taken.has(message.messageId)
        && !local.some((row) => row.messageId ? row.messageId === message.messageId
            : sameReply(queueText(message), row))
        && !items.some((item) => item.role === "me" && !item.cut && !item.state
            && item.text === queueText(message).trim() && Date.parse(item.at) >= Date.parse(message.since)))
        .map((message) => ({ role: "me", key: `queue-${message.messageId || message.since}`, at: message.since,
            messageId: message.messageId, text: queueText(message),
            shots: message.shots, files: message.files,
            state: "queued" }));
}

// merge inserts newly arrived items into the feed.
export function merge(items, incoming) {
    if (!incoming.length) return items;
    const out = items.slice();
    for (const raw of incoming) {
        // A call already shown comes again when what the host knows of it
        // changes — its result arrived, it failed: the new object takes the
        // place of the one shown, wherever the run folded it, and only the
        // calls never seen go on to be placed.
        const item = raw.role === "tools" ? renew(out, raw) : raw;
        if (!item) continue;
        // A row is found by its place, its number among the rows of one role
        // its record gives — the letters of several agents at once — and its
        // role, or the role of the row it is drawn again over. A row drawn
        // again carries no number: it stands over the first row of its role.
        const i = out.findIndex((was) => was.pos === item.pos
            && (was.nth || 0) === (item.nth || 0)
            && (was.role === item.role || was.role === item.fixes)
            && (item.role !== "tools" || was.kind === item.kind));
        if (i >= 0) {
            out[i] = item.role === "tools"
                ? { ...item, run: out[i].run, calls: [...out[i].calls, ...(item.calls || [])] }
                : item;
            continue;
        }
        if (item.role === "think" && tail(out).length) {
            const run = tail(out)[0].run ?? tail(out)[0].pos;
            const was = tail(out).find((x) => x.role === "think");
            if (was) {
                out[out.indexOf(was)] = weldThink(was, item);
                continue;
            }
            out.push({ ...item, run });
            continue;
        }
        if (item.role === "tools" && tail(out).length) {
            const run = tail(out)[0].run ?? tail(out)[0].pos;
            const at = tail(out).findIndex((was) => was.role === "tools" && was.kind === item.kind);
            if (at >= 0) {
                const was = tail(out)[at];
                out[out.indexOf(was)] = { ...was, calls: [...was.calls, ...(item.calls || [])] };
                continue;
            }
            out.push({ ...item, run });
            continue;
        }
        out.push(item);
    }
    return out;
}

const callKey = (call) => `${call.pos}-${call.index}`;

// renew puts the calls of an arriving tools item that the feed already shows
// in place of the shown ones, and returns the item with the calls still to be
// placed — or null when none are left.
function renew(out, item) {
    const fresh = new Map((item.calls || []).map((call) => [callKey(call), call]));
    if (!fresh.size) return item;
    for (let i = out.length - 1; i >= 0 && fresh.size; i--) {
        const was = out[i];
        if (was.role !== "tools" || !(was.calls || []).some((call) => fresh.has(callKey(call)))) continue;
        out[i] = {
            ...was,
            calls: was.calls.map((call) => {
                const next = fresh.get(callKey(call));
                if (!next) return call;
                fresh.delete(callKey(call));
                return next;
            }),
        };
    }
    const left = (item.calls || []).filter((call) => fresh.has(callKey(call)));
    if (!left.length) return null;
    return left.length === (item.calls || []).length ? item : { ...item, calls: left };
}

// answerOf returns the message that answers a question codex asked without
// waiting: the next message of the person after it in the feed, or one that
// left this screen after the feed's end and has not failed.
function answerOf(question, items, local) {
    return items.find((later) => later.role === "me" && later.pos > question.pos)
        || local.find((row) => row.role === "me" && row.state !== "failed" && row.after >= question.pos);
}

// fromSheet reports whether a message is the answer the sheet of the question
// wrote: the card of the answered round, which carries the questions itself.
function fromSheet(message) {
    if (message.cut) return false;
    const said = panelSaid(message.text);
    return Boolean(said) && said.kind === "asked";
}

// rows returns the feed ready for display, folding one run into a single row.
// Local is the rows this screen sent that the feed has not echoed yet. Asking
// says the screen offers a question codex asked without waiting in the sheet
// of a question, where a question that hangs is answered instead of here.
export function rows(items, local = [], asking = false) {
    const done = new Map();
    const links = new Map();
    const stood = new Map();
    for (const item of items) {
        if (item.role === "taskdone" && item.use) done.set(item.use, item);
        if (item.role === "artifactlink" && item.use) links.set(item.use, item.url);
        if (item.role === "agentstates") {
            for (const agent of item.spawned || []) if (agent.id && agent.state) stood.set(agent.id, agent.state);
        }
    }
    const seen = new Set();
    // The calls of the turn so far: the end of a turn carries their number,
    // the same the calls sheet it opens counts.
    let calls = 0;

    const out = [];
    for (const raw of items) {
        if (HIDDEN.has(raw.role)) continue;
        if (raw.role === "tools") calls += (raw.calls || []).length;
        if (raw.role === "turn") {
            out.push({ ...raw, calls });
            calls = 0;
            continue;
        }
        // A finished task stands where the session read the news: a line of
        // it that arrived earlier, when the news was queued, gives way.
        if (raw.role === "taskdone" && raw.use && done.get(raw.use) !== raw) continue;
        const prev = out[out.length - 1];
        if (raw.role === "ai" && echoesReview(prev, raw)) continue;
        if (LINES.has(raw.role) && prev && prev.role === "toolrow") {
            prev.lines = [...(prev.lines || []), raw];
            continue;
        }
        let item = raw.role === "tools" && done.size ? withDone(raw, done) : raw;
        if (item.role === "artifact") {
            const url = links.get(item.use) || "";
            item = { ...item, url, again: Boolean(url && seen.has(url)) };
            if (url) seen.add(url);
        }
        // A question codex asked without waiting is answered by the next
        // message of the person, wherever it stands after the question. The
        // answer the sheet wrote is the card of the round answered, where it
        // was sent, and the question gives way to it; a message in words of
        // its own leaves the card of the question, saying so. One that hangs
        // is offered in the sheet, not here.
        if (item.role === "question") {
            const next = answerOf(item, items, local);
            if (next ? fromSheet(next) : asking) continue;
            item = { ...item, status: next ? "said" : "open" };
        }
        // An agent stands as the last call to it said: the start knows only
        // that it was started.
        if (item.role === "spawn" && (item.spawned || []).some((agent) => stood.has(agent.id))) {
            item = {
                ...item,
                spawned: item.spawned.map((agent) => (stood.has(agent.id)
                    ? { ...agent, state: stood.get(agent.id) }
                    : agent)),
            };
        }
        const last = out[out.length - 1];
        if (item.role === "mind") {
            item = asThink(item, last && last.role === "toolrow" ? last.run : item.pos);
        }
        if ((item.role === "tools" || item.role === "think")
            && last && last.role === "toolrow" && last.run === item.run) {
            if (item.role === "think") last.think = last.think ? weldThink(last.think, item) : item;
            else last.groups.push(item);
            continue;
        }
        if (item.role === "tools") {
            out.push({ role: "toolrow", run: item.run, pos: item.pos, at: item.at || "", groups: [item] });
            continue;
        }
        if (item.role === "think") {
            out.push({ role: "toolrow", run: item.run, pos: item.pos, at: item.at || "", groups: [], think: item });
            continue;
        }
        out.push(item);
    }
    return out;
}

// echoesReview reports whether an answer of codex says again the review that
// ended right before it: codex writes the explanation and the findings of a
// review as an answer too, and the card of the review already shows both.
function echoesReview(prev, item) {
    if (!prev || prev.role !== "review" || prev.state !== "end") return false;
    const said = String(prev.text || "").trim();
    return said !== "" && String(item.text || "").trim().startsWith(said);
}

function withDone(item, done) {
    const calls = item.calls || [];
    if (!calls.some((call) => call.use && done.has(call.use))) return item;
    return {
        ...item,
        calls: calls.map((call) => {
            const mark = call.use && done.get(call.use);
            return mark
                ? { ...call, done: { status: mark.status, summary: mark.summary, at: mark.at } }
                : call;
        }),
    };
}

// closed reports whether the question has already been answered in this feed.
export function closed(items, use) {
    return Boolean(use) && items.some((item) => item.role === "asked" && item.use === use);
}

// landed reports whether the card of an answer sent from the panel is in the
// feed. A card that names its question is found by the question's id. A
// Gemini transcript keeps no id of the call, so an answer sent with after —
// where the feed ended as it went — takes the first card past that place.
export function landed(items, sent) {
    if (sent.after === undefined) return closed(items, sent.use);
    return items.some((item) => item.role === "asked" && item.pos > sent.after);
}

function tail(items) {
    const out = [];
    for (let i = items.length - 1; i >= 0; i--) {
        if (HIDDEN.has(items[i].role) || LINES.has(items[i].role)) continue;
        if (items[i].role !== "tools" && items[i].role !== "think" && items[i].role !== "mind") break;
        out.unshift(items[i]);
    }
    return out;
}

function mindSpot(item) {
    return {
        at: item.at || "",
        pos: item.pos,
        nth: item.nth || 0,
        index: 0,
        text: item.text || "",
        cut: Boolean(item.cut),
        role: "mind",
    };
}

function asThink(item, run) {
    if (item.role !== "mind") return item.run === run ? item : { ...item, run };
    return {
        role: "think",
        count: 1,
        tokens: 0,
        run,
        pos: item.pos,
        at: item.at || "",
        spots: [mindSpot(item)],
    };
}

// stepOrder puts a run's thoughts and calls in transcript order; inside one
// record a thought precedes the tool calls it led to.
export function stepOrder(a, b) {
    return (a.pos - b.pos)
        || ((a.kind === "think" ? 0 : 1) - (b.kind === "think" ? 0 : 1))
        || ((a.index || 0) - (b.index || 0))
        || ((a.nth || 0) - (b.nth || 0))
        || ((a.seq || 0) - (b.seq || 0));
}

// weld returns a feed where one run is one row again, however it was split.
// Thoughts with text join the run's thinking badge alongside silent blocks;
// two runs starting at the same transcript offset (such as a thought, an
// answer and a call from one record) keep distinct numeric run ids.
export function weld(items) {
    const out = [];
    let spots = new Map();
    let run = null;
    const seenRuns = new Map();
    const nextRun = (base) => {
        const n = seenRuns.get(base) || 0;
        seenRuns.set(base, n + 1);
        return n ? base + n / 1000 : base;
    };
    for (const item of items) {
        if (HIDDEN.has(item.role) || LINES.has(item.role)) {
            out.push(item);
            continue;
        }
        if (item.role !== "tools" && item.role !== "think" && item.role !== "mind") {
            spots = new Map();
            run = null;
            out.push(item);
            continue;
        }
        if (run == null) run = nextRun(item.run ?? item.pos);
        const isThought = item.role === "think" || item.role === "mind";
        const key = isThought ? "think" : `tools:${item.kind}`;
        const next = isThought ? asThink(item, run) : (item.run === run ? item : { ...item, run });
        const at = spots.get(key);
        if (at == null) {
            spots.set(key, out.length);
            out.push(next);
            continue;
        }
        out[at] = isThought ? weldThink(out[at], next) : weldTools(out[at], next);
    }
    return out;
}

function weldTools(was, more) {
    const calls = was.calls || [];
    const seen = new Set(calls.map((call) => `${call.pos}-${call.index}`));
    const fresh = (more.calls || []).filter((call) => !seen.has(`${call.pos}-${call.index}`));
    return fresh.length ? { ...was, calls: [...calls, ...fresh] } : was;
}

function weldThink(was, more) {
    return {
        ...was,
        at: was.at || more.at || "",
        count: was.count + more.count,
        tokens: (was.tokens || 0) + (more.tokens || 0),
        spots: [...(was.spots || []), ...(more.spots || [])],
    };
}

// runCalls returns every call of one run, in event order.
export function runCalls(items, run) {
    return callsOf(items, (item) => item.run === run);
}

// turnCalls returns every call of the turn that ended at this position: the
// runs between the end of the turn before it and this one.
export function turnCalls(items, pos) {
    const end = items.findIndex((item) => item.role === "turn" && item.pos === pos);
    if (end < 0) return [];
    let start = end;
    while (start > 0 && items[start - 1].role !== "turn") start -= 1;
    const runs = new Set(items.slice(start, end)
        .filter((item) => item.role === "tools" || item.role === "think")
        .map((item) => item.run));
    return callsOf(items, (item) => runs.has(item.run));
}

function callsOf(items, pick) {
    const done = new Map();
    for (const item of items) {
        if (item.role === "taskdone" && item.use) done.set(item.use, item);
    }
    const all = [];
    for (const item of items) {
        if (!pick(item)) continue;
        if (item.role === "think") {
            for (const spot of item.spots || []) {
                all.push({ ...spot, kind: "think", still: !spot.text });
            }
            continue;
        }
        if (item.role !== "tools") continue;
        for (const call of item.calls || []) {
            const mark = call.use && done.get(call.use);
            all.push({
                ...call,
                kind: item.kind,
                done: mark ? { status: mark.status, summary: mark.summary, at: mark.at } : undefined,
            });
        }
    }
    return all.sort(stepOrder);
}
