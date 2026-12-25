// Single frontend boundary for plugins, instances, chips, views, pages, and actions.
// Lifecycle, settings, secrets, and view reads speak /api/plugins/*; mutating
// plugin tool calls always go through the shared confirmation gate as "plugin.action".
import { useCallback, useEffect, useRef, useState } from "preact/hooks";

import { useAction } from "../actions/gate.js";
import { request as apiFetch } from "../api.js";
import { knows, whyNot } from "../exec.js";
import { clearPluginMeta, pluginActionMeta, rememberPluginInstance } from "./pluginmeta.js";

const API_PLUGINS = "/api/plugins";
const API_INSTANCES = "/api/plugins/instances";
const TONES = new Set(["ok", "warn", "bad", "idle"]);
const TONE_RANK = { idle: 0, ok: 1, warn: 2, bad: 3 };
const MAX_SEGMENTS = 3;
const FAULT_STATES = new Set(["error", "needs_secret", "needs_update"]);
export const CONTOUR_RETRY_MS = [5000, 15000, 60000];
export const MIN_CHIP_REFRESH_MS = 60 * 1000;
export const DEFAULT_CHIP_REFRESH_MS = 5 * 60 * 1000;
export const VIEW_CACHE_MAX = 50;
export const DEFAULT_VIEW_FRESH_MS = 60 * 1000;

let chipSourceOverride = null;
let revision = 0;
const listeners = new Set();

const contourCache = new Map();
const contourInFlight = new Map();
const contourGen = new Map();
const contourFailCount = new Map();
const contourRetryTimer = new Map();
const contourWatchers = new Map();
const instanceCache = new Map();
const instanceInFlight = new Map();
const chipInFlight = new Map();
const chipAttemptAt = new Map();
const viewCache = new Map();
const viewInFlight = new Map();
const viewGen = new Map();
const viewListeners = new Set();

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

function normalizeSegment(raw, icons = null) {
    if (!raw || typeof raw !== "object") return null;
    const icon = typeof raw.icon === "string" ? raw.icon : "";
    const iconUrl = typeof raw.iconUrl === "string" && raw.iconUrl
        ? raw.iconUrl
        : (icon && icons && typeof icons[icon] === "string" ? icons[icon] : "");
    const value = raw.value === null || raw.value === undefined ? "" : String(raw.value);
    return {
        icon,
        iconUrl,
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
    const icons = raw.icons && typeof raw.icons === "object"
        ? raw.icons
        : (raw.instance && raw.instance.icons && typeof raw.instance.icons === "object" ? raw.instance.icons : null);
    const iconUrl = typeof raw.iconUrl === "string" && raw.iconUrl
        ? raw.iconUrl
        : (raw.instance && typeof raw.instance.iconUrl === "string" ? raw.instance.iconUrl : "");
    const segments = Array.isArray(raw.segments)
        ? raw.segments.slice(0, MAX_SEGMENTS).map((seg) => normalizeSegment(seg, icons)).filter(Boolean)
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
        iconUrl,
        icons: icons || {},
        tone,
        label: typeof raw.label === "string" ? raw.label : "",
        placeholder: Boolean(raw.placeholder),
        status: raw.status || null,
        instance: raw.instance || null,
        segments,
    };
}

function firstViewId(inst) {
    if (!inst || !Array.isArray(inst.views)) return "";
    const tab = inst.views.find((v) => v && v.tab);
    return (tab && tab.id) || (inst.views[0] && inst.views[0].id) || "";
}

function instanceToChip(inst) {
    if (!inst || !inst.id) return null;
    const name = inst.pluginName || inst.pluginId || inst.id;
    const icon = inst.pluginId || "";
    const state = inst.status && typeof inst.status.state === "string" ? inst.status.state : "";
    const isFault = FAULT_STATES.has(state);
    const hasSegments = inst.chip && Array.isArray(inst.chip.segments) && inst.chip.segments.length > 0;
    if (!hasSegments) {
        if (!isFault) {
            return normalizeChip({
                id: inst.id,
                pluginId: inst.pluginId || inst.id,
                name,
                icon,
                iconUrl: inst.iconUrl || "",
                icons: inst.icons || null,
                tone: "idle",
                label: name,
                placeholder: true,
                status: inst.status || null,
                instance: inst,
                segments: [{
                    icon: "",
                    value: "—",
                    tone: "idle",
                    view: firstViewId(inst),
                    label: name,
                }],
            });
        }
        const detail = (inst.status && inst.status.message) || state;
        const segIcon = state === "needs_secret" ? "key" : "";
        const segValue = state === "needs_update" ? "↑" : "!";
        return normalizeChip({
            id: inst.id,
            pluginId: inst.pluginId || inst.id,
            name,
            icon,
            iconUrl: inst.iconUrl || "",
            icons: inst.icons || null,
            tone: "bad",
            label: `${name}: ${detail}`,
            status: inst.status || null,
            instance: inst,
            segments: [{
                icon: segIcon,
                value: segValue,
                tone: "bad",
                view: firstViewId(inst),
                label: `${name}: ${detail}`,
            }],
        });
    }
    const label = isFault && inst.status && inst.status.message
        ? `${name}: ${inst.status.message}`
        : name;
    return normalizeChip({
        id: inst.id,
        pluginId: inst.pluginId || inst.id,
        name,
        icon,
        iconUrl: inst.iconUrl || "",
        icons: inst.icons || null,
        tone: isFault ? "bad" : inst.chip.tone,
        label,
        status: inst.status || null,
        instance: inst,
        segments: inst.chip.segments.map((seg) => ({
            ...seg,
            label: seg.label || [name, seg.view, seg.value].filter(Boolean).join(" "),
        })),
    });
}

