// Connected machines: composite keys, snapshot adaptation, route/action
// whitelists, independent polling, and offline state. All remote-node logic
// stays in this module; the main host snapshot itself is never merged.

import { useEffect, useRef, useState } from "preact/hooks";

import { contourName } from "./contour.js";
import { viewing } from "./viewing.js";

const KEY_RE = /^([1-9]\d*)~(.+)$/;
const KEY_PARAMS = ["session", "name", "contour", "project", "profile"];
const NODES_URL = "/api/nodes";

// Route suffixes allowed through /api/n/{id}/... (mirrors peerProxySpecs in cmd/aacpanel/peer_proxy.go).
const ALLOWED_ROUTES = new Set([
    "host",
    "chat",
    "chat/stream",
    "chat/previous",
    "chat/search",
    "chat/image",
    "chat/call",
    "chat/text",
    "chat/task",
    "chat/observer",
    "chat/agent",
    "chat/file",
    "chat/file/download",
    "chat/file/page",
    "sessions/archive",
    "sessions/names",
    "session/permission",
    "session/models",
    "session/commands",
    "session/intent",
    "codex/models",
    "agy/models",
    "actions",
]);

// Action kinds allowed on connected panels (mirrors peerScopePolicies[conversations]).
const ALLOWED_ACTIONS = new Set([
    "session.open",
    "session.resume",
    "session.close",
    "session.restart",
    "session.send",
    "session.answer",
    "session.dismiss",
    "session.stop",
    "session.escape",
    "session.file",
    "session.command",
    "session.permit",
    "session.unqueue",
    "session.set",
    "session.rename",
    "task.stop",
    "agent.stop",
]);

const STRIP_SESSION_FIELDS = [
    "cwd", "home", "path", "checkout", "configDir", "codexHome", "agyHome",
    "claudeBin", "account", "accountId", "prepareAvailable", "heavyPlace",
    "pid", "res", "launch",
];

let registry = [];
let stateMap = new Map();
let tickVersion = 0;
let pollNodeFn = null;
let loadNodesFn = null;
const tickListeners = new Set();
const onlineListeners = new Set();

function emitTick() {
    tickVersion += 1;
    for (const fn of tickListeners) fn(tickVersion);
}

function emitOnline(nodeId) {
    for (const fn of onlineListeners) fn(nodeId);
}

export function setNodes(list) {
    registry = Array.isArray(list) ? list.filter((n) => n && Number.isInteger(n.id) && n.id > 0) : [];
    emitTick();
}

export function setNodeStates(next) {
    stateMap = next instanceof Map ? next : new Map();
    emitTick();
}

export function getNodes() {
    return registry;
}

export function getNode(id, nodes = registry) {
    const num = Number(id);
    if (!Number.isInteger(num) || num <= 0) return null;
    return (nodes || []).find((n) => n && n.id === num) || null;
}

export function looksRemoteKey(value) {
    return typeof value === "string" && KEY_RE.test(value);
}

export function parseKey(value, nodes = registry) {
    if (typeof value !== "string") return null;
    const m = KEY_RE.exec(value);
    if (!m) return null;
    const nodeId = Number(m[1]);
    const node = getNode(nodeId, nodes);
    if (!node) return null;
    return { nodeId, local: m[2], node };
}

export function isRemote(value, nodes = registry) {
    return Boolean(parseKey(value, nodes));
}

export function nodeIdOf(value, nodes = registry) {
    const parsed = parseKey(value, nodes);
    return parsed ? parsed.nodeId : 0;
}

export function nodeOf(value, nodes = registry) {
    const parsed = parseKey(value, nodes);
    return parsed ? parsed.node : null;
}

export function prefixKey(nodeId, value) {
    const raw = value === null || value === undefined ? "" : String(value);
    if (!raw || !nodeId) return raw;
    return `${nodeId}~${raw}`;
}

export function stripKey(value, nodes = registry) {
    const parsed = parseKey(value, nodes);
    return parsed ? parsed.local : value;
}

function nodeName(node, fallbackId = 0) {
    return (node && node.name) || (fallbackId ? `machine ${fallbackId}` : "remote machine");
}

function routeAllowed(node, suffix) {
    if (!ALLOWED_ROUTES.has(suffix)) return false;
    const routes = node && node.capabilities && node.capabilities.routes;
    if (!Array.isArray(routes) || routes.length === 0) return true;
    const tail = ` /peer/v1/${suffix}`;
    return routes.some((r) => typeof r === "string" && r.endsWith(tail));
}

