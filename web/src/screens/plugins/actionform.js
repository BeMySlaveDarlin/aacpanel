// Inline confirmation and JSON Schema form builder for plugin actions.
// Renders on the page without modals, drawers, or popups.
import { useState } from "preact/hooks";

import { html } from "../../html.js";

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
    if (prop && Array.isArray(prop.enum) && prop.enum.length > 0) {
        return html`
            <label class="plg2-field">
                <span class="plg2-field-label">${label}${required ? " *" : ""}</span>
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

    const setField = (key, val) => {
        setValues((prev) => ({ ...prev, [key]: val }));
        if (error) setError("");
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

    if (hasSchemaForm) {
        return html`
            <form
                class=${`plg2-inline-confirm${toneClass}`}
                data-schema-form="true"
                data-tool=${tool}
                onSubmit=${submit}
                onClick=${(e) => e.stopPropagation()}
            >${body}</form>
        `;
    }

    return html`
        <div
            class=${`plg2-inline-confirm${toneClass}`}
            data-schema-form="false"
            data-tool=${tool}
            onClick=${(e) => e.stopPropagation()}
        >${body}</div>
    `;
}
