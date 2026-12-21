// Store and API client for panel-wide session list preferences
// (`showClosed` and `listCards`), backed by GET/PUT /api/settings/sessions.

import { useEffect, useState } from "preact/hooks";

export const LIST_CARDS_MIN = 1;
export const LIST_CARDS_MAX = 100;

// Closed conversations stay out of the list until the person asks for them.
export const DEFAULT_SESSION_PREFS = Object.freeze({
    showClosed: false,
    listCards: 30,
});

let currentPrefs = DEFAULT_SESSION_PREFS;
let currentState = { kind: "idle", error: "" };
let inflightLoad = null;
const subscribers = new Set();

export function normalizeSessionPrefs(raw) {
    const showClosed = typeof (raw && raw.showClosed) === "boolean"
        ? raw.showClosed
        : DEFAULT_SESSION_PREFS.showClosed;
    const n = Number(raw && raw.listCards);
    const listCards = Number.isInteger(n) && n >= LIST_CARDS_MIN && n <= LIST_CARDS_MAX
        ? n
        : DEFAULT_SESSION_PREFS.listCards;
    return Object.freeze({ showClosed, listCards });
}

function notify() {
    const snapshot = { prefs: currentPrefs, kind: currentState.kind, error: currentState.error };
    for (const listener of subscribers) listener(snapshot);
}

function publish(prefs, kind, error = "") {
    currentPrefs = prefs;
    currentState = { kind, error };
    notify();
}

// loadSessionPrefs reads /api/settings/sessions and updates active subscribers.
// Non-settings views continue using defaults if the endpoint is unreachable or unmocked.
export async function loadSessionPrefs({ force = false } = {}) {
    if (inflightLoad && !force) return inflightLoad;
    const task = (async () => {
        try {
            const r = await fetch("/api/settings/sessions", {
                credentials: "same-origin",
                cache: "no-store",
            });
            if (!r.ok) {
                const msg = (await r.text()).trim();
                publish(currentPrefs, "error", msg || `the settings did not load (${r.status})`);
                return currentPrefs;
            }
            const next = normalizeSessionPrefs(await r.json());
            publish(next, "ready", "");
            return next;
        } catch (err) {
            publish(currentPrefs, "error", (err && err.message) || "could not load session settings");
            return currentPrefs;
        } finally {
            if (inflightLoad === task) inflightLoad = null;
        }
    })();
    inflightLoad = task;
    return task;
}

// saveSessionPrefs persists updated session list settings via PUT /api/settings/sessions.
export async function saveSessionPrefs(next) {
    const listCards = Number(next && next.listCards);
    if (!Number.isInteger(listCards) || listCards < LIST_CARDS_MIN || listCards > LIST_CARDS_MAX) {
        throw new Error(`Enter a whole number between ${LIST_CARDS_MIN} and ${LIST_CARDS_MAX}.`);
    }
    const payload = {
        showClosed: Boolean(next && next.showClosed),
        listCards,
    };
    const r = await fetch("/api/settings/sessions", {
        method: "PUT",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
    });
    if (!r.ok) {
        const msg = (await r.text()).trim();
        throw new Error(msg || `could not save (${r.status})`);
    }
    const saved = normalizeSessionPrefs(await r.json());
    publish(saved, "ready", "");
    return saved;
}

export function currentSessionPrefs() {
    return currentPrefs;
}

export function useSessionPrefs({ fresh = false } = {}) {
    const [state, setState] = useState(() => ({
        prefs: currentPrefs,
        kind: currentState.kind,
        error: currentState.error,
    }));

    useEffect(() => {
        const listener = (next) => setState(next);
        subscribers.add(listener);
        listener({ prefs: currentPrefs, kind: currentState.kind, error: currentState.error });
        loadSessionPrefs({ force: fresh });
        return () => subscribers.delete(listener);
    }, [fresh]);

    return {
        prefs: state.prefs,
        kind: state.kind,
        error: state.error,
        reload: () => loadSessionPrefs({ force: true }),
    };
}