// nodeURL rewrites /api/... URLs carrying a known remote node key in session,
// name, contour, project, or profile to /api/n/{id}/... without the prefix.
// Disallowed routes or mixed machines throw instead of falling back to local.
export function nodeURL(rawUrl, nodes = registry) {
    if (typeof rawUrl !== "string" || !rawUrl.startsWith("/api/") || rawUrl.startsWith("/api/n/")) {
        return rawUrl;
    }
    const qAt = rawUrl.indexOf("?");
    const hashAt = rawUrl.indexOf("#");
    const pathEnd = qAt >= 0 ? (hashAt >= 0 ? Math.min(qAt, hashAt) : qAt) : (hashAt >= 0 ? hashAt : rawUrl.length);
    const pathname = rawUrl.slice(0, pathEnd);
    const queryStr = qAt >= 0 ? rawUrl.slice(qAt + 1, hashAt >= 0 ? hashAt : rawUrl.length) : "";
    const hash = hashAt >= 0 ? rawUrl.slice(hashAt) : "";
    if (!queryStr) return rawUrl;

    const params = new URLSearchParams(queryStr);
    let picked = null;
    const matched = [];
    for (const key of KEY_PARAMS) {
        if (!params.has(key)) continue;
        const parsed = parseKey(params.get(key), nodes);
        if (!parsed) continue;
        if (picked && picked.nodeId !== parsed.nodeId) {
            throw new Error("Mixed machines in one request");
        }
        picked = parsed;
        matched.push([key, parsed.local]);
    }
    if (!picked) return rawUrl;

    const suffix = pathname.slice("/api/".length);
    if (!routeAllowed(picked.node, suffix)) {
        throw new Error(`Open ${nodeName(picked.node, picked.nodeId)} to do this`);
    }
    for (const [key, local] of matched) params.set(key, local);
    const qs = params.toString();
    return `/api/n/${picked.nodeId}/${suffix}${qs ? `?${qs}` : ""}${hash}`;
}

// prepareRemoteAction returns null for local actions, { error } for blocked
// remote actions, or the rewritten request descriptor for /api/n/{id}/actions.
export function prepareRemoteAction(kind, target, params = {}, nodes = registry, hasCustomSend = false) {
    let picked = null;
    const cleanTargetParsed = parseKey(target, nodes);
    if (cleanTargetParsed) picked = cleanTargetParsed;

    const srcParams = params && typeof params === "object" ? params : {};
    const paramHits = [];
    for (const key of ["project", "contour", "profile", "parent"]) {
        if (typeof srcParams[key] !== "string") continue;
        const parsed = parseKey(srcParams[key], nodes);
        if (!parsed) continue;
        if (picked && picked.nodeId !== parsed.nodeId) {
            return { error: "Mixed machines in one action" };
        }
        picked = parsed;
        paramHits.push([key, parsed.local]);
    }
    if (!picked) return null;

    const label = nodeName(picked.node, picked.nodeId);
    const actions = picked.node.capabilities && picked.node.capabilities.actions;
    const blocked = hasCustomSend
        || !ALLOWED_ACTIONS.has(kind)
        || (Array.isArray(actions) && !actions.includes(kind))
        || (kind === "session.send" && srcParams.act !== undefined && srcParams.act !== null && srcParams.act !== "");
    if (blocked) {
        return { error: `Open ${label} to do this` };
    }

    const cleanParams = { ...srcParams };
    for (const [key, local] of paramHits) {
        cleanParams[key] = key === "project" && /^[1-9]\d*$/.test(local) ? Number(local) : local;
    }
    return {
        nodeId: picked.nodeId,
        node: picked.node,
        url: `/api/n/${picked.nodeId}/actions`,
        target: cleanTargetParsed ? cleanTargetParsed.local : target,
        params: cleanParams,
    };
}

export function operationID() {
    if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
        return crypto.randomUUID();
    }
    const bytes = new Uint8Array(16);
    if (typeof crypto !== "undefined" && typeof crypto.getRandomValues === "function") {
        crypto.getRandomValues(bytes);
    } else {
        for (let i = 0; i < 16; i += 1) bytes[i] = Math.floor(Math.random() * 256);
    }
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = [...bytes].map((b) => b.toString(16).padStart(2, "0")).join("");
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

