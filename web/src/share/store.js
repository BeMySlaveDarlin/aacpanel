// Shared IndexedDB inbox and pure helpers for items shared into the panel.
// Dependency-free so the service worker, /share page and main app share one path.

export const SHARE_DB = "aacpanel-share";
export const SHARE_STORE = "items";
export const SHARE_CHANNEL = "aacpanel-share";

export const SHARE_TTL_MS = 24 * 60 * 60 * 1000;
export const SHARE_TEXT_MAX = 64 * 1024;
export const SHARE_TITLE_MAX = 2048;
export const SHARE_URL_MAX = 8192;

const PICTURE_EXT = /\.(png|apng|jpe?g|jfif|gif|webp|avif|bmp|heic|heif|svg)$/i;
const BARE_HTTP_URL = /^https?:\/\/\S+$/i;

const encoder = typeof TextEncoder !== "undefined" ? new TextEncoder() : null;

export function clipUTF8(value, maxBytes) {
    const str = String(value || "");
    if (!maxBytes || maxBytes <= 0) return "";
    if (encoder) {
        if (encoder.encode(str).byteLength <= maxBytes) return str;
    } else if (str.length * 3 <= maxBytes) {
        return str;
    }
    let bytes = 0;
    let end = 0;
    for (const ch of str) {
        const cp = ch.codePointAt(0);
        const size = cp <= 0x7f ? 1 : cp <= 0x7ff ? 2 : cp <= 0xffff ? 3 : 4;
        if (bytes + size > maxBytes) break;
        bytes += size;
        end += ch.length;
    }
    return str.slice(0, end);
}

export function httpURL(raw) {
    const trimmed = String(raw || "").trim();
    if (!trimmed) return "";
    try {
        const u = new URL(trimmed);
        return u.protocol === "http:" || u.protocol === "https:" ? trimmed : "";
    } catch {
        return "";
    }
}

export function decodeHostPath(raw) {
    const trimmed = String(raw || "").trim();
    if (!trimmed) return "";
    let path = trimmed;
    if (/^[a-z][a-z0-9+.-]*:/i.test(trimmed)) {
        try {
            const u = new URL(trimmed);
            if (u.protocol !== "file:") return "";
            if (u.hostname && u.hostname.toLowerCase() !== "localhost") return "";
            path = decodeURIComponent(u.pathname);
        } catch {
            return "";
        }
    }
    if (!path.startsWith("/") || /[\0\r\n]/.test(path)) return "";
    return path;
}

function isBlobLike(value) {
    return Boolean(value && typeof value === "object" && typeof value.size === "number" && typeof value.arrayBuffer === "function");
}

export function normalizeShare(raw = {}) {
    const title = String(raw.title || "").trim();
    let text = String(raw.text || "").trim();
    let url = httpURL(raw.url);

    // Android share sheets commonly drop a shared link into text instead of url.
    if (!url && BARE_HTTP_URL.test(text)) {
        const promoted = httpURL(text);
        if (promoted) {
            url = promoted;
            text = "";
        }
    }
    if (url && text === url) text = "";

    const files = [];
    for (const f of Array.isArray(raw.files) ? raw.files : []) {
        const blob = isBlobLike(f) ? f : (f && isBlobLike(f.blob) ? f.blob : null);
        if (!blob) continue;
        const name = String((f && f.name) || "file");
        const type = String((f && f.type) || blob.type || "");
        const size = Number(f && f.size !== undefined ? f.size : blob.size) || 0;
        files.push({ name, type, size, blob });
    }

    const seen = new Set();
    const paths = [];
    for (const p of Array.isArray(raw.paths) ? raw.paths : []) {
        const decoded = decodeHostPath(p);
        if (!decoded || seen.has(decoded)) continue;
        seen.add(decoded);
        paths.push(decoded);
    }

    if (!text && !url && files.length === 0 && paths.length === 0) return null;
    return { title, text, url, files, paths };
}

function stringField(formData, name) {
    const value = formData.get(name);
    return typeof value === "string" ? value : "";
}

export function parseShareFormData(formData) {
    if (!formData) return null;
    return normalizeShare({
        title: stringField(formData, "title"),
        text: stringField(formData, "text"),
        url: stringField(formData, "url"),
        files: formData.getAll("files").filter(isBlobLike),
    });
}

