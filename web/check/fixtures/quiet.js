// What a fixture waits on after it acts: the screen has come to rest. A pause
// guessed in milliseconds is either longer than the screen needs, and every
// run of the check pays for it, or shorter than a loaded machine gives the
// screen, and the fixture reads a screen still on its way. The screen says
// itself when it is done: the fake host has answered everything it was
// asked, nothing the page set off is due within a second, nothing moves, and
// the document stands still.

let asked = 0;
const idleWaiters = [];

function noteDone() {
    asked -= 1;
    if (asked === 0 && idleWaiters.length > 0) {
        const wake = idleWaiters.splice(0, idleWaiters.length);
        for (const fn of wake) fn();
    }
}

function waitIdle(end) {
    if (asked === 0) return Promise.resolve();
    const left = end - wall();
    if (left <= 0) return Promise.resolve();
    return new Promise((resolve) => {
        let done = false;
        const finish = () => {
            if (done) return;
            done = true;
            clearTimer(timer);
            resolve();
        };
        const timer = setTimer(finish, left);
        idleWaiters.push(finish);
    });
}

// counted wraps the fake host of a fixture: a request asked and not yet
// answered is something the screen still waits on.
export function counted(fake) {
    return (...args) => {
        asked += 1;
        return Promise.resolve()
            .then(() => fake(...args))
            .finally(noteDone);
    };
}

// An answer is read after it comes, and the read is a task of its own: on a
// loaded machine the screen still waits on the body of an answer frames after
// the answer itself came.
for (const read of ["json", "text", "arrayBuffer", "blob", "formData"]) {
    const plain = Response.prototype[read];
    Response.prototype[read] = function (...args) {
        asked += 1;
        return plain.apply(this, args).finally(noteDone);
    };
}

// A timer of the page due within soonMs is a step the screen is about to
// take — a debounced save, a search that waits for the typing to stop, a
// press held long enough — and the fixture waits for it as it would for an
// answer: a check that nothing happened is worth something only once the
// step that would have done it has run. A longer one — a toast's lifetime, a
// deadline, a poll — is the screen's own time, and a fixture that means to
// read past it says so with a pause of its own.
const soonMs = 1000;
const soon = new Map();
const setTimer = window.setTimeout.bind(window);
const clearTimer = window.clearTimeout.bind(window);
window.setTimeout = (fn, ms, ...args) => {
    const delay = Number(ms);
    if (typeof fn !== "function" || delay > soonMs) return setTimer(fn, ms, ...args);
    const id = setTimer((...given) => {
        soon.delete(id);
        fn(...given);
    }, ms, ...args);
    soon.set(id, { fn, args, due: wall() + (Number.isFinite(delay) ? Math.max(0, delay) : 0) });
    return id;
};
window.clearTimeout = (id) => {
    soon.delete(id);
    clearTimer(id);
};

const frame = () => new Promise((resolve) => requestAnimationFrame(() => resolve()));
const tick = () => new Promise((resolve) => setTimer(resolve, 0));

// The deadline is the wall clock's, taken before a fixture may drive the
// page's own clock: a fixture that hands out frames faster than the screen
// draws them still gives the page its seconds to settle.
const wall = performance.now.bind(performance);

// arrive takes every transition and animation of the page that ends by itself
// to its end, and says whether there was one. What a fixture reads is where
// the screen comes to rest — the end of a transition is the style the rules
// give, and its end event fires as it would — so the run does not sit out the
// motion on the way. One that loops — a spinner, a pulse — never ends and is
// left alone.
function arrive() {
    let moved = false;
    for (const a of document.getAnimations()) {
        if (a.playState !== "running" || !a.effect || !Number.isFinite(a.effect.getComputedTiming().endTime)) continue;
        a.finish();
        moved = true;
    }
    return moved;
}

// quiet resolves with true once the fake host has answered everything, no
// timer of the page is due soon, nothing moves, and one clean frame() + tick()
// iteration changes nothing in the document: frame() lets pending renders and
// Preact's rAF step run, and tick() runs the setTimeout(j, 0) effect it queued.
// Pending short timers are fired in due order once the DOM and requests are
// idle, up to maxFlush times per quiet(), so debounces do not stall tests in
// wall time while self-rescheduling loops fall back to real time. It gives up
// after ms with false, and the fixture reads what is there — a screen that
// never settles is a finding, not a hang.
export async function quiet(ms = 3000) {
    let changed = true;
    const seen = new MutationObserver(() => { changed = true; });
    seen.observe(document, { subtree: true, childList: true, attributes: true, characterData: true });
    const end = wall() + ms;
    const maxFlush = 24;
    let still = 0;
    let flushed = 0;
    try {
        await Promise.resolve();
        await Promise.resolve();
        while (wall() < end) {
            if (asked > 0) {
                await waitIdle(end);
                await tick();
            }
            await Promise.resolve();
            await Promise.resolve();
            changed = arrive();
            await frame();
            await tick();
            await Promise.resolve();
            await Promise.resolve();
            if (changed || asked > 0 || arrive()) {
                still = 0;
                continue;
            }
            if (soon.size > 0) {
                if (flushed < maxFlush) {
                    let nextId = null;
                    let nextEntry = null;
                    for (const [id, entry] of soon) {
                        if (!nextEntry || entry.due < nextEntry.due) {
                            nextId = id;
                            nextEntry = entry;
                        }
                    }
                    clearTimer(nextId);
                    soon.delete(nextId);
                    flushed += 1;
                    still = 0;
                    nextEntry.fn(...nextEntry.args);
                    await Promise.resolve();
                    await Promise.resolve();
                    continue;
                }
                still = 0;
                continue;
            }
            still += 1;
            if (still >= 1) return true;
        }
        return false;
    } finally {
        seen.disconnect();
    }
}
