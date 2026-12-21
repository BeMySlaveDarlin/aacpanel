// Inline confirmation and JSON Schema form builder for plugin actions.
// Renders inline by default; dynamic "needs" responses open a Sheet form.
import { Fragment } from "preact";
import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Sheet } from "../../ui/sheet.js";

export function isMissingValue(value) {
    return value === undefined || value === null || (typeof value === "string" && value.trim() === "");
}

function matchesIfSchema(ifSchema, args) {
    if (!ifSchema || typeof ifSchema !== "object" || !ifSchema.properties || typeof ifSchema.properties !== "object") {
        return false;
    }
    const given = args && typeof args === "object" ? args : {};
    for (const [key, cond] of Object.entries(ifSchema.properties)) {
        if (!cond || typeof cond !== "object") continue;
        const val = given[key];
        if (Object.hasOwn(cond, "const") && val !== cond.const) return false;
        if (Array.isArray(cond.enum) && !cond.enum.includes(val)) return false;
    }
    return true;
}

export function effectiveSchemaForArgs(schema, args) {
    if (!schema || typeof schema !== "object") return schema;
    const props = schema.properties && typeof schema.properties === "object" ? { ...schema.properties } : {};
    const reqSet = new Set(Array.isArray(schema.required) ? schema.required : []);
    const branches = [];
    if (schema.if && schema.then) branches.push(schema);
    if (Array.isArray(schema.allOf)) {
        for (const item of schema.allOf) {
            if (item && item.if && item.then) branches.push(item);
        }
    }
    let changed = false;
    for (const branch of branches) {
        if (!matchesIfSchema(branch.if, args)) continue;
        const thenSchema = branch.then;
        if (Array.isArray(thenSchema.required)) {
            for (const key of thenSchema.required) {
                if (!reqSet.has(key)) {
                    reqSet.add(key);
                    changed = true;
                }
            }
        }
        if (thenSchema.properties && typeof thenSchema.properties === "object") {
            Object.assign(props, thenSchema.properties);
            changed = true;
        }
    }
    if (!changed) return schema;
    return {
        ...schema,
        properties: props,
        required: Array.from(reqSet),
    };
}

export function missingRequiredFields(schema, args) {
    const eff = effectiveSchemaForArgs(schema, args);
    if (!eff || typeof eff !== "object") return [];
    const required = Array.isArray(eff.required) ? eff.required : [];
    const given = args && typeof args === "object" ? args : {};
    return required.filter((key) => isMissingValue(given[key]));
}

const ACTION_GROUPS = new Set(["review", "ci", "lifecycle", "conversation"]);

export function actionGroup(act) {
    const raw = act && typeof act.group === "string" ? act.group.trim() : "";
    return ACTION_GROUPS.has(raw) ? raw : "lifecycle";
}

export function groupActions(actions) {
    const out = { review: [], ci: [], lifecycle: [], conversation: [] };
    if (!Array.isArray(actions)) return out;
    for (const act of actions) {
        if (!act || !act.tool) continue;
        out[actionGroup(act)].push(act);
    }
    return out;
}

export function pickListRowAction(actions) {
    if (!Array.isArray(actions)) return null;
    for (const act of actions) {
        if (!act || !act.tool) continue;
        const grp = actionGroup(act);
        if (grp === "ci" || grp === "lifecycle") return act;
    }
    return null;
}

export function findActionSpec(actions, tool) {
    if (!Array.isArray(actions) || !tool) return null;
    return actions.find((a) => a && a.tool === tool) || null;
}

export function matchSessionByBranch(snapshot, branch) {
    if (!branch || !snapshot || !Array.isArray(snapshot.sessions)) return null;
    return snapshot.sessions.find((s) => s && s.branch === branch) || null;
}

export function fieldLabel(key, prop) {
    if (prop && typeof prop.title === "string" && prop.title) return prop.title;
    return key;
}