export function parseShareHash(hash) {
    const raw = String(hash || "").replace(/^#/, "");
    if (!raw) return null;
    const params = new URLSearchParams(raw);
    return normalizeShare({
        title: clipUTF8(params.get("title") || "", SHARE_TITLE_MAX),
        text: clipUTF8(params.get("text") || "", SHARE_TEXT_MAX),
        url: clipUTF8(params.get("url") || "", SHARE_URL_MAX),
        paths: params.getAll("path"),
    });
}

export function formatEntryText(entry) {
    if (!entry) return "";
    const title = String(entry.title || "").trim();
    const text = String(entry.text || "").trim();
    const url = String(entry.url || "").trim();
    if (url && text && text.includes(url)) {
        const parts = [];
        if (title && title !== url && !text.includes(title)) parts.push(title);
        parts.push(text);
        return parts.join("\n");
    }
    const head = [];
    if (title && title !== url && !(text && text.includes(title))) head.push(title);
    if (url) head.push(url);
    return [head.join("\n"), text].filter(Boolean).join("\n\n");
}

function toFile(entry) {
    if (typeof File !== "undefined") {
        if (entry.blob instanceof File && entry.blob.name === entry.name) return entry.blob;
        return new File([entry.blob], entry.name, { type: entry.type || entry.blob.type || "" });
    }
    return Object.assign(entry.blob, { name: entry.name, type: entry.type || entry.blob.type || "", size: entry.size });
}

export function formatShareForComposer(bundle, { allowPaths = true } = {}) {
    const entries = (bundle && bundle.entries) || [];
    const paths = (bundle && bundle.paths) || [];
    const storedFiles = (bundle && bundle.files) || [];
    const textParts = entries.map(formatEntryText).filter(Boolean);
    let place = null;
    let rejectedPaths = [];
    if (paths.length > 0) {
        if (allowPaths) {
            place = { kind: "file", path: paths[0] };
            if (paths.length > 1) textParts.push(paths.slice(1).join("\n"));
        } else {
            rejectedPaths = [...paths];
        }
    }
    return {
        text: textParts.join("\n\n"),
        place,
        files: storedFiles.map(toFile),
        rejectedPaths,
    };
}

function pluralize(count, one, many) {
    return count === 1 ? one : `${count} ${many}`;
}

export function summarizeShare(bundle) {
    if (!bundle) return "";
    let links = 0;
    let texts = 0;
    for (const entry of bundle.entries || []) {
        if (entry.url) links += 1;
        if (entry.text) texts += 1;
    }
    let pictures = 0;
    let otherFiles = 0;
    for (const f of bundle.files || []) {
        const type = String(f.type || "");
        const name = String(f.name || "");
        if (type.startsWith("image/") || PICTURE_EXT.test(name)) pictures += 1;
        else otherFiles += 1;
    }
    const paths = (bundle.paths || []).length;
    const parts = [];
    if (links > 0) parts.push(pluralize(links, "link", "links"));
    if (texts > 0) parts.push(pluralize(texts, "text", "texts"));
    if (pictures > 0) parts.push(pluralize(pictures, "picture", "pictures"));
    if (otherFiles > 0) parts.push(pluralize(otherFiles, "file", "files"));
    if (paths > 0) parts.push(pluralize(paths, "path", "paths"));
    return parts.join(", ");
}

export function bookmarkletURL(origin) {
    const base = String(origin || "").replace(/\/+$/, "");
    const target = JSON.stringify(`${base}/share#`);
    const code = `(()=>{const p=new URLSearchParams({url:location.href,title:document.title||""});const s=String(window.getSelection?getSelection():"").slice(0,${SHARE_TEXT_MAX});if(s)p.set("text",s);window.open(${target}+p.toString(),"_blank","noopener");})()`;
    return `javascript:${encodeURIComponent(code)}`;
}

function notifyShare() {
    if (typeof BroadcastChannel === "undefined") return;
    try {
        const ch = new BroadcastChannel(SHARE_CHANNEL);
        ch.postMessage({ type: "share" });
        ch.close();
    } catch {
    }
}

export function openShareDB(idb = globalThis.indexedDB) {
    if (!idb) return Promise.reject(new Error("IndexedDB is unavailable"));
    return new Promise((resolve, reject) => {
        const req = idb.open(SHARE_DB, 1);
        req.onupgradeneeded = () => {
            const db = req.result;
            if (!db.objectStoreNames.contains(SHARE_STORE)) {
                db.createObjectStore(SHARE_STORE, { keyPath: "id", autoIncrement: true });
            }
        };
        req.onsuccess = () => resolve(req.result);
        req.onerror = () => reject(req.error || new Error("failed to open share store"));
    });
}

function awaitRequest(req) {
    return new Promise((resolve, reject) => {
        req.onsuccess = () => resolve(req.result);
        req.onerror = () => reject(req.error || new Error("share store request failed"));
    });
}

function awaitTx(tx) {
    return new Promise((resolve, reject) => {
        tx.oncomplete = () => resolve();
        tx.onerror = () => reject(tx.error || new Error("share store transaction failed"));
        tx.onabort = () => reject(tx.error || new Error("share store transaction aborted"));
    });
}

function isExpired(row, now) {
    return !row || typeof row.at !== "number" || row.at <= now - SHARE_TTL_MS;
}

export async function addShare(rawItem, { now = Date.now(), idb = globalThis.indexedDB } = {}) {
    const item = normalizeShare(rawItem);
    if (!item) return false;
    const db = await openShareDB(idb);
    try {
        const tx = db.transaction(SHARE_STORE, "readwrite");
        const store = tx.objectStore(SHARE_STORE);
        const rows = await awaitRequest(store.getAll());
        for (const row of rows) {
            if (isExpired(row, now)) store.delete(row.id);
        }
        store.add({ ...item, at: now });
        await awaitTx(tx);
    } finally {
        db.close();
    }
    notifyShare();
    return true;
}

export async function readShare({ now = Date.now(), idb = globalThis.indexedDB } = {}) {
    const db = await openShareDB(idb);
    let rows;
    try {
        const tx = db.transaction(SHARE_STORE, "readwrite");
        const store = tx.objectStore(SHARE_STORE);
        rows = await awaitRequest(store.getAll());
        for (const row of rows) {
            if (isExpired(row, now)) store.delete(row.id);
        }
        await awaitTx(tx);
    } finally {
        db.close();
    }
    const live = rows.filter((row) => !isExpired(row, now)).sort((a, b) => (a.id || 0) - (b.id || 0));
    if (live.length === 0) return null;

    const ids = [];
    const entries = [];
    const files = [];
    const paths = [];
    const seenPaths = new Set();
    let at = 0;

    for (const row of live) {
        ids.push(row.id);
        if (row.at > at) at = row.at;
        if (row.title || row.text || row.url) {
            entries.push({ title: row.title || "", text: row.text || "", url: row.url || "" });
        }
        for (const f of Array.isArray(row.files) ? row.files : []) {
            if (f && f.blob) files.push(f);
        }
        for (const p of Array.isArray(row.paths) ? row.paths : []) {
            if (p && !seenPaths.has(p)) {
                seenPaths.add(p);
                paths.push(p);
            }
        }
    }
    if (entries.length === 0 && files.length === 0 && paths.length === 0) return null;
    return { ids, at, entries, files, paths };
}

export async function removeShare(ids = null, { idb = globalThis.indexedDB } = {}) {
    const db = await openShareDB(idb);
    try {
        const tx = db.transaction(SHARE_STORE, "readwrite");
        const store = tx.objectStore(SHARE_STORE);
        if (ids == null) {
            store.clear();
        } else {
            for (const id of ids) store.delete(id);
        }
        await awaitTx(tx);
    } finally {
        db.close();
    }
    notifyShare();
}

export function watchShare(onChange) {
    let ch = null;
    if (typeof BroadcastChannel !== "undefined") {
        try {
            ch = new BroadcastChannel(SHARE_CHANNEL);
            ch.onmessage = () => onChange();
        } catch {
            ch = null;
        }
    }
    const onFocus = () => onChange();
    const onVisible = () => {
        if (typeof document !== "undefined" && document.visibilityState === "visible") onChange();
    };
    if (typeof window !== "undefined") window.addEventListener("focus", onFocus);
    if (typeof document !== "undefined") document.addEventListener("visibilitychange", onVisible);
    return () => {
        if (ch) ch.close();
        if (typeof window !== "undefined") window.removeEventListener("focus", onFocus);
        if (typeof document !== "undefined") document.removeEventListener("visibilitychange", onVisible);
    };
}
