// Single frontend boundary for contour plugin instances, chips, views, and actions.
// Views and chips speak /api/plugins/instances/*; mutating actions always go
// through the shared confirmation gate as kind "plugin.action".
import { useCallback, useEffect, useState } from "preact/hooks";

import { useAction } from "../actions/gate.js";
import { knows, whyNot } from "../exec.js";
import { clearPluginMeta, pluginActionMeta, rememberPluginInstance } from "./pluginmeta.js";

const API_INSTANCES = "/api/plugins/instances";
const TONES = new Set(["ok", "warn", "bad", "idle"]);
const TONE_RANK = { idle: 0, ok: 1, warn: 2, bad: 3 };
const MAX_SEGMENTS = 3;

let chipSourceOverride = null;
let revision = 0;
const listeners = new Set();

const contourCache = new Map();
const contourInFlight = new Map();
const instanceCache = new Map();
const instanceInFlight = new Map();

function bump() {
    revision += 1;
    for (const listener of listeners) listener(revision);
}

function usePluginRevision() {
    const [rev, setRev] = useState(revision);
    useEffect(() => {
        const listener = (next) => setRev(next);
        listeners.add(listener);
        setRev(revision);
        return () => listeners.delete(listener);
    }, []);
    return rev;
}

function normalizeTone(value) {
    return typeof value === "string" && TONES.has(value) ? value : "idle";
}

function worstTone(segments) {
    let best = "idle";
    for (const seg of segments) {
        if (TONE_RANK[seg.tone] > TONE_RANK[best]) best = seg.tone;
    }
    return best;
}

function normalizeSegment(raw) {
    if (!raw || typeof raw !== "object") return null;
    const value = raw.value === null || raw.value === undefined ? "" : String(raw.value);
    return {
        icon: typeof raw.icon === "string" ? raw.icon : "",
        value,
        tone: normalizeTone(raw.tone),
        view: typeof raw.view === "string" ? raw.view : "",
        label: typeof raw.label === "string" ? raw.label : "",
    };
}

function normalizeChip(raw) {
    if (!raw || typeof raw !== "object") return null;
    const id = typeof raw.id === "string" ? raw.id : "";
    if (!id) return null;
    const segments = Array.isArray(raw.segments)
        ? raw.segments.slice(0, MAX_SEGMENTS).map(normalizeSegment).filter(Boolean)
        : [];
    if (segments.length === 0) return null;
    const tone = typeof raw.tone === "string" && TONES.has(raw.tone)
        ? raw.tone
        : worstTone(segments);
    return {
        id,
        pluginId: typeof raw.pluginId === "string" ? raw.pluginId : id,
        name: typeof raw.name === "string" && raw.name ? raw.name : id,
        icon: typeof raw.icon === "string" ? raw.icon : "",
        iconUrl: typeof raw.iconUrl === "string" ? raw.iconUrl : "",
        tone,
        label: typeof raw.label === "string" ? raw.label : "",
        status: raw.status || null,
        instance: raw.instance || null,
        segments,
    };
}

function instanceToChip(inst) {
    if (!inst || !inst.id || !inst.chip || !Array.isArray(inst.chip.segments) || inst.chip.segments.length === 0) {
        return null;
    }
    const name = inst.pluginName || inst.pluginId || inst.id;
    const icon = inst.pluginId || "";
    const statusTone = inst.status && (inst.status.state === "error" || inst.status.state === "needs_secret" || inst.status.state === "needs_update")
        ? "bad"
        : "";
    return normalizeChip({
        id: inst.id,
        pluginId: inst.pluginId || inst.id,
        name,
        icon,
        iconUrl: inst.iconUrl || "",
        tone: statusTone || inst.chip.tone,
        label: name,
        status: inst.status || null,
        instance: inst,
        segments: inst.chip.segments.map((seg) => ({
            ...seg,
            label: seg.label || [name, seg.view, seg.value].filter(Boolean).join(" "),
        })),
    });
}

function storeInstance(inst) {
    if (!inst || !inst.id) return;
    instanceCache.set(inst.id, inst);
    rememberPluginInstance(inst);
}

function updateCachedStatus(instanceId, status) {
    if (!instanceId || !status) return;
    const cur = instanceCache.get(instanceId);
    if (!cur) return;
    const next = { ...cur, status };
    instanceCache.set(instanceId, next);
    for (const [pid, list] of contourCache.entries()) {
        const idx = list.findIndex((it) => it.id === instanceId);
        if (idx >= 0) {
            const copy = list.slice();
            copy[idx] = next;
            contourCache.set(pid, copy);
        }
    }
    bump();
}

function updateCachedChip(instanceId, chip, status) {
    if (!instanceId) return;
    const cur = instanceCache.get(instanceId);
    if (!cur) return;
    const next = { ...cur, ...(chip !== undefined ? { chip } : {}), ...(status ? { status } : {}) };
    instanceCache.set(instanceId, next);
    for (const [pid, list] of contourCache.entries()) {
        const idx = list.findIndex((it) => it.id === instanceId);
        if (idx >= 0) {
            const copy = list.slice();
            copy[idx] = next;
            contourCache.set(pid, copy);
        }
    }
    bump();
}

