// Generic renderer for plugin "board" views (desktop columns, phone swipe tabs,
// long-press drag-and-drop, and move-transition Sheet only when required fields are missing).
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

import { loadPluginTools } from "../../data/plugins.js";
import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { Sheet } from "../../ui/sheet.js";
import { useWide } from "../../ui/wide.js";
import {
    ActionConfirmBox,
    SchemaInput,
    allEditableFields,
    coerceFieldValue,
    editableFields,
    effectiveSchemaForArgs,
    extractActionNeeds,
    fieldLabel,
    findActionSpec,
    initialFieldValues,
    isMissingValue,
    matchSessionByBranch,
    missingRequiredFields,
    needsEditableFields,
} from "./actionform.js";
import { PluginTime } from "./time.js";

const LONG_PRESS_MS = 280;
const EDGE_HOLD_MS = 300;
const EDGE_REPEAT_MS = 650;
const EDGE_ZONE_RATIO = 0.18;
const EDGE_ZONE_MIN_PX = 56;
const SCROLL_SETTLE_MS = 120;
const DESK_EDGE_PX = 64;
const DESK_SCROLL_MIN = 6;
const DESK_SCROLL_MAX = 18;

function formatStoryCount(n) {
    return n > 999 ? "999+" : String(n);
}

function prefersReducedMotion() {
    return (
        typeof window !== "undefined" &&
        typeof window.matchMedia === "function" &&
        window.matchMedia("(prefers-reduced-motion: reduce)").matches
    );
}

function findScrollParent(el) {
    let node = el ? el.parentElement : null;
    while (node && node !== document.body && node !== document.documentElement) {
        const oy = window.getComputedStyle(node).overflowY;
        if ((oy === "auto" || oy === "scroll") && node.scrollHeight >= node.clientHeight) {
            return node;
        }
        node = node.parentElement;
    }
    return document.scrollingElement || document.documentElement;
}

function BoardMoveSheet({ state, onClose, onSubmit, busy, error }) {
    const [values, setValues] = useState({});
    const [confirmText, setConfirmText] = useState("");
    const [localError, setLocalError] = useState("");

    useEffect(() => {
        if (!state) return;
        const initSource = state.needsMode
            ? (state.baseArgs && state.baseArgs.fields && typeof state.baseArgs.fields === "object" ? state.baseArgs.fields : {})
            : state.baseArgs;
        setValues(initialFieldValues(state.fields, initSource));
        setConfirmText("");
        setLocalError("");
    }, [state]);

    if (!state) {
        return html`<${Sheet} open=${false} onClose=${onClose} label="Move issue"><div /><//>`;
    }

    const title = state.needsMode && state.needsTitle
        ? state.needsTitle
        : `Move ${state.card.key || state.card.title} → ${state.toCol.title}`;
    const confirmTarget = (state.actionSpec && state.actionSpec.title) || state.tool;

    const handleSubmit = (e) => {
        if (e && typeof e.preventDefault === "function") e.preventDefault();
        if (busy) return;
        const collected = {};
        for (const f of state.fields) {
            const val = values[f.key];
            if (f.required && isMissingValue(val)) {
                setLocalError(`Fill required field "${fieldLabel(f.key, f.prop)}".`);
                return;
            }
            if (!isMissingValue(val) || (f.prop && f.prop.type === "boolean")) {
                collected[f.key] = coerceFieldValue(f.prop, val);
            }
        }
        const merged = state.needsMode
            ? {
                ...state.baseArgs,
                fields: {
                    ...(state.baseArgs && state.baseArgs.fields && typeof state.baseArgs.fields === "object" ? state.baseArgs.fields : {}),
                    ...collected,
                },
            }
            : { ...state.baseArgs, ...collected };
        const needsDangerConfirm = state.isDanger && !(state.needsMode && state.confirm);
        const trimmedConfirm = confirmText.trim();
        if (needsDangerConfirm && trimmedConfirm !== confirmTarget && trimmedConfirm !== state.tool) {
            setLocalError(`Type "${confirmTarget}" or "${state.tool}" to confirm.`);
            return;
        }
        setLocalError("");
        onSubmit(merged, needsDangerConfirm ? trimmedConfirm : (state.confirm || ""));
    };

    const shownErr = localError || error;
    const showDangerInput = state.isDanger && !(state.needsMode && state.confirm);

    return html`
        <${Sheet} open=${true} onClose=${onClose} label=${title}>
            <form
                class="plg2-sheet-form"
                data-board-move-sheet="true"
                data-action-needs-sheet=${state.needsMode ? "true" : undefined}
                onSubmit=${handleSubmit}
            >
                <div class="plg2-sheet-head">
                    <h3 class="plg2-sheet-title">${title}</h3>
                    <div class="plg-dim">
                        ${state.needsMode && state.needsDescription
                            ? state.needsDescription
                            : html`Required fields for action <code>${state.tool}</code>`}
                    </div>
                    <div class="plg2-sheet-trans">
                        <span class="plg-status-pill" data-tone=${state.fromCol.tone || "idle"}>${state.fromCol.title}</span>
                        <span aria-hidden="true">→</span>
                        <span class="plg-status-pill" data-tone=${state.toCol.tone || "ok"}>${state.toCol.title}</span>
                    </div>
                </div>
                ${state.fields.map((f) => html`
                    <${SchemaInput}
                        key=${f.key}
                        name=${f.key}
                        prop=${f.prop}
                        value=${values[f.key]}
                        required=${f.required}
                        onChange=${(k, v) => {
                            setValues((prev) => ({
                                ...prev,
                                [k]: typeof v === "function" ? v(prev[k]) : v,
                            }));
                            if (localError) setLocalError("");
                        }}
                    />
                `)}
                ${showDangerInput && html`
                    <label class="plg2-field">
                        <span class="plg2-field-label">Type "${confirmTarget}" or "${state.tool}" to confirm</span>
                        <input
                            class="plg2-input"
                            type="text"
                            name="__confirm"
                            data-danger-confirm="true"
                            value=${confirmText}
                            onInput=${(e) => { setConfirmText(e.currentTarget.value); if (localError) setLocalError(""); }}
                        />
                    </label>
                `}
                ${shownErr && html`<div class="plg2-err-line" role="alert">${shownErr}</div>`}
                <div class="plg2-btnrow end">
                    <button type="button" class="plg-btn-sm ghost" onClick=${onClose}>Cancel</button>
                    <button type="submit" class="plg-btn-sm primary" disabled=${busy}>
                        ${busy ? "Moving…" : `Move to ${state.toCol.title}`}
                    </button>
                </div>
            </form>
        <//>
    `;
}