function oneOfOptions(list) {
    if (!Array.isArray(list)) return [];
    const out = [];
    for (const item of list) {
        if (!item || typeof item !== "object" || !Object.hasOwn(item, "const")) continue;
        const str = String(item.const);
        out.push({
            value: item.const,
            str,
            label: typeof item.title === "string" && item.title ? item.title : str,
        });
    }
    return out;
}

function arrayItemOptions(items) {
    if (!items || typeof items !== "object") return [];
    if (Array.isArray(items.oneOf) && items.oneOf.length > 0) return oneOfOptions(items.oneOf);
    if (Array.isArray(items.enum) && items.enum.length > 0) {
        return items.enum.map((v) => ({ value: v, str: String(v), label: String(v) }));
    }
    return [];
}

export function allEditableFields(schema) {
    if (!schema || !schema.properties || typeof schema.properties !== "object") return [];
    const requiredSet = new Set(Array.isArray(schema.required) ? schema.required : []);
    const out = [];
    for (const [key, prop] of Object.entries(schema.properties)) {
        if (prop && prop.readOnly === true) continue;
        out.push({ key, prop, required: requiredSet.has(key) });
    }
    return out;
}

export function initialFieldValues(fields, initialArgs) {
    const args = initialArgs && typeof initialArgs === "object" ? initialArgs : {};
    const init = {};
    for (const f of fields) {
        const hasVal = Object.hasOwn(args, f.key) && args[f.key] !== undefined;
        const val = hasVal ? args[f.key] : (f.prop && Object.hasOwn(f.prop, "default") ? f.prop.default : undefined);
        if (f.prop && f.prop.type === "array") {
            init[f.key] = Array.isArray(val) ? val.slice() : [];
        } else if (f.prop && f.prop.type === "boolean") {
            init[f.key] = Boolean(val);
        } else {
            init[f.key] = val ?? "";
        }
    }
    return init;
}

export function extractActionNeeds(res) {
    const raw = (res && res.data && res.data.result && res.data.result.structuredContent && res.data.result.structuredContent.needs)
        || (res && res.needs);
    if (!raw || typeof raw !== "object") return null;
    const schema = raw.inputSchema;
    if (!schema || typeof schema !== "object" || !schema.properties || typeof schema.properties !== "object") {
        return null;
    }
    if (Object.keys(schema.properties).length === 0) return null;
    return {
        title: typeof raw.title === "string" ? raw.title : "",
        description: typeof raw.description === "string" ? raw.description : "",
        inputSchema: schema,
    };
}

export function needsEditableFields(schema) {
    if (!schema || !schema.properties || typeof schema.properties !== "object") return [];
    const reqList = Array.isArray(schema.required) ? schema.required : [];
    const reqSet = new Set(reqList);
    const out = [];
    const seen = new Set();
    for (const key of reqList) {
        const prop = schema.properties[key];
        if (!prop || prop.readOnly === true || seen.has(key)) continue;
        seen.add(key);
        out.push({ key, prop, required: true });
    }
    for (const [key, prop] of Object.entries(schema.properties)) {
        if (seen.has(key) || (prop && prop.readOnly === true)) continue;
        out.push({ key, prop, required: reqSet.has(key) });
    }
    return out;
}

export function editableFields(schema, presetArgs, missing) {
    if (!schema || !schema.properties || typeof schema.properties !== "object") return [];
    const preset = presetArgs && typeof presetArgs === "object" ? presetArgs : {};
    const requiredSet = new Set(Array.isArray(schema.required) ? schema.required : []);
    const missingSet = new Set(missing);
    const ordered = [];
    for (const key of missing) {
        if (schema.properties[key]) {
            ordered.push({ key, prop: schema.properties[key], required: true });
        }
    }
    for (const [key, prop] of Object.entries(schema.properties)) {
        if (missingSet.has(key)) continue;
        if (Object.hasOwn(preset, key) && !isMissingValue(preset[key])) continue;
        if (requiredSet.has(key)) {
            ordered.push({ key, prop, required: true });
        } else {
            ordered.push({ key, prop, required: false });
        }
    }
    return ordered;
}

