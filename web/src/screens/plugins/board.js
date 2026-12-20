// Generic renderer for plugin "board" views (desktop columns, phone swipe tabs,
// long-press drag-and-drop, and move-transition Sheet only when required fields are missing).
import { useCallback, useEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { Sheet } from "../../ui/sheet.js";
import { useWide } from "../../ui/wide.js";
import {
    SchemaInput,
    coerceFieldValue,
    editableFields,
    effectiveSchemaForArgs,
    fieldLabel,
    findActionSpec,
    isMissingValue,
    matchSessionByBranch,
    missingRequiredFields,
} from "./actionform.js";
import { PluginTime } from "./time.js";

const LONG_PRESS_MS = 280;
const EDGE_HOLD_MS = 450;
const EDGE_PX = 42;
const SWIPE_MIN_PX = 48;

function BoardMoveSheet({ state, onClose, onSubmit, busy, error }) {
    const [values, setValues] = useState({});
    const [confirmText, setConfirmText] = useState("");
    const [localError, setLocalError] = useState("");

    useEffect(() => {
        if (!state) return;
        const init = {};
        for (const f of state.fields) {
            init[f.key] = f.prop && f.prop.type === "boolean"
                ? Boolean(state.baseArgs[f.key])
                : (state.baseArgs[f.key] ?? "");
        }
        setValues(init);
        setConfirmText("");
        setLocalError("");
    }, [state]);

    if (!state) {
        return html`<${Sheet} open=${false} onClose=${onClose} label="Move issue"><div /><//>`;
    }

    const title = `Move ${state.card.key || state.card.title} → ${state.toCol.title}`;
    const confirmTarget = (state.actionSpec && state.actionSpec.title) || state.tool;

    const handleSubmit = (e) => {
        if (e && typeof e.preventDefault === "function") e.preventDefault();
        if (busy) return;
        const merged = { ...state.baseArgs };
        for (const f of state.fields) {
            const val = values[f.key];
            if (f.required && isMissingValue(val)) {
                setLocalError(`Fill required field "${fieldLabel(f.key, f.prop)}".`);
                return;
            }
            if (!isMissingValue(val) || (f.prop && f.prop.type === "boolean")) {
                merged[f.key] = coerceFieldValue(f.prop, val);
            }
        }
        const trimmedConfirm = confirmText.trim();
        if (state.isDanger && trimmedConfirm !== confirmTarget && trimmedConfirm !== state.tool) {
            setLocalError(`Type "${confirmTarget}" or "${state.tool}" to confirm.`);
            return;
        }
        setLocalError("");
        onSubmit(merged, state.isDanger ? trimmedConfirm : "");
    };

    const shownErr = localError || error;

    return html`
        <${Sheet} open=${true} onClose=${onClose} label=${title}>
            <form class="plg2-sheet-form" data-board-move-sheet="true" onSubmit=${handleSubmit}>
                <div class="plg2-sheet-head">
                    <h3 class="plg2-sheet-title">${title}</h3>
                    <div class="plg-dim">
                        Required fields for action <code>${state.tool}</code>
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
                            setValues((prev) => ({ ...prev, [k]: v }));
                            if (localError) setLocalError("");
                        }}
                    />
                `)}
                ${state.isDanger && html`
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
            draggable=${canMove ? "true" : "false"}
            onDragStart=${canMove ? (e) => onHtmlDragStart(e, card, colId) : undefined}
            onDragEnd=${canMove ? onHtmlDragEnd : undefined}
            onPointerDown=${(e) => {
                suppressClickRef.current = false;
                if (canMove) onPointerDownCard(e, card, colId, () => { suppressClickRef.current = true; });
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
                ${canMove && html`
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
}) {
    const wide = useWide();
    const columns = Array.isArray(data && data.columns) ? data.columns : [];
    const moveDef = data && data.move && data.move.tool ? data.move : null;
    const openView = viewDef && viewDef.open ? viewDef.open : "";

    const [activeColIdx, setActiveColIdx] = useState(0);
    const [dragState, setDragState] = useState(null);
    const [dropColId, setDropColId] = useState("");
    const [moveSheet, setMoveSheet] = useState(null);
    const [moveBusy, setMoveBusy] = useState(false);
    const [moveStatus, setMoveStatus] = useState({ error: "", done: "" });

    const columnsRef = useRef(columns);
    columnsRef.current = columns;
    const wideRef = useRef(wide);
    wideRef.current = wide;
    const activeIdxRef = useRef(activeColIdx);
    activeIdxRef.current = activeColIdx;
    const dragRef = useRef(null);
    const pressTimerRef = useRef(null);
    const edgeTimerRef = useRef(null);
    const edgeDirRef = useRef(0);
    const htmlDragRef = useRef(null);
    const swipeRef = useRef(null);

    useEffect(() => {
        if (activeColIdx >= columns.length && columns.length > 0) {
            setActiveColIdx(0);
        }
    }, [columns.length, activeColIdx]);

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
    }, []);

    useEffect(() => clearTimers, [clearTimers]);

    const executeMove = useCallback(async (tool, args, confirm = "") => {
        setMoveBusy(true);
        setMoveStatus({ error: "", done: "" });
        try {
            const res = await runAction(instance, tool, args, confirm ? { confirm } : {});
            if (!res || !res.ok) {
                setMoveStatus({ error: (res && res.error) || "Move failed.", done: "" });
                setMoveBusy(false);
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
        if (missing.length === 0 && !isDanger) {
            executeMove(moveDef.tool, baseArgs);
            return;
        }
        setMoveStatus({ error: "", done: "" });
        setMoveSheet({
            card,
            fromCol,
            toCol,
            tool: moveDef.tool,
            baseArgs,
            actionSpec,
            isDanger,
            fields: editableFields(effSchema, baseArgs, missing),
        });
    }, [moveDef, actionSchemas, manifestActions, executeMove]);

    const findTargetColumn = (clientX, clientY) => {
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

    const startPointerDrag = useCallback((clientX, clientY, card, fromColId, markDragged) => {
        markDragged();
        const active = { card, fromColId, x: clientX, y: clientY, dropColId: "" };
        dragRef.current = active;
        setDragState({ card, fromColId, x: clientX, y: clientY });
        setDropColId("");

        const onMove = (ev) => {
            const cur = dragRef.current;
            if (!cur) return;
            cur.x = ev.clientX;
            cur.y = ev.clientY;
            const target = findTargetColumn(ev.clientX, ev.clientY);
            if (target !== cur.dropColId) {
                cur.dropColId = target;
                setDropColId(target);
            }
            setDragState({ card: cur.card, fromColId: cur.fromColId, x: ev.clientX, y: ev.clientY });

            if (!wideRef.current && columnsRef.current.length > 1) {
                let dir = 0;
                if (ev.clientX < EDGE_PX) dir = -1;
                else if (ev.clientX > window.innerWidth - EDGE_PX) dir = 1;
                if (dir !== edgeDirRef.current) {
                    if (edgeTimerRef.current) {
                        clearTimeout(edgeTimerRef.current);
                        edgeTimerRef.current = null;
                    }
                    edgeDirRef.current = dir;
                    if (dir !== 0) {
                        edgeTimerRef.current = setTimeout(() => {
                            const max = columnsRef.current.length - 1;
                            const nextIdx = Math.min(max, Math.max(0, activeIdxRef.current + dir));
                            if (nextIdx !== activeIdxRef.current) {
                                setActiveColIdx(nextIdx);
                                const switchedId = columnsRef.current[nextIdx].id;
                                if (dragRef.current) {
                                    dragRef.current.dropColId = switchedId;
                                    setDropColId(switchedId);
                                }
                            }
                            edgeDirRef.current = 0;
                            edgeTimerRef.current = null;
                        }, EDGE_HOLD_MS);
                    }
                }
            }
        };

        const finish = (ev, cancelled) => {
            window.removeEventListener("pointermove", onMove);
            window.removeEventListener("pointerup", onUp);
            window.removeEventListener("pointercancel", onCancel);
            clearTimers();
            const cur = dragRef.current;
            dragRef.current = null;
            setDragState(null);
            setDropColId("");
            if (cancelled || !cur) return;
            const hit = findTargetColumn(ev.clientX, ev.clientY) || cur.dropColId;
            if (hit && hit !== cur.fromColId) {
                requestMove(cur.card, cur.fromColId, hit);
            }
        };
        const onUp = (ev) => finish(ev, false);
        const onCancel = (ev) => finish(ev, true);

        window.addEventListener("pointermove", onMove);
        window.addEventListener("pointerup", onUp);
        window.addEventListener("pointercancel", onCancel);
    }, [clearTimers, requestMove]);

    const onPointerDownCard = useCallback((e, card, fromColId, markDragged) => {
        if (!moveDef || (e.button !== undefined && e.button !== 0)) return;
        const onHandle = Boolean(e.target.closest?.("[data-board-drag-handle]"));
        const startX = e.clientX;
        const startY = e.clientY;
        if (onHandle) {
            e.preventDefault();
            e.stopPropagation();
            startPointerDrag(startX, startY, card, fromColId, markDragged);
            return;
        }
        clearTimers();
        const cancelPre = (ev) => {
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
        const onPreUp = () => {
            clearTimers();
            cleanupPre();
        };
        window.addEventListener("pointermove", cancelPre);
        window.addEventListener("pointerup", onPreUp);
        window.addEventListener("pointercancel", onPreUp);
        pressTimerRef.current = setTimeout(() => {
            pressTimerRef.current = null;
            cleanupPre();
            startPointerDrag(startX, startY, card, fromColId, markDragged);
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
        setDropColId("");
    }, []);

    const onDropCol = useCallback((e, toColId) => {
        e.preventDefault();
        setDropColId("");
        const dragged = htmlDragRef.current;
        htmlDragRef.current = null;
        if (dragged && dragged.fromColId !== toColId) {
            requestMove(dragged.card, dragged.fromColId, toColId);
        }
    }, [requestMove]);

    const onOpenCard = useCallback((card) => {
        if (!openView || !onOpen) return;
        const args = card.openArgs && typeof card.openArgs === "object" ? card.openArgs : { id: card.id };
        onOpen(openView, args, card.key || card.title, card);
    }, [openView, onOpen]);

    const onSwipeStart = (e) => {
        if (wide || dragRef.current) return;
        if (e.target.closest?.("[data-board-drag-handle]")) return;
        swipeRef.current = { x: e.clientX, y: e.clientY };
    };

    const onSwipeEnd = (e) => {
        if (wide || dragRef.current || !swipeRef.current) {
            swipeRef.current = null;
            return;
        }
        const dx = e.clientX - swipeRef.current.x;
        const dy = e.clientY - swipeRef.current.y;
        swipeRef.current = null;
        if (Math.abs(dx) < SWIPE_MIN_PX || Math.abs(dx) <= Math.abs(dy)) return;
        const max = columns.length - 1;
        if (dx < 0 && activeColIdx < max) setActiveColIdx(activeColIdx + 1);
        else if (dx > 0 && activeColIdx > 0) setActiveColIdx(activeColIdx - 1);
    };

    if (columns.length === 0) {
        return html`<p class="empty">No board columns.</p>`;
    }

    const activeCol = columns[activeColIdx] || columns[0];

    return html`
        <div
            class="plg2-board"
            data-plugin-view-kind="board"
            data-board-layout=${wide ? "desktop" : "phone"}
            data-active-col=${wide ? "" : activeCol.id}
        >
            ${(data.title || data.updatedAt) && html`
                <div class="plg-prmeta">
                    ${data.title && html`<strong>${data.title}</strong>`}
                    ${data.updatedAt && html`<${PluginTime} value=${data.updatedAt} className="plg-dim" />`}
                    ${moveDef && html`<span class="plg-dim">Hold ⋮⋮ or card to move</span>`}
                </div>
            `}
            ${moveStatus.done && html`<div class="plg2-filter-bar" role="status"><span class="plg-ok">${moveStatus.done}</span></div>`}
            ${moveStatus.error && !moveSheet && html`<div class="plg2-err-line" role="alert">${moveStatus.error}</div>`}

            ${!wide && html`
                <div class="plg2-board-tabs" role="tablist" aria-label="Board columns">
                    ${columns.map((col, idx) => html`
                        <button
                            key=${col.id}
                            type="button"
                            role="tab"
                            class=${`plg2-board-tab${idx === activeColIdx ? " on" : ""}${dropColId === col.id ? " drop-target" : ""}`}
                            data-board-col-tab=${col.id}
                            data-drop-target=${dropColId === col.id ? "true" : "false"}
                            aria-selected=${idx === activeColIdx ? "true" : "false"}
                            onClick=${() => setActiveColIdx(idx)}
                            onDragOver=${moveDef ? (e) => { e.preventDefault(); if (dropColId !== col.id) setDropColId(col.id); } : undefined}
                            onDrop=${moveDef ? (e) => onDropCol(e, col.id) : undefined}
                        >
                            <span>${col.title}</span>
                            <span class="plg-prnum">${col.cards.length}</span>
                        </button>
                    `)}
                </div>
                <div class="plg2-board-nav">
                    <button
                        type="button"
                        class="plg-btn-sm ghost"
                        disabled=${activeColIdx === 0}
                        onClick=${() => setActiveColIdx(Math.max(0, activeColIdx - 1))}
                    >${activeColIdx > 0 ? `‹ ${columns[activeColIdx - 1].title}` : "‹"}</button>
                    <div class="plg2-board-dots" aria-hidden="true">
                        ${columns.map((col, idx) => html`<span key=${col.id} class=${idx === activeColIdx ? "on" : ""}></span>`)}
                    </div>
                    <button
                        type="button"
                        class="plg-btn-sm ghost"
                        disabled=${activeColIdx >= columns.length - 1}
                        onClick=${() => setActiveColIdx(Math.min(columns.length - 1, activeColIdx + 1))}
                    >${activeColIdx < columns.length - 1 ? `${columns[activeColIdx + 1].title} ›` : "›"}</button>
                </div>
            `}

            <div
                class=${wide ? "plg2-board-cols" : "plg2-board-single"}
                onPointerDown=${onSwipeStart}
                onPointerUp=${onSwipeEnd}
            >
                ${(wide ? columns : [activeCol]).map((col) => html`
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

            ${dragState && html`
                <div
                    class="plg2-drag-ghost"
                    style=${`left:${dragState.x + 10}px;top:${dragState.y - 18}px`}
                    aria-hidden="true"
                >
                    ${dragState.card.key || dragState.card.title}
                </div>
            `}

            <${BoardMoveSheet}
                state=${moveSheet}
                busy=${moveBusy}
                error=${moveStatus.error}
                onClose=${() => { setMoveSheet(null); setMoveStatus((s) => ({ ...s, error: "" })); }}
                onSubmit=${(merged, confirm) => {
                    if (!moveSheet) return;
                    executeMove(moveSheet.tool, merged, confirm);
                }}
            />
        </div>
    `;
}