// explainRemote turns peer relay errors into human text without leaking raw Go errors.
export function explainRemote(status, text, name = "remote machine") {
    let parsed = null;
    try {
        parsed = JSON.parse(String(text || "").trim());
    } catch {
        parsed = null;
    }
    const errText = parsed && typeof parsed.error === "string" ? parsed.error : "";
    if (status === 409) {
        if ((parsed && parsed.state === "running") || /under way/i.test(errText)) {
            return `${name} is still doing it`;
        }
        if ((parsed && parsed.state === "unknown") || /unknown/i.test(errText)) {
            return `It is not known whether ${name} did it. Check before pressing again`;
        }
    }
    if (status === 502 && parsed && parsed.revoked) {
        return `The key was revoked. Connect ${name} again in Settings`;
    }
    if (status === 503 && parsed && parsed.offline) {
        return `No connection to ${name}`;
    }
    return errText;
}

const STAMP_DAY = new Intl.DateTimeFormat("ru-RU", { day: "2-digit", month: "2-digit" });
const STAMP_TIME = new Intl.DateTimeFormat("ru-RU", { hour: "2-digit", minute: "2-digit" });

export function formatSince(value, now = new Date()) {
    if (!value) return "";
    const date = value instanceof Date ? value : new Date(value);
    if (!Number.isFinite(date.getTime())) return "";
    const clock = STAMP_TIME.format(date);
    const sameDay = date.getFullYear() === now.getFullYear()
        && date.getMonth() === now.getMonth()
        && date.getDate() === now.getDate();
    return sameDay ? clock : `${STAMP_DAY.format(date)} · ${clock}`;
}

function cachedTimeOf(header, raw) {
    if (header) {
        const parsed = Date.parse(header);
        if (Number.isFinite(parsed)) return new Date(parsed).toISOString();
    }
    if (raw && typeof raw === "object") {
        const sec = Number(raw.sessionsAt || raw.at || 0);
        if (sec > 0) return new Date(sec * 1000).toISOString();
        const ms = Number(raw.atMs || 0);
        if (ms > 0) return new Date(ms).toISOString();
    }
    return null;
}

export function nodeBanner(state, now = new Date()) {
    if (!state) return "";
    const name = nodeName(state.node, state.node && state.node.id);
    if (state.status !== "online") {
        if (state.status === "revoked") {
            return `The key was revoked. Connect ${name} again in Settings`;
        }
        const when = formatSince(state.lastSeen, now);
        return when ? `No connection since ${when}` : "No connection";
    }
    const silentSec = state.snapshot && state.snapshot.silentSec;
    if (typeof silentSec === "number" && silentSec >= 60) {
        const minutes = Math.round(silentSec / 60);
        const span = minutes < 60 ? `${minutes} min` : `${Math.round(minutes / 60)} h`;
        return `The agent on ${name} has been silent for ${span}`;
    }
    return "";
}

export function nodeExec(node, state) {
    const label = nodeName(node, node && node.id);
    const online = Boolean(state && state.status === "online");
    const revoked = Boolean(state && state.status === "revoked");
    const kinds = node && node.capabilities && Array.isArray(node.capabilities.actions)
        ? node.capabilities.actions
        : [];
    return {
        available: online,
        reason: online
            ? ""
            : revoked
                ? `The key was revoked. Connect ${label} again in Settings`
                : `No connection to ${label}`,
        kinds,
        missing: `Open ${label} to do this`,
        remote: true,
        nodeId: node ? node.id : 0,
        nodeName: label,
    };
}

export function execForSession(name, snapshot, ownExec) {
    const parsed = parseKey(name);
    if (!parsed) return ownExec;
    const states = snapshot && snapshot.nodeStates instanceof Map ? snapshot.nodeStates : stateMap;
    const state = states.get(parsed.nodeId) || { status: "offline", node: parsed.node };
    return nodeExec(state.node || parsed.node, state);
}

export function nodeAsOf(nodeId, snapshot, now = new Date()) {
    const states = snapshot && snapshot.nodeStates instanceof Map ? snapshot.nodeStates : stateMap;
    const state = states.get(Number(nodeId));
    if (!state || state.status === "online") return null;
    return formatSince(state.lastSeen, now) || "";
}