function BoardCard({
    card,
    colId,
    wide,
    canMove,
    openView,
    snapshot,
    dragging,
    onOpenCard,
    onSession,
    onPointerDownCard,
    onHtmlDragStart,
    onHtmlDragEnd,
}) {
    const branch = card.relations && card.relations.branch ? card.relations.branch : "";
    const live = matchSessionByBranch(snapshot, branch);
    const hasBad = Array.isArray(card.badges) && card.badges.some((b) => b && b.tone === "bad");
    const suppressClickRef = useRef(false);

    return html`
        <div
            class=${`plg2-board-card${dragging ? " dragging" : ""}`}
            data-board-card=${card.id}
            data-board-col=${colId}
            data-tone=${hasBad ? "bad" : "idle"}
            draggable=${wide && canMove ? "true" : "false"}
            onDragStart=${wide && canMove ? (e) => onHtmlDragStart(e, card, colId) : undefined}
            onDragEnd=${wide && canMove ? onHtmlDragEnd : undefined}
            onPointerDown=${(e) => {
                suppressClickRef.current = false;
                if (canMove) onPointerDownCard(e, card, colId, (on = true) => { suppressClickRef.current = Boolean(on); });
            }}
            onClick=${(e) => {
                if (suppressClickRef.current) {
                    suppressClickRef.current = false;
                    return;
                }
                if (e.target.closest?.("[data-board-drag-handle], a, button")) return;
                if (openView) onOpenCard(card);
            }}
        >
            <div class="plg2-board-card-top">
                ${wide && canMove && html`
                    <button
                        type="button"
                        class="plg2-drag-handle"
                        data-board-drag-handle=${card.id}
                        aria-label=${`Move ${card.key || card.title}`}
                        onClick=${(e) => e.stopPropagation()}
                    >⋮⋮</button>
                `}
                ${card.key && html`<span class="plg2-board-key">${card.key}</span>`}
                ${Array.isArray(card.badges) && card.badges.map((b, idx) => html`
                    <span key=${idx} class="plg-status-pill" data-tone=${b.tone || "idle"}>${b.label}</span>
                `)}
                ${openView && html`
                    <button
                        type="button"
                        class="plg2-open-chev plg2-board-chev"
                        aria-label=${`Open ${card.key || card.title}`}
                        onClick=${(e) => { e.stopPropagation(); onOpenCard(card); }}
                    ><span class="chev">${Icon.chevron()}</span></button>
                `}
            </div>
            <div class="plg2-board-card-title">${card.title}</div>
            ${(card.assignee || card.subtitle || live) && html`
                <div class="plg-prmeta">
                    ${card.subtitle && html`<span>${card.subtitle}</span>`}
                    ${card.assignee && html`<span class="plg-prnum">@${card.assignee}</span>`}
                    ${live && html`
                        <button
                            type="button"
                            class="plg-sess-link"
                            onClick=${(e) => {
                                e.stopPropagation();
                                if (onSession) onSession({ name: live.session, id: live.sessionId || null });
                            }}
                        >
                            <span class="plg-sess-dot" data-tone=${live.ask ? "wait" : "busy"}></span>
                            <span class="plg-sess-name">${live.session}</span>
                        </button>
                    `}
                </div>
            `}
        </div>
    `;
}

export function BoardFilterForm({
    mode = "new",
    instance,
    saveRef,
    deleteRef = null,
    manifestActions = [],
    actionSchemas = {},
    runAction,
    onClose,
    onSaved,
}) {
    const tool = (saveRef && saveRef.tool) || "";
    const initialArgs = (saveRef && saveRef.args && typeof saveRef.args === "object") ? saveRef.args : {};
    const providedSchema = (tool && actionSchemas && actionSchemas[tool]) || null;
    const [loadedSchemas, setLoadedSchemas] = useState({});
    const [schemaLoading, setSchemaLoading] = useState(false);
    const [schemaError, setSchemaError] = useState("");
    const [values, setValues] = useState({});
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const [confirmDelete, setConfirmDelete] = useState(false);

    useEffect(() => {
        if (!instance || !tool || providedSchema) return undefined;
        let alive = true;
        setSchemaLoading(true);
        setSchemaError("");
        loadPluginTools(instance).then((res) => {
            if (!alive) return;
            setSchemaLoading(false);
            if (!res || !res.ok || !Array.isArray(res.tools)) {
                setSchemaError((res && res.error) || "Could not load filter form schema.");
                return;
            }
            const map = {};
            for (const item of res.tools) {
                if (item && item.name && item.inputSchema && typeof item.inputSchema === "object") {
                    map[item.name] = item.inputSchema;
                }
            }
            setLoadedSchemas(map);
        });
        return () => { alive = false; };
    }, [instance, tool, providedSchema]);

    const schema = providedSchema || loadedSchemas[tool] || null;
    const fields = allEditableFields(schema);
    const initKey = `${mode}:${tool}:${JSON.stringify(initialArgs)}:${fields.map((f) => f.key).join(",")}`;

    useEffect(() => {
        setValues(initialFieldValues(fields, initialArgs));
        setError("");
        setConfirmDelete(false);
    }, [initKey]);

    const handleSubmit = async (e) => {
        if (e && typeof e.preventDefault === "function") e.preventDefault();
        if (busy || !tool) return;
        const merged = { ...initialArgs };
        for (const f of fields) {
            const val = values[f.key];
            if (f.required && isMissingValue(val)) {
                setError(`Fill required field "${fieldLabel(f.key, f.prop)}".`);
                return;
            }
            if (f.prop && f.prop.type === "array") {
                merged[f.key] = coerceFieldValue(f.prop, val);
            } else if (f.prop && f.prop.type === "boolean") {
                merged[f.key] = Boolean(val);
            } else if (f.prop && (f.prop.type === "integer" || f.prop.type === "number")) {
                if (isMissingValue(val)) delete merged[f.key];
                else merged[f.key] = coerceFieldValue(f.prop, val);
            } else {
                merged[f.key] = coerceFieldValue(f.prop, val);
            }
        }
        setBusy(true);
        setError("");
        try {
            const res = await runAction(instance, tool, merged, {});
            if (!res || !res.ok) {
                setError((res && res.error) || "Could not save filter.");
                setBusy(false);
                return;
            }
            setBusy(false);
            if (onSaved) onSaved(res);
        } catch (err) {
            setError(String((err && err.message) || err));
            setBusy(false);
        }
    };

    const deleteSpec = deleteRef && deleteRef.tool
        ? (findActionSpec(manifestActions, deleteRef.tool) || { tool: deleteRef.tool, title: "Delete filter", danger: true })
        : null;

    if (schemaLoading && !schema) {
        return html`<p class="empty">Loading filter form…</p>`;
    }

    return html`
        <form
            class="plg2-page plg2-filter-form"
            data-board-filter-form=${mode}
            data-tool=${tool}
            onSubmit=${handleSubmit}
        >
            ${schemaError && !schema && html`<div class="plg2-err-line" role="alert">${schemaError}</div>`}
            ${fields.map((f) => html`
                <${SchemaInput}
                    key=${f.key}
                    name=${f.key}
                    prop=${f.prop}
                    value=${values[f.key]}
                    required=${f.required}
                    onChange=${(k, v) => {
                        setValues((prev) => ({
                            ...prev,
                            [k]: typeof v === "function" ? v(prev[k]) : v,
                        }));
                        if (error) setError("");
                    }}
                />
            `)}
            ${error && html`<div class="plg2-err-line" role="alert">${error}</div>`}
            <div class="plg2-btnrow end">
                <button type="button" class="plg-btn-sm ghost" onClick=${onClose}>Cancel</button>
                <button type="submit" class="plg-btn-sm primary" data-filter-save="true" disabled=${busy || !schema}>
                    ${busy ? "Saving…" : (mode === "edit" ? "Save filter" : "Create filter")}
                </button>
            </div>
            ${mode === "edit" && deleteRef && deleteRef.tool && html`
                <div class="plg2-filter-danger">
                    ${confirmDelete ? html`
                        <${ActionConfirmBox}
                            instance=${instance}
                            actionRef=${{ ...deleteRef, title: deleteRef.title || "Delete filter" }}
                            actionSpec=${deleteSpec}
                            toolSchema=${actionSchemas[deleteRef.tool] || loadedSchemas[deleteRef.tool] || null}
                            runAction=${runAction}
                            onClose=${() => setConfirmDelete(false)}
                            onDone=${(res) => {
                                setConfirmDelete(false);
                                if (onSaved) onSaved(res);
                            }}
                        />
                    ` : html`
                        <button
                            type="button"
                            class="plg-btn-sm danger"
                            data-filter-delete="true"
                            onClick=${() => setConfirmDelete(true)}
                        >${Icon.trash()}<span>Delete filter</span></button>
                    `}
                </div>
            `}
        </form>
    `;
}

