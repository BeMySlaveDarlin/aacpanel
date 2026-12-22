// The filter bar of plugin list and board views: tokens "Field = values",
// free text, saved filters as pills and the recent sets. The plugin stores and
// applies the filter; the bar draws the filter block of the view's answer and
// posts the next set back as the view's filter argument. On the phone the
// steps open in a sheet, on the desktop in a dropdown under the bar.
import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";

import { loadPluginFilterValues } from "../../data/plugins.js";
import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { pluginIcon } from "../../ui/pluginchips.js";
import { Popover } from "../../ui/popover.js";
import { Sheet } from "../../ui/sheet.js";
import { useWide } from "../../ui/wide.js";
import { ActionConfirmBox, findActionSpec } from "./actionform.js";

const SEARCH_PAUSE_MS = 250;
const SPECIAL = { "@me": "me", "@none": "None", "@any": "Any" };
const OP_WORD = { "=": "is", "!=": "is not" };
const NAME_MAX = 40;

// filterBlock returns the filter block of a view's answer, or null for a view
// whose plugin filters nothing on its side.
export function filterBlock(data) {
    const f = data && data.filter;
    return f && typeof f === "object" && Array.isArray(f.fields) ? f : null;
}

const tokenText = (t) => t.label || SPECIAL[t.value] || t.value;
const bare = (tokens) => tokens.map((t) => ({ field: t.field, op: t.op, value: t.value }));
const exclusive = (value) => value === "@none" || value === "@any";
const chipKey = (chip) => `${chip.field}:${chip.op}`;

function fieldTitle(fields, id) {
    const f = fields.find((it) => it.id === id);
    return (f && f.title) || id;
}

// chipsOf joins the tokens of one field and operator into one chip: the
// plugin takes them as separate tokens, a person reads them as one condition.
function chipsOf(tokens) {
    const chips = [];
    for (const t of tokens) {
        const chip = chips.find((c) => c.field === t.field && c.op === t.op);
        if (chip) chip.tokens.push(t);
        else chips.push({ field: t.field, op: t.op, tokens: [t] });
    }
    return chips;
}

// withToken adds one picked value. A field that does not repeat keeps only
// the new token; None and Any stand alone among the values of their operator.
function withToken(tokens, field, token) {
    if (tokens.some((t) => t.field === token.field && t.op === token.op && t.value === token.value)) return tokens;
    const kept = tokens.filter((t) => {
        if (t.field !== field.id) return true;
        if (field.repeat === "no") return false;
        return !(t.op === token.op && (exclusive(t.value) || exclusive(token.value)));
    });
    return [...kept, token];
}

function matches(query, ...words) {
    const q = query.trim().toLowerCase();
    return !q || words.some((w) => w && String(w).toLowerCase().includes(q));
}

// specialRows are the values a field takes beyond its list: None, Any, and me
// where the field's own values do not carry it already.
function specialRows(field, options, query) {
    const special = Array.isArray(field.special) ? field.special : [];
    const name = field.title.toLowerCase();
    const rows = [];
    if (special.includes("@me") && !options.some((o) => o.value === "@me")) rows.push({ value: "@me", label: "me", hint: "" });
    if (special.includes("@none")) rows.push({ value: "@none", label: "None", hint: `no ${name}` });
    if (special.includes("@any")) rows.push({ value: "@any", label: "Any", hint: `${name} set` });
    return rows.filter((r) => matches(query, r.label));
}

// useFieldValues lists the values of a field: an enum field's own options
// matched on the spot, or the plugin's suggestions, asked again a pause after
// the typing stops, with the answer to older typing dropped.
function useFieldValues(instance, viewId, field, query, suggest) {
    const [asked, setAsked] = useState({ field: "", options: [], loading: false, error: "", note: "" });
    const asks = Boolean(field && field.values === "suggest" && suggest);

    useEffect(() => {
        if (!asks) return undefined;
        const ctl = new AbortController();
        let live = true;
        setAsked((s) => (s.field === field.id
            ? { ...s, loading: true, error: "" }
            : { field: field.id, options: [], loading: true, error: "", note: "" }));
        const timer = setTimeout(async () => {
            const res = await loadPluginFilterValues(instance, viewId, field.id, query, { signal: ctl.signal });
            if (!live || res.aborted) return;
            setAsked({ field: field.id, options: res.options, loading: false, error: res.error, note: res.note });
        }, query ? SEARCH_PAUSE_MS : 0);
        return () => {
            live = false;
            clearTimeout(timer);
            ctl.abort();
        };
    }, [asks, instance, viewId, field && field.id, query]);

    if (!field) return { options: [], loading: false, error: "", note: "" };
    if (field.values === "enum") {
        const options = (Array.isArray(field.options) ? field.options : []).filter((o) => matches(query, o.label, o.value, o.hint));
        return { options, loading: false, error: "", note: "" };
    }
    if (!suggest) return { options: [], loading: false, error: "", note: "" };
    // The answer about another field is not shown while this one's is asked.
    if (asked.field !== field.id) return { options: [], loading: true, error: "", note: "" };
    return asked;
}

