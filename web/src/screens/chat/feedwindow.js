// The feed window: the first read, paging upwards and the stream of new items,
// and a window around one item away from the end of the conversation.

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { merge } from "./feed.js";
import { idParam, parentParam } from "./api.js";
import { explainRemote, nodeIdOf, nodeOf, onNodeOnline } from "../../nodes.js";

export const PAGE = 40;

// A window around an item asks for this many items on either side of it: one
// page in all, the item in the middle of it.
const AROUND = PAGE / 2;

const FRESH_RETRY_MS = 3000;

const CLOSED = 2;

// The feed counts as being at its end within this many pixels of the bottom: a
// reader who nudged the last message a line up is still carried along by the
// next one, and the jump button does not appear for that nudge either.
const END_SLACK = 120;

// nearEnd reports whether the box is scrolled to its end, with the slack. It
// is the one rule behind both the stickiness of the feed and the jump button:
// two rules here would leave a feed that follows new messages while the button
// says it does not, or the other way round.
export function nearEnd(box) {
    return box.scrollHeight - box.scrollTop - box.clientHeight < END_SLACK;
}

const POSITIONS_KEY = "aacpanel.feedPositions";
const POSITIONS_MAX = 50;
const POSITION_WAIT_MS = 300;
let left = null;
const pendingPositions = new Map();
let positionTimer = null;
let positionsDirty = false;

function positions() {
    if (left !== null) return left;
    left = {};
    try {
        const all = JSON.parse(localStorage.getItem(POSITIONS_KEY) || "{}");
        left = Object.fromEntries(Object.entries(all || {}).filter(([, at]) =>
            at && Number.isSafeInteger(at.pos) && at.pos >= 0 && Number.isFinite(at.offset)).slice(-POSITIONS_MAX));
    } catch {
    }
    return left;
}

// The rows of the conversation on screen: a position is a place in one
// transcript, and the rows of an earlier conversation carry none (see FeedGrid).
const feedRows = (box) => [...box.querySelectorAll(".feedrow[data-pos]")];
const edgeOf = (box) => box.getBoundingClientRect().top + box.clientTop;
const roleOf = (row) => row.className.match(/\br-(\S+)/)?.[1] || "";
const sameRow = (row, at) => Number(row.dataset.pos) === at.pos
    && (!at.role || roleOf(row) === at.role) && Number(row.dataset.nth || 0) === (at.nth || 0);

function previousRow(box) {
    const edge = edgeOf(box);
    return [...box.querySelectorAll(".feedrow:has(.msg.me[data-human])")]
        .reverse().find((row) => row.getBoundingClientRect().top < edge - 1);
}

// feedKey names a feed: the conversation, and for an agent its own feed inside it.
export function feedKey(name, id) {
    return id ? `id:${id}` : `name:${name}`;
}

// A row survives a fresh tail read; a scrollTop does not. The end needs no
// record: returning there follows the messages that arrived while away.
export function keepAt(key, box, end = box && nearEnd(box)) {
    if (!box) return;
    const all = positions();
    if (end) {
        positionsDirty ||= Object.hasOwn(all, key);
        delete all[key];
        pendingPositions.delete(key);
    } else {
        pendingPositions.set(key, box);
    }
    clearTimeout(positionTimer);
    positionTimer = pendingPositions.size || positionsDirty ? setTimeout(flushAt, POSITION_WAIT_MS) : null;
}

// Flush before the box leaves the document: detached rows have no geometry.
export function flushAt() {
    clearTimeout(positionTimer);
    positionTimer = null;
    const all = positions();
    for (const [key, box] of pendingPositions) {
        if (box.isConnected === false || box.clientHeight === 0) continue;
        const edge = edgeOf(box), rows = feedRows(box);
        const row = rows.find((el) => el.getBoundingClientRect().bottom > edge) || rows.at(-1);
        if (!row) continue;
        delete all[key];
        all[key] = { pos: Number(row.dataset.pos), offset: edge - row.getBoundingClientRect().top,
            role: roleOf(row), nth: Number(row.dataset.nth || 0) };
        positionsDirty = true;
    }
    pendingPositions.clear();
    if (!positionsDirty) return;
    positionsDirty = false;
    left = Object.fromEntries(Object.entries(all).slice(-POSITIONS_MAX));
    try {
        if (Object.keys(left).length) localStorage.setItem(POSITIONS_KEY, JSON.stringify(left));
        else localStorage.removeItem(POSITIONS_KEY);
    } catch {
    }
}

