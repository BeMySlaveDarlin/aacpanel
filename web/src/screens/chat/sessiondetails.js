// Session details card opened from the conversation header person mark.
// Renders the same body inside a phone Sheet and a desktop Popover: role,
// parent and children, active step with current task, editable checklist, and
// session facts tiles.

import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { ContextBar } from "../../ui/bar.js";
import { useAction } from "../../actions/gate.js";
import { knows } from "../../exec.js";
import { isAgy, isCodex, shownName } from "../../agent.js";
import { sessionAccount } from "../../accounts.js";
import { isRemote, nodeOf, stripKey } from "../../nodes.js";
import { ago, alarmTime, bytes, share, tokens } from "../../format.js";
import { openedBy } from "../sessions/kin.js";
import { PAUSE_NO_END, inText, shortText, stateOf as cardState, timeOf, workOf } from "../sessions/state.js";
import { useRowDrag } from "../profiles/kit.js";
import { clockOf } from "./checklist.js";
import { modelTitle, whereOf } from "./head.js";
import { effortName, modeName } from "./picker.js";
import { roleWhy } from "./role.js";
import { LinkContext } from "../../links.js";

const MARK_DEBOUNCE_MS = 1000;
const HOLD_TIMEOUT_MS = 10000;
const MAX_ITEMS = 40;
const MAX_TEXT = 200;

const NEXT_STATUS = {
    pending: "active",
    active: "done",
    done: "pending",
    dropped: "pending",
};

// SessionMark is the clickable person icon in the conversation header.
export function SessionMark({ tone, word, say, open = false, onOpen, buttonRef = null }) {
    const label = word ? `${word}: who this session is` : "who this session is";
    return html`
        <button class="sesmark" type="button" ref=${buttonRef} data-tone=${tone || ""}
                aria-haspopup="dialog" aria-expanded=${open ? "true" : "false"}
                aria-label=${label} title=${say || word || ""}
                onClick=${onOpen}>${Icon.person()}</button>
    `;
}

// useEscape intercepts Escape in capture phase while an inline editor is open
// so Escape closes only that field rather than the enclosing Popover or Sheet.
function useEscape(active, fn) {
    const fnRef = useRef(fn);
    fnRef.current = fn;
    useEffect(() => {
        if (!active) return undefined;
        const onKey = (e) => {
            if (e.key !== "Escape" || e.isComposing) return;
            e.preventDefault();
            e.stopPropagation();
            fnRef.current();
        };
        window.addEventListener("keydown", onKey, true);
        return () => window.removeEventListener("keydown", onKey, true);
    }, [active]);
}

function countOf(items) {
    const done = items.filter((s) => s.status === "done" || s.status === "dropped").length;
    const at = items.findIndex((s) => s.status === "active");
    return {
        n: Math.min(items.length, done + 1),
        total: items.length,
        at,
        active: at < 0 ? null : items[at],
    };
}

function stepsOf(items) {
    return (Array.isArray(items) ? items : []).map((it) => ({ text: it.text, status: it.status }));
}

function stepsSig(items) {
    return JSON.stringify(stepsOf(items));
}

function stepLen(text) {
    return [...String(text || "")].length;
}

function oneLine(text) {
    return String(text || "").trim().split(/\s+/).filter(Boolean).join(" ");
}

function applyMark(items, mark) {
    if (!mark) return items;
    const idx = items.findIndex((it) => it.text === mark.text && it.status === mark.was);
    if (idx < 0) return items;
    return items.map((it, i) => {
        if (i === idx) return { ...it, status: mark.status };
        if (mark.status === "active" && it.status === "active") return { ...it, status: "pending", since: "" };
        return it;
    });
}

function withSince(clean, prev) {
    const byKey = new Map();
    for (const it of prev || []) {
        const k = `${it.status}\x00${it.text}`;
        if (!byKey.has(k) && it.since) byKey.set(k, it.since);
    }
    return clean.map((it) => {
        const since = byKey.get(`${it.status}\x00${it.text}`);
        return since ? { ...it, since } : { ...it };
    });
}

function activeStepText(items) {
    const found = (items || []).find((it) => it.status === "active");
    return found ? found.text : "";
}