function Chip({ chip, title, mini = false, valueOnly = false, onRemove = null }) {
    return html`
        <span class=${`plg-fb-tok${mini ? " mini" : ""}`} data-filter-chip=${chipKey(chip)}>
            ${!valueOnly && html`<span class="plg-fb-tok-f">${title}</span>`}
            <span class=${`plg-fb-tok-op${valueOnly ? " first" : ""}`}>${chip.op}</span>
            <span class="plg-fb-tok-v">
                <span>${chip.tokens.map(tokenText).join(", ")}</span>
                ${onRemove && html`
                    <button
                        type="button"
                        class="plg-fb-tok-x"
                        data-filter-remove=${chipKey(chip)}
                        aria-label=${`Remove ${title}`}
                        onClick=${(e) => { e.stopPropagation(); onRemove(chip); }}
                    >${Icon.close()}</button>
                `}
            </span>
        </span>
    `;
}

function TextChip({ text, mini = false, onRemove = null }) {
    return html`
        <span class=${`plg-fb-tok plg-fb-text${mini ? " mini" : ""}`} data-filter-chip="text">
            <span class="plg-fb-tok-v">
                <span>“${text}”</span>
                ${onRemove && html`
                    <button
                        type="button"
                        class="plg-fb-tok-x"
                        data-filter-remove="text"
                        aria-label="Remove text"
                        onClick=${(e) => { e.stopPropagation(); onRemove(); }}
                    >${Icon.close()}</button>
                `}
            </span>
        </span>
    `;
}

function SetTokens({ fields, set }) {
    return html`
        <span class="plg-fb-row-tokens">
            ${chipsOf(set.tokens || []).map((chip) => html`
                <${Chip} key=${chipKey(chip)} chip=${chip} title=${fieldTitle(fields, chip.field)} mini=${true} />
            `)}
            ${set.text && html`<${TextChip} text=${set.text} mini=${true} />`}
        </span>
    `;
}

// Bar is the frame of chips both devices share; what types into it differs.
function Bar({ fields, set, busy, focus = false, onRemoveChip, onClearText, onClearAll, onPress = null, children }) {
    const filled = set.tokens.length > 0 || Boolean(set.text);
    return html`
        <div
            class=${`plg-fb-bar${focus ? " focus" : ""}${busy ? " busy" : ""}`}
            aria-busy=${busy ? "true" : "false"}
            onClick=${onPress || undefined}
        >
            <span class="plg-fb-lead" aria-hidden="true">${Icon.search()}</span>
            <div class="plg-fb-field">
                ${chipsOf(set.tokens).map((chip) => html`
                    <${Chip} key=${chipKey(chip)} chip=${chip} title=${fieldTitle(fields, chip.field)} onRemove=${onRemoveChip} />
                `)}
                ${set.text && html`<${TextChip} text=${set.text} onRemove=${onClearText} />`}
                ${children}
            </div>
            ${filled && html`
                <button
                    type="button"
                    class="plg-fb-clear"
                    data-filter-clear="true"
                    aria-label="Clear filter"
                    onClick=${(e) => { e.stopPropagation(); onClearAll(); }}
                >${Icon.close()}</button>
            `}
        </div>
    `;
}

function OptionRow({ row, on, round, onPick }) {
    return html`
        <button
            type="button"
            class=${`plg-opt-row plg-fb-fieldrow${on ? " on" : ""}`}
            data-filter-value=${row.value}
            aria-pressed=${on ? "true" : "false"}
            onClick=${() => onPick(row)}
        >
            <span class=${`plg-opt-check${round ? " round" : ""}${on ? " on" : ""}`} aria-hidden="true">${on ? Icon.check() : ""}</span>
            <span class="plg-opt-label">${row.label}</span>
            ${row.hint && html`<span class="plg-fb-sub">${row.hint}</span>`}
        </button>
    `;
}