// leftAt returns where the feed was left, or null for a feed never seen scrolled.
export function leftAt(key) {
    return positions()[key] || null;
}

// wakeNeeded reports whether the feed stream should be reopened.
export function wakeNeeded(visibility, readyState) {
    if (visibility !== "visible") return false;
    return readyState == null || readyState === CLOSED;
}

// JumpToEnd renders the button that takes a scrolled-up feed to its end. It
// lives inside the feed as its last child: the feed's own bottom edge is the
// one place that stays above the composer, the chips and whatever else stands
// under the feed, on every screen and with nothing under it at all. Over a
// window away from the end it says so in words: the end it goes back to is not
// below the rows on screen, and a bare arrow reads as one more page down.
export function JumpToEnd({ onJump, away }) {
    return html`
        <button class=${`feedjump${away ? " feedaway" : ""}`} type="button"
                aria-label=${away ? "back to the end of the conversation" : "to the end of the conversation"}
                onClick=${onJump}>${away && html`<span>Back to the end</span>`}${Icon.chevron()}</button>
    `;
}

// JumpToPrevious renders the button that takes the feed up to the person's
// message above the top of the screen. It stands over the jump to the end, and
// in its place when the feed is at its end.
export function JumpToPrevious({ onJump, above }) {
    return html`<button class=${`feedjump feedprevious${above ? " feedabove" : ""}`} type="button"
                       aria-label="to your previous message" onClick=${onJump}>${Icon.chevron()}</button>`;
}

// What stands above the start of the conversation: the ones the session ran
// before it, each a run of its own, the oldest first. Two conversations hold the
// same positions, so their items are never one list. next is the conversation
// found above the top run and not read yet; end says there is none.
const NO_PAST = { runs: [], next: null, end: false };

// The pair of a restart is written down when the restart answers, and the new
// conversation is on screen before that: one that began this lately, or has
// nothing in it yet, is asked about again when nothing was found above it.
const YOUNG_MS = 60000;

// beforeThat asks which conversation the one at this address took over from.
// A refusal is no answer: the chain ends there, and the feed stays as it was read.
async function beforeThat(address) {
    try {
        const r = await fetch(`/api/chat/previous?${address}`);
        return r.ok ? await r.json() : {};
    } catch {
        return {};
    }
}