// useSessionCard keeps card state inside Conversation so drafts, inline fields,
// folds and optimistic list updates survive stream redraws and close/reopen.
export function useSessionCard({ name, id, live, checklist, open, exec }) {
    const run = useAction();
    const remote = isRemote(name);
    const serverItems = useMemo(
        () => (checklist && Array.isArray(checklist.items) ? checklist.items : []),
        [checklist],
    );
    const serverSig = useMemo(() => stepsSig(serverItems), [serverItems]);

    const [draft, setDraft] = useState(null);
    const [saving, setSaving] = useState(false);
    const [adding, setAdding] = useState(false);
    const [addText, setAddText] = useState("");
    const [addBusy, setAddBusy] = useState(false);
    const [roleOpen, setRoleOpen] = useState(false);
    const [kidsOpen, setKidsOpen] = useState(false);
    const [pastOpen, setPastOpen] = useState(false);
    const [moreOpen, setMoreOpen] = useState(false);
    const [pendingMark, setPendingMark] = useState(null);
    const [held, setHeld] = useState(null);
    const [task, setTask] = useState(null);

    const markTimerRef = useRef(null);
    const holdTimerRef = useRef(null);
    const pendingRef = useRef(null);
    const heldRef = useRef(null);
    const seqRef = useRef(0);
    const inFlightRef = useRef(0);
    const chainRef = useRef(Promise.resolve());
    const serverItemsRef = useRef(serverItems);
    const serverSigRef = useRef(serverSig);
    const nameRef = useRef(name);
    const wasOpenRef = useRef(open);
    const savingRef = useRef(false);
    const runRef = useRef(run);
    runRef.current = run;
    nameRef.current = name;
    savingRef.current = saving;
    serverItemsRef.current = serverItems;
    serverSigRef.current = serverSig;

    const clearMarkTimer = () => {
        if (markTimerRef.current) {
            clearTimeout(markTimerRef.current);
            markTimerRef.current = null;
        }
    };
    const clearHoldTimer = () => {
        if (holdTimerRef.current) {
            clearTimeout(holdTimerRef.current);
            holdTimerRef.current = null;
        }
    };

    const setHeldState = useCallback((next) => {
        clearHoldTimer();
        heldRef.current = next;
        setHeld(next);
        if (next) {
            const seq = next.seq;
            holdTimerRef.current = setTimeout(() => {
                if (heldRef.current && heldRef.current.seq === seq) {
                    heldRef.current = null;
                    setHeld(null);
                }
            }, HOLD_TIMEOUT_MS);
        }
    }, []);

    const hold = useCallback((items, fromSig) => {
        const seq = ++seqRef.current;
        const next = { items, fromSig, targetSig: stepsSig(items), seq };
        setHeldState(next);
        return next;
    }, [setHeldState]);

    // Clear the optimistic overlay once the stream catches up with it, or with
    // another list once no action is still in flight.
    useEffect(() => {
        const cur = heldRef.current;
        if (cur && (serverSig === cur.targetSig || (inFlightRef.current === 0 && serverSig !== cur.fromSig))) {
            setHeldState(null);
        }
    }, [serverSig, setHeldState]);

    // Track whether the stream list actually changed compared to the draft base.
    // Merely clearing `edited` on a tool read keeps the same serverSig (no clash).
    useEffect(() => {
        setDraft((d) => {
            if (!d || savingRef.current) return d;
            if (serverSig === d.baseSig) {
                return d.seenBase ? d : { ...d, seenBase: true };
            }
            if ((d.seenBase || serverSig !== d.openedServerSig) && !d.clash) {
                return { ...d, clash: true };
            }
            return d;
        });
    }, [serverSig]);

    const flushMark = useCallback(() => {
        const cur = pendingRef.current;
        if (!cur) return Promise.resolve();
        clearMarkTimer();
        pendingRef.current = null;
        setPendingMark(null);

        const base = heldRef.current ? heldRef.current.items : serverItemsRef.current;
        const rollback = base;
        const fromSig = heldRef.current ? heldRef.current.fromSig : serverSigRef.current;
        const entry = hold(applyMark(base, cur), fromSig);
        inFlightRef.current += 1;

        const job = chainRef.current.catch(() => {}).then(async () => {
            let result;
            try {
                result = await runRef.current("session.checklist", cur.target, {
                    op: "mark",
                    text: cur.text,
                    was: cur.was,
                    status: cur.status,
                });
            } finally {
                inFlightRef.current = Math.max(0, inFlightRef.current - 1);
            }
            if (!result || !result.ok) {
                if (heldRef.current && heldRef.current.seq === entry.seq) {
                    if (stepsSig(rollback) === serverSigRef.current) setHeldState(null);
                    else hold(rollback, serverSigRef.current);
                }
                return result;
            }
            if (heldRef.current) {
                if (serverSigRef.current === heldRef.current.targetSig) {
                    setHeldState(null);
                } else if (inFlightRef.current === 0) {
                    heldRef.current = { ...heldRef.current, fromSig: serverSigRef.current };
                }
            }
            return result;
        });
        chainRef.current = job;
        return job;
    }, [hold, setHeldState]);

    // Flush any debounced tick when the card closes.
    useEffect(() => {
        if (wasOpenRef.current && !open && pendingRef.current) {
            flushMark();
        }
        wasOpenRef.current = open;
    }, [open, flushMark]);

    // Reset all session-scoped state when switching conversations, flushing any pending tick first.
    useEffect(() => {
        setPendingMark(null);
        setHeldState(null);
        setDraft(null);
        setSaving(false);
        setAdding(false);
        setAddText("");
        setAddBusy(false);
        setRoleOpen(false);
        setKidsOpen(false);
        setPastOpen(false);
        setMoreOpen(false);
        setTask(null);
        return () => {
            if (pendingRef.current) flushMark();
        };
    }, [name, id, flushMark, setHeldState]);

    useEffect(() => () => {
        clearMarkTimer();
        clearHoldTimer();
    }, []);

    // Fetch current task on open and whenever the active step changes. Never for remote sessions.
    const activeText = activeStepText(serverItems);
    const livePresent = Boolean(live);
    useEffect(() => {
        if (!open || !livePresent || remote) return undefined;
        let alive = true;
        fetch(`/api/session/task?name=${encodeURIComponent(name)}`, { credentials: "same-origin" })
            .then((r) => (r.ok ? r.json() : null))
            .then((body) => {
                if (alive) setTask((body && body.task) || null);
            })
            .catch(() => {
                if (alive) setTask(null);
            });
        return () => { alive = false; };
    }, [open, livePresent, remote, name, activeText]);

    const cycleStep = useCallback((step) => {
        const cur = pendingRef.current;
        if (cur && cur.text !== step.text) {
            flushMark();
        }
        const active = pendingRef.current;
        if (active && active.text === step.text) {
            const next = NEXT_STATUS[active.status] || "pending";
            clearMarkTimer();
            if (next === active.was) {
                pendingRef.current = null;
                setPendingMark(null);
                return;
            }
            const updated = { ...active, status: next };
            pendingRef.current = updated;
            setPendingMark(updated);
            markTimerRef.current = setTimeout(() => { flushMark(); }, MARK_DEBOUNCE_MS);
            return;
        }
        const next = NEXT_STATUS[step.status] || "pending";
        const created = { target: name, text: step.text, was: step.status, status: next };
        pendingRef.current = created;
        setPendingMark(created);
        markTimerRef.current = setTimeout(() => { flushMark(); }, MARK_DEBOUNCE_MS);
    }, [name, flushMark]);

    const submitAdd = useCallback(async (rawText) => {
        const text = oneLine(rawText);
        if (!text || stepLen(text) > MAX_TEXT || addBusy) return false;
        setAddBusy(true);
        if (pendingRef.current) await flushMark();
        const result = await runRef.current("session.checklist", nameRef.current, { op: "add", text });
        setAddBusy(false);
        if (result && result.ok) {
            const base = heldRef.current ? heldRef.current.items : serverItemsRef.current;
            hold([...base, { text, status: "pending" }], serverSigRef.current);
            // The new step stands last: a folded tail would hide it.
            setMoreOpen(true);
            setAddText("");
            setAdding(false);
            return true;
        }
        return false;
    }, [addBusy, flushMark, hold]);

    const baseItems = useMemo(() => {
        const base = held ? held.items : serverItems;
        return applyMark(base, pendingMark);
    }, [held, serverItems, pendingMark]);

    const openEdit = useCallback(() => {
        let base = heldRef.current ? heldRef.current.items : serverItemsRef.current;
        if (pendingRef.current) {
            base = applyMark(base, pendingRef.current);
            flushMark();
        }
        setAdding(false);
        setAddText("");
        const baseSteps = stepsOf(base);
        const baseSig = JSON.stringify(baseSteps);
        setDraft({
            base: baseSteps,
            baseSig,
            openedServerSig: serverSigRef.current,
            seenBase: serverSigRef.current === baseSig,
            items: base.map((it, i) => ({ id: i + 1, text: it.text, status: it.status })),
            nextId: base.length + 1,
            editId: 0,
            clash: false,
        });
    }, [flushMark]);

    const cancelEdit = useCallback(() => setDraft(null), []);

    const saveDraft = useCallback(async (useLatestBase = false) => {
        if (!draft || savingRef.current) return false;
        const clean = [];
        for (const it of draft.items) {
            const text = oneLine(it.text);
            if (!text) continue;
            if (stepLen(text) > MAX_TEXT) return false;
            clean.push({ text, status: it.status });
        }
        setSaving(true);
        await chainRef.current.catch(() => {});
        const from = useLatestBase ? stepsOf(serverItemsRef.current) : draft.base;
        const prevShown = heldRef.current ? heldRef.current.items : serverItemsRef.current;
        const result = await runRef.current("session.checklist", nameRef.current, {
            op: "keep",
            from,
            items: clean,
        });
        setSaving(false);
        if (result && result.ok) {
            hold(withSince(clean, prevShown), serverSigRef.current);
            setDraft(null);
            return true;
        }
        return false;
    }, [draft, hold]);

    const canEditList = Boolean(live) && !remote && !live.sleeping && !(checklist && checklist.native) && knows(exec, "session.checklist");

    return {
        draft,
        setDraft,
        saving,
        adding,
        setAdding,
        addText,
        setAddText,
        addBusy,
        roleOpen,
        setRoleOpen,
        kidsOpen,
        setKidsOpen,
        pastOpen,
        setPastOpen,
        moreOpen,
        setMoreOpen,
        task,
        baseItems,
        canEditList,
        cycleStep,
        flushMark,
        submitAdd,
        openEdit,
        cancelEdit,
        saveDraft,
        takeLatest: () => {
            setHeldState(null);
            setDraft(null);
        },
    };
}

