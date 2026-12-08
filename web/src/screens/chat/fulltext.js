// On-demand loading of a message or thinking row cut by the feed limit.

import { useEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";

const HEAD_CHARS = 128;
const MAX_CACHE = 20;
const FULL_ROLES = new Set(["me", "ai", "mind", "plan"]);

const cache = new Map();

// headOf returns the leading code points of a cut row without splitting a
// surrogate pair, so the collector can confirm the row has not moved.
export function headOf(text) {
    return Array.from(String(text || "").slice(0, HEAD_CHARS * 2)).slice(0, HEAD_CHARS).join("");
}

function remember(key, value) {
    cache.delete(key);
    cache.set(key, value);
    if (cache.size > MAX_CACHE) {
        cache.delete(cache.keys().next().value);
    }
}

export async function fetchFullText(session, id, item) {
    const head = headOf(item.text);
    const q = new URLSearchParams({
        session,
        pos: String(item.pos),
        role: item.role,
        head,
    });
    if (id) q.set("id", id);
    if (item.nth) q.set("nth", String(item.nth));
    if (item.at) q.set("at", item.at);
    const r = await fetch(`/api/chat/text?${q.toString()}`);
    if (!r.ok) throw new Error((await r.text()).trim() || `response ${r.status}`);
    const data = await r.json();
    if (!data || typeof data.text !== "string") throw new Error("the server returned no message text");
    if (item.text && !data.text.startsWith(item.text)) {
        throw new Error("the text is no longer at this position — refresh the conversation");
    }
    return { text: data.text, cut: Boolean(data.cut) };
}

export function useFullText(session, id, item, onStay) {
    const head = item.cut && FULL_ROLES.has(item.role) ? headOf(item.text) : "";
    const key = head && session && typeof item.pos === "number"
        ? `${session}\0${id || ""}\0${item.pos}\0${item.role}\0${item.nth || 0}\0${head}`
        : "";
    const [got, setGot] = useState(() => (key && cache.has(key) ? { key, ...cache.get(key) } : null));
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const reqRef = useRef(0);
    const prevKeyRef = useRef(key);

    useEffect(() => {
        if (prevKeyRef.current === key) return;
        prevKeyRef.current = key;
        reqRef.current += 1;
        setBusy(false);
        setError("");
        setGot(key && cache.has(key) ? { key, ...cache.get(key) } : null);
    }, [key]);

    useEffect(() => () => { reqRef.current += 1; }, []);

    const ready = got && got.key === key ? got : (key && cache.has(key) ? { key, ...cache.get(key) } : null);

    const load = async () => {
        if (!key || busy) return;
        const mine = ++reqRef.current;
        setBusy(true);
        setError("");
        try {
            const data = await fetchFullText(session, id, item);
            remember(key, data);
            if (reqRef.current === mine) {
                if (onStay) onStay();
                setGot({ key, ...data });
            }
        } catch (e) {
            if (reqRef.current === mine) setError(String((e && e.message) || e));
        } finally {
            if (reqRef.current === mine) setBusy(false);
        }
    };

    return { ready, busy, error, canLoad: Boolean(key), load };
}

// CutNotice renders the truncation notice under a message or thinking row and,
// while only the cut head is shown, the button that loads the rest in place.
export function CutNotice({ item, full, kind }) {
    if (!item.cut) return null;
    if (full.ready) {
        if (!full.ready.cut) return null;
        return html`<p class="hint warn">The ${kind} is longer than shown — cut at 1 MB.</p>`;
    }
    if (!full.canLoad) {
        return html`<p class="hint warn">The ${kind} is longer than shown — cut.</p>`;
    }
    return html`
        <div class="mcut">
            <p class="hint warn">The ${kind} is longer than shown — cut.</p>
            <button class="btn mcutbtn" type="button" disabled=${full.busy} onClick=${full.load}>
                ${full.busy ? "Reading…" : `Show the whole ${kind}`}
            </button>
            ${full.error && html`<p class="hint crit">${full.error}</p>`}
        </div>
    `;
}
