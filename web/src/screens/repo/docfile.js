// Read-only file viewer sheet for paths clicked inside tasks, handoffs,
// briefs and summary reports when no matching conversation Files pane stands beneath them.
import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { LinkContext, resolveProjectPath } from "../../links.js";
import { PathRoot, render } from "../../md.js";
import { Icon } from "../../ui/icons.js";
import { Sheet } from "../../ui/sheet.js";
import { useToast } from "../../ui/toasts.js";
import { copyText } from "../chat/copy.js";
import { isMarkdown } from "../chat/kinds.js";
import { fileOf, treeOf, useAsk } from "./data.js";
import { FileLines } from "./lines.js";
import { baseName } from "./tabs.js";

const WINDOW = 200;
const MD_LINES = 4000;

const rootCache = new Map();
const rootInflight = new Map();

function fetchRepoRoot(cwd) {
    const clean = String(cwd || "").replace(/\/+$/, "");
    if (!clean) return Promise.resolve("");
    const hit = rootCache.get(clean);
    if (hit) return Promise.resolve(hit);
    const pending = rootInflight.get(clean);
    if (pending) return pending;
    const req = treeOf(clean, "")
        .then((data) => {
            const root = String((data && data.root) || "").replace(/\/+$/, "");
            if (root) {
                rootCache.set(clean, root);
                return root;
            }
            return clean;
        })
        .catch(() => clean)
        .finally(() => rootInflight.delete(clean));
    rootInflight.set(clean, req);
    return req;
}

function windowFor(line) {
    if (!line || line < 1) return 1;
    return Math.floor((line - 1) / WINDOW) * WINDOW + 1;
}

export function useDocPaths(baseDir) {
    const parentLinks = useContext(LinkContext);
    const parentRoot = useContext(PathRoot);
    const [target, setTarget] = useState(null);
    const cleanBase = String(baseDir || "").replace(/\/+$/, "");
    const [repoRoot, setRepoRoot] = useState(() => (cleanBase && rootCache.get(cleanBase)) || "");

    useEffect(() => {
        if (!cleanBase) {
            setRepoRoot("");
            return undefined;
        }
        const cached = rootCache.get(cleanBase);
        if (cached) {
            setRepoRoot(cached);
            return undefined;
        }
        let alive = true;
        fetchRepoRoot(cleanBase).then((found) => {
            if (alive) setRepoRoot(found);
        });
        return () => { alive = false; };
    }, [cleanBase]);

    const effectiveRoot = repoRoot || cleanBase;
    const reuseParent = Boolean(cleanBase && parentLinks && parentLinks.openPath && parentRoot && parentRoot.replace(/\/+$/, "") === cleanBase);

    const canOpenPath = useCallback((raw) => Boolean(cleanBase && resolveProjectPath(raw, cleanBase, effectiveRoot).inside), [cleanBase, effectiveRoot]);

    const openPath = useCallback((raw) => {
        if (!cleanBase) return;
        const resolved = resolveProjectPath(raw, cleanBase, effectiveRoot);
        if (!resolved.path || !resolved.inside) return;
        setTarget({
            cwd: cleanBase,
            root: repoRoot,
            raw,
            path: resolved.rel,
            abs: resolved.abs,
            line: resolved.line,
            endLine: resolved.endLine,
        });
    }, [cleanBase, repoRoot, effectiveRoot]);

    const links = useMemo(() => {
        if (!cleanBase) {
            return parentLinks
                ? { ...parentLinks, openPath: null, canOpenPath: () => false }
                : { openPath: null, canOpenPath: () => false };
        }
        if (reuseParent) return { ...parentLinks, canOpenPath };
        return { ...(parentLinks || {}), openPath, canOpenPath };
    }, [cleanBase, reuseParent, parentLinks, openPath, canOpenPath]);

    const sheet = !reuseParent && target && html`<${DocFileSheet} target=${target} onClose=${() => setTarget(null)} />`;
    return { links, sheet };
}