function replaceCachedInstance(next) {
    if (!next || !next.id) return;
    storeInstance(next);
    let updatedContour = false;
    for (const [pid, list] of contourCache.entries()) {
        const idx = list.findIndex((it) => it.id === next.id);
        if (idx >= 0) {
            const copy = list.slice();
            copy[idx] = next;
            contourCache.set(pid, copy);
            updatedContour = true;
        }
    }
    if (!updatedContour && next.profileId > 0 && contourCache.has(next.profileId)) {
        contourCache.set(next.profileId, [...contourCache.get(next.profileId), next]);
    }
    bump();
}

function removeCachedInstance(instanceId) {
    if (!instanceId) return;
    instanceCache.delete(instanceId);
    for (const [pid, list] of contourCache.entries()) {
        const filtered = list.filter((it) => it.id !== instanceId);
        if (filtered.length !== list.length) contourCache.set(pid, filtered);
    }
    bump();
}

function patchCachedSecret(instanceId, secret, status) {
    if (!instanceId) return;
    const cur = instanceCache.get(instanceId);
    if (!cur) return;
    const secrets = Array.isArray(cur.secrets)
        ? cur.secrets.map((it) => (secret && it.id === secret.id ? { ...it, ...secret } : it))
        : [];
    replaceCachedInstance({
        ...cur,
        secrets,
        ...(status ? { status } : {}),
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

function isDocumentHidden() {
    return typeof document !== "undefined" && Boolean(document.hidden);
}

function chipIntervalMs(inst) {
    const mins = Number(inst && inst.chipRefreshMin);
    return Number.isFinite(mins) && mins > 0
        ? Math.max(MIN_CHIP_REFRESH_MS, Math.round(mins * 60 * 1000))
        : DEFAULT_CHIP_REFRESH_MS;
}

function clearContourRetry(profileId) {
    const timer = contourRetryTimer.get(profileId);
    if (!timer) return;
    clearTimeout(timer);
    contourRetryTimer.delete(profileId);
}

function scheduleContourRetry(profileId) {
    if ((contourWatchers.get(profileId) || 0) <= 0 || chipSourceOverride || isDocumentHidden()) return;
    clearContourRetry(profileId);
    const fails = contourFailCount.get(profileId) || 1;
    const delay = CONTOUR_RETRY_MS[Math.min(fails - 1, CONTOUR_RETRY_MS.length - 1)];
    const timer = setTimeout(() => {
        contourRetryTimer.delete(profileId);
        if (!isDocumentHidden() && !chipSourceOverride && (contourWatchers.get(profileId) || 0) > 0) {
            loadContourInstances(profileId, { refresh: true });
        }
    }, delay);
    contourRetryTimer.set(profileId, timer);
}

function preserveFresherChip(inst) {
    if (!inst || !inst.id) return inst;
    const prev = instanceCache.get(inst.id);
    if (!prev || !prev.chip || !prev.chip.updatedAt) return inst;
    if (FAULT_STATES.has(inst.status && inst.status.state)) return inst;
    const prevAt = Date.parse(prev.chip.updatedAt);
    if (!Number.isFinite(prevAt)) return inst;
    const nextAt = inst.chip && inst.chip.updatedAt ? Date.parse(inst.chip.updatedAt) : NaN;
    if (!inst.chip || !Number.isFinite(nextAt) || prevAt > nextAt) {
        return { ...inst, chip: prev.chip };
    }
    return inst;
}

function stableStringify(val) {
    if (val === null || val === undefined || typeof val !== "object") {
        return JSON.stringify(val);
    }
    if (Array.isArray(val)) {
        return `[${val.map((item) => stableStringify(item)).join(",")}]`;
    }
    const keys = Object.keys(val).filter((k) => val[k] !== undefined).sort();
    return `{${keys.map((k) => `${JSON.stringify(k)}:${stableStringify(val[k])}`).join(",")}}`;
}

function viewCacheKey(instanceId, viewId, args) {
    return `${instanceId}\0${viewId}\0${stableStringify(args || {})}`;
}

export function viewFreshMs(viewDef) {
    const mins = viewDef && viewDef.refresh ? Number(viewDef.refresh.everyMin) : NaN;
    if (Number.isFinite(mins) && mins > 0) return mins * 60 * 1000;
    return DEFAULT_VIEW_FRESH_MS;
}

function readCachedView(key, touch = false) {
    if (!key || !viewCache.has(key)) return null;
    const entry = viewCache.get(key);
    if (touch) {
        viewCache.delete(key);
        viewCache.set(key, entry);
    }
    return entry;
}

function setCachedView(key, entry) {
    if (!key || !entry) return;
    if (viewCache.has(key)) viewCache.delete(key);
    viewCache.set(key, entry);
    while (viewCache.size > VIEW_CACHE_MAX) {
        const oldest = viewCache.keys().next().value;
        if (oldest === undefined) break;
        viewCache.delete(oldest);
    }
    for (const listener of viewListeners) listener(key);
}

function invalidateInstanceViews(instanceId) {
    if (!instanceId) return;
    const prefix = `${instanceId}\0`;
    for (const key of viewCache.keys()) {
        if (key.startsWith(prefix)) viewCache.delete(key);
    }
    for (const key of viewInFlight.keys()) {
        if (key.startsWith(prefix)) {
            viewGen.set(key, (viewGen.get(key) || 0) + 1);
            viewInFlight.delete(key);
        }
    }
}

// Mark cached views stale instead of deleting them so navigating back shows
// previous rows immediately while revalidating in the background.
function markInstanceViewsStale(instanceId) {
    if (!instanceId) return;
    const prefix = `${instanceId}\0`;
    for (const [key, entry] of viewCache.entries()) {
        if (key.startsWith(prefix) && entry) {
            entry.storedAt = 0;
        }
    }
    for (const key of viewInFlight.keys()) {
        if (key.startsWith(prefix)) {
            viewGen.set(key, (viewGen.get(key) || 0) + 1);
            viewInFlight.delete(key);
        }
    }
}

export function clearPluginViewCache() {
    viewCache.clear();
    viewInFlight.clear();
    viewGen.clear();
}

export function resetPluginCache() {
    for (const timer of contourRetryTimer.values()) clearTimeout(timer);
    contourRetryTimer.clear();
    contourFailCount.clear();
    contourGen.clear();
    contourWatchers.clear();
    contourCache.clear();
    contourInFlight.clear();
    instanceCache.clear();
    instanceInFlight.clear();
    chipInFlight.clear();
    chipAttemptAt.clear();
    clearPluginViewCache();
    clearPluginMeta();
    bump();
}

export function setChipSource(fn) {
    chipSourceOverride = typeof fn === "function" ? fn : null;
    bump();
}

export async function loadContourInstances(contour, opts = false) {
    const profileId = Number(contour) || 0;
    if (profileId <= 0) return [];
    const force = opts === true || Boolean(opts && opts.force);
    const refresh = force || Boolean(opts && opts.refresh);
    if (!refresh && contourCache.has(profileId)) return contourCache.get(profileId);
    if (!force && contourInFlight.has(profileId)) return contourInFlight.get(profileId);

    const gen = (contourGen.get(profileId) || 0) + 1;
    contourGen.set(profileId, gen);
    const req = (async () => {
        try {
            const res = await apiFetch(`${API_INSTANCES}?profileId=${encodeURIComponent(String(profileId))}`, {
                credentials: "same-origin",
            });
            if (!res.ok) {
                if (gen === contourGen.get(profileId)) {
                    contourFailCount.set(profileId, (contourFailCount.get(profileId) || 0) + 1);
                    scheduleContourRetry(profileId);
                }
                return contourCache.get(profileId) || [];
            }
            const body = await res.json();
            if (gen !== contourGen.get(profileId)) return contourCache.get(profileId) || [];
            const rawList = body && Array.isArray(body.instances) ? body.instances : [];
            const merged = rawList.map(preserveFresherChip);
            const prev = contourCache.get(profileId);
            const changed = !contourCache.has(profileId) || stableStringify(prev) !== stableStringify(merged);
            contourFailCount.delete(profileId);
            clearContourRetry(profileId);
            if (!changed) return prev;
            for (const inst of merged) storeInstance(inst);
            contourCache.set(profileId, merged);
            bump();
            return merged;
        } catch {
            if (gen === contourGen.get(profileId)) {
                contourFailCount.set(profileId, (contourFailCount.get(profileId) || 0) + 1);
                scheduleContourRetry(profileId);
            }
            return contourCache.get(profileId) || [];
        } finally {
            if (contourInFlight.get(profileId) === req) contourInFlight.delete(profileId);
        }
    })();

    contourInFlight.set(profileId, req);
    return req;
}

export function useContourInstances(contour) {
    usePluginRevision();
    const profileId = Number(contour) || 0;
    useEffect(() => {
        if (profileId <= 0 || chipSourceOverride || isDocumentHidden()) return;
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

export function useContourChips(contour, name = "", { passive = false } = {}) {
    usePluginRevision();
    const profileId = Number(contour) || 0;
    const overridden = Boolean(chipSourceOverride);
    useEffect(() => {
        if (profileId <= 0 || passive || overridden) return undefined;
        contourWatchers.set(profileId, (contourWatchers.get(profileId) || 0) + 1);
        let alive = true;
        let chipTimer = null;
        const clearChipTimer = () => {
            if (!chipTimer) return;
            clearTimeout(chipTimer);
            chipTimer = null;
        };
        const syncChips = () => {
            clearChipTimer();
            if (!alive || isDocumentHidden() || chipSourceOverride) return;
            const list = contourCache.get(profileId);
            if (!Array.isArray(list) || list.length === 0) return;
            const now = Date.now();
            let nextDue = Infinity;
            for (const inst of list) {
                if (!inst || !inst.id || inst.hasChip === false) continue;
                const st = inst.status && inst.status.state;
                if (st === "needs_secret" || st === "needs_update") continue;
                const interval = chipIntervalMs(inst);
                const updatedMs = inst.chip && inst.chip.updatedAt ? Date.parse(inst.chip.updatedAt) : NaN;
                const attemptMs = chipAttemptAt.get(inst.id) || 0;
                const dueAt = (!inst.chip || !Number.isFinite(updatedMs))
                    ? (attemptMs > 0 ? attemptMs + interval : 0)
                    : Math.max(updatedMs, attemptMs) + interval;
                if (dueAt <= now) {
                    if (!chipInFlight.has(inst.id)) fetchPluginChip(inst.id, { refresh: true });
                    nextDue = Math.min(nextDue, now + interval);
                } else {
                    nextDue = Math.min(nextDue, dueAt);
                }
            }
            if (Number.isFinite(nextDue)) {
                chipTimer = setTimeout(() => {
                    if (!alive || isDocumentHidden()) return;
                    syncChips();
                }, Math.max(1000, nextDue - Date.now()));
            }
        };
        const reloadList = () => {
            if (!alive || isDocumentHidden() || chipSourceOverride) return;
            loadContourInstances(profileId, { refresh: true }).then(() => {
                if (alive) syncChips();
            });
        };
        const onRev = () => {
            syncChips();
        };
        const onVis = () => {
            if (isDocumentHidden()) {
                clearChipTimer();
                clearContourRetry(profileId);
                return;
            }
            reloadList();
            syncChips();
        };
        listeners.add(onRev);
        if (typeof document !== "undefined") {
            document.addEventListener("visibilitychange", onVis);
        }
        if (!isDocumentHidden()) {
            reloadList();
            syncChips();
        }
        return () => {
            alive = false;
            clearChipTimer();
            listeners.delete(onRev);
            if (typeof document !== "undefined") {
                document.removeEventListener("visibilitychange", onVis);
            }
            const left = (contourWatchers.get(profileId) || 1) - 1;
            if (left <= 0) {
                contourWatchers.delete(profileId);
                clearContourRetry(profileId);
            } else {
                contourWatchers.set(profileId, left);
            }
        };
    }, [profileId, passive, overridden]);
    return contourChips(contour, name);
}

export async function fetchPluginInstance(instanceId) {
    if (!instanceId) {
        return {
            ok: false,
            instance: null,
            error: "Plugin instance is missing.",
            errorCode: "bad_request",
        };
    }
    if (instanceInFlight.has(instanceId)) return instanceInFlight.get(instanceId);
    const req = (async () => {
        try {
            const res = await apiFetch(`${API_INSTANCES}/${encodeURIComponent(instanceId)}`, {
                credentials: "same-origin",
            });
            if (!res.ok) {
                const err = await parseErrorPayload(res);
                const fallback = res.status === 404
                    ? `Plugin instance "${instanceId}" was not found.`
                    : err.error;
                return {
                    ok: false,
                    instance: null,
                    error: fallback,
                    errorCode: err.errorCode || (res.status === 404 ? "not_found" : ""),
                };
            }
            const body = await res.json();
            const inst = body && body.instance ? body.instance : null;
            if (!inst) {
                return {
                    ok: false,
                    instance: null,
                    error: `Plugin instance "${instanceId}" was not found.`,
                    errorCode: "not_found",
                };
            }
            storeInstance(inst);
            instanceInFlight.delete(instanceId);
            bump();
            return { ok: true, instance: inst, error: "", errorCode: "" };
        } catch {
            return {
                ok: false,
                instance: null,
                error: "The network is unavailable",
                errorCode: "unavailable",
            };
        } finally {
            instanceInFlight.delete(instanceId);
        }
    })();
    instanceInFlight.set(instanceId, req);
    return req;
}

export async function loadPluginInstance(instanceId) {
    const res = await fetchPluginInstance(instanceId);
    return res.ok ? res.instance : null;
}

export function usePluginInstanceState(plugin) {
    usePluginRevision();
    const inline = plugin && plugin.instance ? plugin.instance : null;
    const id = (inline && inline.id) || (plugin && typeof plugin.id === "string" ? plugin.id : "");
    const [errState, setErrState] = useState({ id: "", error: "", errorCode: "" });
    useEffect(() => {
        if (inline) {
            if (!instanceCache.has(inline.id)) storeInstance(inline);
            return undefined;
        }
        if (!id || instanceCache.has(id)) return undefined;
        let alive = true;
        setErrState((prev) => (prev.id === id ? { id: "", error: "", errorCode: "" } : prev));
        fetchPluginInstance(id).then((res) => {
            if (!alive || res.ok) return;
            setErrState({ id, error: res.error, errorCode: res.errorCode });
        });
        return () => { alive = false; };
    }, [id, inline]);
    const cached = inline
        ? (instanceCache.get(inline.id) || inline)
        : (id ? (instanceCache.get(id) || null) : null);
    if (cached) return { inst: cached, loading: false, error: "", errorCode: "" };
    if (!id) return { inst: null, loading: false, error: "Plugin instance is missing.", errorCode: "bad_request" };
    if (errState.id === id && errState.error) {
        return { inst: null, loading: false, error: errState.error, errorCode: errState.errorCode };
    }
    return { inst: null, loading: true, error: "", errorCode: "" };
}

export function usePluginInstance(plugin) {
    return usePluginInstanceState(plugin).inst;
}

export async function fetchPluginChip(instanceId, { refresh = false } = {}) {
    if (!instanceId) return null;
    if (chipInFlight.has(instanceId)) return chipInFlight.get(instanceId);
    const url = `${API_INSTANCES}/${encodeURIComponent(instanceId)}/chip`;
    chipAttemptAt.set(instanceId, Date.now());
    const req = (async () => {
        try {
            const res = await apiFetch(
                url,
                refresh ? { method: "POST", credentials: "same-origin" } : { credentials: "same-origin" },
            );
            chipAttemptAt.set(instanceId, Date.now());
            if (!res.ok) {
                const err = await parseErrorPayload(res);
                if (err.instanceStatus) updateCachedStatus(instanceId, err.instanceStatus);
                return null;
            }
            const body = await res.json();
            if (body) updateCachedChip(instanceId, body.chip, body.status);
            return body;
        } catch {
            chipAttemptAt.set(instanceId, Date.now());
            return null;
        } finally {
            chipInFlight.delete(instanceId);
        }
    })();
    chipInFlight.set(instanceId, req);
    return req;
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

export function pluginPageUrl(instanceId, pageId) {
    if (!instanceId || !pageId) return "";
    return `${API_INSTANCES}/${encodeURIComponent(instanceId)}/pages/${encodeURIComponent(pageId)}`;
}

export async function listPlugins() {
    try {
        const res = await apiFetch(API_PLUGINS, { credentials: "same-origin" });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, plugins: [], error: err.error, errorCode: err.errorCode };
        }
        const body = await res.json();
        return { ok: true, plugins: body && Array.isArray(body.plugins) ? body.plugins : [], error: "" };
    } catch {
        return { ok: false, plugins: [], error: "The network is unavailable", errorCode: "unavailable" };
    }
}

export async function installPlugin({ path = "", pluginId = "" } = {}) {
    const payload = {};
    if (path && String(path).trim()) payload.path = String(path).trim();
    if (pluginId && String(pluginId).trim()) payload.pluginId = String(pluginId).trim();
    try {
        const res = await apiFetch(`${API_PLUGINS}/install`, {
            method: "POST",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(payload),
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, version: null, review: null, ...err };
        }
        const body = await res.json();
        return { ok: true, version: body.version || null, review: body.review || null, error: "", errorCode: "", errorFields: [] };
    } catch {
        return { ok: false, version: null, review: null, error: "The network is unavailable", errorCode: "unavailable", errorFields: [] };
    }
}

export async function loadPluginVersion(versionId) {
    if (!versionId) return { ok: false, version: null, review: null, error: "Plugin version is missing.", errorCode: "bad_request" };
    try {
        const res = await apiFetch(`${API_PLUGINS}/versions/${encodeURIComponent(String(versionId))}`, {
            credentials: "same-origin",
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, version: null, review: null, ...err };
        }
        const body = await res.json();
        return { ok: true, version: body.version || null, review: body.review || null, error: "", errorCode: "" };
    } catch {
        return { ok: false, version: null, review: null, error: "The network is unavailable", errorCode: "unavailable" };
    }
}

export async function approvePluginVersion(versionId) {
    if (!versionId) return { ok: false, version: null, updatedInstances: [], error: "Plugin version is missing.", errorCode: "bad_request" };
    try {
        const res = await apiFetch(`${API_PLUGINS}/versions/${encodeURIComponent(String(versionId))}/approve`, {
            method: "POST",
            credentials: "same-origin",
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, version: null, updatedInstances: [], ...err };
        }
        const body = await res.json();
        resetPluginCache();
        return {
            ok: true,
            version: body.version || null,
            updatedInstances: body && Array.isArray(body.updatedInstances) ? body.updatedInstances : [],
            error: "",
            errorCode: "",
        };
    } catch {
        return { ok: false, version: null, updatedInstances: [], error: "The network is unavailable", errorCode: "unavailable" };
    }
}

export async function rejectPluginVersion(versionId) {
    if (!versionId) return { ok: false, version: null, error: "Plugin version is missing.", errorCode: "bad_request" };
    try {
        const res = await apiFetch(`${API_PLUGINS}/versions/${encodeURIComponent(String(versionId))}/reject`, {
            method: "POST",
            credentials: "same-origin",
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, version: null, ...err };
        }
        const body = await res.json();
        resetPluginCache();
        return { ok: true, version: body.version || null, error: "", errorCode: "" };
    } catch {
        return { ok: false, version: null, error: "The network is unavailable", errorCode: "unavailable" };
    }
}

export async function deletePlugin(pluginId) {
    if (!pluginId) return { ok: false, error: "Plugin ID is missing." };
    try {
        const res = await apiFetch(`${API_PLUGINS}/${encodeURIComponent(pluginId)}`, {
            method: "DELETE",
            credentials: "same-origin",
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, error: err.error, errorCode: err.errorCode };
        }
        resetPluginCache();
        return { ok: true, error: "" };
    } catch {
        return { ok: false, error: "The network is unavailable", errorCode: "unavailable" };
    }
}

export async function createPluginInstance({ pluginId, profileId, settings = {}, exposeToAgents } = {}) {
    const payload = { pluginId, profileId: Number(profileId) || 0, settings: settings || {} };
    if (typeof exposeToAgents === "boolean") payload.exposeToAgents = exposeToAgents;
    try {
        const res = await apiFetch(API_INSTANCES, {
            method: "POST",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(payload),
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, instance: null, ...err };
        }
        const body = await res.json();
        const inst = body && body.instance ? body.instance : null;
        if (inst) replaceCachedInstance(inst);
        return { ok: true, instance: inst, error: "", errorFields: [] };
    } catch {
        return { ok: false, instance: null, error: "The network is unavailable", errorCode: "unavailable", errorFields: [] };
    }
}

export async function updatePluginInstance(instanceId, patch = {}) {
    if (!instanceId) return { ok: false, instance: null, error: "Plugin instance is missing.", errorFields: [] };
    const payload = {};
    if (Object.hasOwn(patch, "settings") && patch.settings !== undefined) payload.settings = patch.settings;
    if (Object.hasOwn(patch, "exposeToAgents") && patch.exposeToAgents !== undefined) payload.exposeToAgents = Boolean(patch.exposeToAgents);
    if (Object.hasOwn(patch, "toolPolicy") && patch.toolPolicy !== undefined) payload.toolPolicy = patch.toolPolicy;
    if (Object.hasOwn(patch, "pushPrefs") && patch.pushPrefs !== undefined) payload.pushPrefs = patch.pushPrefs;
    try {
        const res = await apiFetch(`${API_INSTANCES}/${encodeURIComponent(instanceId)}`, {
            method: "PATCH",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(payload),
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, instance: null, ...err };
        }
        const body = await res.json();
        const inst = body && body.instance ? body.instance : null;
        if (inst) replaceCachedInstance(inst);
        invalidateInstanceViews(instanceId);
        return { ok: true, instance: inst, error: "", errorFields: [] };
    } catch {
        return { ok: false, instance: null, error: "The network is unavailable", errorCode: "unavailable", errorFields: [] };
    }
}

export async function deletePluginInstance(instanceId) {
    if (!instanceId) return { ok: false, error: "Plugin instance is missing." };
    try {
        const res = await apiFetch(`${API_INSTANCES}/${encodeURIComponent(instanceId)}`, {
            method: "DELETE",
            credentials: "same-origin",
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, error: err.error, errorCode: err.errorCode };
        }
        invalidateInstanceViews(instanceId);
        removeCachedInstance(instanceId);
        return { ok: true, error: "" };
    } catch {
        return { ok: false, error: "The network is unavailable", errorCode: "unavailable" };
    }
}

export async function putPluginSecret(instanceId, secretId, value) {
    if (!instanceId || !secretId) return { ok: false, secret: null, status: null, error: "Instance or secret is missing." };
    try {
        const res = await apiFetch(`${API_INSTANCES}/${encodeURIComponent(instanceId)}/secrets/${encodeURIComponent(secretId)}`, {
            method: "PUT",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ value }),
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, secret: null, status: err.instanceStatus, error: err.error, errorCode: err.errorCode };
        }
        const body = await res.json();
        invalidateInstanceViews(instanceId);
        patchCachedSecret(instanceId, body && body.secret, body && body.status);
        return { ok: true, secret: body.secret || null, status: body.status || null, error: "" };
    } catch {
        return { ok: false, secret: null, status: null, error: "The network is unavailable", errorCode: "unavailable" };
    }
}

export async function deletePluginSecret(instanceId, secretId) {
    if (!instanceId || !secretId) return { ok: false, secret: null, status: null, error: "Instance or secret is missing." };
    try {
        const res = await apiFetch(`${API_INSTANCES}/${encodeURIComponent(instanceId)}/secrets/${encodeURIComponent(secretId)}`, {
            method: "DELETE",
            credentials: "same-origin",
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            return { ok: false, secret: null, status: err.instanceStatus, error: err.error, errorCode: err.errorCode };
        }
        const body = await res.json();
        invalidateInstanceViews(instanceId);
        patchCachedSecret(instanceId, body && body.secret, body && body.status);
        return { ok: true, secret: body.secret || null, status: body.status || null, error: "" };
    } catch {
        return { ok: false, secret: null, status: null, error: "The network is unavailable", errorCode: "unavailable" };
    }
}

// readOptions takes the options of an answer in options.schema.json, dropping
// entries without a value.
function readOptions(body) {
    const raw = body && Array.isArray(body.options) ? body.options : [];
    const options = [];
    for (let i = 0; i < raw.length && options.length < 1000; i += 1) {
        const o = raw[i];
        if (!o || typeof o !== "object" || typeof o.value !== "string" || o.value === "") continue;
        options.push({
            value: o.value,
            label: typeof o.label === "string" && o.label ? o.label : o.value,
            group: typeof o.group === "string" ? o.group : "",
            hint: typeof o.hint === "string" ? o.hint : "",
            suggested: Boolean(o.suggested),
            unavailable: Boolean(o.unavailable),
        });
    }
    return options;
}

// Suggested values for one filter field of a view, from the tool the view
// declares as filterValues. The signal drops a search the typing has moved past.
export async function loadPluginFilterValues(instanceId, viewId, field, query = "", { signal } = {}) {
    if (!instanceId || !viewId || !field) {
        return { ok: false, aborted: false, options: [], note: "", error: "Plugin instance, view or field is missing." };
    }
    const qs = `field=${encodeURIComponent(field)}&q=${encodeURIComponent(query)}`;
    const url = `${API_INSTANCES}/${encodeURIComponent(instanceId)}/views/${encodeURIComponent(viewId)}/filter-values?${qs}`;
    try {
        const res = await apiFetch(url, { credentials: "same-origin", signal });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            if (err.instanceStatus) updateCachedStatus(instanceId, err.instanceStatus);
            return { ok: false, aborted: false, options: [], note: "", error: err.error };
        }
        const body = await res.json();
        return {
            ok: true,
            aborted: false,
            options: readOptions(body),
            note: body && typeof body.note === "string" ? body.note : "",
            error: "",
        };
    } catch (err) {
        if (err && err.name === "AbortError") return { ok: false, aborted: true, options: [], note: "", error: "" };
        return { ok: false, aborted: false, options: [], note: "", error: "The network is unavailable" };
    }
}

export async function loadPluginSettingOptions(instanceId, fieldName) {
    if (!instanceId || !fieldName) {
        return {
            ok: false,
            status: 400,
            options: [],
            note: "",
            error: "Plugin instance or setting field is missing.",
            errorCode: "bad_request",
            missingSecrets: [],
        };
    }
    try {
        const res = await apiFetch(
            `${API_INSTANCES}/${encodeURIComponent(instanceId)}/settings/${encodeURIComponent(fieldName)}/options`,
            { credentials: "same-origin" },
        );
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            if (err.instanceStatus) updateCachedStatus(instanceId, err.instanceStatus);
            const fallbackCode = res.status === 422 ? "needs_secret" : (res.status === 504 ? "timeout" : "");
            return {
                ok: false,
                status: res.status,
                options: [],
                note: "",
                error: err.error,
                errorCode: err.errorCode || fallbackCode,
                missingSecrets: err.missingSecrets,
            };
        }
        const body = await res.json();
        return {
            ok: true,
            status: res.status,
            options: readOptions(body),
            note: body && typeof body.note === "string" ? body.note : "",
            error: "",
            errorCode: "",
            missingSecrets: [],
        };
    } catch {
        return {
            ok: false,
            status: 0,
            options: [],
            note: "",
            error: "The network is unavailable",
            errorCode: "unavailable",
            missingSecrets: [],
        };
    }
}

export async function loadPluginTools(instanceId) {
    if (!instanceId) return { ok: false, tools: [], status: null, error: "Plugin instance is missing.", errorCode: "bad_request" };
    try {
        const res = await apiFetch(`${API_INSTANCES}/${encodeURIComponent(instanceId)}/tools`, {
            credentials: "same-origin",
        });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            if (err.instanceStatus) updateCachedStatus(instanceId, err.instanceStatus);
            return { ok: false, tools: [], status: err.instanceStatus, error: err.error, errorCode: err.errorCode };
        }
        const body = await res.json();
        if (body && body.status) updateCachedStatus(instanceId, body.status);
        return {
            ok: true,
            tools: body && Array.isArray(body.tools) ? body.tools : [],
            status: (body && body.status) || null,
            error: "",
            errorCode: "",
        };
    } catch {
        return { ok: false, tools: [], status: null, error: "The network is unavailable", errorCode: "unavailable" };
    }
}

export async function fetchPluginView(instanceId, viewId, args = {}) {
    if (!instanceId || !viewId) {
        return {
            ok: false,
            kind: "",
            viewId: viewId || "",
            data: null,
            actionSchemas: {},
            instanceStatus: null,
            fetchedAt: "",
            error: "Plugin instance or view is missing.",
            errorCode: "bad_request",
            errorFields: [],
            missingSecrets: [],
        };
    }
    const parsedArgs = args && typeof args === "object" ? args : {};
    const hasArgs = Object.keys(parsedArgs).length > 0;
    const url = `${API_INSTANCES}/${encodeURIComponent(instanceId)}/views/${encodeURIComponent(viewId)}`;
    try {
        const res = hasArgs
            ? await apiFetch(url, {
                method: "POST",
                credentials: "same-origin",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify({ args: parsedArgs }),
            })
            : await apiFetch(url, { credentials: "same-origin" });
        if (!res.ok) {
            const err = await parseErrorPayload(res);
            if (err.instanceStatus) updateCachedStatus(instanceId, err.instanceStatus);
            return {
                ok: false,
                kind: "",
                viewId,
                data: null,
                actionSchemas: {},
                instanceStatus: err.instanceStatus,
                fetchedAt: "",
                error: err.error,
                errorCode: err.errorCode,
                errorFields: err.errorFields,
                missingSecrets: err.missingSecrets,
            };
        }
        const body = await res.json();
        if (body && body.status) updateCachedStatus(instanceId, body.status);
        return {
            ok: true,
            kind: (body && body.kind) || "",
            viewId: (body && body.viewId) || viewId,
            data: (body && body.data) || null,
            actionSchemas: (body && body.actionSchemas && typeof body.actionSchemas === "object") ? body.actionSchemas : {},
            instanceStatus: (body && body.status) || null,
            fetchedAt: (body && body.fetchedAt) || "",
            error: "",
            errorCode: "",
            errorFields: [],
            missingSecrets: [],
        };
    } catch {
        return {
            ok: false,
            kind: "",
            viewId,
            data: null,
            actionSchemas: {},
            instanceStatus: null,
            fetchedAt: "",
            error: "The network is unavailable",
            errorCode: "unavailable",
            errorFields: [],
            missingSecrets: [],
        };
    }
}

function emptyViewState(key = "", status = "empty") {
    return {
        key,
        status,
        isPreview: false,
        kind: "",
        viewId: "",
        data: null,
        actionSchemas: {},
        instanceStatus: null,
        fetchedAt: "",
        refreshing: false,
        refreshError: "",
        refreshErrorCode: "",
        error: "",
        errorCode: "",
        errorFields: [],
        missingSecrets: [],
    };
}

function cachedToViewState(key, cached, refreshing = false) {
    return {
        key,
        status: "ready",
        isPreview: false,
        kind: cached.kind,
        viewId: cached.viewId,
        data: cached.data,
        actionSchemas: cached.actionSchemas || {},
        instanceStatus: cached.instanceStatus || null,
        fetchedAt: cached.fetchedAt || "",
        refreshing,
        refreshError: "",
        refreshErrorCode: "",
        error: "",
        errorCode: "",
        errorFields: [],
        missingSecrets: [],
    };
}

function previewToViewState(key, preview, fallbackKind = "") {
    return {
        key,
        status: "ready",
        isPreview: true,
        kind: preview.kind || fallbackKind || "",
        viewId: "",
        data: preview.data,
        actionSchemas: {},
        instanceStatus: null,
        fetchedAt: "",
        refreshing: true,
        refreshError: "",
        refreshErrorCode: "",
        error: "",
        errorCode: "",
        errorFields: [],
        missingSecrets: [],
    };
}

export async function loadPluginView(instanceId, viewId, args = {}, { force = false, freshMs = DEFAULT_VIEW_FRESH_MS } = {}) {
    if (!instanceId || !viewId) return fetchPluginView(instanceId, viewId, args);
    const parsedArgs = args && typeof args === "object" ? args : {};
    const key = viewCacheKey(instanceId, viewId, parsedArgs);
    if (!force) {
        const cached = readCachedView(key, true);
        if (cached && (Date.now() - cached.storedAt) < freshMs) {
            return {
                ok: true,
                kind: cached.kind,
                viewId: cached.viewId,
                data: cached.data,
                actionSchemas: cached.actionSchemas,
                instanceStatus: cached.instanceStatus,
                fetchedAt: cached.fetchedAt,
                error: "",
                errorCode: "",
                errorFields: [],
                missingSecrets: [],
                fromCache: true,
            };
        }
        const active = viewInFlight.get(key);
        if (active) return active.promise;
    }

    const gen = (viewGen.get(key) || 0) + 1;
    viewGen.set(key, gen);
    const promise = fetchPluginView(instanceId, viewId, parsedArgs).then((res) => {
        const cur = viewInFlight.get(key);
        if (cur && cur.gen === gen) viewInFlight.delete(key);
        if (viewGen.get(key) !== gen) return { ...res, superseded: true };
        if (res.ok) {
            setCachedView(key, {
                kind: res.kind,
                viewId: res.viewId,
                data: res.data,
                actionSchemas: res.actionSchemas,
                instanceStatus: res.instanceStatus,
                fetchedAt: res.fetchedAt,
                storedAt: Date.now(),
            });
        } else if (res.errorCode === "needs_secret" || res.errorCode === "needs_update") {
            viewCache.delete(key);
        }
        return res;
    });
    viewInFlight.set(key, { promise, gen });
    return promise;
}

export function prefetchPluginView(instanceId, viewId, args = {}, opts = {}) {
    if (!instanceId || !viewId) return Promise.resolve(null);
    return loadPluginView(instanceId, viewId, args, { force: false, ...opts }).catch(() => null);
}

// Fetch a view with nextArgs (for example, switching a board filter) and store
// the result under the caller's base cache key so refresh returns the new view.
export async function applyPluginViewArgs(instanceId, viewId, baseArgs = {}, nextArgs = {}) {
    if (!instanceId || !viewId) return fetchPluginView(instanceId, viewId, nextArgs);
    const baseKey = viewCacheKey(instanceId, viewId, baseArgs || {});
    const gen = (viewGen.get(baseKey) || 0) + 1;
    viewGen.set(baseKey, gen);
    viewInFlight.delete(baseKey);
    const res = await fetchPluginView(instanceId, viewId, nextArgs || {});
    if (res.ok && viewGen.get(baseKey) === gen) {
        setCachedView(baseKey, {
            kind: res.kind,
            viewId: res.viewId,
            data: res.data,
            actionSchemas: res.actionSchemas,
            instanceStatus: res.instanceStatus,
            fetchedAt: res.fetchedAt,
            storedAt: Date.now(),
        });
    }
    return res;
}

export function usePluginView(instance, view, args = {}, opts = {}) {
    const instanceId = typeof instance === "string" ? instance : (instance && instance.id) || "";
    const viewDef = opts && opts.viewDef ? opts.viewDef : null;
    const effectiveFreshMs = opts && opts.freshMs > 0 ? opts.freshMs : viewFreshMs(viewDef);
    const preview = opts && opts.preview && opts.preview.data ? opts.preview : null;
    const previewRef = useRef(preview);
    previewRef.current = preview;
    const fallbackKind = (viewDef && viewDef.kind) || "";
    const argsKey = stableStringify(args || {});
    const key = instanceId && view ? `${instanceId}\0${view}\0${argsKey}` : "";

    const [reloadTick, setReloadTick] = useState(0);
    const lastForceTickRef = useRef(0);

    const initialForKey = (targetKey) => {
        if (!targetKey) return emptyViewState("", "empty");
        const cached = readCachedView(targetKey, false);
        if (cached) {
            return cachedToViewState(targetKey, cached, (Date.now() - cached.storedAt) >= effectiveFreshMs);
        }
        if (previewRef.current) {
            return previewToViewState(targetKey, previewRef.current, fallbackKind);
        }
        return emptyViewState(targetKey, "loading");
    };

    const [state, setState] = useState(() => initialForKey(key));

    const refresh = useCallback(() => {
        setReloadTick((n) => n + 1);
    }, []);

    useEffect(() => {
        if (!key) return undefined;
        const onCacheWrite = (updatedKey) => {
            if (updatedKey !== key) return;
            const cached = readCachedView(key, false);
            if (!cached) return;
            setState(cachedToViewState(key, cached, false));
        };
        viewListeners.add(onCacheWrite);
        return () => viewListeners.delete(onCacheWrite);
    }, [key]);

    useEffect(() => {
        const forced = reloadTick !== lastForceTickRef.current;
        lastForceTickRef.current = reloadTick;

        if (!key) {
            setState(emptyViewState("", "empty"));
            return undefined;
        }
        let alive = true;
        let parsedArgs = {};
        try {
            parsedArgs = JSON.parse(argsKey);
        } catch {
            parsedArgs = {};
        }
        const cached = readCachedView(key, true);
        const fresh = Boolean(cached && (Date.now() - cached.storedAt) < effectiveFreshMs);
        if (!forced && cached && fresh) {
            setState(cachedToViewState(key, cached, false));
            return undefined;
        }
        if (cached) {
            setState(cachedToViewState(key, cached, true));
        } else if (previewRef.current) {
            setState(previewToViewState(key, previewRef.current, fallbackKind));
        } else {
            setState(emptyViewState(key, "loading"));
        }

        loadPluginView(instanceId, view, parsedArgs, {
            force: forced,
            freshMs: effectiveFreshMs,
        }).then((res) => {
            if (!alive || res.superseded) return;
            if (!res.ok) {
                if (res.errorCode === "needs_secret" || res.errorCode === "needs_update") {
                    setState({
                        ...emptyViewState(key, "error"),
                        viewId: view,
                        instanceStatus: res.instanceStatus,
                        error: res.error,
                        errorCode: res.errorCode,
                        errorFields: res.errorFields,
                        missingSecrets: res.missingSecrets,
                    });
                    return;
                }
                const latest = readCachedView(key, false) || cached;
                if (latest) {
                    setState({
                        ...cachedToViewState(key, latest, false),
                        refreshError: res.error || "Could not refresh",
                        refreshErrorCode: res.errorCode || "",
                    });
                    return;
                }
                setState({
                    ...emptyViewState(key, "error"),
                    viewId: view,
                    instanceStatus: res.instanceStatus,
                    error: res.error,
                    errorCode: res.errorCode,
                    errorFields: res.errorFields,
                    missingSecrets: res.missingSecrets,
                });
                return;
            }
            setState({
                key,
                status: "ready",
                isPreview: false,
                kind: res.kind,
                viewId: res.viewId,
                data: res.data,
                actionSchemas: res.actionSchemas,
                instanceStatus: res.instanceStatus,
                fetchedAt: res.fetchedAt,
                refreshing: false,
                refreshError: "",
                refreshErrorCode: "",
                error: "",
                errorCode: "",
                errorFields: [],
                missingSecrets: [],
            });
        });

        return () => { alive = false; };
    }, [instanceId, view, argsKey, reloadTick, effectiveFreshMs, key, fallbackKind]);

    const visible = state.key === key ? state : initialForKey(key);
    return { ...visible, refresh };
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
    const sc = result && result.structuredContent;
    const needs = sc && typeof sc === "object" && sc.needs && typeof sc.needs === "object" ? sc.needs : null;
    if (!needs) {
        markInstanceViewsStale(instanceId);
    }
    return {
        ok: true,
        needs,
        data: res.data,
        message: result ? contentText(result.content) : "",
    };
}

export function resolvePluginContour(profileMap, rawName) {
    const want = String(rawName || "").trim();
    if (!want || !Array.isArray(profileMap)) return null;
    const exact = profileMap.find((p) => p && (p.profile === want || p.name === want));
    if (exact) return { id: Number(exact.id) || 0, name: exact.profile || exact.name || want };
    const lower = want.toLowerCase();
    const folded = profileMap.find((p) => p && (
        String(p.profile || "").toLowerCase() === lower || String(p.name || "").toLowerCase() === lower
    ));
    return folded ? { id: Number(folded.id) || 0, name: folded.profile || folded.name || want } : null;
}

export function usePluginAction(exec) {
    const run = useAction();
    return useCallback(
        (instance, tool, args = {}, opts = {}) => pluginAction(run, instance, tool, args, { ...opts, exec }),
        [run, exec],
    );
}