export function resetPluginCache() {
    contourCache.clear();
    contourInFlight.clear();
    instanceCache.clear();
    instanceInFlight.clear();
    clearPluginMeta();
    bump();
}

export function setChipSource(fn) {
    chipSourceOverride = typeof fn === "function" ? fn : null;
    bump();
}

export async function loadContourInstances(contour, force = false) {
    const profileId = Number(contour) || 0;
    if (profileId <= 0) return [];
    if (!force && contourCache.has(profileId)) return contourCache.get(profileId);
    if (!force && contourInFlight.has(profileId)) return contourInFlight.get(profileId);

    const req = (async () => {
        try {
            const res = await fetch(`${API_INSTANCES}?profileId=${encodeURIComponent(String(profileId))}`, {
                credentials: "same-origin",
            });
            if (!res.ok) {
                contourCache.set(profileId, []);
                bump();
                return [];
            }
            const body = await res.json();
            const list = body && Array.isArray(body.instances) ? body.instances : [];
            for (const inst of list) storeInstance(inst);
            contourCache.set(profileId, list);
            bump();
            return list;
        } catch {
            contourCache.set(profileId, []);
            bump();
            return [];
        } finally {
            contourInFlight.delete(profileId);
        }
    })();

    contourInFlight.set(profileId, req);
    return req;
}

export function useContourInstances(contour) {
    usePluginRevision();
    const profileId = Number(contour) || 0;
    useEffect(() => {
        if (profileId <= 0 || chipSourceOverride) return;
        if (!contourCache.has(profileId)) loadContourInstances(profileId);
    }, [profileId]);
    if (profileId <= 0 || chipSourceOverride) return [];
    return contourCache.get(profileId) || [];
}

export function contourChips(contour, name = "") {
    if (chipSourceOverride) {
        const raw = chipSourceOverride(contour, name);
        if (!Array.isArray(raw) || raw.length === 0) return [];
        return raw.map(normalizeChip).filter(Boolean);
    }
    const profileId = Number(contour) || 0;
    if (profileId <= 0) return [];
    const list = contourCache.get(profileId);
    if (!Array.isArray(list) || list.length === 0) return [];
    return list.map(instanceToChip).filter(Boolean);
}

export function useContourChips(contour, name = "") {
    usePluginRevision();
    const profileId = Number(contour) || 0;
    useEffect(() => {
        if (profileId <= 0 || chipSourceOverride) return;
        if (!contourCache.has(profileId)) loadContourInstances(profileId);
    }, [profileId]);
    return contourChips(contour, name);
}

export async function loadPluginInstance(instanceId) {
    if (!instanceId) return null;
    if (instanceInFlight.has(instanceId)) return instanceInFlight.get(instanceId);
    const req = (async () => {
        try {
            const res = await fetch(`${API_INSTANCES}/${encodeURIComponent(instanceId)}`, {
                credentials: "same-origin",
            });
            if (!res.ok) return null;
            const body = await res.json();
            const inst = body && body.instance ? body.instance : null;
            if (inst) {
                storeInstance(inst);
                bump();
            }
            return inst;
        } catch {
            return null;
        } finally {
            instanceInFlight.delete(instanceId);
        }
    })();
    instanceInFlight.set(instanceId, req);
    return req;
}

export function usePluginInstance(plugin) {
    usePluginRevision();
    const inline = plugin && plugin.instance ? plugin.instance : null;
    const id = (inline && inline.id) || (plugin && typeof plugin.id === "string" ? plugin.id : "");
    useEffect(() => {
        if (inline) {
            if (!instanceCache.has(inline.id)) storeInstance(inline);
            return;
        }
        if (id && !instanceCache.has(id)) loadPluginInstance(id);
    }, [id, inline]);
    if (inline) return instanceCache.get(inline.id) || inline;
    return id ? (instanceCache.get(id) || null) : null;
}

export async function fetchPluginChip(instanceId, { refresh = false } = {}) {
    if (!instanceId) return null;
    const url = `${API_INSTANCES}/${encodeURIComponent(instanceId)}/chip`;
    const res = await fetch(url, refresh ? { method: "POST", credentials: "same-origin" } : { credentials: "same-origin" });
    if (!res.ok) return null;
    const body = await res.json();
    if (body) updateCachedChip(instanceId, body.chip, body.status);
    return body;
}

export { pluginActionMeta };

async function parseErrorPayload(res) {
    try {
        const body = await res.json();
        return {
            error: (body && body.error) || `The host answered ${res.status}`,
            errorCode: (body && body.code) || "",
            errorFields: body && Array.isArray(body.fields) ? body.fields : [],
            missingSecrets: body && Array.isArray(body.missingSecrets) ? body.missingSecrets : [],
            instanceStatus: (body && body.status) || null,
        };
    } catch {
        return {
            error: `The host answered ${res.status}`,
            errorCode: "",
            errorFields: [],
            missingSecrets: [],
            instanceStatus: null,
        };
    }
}

