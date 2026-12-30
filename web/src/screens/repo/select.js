// Selection reader and action bar for code, diffs, blame, tables and rendered markdown.
import { useLayoutEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";

const MARGIN = 8;
const GAP = 8;

function cleanLineText(lnEl) {
    const src = lnEl.querySelector(".cdsrc");
    if (!src) return "";
    const clone = src.cloneNode(true);
    for (const badge of clone.querySelectorAll(".cdtrunc")) badge.remove();
    return clone.textContent.replace(/\s+$/, "");
}

function refLabel(sel) {
    if (!sel) return "";
    if (sel.word) return `“${sel.word.length > 22 ? sel.word.slice(0, 21) + "…" : sel.word}”`;
    if (sel.deleted) return "deleted";
    if (sel.line > 0) return sel.endLine > sel.line ? `${sel.line}–${sel.endLine}` : String(sel.line);
    return "this";
}

function nodeIn(range, el) {
    try {
        return range.intersectsNode(el);
    } catch {
        return false;
    }
}

function closestEl(node) {
    if (!node) return null;
    return node.nodeType === 1 ? node : node.parentElement;
}

function rangeRect(range) {
    const rect = range.getBoundingClientRect();
    if (rect && (rect.width > 0 || rect.height > 0)) return rect;
    const list = range.getClientRects();
    return list && list.length ? list[0] : null;
}

function detectWord(singleLine, rawSel, fullText) {
    if (!singleLine) return "";
    const trimmed = String(rawSel || "").trim();
    if (!trimmed || trimmed.includes("\n") || trimmed.length > 80) return "";
    if (trimmed === String(fullText || "").trim()) return "";
    return trimmed;
}

export function readFileSelection(container, { path, abs, lines = null, first = 1, mode = "file" }) {
    if (!container || typeof document === "undefined") return null;
    const domSel = document.getSelection();
    if (!domSel || domSel.isCollapsed || !domSel.rangeCount) return null;
    const aEl = closestEl(domSel.anchorNode);
    const fEl = closestEl(domSel.focusNode);
    if (!aEl || !fEl || !container.contains(aEl) || !container.contains(fEl)) return null;
    const range = domSel.getRangeAt(0);
    const rawText = domSel.toString();
    if (!rawText.trim()) return null;
    const box = rangeRect(range);
    if (!box) return null;
    const rect = { left: box.left, top: box.top, right: box.right, bottom: box.bottom, width: box.width, height: box.height };

    const fromSource = (ln) => {
        if (lines && ln >= first && ln < first + lines.length) return lines[ln - first];
        return null;
    };

    // 1. Code, source, log, diff or blame lines.
    const codeRows = [...container.querySelectorAll(".cdln:not(.void)")].filter((el) => nodeIn(range, el));
    if (codeRows.length > 0) {
        const nonDel = codeRows.filter((el) => !el.classList.contains("del"));
        if (nonDel.length > 0) {
            const nums = [];
            const excerpt = [];
            for (const row of nonDel) {
                const ln = Number(row.dataset.line || 0);
                if (ln > 0) nums.push(ln);
                const srcLine = mode !== "diff" ? fromSource(ln) : null;
                excerpt.push(srcLine !== null ? srcLine : cleanLineText(row));
            }
            const line = nums.length ? Math.min(...nums) : 0;
            const endLine = nums.length ? Math.max(...nums) : 0;
            const single = nonDel.length === 1;
            const word = detectWord(single, rawText, excerpt[0]);
            return {
                path, abs, line, endLine: endLine > line ? endLine : 0,
                deleted: false, oldLine: 0, word, excerpt, rawText, rect,
            };
        }
        const dels = codeRows.filter((el) => el.classList.contains("del"));
        if (dels.length > 0) {
            const oldLine = Number(dels[0].dataset.line || 0);
            const excerpt = dels.map(cleanLineText);
            const word = detectWord(dels.length === 1, rawText, excerpt[0]);
            return {
                path, abs, line: 0, endLine: 0,
                deleted: true, oldLine, word, excerpt, rawText, rect,
            };
        }
    }

    // 2. Numbered CSV/TSV table rows.
    const tableRows = [...container.querySelectorAll(".fv-sheet tr[data-line]")].filter((el) => nodeIn(range, el));
    if (tableRows.length > 0) {
        const nums = tableRows.map((el) => Number(el.dataset.line || 0)).filter((n) => n > 0);
        const start = nums.length ? Math.min(...nums) : 0;
        const end = nums.length ? Math.max(...nums) : 0;
        const excerpt = [];
        for (let ln = start; ln <= end && ln > 0; ln += 1) {
            const srcLine = fromSource(ln);
            if (srcLine !== null) excerpt.push(srcLine);
            else {
                const tr = tableRows.find((r) => Number(r.dataset.line) === ln);
                if (tr) excerpt.push([...tr.querySelectorAll("th:not(.fv-n), td:not(.fv-n)")].map((c) => c.textContent).join(","));
            }
        }
        const word = detectWord(start === end && start > 0, rawText, excerpt[0]);
        return {
            path, abs, line: start, endLine: end > start ? end : 0,
            deleted: false, oldLine: 0, word, excerpt, rawText, rect,
        };
    }

    // 3. Rendered markdown blocks (prefer inner list items over outer lists).
    const docRoot = container.querySelector(".mmbody.doc");
    if (docRoot && docRoot.contains(aEl) && docRoot.contains(fEl)) {
        const allBlocks = [...docRoot.querySelectorAll("[data-line]")].filter((el) => nodeIn(range, el));
        const leafBlocks = allBlocks.filter((el) => !allBlocks.some((other) => other !== el && el.contains(other)));
        if (leafBlocks.length > 0) {
            const starts = leafBlocks.map((el) => Number(el.dataset.line || 0)).filter((n) => n > 0);
            const ends = leafBlocks.map((el) => Number(el.dataset.endLine || el.dataset.line || 0)).filter((n) => n > 0);
            const start = starts.length ? Math.min(...starts) : 0;
            const end = ends.length ? Math.max(...ends) : start;
            const excerpt = [];
            if (lines && start > 0) {
                for (let ln = start; ln <= end; ln += 1) {
                    const srcLine = fromSource(ln);
                    if (srcLine !== null) excerpt.push(srcLine);
                }
            }
            if (!excerpt.length) excerpt.push(...rawText.split(/\r?\n/));
            return {
                path, abs, line: start, endLine: end > start ? end : 0,
                deleted: false, oldLine: 0, word: "", excerpt, rawText, rect,
            };
        }
    }

    return null;
}

export function SelectionBar({ sel, wide, branch, canAsk, onAsk, onNote, onCopy }) {
    const barRef = useRef(null);
    const [spot, setSpot] = useState(null);
    const label = refLabel(sel);

    useLayoutEffect(() => {
        if (!wide || !sel || !sel.rect || !barRef.current) {
            setSpot(null);
            return;
        }
        const vw = window.innerWidth;
        const vh = window.innerHeight;
        const w = barRef.current.offsetWidth || 200;
        const h = barRef.current.offsetHeight || 36;
        let x = sel.rect.left + sel.rect.width / 2 - w / 2;
        let y = sel.rect.top - GAP - h;
        if (y < MARGIN) y = sel.rect.bottom + GAP;
        x = Math.min(Math.max(x, MARGIN), Math.max(MARGIN, vw - MARGIN - w));
        y = Math.min(Math.max(y, MARGIN), Math.max(MARGIN, vh - MARGIN - h));
        setSpot({ x: Math.round(x), y: Math.round(y) });
    }, [wide, sel]);

    if (!sel) return null;
    const stop = (e) => e.preventDefault();
    const cls = wide ? `fv-selbar${spot ? " on" : ""}` : "fv-selbar phone";
    const style = wide && spot ? `translate: ${spot.x}px ${spot.y}px` : undefined;
    return html`<div class=${cls} ref=${barRef} style=${style} role="toolbar" aria-label="Selection actions">
        <button type="button" class="fv-selask" disabled=${!canAsk} onPointerDown=${stop} onClick=${onAsk}>
            ${Icon.quote()}<span>Ask ${label}</span>
        </button>
        ${branch && onNote && html`<button type="button" class="fv-selbtn" onPointerDown=${stop} onClick=${onNote}>
            ${Icon.pencil()}<span>Note</span>
        </button>`}
        <button type="button" class="fv-selbtn" onPointerDown=${stop} onClick=${onCopy}>
            ${Icon.copy()}<span>Copy</span>
        </button>
    </div>`;
}