// ValueStep edits every token of one field: the values picked under each
// operator replace the field's tokens on Apply.
function ValueStep({ field, set, instance, viewId, suggest, onBack, onApply }) {
    const [op, setOp] = useState(() => {
        const first = set.tokens.find((t) => t.field === field.id);
        return first ? first.op : field.ops[0];
    });
    const [picks, setPicks] = useState(() => Object.fromEntries(field.ops.map((o) => [o, set.tokens
        .filter((t) => t.field === field.id && t.op === o)
        .map((t) => ({ value: t.value, label: tokenText(t) }))])));
    const [query, setQuery] = useState("");
    const values = useFieldValues(instance, viewId, field, query, suggest);
    const specials = specialRows(field, values.options, query);
    const multi = field.repeat !== "no";
    const picked = picks[op] || [];
    const count = field.ops.reduce((n, o) => n + (picks[o] || []).length, 0);
    const had = set.tokens.some((t) => t.field === field.id);

    const toggle = (row) => setPicks((prev) => {
        const cur = prev[op] || [];
        const on = cur.some((p) => p.value === row.value);
        const pick = { value: row.value, label: row.label };
        if (!multi) {
            const cleared = Object.fromEntries(field.ops.map((o) => [o, []]));
            return on ? cleared : { ...cleared, [op]: [pick] };
        }
        if (on) return { ...prev, [op]: cur.filter((p) => p.value !== row.value) };
        if (exclusive(row.value)) return { ...prev, [op]: [pick] };
        return { ...prev, [op]: [...cur.filter((p) => !exclusive(p.value)), pick] };
    });

    const apply = () => {
        const kept = set.tokens.filter((t) => t.field !== field.id);
        const added = field.ops.flatMap((o) => (picks[o] || []).map((p) => ({ field: field.id, op: o, value: p.value, label: p.label })));
        onApply({ tokens: [...kept, ...added], text: set.text });
    };

    const applyLabel = count > 0 ? `Apply · ${count}` : (had ? `Clear ${field.title}` : "Apply");
    const isOn = (value) => picked.some((p) => p.value === value);

    return html`
        <div class="plg2-sheet-form plg-fb-sheet" data-filter-sheet="values" data-filter-field=${field.id}>
            <div class="plg-fb-crumbs">
                <button type="button" class="plg-btn-sm ghost plg-fb-back" data-filter-back="true" onClick=${onBack}>
                    <span class="plg-fb-backchev">${Icon.chevron()}</span>All filters
                </button>
            </div>
            <div class="plg2-sheet-head">
                <h3 class="plg2-sheet-title">${field.title}</h3>
            </div>
            ${field.ops.length > 1 && html`
                <div class="plg-fb-seg" role="radiogroup" aria-label="Operator">
                    ${field.ops.map((o) => html`
                        <button
                            key=${o}
                            type="button"
                            role="radio"
                            class=${`plg2-btn ${o === op ? "primary" : "ghost"}`}
                            data-filter-op=${o}
                            aria-checked=${o === op ? "true" : "false"}
                            onClick=${() => setOp(o)}
                        ><span class="plg-fb-opsign">${o}</span> ${OP_WORD[o] || o}</button>
                    `)}
                </div>
            `}
            <label class="plg-opt-search">
                <span class="plg-opt-search-ico" aria-hidden="true">${Icon.search()}</span>
                <input
                    class="plg2-input plg-opt-search-input"
                    type="search"
                    data-filter-search="true"
                    aria-label=${`Search ${field.title}`}
                    placeholder=${`Search ${field.title.toLowerCase()}`}
                    value=${query}
                    onInput=${(e) => setQuery(e.currentTarget.value)}
                />
            </label>
            ${values.note && html`<div class="plg-opt-note">${values.note}</div>`}
            ${values.error && html`<div class="plg2-err-line" role="alert">${values.error}</div>`}
            <div class="plg-opt-list plg-fb-list">
                ${specials.map((row) => html`
                    <${OptionRow} key=${row.value} row=${row} on=${isOn(row.value)} round=${true} onPick=${toggle} />
                `)}
                ${values.options.map((row) => html`
                    <${OptionRow} key=${row.value} row=${row} on=${isOn(row.value)} round=${!multi} onPick=${toggle} />
                `)}
                ${values.loading && values.options.length === 0 && html`<div class="plg-opt-list-empty">Loading…</div>`}
                ${!values.loading && specials.length === 0 && values.options.length === 0 && html`<div class="plg-opt-list-empty">No matches</div>`}
            </div>
            <div class="plg-fb-apply">
                <button
                    type="button"
                    class="plg2-btn primary"
                    data-filter-apply="true"
                    disabled=${count === 0 && !had}
                    onClick=${apply}
                >${applyLabel}</button>
            </div>
        </div>
    `;
}