function RoleBlock({ text, open, onToggle }) {
    const ref = useRef(null);
    const [overflows, setOverflows] = useState(false);

    useLayoutEffect(() => {
        const el = ref.current;
        if (!el || open) return;
        const measure = () => setOverflows(el.scrollHeight > el.clientHeight + 2);
        measure();
        if (typeof ResizeObserver !== "function") return undefined;
        const ro = new ResizeObserver(measure);
        ro.observe(el);
        return () => ro.disconnect();
    }, [text, open]);

    return html`
        <button ref=${ref} class=${`sescard-role${open ? " open" : ""}`} type="button"
                aria-expanded=${open ? "true" : "false"} onClick=${onToggle}>
            ${!open && overflows && html`<span class="sescard-more">more</span>`}${text}${open && html` <span class="sescard-more">less</span>`}
        </button>
    `;
}

function Tick({ s, onClick, disabled = false }) {
    return html`
        <button class="sescard-tick" type="button" disabled=${disabled}
                aria-label=${`${s.status}: ${s.text}`} onClick=${onClick}>
            <span class="ckmark">${s.status === "done" ? Icon.check() : s.status === "dropped" ? Icon.close() : ""}</span>
        </button>
    `;
}

function Cross({ s, onClick }) {
    const dropped = s.status === "dropped";
    return html`
        <button class="sescard-act" type="button"
                aria-label=${dropped ? "remove from the list" : "drop the step"}
                title=${dropped ? "Remove from the list" : "Drop the step"}
                onClick=${onClick}>${dropped ? Icon.trash() : Icon.close()}</button>
    `;
}