function DocFileSheet({ target, onClose }) {
    const toast = useToast();
    const [resolvedRoot, setResolvedRoot] = useState(() => target.root || rootCache.get(target.cwd) || "");

    useEffect(() => {
        if (target.root) {
            setResolvedRoot(target.root);
            return undefined;
        }
        const cached = rootCache.get(target.cwd);
        if (cached) {
            setResolvedRoot(cached);
            return undefined;
        }
        let alive = true;
        fetchRepoRoot(target.cwd).then((found) => {
            if (alive) setResolvedRoot(found);
        });
        return () => { alive = false; };
    }, [target.cwd, target.root]);

    const resolved = useMemo(
        () => (resolvedRoot ? resolveProjectPath(target.raw, target.cwd, resolvedRoot) : null),
        [target.raw, target.cwd, resolvedRoot],
    );
    const relPath = resolved && resolved.inside ? resolved.rel : target.path;
    const abs = (resolved && resolved.abs) || target.abs;
    const md = isMarkdown(relPath) && !target.line;
    const [first, setFirst] = useState(() => (md ? 1 : windowFor(target.line)));
    const ready = Boolean(resolvedRoot && (!resolved || resolved.inside));
    const [file] = useAsk(
        () => fileOf(target.cwd, relPath, "", first, md ? MD_LINES : WINDOW, false),
        [target.cwd, relPath, first, md],
        ready,
    );
    const bodyRef = useRef(null);
    const scrolledRef = useRef("");
    const data = file.kind === "ready" ? file.data : null;
    const highlight = target.line > 0 ? { start: target.line, end: target.endLine || target.line } : null;

    useLayoutEffect(() => {
        if (!target.line || !data || !data.lines || !bodyRef.current) return;
        const key = `${relPath}:${target.line}:${first}`;
        if (scrolledRef.current === key) return;
        const row = bodyRef.current.querySelector(`.cdln[data-line="${target.line}"]`);
        if (!row) return;
        scrolledRef.current = key;
        const box = bodyRef.current.getBoundingClientRect();
        const rr = row.getBoundingClientRect();
        bodyRef.current.scrollTop += rr.top - box.top - bodyRef.current.clientHeight / 3;
    }, [relPath, target.line, first, data]);

    const label = `${baseName(relPath)}${target.line > 0 ? `:${target.line}${target.endLine > target.line ? `-${target.endLine}` : ""}` : ""}`;
    return html`<${Sheet} open onClose=${onClose} label=${label} tall inner>
        <div class="sheethead">
            <div class="chatwho">
                <h2>${label}</h2>
                <div class="chatsub"><span class="fv-dir"><bdi>${abs || relPath}</bdi></span></div>
            </div>
            <span class="sheettools">
                <button type="button" class="mdcopy filecopy" title="Copy the path" aria-label="Copy the path"
                    onClick=${() => copyText(abs || relPath, toast, "Path copied", abs || relPath)}>${Icon.copy()}</button>
            </span>
        </div>
        <div class="fv-body docfile" ref=${bodyRef}>
            ${(!ready || file.kind === "loading") && html`<p class="hint fv-pad">Reading the file…</p>`}
            ${ready && file.kind === "failed" && html`<p class="hint crit fv-pad">${file.error}</p>`}
            ${data && data.binary && html`<p class="hint warn fv-pad">This file is binary — there is nothing to show here.</p>`}
            ${data && data.tooBig && html`<p class="hint warn fv-pad">This file is too large to show here.</p>`}
            ${data && data.lines && md && html`<div class="mmbody doc fv-pad">${render(data.lines.join("\n") || "the file is empty")}</div>`}
            ${data && data.lines && !md && html`
                ${data.first > 1 && html`<button class="cdopen fv-prev" type="button" onClick=${() => setFirst(Math.max(1, data.first - WINDOW))}>The ${WINDOW} before</button>`}
                <${FileLines} path=${relPath} first=${data.first} lines=${data.lines} spans=${data.spans}
                    cutLines=${data.cutLines} highlight=${highlight}
                    head=${`lines ${data.first}–${data.first + data.lines.length - 1} of ${data.total}`} />
                ${data.more && html`<button class="cdopen fv-next" type="button" onClick=${() => setFirst(data.first + data.lines.length)}>The next ${WINDOW} lines</button>`}
            `}
        </div>
    <//>`;
}