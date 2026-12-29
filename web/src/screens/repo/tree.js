// Inline directory tree with cached listings, single-child folder compaction,
// active-file auto-reveal and arrow-key navigation.
import { useEffect, useMemo, useRef } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";

function Mid({ text }) {
    const raw = String(text || "");
    if (raw.length <= 16) return html`<span class="fv-mid-plain">${raw}</span>`;
    const cut = Math.max(1, raw.length - 11);
    return html`<span class="fv-mid" title=${raw}><span>${raw.slice(0, cut)}</span><i>${raw.slice(cut)}</i></span>`;
}

export function FileMarks({ file }) {
    return html`
        <span class=${`cdstatus ${file.status}`} title=${file.layer === "worktree" ? "not yet committed" : "committed"}>${file.status}</span>
        <span class="cdstat"><span class="plus">+${file.add}</span> <span class="minus">−${file.delete}</span></span>
    `;
}

const MAX_COMPACT = 8;

export function TreePane({ repo, dirs, loadDir, expanded, setExpanded, onPick }) {
    const treeRef = useRef(null);
    const counts = useMemo(() => new Map(((repo.data && repo.data.files) || []).map((f) => [f.path, f])), [repo.data]);

    // Load root once the panel opens. Closing never drops dirs, so reopening is free.
    useEffect(() => {
        if (repo.open) loadDir("");
    }, [repo.open, loadDir]);

    // Auto-expand and fetch every ancestor directory of the active file.
    useEffect(() => {
        if (!repo.open || !repo.file || !repo.file.includes("/")) return;
        const parts = repo.file.split("/").slice(0, -1);
        const ancestors = [];
        for (let i = 0; i < parts.length; i += 1) {
            const p = parts.slice(0, i + 1).join("/");
            ancestors.push(p);
            loadDir(p);
        }
        setExpanded((was) => {
            if (ancestors.every((p) => was.has(p))) return was;
            const next = new Set(was);
            for (const p of ancestors) next.add(p);
            return next;
        });
    }, [repo.open, repo.file, loadDir, setExpanded]);

    // Auto-expand single-child directory chains once the parent listing arrives.
    useEffect(() => {
        const add = [];
        for (const path of expanded) {
            if (path.split("/").length >= MAX_COMPACT) continue;
            const sub = dirs[path];
            if (!sub || sub.kind !== "ready" || !sub.data || sub.data.cut) continue;
            if (sub.data.path !== undefined && sub.data.path !== path) continue;
            const kids = sub.data.entries || [];
            if (kids.length !== 1 || !kids[0].dir) continue;
            const next = `${path}/${kids[0].name}`;
            if (!expanded.has(next)) {
                add.push(next);
                loadDir(next);
            }
        }
        if (!add.length) return;
        setExpanded((was) => {
            const next = new Set(was);
            for (const p of add) next.add(p);
            return next;
        });
    }, [expanded, dirs, loadDir, setExpanded]);
    useEffect(() => {
        if (!repo.open || !repo.file || !treeRef.current) return;
        const active = treeRef.current.querySelector(`.cdnode[data-path="${CSS.escape(repo.file)}"]`);
        if (active && typeof active.scrollIntoView === "function") {
            active.scrollIntoView({ block: "nearest" });
        }
    }, [repo.open, repo.file, dirs, expanded]);

    const toggle = (paths) => {
        const list = Array.isArray(paths) ? paths : [paths];
        const head = list[0];
        const closing = expanded.has(head);
        if (!closing) {
            for (const p of list) loadDir(p);
        }
        setExpanded((was) => {
            const next = new Set(was);
            for (const p of list) {
                if (closing) next.delete(p);
                else next.add(p);
            }
            return next;
        });
    };

    const onKeyDown = (e) => {
        const tree = treeRef.current;
        if (!tree) return;
        const nodes = [...tree.querySelectorAll(".cdnode")];
        if (!nodes.length) return;
        const current = e.target.closest?.(".cdnode");
        const idx = nodes.indexOf(current);
        if (idx < 0) return;

        if (e.key === "ArrowDown") {
            e.preventDefault();
            nodes[Math.min(nodes.length - 1, idx + 1)].focus();
        } else if (e.key === "ArrowUp") {
            e.preventDefault();
            nodes[Math.max(0, idx - 1)].focus();
        } else if (e.key === "Home") {
            e.preventDefault();
            nodes[0].focus();
        } else if (e.key === "End") {
            e.preventDefault();
            nodes[nodes.length - 1].focus();
        } else if (e.key === "ArrowRight") {
            const isDir = current.getAttribute("aria-expanded") !== null;
            if (!isDir) return;
            e.preventDefault();
            if (current.getAttribute("aria-expanded") === "false") {
                current.click();
            } else if (idx + 1 < nodes.length) {
                nodes[idx + 1].focus();
            }
        } else if (e.key === "ArrowLeft") {
            e.preventDefault();
            if (current.getAttribute("aria-expanded") === "true") {
                current.click();
                return;
            }
            const path = current.dataset.path || "";
            const parentPath = path.split("/").slice(0, -1).join("/");
            const parent = nodes.find((n) => {
                const dp = n.dataset.path || "";
                return dp === parentPath || (parentPath && parentPath.startsWith(`${dp}/`) && n.dataset.dir === "1" && (n.dataset.chain || "").split("\0").includes(parentPath));
            });
            if (parent) parent.focus();
        }
    };

    const renderDir = (dirPath, depth) => {
        const state = dirs[dirPath];
        if (!state || state.kind === "loading") {
            return html`<p class="hint fv-hint" style=${depth ? `padding-left:${12 + Math.min(depth, 8) * 14}px` : undefined}>Reading the directory…</p>`;
        }
        if (state.kind === "failed") {
            return html`<p class="hint crit fv-hint">${state.error}</p>`;
        }
        const entries = (state.data && state.data.entries) || [];
        return html`
            ${entries.map((entry) => {
                const base = dirPath ? `${dirPath}/${entry.name}` : entry.name;
                if (!entry.dir) {
                    const changed = !repo.plain && counts.get(base);
                    return html`
                        <div key=${base} role="none">
                            <button class=${`cdnode${repo.file === base ? " on" : ""}`} type="button"
                                    role="treeitem" data-path=${base}
                                    aria-selected=${repo.file === base ? "true" : "false"}
                                    aria-current=${repo.file === base ? "true" : undefined}
                                    style=${depth ? `padding-left:${12 + Math.min(depth, 8) * 14}px` : undefined}
                                    onClick=${() => onPick(base)}>
                                <span class="cdcaret"></span>
                                <span class="cdnodeicon">${Icon.file()}</span>
                                <span class="cdnm"><${Mid} text=${entry.name} /></span>
                                ${changed && html`<${FileMarks} file=${changed} />`}
                            </button>
                        </div>
                    `;
                }

                // Compact single-child directory chains once expanded so deep
                // java-style or src/a/b/c paths occupy a single row.
                const chain = [base];
                const labelParts = [entry.name];
                let cur = base;
                let unfolded = expanded.has(cur);
                while (unfolded && chain.length < MAX_COMPACT) {
                    const sub = dirs[cur];
                    if (!sub || sub.kind !== "ready" || !sub.data || sub.data.cut) break;
                    if (sub.data.path !== undefined && sub.data.path !== cur) break;
                    const kids = sub.data.entries || [];
                    if (kids.length !== 1 || !kids[0].dir) break;
                    const only = kids[0];
                    cur = `${cur}/${only.name}`;
                    chain.push(cur);
                    labelParts.push(only.name);
                }
                const inside = !repo.plain
                    ? [...counts.keys()].filter((p) => p.startsWith(`${cur}/`)).length : 0;
                const label = labelParts.join("/");
                return html`
                    <div key=${base} role="none">
                        <button class=${`cdnode${repo.file === cur ? " on" : ""}`} type="button"
                                role="treeitem" data-path=${cur} data-dir="1" data-chain=${chain.join("\0")}
                                aria-expanded=${unfolded ? "true" : "false"}
                                style=${depth ? `padding-left:${12 + Math.min(depth, 8) * 14}px` : undefined}
                                onClick=${() => toggle(chain)}>
                            <span class="cdcaret">${unfolded ? "▾" : "▸"}</span>
                            <span class="cdnodeicon">${Icon.files()}</span>
                            <span class="cdnm cddirectory"><${Mid} text=${label} /></span>
                            ${inside > 0 && html`<span class="cdinside" aria-label="changed files inside">${inside}</span>`}
                        </button>
                        ${unfolded && html`<div role="group">${renderDir(cur, depth + 1)}</div>`}
                    </div>
                `;
            })}
            ${state.data && state.data.cut && html`<p class="cdcut">Showing <b>${entries.length}</b> of <b>${state.data.total}</b> names.</p>`}
        `;
    };

    return html`
        <div class="cdtree" role="tree" aria-label="Project files" ref=${treeRef} onKeyDown=${onKeyDown}>
            ${renderDir("", 0)}
        </div>
    `;
}