function AddField({ value, busy, onInput, onSubmit, onCancel }) {
    const inputRef = useRef(null);
    useLayoutEffect(() => {
        if (inputRef.current) inputRef.current.focus();
    }, []);
    useEscape(true, onCancel);
    const len = stepLen(value);
    const ready = oneLine(value).length > 0 && len <= MAX_TEXT && !busy;
    const onKey = (e) => {
        if (e.isComposing || e.key !== "Enter" || e.shiftKey) return;
        e.preventDefault();
        e.stopPropagation();
        if (ready) onSubmit(value);
    };
    return html`
        <div class="sescard-addbox">
            <div class="sescard-field">
                <textarea ref=${inputRef} rows="1" aria-label="new step text" placeholder="Describe the next step"
                          value=${value} disabled=${busy} onInput=${(e) => onInput(e.currentTarget.value)}
                          onKeyDown=${onKey}></textarea>
                <div class="sescard-fieldfoot">
                    <span class=${len > MAX_TEXT ? "stpwarn" : ""}>${len} / ${MAX_TEXT}</span>
                    <button class="btn" type="button" disabled=${busy} onClick=${onCancel}>Cancel</button>
                    <button class="btn primary" type="button" disabled=${!ready} onClick=${() => onSubmit(value)}>
                        ${busy ? "Adding…" : "Add"}
                    </button>
                </div>
            </div>
        </div>
    `;
}