export function coerceFieldValue(prop, raw) {
    if (prop && prop.type === "array") {
        return Array.isArray(raw) ? raw.slice() : [];
    }
    if (prop && Array.isArray(prop.oneOf)) {
        const opts = oneOfOptions(prop.oneOf);
        const match = opts.find((o) => o.str === String(raw));
        if (match) return match.value;
    }
    if (prop && prop.type === "boolean") return Boolean(raw);
    if (prop && (prop.type === "integer" || prop.type === "number")) {
        if (raw === "" || raw === null || raw === undefined) return "";
        const num = Number(raw);
        if (Number.isNaN(num)) return "";
        return prop.type === "integer" ? Math.trunc(num) : num;
    }
    return raw === null || raw === undefined ? "" : String(raw);
}

export function SchemaInput({ name, prop, value, required, onChange }) {
    const label = fieldLabel(name, prop);
    if (prop && prop.type === "array") {
        const opts = arrayItemOptions(prop.items);
        if (opts.length > 0) {
            const selected = Array.isArray(value) ? value : [];
            const selectedKeys = new Set(selected.map((v) => String(v)));
            const toggle = (opt) => {
                if (selectedKeys.has(opt.str)) {
                    onChange(name, (cur) => (Array.isArray(cur) ? cur : []).filter((v) => String(v) !== opt.str));
                } else {
                    onChange(name, (cur) => [...(Array.isArray(cur) ? cur : []), opt.value]);
                }
            };
            return html`
                <div class="plg2-field" data-schema-multi=${name} role="group" aria-label=${label}>
                    <span class="plg2-field-label">${label}${required ? " *" : ""}</span>
                    ${prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
                    <div class="plg2-multi-pills">
                        ${opts.map((opt) => {
                            const on = selectedKeys.has(opt.str);
                            return html`
                                <button
                                    key=${opt.str}
                                    type="button"
                                    class=${`plg2-multi-pill${on ? " on" : ""}`}
                                    data-multi-opt=${opt.str}
                                    aria-pressed=${on ? "true" : "false"}
                                    onClick=${() => toggle(opt)}
                                >${opt.label}</button>
                            `;
                        })}
                    </div>
                </div>
            `;
        }
    }
    if (prop && Array.isArray(prop.oneOf)) {
        const opts = oneOfOptions(prop.oneOf);
        if (opts.length > 0) {
            const strVal = value === undefined || value === null ? "" : String(value);
            const hasEmptyOpt = opts.some((o) => o.str === "");
            return html`
                <label class="plg2-field">
                    <span class="plg2-field-label">${label}${required ? " *" : ""}</span>
                    ${prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
                    <select
                        class="plg2-input"
                        name=${name}
                        value=${strVal}
                        required=${required}
                        onChange=${(e) => {
                            const nextStr = e.currentTarget.value;
                            const match = opts.find((o) => o.str === nextStr);
                            onChange(name, match ? match.value : nextStr);
                        }}
                    >
                        ${!hasEmptyOpt && html`<option value="">Select…</option>`}
                        ${opts.map((opt) => html`<option key=${opt.str} value=${opt.str}>${opt.label}</option>`)}
                    </select>
                </label>
            `;
        }
    }
    if (prop && Array.isArray(prop.enum) && prop.enum.length > 0) {
        return html`
            <label class="plg2-field">
                <span class="plg2-field-label">${label}${required ? " *" : ""}</span>
                ${prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
                <select
                    class="plg2-input"
                    name=${name}
                    value=${value === undefined || value === null ? "" : String(value)}
                    required=${required}
                    onChange=${(e) => onChange(name, e.currentTarget.value)}
                >
                    <option value="">Select…</option>
                    ${prop.enum.map((opt) => html`<option key=${String(opt)} value=${String(opt)}>${String(opt)}</option>`)}
                </select>
            </label>
        `;
    }
    if (prop && prop.type === "boolean") {
        return html`
            <label class="plg2-check-field">
                <input
                    type="checkbox"
                    name=${name}
                    checked=${Boolean(value)}
                    onChange=${(e) => onChange(name, e.currentTarget.checked)}
                />
                <span>${label}</span>
            </label>
        `;
    }
    if (prop && (prop.type === "integer" || prop.type === "number")) {
        return html`
            <label class="plg2-field">
                <span class="plg2-field-label">${label}${required ? " *" : ""}</span>
                ${prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
                <input
                    class="plg2-input"
                    type="number"
                    name=${name}
                    step=${prop.type === "integer" ? "1" : "any"}
                    value=${value === undefined || value === null ? "" : String(value)}
                    required=${required}
                    onInput=${(e) => onChange(name, coerceFieldValue(prop, e.currentTarget.value))}
                />
            </label>
        `;
    }
    if (prop && (prop.format === "multiline" || /body|note|comment|message|summary|description/i.test(name))) {
        return html`
            <label class="plg2-field">
                <span class="plg2-field-label">${label}${required ? " *" : ""}</span>
                ${prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
                <textarea
                    class="plg2-input"
                    name=${name}
                    rows="2"
                    value=${value === undefined || value === null ? "" : String(value)}
                    required=${required}
                    onInput=${(e) => onChange(name, e.currentTarget.value)}
                ></textarea>
            </label>
        `;
    }
    return html`
        <label class="plg2-field">
            <span class="plg2-field-label">${label}${required ? " *" : ""}</span>
            ${prop && prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
            <input
                class="plg2-input"
                type="text"
                name=${name}
                value=${value === undefined || value === null ? "" : String(value)}
                required=${required}
                onInput=${(e) => onChange(name, e.currentTarget.value)}
            />
        </label>
    `;
}