export function PluginBoardView({
    data,
    viewDef,
    instance,
    manifestActions,
    actionSchemas,
    snapshot,
    runAction,
    onOpen,
    onSession,
    onRefresh,
    onApplyFilterArgs = null,
    onOpenFilterForm = null,
}) {
    const wide = useWide();
    const columns = Array.isArray(data && data.columns) ? data.columns : [];
    const moveDef = data && data.move && data.move.tool ? data.move : null;
    const openView = viewDef && viewDef.open ? viewDef.open : "";

    const [activeColIdx, setActiveColIdx] = useState(0);
    const [dragState, setDragState] = useState(null);
    const [dropColId, setDropColId] = useState("");
    const [dragEdgeDir, setDragEdgeDir] = useState(0);
    const [moveSheet, setMoveSheet] = useState(null);
    const [moveBusy, setMoveBusy] = useState(false);
    const [moveStatus, setMoveStatus] = useState({ error: "", done: "" });
    const [panning, setPanning] = useState(false);
    const [busyFilterId, setBusyFilterId] = useState("");
    const [filterError, setFilterError] = useState("");

    const columnsRef = useRef(columns);
    columnsRef.current = columns;
    const filterReqSeqRef = useRef(0);
    const wideRef = useRef(wide);
    wideRef.current = wide;
    const activeIdxRef = useRef(activeColIdx);
    activeIdxRef.current = activeColIdx;
    const dragRef = useRef(null);
    const pressTimerRef = useRef(null);
    const edgeTimerRef = useRef(null);
    const edgeDirRef = useRef(0);
    const htmlDragRef = useRef(null);
    const storiesRef = useRef(null);
    const pagerRef = useRef(null);
    const colsRef = useRef(null);
    const deskAutoScrollRef = useRef({ raf: 0, dir: 0, speed: 0 });
    const targetIdxRef = useRef(null);
    const scrollTimerRef = useRef(null);
    const prevActiveIdxRef = useRef(0);
    const lastPagerWidthRef = useRef(0);
    const didMountRef = useRef(false);

    useEffect(() => {
        if (activeColIdx >= columns.length && columns.length > 0) {
            setActiveColIdx(0);
        }
    }, [columns.length, activeColIdx]);

    const stopDeskAutoScroll = useCallback(() => {
        const st = deskAutoScrollRef.current;
        if (st.raf) {
            cancelAnimationFrame(st.raf);
            st.raf = 0;
        }
        st.dir = 0;
        st.speed = 0;
    }, []);

    useEffect(() => stopDeskAutoScroll, [stopDeskAutoScroll]);

    const updateDeskAutoScroll = useCallback((clientX) => {
        if (!wideRef.current) return;
        const cols = colsRef.current;
        if (!cols) return;
        if (cols.scrollWidth <= cols.clientWidth + 1) {
            stopDeskAutoScroll();
            return;
        }
        const rect = cols.getBoundingClientRect();
        let dir = 0;
        let ratio = 0;
        if (clientX >= rect.left && clientX < rect.left + DESK_EDGE_PX) {
            dir = -1;
            ratio = Math.min(1, Math.max(0.25, (rect.left + DESK_EDGE_PX - clientX) / DESK_EDGE_PX));
        } else if (clientX <= rect.right && clientX > rect.right - DESK_EDGE_PX) {
            dir = 1;
            ratio = Math.min(1, Math.max(0.25, (clientX - (rect.right - DESK_EDGE_PX)) / DESK_EDGE_PX));
        } else {
            stopDeskAutoScroll();
            return;
        }
        const speed = Math.round(DESK_SCROLL_MIN + (DESK_SCROLL_MAX - DESK_SCROLL_MIN) * ratio);
        const st = deskAutoScrollRef.current;
        st.dir = dir;
        st.speed = speed;
        // Step immediately so a single dragover event near the edge visibly scrolls.
        cols.scrollLeft += dir * speed;
        if (!st.raf) {
            const tick = () => {
                const cur = deskAutoScrollRef.current;
                const el = colsRef.current;
                if (!el || cur.dir === 0 || !wideRef.current) {
                    cur.raf = 0;
                    return;
                }
                el.scrollLeft += cur.dir * cur.speed;
                cur.raf = requestAnimationFrame(tick);
            };
            st.raf = requestAnimationFrame(tick);
        }
    }, [stopDeskAutoScroll]);

    // Turn vertical mouse wheel into horizontal board scroll over column headers
    // and empty background while keeping vertical scrolling over scrollable card lists.
    useEffect(() => {
        if (!wide) return undefined;
        const cols = colsRef.current;
        if (!cols) return undefined;
        const onWheel = (e) => {
            if (e.shiftKey || e.ctrlKey || e.metaKey || e.deltaY === 0) return;
            if (Math.abs(e.deltaX) > Math.abs(e.deltaY)) return;
            if (cols.scrollWidth <= cols.clientWidth + 1) return;
            const onHead = Boolean(e.target.closest?.(".plg2-board-col-head"));
            const list = e.target.closest?.(".plg2-board-col-list");
            const onCard = Boolean(e.target.closest?.(".plg2-board-card"));
            const eligible = onHead || !list || (!onCard && list.scrollHeight <= list.clientHeight + 1);
            if (!eligible) return;
            const delta = e.deltaMode === 1
                ? e.deltaY * 40
                : (e.deltaMode === 2 ? e.deltaY * cols.clientWidth * 0.85 : e.deltaY);
            e.preventDefault();
            cols.scrollLeft += delta;
        };
        cols.addEventListener("wheel", onWheel, { passive: false });
        return () => cols.removeEventListener("wheel", onWheel);
    }, [wide, columns.length]);

    const onColsPointerDown = useCallback((e) => {
        if (!wideRef.current || (e.button !== undefined && e.button !== 0)) return;
        const cols = colsRef.current;
        if (!cols) return;
        if (e.target.closest?.(".plg2-board-card, a, button, input, textarea, select")) return;
        if (cols.scrollWidth <= cols.clientWidth + 1) return;
        const cr = cols.getBoundingClientRect();
        if (e.clientY >= cr.top + cols.clientHeight || e.clientX >= cr.left + cols.clientWidth) return;
        const list = e.target.closest?.(".plg2-board-col-list");
        if (list) {
            const lr = list.getBoundingClientRect();
            if (e.clientX >= lr.left + list.clientWidth || e.clientY >= lr.top + list.clientHeight) return;
        }
        const startX = e.clientX;
        const startLeft = cols.scrollLeft;
        const pointerId = e.pointerId;
        setPanning(true);
        const matches = (ev) => (
            pointerId === undefined ||
            ev.pointerId === undefined ||
            ev.pointerId === pointerId
        );
        const onMove = (ev) => {
            if (!matches(ev)) return;
            cols.scrollLeft = startLeft - (ev.clientX - startX);
        };
        const onEnd = (ev) => {
            if (!matches(ev)) return;
            window.removeEventListener("pointermove", onMove);
            window.removeEventListener("pointerup", onEnd);
            window.removeEventListener("pointercancel", onEnd);
            setPanning(false);
        };
        window.addEventListener("pointermove", onMove);
        window.addEventListener("pointerup", onEnd);
        window.addEventListener("pointercancel", onEnd);
    }, []);

    const onColsDragOver = useCallback((e) => {
        e.preventDefault();
        updateDeskAutoScroll(e.clientX);
    }, [updateDeskAutoScroll]);

    const onColsDragLeave = useCallback((e) => {
        if (!e.currentTarget.contains(e.relatedTarget)) {
            stopDeskAutoScroll();
        }
    }, [stopDeskAutoScroll]);

    const clearTimers = useCallback(() => {
        if (pressTimerRef.current) {
            clearTimeout(pressTimerRef.current);
            pressTimerRef.current = null;
        }
        if (edgeTimerRef.current) {
            clearTimeout(edgeTimerRef.current);
            edgeTimerRef.current = null;
        }
        edgeDirRef.current = 0;
        setDragEdgeDir(0);
    }, []);

    useEffect(() => clearTimers, [clearTimers]);

    const scrollPagerTo = useCallback((idx, smooth = true) => {
        const pager = pagerRef.current;
        if (!pager) return;
        const w = pager.clientWidth;
        if (w <= 0) return;
        const targetLeft = idx * w;
        if (Math.abs(pager.scrollLeft - targetLeft) <= 1) {
            if (targetIdxRef.current !== null) {
                targetIdxRef.current = null;
                pager.scrollTo({ left: targetLeft, behavior: "auto" });
            }
            return;
        }
        const useSmooth = Boolean(smooth) && !prefersReducedMotion();
        targetIdxRef.current = useSmooth ? idx : null;
        if (scrollTimerRef.current) {
            clearTimeout(scrollTimerRef.current);
            scrollTimerRef.current = null;
        }
        pager.scrollTo({ left: targetLeft, behavior: useSmooth ? "smooth" : "auto" });
    }, []);

    const selectColumn = useCallback((idx, smooth = true) => {
        const len = columnsRef.current.length;
        if (len === 0) return;
        const clamped = Math.min(len - 1, Math.max(0, idx));
        activeIdxRef.current = clamped;
        setActiveColIdx(clamped);
        scrollPagerTo(clamped, smooth);
    }, [scrollPagerTo]);

    const syncActiveFromScroll = useCallback(() => {
        if (scrollTimerRef.current) {
            clearTimeout(scrollTimerRef.current);
            scrollTimerRef.current = null;
        }
        if (dragRef.current) return;
        const pager = pagerRef.current;
        if (!pager || !pager.isConnected) return;
        const w = pager.clientWidth;
        const len = columnsRef.current.length;
        if (w <= 0 || len === 0) return;
        const idx = Math.min(len - 1, Math.max(0, Math.round(pager.scrollLeft / w)));
        targetIdxRef.current = null;
        if (idx !== activeIdxRef.current) {
            setActiveColIdx(idx);
        }
    }, []);

    const onPagerScroll = useCallback(() => {
        const pager = pagerRef.current;
        if (!pager || !pager.isConnected) return;
        const settling = targetIdxRef.current !== null;
        if (settling) {
            const w = pager.clientWidth;
            if (w > 0 && Math.abs(pager.scrollLeft - targetIdxRef.current * w) <= 1) {
                targetIdxRef.current = null;
            }
        }
        if (scrollTimerRef.current) clearTimeout(scrollTimerRef.current);
        scrollTimerRef.current = setTimeout(syncActiveFromScroll, settling ? 250 : SCROLL_SETTLE_MS);
    }, [syncActiveFromScroll]);

    const clearScrollTarget = useCallback(() => {
        targetIdxRef.current = null;
    }, []);

    useEffect(() => {
        if (wide) return undefined;
        const pager = pagerRef.current;
        if (!pager) return undefined;
        const onScrollEnd = () => syncActiveFromScroll();
        pager.addEventListener("scrollend", onScrollEnd);
        return () => {
            pager.removeEventListener("scrollend", onScrollEnd);
            if (scrollTimerRef.current) {
                clearTimeout(scrollTimerRef.current);
                scrollTimerRef.current = null;
            }
        };
    }, [wide, columns.length, syncActiveFromScroll]);

    // Pre-register a non-passive touchmove listener on the pager so Blink checks JS
    // before handing a touch sequence to compositor scrolling; pass through until long-press activates drag.
    useEffect(() => {
        if (wide || !moveDef) return undefined;
        const pager = pagerRef.current;
        if (!pager) return undefined;
        const onTouchMove = (ev) => {
            if (dragRef.current && ev.cancelable) ev.preventDefault();
        };
        const onContextMenu = (ev) => {
            if (dragRef.current || pressTimerRef.current) ev.preventDefault();
        };
        pager.addEventListener("touchmove", onTouchMove, { passive: false });
        pager.addEventListener("contextmenu", onContextMenu);
        return () => {
            pager.removeEventListener("touchmove", onTouchMove);
            pager.removeEventListener("contextmenu", onContextMenu);
        };
    }, [wide, moveDef, columns.length]);

    useLayoutEffect(() => {
        if (wide) return undefined;
        const pager = pagerRef.current;
        if (!pager) return undefined;
        const pane = pager.children[activeColIdx];
        const scroller = findScrollParent(pager);
        const isDoc = scroller === document.documentElement || scroller === document.body;
        const applyHeight = () => {
            let bottomEdge = isDoc
                ? window.innerHeight
                : Math.min(window.innerHeight, scroller.getBoundingClientRect().bottom);
            if (isDoc) {
                const nav = document.querySelector("nav.tabs");
                if (nav) bottomEdge = Math.min(bottomEdge, nav.getBoundingClientRect().top);
                const strip = document.querySelector(".plg-strip.above-nav");
                if (strip) bottomEdge = Math.min(bottomEdge, strip.getBoundingClientRect().top);
            }
            const scrollTop = isDoc ? window.scrollY : scroller.scrollTop;
            const pagerTopAtRest = pager.getBoundingClientRect().top + scrollTop;
            const minH = Math.max(0, Math.floor(bottomEdge - pagerTopAtRest));
            const minVal = `${minH}px`;
            if (pager.style.getPropertyValue("--board-min-h") !== minVal) {
                pager.style.setProperty("--board-min-h", minVal);
            }
            if (pane) {
                const activeH = Math.max(minH, Math.ceil(pane.getBoundingClientRect().height));
                const activeVal = `${activeH}px`;
                if (pager.style.getPropertyValue("--board-active-h") !== activeVal) {
                    pager.style.setProperty("--board-active-h", activeVal);
                }
            }
        };
        applyHeight();
        const onResize = () => applyHeight();
        window.addEventListener("resize", onResize);
        const vv = window.visualViewport;
        if (vv) vv.addEventListener("resize", onResize);
        let ro = null;
        if (typeof ResizeObserver === "function") {
            ro = new ResizeObserver(() => {
                applyHeight();
                const w = pager.clientWidth;
                if (w > 0 && w !== lastPagerWidthRef.current) {
                    lastPagerWidthRef.current = w;
                    if (!dragRef.current && targetIdxRef.current === null) {
                        pager.scrollTo({ left: activeIdxRef.current * w, behavior: "auto" });
                    }
                }
            });
            ro.observe(pager);
            if (pane) ro.observe(pane);
            if (!isDoc && scroller) ro.observe(scroller);
            if (pager.parentElement) {
                ro.observe(pager.parentElement);
                if (pager.parentElement.parentElement) ro.observe(pager.parentElement.parentElement);
            }
        }
        return () => {
            window.removeEventListener("resize", onResize);
            if (vv) vv.removeEventListener("resize", onResize);
            if (ro) ro.disconnect();
        };
    }, [wide, activeColIdx, columns, data, moveStatus, filterError]);

    useEffect(() => {
        if (wide) {
            prevActiveIdxRef.current = activeColIdx;
            return;
        }
        const row = storiesRef.current;
        const tab = row && row.children[activeColIdx];
        if (row && tab) {
            const rowRect = row.getBoundingClientRect();
            const tabRect = tab.getBoundingClientRect();
            const tabLeftInScroll = row.scrollLeft + (tabRect.left - rowRect.left);
            const desired = tabLeftInScroll - (row.clientWidth - tabRect.width) / 2;
            const maxScroll = Math.max(0, row.scrollWidth - row.clientWidth);
            const nextLeft = Math.min(maxScroll, Math.max(0, desired));
            if (Math.abs(nextLeft - row.scrollLeft) > 1) {
                row.scrollTo({
                    left: nextLeft,
                    behavior: !didMountRef.current || prefersReducedMotion() ? "auto" : "smooth",
                });
            }
        }
        if (didMountRef.current && prevActiveIdxRef.current !== activeColIdx && !dragRef.current && row) {
            const scroller = findScrollParent(row);
            const isDoc = scroller === document.documentElement || scroller === document.body;
            const scrollerTop = isDoc ? 0 : scroller.getBoundingClientRect().top;
            const storiesTop = row.getBoundingClientRect().top;
            if (storiesTop < scrollerTop - 1) {
                const targetTop = Math.max(0, scroller.scrollTop + (storiesTop - scrollerTop));
                scroller.scrollTo({
                    top: targetTop,
                    behavior: prefersReducedMotion() ? "auto" : "smooth",
                });
            }
        }
        prevActiveIdxRef.current = activeColIdx;
        didMountRef.current = true;
    }, [wide, activeColIdx]);

    const executeMove = useCallback(async (tool, args, confirm = "", moveCtx = null) => {
        setMoveBusy(true);
        setMoveStatus({ error: "", done: "" });
        try {
            const res = await runAction(instance, tool, args, confirm ? { confirm } : {});
            if (!res || !res.ok) {
                setMoveStatus({ error: (res && res.error) || "Move failed.", done: "" });
                setMoveBusy(false);
                return false;
            }
            const needs = extractActionNeeds(res);
            if (needs && moveCtx) {
                setMoveBusy(false);
                setMoveSheet({
                    card: moveCtx.card,
                    fromCol: moveCtx.fromCol,
                    toCol: moveCtx.toCol,
                    tool,
                    baseArgs: args,
                    confirm,
                    actionSpec: moveCtx.actionSpec,
                    isDanger: Boolean(moveCtx.isDanger),
                    needsMode: true,
                    needsTitle: needs.title,
                    needsDescription: needs.description,
                    fields: needsEditableFields(needs.inputSchema),
                });
                return false;
            }
            setMoveSheet(null);
            setMoveStatus({ error: "", done: (res && res.message) || "Issue moved." });
            setMoveBusy(false);
            if (onRefresh) onRefresh();
            return true;
        } catch (err) {
            setMoveStatus({ error: String((err && err.message) || err), done: "" });
            setMoveBusy(false);
            return false;
        }
    }, [runAction, instance, onRefresh]);

    const requestMove = useCallback((card, fromColId, toColId) => {
        if (!moveDef || !card || !toColId || fromColId === toColId) return;
        const cols = columnsRef.current;
        const fromCol = cols.find((c) => c.id === fromColId);
        const toCol = cols.find((c) => c.id === toColId);
        if (!fromCol || !toCol) return;
        const cardArg = moveDef.cardArg || "cardId";
        const columnArg = moveDef.columnArg || "columnId";
        const baseArgs = {
            ...(moveDef.args && typeof moveDef.args === "object" ? moveDef.args : {}),
            [cardArg]: card.id,
            [columnArg]: toCol.id,
        };
        const rawSchema = actionSchemas && actionSchemas[moveDef.tool];
        const effSchema = effectiveSchemaForArgs(rawSchema, baseArgs);
        const missing = missingRequiredFields(effSchema, baseArgs);
        const actionSpec = findActionSpec(manifestActions, moveDef.tool);
        const isDanger = Boolean(actionSpec && actionSpec.danger);
        const moveCtx = { card, fromCol, toCol, actionSpec, isDanger };
        if (missing.length === 0 && !isDanger) {
            executeMove(moveDef.tool, baseArgs, "", moveCtx);
            return;
        }
        setMoveStatus({ error: "", done: "" });
        setMoveSheet({
            ...moveCtx,
            tool: moveDef.tool,
            baseArgs,
            fields: editableFields(effSchema, baseArgs, missing),
        });
    }, [moveDef, actionSchemas, manifestActions, executeMove]);

    const findTargetTab = (clientX, clientY) => {
        if (typeof document.elementsFromPoint !== "function") return "";
        const els = document.elementsFromPoint(clientX, clientY);
        for (const el of els) {
            const tab = el.closest?.("[data-board-col-tab]");
            if (tab) return tab.getAttribute("data-board-col-tab") || "";
        }
        return "";
    };

    const findTargetDropCol = (clientX, clientY) => {
        if (typeof document.elementsFromPoint !== "function") return "";
        const els = document.elementsFromPoint(clientX, clientY);
        for (const el of els) {
            const tab = el.closest?.("[data-board-col-tab]");
            if (tab) return tab.getAttribute("data-board-col-tab") || "";
            const col = el.closest?.("[data-board-drop-col]");
            if (col) return col.getAttribute("data-board-drop-col") || "";
        }
        return "";
    };

    const resolvePhoneTarget = (clientX, clientY) => {
        const tabId = findTargetTab(clientX, clientY);
        if (tabId) return tabId;
        const pager = pagerRef.current;
        const rect = pager && pager.getBoundingClientRect();
        if ((rect && clientY >= rect.top) || findTargetDropCol(clientX, clientY)) {
            const active = columnsRef.current[activeIdxRef.current];
            return (active && active.id) || "";
        }
        return "";
    };

    const startPointerDrag = useCallback((clientX, clientY, card, fromColId, markDragged, pointerId) => {
        markDragged(true);
        const active = { card, fromColId, pointerId, x: clientX, y: clientY, dropColId: "" };
        dragRef.current = active;
        setDragState({ card, fromColId, x: clientX, y: clientY });
        setDropColId("");

        const matchesPointer = (ev) => (
            active.pointerId === undefined ||
            ev.pointerId === undefined ||
            ev.pointerId === active.pointerId
        );

        const stopEdgePaging = () => {
            if (edgeTimerRef.current) {
                clearTimeout(edgeTimerRef.current);
                edgeTimerRef.current = null;
            }
            edgeDirRef.current = 0;
            setDragEdgeDir(0);
        };

        const canStep = (dir) => (
            dir < 0
                ? activeIdxRef.current > 0
                : (dir > 0 ? activeIdxRef.current < columnsRef.current.length - 1 : false)
        );

        const scheduleEdgeStep = (dir, delay) => {
            edgeTimerRef.current = setTimeout(() => {
                edgeTimerRef.current = null;
                if (!dragRef.current || edgeDirRef.current !== dir) return;
                const max = columnsRef.current.length - 1;
                const nextIdx = Math.min(max, Math.max(0, activeIdxRef.current + dir));
                if (nextIdx !== activeIdxRef.current) {
                    selectColumn(nextIdx, true);
                    const switchedId = columnsRef.current[nextIdx].id;
                    const nextDrop = switchedId !== dragRef.current.fromColId ? switchedId : "";
                    dragRef.current.dropColId = nextDrop;
                    setDropColId(nextDrop);
                }
                if (canStep(dir)) {
                    scheduleEdgeStep(dir, EDGE_REPEAT_MS);
                } else {
                    edgeDirRef.current = 0;
                    setDragEdgeDir(0);
                }
            }, delay);
        };

        const onTouchMoveLock = (ev) => {
            if (dragRef.current && ev.cancelable) ev.preventDefault();
        };
        const onSuppress = (ev) => {
            if (dragRef.current) ev.preventDefault();
        };

        const onMove = (ev) => {
            if (!matchesPointer(ev)) return;
            const cur = dragRef.current;
            if (!cur) return;
            cur.x = ev.clientX;
            cur.y = ev.clientY;
            const rawTarget = wideRef.current
                ? findTargetDropCol(ev.clientX, ev.clientY)
                : resolvePhoneTarget(ev.clientX, ev.clientY);
            const target = rawTarget && rawTarget !== cur.fromColId ? rawTarget : "";
            if (target !== cur.dropColId) {
                cur.dropColId = target;
                setDropColId(target);
            }
            setDragState({ card: cur.card, fromColId: cur.fromColId, x: ev.clientX, y: ev.clientY });

            if (wideRef.current) {
                updateDeskAutoScroll(ev.clientX);
            } else if (columnsRef.current.length > 1) {
                const pager = pagerRef.current;
                const rect = pager
                    ? pager.getBoundingClientRect()
                    : { left: 0, right: window.innerWidth, top: 0, width: window.innerWidth };
                const zone = Math.max(EDGE_ZONE_MIN_PX, Math.round(rect.width * EDGE_ZONE_RATIO));
                const onTab = Boolean(findTargetTab(ev.clientX, ev.clientY));
                let dir = 0;
                if (!onTab && ev.clientY >= rect.top) {
                    if (ev.clientX < rect.left + zone) dir = -1;
                    else if (ev.clientX > rect.right - zone) dir = 1;
                }
                if (dir !== 0 && !canStep(dir)) dir = 0;
                if (dir !== edgeDirRef.current) {
                    stopEdgePaging();
                    if (dir !== 0) {
                        edgeDirRef.current = dir;
                        setDragEdgeDir(dir);
                        scheduleEdgeStep(dir, EDGE_HOLD_MS);
                    }
                }
            }
        };

        const finish = (ev, cancelled) => {
            if (!matchesPointer(ev)) return;
            window.removeEventListener("pointermove", onMove);
            window.removeEventListener("pointerup", onUp);
            window.removeEventListener("pointercancel", onCancel);
            window.removeEventListener("touchmove", onTouchMoveLock, true);
            window.removeEventListener("selectstart", onSuppress, true);
            window.removeEventListener("contextmenu", onSuppress, true);
            clearTimers();
            stopDeskAutoScroll();
            // Clear on the next macrotask so the browser's immediate post-pointerup
            // click is still swallowed, without leaving the flag stuck after cross-column drops.
            setTimeout(() => markDragged(false), 0);
            const cur = dragRef.current;
            dragRef.current = null;
            setDragState(null);
            setDropColId("");
            if (!wideRef.current && pagerRef.current) {
                const pager = pagerRef.current;
                if (Math.abs(pager.scrollLeft - activeIdxRef.current * pager.clientWidth) > 2) {
                    scrollPagerTo(activeIdxRef.current, false);
                }
            }
            if (cancelled || !cur) return;
            const rawHit = wideRef.current
                ? findTargetDropCol(ev.clientX, ev.clientY)
                : resolvePhoneTarget(ev.clientX, ev.clientY);
            const hit = rawHit ? (rawHit !== cur.fromColId ? rawHit : "") : cur.dropColId;
            if (hit && hit !== cur.fromColId) {
                requestMove(cur.card, cur.fromColId, hit);
            }
        };
        const onUp = (ev) => finish(ev, false);
        const onCancel = (ev) => finish(ev, true);

        window.addEventListener("pointermove", onMove);
        window.addEventListener("pointerup", onUp);
        window.addEventListener("pointercancel", onCancel);
        window.addEventListener("touchmove", onTouchMoveLock, { passive: false, capture: true });
        window.addEventListener("selectstart", onSuppress, true);
        window.addEventListener("contextmenu", onSuppress, true);
    }, [clearTimers, requestMove, scrollPagerTo, selectColumn, stopDeskAutoScroll, updateDeskAutoScroll]);

    const onPointerDownCard = useCallback((e, card, fromColId, markDragged) => {
        if (!moveDef || (e.button !== undefined && e.button !== 0)) return;
        const onHandle = Boolean(e.target.closest?.("[data-board-drag-handle]"));
        if (!onHandle && e.target.closest?.("a, button")) return;
        const startX = e.clientX;
        const startY = e.clientY;
        const pointerId = e.pointerId;
        if (onHandle) {
            e.preventDefault();
            e.stopPropagation();
            startPointerDrag(startX, startY, card, fromColId, markDragged, pointerId);
            return;
        }
        clearTimers();
        const matchesPre = (ev) => (
            pointerId === undefined ||
            ev.pointerId === undefined ||
            ev.pointerId === pointerId
        );
        const cancelPre = (ev) => {
            if (!matchesPre(ev)) return;
            if (Math.hypot(ev.clientX - startX, ev.clientY - startY) > 10) {
                clearTimers();
                cleanupPre();
            }
        };
        const cleanupPre = () => {
            window.removeEventListener("pointermove", cancelPre);
            window.removeEventListener("pointerup", onPreUp);
            window.removeEventListener("pointercancel", onPreUp);
        };
        const onPreUp = (ev) => {
            if (!matchesPre(ev)) return;
            clearTimers();
            cleanupPre();
        };
        window.addEventListener("pointermove", cancelPre);
        window.addEventListener("pointerup", onPreUp);
        window.addEventListener("pointercancel", onPreUp);
        pressTimerRef.current = setTimeout(() => {
            pressTimerRef.current = null;
            cleanupPre();
            startPointerDrag(startX, startY, card, fromColId, markDragged, pointerId);
        }, LONG_PRESS_MS);
    }, [moveDef, clearTimers, startPointerDrag]);

    const onHtmlDragStart = useCallback((e, card, fromColId) => {
        htmlDragRef.current = { card, fromColId };
        if (e.dataTransfer) {
            e.dataTransfer.effectAllowed = "move";
            try { e.dataTransfer.setData("text/plain", card.id); } catch {}
        }
    }, []);

    const onHtmlDragEnd = useCallback(() => {
        htmlDragRef.current = null;
        stopDeskAutoScroll();
        setDropColId("");
    }, [stopDeskAutoScroll]);

    const onDropCol = useCallback((e, toColId) => {
        e.preventDefault();
        stopDeskAutoScroll();
        setDropColId("");
        const dragged = htmlDragRef.current;
        htmlDragRef.current = null;
        if (dragged && dragged.fromColId !== toColId) {
            requestMove(dragged.card, dragged.fromColId, toColId);
        }
    }, [requestMove, stopDeskAutoScroll]);

    const onOpenCard = useCallback((card) => {
        if (!openView || !onOpen) return;
        const args = card.openArgs && typeof card.openArgs === "object" ? card.openArgs : { id: card.id };
        onOpen(openView, args, card.key || card.title, card);
    }, [openView, onOpen]);

    const onSelectFilter = useCallback(async (item) => {
        if (!onApplyFilterArgs || !item) return;
        const seq = filterReqSeqRef.current + 1;
        filterReqSeqRef.current = seq;
        setBusyFilterId(item.id);
        setFilterError("");
        try {
            const res = await onApplyFilterArgs(item.args || {});
            if (seq !== filterReqSeqRef.current) return;
            setBusyFilterId("");
            if (!res || !res.ok) {
                setFilterError((res && res.error) || "Could not switch filter.");
            }
        } catch (err) {
            if (seq !== filterReqSeqRef.current) return;
            setBusyFilterId("");
            setFilterError(String((err && err.message) || err));
        }
    }, [onApplyFilterArgs]);

    if (columns.length === 0) {
        return html`<p class="empty">No board columns.</p>`;
    }

    const activeCol = columns[activeColIdx] || columns[0];
    const filters = data && data.filters && typeof data.filters === "object" ? data.filters : null;
    const filterItems = filters && Array.isArray(filters.items)
        ? filters.items.filter((it) => it && it.id && it.title)
        : [];
    const saveFilterRef = filters && filters.save && filters.save.tool ? filters.save : null;
    const showFilters = filterItems.length > 0 || Boolean(saveFilterRef);
    const ghostStyle = dragState
        ? (dragState.x > (typeof window !== "undefined" ? window.innerWidth : 9999) - 130
            ? `right:${Math.max(12, window.innerWidth - dragState.x + 14)}px;top:${dragState.y - 18}px`
            : `left:${Math.max(8, dragState.x + 10)}px;top:${dragState.y - 18}px`)
        : "";

    return html`
        <div
            class="plg2-board"
            data-plugin-view-kind="board"
            data-board-layout=${wide ? "desktop" : "phone"}
            data-active-col=${wide ? "" : activeCol.id}
            data-board-dragging=${!wide && dragState ? "true" : undefined}
        >
            ${/* Stable keys keep Preact from recreating scroll containers when status banners appear. */ ""}
            ${(data.title || data.updatedAt) && html`
                <div key="meta" class="plg-prmeta">
                    ${data.title && html`<strong>${data.title}</strong>`}
                    ${data.updatedAt && html`<${PluginTime} value=${data.updatedAt} className="plg-dim" />`}
                    ${wide && moveDef && html`<span class="plg-dim">Hold ⋮⋮ or card to move</span>`}
                </div>
            `}
            ${moveStatus.done && html`<div key="move-done" class="plg2-filter-bar" role="status"><span class="plg-ok">${moveStatus.done}</span></div>`}
            ${moveStatus.error && !moveSheet && html`<div key="move-error" class="plg2-err-line" role="alert">${moveStatus.error}</div>`}

            ${showFilters && html`
                <div key="filters" class="plg2-board-filters" data-board-filters="true" role="group" aria-label="Saved filters">
                    ${filterItems.map((item) => {
                        const isBusy = busyFilterId === item.id;
                        const hasEdit = Boolean(item.active && item.edit && item.edit.tool);
                        const pill = html`
                            <button
                                key=${hasEdit ? undefined : item.id}
                                type="button"
                                class=${`plg2-filter-pill${item.active ? " on" : ""}${isBusy ? " busy" : ""}`}
                                data-board-filter=${item.id}
                                data-filter-busy=${isBusy ? "true" : "false"}
                                aria-pressed=${item.active ? "true" : "false"}
                                aria-busy=${isBusy ? "true" : "false"}
                                disabled=${Boolean(busyFilterId)}
                                onClick=${() => onSelectFilter(item)}
                            >${item.title}</button>
                        `;
                        if (!hasEdit) return pill;
                        return html`
                            <span key=${item.id} class="plg2-filter-group on">
                                ${pill}
                                <button
                                    type="button"
                                    class="plg2-filter-edit"
                                    data-board-filter-edit=${item.id}
                                    aria-label=${`Edit filter ${item.title}`}
                                    disabled=${Boolean(busyFilterId)}
                                    onClick=${() => onOpenFilterForm && onOpenFilterForm({
                                        mode: "edit",
                                        item,
                                        saveRef: item.edit,
                                        deleteRef: item.delete || null,
                                    })}
                                >${Icon.pencil()}</button>
                            </span>
                        `;
                    })}
                    ${saveFilterRef && onOpenFilterForm && html`
                        <button
                            key="__add"
                            type="button"
                            class="plg2-filter-pill plg2-filter-add"
                            data-board-filter-add="true"
                            aria-label="New filter"
                            disabled=${Boolean(busyFilterId)}
                            onClick=${() => onOpenFilterForm({
                                mode: "new",
                                item: null,
                                saveRef: saveFilterRef,
                                deleteRef: null,
                            })}
                        >${Icon.plus()}</button>
                    `}
                </div>
            `}
            ${filterError && html`<div key="filter-error" class="plg2-err-line" data-board-filter-error="true" role="alert">${filterError}</div>`}

            ${!wide && html`
                <div key="stories" class="plg2-board-stories" role="tablist" aria-label="Board columns" ref=${storiesRef}>
                    ${columns.map((col, idx) => html`
                        <button
                            key=${col.id}
                            type="button"
                            role="tab"
                            class=${`plg2-board-story${idx === activeColIdx ? " on" : ""}${dropColId === col.id ? " drop-target" : ""}`}
                            data-board-col-tab=${col.id}
                            data-tone=${col.tone || "idle"}
                            data-drop-target=${dropColId === col.id ? "true" : "false"}
                            aria-selected=${idx === activeColIdx ? "true" : "false"}
                            aria-label=${`${col.title}, ${col.cards.length}`}
                            onClick=${() => selectColumn(idx, true)}
                            onDragOver=${moveDef ? (e) => { e.preventDefault(); if (dropColId !== col.id) setDropColId(col.id); } : undefined}
                            onDrop=${moveDef ? (e) => onDropCol(e, col.id) : undefined}
                        >
                            <span class="plg2-board-ring">
                                <span class="plg2-board-count">${formatStoryCount(col.cards.length)}</span>
                            </span>
                            <span class="plg2-board-story-label">${col.title}</span>
                        </button>
                    `)}
                </div>
            `}

            ${wide ? html`
                <div
                    key="cols"
                    class=${`plg2-board-cols${panning ? " panning" : ""}`}
                    ref=${colsRef}
                    onPointerDown=${onColsPointerDown}
                    onDragOver=${moveDef ? onColsDragOver : undefined}
                    onDragLeave=${moveDef ? onColsDragLeave : undefined}
                    onDrop=${moveDef ? stopDeskAutoScroll : undefined}
                >
                    ${columns.map((col) => html`
                        <section
                            key=${col.id}
                            class=${`plg2-board-col${dropColId === col.id ? " drop-target" : ""}`}
                            data-board-drop-col=${col.id}
                            data-drop-target=${dropColId === col.id ? "true" : "false"}
                            data-tone=${col.tone || "idle"}
                            aria-label=${col.title}
                            onDragOver=${moveDef ? (e) => { e.preventDefault(); if (dropColId !== col.id) setDropColId(col.id); } : undefined}
                            onDragLeave=${moveDef ? () => { if (dropColId === col.id) setDropColId(""); } : undefined}
                            onDrop=${moveDef ? (e) => onDropCol(e, col.id) : undefined}
                        >
                            <div class="plg2-board-col-head">
                                <span class="plg2-sec-title">${col.title}</span>
                                <span class="plg-prnum">${col.cards.length}</span>
                            </div>
                            <div class="plg2-board-col-list">
                                ${col.cards.length === 0
                                    ? html`<div class="plg2-board-empty plg-dim">No cards</div>`
                                    : col.cards.map((card) => html`
                                        <${BoardCard}
                                            key=${card.id}
                                            card=${card}
                                            colId=${col.id}
                                            wide=${true}
                                            canMove=${Boolean(moveDef)}
                                            openView=${openView}
                                            snapshot=${snapshot}
                                            dragging=${Boolean(dragState && dragState.card.id === card.id)}
                                            onOpenCard=${onOpenCard}
                                            onSession=${onSession}
                                            onPointerDownCard=${onPointerDownCard}
                                            onHtmlDragStart=${onHtmlDragStart}
                                            onHtmlDragEnd=${onHtmlDragEnd}
                                        />
                                    `)}
                            </div>
                        </section>
                    `)}
                </div>
            ` : html`
                <div key="pager-wrap" class="plg2-board-pager-wrap">
                    <div
                        class="plg2-board-pager"
                        data-board-pager="true"
                        ref=${pagerRef}
                        onScroll=${onPagerScroll}
                        onPointerDown=${clearScrollTarget}
                        onTouchStart=${clearScrollTarget}
                        onWheel=${clearScrollTarget}
                    >
                        ${columns.map((col, idx) => html`
                            <section
                                key=${col.id}
                                class=${`plg2-board-col${dropColId === col.id ? " drop-target" : ""}`}
                                data-board-drop-col=${col.id}
                                data-active-pane=${idx === activeColIdx ? "true" : "false"}
                                data-drop-target=${dropColId === col.id ? "true" : "false"}
                                data-tone=${col.tone || "idle"}
                                aria-label=${col.title}
                            >
                                <div class="plg2-board-col-list">
                                    ${col.cards.length === 0
                                        ? html`<div class="plg2-board-empty plg-dim">No cards</div>`
                                        : col.cards.map((card) => html`
                                            <${BoardCard}
                                                key=${card.id}
                                                card=${card}
                                                colId=${col.id}
                                                wide=${false}
                                                canMove=${Boolean(moveDef)}
                                                openView=${openView}
                                                snapshot=${snapshot}
                                                dragging=${Boolean(dragState && dragState.card.id === card.id)}
                                                onOpenCard=${onOpenCard}
                                                onSession=${onSession}
                                                onPointerDownCard=${onPointerDownCard}
                                                onHtmlDragStart=${onHtmlDragStart}
                                                onHtmlDragEnd=${onHtmlDragEnd}
                                            />
                                        `)}
                                </div>
                            </section>
                        `)}
                    </div>
                    ${dragState && dragEdgeDir !== 0 && html`
                        <div
                            class=${`plg2-board-edge-hint ${dragEdgeDir < 0 ? "left" : "right"}`}
                            data-board-edge-hint=${dragEdgeDir < 0 ? "left" : "right"}
                            aria-hidden="true"
                        />
                    `}
                </div>
            `}

            ${dragState && html`
                <div
                    key="drag-ghost"
                    class="plg2-drag-ghost"
                    style=${ghostStyle}
                    aria-hidden="true"
                >
                    ${dragState.card.key || dragState.card.title}
                </div>
            `}

            <${BoardMoveSheet}
                key="move-sheet"
                state=${moveSheet}
                busy=${moveBusy}
                error=${moveStatus.error}
                onClose=${() => { setMoveSheet(null); setMoveStatus((s) => ({ ...s, error: "" })); }}
                onSubmit=${(merged, confirm) => {
                    if (!moveSheet) return;
                    executeMove(moveSheet.tool, merged, confirm, moveSheet);
                }}
            />
        </div>
    `;
}
