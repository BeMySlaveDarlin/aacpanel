// Shared session model catalogue for agents that expose their models and
// thinking levels over /api/session/models (codex and Gemini).

import { useEffect, useRef, useState } from "preact/hooks";

export function modelsOf(catalog) {
    return (catalog && catalog.state === "ok" && catalog.models) || [];
}

export function activeModelOf(catalog, model) {
    return modelsOf(catalog).find((m) => m.model === model) || null;
}

// levelsOf returns the thinking levels the model accepts, or an empty array
// when the model is absent or exposes no effort control.
export function levelsOf(catalog, model) {
    const found = activeModelOf(catalog, model);
    return found && Array.isArray(found.efforts) ? found.efforts : [];
}

export function catalogNote(catalog, who) {
    if (!catalog) return `asking ${who} for its models…`;
    if (catalog.state === "ok") return modelsOf(catalog).length ? "" : `${who} lists no models`;
    return `the models of ${who} were not read: ${catalog.reason || "the panel did not answer"}`;
}

// catalogOf normalises /api/session/models into the shape the pickers draw
// from, guarding empty slices omitted by Go JSON encoding.
export function catalogOf(body) {
    if (!body || body.state !== "ok" || !body.session) {
        return { state: "unknown", reason: (body && body.reason) || "the panel did not answer" };
    }
    const list = Array.isArray(body.session.list) ? body.session.list : [];
    return {
        state: "ok",
        picked: body.session.picked || "",
        effort: body.session.effort || "",
        mode: body.session.mode || "",
        models: list.map((m) => ({
            model: m.value,
            name: m.name || m.value,
            efforts: Array.isArray(m.efforts) ? m.efforts : [],
            effort: m.effort || "",
        })),
    };
}

// useCatalog asks the host for what the session can be switched to each time
// the model list opens. When eager is true (a tmux Gemini session whose live
// permission mode comes from the screen rather than the collector row), it also
// fetches once on mount and refreshes whenever the permission picker opens.
export function useCatalog(name, open, { eager = false, onPerm = false } = {}) {
    const [got, setGot] = useState(null);
    const loadedFor = useRef("");
    const wanted = open === "think" || (onPerm && open === "perm");
    useEffect(() => {
        loadedFor.current = "";
        setGot(null);
    }, [name]);
    useEffect(() => {
        if (!name) return undefined;
        const needEager = eager && loadedFor.current !== name;
        if (!wanted && !needEager) return undefined;
        let alive = true;
        loadedFor.current = name;
        (async () => {
            let body;
            try {
                const r = await fetch(`/api/session/models?name=${encodeURIComponent(name)}`, { credentials: "same-origin" });
                body = r.ok ? await r.json() : { state: "unknown", reason: `the server answered ${r.status}` };
            } catch {
                body = { state: "unknown", reason: "the network is unavailable" };
            }
            if (alive) setGot(catalogOf(body));
        })();
        return () => { alive = false; };
    }, [name, wanted, eager]);
    return got;
}