function adaptLimitBlock(block) {
    const ageSec = typeof block.ageSec === "number"
        ? block.ageSec
        : block.fresh === true ? 0 : 900;
    const out = { ageSec };
    if (block.at !== undefined) out.at = block.at;
    if (block.fiveHour) out.fiveHour = block.fiveHour;
    if (block.sevenDay) out.sevenDay = block.sevenDay;
    if (block.day) out.day = block.day;
    if (block.reached) out.reached = block.reached;
    return out;
}

// adaptLimits translates peer limits[] ({ contour, profile, agents[] }) into
// the contour record shape that ProfileLimits and ContourLimits read.
export function adaptLimits(nodeId, rawLimits) {
    if (!Array.isArray(rawLimits)) return [];
    return rawLimits.map((entry) => {
        const out = {
            contour: entry && entry.contour ? prefixKey(nodeId, entry.contour) : "",
            profile: entry && entry.profile ? prefixKey(nodeId, entry.profile) : "",
        };
        for (const row of (entry && Array.isArray(entry.agents) ? entry.agents : [])) {
            if (!row) continue;
            const block = adaptLimitBlock(row);
            if (row.agent === "claude") Object.assign(out, block);
            else if (row.agent === "codex") out.codex = block;
            else if (row.agent === "agy" || row.agent === "gemini") out.gemini = block;
        }
        return out;
    });
}

function placeholderContour(node) {
    const id = node.id;
    const label = nodeName(node, id);
    return {
        id: 0,
        profile: prefixKey(id, label),
        name: "",
        default: false,
        groups: [],
        nodeId: id,
        nodeName: label,
        nodeAddress: node.address || "",
        remote: true,
        placeholder: true,
    };
}

function adaptProject(nodeId, pr) {
    const out = {
        id: prefixKey(nodeId, pr.id),
        name: pr.name,
        session: prefixKey(nodeId, pr.session || pr.name),
    };
    if (pr.comment) out.comment = pr.comment;
    if (pr.agent) out.agent = pr.agent;
    return out;
}

function adaptSession(nodeId, raw, fallbackContour) {
    const item = { ...raw };
    for (const key of STRIP_SESSION_FIELDS) delete item[key];
    item.session = prefixKey(nodeId, raw.session);
    item.nodeId = nodeId;

    if (raw.parent && raw.parent.session) {
        item.parent = { ...raw.parent, session: prefixKey(nodeId, raw.parent.session) };
        delete item.parent.configDir;
    } else {
        delete item.parent;
    }

    if (raw.project && raw.project.id) {
        item.project = {
            id: prefixKey(nodeId, raw.project.id),
            name: raw.project.name || "",
            ...(raw.project.session ? { session: prefixKey(nodeId, raw.project.session) } : {}),
            ...(raw.project.group ? { group: raw.project.group } : {}),
        };
    } else if (raw.project === null) {
        item.project = null;
    }

    if (raw.contour) item.contour = prefixKey(nodeId, raw.contour);
    if (raw.profile) item.profile = prefixKey(nodeId, raw.profile);
    if (!item.contour && fallbackContour.id) item.contour = fallbackContour.id;
    if (!item.profile && fallbackContour.profile) item.profile = fallbackContour.profile;
    return item;
}