// PhoneFilter is the bar on the page, a tap away from the sheet with its steps:
// the recent sets and the fields first, then the values of one field.
function PhoneFilter({ title, fields, recent, set, busy, instance, viewId, suggest, onApply, onRemoveChip, onClearText, onClearAll }) {
    const [open, setOpen] = useState(false);
    const [step, setStep] = useState("");
    const [typed, setTyped] = useState("");
    const close = useCallback(() => {
        setOpen(false);
        setStep("");
        setTyped("");
    }, []);
    const applyAndClose = (next) => {
        onApply(next);
        close();
    };
    const field = step ? fields.find((f) => f.id === step) : null;
    const chips = chipsOf(set.tokens);

    return html`
        <div
            class="plg-fb-anchor"
            role="button"
            tabIndex="0"
            aria-label="Filter"
            onKeyDown=${(e) => { if (e.target === e.currentTarget && (e.key === "Enter" || e.key === " ")) { e.preventDefault(); setOpen(true); } }}
        >
            <${Bar}
                fields=${fields}
                set=${set}
                busy=${busy}
                onRemoveChip=${onRemoveChip}
                onClearText=${onClearText}
                onClearAll=${onClearAll}
                onPress=${() => setOpen(true)}
            >
                <span class="plg-fb-ph">Search or filter…</span>
            <//>
        </div>
        <${Sheet} open=${open} tall=${true} onClose=${close} label=${`Filter ${title}`}>
            ${field ? html`
                <${ValueStep}
                    key=${field.id}
                    field=${field}
                    set=${set}
                    instance=${instance}
                    viewId=${viewId}
                    suggest=${suggest}
                    onBack=${() => setStep("")}
                    onApply=${applyAndClose}
                />
            ` : html`
                <div class="plg2-sheet-form plg-fb-sheet" data-filter-sheet="fields">
                    <div class="plg2-sheet-head">
                        <h3 class="plg2-sheet-title">Filter ${title}</h3>
                    </div>
                    <${Bar}
                        fields=${fields}
                        set=${set}
                        busy=${busy}
                        focus=${true}
                        onRemoveChip=${onRemoveChip}
                        onClearText=${onClearText}
                        onClearAll=${onClearAll}
                    >
                        <input
                            class="plg-fb-input"
                            type="search"
                            enterkeyhint="search"
                            data-filter-input="true"
                            aria-label="Search text"
                            placeholder="Search titles…"
                            value=${typed}
                            onInput=${(e) => setTyped(e.currentTarget.value)}
                            onKeyDown=${(e) => {
                                if (e.key !== "Enter" || !typed.trim()) return;
                                e.preventDefault();
                                applyAndClose({ tokens: set.tokens, text: typed.trim() });
                            }}
                        />
                    <//>
                    ${recent.length > 0 && html`
                        <div class="plg2-sec-h"><span class="plg2-sec-title">Recent</span></div>
                        <div class="plg-opt-list plg-fb-list">
                            ${recent.map((r, idx) => html`
                                <button
                                    key=${idx}
                                    type="button"
                                    class="plg-opt-row plg-fb-fieldrow plg-fb-recent"
                                    data-filter-recent=${idx}
                                    onClick=${() => applyAndClose({ tokens: r.tokens || [], text: r.text || "" })}
                                >
                                    <span class="plg-fb-ico">${Icon.clock()}</span>
                                    <${SetTokens} fields=${fields} set=${r} />
                                </button>
                            `)}
                        </div>
                    `}
                    <div class="plg2-sec-h"><span class="plg2-sec-title">Add filter</span></div>
                    <div class="plg-opt-list plg-fb-list">
                        ${fields.map((f) => html`
                            <button
                                key=${f.id}
                                type="button"
                                class="plg-opt-row plg-fb-fieldrow"
                                data-filter-field=${f.id}
                                onClick=${() => setStep(f.id)}
                            >
                                <span class="plg-fb-ico">${pluginIcon(f.icon)}</span>
                                <span class="plg-opt-label">${f.title}</span>
                                <span class="plg-fb-sub">
                                    ${chips.filter((c) => c.field === f.id).map((c) => html`
                                        <${Chip} key=${chipKey(c)} chip=${c} title=${f.title} mini=${true} valueOnly=${true} />
                                    `)}
                                </span>
                                <span class="plg-fb-chev">${Icon.chevron()}</span>
                            </button>
                        `)}
                    </div>
                </div>
            `}
        <//>
    `;
}

