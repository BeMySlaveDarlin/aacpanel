// Share inbox state, launchQueue consumer and the banner over sessions or a waiting chat.
import { createContext } from "preact";
import { useCallback, useContext, useEffect, useRef, useState } from "preact/hooks";

import { html } from "../html.js";
import { Icon } from "../ui/icons.js";
import { addShare, readShare, removeShare, summarizeShare, watchShare } from "./store.js";

export const ShareContext = createContext(null);

export function useShare() {
    return useContext(ShareContext);
}

let launchWired = false;
let pendingError = "";
let errorListener = null;

function reportShareError(reason) {
    const text = String(reason || "could not save shared item");
    if (errorListener) errorListener(text);
    else pendingError = text;
}

export function watchShareError(onError) {
    errorListener = onError;
    if (onError && pendingError) {
        const text = pendingError;
        pendingError = "";
        onError(text);
    }
    return () => {
        if (errorListener === onError) errorListener = null;
    };
}

// watchLaunchQueue stores files opened through OS "Open with" before routing to /login or /app.
export function watchLaunchQueue(onAdded) {
    if (launchWired || typeof window === "undefined") return;
    const queue = window.launchQueue;
    if (!queue || typeof queue.setConsumer !== "function") return;
    launchWired = true;
    queue.setConsumer(async (params) => {
        const handles = (params && Array.isArray(params.files) && params.files) || [];
        if (handles.length === 0) return;
        const files = [];
        const failed = [];
        for (const handle of handles) {
            if (!handle || typeof handle.getFile !== "function") continue;
            try {
                files.push(await handle.getFile());
            } catch (err) {
                failed.push((err && err.message) || "the file could not be read");
            }
        }
        if (failed.length > 0) reportShareError(failed.join("; "));
        if (files.length === 0) return;
        try {
            const saved = await addShare({ files });
            if (saved && onAdded) onAdded();
        } catch (err) {
            reportShareError((err && err.message) || "browser storage refused the file");
        }
    });
}

export function useShareInbox() {
    const [pending, setPending] = useState(null);
    const [arrival, setArrival] = useState(0);
    const [pickedFor, setPickedFor] = useState("");
    const [pickSeq, setPickSeq] = useState(0);
    const [refusal, setRefusal] = useState(null);
    const seenRef = useRef("");
    const aliveRef = useRef(true);

    const reload = useCallback(async () => {
        let next = null;
        try {
            next = await readShare();
        } catch {
            return;
        }
        if (!aliveRef.current) return;
        const key = next ? next.ids.join(",") : "";
        setPending(next);
        if (next && key !== seenRef.current) {
            seenRef.current = key;
            setRefusal(null);
            setArrival((n) => n + 1);
        } else if (!next) {
            seenRef.current = "";
            setPickedFor("");
            setRefusal(null);
        }
    }, []);

    useEffect(() => {
        aliveRef.current = true;
        reload();
        const stop = watchShare(reload);
        return () => {
            aliveRef.current = false;
            stop();
        };
    }, [reload]);

    const pick = useCallback(() => {
        if (!seenRef.current) return;
        setPickedFor(seenRef.current);
        setPickSeq((n) => n + 1);
        setRefusal(null);
    }, []);

    const unpick = useCallback(() => {
        setPickedFor("");
        setRefusal(null);
    }, []);

    const refuse = useCallback((key, reason) => {
        setRefusal({ key, reason });
    }, []);

    const dismiss = useCallback(async () => {
        try {
            await removeShare(null);
        } catch {
        }
        seenRef.current = "";
        if (aliveRef.current) {
            setPickedFor("");
            setRefusal(null);
            setPending(null);
        }
    }, []);

    const consume = useCallback(async (ids) => {
        try {
            await removeShare(ids);
        } catch {
        }
        if (aliveRef.current) {
            setPickedFor("");
            setRefusal(null);
        }
        await reload();
    }, [reload]);

    const pendingKey = pending ? pending.ids.join(",") : "";
    const picked = Boolean(pendingKey && pickedFor === pendingKey);

    return { pending, arrival, picked, pickSeq, refusal, pick, unpick, refuse, reload, dismiss, consume };
}

export function ShareBanner({ bundle, hint, onDismiss }) {
    if (!bundle) return null;
    const summary = summarizeShare(bundle);
    return html`
        <div class="sharebar" role="status" aria-live="polite">
            <span class="sharebar-ico" aria-hidden="true">${Icon.send()}</span>
            <span class="sharebar-body">
                <span class="sharebar-what">${summary}</span>
                ${hint && html`<span class="sharebar-hint">${hint}</span>`}
            </span>
            <button class="sharebar-close" type="button" aria-label="discard shared items" onClick=${onDismiss}>
                ${Icon.close()}
            </button>
        </div>
    `;
}