// adaptSnapshot prefixes all identifiers of a connected panel's trimmed host
// snapshot, translates limits, removes filesystem paths, and places unmapped
// sessions under the node's own contour rather than local personal.
export function adaptSnapshot(node, raw) {
    const nodeId = node.id;
    const label = nodeName(node, nodeId);
    if (!raw || typeof raw !== "object") {
        return {
            at: 0,
            atMs: 0,
            silentSec: null,
            placeholder: true,
            profileMap: [placeholderContour(node)],
            sessions: [],
            sessionNotes: [],
            commonNotes: [],
            limits: [],
        };
    }

    const rawProfiles = Array.isArray(raw.profileMap) ? raw.profileMap : [];
    let profileMap = rawProfiles.map((p) => ({
        id: prefixKey(nodeId, p.id),
        profile: prefixKey(nodeId, p.profile),
        name: p.profile,
        default: false,
        rawDefault: Boolean(p.default),
        nodeId,
        nodeName: label,
        nodeAddress: node.address || "",
        remote: true,
        groups: (Array.isArray(p.groups) ? p.groups : []).map((g, gi) => ({
            id: prefixKey(nodeId, `${p.id}-${g.name || gi}`),
            name: g.name,
            projects: (Array.isArray(g.projects) ? g.projects : []).map((pr) => adaptProject(nodeId, pr)),
        })),
    }));

    const rawSessions = Array.isArray(raw.sessions) ? raw.sessions : [];
    if (profileMap.length === 0) {
        const seenProfiles = [...new Set(rawSessions.map((s) => s && s.profile).filter(Boolean))];
        if (seenProfiles.length > 0) {
            profileMap = seenProfiles.map((name) => ({
                id: 0,
                profile: prefixKey(nodeId, name),
                name,
                default: false,
                rawDefault: false,
                nodeId,
                nodeName: label,
                nodeAddress: node.address || "",
                remote: true,
                groups: [],
            }));
        } else {
            const fallbackName = raw.hostName || label;
            profileMap = [{
                ...placeholderContour(node),
                id: 0,
                profile: prefixKey(nodeId, fallbackName),
                name: "",
                placeholder: false,
            }];
        }
    }

    const fallbackContour = profileMap.find((p) => p.rawDefault) || profileMap[0];
    for (const p of profileMap) delete p.rawDefault;

    const sessions = rawSessions.map((s) => adaptSession(nodeId, s, fallbackContour));
    const liveNames = new Set(rawSessions.map((s) => s && s.session).filter(Boolean));
    const sessionNotes = [];
    const commonNotes = [];
    for (const note of (Array.isArray(raw.sessionNotes) ? raw.sessionNotes : [])) {
        if (typeof note !== "string" || !note) continue;
        const at = note.indexOf(":");
        const target = at > 0 ? note.slice(0, at) : "";
        if (target && liveNames.has(target)) {
            sessionNotes.push(`${prefixKey(nodeId, target)}:${note.slice(at + 1)}`);
        } else {
            commonNotes.push(note);
        }
    }

    const limits = adaptLimits(nodeId, raw.limits);
    const at = Number(raw.sessionsAt || raw.at || 0);
    const atMs = Number(raw.atMs) > 0 ? Number(raw.atMs) : (at ? at * 1000 : 0);
    const rawAge = typeof raw.ageSec === "number" && Number.isFinite(raw.ageSec) ? raw.ageSec : null;
    const rawSessAge = typeof raw.sessionsAgeSec === "number" && Number.isFinite(raw.sessionsAgeSec) ? raw.sessionsAgeSec : null;
    const silentSec = (rawAge !== null || rawSessAge !== null)
        ? Math.max(rawAge || 0, rawSessAge || 0)
        : null;
    return {
        at,
        atMs,
        silentSec,
        hostName: raw.hostName || label,
        agents: Array.isArray(raw.agents) ? raw.agents : [],
        profileMap,
        sessions,
        sessionNotes,
        commonNotes,
        limits,
    };
}

export function adaptArchive(nodeId, data) {
    if (!data || !Array.isArray(data.rows) || !nodeId) return data;
    return {
        ...data,
        rows: data.rows.map((row) => {
            const next = { ...row };
            delete next.cwd;
            delete next.home;
            delete next.path;
            delete next.codexHome;
            delete next.agyHome;
            delete next.account;
            delete next.accountId;
            if (row.name) next.name = prefixKey(nodeId, row.name);
            if (row.contour) next.contour = prefixKey(nodeId, row.contour);
            if (row.profile) next.profile = prefixKey(nodeId, row.profile);
            if (row.project && row.project.id) {
                next.project = {
                    id: prefixKey(nodeId, row.project.id),
                    name: row.project.name || "",
                    ...(row.project.session ? { session: prefixKey(nodeId, row.project.session) } : {}),
                    ...(row.project.group ? { group: row.project.group } : {}),
                };
            }
            if (row.parent && row.parent.session) {
                next.parent = { ...row.parent, session: prefixKey(nodeId, row.parent.session) };
            }
            return next;
        }),
    };
}