function rowKey(row) {
    if (row.kind === "text") return "text";
    if (row.kind === "recent") return `recent:${row.index}`;
    if (row.kind === "field") return `field:${row.field.id}`;
    return `value:${row.value.value}`;
}

function DeskRow({ row, hot, fields, onMouseDown, onPick }) {
    const cls = `plg-more-item plg-fb-item${hot ? " hot" : ""}${row.kind === "recent" ? " plg-fb-recent" : ""}`;
    const press = { onMouseDown, onClick: () => onPick(row), "data-hot": hot ? "true" : "false" };
    if (row.kind === "text") {
        return html`
            <button type="button" class=${cls} data-filter-text="true" ...${press}>
                <span class="plg-fb-ico">${Icon.search()}</span><span>Search for “${row.text}”</span>
            </button>
        `;
    }
    if (row.kind === "recent") {
        return html`
            <button type="button" class=${cls} data-filter-recent=${row.index} ...${press}>
                <span class="plg-fb-ico">${Icon.clock()}</span>
                <${SetTokens} fields=${fields} set=${row.set} />
            </button>
        `;
    }
    if (row.kind === "field") {
        return html`
            <button type="button" class=${cls} data-filter-field=${row.field.id} ...${press}>
                <span class="plg-fb-ico">${pluginIcon(row.field.icon)}</span><span>${row.field.title}</span>
            </button>
        `;
    }
    return html`
        <button type="button" class=${cls} data-filter-value=${row.value.value} ...${press}>
            <span>${row.value.label}</span>
            ${row.value.hint && html`<span class="plg-fb-sub">${row.value.hint}</span>`}
        </button>
    `;
}