export function ActionNeedsSheet({ state, onClose, onSubmit, busy = false, error = "" }) {
    const [values, setValues] = useState({});
    const [localError, setLocalError] = useState("");

    useEffect(() => {
        if (!state) return;
        const prior = state.baseArgs && state.baseArgs.fields && typeof state.baseArgs.fields === "object"
            ? state.baseArgs.fields
            : {};
        setValues(initialFieldValues(state.fields, prior));
        setLocalError("");
    }, [state]);

    if (!state) return null;

    const title = (state.needs && state.needs.title) || state.actionTitle || state.tool;
    const desc = state.needs && state.needs.description ? state.needs.description : "";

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
        const prevFields = state.baseArgs && state.baseArgs.fields && typeof state.baseArgs.fields === "object"
            ? state.baseArgs.fields
            : {};
        const merged = {
            ...state.baseArgs,
            fields: { ...prevFields, ...collected },
        };
        setLocalError("");
        onSubmit(merged);
    };

    const shownErr = localError || error;

    return html`
        <${Sheet} open=${true} onClose=${onClose} label=${title}>
            <form
                class="plg2-sheet-form"
                data-action-needs-sheet="true"
                data-tool=${state.tool}
                onSubmit=${handleSubmit}
            >
                <div class="plg2-sheet-head">
                    <h3 class="plg2-sheet-title">${title}</h3>
                    <div class="plg-dim">
                        ${desc || html`Required fields for action <code>${state.tool}</code>`}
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
                ${shownErr && html`<div class="plg2-err-line" role="alert">${shownErr}</div>`}
                <div class="plg2-btnrow end">
                    <button type="button" class="plg-btn-sm ghost" onClick=${onClose}>Cancel</button>
                    <button type="submit" class="plg-btn-sm primary" disabled=${busy}>
                        ${busy ? "Sending…" : `Submit ${title}`}
                    </button>
                </div>
            </form>
        <//>
    `;
}