export function usePluginView(instance, view, args = {}) {
    const instanceId = typeof instance === "string" ? instance : (instance && instance.id) || "";
    const argsKey = JSON.stringify(args || {});
    const [reloadTick, setReloadTick] = useState(0);
    const [state, setState] = useState({
        status: "loading",
        kind: "",
        viewId: "",
        data: null,
        actionSchemas: {},
        instanceStatus: null,
        fetchedAt: "",
        error: "",
        errorCode: "",
        errorFields: [],
        missingSecrets: [],
    });

    const refresh = useCallback(() => {
        setReloadTick((n) => n + 1);
    }, []);

    useEffect(() => {
        if (!instanceId || !view) {
            setState({
                status: "empty",
                kind: "",
                viewId: "",
                data: null,
                actionSchemas: {},
                instanceStatus: null,
                fetchedAt: "",
                error: "",
                errorCode: "",
                errorFields: [],
                missingSecrets: [],
            });
            return undefined;
        }
        let alive = true;
        let parsedArgs = {};
        try {
            parsedArgs = JSON.parse(argsKey);
        } catch {
            parsedArgs = {};
        }
        const hasArgs = parsedArgs && typeof parsedArgs === "object" && Object.keys(parsedArgs).length > 0;
        const url = `${API_INSTANCES}/${encodeURIComponent(instanceId)}/views/${encodeURIComponent(view)}`;
        setState((prev) => ({
            ...prev,
            status: "loading",
            error: "",
            errorCode: "",
            errorFields: [],
            missingSecrets: [],
        }));

        const req = hasArgs
            ? fetch(url, {
                method: "POST",
                credentials: "same-origin",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify({ args: parsedArgs }),
            })
            : fetch(url, { credentials: "same-origin" });

        req.then(async (res) => {
            if (!alive) return;
            if (!res.ok) {
                const err = await parseErrorPayload(res);
                if (!alive) return;
                if (err.instanceStatus) updateCachedStatus(instanceId, err.instanceStatus);
                setState({
                    status: "error",
                    kind: "",
                    viewId: view,
                    data: null,
                    actionSchemas: {},
                    instanceStatus: err.instanceStatus,
                    fetchedAt: "",
                    error: err.error,
                    errorCode: err.errorCode,
                    errorFields: err.errorFields,
                    missingSecrets: err.missingSecrets,
                });
                return;
            }
            const body = await res.json();
            if (!alive) return;
            if (body && body.status) updateCachedStatus(instanceId, body.status);
            setState({
                status: "ready",
                kind: (body && body.kind) || "",
                viewId: (body && body.viewId) || view,
                data: (body && body.data) || null,
                actionSchemas: (body && body.actionSchemas && typeof body.actionSchemas === "object") ? body.actionSchemas : {},
                instanceStatus: (body && body.status) || null,
                fetchedAt: (body && body.fetchedAt) || "",
                error: "",
                errorCode: "",
                errorFields: [],
                missingSecrets: [],
            });
        }).catch(() => {
            if (!alive) return;
            setState({
                status: "error",
                kind: "",
                viewId: view,
                data: null,
                actionSchemas: {},
                instanceStatus: null,
                fetchedAt: "",
                error: "The network is unavailable",
                errorCode: "unavailable",
                errorFields: [],
                missingSecrets: [],
            });
        });

        return () => { alive = false; };
    }, [instanceId, view, argsKey, reloadTick]);

    return { ...state, refresh };
}

function contentText(content) {
    if (!Array.isArray(content)) return "";
    return content
        .filter((b) => b && b.type === "text" && typeof b.text === "string" && b.text.trim())
        .map((b) => b.text.trim())
        .join("\n");
}

export async function pluginAction(run, instance, tool, args = {}, opts = {}) {
    const instanceId = typeof instance === "string" ? instance : (instance && instance.id) || "";
    if (!instanceId || !tool) return { ok: false, error: "Plugin instance or tool is missing." };
    const exec = opts.exec;
    if (exec && !knows(exec, "plugin.action")) {
        return { ok: false, error: whyNot(exec, "plugin.action") };
    }
    const params = {
        tool,
        args: args && typeof args === "object" ? args : {},
        ...(opts.confirm ? { confirm: opts.confirm } : {}),
    };
    const res = await run("plugin.action", instanceId, params);
    if (!res.ok) return res;
    if (res.data && res.data.status) updateCachedStatus(instanceId, res.data.status);
    const result = res.data && res.data.result;
    if (result && result.isError) {
        return { ok: false, error: contentText(result.content) || "Plugin tool returned an error.", data: res.data };
    }
    return {
        ok: true,
        data: res.data,
        message: result ? contentText(result.content) : "",
    };
}

export function usePluginAction(exec) {
    const run = useAction();
    return useCallback(
        (instance, tool, args = {}, opts = {}) => pluginAction(run, instance, tool, args, { ...opts, exec }),
        [run, exec],
    );
}

export { mockPluginPayloads } from "./plugins_mock.js";
