// Generic renderer for plugin "tiles" views (status cards and per-tile actions).
import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { ActionConfirmBox, findActionSpec } from "./actionform.js";
import { PluginTime } from "./time.js";

export function PluginTilesView({
    data,
    viewDef,
    instance,
    manifestActions,
    actionSchemas,
    runAction,
    onOpen,
    onRefresh,
}) {
    const tiles = Array.isArray(data && data.tiles) ? data.tiles : [];
    const openView = viewDef && viewDef.open ? viewDef.open : "";
    const [active, setActive] = useState(null);

    if (tiles.length === 0) {
        return html`<p class="empty">No status tiles reported.</p>`;
    }

    return html`
        <div class="plg2-tiles-wrap" data-plugin-view-kind="tiles">
            ${(data.title || data.updatedAt) && html`
                <div class="plg-prmeta">
                    ${data.title && html`<strong>${data.title}</strong>`}
                    ${data.updatedAt && html`<${PluginTime} value=${data.updatedAt} className="plg-dim" />`}
                </div>
            `}
            <div class="plg-tiles">
                ${tiles.map((tile, idx) => {
                    const tileKey = tile.id || `${tile.label}:${idx}`;
                    const tileActions = Array.isArray(tile.actions) ? tile.actions : [];
                    const isActive = active && active.key === tileKey ? active.action : null;
                    const canOpen = Boolean(openView && onOpen && tile.openArgs && typeof tile.openArgs === "object");
                    return html`
                        <div
                            key=${tileKey}
                            class="plg-tile"
                            data-plugin-tile=${tile.id || String(idx)}
                            data-tone=${tile.tone || "idle"}
                        >
                            <div class="plg-tile-head">
                                ${canOpen
                                    ? html`<button
                                        type="button"
                                        class="plg-tile-open"
                                        onClick=${() => onOpen(openView, tile.openArgs, tile.label, tile)}
                                    >${tile.label}</button>`
                                    : html`<span class="plg-tile-name">${tile.label}</span>`}
                                ${tile.url && html`
                                    <a
                                        class="plg-tile-link"
                                        href=${tile.url}
                                        target="_blank"
                                        rel="noopener noreferrer"
                                    >↗</a>
                                `}
                            </div>
                            <div class="plg-tile-val">${tile.value}</div>
                            ${tile.hint && html`<div class="plg-tile-sub">${tile.hint}</div>`}
                            ${tileActions.length > 0 && html`
                                <div class="plg-tile-acts">
                                    ${tileActions.map((act, aIdx) => html`
                                        <button
                                            key=${`${act.tool}:${aIdx}`}
                                            type="button"
                                            class=${`plg-btn-sm${act.primary ? " primary" : ""}${act.tone === "warn" ? " warn" : ""}${act.tone === "bad" ? " danger" : ""}`}
                                            data-tile-action=${act.tool}
                                            onClick=${() => setActive((cur) => (
                                                cur && cur.key === tileKey && cur.action.tool === act.tool
                                                    ? null
                                                    : { key: tileKey, action: act }
                                            ))}
                                        >${act.title || act.tool}</button>
                                    `)}
                                </div>
                            `}
                            ${isActive && html`
                                <${ActionConfirmBox}
                                    key=${`${tileKey}:${isActive.tool}`}
                                    instance=${instance}
                                    actionRef=${isActive}
                                    actionSpec=${findActionSpec(manifestActions, isActive.tool)}
                                    toolSchema=${actionSchemas && actionSchemas[isActive.tool]}
                                    runAction=${runAction}
                                    onClose=${() => setActive(null)}
                                    onDone=${() => { if (onRefresh) onRefresh(); }}
                                />
                            `}
                        </div>
                    `;
                })}
            </div>
        </div>
    `;
}