// useFeedWindow returns the feed and everything needed to show it.
//
// The feed shows one of two lists. The tail is the end of the conversation: the
// first read, the pages above it and whatever the stream brings. A window away
// from the end is a piece around one item, asked for by show(pos) when the item
// is not among the rows on screen; it pages up as the tail does and down past
// its own last row. While the window is on screen the tail goes on taking the
// stream out of sight — the rows the reader is looking at do not move under new
// messages — and toEnd puts the tail back, at its end, with everything that
// arrived in between.
//
// With earlier, the list on screen that has reached its start goes on with the
// conversations the session ran before this one, by the same pages and the same
// sentinel. They are kept apart from both lists: a window in the middle of the
// conversation hides them and does not lose them.
export function useFeedWindow({ name, id, parent = "", live, earlier = false }) {
    const [state, setState] = useState({ kind: "loading", items: [] });
    const [more, setMore] = useState(false);
    const feedRef = useRef(null);
    const topRef = useRef(null);
    const bottomRef = useRef(null);
    const busyRef = useRef(false);
    const upReadRef = useRef(null);
    const upMoreRef = useRef(false);
    const ownMoreRef = useRef(false);
    const unaskedRef = useRef(false);
    const previousJumpRef = useRef(null);
    const previousAtRef = useRef(null);
    const [hasPrevious, setHasPrevious] = useState(false);
    const lastRef = useRef(null);
    const firstRef = useRef(null);
    const stickRef = useRef(true);
    const followedRef = useRef(0);
    const seenRef = useRef(null);
    const putRef = useRef(null);
    const putKeyRef = useRef("");
    const restoringRef = useRef(null);
    const settledRef = useRef(null);
    const watchRef = useRef(null);
    const contentsRef = useRef(new Set());
    const [atEnd, setAtEnd] = useState(true);
    // The window away from the end, or null while the tail is on screen. The
    // ref is what callbacks made in an earlier render read; trip tells one
    // window from the next, so a page asked for one is not sewn onto another.
    const [away, setAway] = useState(null);
    const awayRef = useRef(null);
    const tripRef = useRef(0);
    const tailRef = useRef(state.items);
    tailRef.current = state.items;
    // drawnRef holds what show() waits on: called once the window it asked for
    // is on screen. homeRef says the window was left for the end of the tail.
    const drawnRef = useRef(null);
    const homeRef = useRef(false);

    const base = `session=${encodeURIComponent(name)}${idParam(id)}${parentParam(parent)}`;
    const baseRef = useRef(base);
    baseRef.current = base;

    // What was read for another address is not the past of this one.
    const [kept, setKept] = useState(NO_PAST);
    const past = kept.of === base ? kept : NO_PAST;
    const pastRef = useRef(past);
    pastRef.current = past;
    const askedRef = useRef(null);
    const keepPast = (next) => {
        pastRef.current = { ...pastRef.current, ...next, of: base };
        setKept(pastRef.current);
    };

    // The key of the feed is read out of a ref: an observer or a listener made for one
    // box outlives the render that made it, and would go on writing the position of a
    // feed the reader has already left.
    const keyRef = useRef("");
    const flushFeed = useCallback(() => {
        const box = feedRef.current;
        if (box && !restoringRef.current && putKeyRef.current === keyRef.current) {
            const at = settledRef.current;
            const following = stickRef.current && at?.box === box && at.top === box.scrollTop;
            keepAt(keyRef.current, box, !awayRef.current && (nearEnd(box) || following));
        }
        flushAt();
    }, []);
    const bindFeed = useCallback((box) => {
        if (feedRef.current && feedRef.current !== box) flushFeed();
        feedRef.current = box;
    }, [flushFeed]);
    const key = feedKey(name, id);
    // A key changes during render while the preceding rows are still in place.
    if (keyRef.current && keyRef.current !== key) flushFeed();
    keyRef.current = key;

    useEffect(() => {
        const hidden = () => { if (document.visibilityState === "hidden") flushFeed(); };
        window.addEventListener("pagehide", flushFeed);
        document.addEventListener("visibilitychange", hidden);
        return () => {
            window.removeEventListener("pagehide", flushFeed);
            document.removeEventListener("visibilitychange", hidden);
        };
    }, [flushFeed]);

    const readPrevious = (box) => setHasPrevious(Boolean(box && (upMoreRef.current || previousRow(box))));

    // settle reads the position of the box once and tells both sides of it, and the
    // feed is written down where it stands — every scroll of the box comes through
    // here, the reader's own and the ones the feed makes for itself. The bottom of a
    // window away from the end is not the end: there the feed neither follows new
    // messages nor hides the way back.
    const settle = (box) => {
        readPrevious(box);
        if (restoringRef.current || box !== feedRef.current || putKeyRef.current !== keyRef.current) return;
        const paused = previousAtRef.current;
        if (paused && (paused.box !== box || paused.top !== box.scrollTop)) previousAtRef.current = null;
        // A jump within the end's slack stays paused until the reader moves on.
        const near = !awayRef.current && !previousJumpRef.current && !previousAtRef.current && nearEnd(box);
        const at = settledRef.current;
        // A queued scroll can arrive after a card grows, with the offset unchanged.
        // That is still following the end; the resize observer catches up with it.
        if (!near && stickRef.current && at?.box === box && at.top === box.scrollTop) return;
        stickRef.current = near;
        setAtEnd(near);
        settledRef.current = { box, top: box.scrollTop };
        keepAt(keyRef.current, box, near);
    };

    // A conversation with nothing in it yet is open as one that was read is: what
    // stands above it scrolls, and is followed to its end.
    const opened = state.kind === "ready" || state.kind === "fresh";

    // leave puts a window on screen in place of the tail, or the tail back in
    // place of a window.
    const leave = (win) => {
        awayRef.current = win;
        stickRef.current = !win;
        setAway(win);
        if (win) setAtEnd(false);
    };

    // put returns a box to where the feed was left: to the end if the feed was
    // following new messages there — the end as it is now, not as it was on leaving —
    // and to the same row if it was scrolled up. A feed nobody has scrolled counts
    // as being at its end, which is where a feed opens. A feed too short to scroll
    // is put as well: left unsaid, the box would still answer for the conversation
    // before it, and coming back there, empty until its rows are read, it would pass
    // for that one left at its end and lose its place. A place left in a
    // conversation waits for its rows.
    const put = (box) => {
        if (!opened || restoringRef.current) return;
        const at = leftAt(keyRef.current);
        if (at && state.kind === "fresh") return;
        putRef.current = box;
        putKeyRef.current = keyRef.current;
        if (!at) {
            box.scrollTop = box.scrollHeight;
            settle(box);
            return;
        }
        stickRef.current = false;
        const restore = { key: keyRef.current, box };
        restoringRef.current = restore;
        const finish = () => {
            if (restoringRef.current !== restore || keyRef.current !== restore.key || feedRef.current !== box) return;
            const rows = feedRows(box);
            const row = rows.find((el) => sameRow(el, at)) || rows.reduce((best, el) =>
                !best || Math.abs(Number(el.dataset.pos) - at.pos) < Math.abs(Number(best.dataset.pos) - at.pos) ? el : best, null);
            restoringRef.current = null;
            if (!row) { toEnd(); return; }
            box.scrollTop += row.getBoundingClientRect().top - edgeOf(box) + (sameRow(row, at) ? at.offset : 0);
            settle(box);
        };
        if (feedRows(box).some((row) => sameRow(row, at))) finish();
        else show(at.pos, restore).then(finish, finish);
    };

    useEffect(() => {
        const at = leftAt(feedKey(name, id));
        awayRef.current = null;
        restoringRef.current = null;
        settledRef.current = null;
        homeRef.current = false;
        previousJumpRef.current = null;
        previousAtRef.current = null;
        setHasPrevious(false);
        setAway(null);
        stickRef.current = !at;
        putRef.current = null;
        // A feed left scrolled up gets its button back from the reading of the box it
        // is put into, not before: until then there is nothing to jump away from.
        setAtEnd(true);
    }, [name, id]);

    const remoteNode = nodeOf(name);
    const remoteNodeId = nodeIdOf(name);
    const stateKindRef = useRef(state.kind);
    stateKindRef.current = state.kind;
    const [retryTick, setRetryTick] = useState(0);
    useEffect(() => {
        if (!remoteNodeId) return undefined;
        return onNodeOnline((id) => {
            if (id === remoteNodeId && stateKindRef.current === "failed") setRetryTick((n) => n + 1);
        });
    }, [remoteNodeId]);

    useEffect(() => {
        let alive = true;
        let waiting = null;
        const running = Boolean(live);

        const load = () => fetch(`/api/chat?${base}&limit=${PAGE}`)
            .then(async (r) => {
                if (!r.ok) {
                    const text = (await r.text()).trim();
                    const msg = (remoteNode && explainRemote(r.status, text, remoteNode.name)) || text || `response ${r.status}`;
                    const err = new Error(msg);
                    err.status = r.status;
                    throw err;
                }
                return r.json();
            })
            .then((data) => {
                if (!alive) return;
                if (waiting) {
                    clearInterval(waiting);
                    waiting = null;
                }
                firstRef.current = data.first;
                lastRef.current = data.last;
                setMore(Boolean(data.moreBefore));
                setState({ kind: "ready", items: data.items || [], total: data.total || 0,
                           work: data.state || null });
            })
            .catch((e) => {
                if (!alive) return;
                if (running && e.status === 404) {
                    setState({ kind: "fresh", items: [] });
                    if (!waiting) waiting = setInterval(load, FRESH_RETRY_MS);
                    return;
                }
                setState({ kind: "failed", items: [], error: String(e.message || e) });
            });

        setState({ kind: "loading", items: [] });
        load();
        return () => {
            alive = false;
            if (waiting) clearInterval(waiting);
        };
    }, [name, id, parent, retryTick]);

    const isLive = Boolean(live);
    useEffect(() => {
        if (!isLive || state.kind !== "ready") return undefined;
        let es = null;
        const open = () => {
            if (es) es.close();
            const from = lastRef.current == null ? "" : `&after=${lastRef.current}`;
            es = new EventSource(`/api/chat/stream?${base}${from}`);
            wire(es);
            return es;
        };
        const wire = (es) => {
            es.addEventListener("state", (ev) => {
                try {
                    setState((prev) => ({ ...prev, work: JSON.parse(ev.data) }));
                } catch {
                }
            });
            es.addEventListener("chat", (ev) => {
                let payload;
                try {
                    payload = JSON.parse(ev.data);
                } catch {
                    return;
                }
                const items = payload.items || [];
                if (!items.length) return;
                lastRef.current = items.reduce((max, i) => (i.pos > max ? i.pos : max), lastRef.current ?? 0);
                setState((prev) => ({ ...prev, items: merge(prev.items, items), total: payload.total || prev.total }));
            });
        };

        open();

        const wake = () => {
            if (wakeNeeded(document.visibilityState, es && es.readyState)) open();
        };
        const offOnline = remoteNodeId
            ? onNodeOnline((nid) => { if (nid === remoteNodeId) open(); })
            : () => {};
        document.addEventListener("visibilitychange", wake);

        return () => {
            offOnline();
            document.removeEventListener("visibilitychange", wake);
            if (es) es.close();
        };
    }, [name, id, parent, isLive, state.kind, remoteNodeId]);

    // The box of the feed comes and goes under a window that stays: the screen builds
    // it anew every time it returns from the terminal or from an agent. A new box
    // starts at the top of the conversation, and an observer left on the old one
    // watches a node nobody can see — so every render looks for the box, and a box
    // that is new is watched and put back where the reader left the feed.
    useLayoutEffect(() => {
        const box = feedRef.current;
        if (box !== seenRef.current) {
            seenRef.current = box;
            followedRef.current = 0;
            contentsRef.current.clear();
            if (watchRef.current) {
                watchRef.current.disconnect();
                watchRef.current = null;
            }
            // A box that grows while the feed is scrolled up may now reach the end
            // by itself; without a scroll event nobody would notice, and the button
            // would stay for an end already in view.
            if (box && typeof ResizeObserver === "function") {
                const ro = new ResizeObserver(() => {
                    if (stickRef.current) box.scrollTop = box.scrollHeight;
                    else settle(box);
                });
                ro.observe(box);
                watchRef.current = ro;
            }
        }
        // Rows and the timeline grow after the items are drawn, without resizing
        // the scroll box. Observe its contents too, but only subscribe new nodes:
        // observing the same node again would schedule another resize callback.
        if (box && watchRef.current) {
            const children = new Set(box.children);
            for (const child of contentsRef.current) {
                if (!children.has(child)) watchRef.current.unobserve(child);
            }
            for (const child of children) {
                if (!contentsRef.current.has(child)) watchRef.current.observe(child);
            }
            contentsRef.current = children;
        }
        if (box && putRef.current !== box) put(box);
        // Rows and jump buttons can grow during this render. Follow before
        // paint, so leaving now cannot save a position short of the end. Only
        // growth is followed: a render that changed nothing in height — a
        // ticking timer under a finger dragging the feed up — leaves the
        // scroll to the reader.
        if (box && opened && stickRef.current && !restoringRef.current
            && putKeyRef.current === keyRef.current && box.scrollHeight !== followedRef.current) {
            followedRef.current = box.scrollHeight;
            box.scrollTop = box.scrollHeight;
            settle(box);
        }
        readPrevious(box);
    });

    useEffect(() => () => {
        restoringRef.current = null;
        previousJumpRef.current = null;
        if (drawnRef.current) drawnRef.current(false);
        if (watchRef.current) watchRef.current.disconnect();
    }, []);

    // A window put on screen: show() goes on once its rows are drawn. The tail
    // put back by toEnd: the box goes to its end — the end as it is now, with
    // what the stream brought while the window was on screen.
    useLayoutEffect(() => {
        const drawn = drawnRef.current;
        if (away && drawn) {
            drawnRef.current = null;
            drawn(true);
        }
        if (away || !homeRef.current) return;
        homeRef.current = false;
        const box = feedRef.current;
        if (!box) return;
        box.scrollTop = box.scrollHeight;
        settle(box);
    }, [away]);

    // ask reads a piece of a conversation, this one unless another is named:
    // what comes before a position or after it, or its end.
    const ask = async (where, limit, of = "") => {
        const r = await fetch(`/api/chat?${of ? addressOf(of) : baseRef.current}&limit=${limit}${where && `&${where}`}`);
        if (!r.ok) throw new Error((await r.text()).trim() || `response ${r.status}`);
        return r.json();
    };

    // trip names the list on screen: the tail, or one window away from the end.
    const tripOf = () => (awayRef.current ? awayRef.current.trip : 0);

    const addressOf = (of) => `session=${encodeURIComponent(name)}${idParam(of)}`;

    // askPast finds the conversation above the top run, asked once however many
    // wait for the answer. One met in the chain already ends it.
    const askPast = () => {
        const top = pastRef.current.runs[0];
        const address = top ? addressOf(top.id) : base;
        if (askedRef.current && askedRef.current.address === address) return askedRef.current.going;
        const asked = { address };
        askedRef.current = asked;
        asked.going = beforeThat(address).then((said) => {
            if (askedRef.current === asked) askedRef.current = null;
            if (baseRef.current !== base) return;
            const found = said.conversation;
            const met = found === id || pastRef.current.runs.some((run) => run.id === found);
            keepPast(found && !met ? { next: { id: found, at: said.at, reason: said.reason } }
                : { end: true, since: pastRef.current.since || Date.now() });
        });
        return asked.going;
    };

    // readPast reads the next piece of the past: the end of the conversation
    // found above, which becomes the top run, or a page above in the top run.
    const readPast = async (still) => {
        if (unaskedRef.current) await askPast();
        const { next, runs } = pastRef.current;
        const [top, ...rest] = runs;
        if (!still() || !(next || (top && top.more))) return false;
        const data = next ? await ask("", PAGE, next.id) : await ask(`before=${top.first}`, PAGE, top.id);
        if (!still()) return false;
        const items = data.items || [];
        if (next) {
            keepPast({ next: null, runs: [
                { ...next, items, first: data.first, more: Boolean(data.moreBefore) && data.first != null }, ...runs] });
            return true;
        }
        const advanced = data.first != null && data.first < top.first;
        keepPast({ runs: [{ ...top, items: merge(items, top.items), first: data.first ?? top.first,
                            more: Boolean(data.moreBefore) && advanced }, ...rest] });
        return advanced;
    };

    const readOwn = async (win, before, still) => {
        const data = await ask(`before=${before}`, PAGE);
        if (!still()) return false;
        const advanced = data.first != null && data.first < before;
        const moreBefore = Boolean(data.moreBefore) && advanced;
        if (win) {
            const now = awayRef.current;
            leave({ ...now, items: merge(data.items || [], now.items),
                    first: data.first ?? before, moreBefore });
        } else {
            firstRef.current = data.first ?? before;
            setMore(moreBefore);
            setState((prev) => ({ ...prev, items: merge(data.items || [], prev.items) }));
        }
        return advanced;
    };

    const loadUp = () => {
        if (upReadRef.current) return upReadRef.current;
        const box = feedRef.current;
        const win = awayRef.current;
        const own = ownMoreRef.current;
        const before = win ? win.first : firstRef.current;
        if ((own && before == null) || !box || busyRef.current || restoringRef.current || baseRef.current !== base) {
            return Promise.resolve(false);
        }
        busyRef.current = true;
        const trip = tripOf();
        const still = () => baseRef.current === base && tripOf() === trip;
        const wasHeight = box.scrollHeight;
        const wasTop = box.scrollTop;
        const read = async () => {
            try {
                const advanced = own ? await readOwn(win, before, still) : await readPast(still);
                if (!own && !advanced) return false;
                // The page grows over the rows the reader is on, and the box keeps them
                // where they were — unless another list took the screen meanwhile.
                await new Promise((resolve) => requestAnimationFrame(() => {
                    if (still()) box.scrollTop = wasTop + (box.scrollHeight - wasHeight);
                    resolve();
                }));
                return advanced;
            } catch (e) {
                if (!still()) return false;
                if (!own) {
                    const [top, ...rest] = pastRef.current.runs;
                    keepPast({ next: null, end: true, runs: top ? [{ ...top, more: false }, ...rest] : [] });
                    return false;
                }
                if (win) {
                    leave({ ...awayRef.current, moreBefore: false });
                } else {
                    setMore(false);
                }
                setState((prev) => ({ ...prev, note: String(e.message || e) }));
                return false;
            } finally {
                busyRef.current = false;
            }
        };
        upReadRef.current = read().finally(() => { upReadRef.current = null; });
        return upReadRef.current;
    };

    // loadDown takes a window away from the end a page further down. A page
    // after a position has no word for "there is more": a full page says there
    // may be, a short one that the end of the conversation is reached.
    const loadDown = async () => {
        const box = feedRef.current;
        const win = awayRef.current;
        if (!win || !win.moreAfter || !box || busyRef.current || restoringRef.current) return;
        busyRef.current = true;
        try {
            const data = await ask(`after=${win.last}`, PAGE);
            if (tripOf() !== win.trip) return;
            const now = awayRef.current;
            const items = data.items || [];
            leave({ ...now, items: merge(now.items, items), last: data.last ?? now.last,
                    moreAfter: items.filter((item) => item.pos > now.last).length >= PAGE });
        } catch (e) {
            if (tripOf() === win.trip) leave({ ...awayRef.current, moreAfter: false });
            setState((prev) => ({ ...prev, note: String(e.message || e) }));
        } finally {
            busyRef.current = false;
        }
    };

    // show makes the item at a position part of the list on screen, and resolves
    // once it is drawn: at once for an item already there, otherwise after a
    // window around it has been read and has taken the place of the list. The
    // window is two reads side by side — up to the item and past it — since a
    // position names a record, not a count of rows to step back by. Resolves
    // false when the conversation changed under the reads.
    const show = async (pos, restore = null) => {
        if (!restore) restoringRef.current = null;
        const shown = awayRef.current ? awayRef.current.items : tailRef.current;
        if (shown.some((item) => item.pos === pos)) return true;
        const key = keyRef.current;
        const [up, down] = await Promise.all([ask(`before=${pos + 1}`, AROUND), ask(`after=${pos}`, AROUND)]);
        if (keyRef.current !== key || (restore && restoringRef.current !== restore)) return false;
        const later = (down.items || []).filter((item) => item.pos > pos).length;
        tripRef.current += 1;
        // A window asked for while another was still on its way takes its place:
        // the one before it will not be drawn.
        if (drawnRef.current) drawnRef.current(false);
        const drawn = new Promise((resolve) => { drawnRef.current = resolve; });
        leave({
            trip: tripRef.current,
            items: merge(up.items || [], down.items || []),
            first: up.first ?? pos,
            last: down.last ?? pos,
            moreBefore: Boolean(up.moreBefore),
            moreAfter: later >= AROUND,
        });
        return drawn;
    };

    const shownItems = away ? away.items : state.items;
    const ownMore = state.kind === "ready" && (away ? away.moreBefore : more);
    const atStart = opened && !ownMore;
    const pastMore = Boolean(past.next || (past.runs.length && past.runs[0].more));
    const upMore = ownMore || (atStart && pastMore);
    const unasked = earlier && atStart && !pastMore && !past.end;
    ownMoreRef.current = ownMore;
    upMoreRef.current = upMore;
    unaskedRef.current = unasked;
    const downMore = Boolean(away && away.moreAfter);

    useEffect(() => {
        if (unasked) askPast();
    }, [unasked, base]);

    const began = state.items.length ? state.items[0].at : null;
    const alone = earlier && isLive && atStart && past.end && past.runs.length === 0;
    useEffect(() => {
        if (!alone || Math.abs(Date.now() - (began ? Date.parse(began) : past.since)) > YOUNG_MS) return undefined;
        const timer = setTimeout(() => keepPast({ end: false }), FRESH_RETRY_MS);
        return () => clearTimeout(timer);
    }, [alone, began, past]);

    useEffect(() => {
        if (!upMore) return undefined;
        const box = feedRef.current;
        const sentinel = topRef.current;
        if (!box || !sentinel || typeof IntersectionObserver !== "function") return undefined;

        const io = new IntersectionObserver((entries) => {
            if (!previousJumpRef.current && entries.some((e) => e.isIntersecting)) loadUp();
        }, { root: box, rootMargin: "300px 0px 0px 0px" });
        io.observe(sentinel);
        return () => io.disconnect();
    }, [upMore, state.kind, shownItems.length, away, past]);

    useEffect(() => {
        if (!downMore || state.kind !== "ready") return undefined;
        const box = feedRef.current;
        const sentinel = bottomRef.current;
        if (!box || !sentinel || typeof IntersectionObserver !== "function") return undefined;

        const io = new IntersectionObserver((entries) => {
            if (entries.some((e) => e.isIntersecting)) loadDown();
        }, { root: box, rootMargin: "0px 0px 300px 0px" });
        io.observe(sentinel);
        return () => io.disconnect();
    }, [downMore, state.kind, shownItems.length, away]);

    const onScroll = (event) => settle(event.currentTarget);

    const toPrevious = async () => {
        const box = feedRef.current;
        if (!box || previousJumpRef.current) return;
        const jump = { key: keyRef.current, trip: tripOf() };
        previousJumpRef.current = jump;
        // Stop following before the first read or scroll: a resize or an
        // arriving message must not take the reader back to the tail.
        stickRef.current = false;
        previousAtRef.current = { box, top: box.scrollTop };
        setAtEnd(false);
        try {
            while (previousJumpRef.current === jump && keyRef.current === jump.key
                && tripOf() === jump.trip && feedRef.current === box) {
                if (upReadRef.current) {
                    if (!await upReadRef.current) break;
                    continue;
                }
                const row = previousRow(box);
                if (row) {
                    box.scrollTop += row.getBoundingClientRect().top - edgeOf(box) - 12;
                    previousAtRef.current = { box, top: box.scrollTop };
                    settle(box);
                    return;
                }
                if (!(upMoreRef.current || unaskedRef.current) || !await loadUp()) break;
            }
        } finally {
            if (previousJumpRef.current === jump) {
                previousJumpRef.current = null;
                readPrevious(box);
            }
        }
    };

    // toEnd takes the feed to its end and makes it follow new messages again.
    // From a window away from the end that is the tail put back, and the box
    // goes to its end once the tail is drawn.
    const toEnd = () => {
        const box = feedRef.current;
        if (!box) return;
        previousJumpRef.current = null;
        previousAtRef.current = null;
        restoringRef.current = null;
        if (awayRef.current) {
            homeRef.current = true;
            leave(null);
            return;
        }
        box.scrollTop = box.scrollHeight;
        settle(box);
    };

    // stay stops following the bottom of the feed so expanding a cut message in
    // place keeps the reader at the cut point instead of jumping past the text.
    const stay = useCallback(() => {
        stickRef.current = false;
    }, []);

    return {
        state, shown: shownItems, away: Boolean(away), more: upMore, later: downMore,
        past: atStart ? past.runs : NO_PAST.runs,
        feedRef, bindFeed, topRef, bottomRef, onScroll, atEnd, toEnd, show, hasPrevious, toPrevious, stay, flushFeed,
    };
}