// DeskFilter types into the bar itself: a field picked from the dropdown
// becomes a chip waiting for its value, and the typing then searches values.
function DeskFilter({ fields, recent, set, busy, instance, viewId, suggest, onApply, onRemoveChip, onClearText, onClearAll }) {
    const [open, setOpen] = useState(false);
    const [draft, setDraft] = useState(null);
    const [typed, setTyped] = useState("");
    const [hot, setHot] = useState(0);
    const inputRef = useRef(null);
    const field = draft ? fields.find((f) => f.id === draft.field) || null : null;
    const values = useFieldValues(instance, viewId, field, typed, suggest);

    const rows = [];
    if (field) {
        for (const v of [...specialRows(field, values.options, typed), ...values.options]) rows.push({ kind: "value", value: v });
    } else {
        const q = typed.trim();
        if (q) rows.push({ kind: "text", text: q });
        else recent.forEach((r, index) => rows.push({ kind: "recent", set: r, index }));
        for (const f of fields) {
            if (matches(q, f.title)) rows.push({ kind: "field", field: f });
        }
    }
    const at = Math.max(0, Math.min(hot, rows.length - 1));

    useEffect(() => setHot(0), [draft, typed]);

    const close = useCallback(() => {
        setOpen(false);
        setDraft(null);
    }, []);

    const activate = (row) => {
        if (row.kind === "text") {
            onApply({ tokens: set.tokens, text: row.text });
            setTyped("");
        } else if (row.kind === "recent") {
            onApply({ tokens: row.set.tokens || [], text: row.set.text || "" });
            setTyped("");
            close();
            if (inputRef.current) inputRef.current.blur();
        } else if (row.kind === "field") {
            const first = set.tokens.find((t) => t.field === row.field.id);
            setDraft({ field: row.field.id, op: first ? first.op : row.field.ops[0] });
            setTyped("");
        } else if (field) {
            const token = { field: field.id, op: draft.op, value: row.value.value, label: row.value.label };
            onApply({ tokens: withToken(set.tokens, field, token), text: set.text });
            setDraft(null);
            setTyped("");
        }
    };

    const onKeyDown = (e) => {
        if (e.key === "ArrowDown") {
            e.preventDefault();
            setOpen(true);
            setHot(Math.min(at + 1, rows.length - 1));
        } else if (e.key === "ArrowUp") {
            e.preventDefault();
            setHot(Math.max(at - 1, 0));
        } else if (e.key === "Enter") {
            e.preventDefault();
            if (rows[at]) activate(rows[at]);
        } else if (e.key === "Backspace" && typed === "") {
            const chips = chipsOf(set.tokens);
            if (draft) setDraft(null);
            else if (set.text) onClearText();
            else if (chips.length > 0) onRemoveChip(chips[chips.length - 1]);
            else return;
            e.preventDefault();
        }
    };

    const cycleOp = () => {
        if (!field) return;
        const next = field.ops[(field.ops.indexOf(draft.op) + 1) % field.ops.length];
        setDraft({ ...draft, op: next });
    };
    const keepFocus = (e) => e.preventDefault();

    return html`
        <div class="plg-fb-anchor">
            <${Bar}
                fields=${fields}
                set=${set}
                busy=${busy}
                focus=${open}
                onRemoveChip=${onRemoveChip}
                onClearText=${onClearText}
                onClearAll=${onClearAll}
                onPress=${() => { if (inputRef.current) inputRef.current.focus(); }}
            >
                ${field && html`
                    <span class="plg-fb-tok pending" data-filter-draft=${field.id}>
                        <span class="plg-fb-tok-f">${field.title}</span>
                        <button
                            type="button"
                            class="plg-fb-tok-op"
                            data-filter-op=${draft.op}
                            aria-label=${`Operator ${OP_WORD[draft.op] || draft.op}`}
                            disabled=${field.ops.length < 2}
                            onMouseDown=${keepFocus}
                            onClick=${cycleOp}
                        >${draft.op}</button>
                    </span>
                `}
                <input
                    ref=${inputRef}
                    class="plg-fb-input"
                    type="text"
                    data-filter-input="true"
                    aria-label="Search or filter"
                    aria-expanded=${open ? "true" : "false"}
                    placeholder=${field ? `Search ${field.title.toLowerCase()}…` : "Search or filter…"}
                    value=${typed}
                    onFocus=${() => setOpen(true)}
                    onInput=${(e) => { setTyped(e.currentTarget.value); setOpen(true); }}
                    onKeyDown=${onKeyDown}
                />
            <//>
            <${Popover}
                open=${open}
                onClose=${close}
                label=${field ? field.title : "Filter by"}
                className=${`plg-more-pop plg-fb-pop${field ? " values" : ""}`}
            >
                <div data-filter-pop=${field ? "values" : "fields"}>
                    ${field && html`
                        <div class="plg-fb-pop-h">${field.title} <span class="plg-fb-h-note">type to search</span></div>
                        ${values.note && html`<div class="plg-opt-note">${values.note}</div>`}
                        ${values.error && html`<div class="plg2-err-line" role="alert">${values.error}</div>`}
                    `}
                    ${rows.map((row, idx) => html`
                        ${row.kind === "recent" && idx === 0 && html`<div key="recent-h" class="plg-fb-pop-h">Recent searches</div>`}
                        ${row.kind === "field" && idx > 0 && rows[idx - 1].kind === "recent" && html`<div key="sep" class="plg-fb-sep" aria-hidden="true"></div>`}
                        <${DeskRow}
                            key=${rowKey(row)}
                            row=${row}
                            hot=${idx === at}
                            fields=${fields}
                            onMouseDown=${keepFocus}
                            onPick=${activate}
                        />
                    `)}
                    ${field && values.loading && rows.length === 0 && html`<div class="plg-opt-list-empty">Loading…</div>`}
                    ${rows.length === 0 && !(field && values.loading) && html`<div class="plg-opt-list-empty">No matches</div>`}
                </div>
            <//>
        </div>
    `;
}

