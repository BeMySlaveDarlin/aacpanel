// Unified search over file names and contents (git grep).
import { useEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { findOf, searchOf } from "./data.js";
import { baseName, dirOfPath } from "./tabs.js";

const FIND_WAIT_MS = 180;
const PREVIEW_LINES = 4;

function markText(text, query) {
    const raw = String(text || "");
    const needle = String(query || "").trim();
    if (!needle) return raw;
    const lowerRaw = raw.toLowerCase();
    const lowerNeedle = needle.toLowerCase();
    const out = [];
    let at = 0;
    while (at < raw.length) {
        const hit = lowerRaw.indexOf(lowerNeedle, at);
        if (hit < 0) {
            out.push(raw.slice(at));
            break;
        }
        if (hit > at) out.push(raw.slice(at, hit));
        out.push(html`<mark>${raw.slice(hit, hit + needle.length)}</mark>`);
        at = hit + needle.length;
    }
    return out;
}

export function FileFinder({ cwd, plain, focus, active, wide, q, setQ, scope = "", onClearScope = null, expanded, setExpanded, onPick, onPickLine }) {
    const [at, setAt] = useState(0);
    const [names, setNames] = useState({ kind: "idle" });
    const [hits, setHits] = useState({ kind: "idle" });
    const box = useRef(null);
    const listRef = useRef(null);
    const wasActive = useRef(false);
    const lastFocus = useRef(focus);
    const reqSeq = useRef(0);

    const trimmed = q.trim();
    const canText = Array.from(trimmed).length >= 2;

    useEffect(() => {
        const becameActive = active && !wasActive.current;
        const focusBumped = focus !== lastFocus.current;
        wasActive.current = active;
        lastFocus.current = focus;
        if (!active || !box.current) return;
        if (focusBumped || (becameActive && q)) {
            box.current.focus();
            if (q && typeof box.current.select === "function") box.current.select();
        }
    }, [focus, active, q]);

    useEffect(() => {
        const mine = ++reqSeq.current;
        if (!trimmed) {
            setNames({ kind: "idle" });
            setHits({ kind: "idle" });
            return undefined;
        }
        const ctl = new AbortController();
        setNames({ kind: "loading" });
        setHits(!plain && canText ? { kind: "loading" } : { kind: "idle" });
        const timer = setTimeout(() => {
            findOf(cwd, trimmed, scope, { signal: ctl.signal })
                .then((data) => {
                    if (mine !== reqSeq.current || ctl.signal.aborted) return;
                    setNames({ kind: "ready", data });
                })
                .catch((e) => {
                    if (mine !== reqSeq.current || ctl.signal.aborted || e.name === "AbortError") return;
                    setNames({ kind: "failed", error: String(e.message || e) });
                });
            if (!plain && canText) {
                searchOf(cwd, trimmed, scope, { signal: ctl.signal })
                    .then((data) => {
                        if (mine !== reqSeq.current || ctl.signal.aborted) return;
                        setHits({ kind: "ready", data });
                    })
                    .catch((e) => {
                        if (mine !== reqSeq.current || ctl.signal.aborted || e.name === "AbortError") return;
                        setHits({ kind: "failed", error: String(e.message || e) });
                    });
            }
        }, FIND_WAIT_MS);
        return () => {
            clearTimeout(timer);
            ctl.abort();
        };
    }, [cwd, trimmed, plain, canText, scope]);

    const nameData = names.kind === "ready" ? names.data : null;
    const paths = (nameData && nameData.paths) || [];
    const hitData = hits.kind === "ready" ? hits.data : null;
    const matches = (hitData && !hitData.noRepo && hitData.matches) || [];
    const hitTotal = (hitData && hitData.total) || 0;
    const plainHits = plain || Boolean(hitData && hitData.noRepo);

    // Build a single flat index spanning Names first, then visible Inside files lines.
    const items = paths.map((path) => ({ kind: "name", path }));
    const hitStart = new Map();
    if (!plainHits) {
        for (const m of matches) {
            const lines = m.lines || [];
            const shown = expanded[m.path] ? lines : lines.slice(0, PREVIEW_LINES);
            hitStart.set(m.path, items.length);
            for (const h of shown) items.push({ kind: "line", path: m.path, line: h.line });
        }
    }
    const curAt = items.length ? Math.max(0, Math.min(items.length - 1, at)) : -1;

    const clear = (refocus) => {
        setQ("");
        setExpanded({});
        setAt(0);
        if (refocus) box.current?.focus();
        else box.current?.blur();
    };

    const choose = (path) => onPick(path);
    const chooseLine = (path, line) => onPickLine(path, line);

    const scrollActive = (idx) => {
        if (!listRef.current) return;
        const el = listRef.current.querySelector(`[data-search-idx="${idx}"]`);
        if (el && typeof el.scrollIntoView === "function") el.scrollIntoView({ block: "nearest" });
    };

    const keys = (e) => {
        if (e.key === "Escape" && q) {
            e.preventDefault();
            e.stopPropagation();
            clear(false);
            return;
        }
        if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            if (!items.length) return;
            e.preventDefault();
            const delta = e.key === "ArrowDown" ? 1 : -1;
            setAt((prev) => {
                const base = Math.max(0, Math.min(items.length - 1, prev));
                const next = Math.max(0, Math.min(items.length - 1, base + delta));
                scrollActive(next);
                return next;
            });
            return;
        }
        if (e.key === "Enter" && curAt >= 0 && items[curAt]) {
            e.preventDefault();
            const item = items[curAt];
            if (item.kind === "name") choose(item.path);
            else chooseLine(item.path, item.line);
        }
    };

    return html`
        <div class="cdfind">
            <label class=${`cdfindbox${q ? " fv-typing" : ""}`}>${Icon.search()}
                <input class="cdfindin" ref=${box} type="text" value=${q} placeholder=${scope ? `Search in ${scope}` : "Name or text"}
                       aria-label="find a file by name or text" onKeyDown=${keys}
                       onInput=${(e) => { setQ(e.currentTarget.value); setAt(0); }} />
                ${q
                    ? html`<button class="clipoff" type="button" aria-label="clear search"
                                   onClick=${() => clear(true)}>${Icon.close()}</button>`
                    : wide && html`<kbd>Ctrl K</kbd>`}
            </label>
            ${scope && html`<div class="fv-scope">
                <span>in <bdi>${scope}</bdi></span>
                ${onClearScope && html`<button class="clipoff" type="button" aria-label="clear folder filter" onClick=${onClearScope}>${Icon.close()}</button>`}
            </div>`}
            ${trimmed && html`
                <div class="cdfindlist fv-found" ref=${listRef}>
                    <h4 class="fv-foundh">Names <span>${names.kind === "ready" ? paths.length : ""}</span></h4>
                    ${names.kind === "loading" && html`<p class="hint fv-hint">Finding files…</p>`}
                    ${names.kind === "failed" && html`<p class="hint crit fv-hint">${names.error}</p>`}
                    ${names.kind === "ready" && !paths.length && html`<p class="hint fv-hint">No name here carries that.</p>`}
                    ${paths.map((path, i) => html`
                        <button key=${path} type="button" data-search-idx=${i}
                                class=${`cdfindrow fv-name${i === curAt ? " on" : ""}`}
                                onMouseEnter=${() => setAt(i)} onClick=${() => choose(path)}>
                            <b>${markText(baseName(path), trimmed)}</b>
                            <span class="fv-dir"><bdi>${dirOfPath(path) || "/"}</bdi></span>
                        </button>
                    `)}
                    ${nameData && nameData.total > paths.length && html`<p class="cdcut">Showing <b>${paths.length}</b> of <b>${nameData.total}</b> — type more of the name.</p>`}
                    ${nameData && nameData.partial && html`<p class="cdcut">The search stopped before it walked the whole directory — what sits deeper may be missing.</p>`}

                    ${canText && html`
                        <h4 class="fv-foundh">Inside files ${hits.kind === "ready" && !plainHits ? html`<span>${hitTotal}</span>` : null}</h4>
                        ${plainHits && html`<p class="hint fv-hint">Text search needs a git repository; plain directories search names only.</p>`}
                        ${!plainHits && hits.kind === "loading" && html`<p class="hint fv-hint">Searching inside files…</p>`}
                        ${!plainHits && hits.kind === "failed" && html`<p class="hint crit fv-hint">${hits.error}</p>`}
                        ${!plainHits && hits.kind === "ready" && !matches.length && html`<p class="hint fv-hint">No text here carries that.</p>`}
                        ${!plainHits && matches.map((m) => {
                            const isExp = Boolean(expanded[m.path]);
                            const lines = m.lines || [];
                            const shown = isExp ? lines : lines.slice(0, PREVIEW_LINES);
                            const rest = lines.length - shown.length;
                            const baseIdx = hitStart.get(m.path) || 0;
                            return html`
                                <div class="fv-hitfile" key=${m.path} data-match-path=${m.path}>
                                    <div class="fv-hithead">
                                        <b>${baseName(m.path)}</b>
                                        <span class="fv-dir"><bdi>${dirOfPath(m.path) || "/"}</bdi></span>
                                        <span class="fv-hitc">${lines.length}${m.cut ? "+" : ""}</span>
                                    </div>
                                    ${shown.map((h, i) => {
                                        const idx = baseIdx + i;
                                        return html`
                                            <button type="button" data-search-idx=${idx}
                                                    class=${`fv-hit${idx === curAt ? " on" : ""}`} key=${h.line}
                                                    onMouseEnter=${() => setAt(idx)}
                                                    onClick=${() => chooseLine(m.path, h.line)}>
                                                <span class="fv-hitn">${h.line}</span>
                                                <span class="fv-hitt">${markText(String(h.text || "").trimStart(), trimmed)}</span>
                                            </button>
                                        `;
                                    })}
                                    ${rest > 0 && html`
                                        <button type="button" class="fv-rest"
                                                onClick=${() => setExpanded((was) => ({ ...was, [m.path]: true }))}>
                                            ${rest} more
                                        </button>
                                    `}
                                    ${m.cut && html`<p class="fv-cap fv-cut-note">more matches in this file</p>`}
                                </div>
                            `;
                        })}
                        ${!plainHits && hitData && hitData.cut && html`<p class="cdcut">Search stopped at its ceiling — narrow the query to see the rest.</p>`}
                    `}
                </div>
            `}
        </div>
    `;
}
