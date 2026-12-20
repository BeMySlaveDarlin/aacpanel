// Generic renderer for plugin "toggle" views (list of items with on/off switches).
import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { ActionConfirmBox, findActionSpec, missingRequiredFields } from "./actionform.js";
import { PluginTime } from "./time.js";

function ToggleRow({ item, instance, manifestActions, actionSchemas, runAction, onRefresh }) {
    const [activeAction, setActiveAction] = useState(null);
    const [busy, setBusy] = useState(false);
    const [status, setStatus] = useState({ error: "", done: "" });
    const isOn = item.state === "on";
    const rowActions = Array.isArray(item.actions) ? item.actions : [];

    const runDirect = async (actRef) => {
        if (!actRef || !actRef.tool || busy) return;
        const spec = findActionSpec(manifestActions, actRef.tool);
        const schema = actionSchemas && actionSchemas[actRef.tool];
        const missing = missingRequiredFields(schema, actRef.args || {});
        if (missing.length > 0 || (spec && spec.danger)) {
            setActiveAction(actRef);
            return;
        }
        setBusy(true);
        setStatus({ error: "", done: "" });
        try {
            const res = await runAction(instance, actRef.tool, actRef.args || {});
            if (!res || !res.ok) {
                setStatus({ error: (res && res.error) || "Action failed.", done: "" });
                setBusy(false);
                return;
            }
            setStatus({ error: "", done: (res && res.message) || `${actRef.title || actRef.tool} sent.` });
            setBusy(false);
            if (onRefresh) onRefresh();
        } catch (err) {
            setStatus({ error: String((err && err.message) || err), done: "" });
            setBusy(false);
        }
    };

    const handleSwitch = () => {
        const target = isOn ? item.off : item.on;
        runDirect(target);
    };

    return html`
        <div
            class="plg-toggle-row"
            data-toggle-item=${item.id}
            data-toggle-state=${item.state}
            data-tone=${item.tone || (isOn ? "ok" : "idle")}
        >
            <div class="plg-toggle-top">
                <div class="plg-toggle-title">
                    <span class="plg-chip-dot" data-tone=${item.tone || (isOn ? "ok" : "idle")}></span>
                    <span>${item.label}</span>
                    <span class="plg-status-pill" data-tone=${isOn ? "ok" : (item.state === "unknown" ? "warn" : "idle")}>
                        ${item.state}
                    </span>
                </div>
                <button
                    type="button"
                    role="switch"
                    class=${`plg-switch${isOn ? " on" : ""}`}
                    data-toggle-switch=${item.id}
                    aria-checked=${isOn ? "true" : "false"}
                    aria-label=${`${isOn ? "Turn off" : "Turn on"} ${item.label}`}
                    disabled=${busy}
                    onClick=${handleSwitch}
                >
                    <span class="plg-switch-thumb"></span>
                </button>
            </div>
            ${item.hint && html`<div class="plg-toggle-meta">${item.hint}</div>`}
            ${rowActions.length > 0 && html`
                <div class="plg-practs">
                    ${rowActions.map((act, idx) => html`
                        <button
                            key=${`${act.tool}:${idx}`}
                            type="button"
                            class=${`plg-btn-sm${act.primary ? " primary" : " ghost"}`}
                            data-toggle-action=${act.tool}
                            onClick=${() => setActiveAction((cur) => (cur && cur.tool === act.tool ? null : act))}
                        >${act.title || act.tool}</button>
                    `)}
                </div>
            `}
            ${status.done && html`<div class="plg-ok plg-toggle-note" role="status">${status.done}</div>`}
            ${status.error && html`<div class="plg2-err-line" role="alert">${status.error}</div>`}
            ${activeAction && html`
                <${ActionConfirmBox}
                    key=${`${item.id}:${activeAction.tool}`}
                    instance=${instance}
                    actionRef=${activeAction}
                    actionSpec=${findActionSpec(manifestActions, activeAction.tool)}
                    toolSchema=${actionSchemas && actionSchemas[activeAction.tool]}
                    runAction=${runAction}
                    onClose=${() => setActiveAction(null)}
                    onDone=${() => { if (onRefresh) onRefresh(); }}
                />
            `}
        </div>
    `;
}

export function PluginToggleView({
    data,
    instance,
    manifestActions,
    actionSchemas,
    runAction,
    onRefresh,
}) {
    const items = Array.isArray(data && data.items) ? data.items : [];
    if (items.length === 0) {
        return html`<p class="empty">No toggles declared.</p>`;
    }

    return html`
        <div class="plg2-toggle-wrap" data-plugin-view-kind="toggle">
            ${(data.title || data.updatedAt) && html`
                <div class="plg-prmeta">
                    ${data.title && html`<strong>${data.title}</strong>`}
                    ${data.updatedAt && html`<${PluginTime} value=${data.updatedAt} className="plg-dim" />`}
                </div>
            `}
            <div class="plg-toggle-list">
                ${items.map((item) => html`
                    <${ToggleRow}
                        key=${item.id}
                        item=${item}
                        instance=${instance}
                        manifestActions=${manifestActions}
                        actionSchemas=${actionSchemas}
                        runAction=${runAction}
                        onRefresh=${onRefresh}
                    />
                `)}
            </div>
        </div>
    `;
}
