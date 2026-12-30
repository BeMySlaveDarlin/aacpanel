// Session and task links shared across the conversation feed, call sheets and
// panel views. Live sessions come from the snapshot; closed names come from
// /api/sessions/names?days=7 (plus sessions that disappeared from the snapshot
// while this tab stayed open). Bare prose words stay plain text; only exact
// backtick tokens, explicit fields and project task references linkify.

import { createContext } from "preact";
import { useContext, useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "./html.js";
import { shownName } from "./agent.js";
import { nodeIdOf, prefixKey, stripKey } from "./nodes.js";
import { useSteady } from "./ui/pure.js";
import { MenuItem, MenuList, useHoldMenu } from "./ui/menu.js";
import { useToast } from "./ui/toasts.js";
import { copyText } from "./screens/chat/copy.js";
import { PathRoot, parsePathRef } from "./md.js";

export const LinkContext = createContext(null);

const SESSION_TOKEN = /^(?:[1-9]\d*~)?[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const NAMES_TTL_MS = 60 * 1000;
const NAMES_DAYS = 7;

const closedCache = new Map();
const closedInflight = new Map();
const taskCache = new Map();
const taskInflight = new Map();
const recentlyClosed = new Map();
let lastLiveByNode = new Map();
let lastRecordedSnapshot = null;

export function looksLikeSession(text) {
    return SESSION_TOKEN.test(String(text || ""));
}

function closedKey(nodeId) {
    return Number(nodeId) || 0;
}

function closedURL(nodeId) {
    return nodeId
        ? `/api/n/${nodeId}/sessions/names?days=${NAMES_DAYS}`
        : `/api/sessions/names?days=${NAMES_DAYS}`;
}

function recordSnapshotTransitions(snapshot) {
    if (!snapshot || !Array.isArray(snapshot.sessions) || snapshot === lastRecordedSnapshot) return;
    lastRecordedSnapshot = snapshot;
    const sessions = snapshot.sessions;
    const nowLive = new Map();
    for (const s of sessions) {
        if (!s || !s.session || !s.sessionId) continue;
        const nid = nodeIdOf(s.session);
        const list = nowLive.get(nid) || new Map();
        const alias = shownName(s);
        list.set(s.sessionId, {
            id: s.sessionId,
            name: s.session,
            alias: alias && alias !== s.session ? alias : "",
            profile: s.profile || "",
        });
        nowLive.set(nid, list);
    }
    for (const [nid, prev] of lastLiveByNode.entries()) {
        const cur = nowLive.get(nid);
        for (const [sid, info] of prev.entries()) {
            if (cur && cur.has(sid)) continue;
            let bucket = recentlyClosed.get(nid);
            if (!bucket) {
                bucket = new Map();
                recentlyClosed.set(nid, bucket);
            }
            bucket.set(info.name, { ...info, live: false, at: Date.now() });
            if (info.alias) bucket.set(info.alias, { ...info, live: false, at: Date.now() });
        }
    }
    lastLiveByNode = nowLive;
}

function normalizeClosed(nodeId, rows) {
    const out = [];
    for (const row of Array.isArray(rows) ? rows : []) {
        if (!row || !row.name || !row.id) continue;
        const name = nodeId ? prefixKey(nodeId, stripKey(row.name)) : row.name;
        const alias = row.alias ? (nodeId ? prefixKey(nodeId, stripKey(row.alias)) : row.alias) : "";
        const profile = row.profile ? (nodeId ? prefixKey(nodeId, stripKey(row.profile)) : row.profile) : "";
        out.push({ name, id: row.id, alias, profile, live: false, lastAt: row.lastAt || "" });
    }
    return out;
}

function fetchClosedNames(nodeId) {
    const key = closedKey(nodeId);
    const hit = closedCache.get(key);
    if (hit && Date.now() < hit.expires) return Promise.resolve(hit.rows);
    const running = closedInflight.get(key);
    if (running) return running;
    const req = fetch(closedURL(key), { credentials: "same-origin" })
        .then(async (r) => {
            if (!r.ok) return [];
            const data = await r.json();
            const rows = normalizeClosed(key, data && data.names);
            closedCache.set(key, { rows, expires: Date.now() + NAMES_TTL_MS });
            return rows;
        })
        .catch(() => [])
        .finally(() => closedInflight.delete(key));
    closedInflight.set(key, req);
    return req;
}

function useClosedNames(nodeId, enabled) {
    const key = closedKey(nodeId);
    const [state, setState] = useState(() => {
        const hit = closedCache.get(key);
        return { key, rows: hit && Date.now() < hit.expires ? hit.rows : [] };
    });
    useEffect(() => {
        if (!enabled) return undefined;
        let alive = true;
        fetchClosedNames(key).then((rows) => {
            if (alive) setState({ key, rows });
        });
        return () => { alive = false; };
    }, [key, enabled]);
    return state.key === key ? state.rows : [];
}

function fetchTaskNumbers(projectId) {
    const pid = Number(projectId) || 0;
    if (!pid) return Promise.resolve([]);
    const hit = taskCache.get(pid);
    if (hit && Date.now() < hit.expires) return Promise.resolve(hit.rows);
    const running = taskInflight.get(pid);
    if (running) return running;
    const req = fetch(`/api/tasks/numbers?project=${encodeURIComponent(pid)}`, { credentials: "same-origin" })
        .then(async (r) => {
            if (!r.ok) return [];
            const data = await r.json();
            const rows = Array.isArray(data && data.tasks) ? data.tasks : [];
            taskCache.set(pid, { rows, expires: Date.now() + NAMES_TTL_MS });
            return rows;
        })
        .catch(() => [])
        .finally(() => taskInflight.delete(pid));
    taskInflight.set(pid, req);
    return req;
}

function useTaskNumbers(projectId, enabled) {
    const pid = Number(projectId) || 0;
    const [state, setState] = useState(() => {
        const hit = pid ? taskCache.get(pid) : null;
        return { pid, rows: hit && Date.now() < hit.expires ? hit.rows : [] };
    });
    useEffect(() => {
        if (!enabled || !pid) return undefined;
        let alive = true;
        fetchTaskNumbers(pid).then((rows) => {
            if (alive) setState({ pid, rows });
        });
        return () => { alive = false; };
    }, [pid, enabled]);
    return pid && state.pid === pid ? state.rows : [];
}

function buildLinkIndex({ snapshot, closedRows, taskRows, selfName, selfLive, selfId, remoteNodeId, projectId }) {
    const sessions = new Map();
    const byId = new Map();
    const selfKeys = new Set();
    const addSelf = (v) => {
        if (!v) return;
        selfKeys.add(v);
        const stripped = stripKey(v);
        if (stripped) selfKeys.add(stripped);
    };
    addSelf(selfName);
    if (selfLive) {
        addSelf(selfLive.session);
        addSelf(shownName(selfLive, selfName));
    }

    const put = (key, target) => {
        if (!key || !target || !target.name) return;
        if (selfId && target.id && target.id === selfId) return;
        if (selfKeys.has(key) || (remoteNodeId && key === stripKey(selfName))) return;
        const prev = sessions.get(key);
        if (prev && prev.live && !target.live) return;
        sessions.set(key, target);
    };

    const nid = closedKey(remoteNodeId);
    const localClosed = [...(closedRows || [])];
    const recent = recentlyClosed.get(nid);
    if (recent) {
        for (const info of recent.values()) localClosed.push(info);
    }
    for (const row of localClosed) {
        const target = {
            name: row.name,
            id: row.id,
            live: false,
            profile: row.profile || "",
        };
        if (target.id && !byId.has(target.id)) byId.set(target.id, target);
        put(row.name, target);
        if (row.alias) put(row.alias, target);
        if (nid) {
            put(stripKey(row.name), target);
            if (row.alias) put(stripKey(row.alias), target);
        }
    }

    for (const s of (snapshot && snapshot.sessions) || []) {
        if (!s || !s.session) continue;
        const sNode = nodeIdOf(s.session);
        const target = {
            name: s.session,
            id: s.sessionId || null,
            live: true,
            profile: s.profile || "",
        };
        if (target.id) byId.set(target.id, target);
        put(s.session, target);
        const shown = shownName(s);
        if (sNode === nid) {
            if (shown && shown !== s.session) {
                put(nid ? prefixKey(nid, stripKey(shown)) : shown, target);
            }
            if (nid) {
                put(stripKey(s.session), target);
                if (shown) put(stripKey(shown), target);
            }
        } else if (sNode && shown && shown !== s.session) {
            put(prefixKey(sNode, stripKey(shown)), target);
        }
    }

    const tasks = new Map();
    const pid = Number(projectId) || 0;
    if (pid) {
        for (const row of taskRows || []) {
            if (!row || !row.number) continue;
            tasks.set(Number(row.number), {
                projectId: pid,
                number: Number(row.number),
                title: row.title || "",
                status: row.status || "",
            });
        }
    }
    return { sessions, byId, tasks };
}

function linkSignature(index, canOpen, canTask, canPath) {
    const sessParts = [];
    for (const [k, t] of index.sessions.entries()) {
        sessParts.push(`${k}\x01${t.live ? 1 : 0}\x01${t.id || ""}\x01${t.name}\x01${t.profile || ""}`);
    }
    sessParts.sort();
    const idParts = [];
    for (const [id, t] of index.byId.entries()) {
        idParts.push(`${id}\x01${t.live ? 1 : 0}\x01${t.name}\x01${t.profile || ""}`);
    }
    idParts.sort();
    const taskParts = [];
    for (const [n, t] of index.tasks.entries()) {
        taskParts.push(`${t.projectId}\x02${n}:${t.status === "done" || t.status === "cancelled" ? 1 : 0}:${t.title}`);
    }
    taskParts.sort();
    return `${canOpen ? 1 : 0}|${canTask ? 1 : 0}|${canPath ? 1 : 0}|${sessParts.join("\x03")}|${idParts.join("\x03")}|${taskParts.join("\x03")}`;
}

export function resolveProjectPath(raw, baseDir, root = baseDir) {
    const parsed = parsePathRef(raw);
    const cleanBase = String(baseDir || "").replace(/\/+$/, "");
    const cleanRoot = String(root || baseDir || "").replace(/\/+$/, "");
    const rawPath = parsed.path;
    const base = { path: rawPath, line: parsed.line, endLine: parsed.endLine, inside: false, rel: "", abs: rawPath };
    if (!rawPath || !cleanRoot || rawPath.startsWith("~/")) return base;
    let joined = rawPath;
    if (!rawPath.startsWith("/")) {
        if (!cleanBase) return base;
        joined = `${cleanBase}/${rawPath}`;
    }
    const segs = [];
    for (const part of joined.split("/")) {
        if (!part || part === ".") continue;
        if (part === "..") {
            if (!segs.length) return base;
            segs.pop();
            continue;
        }
        segs.push(part);
    }
    const abs = "/" + segs.join("/");
    if (abs.startsWith(`${cleanRoot}/`)) {
        return { ...base, inside: true, rel: abs.slice(cleanRoot.length + 1), abs };
    }
    return { ...base, abs };
}

export function useSessionLinks({
    snapshot,
    selfName = "",
    selfLive = null,
    selfId = "",
    remoteNodeId = 0,
    projectId = 0,
    onOpenChat = null,
    onOpenTask = null,
    onOpenPath = null,
}) {
    const canOpen = Boolean(onOpenChat);
    const canTask = Boolean(onOpenTask && projectId && !remoteNodeId);
    const canPath = Boolean(onOpenPath);

    const closedRows = useClosedNames(remoteNodeId, canOpen);
    const taskRows = useTaskNumbers(projectId, canTask);

    const steadyOpen = useSteady(onOpenChat || (() => {}));
    const steadyTask = useSteady(onOpenTask || (() => {}));
    const steadyPath = useSteady(onOpenPath || (() => {}));

    const { index, sig } = useMemo(() => {
        if (snapshot) recordSnapshotTransitions(snapshot);
        const built = buildLinkIndex({
            snapshot,
            closedRows,
            taskRows,
            selfName,
            selfLive,
            selfId,
            remoteNodeId,
            projectId,
        });
        return { index: built, sig: linkSignature(built, canOpen, canTask, canPath) };
    }, [snapshot, closedRows, taskRows, selfName, selfLive, selfId, remoteNodeId, projectId, canOpen, canTask, canPath]);
    const indexRef = useRef(index);
    indexRef.current = index;

    // Memoizing strictly on the name/id/task signature prevents volatile
    // snapshot fields (pct, status, timestamps) from re-rendering the feed.
    return useMemo(() => {
        const current = indexRef.current;
        return {
            session: (name) => (canOpen && name ? current.sessions.get(name) || null : null),
            byId: (id) => (canOpen && id && (!selfId || id !== selfId) ? current.byId.get(id) || null : null),
            task: (number) => (canTask ? current.tasks.get(Number(number)) || null : null),
            openSession: canOpen ? steadyOpen : null,
            openTask: canTask ? steadyTask : null,
            openPath: canPath ? steadyPath : null,
        };
    }, [sig]);
}

export function PathRef({ path, label = "" }) {
    const links = useContext(LinkContext);
    const root = useContext(PathRoot);
    const shown = label || path;
    const openable = Boolean(links && links.openPath && (!links.canOpenPath || links.canOpenPath(path)));
    if (!openable) return html`<code class="copyable">${shown}</code>`;
    const title = root && !path.startsWith("/") ? `${root.replace(/\/+$/, "")}/${path}` : path;
    return html`<code class="path" data-path=${path} title=${title}
        onClick=${(event) => {
            if (selectionInside(event.currentTarget)) return;
            event.preventDefault();
            event.stopPropagation();
            links.openPath(path);
        }}>${shown}</code>`;
}

function selectionInside(el) {
    const sel = typeof document !== "undefined" ? document.getSelection() : null;
    return Boolean(sel && !sel.isCollapsed && el && el.contains(sel.anchorNode));
}

function SessionRefMenu({ name, onOpen }) {
    const toast = useToast();
    return html`<${MenuList} groups=${[[
        html`<${MenuItem} key="open" label="Open" onPick=${onOpen} />`,
        html`<${MenuItem} key="copy" label="Copy name" onPick=${() => copyText(name, toast, "Name copied", name)} />`,
    ]]} />`;
}

function hrefForSession(target) {
    return `#session-${encodeURIComponent(target.name || target.id || "")}`;
}

export function CodeRef({ text }) {
    const links = useContext(LinkContext);
    const ref = useRef(null);
    const target = links && links.openSession ? links.session(text) : null;
    const open = target ? () => links.openSession(target) : null;
    const menu = useHoldMenu(
        ref,
        target ? SessionRefMenu : null,
        target ? { name: text, onOpen: open } : null,
        target ? `session ${text}` : "",
    );
    if (!target) return html`<code class="copyable">${text}</code>`;
    const label = target.live ? `Open session ${text}` : `Open closed session ${text}`;
    return html`<code class=${`sescode${target.live ? "" : " closed"}`}><a
        class="sesref"
        href=${hrefForSession(target)}
        ref=${ref}
        ...${menu}
        title=${target.live ? text : `${text} (closed)`}
        aria-label=${label}
        onClick=${(event) => {
            if (selectionInside(event.currentTarget)) return;
            event.preventDefault();
            event.stopPropagation();
            open();
        }}
    >${text}</a></code>`;
}

export function SessionRef({ name = "", id = "", live = null, label = "", className = "", onAfterOpen = null }) {
    const links = useContext(LinkContext);
    const ref = useRef(null);
    const shown = label || name;
    let target = null;
    if (links && links.openSession) {
        target = (id && links.byId(id)) || (name && links.session(name)) || null;
        if (!target && id) {
            target = { name: name || label || id.slice(0, 8), id, live: Boolean(live), profile: "" };
        }
    }
    const open = target ? () => {
        links.openSession(target);
        if (onAfterOpen) onAfterOpen();
    } : null;
    const menu = useHoldMenu(
        ref,
        target ? SessionRefMenu : null,
        target ? { name: shown || target.name, onOpen: open } : null,
        target ? `session ${shown || target.name}` : "",
    );
    if (!target) return shown;
    const cls = `sesref sesplain${target.live ? "" : " closed"}${className ? ` ${className}` : ""}`;
    return html`<a
        class=${cls}
        href=${hrefForSession(target)}
        ref=${ref}
        ...${menu}
        title=${target.live ? shown : `${shown} (closed)`}
        aria-label=${target.live ? `Open session ${shown}` : `Open closed session ${shown}`}
        onClick=${(event) => {
            if (selectionInside(event.currentTarget)) return;
            event.preventDefault();
            event.stopPropagation();
            open();
        }}
    >${shown}</a>`;
}

export function TaskRef({ number }) {
    const links = useContext(LinkContext);
    const task = links && links.openTask ? links.task(number) : null;
    if (!task) return `#${number}`;
    const closed = task.status === "done" || task.status === "cancelled";
    const tip = task.title
        ? `#${task.number}: ${task.title}${closed ? ` (${task.status})` : ""}`
        : `#${task.number}`;
    return html`<a
        class=${`taskref${closed ? " closed" : ""}`}
        href=${`#task-${task.number}`}
        title=${tip}
        aria-label=${closed ? `Open closed task #${task.number}` : `Open task #${task.number}`}
        onClick=${(event) => {
            if (selectionInside(event.currentTarget)) return;
            event.preventDefault();
            event.stopPropagation();
            links.openTask(task);
        }}
    >#${number}</a>`;
}

const FROM_MAX = 20;

function sameTalk(a, b) {
    if (!a || !b) return false;
    if (Boolean(a.archived) !== Boolean(b.archived)) return false;
    if (a.archived) return a.id && b.id ? a.id === b.id : a.name === b.name;
    return (a.id && b.id && a.id === b.id) || a.name === b.name;
}

function trimFrom(talk) {
    if (!talk) return null;
    const chain = [];
    let cur = talk;
    while (cur && chain.length < FROM_MAX) {
        const { from, ...rest } = cur;
        chain.push(rest);
        cur = from;
    }
    let out = null;
    for (let i = chain.length - 1; i >= 0; i -= 1) {
        out = out ? { ...chain[i], from: out } : { ...chain[i] };
    }
    return out;
}

export function linkChat(cur, next) {
    if (!cur) return next;
    if (sameTalk(cur, next)) return cur;
    for (let node = cur.from; node; node = node.from) {
        if (sameTalk(node, next)) {
            const prior = trimFrom(node.from);
            return prior ? { ...next, from: prior } : { ...next };
        }
    }
    const from = trimFrom(cur);
    return from ? { ...next, from } : { ...next };
}
