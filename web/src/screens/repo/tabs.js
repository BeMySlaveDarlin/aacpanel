// Tab persistence, panel pin preference, file kind classification and chat-file URLs.
import { useEffect, useState } from "preact/hooks";

import { idParam } from "../chat/api.js";
import { isMarkdown, isPage, isSheet } from "../chat/kinds.js";
import { nodeURL } from "../../nodes.js";

const TABS_KEY = "aacpanel.repo.tabs";
const PIN_KEY = "aacpanel.desktop.files.pinned";
const TABS_TTL = 7 * 24 * 60 * 60 * 1000;
const MAX_CONVS = 20;
export const MAX_TABS = 8;
export const BIG_LOG = 2 * 1024 * 1024;

const SVG_RE = /\.svg$/i;
const IMAGE_RE = /\.(png|jpe?g|gif|webp|avif|bmp|ico|apng|jfif|tiff?|heic|heif)$/i;
const VIDEO_RE = /\.(mp4|m4v|webm|ogv|mov|mkv)$/i;
const AUDIO_RE = /\.(mp3|m4a|wav|oga|ogg|opus|flac|aac)$/i;
const PDF_RE = /\.pdf$/i;
const LOG_RE = /\.(log|out|err)(\.\d+)?$/i;

export function isLogPath(path) {
    return LOG_RE.test(String(path || ""));
}

export function fileKind(path, size = 0) {
    const name = String(path || "");
    if (isMarkdown(name)) return "md";
    if (SVG_RE.test(name)) return "svg";
    if (isPage(name)) return "html";
    if (isSheet(name)) return "csv";
    if (IMAGE_RE.test(name)) return "image";
    if (VIDEO_RE.test(name)) return "video";
    if (AUDIO_RE.test(name)) return "audio";
    if (PDF_RE.test(name)) return "pdf";
    if (LOG_RE.test(name) && size > BIG_LOG) return "log";
    return "code";
}

export function defaultMode(kind) {
    if (kind === "md" || kind === "svg" || kind === "html" || kind === "csv") return "preview";
    if (kind === "image" || kind === "video" || kind === "audio" || kind === "pdf") return "preview";
    if (kind === "log") return "end";
    return "file";
}

export function modesFor(kind, branch) {
    if (kind === "md" || kind === "svg" || kind === "html") {
        return [
            { id: "preview", label: "Preview" },
            { id: "file", label: "Source" },
            ...(branch ? [{ id: "diff", label: "Changes" }] : []),
        ];
    }
    if (kind === "csv") {
        return [
            { id: "preview", label: "Table" },
            { id: "file", label: "Source" },
            ...(branch ? [{ id: "diff", label: "Changes" }] : []),
        ];
    }
    if (kind === "image" || kind === "video" || kind === "audio" || kind === "pdf") return [];
    if (kind === "log") {
        return [
            { id: "end", label: "End" },
            { id: "start", label: "Start" },
        ];
    }
    return [
        { id: "file", label: "File" },
        ...(branch ? [{ id: "diff", label: "Changes" }, { id: "blame", label: "Who wrote" }] : []),
    ];
}

export function hasBlameMenu(kind, branch) {
    return Boolean(branch) && (kind === "md" || kind === "svg" || kind === "html" || kind === "csv");
}

export function baseName(path) {
    return String(path || "").split("/").filter(Boolean).pop() || "/";
}

export function dirOfPath(path) {
    return String(path || "").split("/").slice(0, -1).join("/");
}

export function absPath(root, rel) {
    const cleanRel = String(rel || "").replace(/^\/+/, "");
    const cleanRoot = String(root || "").replace(/\/+$/, "");
    if (!cleanRoot) return cleanRel;
    if (!cleanRel) return cleanRoot;
    return `${cleanRoot}/${cleanRel}`;
}

export function chatBase(session, id) {
    return `session=${encodeURIComponent(session || "")}${idParam(id)}`;
}

export function chatFileURL(base, abs) {
    return nodeURL(`/api/chat/file?${base}&path=${encodeURIComponent(abs)}`);
}