// mergeSnapshots produces the combined view snapshot handed only to the
// session lists, card menus, and conversation screen. Local snapshot stays intact.
export function mergeSnapshots(local, states) {
    if (!local || !states || states.size === 0) return local;
    const base = local || { profileMap: [], sessions: [], sessionNotes: [], limits: null };
    const profileMap = [...(base.profileMap || [])];
    const sessions = [...(base.sessions || [])];
    const sessionNotes = [...(base.sessionNotes || [])];
    const localContours = (base.limits && Array.isArray(base.limits.contours))
        ? base.limits.contours
        : (base.limits ? [base.limits] : []);
    const contours = [...localContours];
    const nodeAt = new Map();

    for (const [nodeId, state] of states.entries()) {
        const snap = state && state.snapshot;
        if (!snap) continue;
        profileMap.push(...(snap.profileMap || []));
        sessions.push(...(snap.sessions || []));
        sessionNotes.push(...(snap.sessionNotes || []));
        contours.push(...(snap.limits || []));
        if (snap.atMs) nodeAt.set(nodeId, snap.atMs);
    }

    const limits = (base.limits || contours.length > 0)
        ? { ...(base.limits || {}), contours }
        : null;
    return {
        ...base,
        profileMap,
        sessions,
        sessionNotes,
        limits,
        nodeStates: states,
        nodeAt,
    };
}

export function nodeStateForContour(profileKey, entry = null, snapshot = null) {
    const nodeId = (entry && entry.nodeId) || nodeIdOf(profileKey);
    if (!nodeId) return null;
    const states = snapshot && snapshot.nodeStates instanceof Map ? snapshot.nodeStates : stateMap;
    const state = states.get(nodeId);
    if (!state) return null;
    return {
        ...state,
        nodeId,
        banner: nodeBanner(state),
        commonNotes: (state.snapshot && state.snapshot.commonNotes) || [],
    };
}

export function contourOnline(profileKey, snapshot = null) {
    const state = nodeStateForContour(profileKey, null, snapshot);
    return !state || state.status === "online";
}

export function orderContourNames(known, profiles = [], sessions = []) {
    const list = Array.isArray(known) ? known : [];
    const hasRemote = list.some((n) => isRemote(n)) || (profiles || []).some((p) => p && p.remote);
    if (!hasRemote) return list;

    const localNames = [];
    const remoteNames = [];
    const seen = new Set();
    for (const name of list) {
        if (!name || seen.has(name)) continue;
        seen.add(name);
        if (isRemote(name)) remoteNames.push(name);
        else localNames.push(name);
    }
    const hasLocalProfile = (profiles || []).some((p) => p && !p.remote);
    if (!hasLocalProfile) {
        for (const s of sessions || []) {
            if (!s || isRemote(s.session)) continue;
            const name = contourName(s.profile);
            if (!seen.has(name)) {
                seen.add(name);
                localNames.push(name);
            }
        }
        if (localNames.length === 0) localNames.push(contourName(""));
    }
    return [...localNames, ...remoteNames];
}

export function contourLabel(profileKey, profiles = [], nodes = registry) {
    const parsed = parseKey(profileKey, nodes);
    if (!parsed) return profileKey;
    const label = nodeName(parsed.node, parsed.nodeId);
    const sameNode = (profiles || []).filter((p) => p && p.nodeId === parsed.nodeId);
    const entry = sameNode.find((p) => p.profile === profileKey);
    if (sameNode.length <= 1 || (entry && entry.placeholder)) return label;
    const rawName = (entry && entry.name) || parsed.local;
    return rawName ? `${label} · ${rawName}` : label;
}

export function remoteContours(states = stateMap, nodes = registry) {
    const out = [];
    for (const node of nodes || []) {
        const state = states instanceof Map ? states.get(node.id) : null;
        const snap = state && state.snapshot;
        if (!snap || snap.placeholder || !Array.isArray(snap.profileMap)) continue;
        const label = nodeName(node, node.id);
        for (const p of snap.profileMap) {
            const parsed = parseKey(p && p.id, nodes);
            if (!parsed || !/^[1-9]\d*$/.test(parsed.local)) continue;
            out.push({
                key: prefixKey(node.id, `contour:${parsed.local}`),
                name: p.name ? `${label} · ${p.name}` : label,
                nodeId: node.id,
                remote: true,
                projects: [],
            });
        }
    }
    return out;
}

export function remoteSessions() {
    const out = [];
    for (const state of stateMap.values()) {
        if (state && state.snapshot && Array.isArray(state.snapshot.sessions)) {
            out.push(...state.snapshot.sessions);
        }
    }
    return out;
}

export function remoteAt(nodeId) {
    const state = stateMap.get(Number(nodeId));
    return (state && state.snapshot && state.snapshot.atMs) || 0;
}

export function pollRemoteNode(nodeId) {
    if (pollNodeFn) pollNodeFn(Number(nodeId));
}