function DraftEditor({ card, saving }) {
    const { draft, setDraft, saveDraft, cancelEdit, takeLatest } = card;
    const [addDraft, setAddDraft] = useState(false);
    const [newText, setNewText] = useState("");
    const editRef = useRef(null);

    useLayoutEffect(() => {
        if (draft.editId > 0 && editRef.current) {
            editRef.current.focus();
        }
    }, [draft.editId]);

    const closeStepEdit = useCallback(() => setDraft((d) => (d ? { ...d, editId: 0 } : d)), [setDraft]);
    useEscape(draft.editId > 0 && !addDraft, closeStepEdit);

    const reorderDraft = useCallback((ids) => {
        setDraft((d) => {
            if (!d) return d;
            const byId = new Map(d.items.map((it) => [it.id, it]));
            return { ...d, items: ids.map((k) => byId.get(k)).filter(Boolean) };
        });
    }, [setDraft]);

    const { dragging, bindRow, handleProps, rowStyle } = useRowDrag({
        order: draft.items.map((it) => it.id),
        onOrder: reorderDraft,
    });

    const overLimit = draft.items.some((it) => stepLen(it.text) > MAX_TEXT);
    const invalid = overLimit || draft.items.some((it) => oneLine(it.text).length === 0);

    const cycleDraft = (id) => {
        setDraft((d) => {
            if (!d) return d;
            const target = d.items.find((it) => it.id === id);
            if (!target) return d;
            const next = NEXT_STATUS[target.status] || "pending";
            return {
                ...d,
                items: d.items.map((it) => {
                    if (it.id === id) return { ...it, status: next };
                    if (next === "active" && it.status === "active") return { ...it, status: "pending" };
                    return it;
                }),
            };
        });
    };

    const crossDraft = (id) => {
        setDraft((d) => {
            if (!d) return d;
            const target = d.items.find((it) => it.id === id);
            if (!target) return d;
            if (target.status === "dropped") {
                return {
                    ...d,
                    editId: d.editId === id ? 0 : d.editId,
                    items: d.items.filter((it) => it.id !== id),
                };
            }
            return {
                ...d,
                items: d.items.map((it) => (it.id === id ? { ...it, status: "dropped" } : it)),
            };
        });
    };

    const appendDraft = (raw) => {
        const text = oneLine(raw);
        if (!text || stepLen(text) > MAX_TEXT) return;
        setDraft((d) => {
            if (!d || d.items.length >= MAX_ITEMS) return d;
            return {
                ...d,
                nextId: d.nextId + 1,
                items: [...d.items, { id: d.nextId, text, status: "pending" }],
            };
        });
        setNewText("");
        setAddDraft(false);
    };

    return html`
        <div class="sescard editing">
            <div class="sescard-listhead">
                <b>Checklist</b>
                <button class="btn" type="button" disabled=${saving} onClick=${cancelEdit}>Cancel</button>
                <button class="btn primary" type="button" disabled=${saving || invalid || draft.clash}
                        onClick=${() => saveDraft(false)}>${saving ? "Saving…" : "Save"}</button>
            </div>
            ${draft.clash && html`
                <div class="sescard-clash" role="alert">
                    <span>The session sent its own list meanwhile</span>
                    <button class="btn" type="button" disabled=${saving} onClick=${takeLatest}>Take it</button>
                    <button class="btn primary" type="button" disabled=${saving || invalid}
                            onClick=${() => saveDraft(true)}>Save mine</button>
                </div>
            `}
            <ol class="sescard-steps">
                ${draft.items.map((s) => html`
                    <li key=${s.id} ref=${bindRow(s.id)}
                        class=${`sescard-step ckitem s-${s.status}${s.status === "active" ? " now" : ""}`}
                        data-dragging=${dragging === s.id ? "1" : "0"}
                        style=${rowStyle(s.id)}>
                        <button class="pzhandle" type="button" aria-label="move the step" ...${handleProps(s.id)}>
                            <span></span><span></span><span></span>
                        </button>
                        <${Tick} s=${s} disabled=${saving} onClick=${() => cycleDraft(s.id)} />
                        ${draft.editId === s.id
                            ? html`
                                <div class="sescard-field">
                                    <textarea ref=${editRef} rows="1" aria-label="the text of the step"
                                              value=${s.text} disabled=${saving}
                                              onInput=${(e) => {
                                                  const v = e.currentTarget.value;
                                                  setDraft((d) => (d ? { ...d, items: d.items.map((it) => (it.id === s.id ? { ...it, text: v } : it)) } : d));
                                              }}
                                              onKeyDown=${(e) => {
                                                  if (e.isComposing || e.key !== "Enter" || e.shiftKey) return;
                                                  e.preventDefault();
                                                  e.stopPropagation();
                                                  closeStepEdit();
                                              }}></textarea>
                                    <div class="sescard-fieldfoot">
                                        <span class=${stepLen(s.text) > MAX_TEXT ? "stpwarn" : ""}>${stepLen(s.text)} / ${MAX_TEXT}</span>
                                    </div>
                                </div>`
                            : html`<button class="cktext" type="button"
                                           onClick=${() => setDraft((d) => (d ? { ...d, editId: s.id } : d))}>${s.text}</button>`}
                        <${Cross} s=${s} onClick=${() => crossDraft(s.id)} />
                    </li>
                `)}
            </ol>
            ${addDraft
                ? html`<${AddField} value=${newText} busy=${false} onInput=${setNewText}
                                    onSubmit=${appendDraft} onCancel=${() => { setAddDraft(false); setNewText(""); }} />`
                : draft.items.length < MAX_ITEMS && html`
                    <button class="sescard-add" type="button" onClick=${() => setAddDraft(true)}>
                        <i>${Icon.plus()}</i>Add a step
                    </button>`}
        </div>
    `;
}