export function ActionConfirmBox({
    instance,
    actionRef,
    actionSpec = null,
    toolSchema = null,
    optionalNoteKey = "",
    runAction,
    onClose,
    onDone,
}) {
    const tool = (actionRef && actionRef.tool) || "";
    const presetArgs = (actionRef && actionRef.args && typeof actionRef.args === "object") ? actionRef.args : {};
    const effSchema = effectiveSchemaForArgs(toolSchema, presetArgs);
    const missing = missingRequiredFields(effSchema, presetArgs);
    const hasSchemaForm = missing.length > 0;
    const isDanger = Boolean(actionSpec && actionSpec.danger);
    const confirmTargetTitle = (actionSpec && actionSpec.title) || tool;
    const fields = hasSchemaForm ? editableFields(effSchema, presetArgs, missing) : [];
    const showOptionalNote = !hasSchemaForm && optionalNoteKey && effSchema && effSchema.properties && effSchema.properties[optionalNoteKey];

    const [values, setValues] = useState(() => {
        const init = {};
        for (const f of fields) {
            init[f.key] = f.prop && f.prop.type === "boolean"
                ? Boolean(presetArgs[f.key])
                : (presetArgs[f.key] ?? "");
        }
        if (showOptionalNote) init[optionalNoteKey] = presetArgs[optionalNoteKey] ?? "";
        return init;
    });
    const [confirmText, setConfirmText] = useState("");
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const [doneMsg, setDoneMsg] = useState("");
    const [needsState, setNeedsState] = useState(null);
    const [needsBusy, setNeedsBusy] = useState(false);
    const [needsError, setNeedsError] = useState("");

    const setField = (key, val) => {
        setValues((prev) => ({
            ...prev,
            [key]: typeof val === "function" ? val(prev[key]) : val,
        }));
        if (error) setError("");
    };

    const submitNeeds = async (merged) => {
        if (!needsState || needsBusy) return;
        setNeedsBusy(true);
        setNeedsError("");
        try {
            const retryRes = await runAction(instance, tool, merged, needsState.confirm ? { confirm: needsState.confirm } : {});
            if (!retryRes || !retryRes.ok) {
                setNeedsError((retryRes && retryRes.error) || "Action failed.");
                setNeedsBusy(false);
                return;
            }
            const nextNeeds = extractActionNeeds(retryRes);
            if (nextNeeds) {
                setNeedsState({
                    tool,
                    actionTitle: actionRef.title || confirmTargetTitle,
                    needs: nextNeeds,
                    fields: needsEditableFields(nextNeeds.inputSchema),
                    baseArgs: merged,
                    confirm: needsState.confirm,
                });
                setNeedsBusy(false);
                return;
            }
            setNeedsState(null);
            setNeedsBusy(false);
            setDoneMsg((retryRes && retryRes.message) || `${actionRef.title || tool} sent.`);
            if (onDone) onDone(retryRes);
        } catch (err) {
            setNeedsError(String((err && err.message) || err));
            setNeedsBusy(false);
        }
    };

    const submit = async (e) => {
        if (e && typeof e.preventDefault === "function") e.preventDefault();
        if (busy) return;
        const merged = { ...presetArgs };
        for (const f of fields) {
            const val = values[f.key];
            if (f.required && isMissingValue(val)) {
                setError(`Fill required field "${fieldLabel(f.key, f.prop)}".`);
                return;
            }
            if (!isMissingValue(val) || (f.prop && f.prop.type === "boolean")) {
                merged[f.key] = coerceFieldValue(f.prop, val);
            }
        }
        if (showOptionalNote && !isMissingValue(values[optionalNoteKey])) {
            merged[optionalNoteKey] = String(values[optionalNoteKey]).trim();
        }
        const trimmedConfirm = confirmText.trim();
        if (isDanger && trimmedConfirm !== confirmTargetTitle && trimmedConfirm !== tool) {
            setError(`Type "${confirmTargetTitle}" or "${tool}" to confirm.`);
            return;
        }
        setBusy(true);
        setError("");
        try {
            const res = await runAction(instance, tool, merged, isDanger ? { confirm: trimmedConfirm } : {});
            if (!res || !res.ok) {
                setError((res && res.error) || "Action failed.");
                setBusy(false);
                return;
            }
            const needs = extractActionNeeds(res);
            if (needs) {
                setBusy(false);
                setNeedsError("");
                setNeedsState({
                    tool,
                    actionTitle: actionRef.title || confirmTargetTitle,
                    needs,
                    fields: needsEditableFields(needs.inputSchema),
                    baseArgs: merged,
                    confirm: isDanger ? trimmedConfirm : "",
                });
                return;
            }
            setDoneMsg((res && res.message) || `${actionRef.title || tool} sent.`);
            setBusy(false);
            if (onDone) onDone(res);
        } catch (err) {
            setError(String((err && err.message) || err));
            setBusy(false);
        }
    };

    const toneClass = isDanger
        ? " danger"
        : (actionRef && actionRef.tone === "warn")
            ? " warn"
            : "";
    const title = `Confirm · ${actionRef.title || confirmTargetTitle} (${tool})`;

    if (doneMsg) {
        return html`
            <div class="plg2-inline-confirm" data-schema-form=${hasSchemaForm ? "true" : "false"} data-tool=${tool} role="status">
                <div class="plg2-inline-confirm-title">${doneMsg}</div>
                <div class="plg2-btnrow end">
                    <button class="plg-btn-sm ghost" type="button" onClick=${onClose}>Close</button>
                </div>
            </div>
        `;
    }

    const body = html`
        <div class="plg2-inline-confirm-title">${title}</div>
        ${hasSchemaForm && fields.map((f) => html`
            <${SchemaInput}
                key=${f.key}
                name=${f.key}
                prop=${f.prop}
                value=${values[f.key]}
                required=${f.required}
                onChange=${setField}
            />
        `)}
        ${showOptionalNote && html`
            <label class="plg2-field">
                <span class="plg2-field-label">${fieldLabel(optionalNoteKey, toolSchema.properties[optionalNoteKey])}</span>
                <input
                    class="plg2-input"
                    type="text"
                    name=${optionalNoteKey}
                    placeholder="Optional summary…"
                    value=${values[optionalNoteKey] || ""}
                    onInput=${(e) => setField(optionalNoteKey, e.currentTarget.value)}
                />
            </label>
        `}
        ${isDanger && html`
            <label class="plg2-field">
                <span class="plg2-field-label">Type "${confirmTargetTitle}" or "${tool}" to confirm</span>
                <input
                    class="plg2-input"
                    type="text"
                    name="__confirm"
                    data-danger-confirm="true"
                    value=${confirmText}
                    onInput=${(e) => { setConfirmText(e.currentTarget.value); if (error) setError(""); }}
                />
            </label>
        `}
        ${error && html`<div class="plg2-err-line" role="alert">${error}</div>`}
        <div class="plg2-btnrow end">
            <button class="plg-btn-sm ghost" type="button" onClick=${onClose}>Cancel</button>
            <button
                class=${`plg-btn-sm ${isDanger ? "danger" : (actionRef.tone === "warn" ? "warn" : "primary")}`}
                type=${hasSchemaForm ? "submit" : "button"}
                disabled=${busy}
                onClick=${hasSchemaForm ? undefined : submit}
            >${busy ? "Sending…" : `Submit ${actionRef.title || tool}`}</button>
        </div>
    `;

    const needsSheet = needsState ? html`
        <${ActionNeedsSheet}
            state=${needsState}
            busy=${needsBusy}
            error=${needsError}
            onClose=${() => {
                setNeedsState(null);
                setNeedsError("");
                if (onClose) onClose();
            }}
            onSubmit=${submitNeeds}
        />
    ` : null;

    if (hasSchemaForm) {
        return html`
            <${Fragment}>
                <form
                    class=${`plg2-inline-confirm${toneClass}`}
                    data-schema-form="true"
                    data-tool=${tool}
                    onSubmit=${submit}
                    onClick=${(e) => e.stopPropagation()}
                >${body}</form>
                ${needsSheet}
            <//>
        `;
    }

    return html`
        <${Fragment}>
            <div
                class=${`plg2-inline-confirm${toneClass}`}
                data-schema-form="false"
                data-tool=${tool}
                onClick=${(e) => e.stopPropagation()}
            >${body}</div>
            ${needsSheet}
        <//>
    `;
}