export function reloadNodes() {
    return loadNodesFn ? loadNodesFn() : Promise.resolve();
}

export function onNodeOnline(fn) {
    onlineListeners.add(fn);
    return () => onlineListeners.delete(fn);
}

export function useNodeTick() {
    const [tick, setTick] = useState(tickVersion);
    useEffect(() => {
        tickListeners.add(setTick);
        return () => tickListeners.delete(setTick);
    }, []);
    return tick;
}

// useNodes discovers configured connected panels and polls each one
// independently. When /api/nodes returns no nodes, no node polling runs.
export function useNodes({ onUnauthorized } = {}) {
    const [nodes, setNodesList] = useState([]);
    const [states, setStates] = useState(() => new Map());
    const [loading, setLoading] = useState(true);
    const nodesRef = useRef([]);
    const statesRef = useRef(new Map());
    const loadedRef = useRef(false);
    const nodesInFlight = useRef(false);
    const reloadQueued = useRef(false);
    const inFlight = useRef(new Set());
    const viewedNodes = useRef(new Set());
    const alive = useRef(true);
    const onAuthRef = useRef(onUnauthorized);
    onAuthRef.current = onUnauthorized;

    const actionsRef = useRef(null);
    if (!actionsRef.current) {
        const commitStates = (next) => {
            statesRef.current = next;
            setNodeStates(next);
            setStates(new Map(next));
        };

        // Read statesRef and nodesRef strictly after all awaits so concurrent
        // responses merge cleanly and removed nodes are never resurrected.
        const applyNode = (id, compute) => {
            if (!alive.current) return false;
            const latestNode = nodesRef.current.find((n) => n && n.id === id);
            if (!latestNode) return false;
            const cur = statesRef.current.get(id) || {
                node: latestNode,
                status: "offline",
                lastSeen: latestNode.lastSeen || null,
                snapshot: null,
            };
            const nextState = compute(cur, latestNode);
            if (!nextState) return false;
            const nextMap = new Map(statesRef.current);
            nextMap.set(id, nextState);
            commitStates(nextMap);
            return true;
        };

        const pollNode = async (nodeId) => {
            const id = Number(nodeId);
            const node = nodesRef.current.find((n) => n && n.id === id);
            if (!node || inFlight.current.has(id)) return;
            inFlight.current.add(id);

            const seen = parseKey(viewing(), nodesRef.current);
            let qs = "";
            let clearingView = false;
            if (seen && seen.nodeId === id) {
                qs = `?viewing=${encodeURIComponent(seen.local)}`;
                viewedNodes.current.add(id);
            } else if (viewedNodes.current.has(id)) {
                qs = "?viewing=";
                clearingView = true;
            }
            const url = `/api/n/${id}/host${qs}`;
            try {
                const response = await fetch(url, { headers: { Accept: "application/json" } });
                if (!alive.current) return;
                if (response.status === 401) {
                    if (onAuthRef.current) onAuthRef.current({ unauthorized: true, status: 401 });
                    return;
                }
                if (response.ok) {
                    const fromCache = Boolean(response.headers && response.headers.get("X-From-Cache") === "1");
                    const cachedAtHeader = response.headers && response.headers.get("X-Cached-At");
                    if (fromCache) {
                        let raw = null;
                        try {
                            raw = await response.json();
                        } catch {
                            raw = null;
                        }
                        applyNode(id, (cur, latestNode) => {
                            const hasOwn = Boolean(cur.snapshot && !cur.snapshot.placeholder);
                            return {
                                node: latestNode,
                                status: "offline",
                                lastSeen: (hasOwn && cur.lastSeen)
                                    ? cur.lastSeen
                                    : (cachedTimeOf(cachedAtHeader, raw) || cur.lastSeen || latestNode.lastSeen || null),
                                snapshot: hasOwn
                                    ? cur.snapshot
                                    : (raw ? adaptSnapshot(latestNode, raw) : (cur.snapshot || adaptSnapshot(latestNode, null))),
                            };
                        });
                        return;
                    }
                    const raw = await response.json();
                    if (clearingView) viewedNodes.current.delete(id);
                    let becameOnline = false;
                    applyNode(id, (cur, latestNode) => {
                        const adapted = adaptSnapshot(latestNode, raw);
                        becameOnline = cur.status !== "online";
                        return {
                            node: latestNode,
                            status: "online",
                            lastSeen: new Date().toISOString(),
                            snapshot: adapted,
                        };
                    });
                    if (becameOnline) emitOnline(id);
                    return;
                }
                let body = null;
                try {
                    body = await response.json();
                } catch {
                    body = null;
                }
                if (response.status === 502 && body && body.revoked) {
                    applyNode(id, (cur, latestNode) => ({
                        node: latestNode,
                        status: "revoked",
                        lastSeen: cur.lastSeen || latestNode.lastSeen || null,
                        snapshot: cur.snapshot || adaptSnapshot(latestNode, null),
                    }));
                    return;
                }
                applyNode(id, (cur, latestNode) => ({
                    node: latestNode,
                    status: "offline",
                    lastSeen: (body && body.lastSeen) || cur.lastSeen || latestNode.lastSeen || null,
                    snapshot: cur.snapshot || adaptSnapshot(latestNode, null),
                }));
            } catch {
                applyNode(id, (cur, latestNode) => ({
                    node: latestNode,
                    status: "offline",
                    lastSeen: cur.lastSeen || latestNode.lastSeen || null,
                    snapshot: cur.snapshot || adaptSnapshot(latestNode, null),
                }));
            } finally {
                inFlight.current.delete(id);
            }
        };

        const loadNodes = async () => {
            if (nodesInFlight.current) {
                reloadQueued.current = true;
                return;
            }
            nodesInFlight.current = true;
            try {
                const response = await fetch(NODES_URL, { headers: { Accept: "application/json" } });
                if (!alive.current) return;
                if (response.status === 401) {
                    if (onAuthRef.current) onAuthRef.current({ unauthorized: true, status: 401 });
                    return;
                }
                if (response.status === 404) {
                    loadedRef.current = true;
                    setLoading(false);
                    return;
                }
                if (!response.ok) return;
                const body = await response.json();
                if (!alive.current) return;
                const list = body && Array.isArray(body.nodes)
                    ? body.nodes.filter((n) => n && Number.isInteger(n.id) && n.id > 0)
                    : [];
                loadedRef.current = true;
                nodesRef.current = list;
                const aliveIds = new Set(list.map((n) => n.id));
                for (const id of viewedNodes.current) {
                    if (!aliveIds.has(id)) viewedNodes.current.delete(id);
                }
                setNodes(list);
                setNodesList(list);

                const nextMap = new Map();
                for (const node of list) {
                    const prev = statesRef.current.get(node.id);
                    const nextStatus = prev
                        ? (prev.status === "revoked" && node.status === "online" ? "online" : prev.status)
                        : (node.status || "offline");
                    nextMap.set(node.id, {
                        node,
                        status: nextStatus,
                        lastSeen: (prev && prev.lastSeen) || node.lastSeen || null,
                        snapshot: (prev && prev.snapshot) || adaptSnapshot(node, null),
                    });
                }
                commitStates(nextMap);
                setLoading(false);
                for (const node of list) pollNode(node.id);
            } catch {
                // Keep nodesLoading true and retry on the next pollAll until the first answer arrives.
            } finally {
                nodesInFlight.current = false;
                if (reloadQueued.current && alive.current) {
                    reloadQueued.current = false;
                    loadNodes();
                }
            }
        };

        const pollAll = () => {
            if (typeof document !== "undefined" && document.visibilityState === "hidden") return;
            if (!loadedRef.current) {
                loadNodes();
                return;
            }
            for (const node of nodesRef.current) pollNode(node.id);
        };

        actionsRef.current = { pollNode, loadNodes, pollAll };
    }

    const { pollNode, loadNodes, pollAll } = actionsRef.current;

    useEffect(() => {
        alive.current = true;
        pollNodeFn = pollNode;
        loadNodesFn = loadNodes;
        loadNodes();
        const onVisible = () => {
            if (document.visibilityState === "visible") loadNodes();
        };
        document.addEventListener("visibilitychange", onVisible);
        window.addEventListener("online", loadNodes);
        return () => {
            alive.current = false;
            if (pollNodeFn === pollNode) pollNodeFn = null;
            if (loadNodesFn === loadNodes) loadNodesFn = null;
            document.removeEventListener("visibilitychange", onVisible);
            window.removeEventListener("online", loadNodes);
        };
    }, [loadNodes, pollNode]);

    return { nodes, states, loading, pollNode, pollAll };
}
