// Dynamic model lists for agents whose models come from a host endpoint
// (/api/codex/models, /api/agy/models) rather than Claude's account catalogue.
// Each agent's list is fetched lazily the first time its tab opens so a page
// that never visits that tab never wakes the agent on the host.
import { useEffect, useState } from "preact/hooks";

import { LAUNCH_AGENTS, agentDescriptor } from "./agents.js";
import { valueOf } from "./draft.js";

const MODEL_SOURCES = {
    codex: {
        url: "/api/codex/models",
        asking: "asking the codex daemon for its models…",
        loaded: "the models the codex daemon lists",
        failed: (reason) => `the models of codex were not read: ${reason || "the panel did not answer"}`,
    },
    agy: {
        url: "/api/agy/models",
        asking: "asking Gemini for its models…",
        loaded: "the Gemini models agy lists",
        failed: (reason) => `the models of Gemini were not read: ${reason || "the panel did not answer"}`,
    },
};

export function hasModelList(agentId) {
    return Boolean(MODEL_SOURCES[agentId]);
}

function agentForModelKey(key) {
    return LAUNCH_AGENTS.find((a) => a.keys.model === key && MODEL_SOURCES[a.id]) || null;
}

// useAgentModels fetches the active tab's model list once when that tab first
// opens and keeps a map { [agentId]: response }.
export function useAgentModels(openTab) {
    const [got, setGot] = useState({});
    const src = MODEL_SOURCES[openTab];
    const loaded = Boolean(src && got[openTab]);
    useEffect(() => {
        if (!src || loaded) return undefined;
        let live = true;
        (async () => {
            try {
                const response = await fetch(src.url, { credentials: "same-origin" });
                const body = response.ok ? await response.json() : { reason: `the server answered ${response.status}` };
                if (live) setGot((prev) => (prev[openTab] ? prev : { ...prev, [openTab]: body }));
            } catch {
                if (live) {
                    setGot((prev) => (prev[openTab]
                        ? prev
                        : { ...prev, [openTab]: { reason: "the network is unavailable" } }));
                }
            }
        })();
        return () => {
            live = false;
        };
    }, [openTab, loaded]);
    return got;
}

function listedModels(data) {
    return (data && data.state === "ok" && data.models) || [];
}

function listRows(data) {
    return listedModels(data).map((m) => ({
        value: m.model,
        name: m.name || m.model,
        meaning: [(m.efforts || []).join(" · "), m.effort ? `${m.effort} by default` : ""].filter(Boolean).join(", "),
    }));
}

function listNote(src, data) {
    if (!data) return src.asking;
    if (data.state === "ok") return src.loaded;
    return src.failed(data.reason);
}

// pickList returns the model picker's rows and note for agents backed by a
// dynamic list (Codex, Gemini), and {} for Claude so the picker reads Claude's
// account catalogue.
export function pickList(key, modelsByAgent) {
    const ag = agentForModelKey(key);
    if (!ag) return {};
    const data = modelsByAgent && modelsByAgent[ag.id];
    return { rows: listRows(data), note: listNote(MODEL_SOURCES[ag.id], data) };
}

// effortOffer returns the thinking levels the chosen model of agentId takes
// (null when the model is unknown so all schema stops stay offered), a warning
// when the currently chosen effort is not supported, and a noEffort reason
// when the chosen model takes no effort at all (such as Orchestrator).
export function effortOffer(agentId, modelsByAgent, effective) {
    if (!MODEL_SOURCES[agentId]) return { efforts: null, strike: "", noEffort: "" };
    const ag = agentDescriptor(agentId);
    const data = modelsByAgent && modelsByAgent[agentId];
    const model = valueOf(effective, ag.keys.model).value;
    const effort = valueOf(effective, ag.keys.effort).value;
    const found = listedModels(data).find((m) => m.model === model);
    if (!found) return { efforts: null, strike: "", noEffort: "" };
    const efforts = found.efforts || [];
    const name = found.name || found.model;
    const strike = effort && !efforts.includes(effort) ? `${name} does not take ${effort}` : "";
    const noEffort = efforts.length === 0 ? `${name} has no effort` : "";
    return { efforts, strike, noEffort };
}