function factsOf({ live, archive, snapshot, name, remote }) {
    const row = live || archive;
    if (!row) return null;
    const limits = (snapshot && snapshot.limits) || null;
    const profiles = (snapshot && snapshot.profileMap) || [];
    const st = live ? cardState(live, limits, { viewed: true }) : null;
    const stTime = st ? timeOf(st) : { text: "" };
    const stateMain = live ? (st.text ? st.text[0].toUpperCase() + st.text.slice(1) : "") : "Closed";
    const stateMore = stTime.text ? (stTime.until ? (st.clock ? `until ${stTime.text}` : `in ${stTime.text}`) : stTime.text) : "";
    const bgWork = live ? workOf(live.work) : "";
    const pct = live ? live.pct : archive ? archive.pctMax : null;
    const ctxWords = live && live.tokens
        ? `${tokens(live.tokens)}${live.limit ? ` of ${tokens(live.limit)}` : ""}`
        : "";
    const startedRaw = (live && live.startedAt) || "";
    const startedTime = startedRaw ? clockOf(startedRaw) : "";
    const startedAge = startedRaw ? shortText((Date.now() - Date.parse(startedRaw)) / 1000) : "";
    const startedTip = isCodex(row) || isAgy(row) ? "Session started" : "Conversation started";
    const next = live && live.nextAlarm && live.nextAlarm.next
        && live.nextAlarm.id !== (live.pauseAlarm && live.pauseAlarm.id)
        && live.nextAlarm.name !== PAUSE_NO_END
        ? live.nextAlarm : null;
    const alarmMain = next ? alarmTime(next.next) : "";
    const alarmMore = next ? inText(Date.parse(next.next)) : "";
    const model = row.model ? modelTitle(row.model, { withWindow: false }) : "";
    const effort = row.effort ? effortName(row.effort) : "";
    const mode = row.mode ? modeName(row.mode) : "";
    const acct = sessionAccount(row, profiles, limits);
    const contourEntry = profiles.find((p) => (row.contour != null && p.id === row.contour) || (row.profile && p.profile === row.profile));
    const contour = (contourEntry && contourEntry.name) || row.profile || "";
    const rawAccount = (acct && acct.account && acct.account.name)
        || (typeof row.account === "string" ? row.account : (row.account && row.account.profile) || "");
    const accountName = rawAccount && rawAccount !== contour ? rawAccount : "";
    const machine = remote ? ((nodeOf(name) && nodeOf(name).name) || "remote machine") : "";
    const memory = live && live.res && live.res.mem > 0 ? bytes(live.res.mem) : "";
    const where = whereOf(row);
    return {
        stateMain, stateMore, bgWork,
        pct, cap: live && live.cap, autoRestart: Boolean(live && live.autoRestart), ctxWords,
        startedTime, startedAge, startedTip,
        alarmMain, alarmMore,
        model, effort, mode, contour, accountName, machine, memory,
        worktree: where.worktreeName, branch: where.branch,
    };
}