// SavedPills applies a saved filter by its id and keeps the user's filters:
// "+ Save" names the set on screen, the pencil of the active one renames or
// deletes it. Built-in filters have neither.
function SavedPills({ saved, set, sending, busy, instance, viewId, manifestActions, actionSchemas, runAction, onPick, onRefresh }) {
    const [naming, setNaming] = useState(false);
    const [name, setName] = useState("");
    const [editing, setEditing] = useState("");
    const [rename, setRename] = useState("");
    const [deleting, setDeleting] = useState(false);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState("");
    const nameRef = useRef(null);
    const target = editing ? saved.find((s) => s.id === editing && !s.builtin) || null : null;

    useEffect(() => {
        if (naming && nameRef.current) nameRef.current.focus();
    }, [naming]);

    const save = async (args) => {
        setSaving(true);
        setError("");
        const res = await runAction(instance, "save_filter", args, {});
        setSaving(false);
        if (!res || !res.ok) {
            setError((res && res.error) || "Could not save the filter.");
            return false;
        }
        onRefresh();
        return true;
    };

    const saveNew = async (e) => {
        e.preventDefault();
        const n = name.trim();
        if (!n || saving) return;
        if (await save({ view: viewId, name: n, tokens: bare(set.tokens), text: set.text })) {
            setNaming(false);
            setName("");
        }
    };

    const saveName = async (e) => {
        e.preventDefault();
        const n = rename.trim();
        if (!n || saving || !target) return;
        const from = Array.isArray(target.tokens) ? target : set;
        if (await save({ view: viewId, id: target.id, name: n, tokens: bare(from.tokens), text: from.text || "" })) {
            setEditing("");
        }
    };

    const openEditor = (s) => {
        setError("");
        setDeleting(false);
        setRename(s.title);
        setEditing(editing === s.id ? "" : s.id);
    };

    return html`
        <div class="plg-fb-pills" role="group" aria-label="Saved filters">
            ${saved.map((s) => {
                const pill = html`
                    <button
                        key=${s.id}
                        type="button"
                        class=${`plg2-filter-pill${s.active ? " on" : ""}${sending === s.id ? " busy" : ""}`}
                        data-filter-saved=${s.id}
                        aria-pressed=${s.active ? "true" : "false"}
                        disabled=${busy}
                        onClick=${() => onPick(s)}
                    >${s.title}</button>
                `;
                if (!s.active || s.builtin) return pill;
                return html`
                    <span key=${s.id} class="plg2-filter-group on">
                        ${pill}
                        <button
                            type="button"
                            class="plg2-filter-edit"
                            data-filter-edit=${s.id}
                            aria-label=${`Edit filter ${s.title}`}
                            aria-expanded=${editing === s.id ? "true" : "false"}
                            disabled=${busy}
                            onClick=${() => openEditor(s)}
                        >${Icon.pencil()}</button>
                    </span>
                `;
            })}
            ${naming ? html`
                <form key="__name" class="plg-fb-naming" onSubmit=${saveNew}>
                    <input
                        ref=${nameRef}
                        class="plg-fb-name"
                        type="text"
                        data-filter-name="true"
                        aria-label="Filter name"
                        placeholder="Filter name"
                        maxLength=${NAME_MAX}
                        value=${name}
                        onInput=${(e) => setName(e.currentTarget.value)}
                        onKeyDown=${(e) => { if (e.key === "Escape") { e.preventDefault(); setNaming(false); setError(""); } }}
                    />
                    <button type="submit" class="plg2-filter-pill on" data-filter-save-name="true" disabled=${saving || !name.trim()}>
                        ${saving ? "Saving…" : "Save"}
                    </button>
                    <button type="button" class="plg2-filter-pill plg2-filter-add" aria-label="Cancel" onClick=${() => { setNaming(false); setError(""); }}>
                        ${Icon.close()}
                    </button>
                </form>
            ` : html`
                <button
                    key="__save"
                    type="button"
                    class="plg2-filter-pill plg2-filter-add plg-fb-save"
                    data-filter-save="true"
                    disabled=${busy}
                    onClick=${() => { setNaming(true); setEditing(""); setError(""); }}
                >${Icon.plus()}<span>Save</span></button>
            `}
        </div>
        ${target && html`
            <div class="plg-fb-editor" data-filter-editor=${target.id}>
                <form class="plg-fb-rename" onSubmit=${saveName}>
                    <input
                        class="plg2-input"
                        type="text"
                        data-filter-rename-input="true"
                        aria-label="Filter name"
                        maxLength=${NAME_MAX}
                        value=${rename}
                        onInput=${(e) => setRename(e.currentTarget.value)}
                    />
                    <button type="submit" class="plg-btn-sm primary" data-filter-rename="true" disabled=${saving || !rename.trim()}>
                        ${saving ? "Saving…" : "Rename"}
                    </button>
                    <button type="button" class="plg-btn-sm ghost" onClick=${() => setEditing("")}>Cancel</button>
                </form>
                ${deleting ? html`
                    <${ActionConfirmBox}
                        instance=${instance}
                        actionRef=${{ tool: "delete_filter", title: `Delete “${target.title}”`, args: { view: viewId, id: target.id } }}
                        actionSpec=${findActionSpec(manifestActions, "delete_filter")}
                        toolSchema=${(actionSchemas && actionSchemas.delete_filter) || null}
                        runAction=${runAction}
                        onClose=${() => setDeleting(false)}
                        onDone=${() => {
                            setDeleting(false);
                            setEditing("");
                            onRefresh();
                        }}
                    />
                ` : html`
                    <button type="button" class="plg-btn-sm danger" data-filter-delete="true" onClick=${() => setDeleting(true)}>
                        ${Icon.trash()}<span>Delete filter</span>
                    </button>
                `}
            </div>
        `}
        ${error && html`<div class="plg2-err-line" role="alert" data-filter-save-error="true">${error}</div>`}
    `;
}