export function saveFileURL(base, abs) {
    return nodeURL(`/api/chat/file/download?${base}&path=${encodeURIComponent(abs)}`);
}

export function openFileURL(base, abs) {
    return `${saveFileURL(base, abs)}&inline=1`;
}

export function convKey(id, name, cwd) {
    return id ? `${id}|${cwd || ""}` : `${name || ""}|${cwd || ""}`;
}

function readAll() {
    try {
        const raw = JSON.parse(localStorage.getItem(TABS_KEY) || "{}");
        return raw && typeof raw === "object" ? raw : {};
    } catch {
        return {};
    }
}

function pruneAll(all) {
    const edge = Date.now() - TABS_TTL;
    const entries = Object.entries(all)
        .filter(([, v]) => v && Array.isArray(v.tabs) && (v.at || 0) > edge)
        .sort((a, b) => (b[1].at || 0) - (a[1].at || 0));
    return Object.fromEntries(entries.slice(0, MAX_CONVS));
}

export function loadConvTabs(key) {
    if (!key) return { tabs: [], last: "" };
    const all = pruneAll(readAll());
    const found = all[key];
    if (!found || !Array.isArray(found.tabs)) return { tabs: [], last: "" };
    const tabs = found.tabs
        .filter((t) => t && typeof t.path === "string" && t.path)
        .slice(0, MAX_TABS)
        .map((t) => ({
            path: t.path,
            mode: typeof t.mode === "string" ? t.mode : "",
            first: Number(t.first) > 0 ? Math.floor(Number(t.first)) : 1,
            tail: Boolean(t.tail),
            scroll: Number(t.scroll) > 0 ? Number(t.scroll) : 0,
            seen: Number(t.seen) || 0,
        }));
    const last = typeof found.last === "string" && tabs.some((t) => t.path === found.last)
        ? found.last : (tabs[0] ? tabs[0].path : "");
    return { tabs, last };
}

export function saveConvTabs(key, tabs, last) {
    if (!key) return;
    try {
        const all = pruneAll(readAll());
        if (tabs.length) {
            all[key] = { tabs: tabs.slice(0, MAX_TABS), last: last || tabs[0].path, at: Date.now() };
        } else {
            delete all[key];
        }
        localStorage.setItem(TABS_KEY, JSON.stringify(all));
    } catch {
    }
}

export function touchTab(tabs, path, patch = null) {
    const maxSeen = tabs.reduce((m, t) => Math.max(m, t.seen || 0), 0);
    const seen = Math.max(Date.now(), maxSeen + 1);
    const existing = tabs.findIndex((t) => t.path === path);
    if (existing >= 0) {
        return tabs.map((t, i) => (i === existing ? { ...t, ...(patch || {}), seen } : t));
    }
    const next = [...tabs];
    if (next.length >= MAX_TABS) {
        let drop = 0;
        for (let i = 1; i < next.length; i += 1) {
            if ((next[i].seen || 0) < (next[drop].seen || 0)) drop = i;
        }
        next.splice(drop, 1);
    }
    next.push({
        path,
        mode: "",
        first: 1,
        tail: false,
        scroll: 0,
        ...(patch || {}),
        seen,
    });
    return next;
}

export function patchTab(tabs, path, patch) {
    if (!path) return tabs;
    let changed = false;
    const next = tabs.map((t) => {
        if (t.path !== path) return t;
        for (const [k, v] of Object.entries(patch)) {
            if (t[k] !== v) {
                changed = true;
                break;
            }
        }
        return changed ? { ...t, ...patch } : t;
    });
    return changed ? next : tabs;
}

export function usePinned() {
    const [pinned, setPinned] = useState(() => {
        try {
            return localStorage.getItem(PIN_KEY) === "1";
        } catch {
            return false;
        }
    });
    useEffect(() => {
        try {
            if (pinned) localStorage.setItem(PIN_KEY, "1");
            else localStorage.removeItem(PIN_KEY);
        } catch {
        }
    }, [pinned]);
    return [pinned, setPinned];
}