export function SessionCard({
    name, live, archive, snapshot, exec, checklist, card,
    phone = false, onEditRole, onOpenSession, onOpenTask,
}) {
    const remote = isRemote(name);
    const links = useContext(LinkContext);
    const row = live || archive;
    const title = shownName(row, name);
    const roleText = (live && live.role) || "";
    const canEditRole = Boolean(live) && !remote && !live.sleeping && !roleWhy(exec);
    const sessions = (snapshot && snapshot.sessions) || [];
    const parentName = openedBy(row);
    const parentLive = parentName ? sessions.find((s) => s.session === parentName) : null;
    const parentClosedId = !parentLive && parentName
        ? ((row && row.parent && row.parent.sessionId) || "")
        : "";
    const kids = name ? sessions.filter((s) => openedBy(s) === name) : [];
    const native = Boolean(checklist && checklist.native);
    const told = Boolean(checklist && checklist.edited && !native && !remote);
    const note = (checklist && checklist.note) || "";
    const machine = remote ? ((nodeOf(name) && nodeOf(name).name) || "remote machine") : "";

    if (card.draft) {
        return html`<${DraftEditor} card=${card} saving=${card.saving} />`;
    }

    const items = card.baseItems;
    const p = countOf(items);
    const lifted = p.active ? p.at : -1;
    // The finished steps at the head of the list fold into one line, whether a
    // step is at work or not: what is still to do is what the card opens on. A
    // step skipped on the way ends the fold, so it is never counted as done.
    const open = items.findIndex((s) => s.status === "pending" || s.status === "active");
    const front = open < 0 ? items.length : open;
    const past = front > 3 ? front : 0;
    const behind = card.pastOpen ? 0 : past;
    const last = front + (lifted >= 0 ? 7 : 6);
    const ahead = !card.moreOpen && items.length - last > 1 ? last : items.length;
    const dropped = items.slice(0, past).filter((s) => s.status === "dropped").length;
    const facts = factsOf({ live, archive, snapshot, name, remote });
    const tile = (k, v, more = "", under = "", wide = false, tip = "") => v && html`
        <div class=${`sescard-tile${wide ? " wide" : ""}`} title=${tip || undefined}>
            <i>${k}</i>
            <span>${v}${more && html`<small>${more}</small>`}</span>
            ${under && html`<small>${under}</small>`}
        </div>`;
    const halves = facts ? [
        facts.stateMain,
        facts.pct != null,
        facts.startedTime,
        facts.alarmMain,
        facts.model,
        facts.mode,
        facts.contour,
        facts.machine,
        facts.memory,
    ].filter(Boolean).length : 0;

    return html`
        <div class="sescard">
            <section class="sescard-who">
                ${phone && html`<h2 class="sescard-title">${title}</h2>`}
                <div class="sescard-rolerow">
                    ${roleText
                        ? html`<${RoleBlock} text=${roleText} open=${card.roleOpen}
                                             onToggle=${() => card.setRoleOpen((v) => !v)} />`
                        : html`<span class="sescard-none sescard-flex">No role</span>`}
                    ${canEditRole && html`
                        <button class="sescard-act" type="button" aria-label="edit the role" title="Edit the role"
                                onClick=${onEditRole}>${Icon.pencil()}</button>`}
                </div>
                <div class="sescard-under">
                    ${parentName && html`<span>Under</span>`}
                    ${!parentName
                        ? html`<span class="sescard-none">Stands on its own</span>`
                        : parentLive
                        ? html`<button class="sescard-link" type="button" onClick=${() => onOpenSession(parentLive)}>
                            <span>${stripKey(parentLive.session)}</span>
                            <span class="sescard-chev">${Icon.chevron()}</span>
                          </button>`
                        : parentClosedId && onOpenSession
                        ? html`<button class="sescard-link closed" type="button"
                                       onClick=${() => onOpenSession({ session: parentName, sessionId: parentClosedId, live: false })}>
                            <span class="sescard-gone">${stripKey(parentName)}</span>
                            <span class="sescard-closed">closed</span>
                            <span class="sescard-chev">${Icon.chevron()}</span>
                          </button>`
                        : html`<span class="sescard-gone">${stripKey(parentName)}</span><span class="sescard-closed">closed</span>`}
                    ${kids.length > 0 && html`
                        <button class="sescard-fold" type="button" aria-expanded=${card.kidsOpen ? "true" : "false"}
                                onClick=${() => card.setKidsOpen((v) => !v)}>
                            Opened ${kids.length}<span class="sescard-chev">${Icon.chevron()}</span>
                        </button>`}
                </div>
                ${kids.length > 0 && card.kidsOpen && html`
                    <div class="sescard-kids">
                        ${kids.map((k) => html`
                            <button key=${k.session} class="sescard-link" type="button" onClick=${() => onOpenSession(k)}>
                                <span>${stripKey(k.session)}</span>
                                <span class="sescard-chev">${Icon.chevron()}</span>
                            </button>`)}
                    </div>`}
            </section>

            <section class="sescard-now">
                <div class="sescard-nowrow ckitem s-active">
                    ${p.active && (card.canEditList
                        ? html`<${Tick} s=${p.active} onClick=${() => card.cycleStep(p.active)} />`
                        : html`<span class="sescard-tick"><span class="ckmark"></span></span>`)}
                    <p class=${`sescard-nowstep${p.active ? "" : " sescard-none"}`}>
                        ${p.active ? p.active.text : card.task ? "No step at work" : "Nothing named"}
                    </p>
                </div>
                ${p.total > 0 && html`
                    <div class="sescard-run">
                        <span>${p.n} of ${p.total}</span>
                        <span class=${`ckticks${p.total > 12 ? " dense" : ""}`} style=${`--n:${p.total}`} aria-hidden="true">
                            ${items.map((s, i) => html`<i key=${i} class=${`t-${s.status}`}></i>`)}
                        </span>
                        ${p.active && p.active.since && html`<span>since ${clockOf(p.active.since)}</span>`}
                    </div>`}
                ${card.task && html`
                    <button class="sescard-task" type="button" onClick=${() => onOpenTask(card.task)}>
                        <b>#${card.task.number}</b>
                        <span>
                            ${card.task.title}
                            ${card.task.via === "touched" && card.task.at && html`
                                <small class="sescard-touched">last touched ${ago(card.task.at)}</small>`}
                        </span>
                        <span class="sescard-chev">${Icon.chevron()}</span>
                    </button>`}
            </section>

            <section>
                <div class="sescard-listhead">
                    <b class=${p.total === 0 ? "sescard-none" : ""}>${p.total === 0 ? "No checklist" : "Checklist"}</b>
                    ${p.total > 0 && card.canEditList && html`
                        <button class="sescard-word" type="button" onClick=${card.openEdit}>Edit</button>`}
                </div>
                ${p.total > 0 && html`
                    <ol class="sescard-steps">
                        ${past > 0 && html`
                            <li>
                                <button class="sescard-past" type="button" aria-expanded=${card.pastOpen ? "true" : "false"}
                                        onClick=${() => card.setPastOpen((v) => !v)}>
                                    <span class="sescard-tick ckitem s-done"><span class="ckmark">${Icon.check()}</span></span>
                                    ${past - dropped} done${dropped > 0 && ` · ${dropped} dropped`}
                                    <span class="sescard-chev">${Icon.chevron()}</span>
                                </button>
                            </li>`}
                        ${items.slice(behind, ahead).map((s, k) => {
                            const i = k + behind;
                            if (i === lifted) return null;
                            return html`
                                <li key=${`${i}:${s.text}`} class=${`sescard-step ckitem s-${s.status}`}>
                                    ${card.canEditList
                                        ? html`<${Tick} s=${s} onClick=${() => card.cycleStep(s)} />`
                                        : html`<span class="sescard-tick"><span class="ckmark">
                                            ${s.status === "done" ? Icon.check() : s.status === "dropped" ? Icon.close() : ""}
                                        </span></span>`}
                                    <span class="cktext">${s.text}</span>
                                    ${s.since && s.status !== "dropped" && html`<span class="ckat">${clockOf(s.since)}</span>`}
                                </li>`;
                        })}
                        ${ahead < items.length && html`
                            <li class="sescard-step">
                                <button class="sescard-past" type="button" aria-expanded="false"
                                        onClick=${() => card.setMoreOpen(true)}>
                                    <span class="sescard-tick ckitem s-pending"><span class="ckmark"></span></span>
                                    ${items.length - ahead} more
                                    <span class="sescard-chev">${Icon.chevron()}</span>
                                </button>
                            </li>`}
                    </ol>`}
                ${card.canEditList && (card.adding
                    ? html`<${AddField} value=${card.addText} busy=${card.addBusy} onInput=${card.setAddText}
                                        onSubmit=${card.submitAdd}
                                        onCancel=${() => { card.setAdding(false); card.setAddText(""); }} />`
                    : items.length < MAX_ITEMS && html`
                        <button class="sescard-add" type="button" onClick=${() => card.setAdding(true)}>
                            <i>${Icon.plus()}</i>Add a step
                        </button>`)}
                ${told && html`<p class="sescard-told"><span class="sescard-told-ico">${Icon.pencil()}</span>You changed it · the session reads it with your next message</p>`}
                ${note && html`<p class="sescard-note">${note}</p>`}
                ${native
                    ? html`<p class="sescard-why">Gemini keeps this list itself</p>`
                    : remote && html`<p class="sescard-why">Read only: open ${machine} to change it</p>`}
            </section>

            ${facts && html`
                <section class="sescard-tiles">
                    ${tile("State", facts.stateMain, facts.stateMore, facts.bgWork)}
                    ${facts.pct != null && html`
                        <div class="sescard-tile">
                            <i>${facts.cap ? `Context · cap ${facts.cap}%` : "Context"}</i>
                            <span>${share(facts.pct)}${facts.ctxWords && html`<small>${facts.ctxWords}</small>`}</span>
                            <${ContextBar} pct=${facts.pct} cap=${facts.cap} autoRestart=${facts.autoRestart} />
                        </div>`}
                    ${tile("Started", facts.startedTime, facts.startedAge, "", false, facts.startedTip)}
                    ${tile("Next alarm", facts.alarmMain, facts.alarmMore)}
                    ${tile("Model", facts.model, facts.effort)}
                    ${tile("Permissions", facts.mode)}
                    ${tile("Contour", facts.contour, facts.accountName)}
                    ${tile("Machine", facts.machine)}
                    ${tile("Memory", facts.memory)}
                    ${facts.worktree
                        ? tile("Worktree", facts.worktree, "", facts.branch, true)
                        : tile("Branch", facts.branch, "", "", halves % 2 === 0)}
                </section>`}
        </div>
    `;
}