// FilterBar draws the view's filter block and applies changes through onApply,
// which posts the view with the filter argument and caches the answer in place
// of the view's own. The set being sent shows at once; an answer that fails
// leaves the screen on the old set and says why.
export function FilterBar({
    filter,
    viewId,
    viewTitle = "",
    instance,
    suggest = false,
    manifestActions = [],
    actionSchemas = {},
    runAction,
    onApply,
    onRefresh,
}) {
    const wide = useWide();
    const fields = filter.fields;
    const recent = Array.isArray(filter.recent) ? filter.recent : [];
    const saved = Array.isArray(filter.saved) ? filter.saved : [];
    const applied = useMemo(() => ({
        tokens: Array.isArray(filter.tokens) ? filter.tokens : [],
        text: filter.text || "",
    }), [filter]);
    const [sending, setSending] = useState(null);
    const [error, setError] = useState("");
    const seqRef = useRef(0);
    const set = sending && !sending.saved ? sending : applied;
    const busy = Boolean(sending);

    const apply = useCallback(async (next) => {
        const seq = seqRef.current + 1;
        seqRef.current = seq;
        setSending(next);
        setError("");
        const arg = next.saved ? { saved: next.saved } : { tokens: bare(next.tokens), text: next.text };
        const res = await onApply({ filter: arg });
        if (seq !== seqRef.current) return;
        setSending(null);
        if (!res || !res.ok) setError((res && res.error) || "Could not apply the filter.");
    }, [onApply]);

    const removeChip = (chip) => apply({
        tokens: set.tokens.filter((t) => !(t.field === chip.field && t.op === chip.op)),
        text: set.text,
    });
    const clearText = () => apply({ tokens: set.tokens, text: "" });
    const clearAll = () => apply({ tokens: [], text: "" });

    const shared = {
        fields,
        recent,
        set,
        busy,
        instance,
        viewId,
        suggest,
        onApply: apply,
        onRemoveChip: removeChip,
        onClearText: clearText,
        onClearAll: clearAll,
    };

    return html`
        <div class="plg-fb" data-filter-bar=${wide ? "desktop" : "phone"} data-busy=${busy ? "true" : "false"}>
            ${wide ? html`<${DeskFilter} ...${shared} />` : html`<${PhoneFilter} title=${viewTitle} ...${shared} />`}
            <${SavedPills}
                saved=${saved}
                set=${set}
                sending=${sending && sending.saved ? sending.saved : ""}
                busy=${busy}
                instance=${instance}
                viewId=${viewId}
                manifestActions=${manifestActions}
                actionSchemas=${actionSchemas}
                runAction=${runAction}
                onPick=${(s) => apply({ saved: s.id })}
                onRefresh=${onRefresh}
            />
            ${error && html`<div class="plg2-err-line" role="alert" data-filter-error="true">${error}</div>`}
        </div>
    `;
}
