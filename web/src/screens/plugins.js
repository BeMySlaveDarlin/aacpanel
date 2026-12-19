// Placeholder routes for the contour plugin list and individual plugin view.
import { useEffect, useState } from "preact/hooks";

import { html } from "../html.js";
import { useContourChips } from "../data/plugins.js";
import { BackHead, useBackClose } from "../ui/back.js";
import { Icon } from "../ui/icons.js";

export function ContourPlugins({ contour = 0, name = "", onBack, onOpenPlugin }) {
    const close = useBackClose(true, onBack);
    const chips = useContourChips(contour, name);
    return html`
        <${BackHead} onBack=${close} label="back to sessions">
            <h2>Plugins${name ? ` · ${name}` : ""}</h2>
        <//>
        <section
            class="plg-stub"
            data-plugin-route="list"
            data-contour=${contour || 0}
            aria-label=${name ? `Plugins in ${name}` : "Plugins"}
        >
            ${chips.length === 0
                ? html`<p class="empty">No plugins installed on ${name || "this contour"} yet.</p>`
                : html`
                    <div class="plg-stub-list">
                        ${chips.map((chip) => html`
                            <button
                                key=${chip.id}
                                type="button"
                                class="plg-stub-row"
                                data-plugin=${chip.id}
                                onClick=${() => onOpenPlugin && onOpenPlugin({
                                    contour,
                                    name,
                                    plugin: chip,
                                    view: (chip.segments[0] && chip.segments[0].view) || "",
                                })}
                            >
                                <span class="plg-stub-name">${chip.name}</span>
                                <span class="chev">${Icon.chevron()}</span>
                            </button>
                        `)}
                    </div>
                `}
        </section>
    `;
}

export function PluginPage({ contour = 0, name = "", plugin, view = "", onBack }) {
    const close = useBackClose(true, onBack);
    const pluginId = (plugin && plugin.id) || "";
    const pluginName = (plugin && plugin.name) || pluginId || "Plugin";
    const tabs = [];
    for (const seg of (plugin && plugin.segments) || []) {
        if (seg.view && !tabs.includes(seg.view)) tabs.push(seg.view);
    }
    if (view && !tabs.includes(view)) tabs.push(view);
    const initial = view || tabs[0] || "";
    const [activeView, setActiveView] = useState(initial);
    useEffect(() => {
        setActiveView(view || tabs[0] || "");
    }, [pluginId, view]);

    return html`
        <${BackHead} onBack=${close} label="back to sessions">
            <h2>${pluginName}</h2>
            ${name && html`<span class="where">${name}</span>`}
        <//>
        <section
            class="plg-stub"
            data-plugin-route="plugin"
            data-plugin=${pluginId}
            data-view=${activeView}
            aria-label=${pluginName}
        >
            ${tabs.length > 0 && html`
                <div class="pztabs plg-stub-tabs" role="tablist" aria-label=${`${pluginName} views`}>
                    ${tabs.map((tabId) => html`
                        <button
                            key=${tabId}
                            type="button"
                            role="tab"
                            class="pztab"
                            data-view=${tabId}
                            aria-selected=${tabId === activeView ? "true" : "false"}
                            onClick=${() => setActiveView(tabId)}
                        >${tabId}</button>
                    `)}
                </div>
            `}
            <p class="empty">${activeView ? `${pluginName} · ${activeView}` : pluginName}</p>
        </section>
    `;
}
