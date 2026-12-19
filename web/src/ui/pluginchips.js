// Textless plugin chips shown in the contour strip on phone and desktop.
import { html } from "../html.js";
import { Icon } from "./icons.js";

function pluginIcon(key) {
    if (key && typeof Icon[key] === "function") return Icon[key]();
    return Icon.plug();
}

function segmentLabel(chip, seg) {
    return seg.label || [chip.name, seg.view, seg.value].filter(Boolean).join(" ");
}

export function PluginStrip({ chips, variant, active = null, onOpen }) {
    if (!chips || chips.length === 0) return null;
    return html`
        <div class=${`plg-strip ${variant}`} role="toolbar" aria-label="Plugins">
            ${chips.map((chip) => {
                const isPluginActive = Boolean(active && active.id === chip.id);
                if (chip.segments.length === 1 && !chip.segments[0].icon) {
                    const seg = chip.segments[0];
                    const isActive = isPluginActive && (!active.view || active.view === seg.view);
                    const label = segmentLabel(chip, seg);
                    return html`
                        <button
                            key=${chip.id}
                            type="button"
                            class=${`plg-badge plg-seg${isActive ? " on" : ""}`}
                            data-plugin=${chip.id}
                            data-view=${seg.view}
                            data-tone=${seg.tone}
                            data-placeholder=${chip.placeholder ? "true" : undefined}
                            data-fault=${chip.status && (chip.status.state === "error" || chip.status.state === "needs_secret" || chip.status.state === "needs_update") ? chip.status.state : undefined}
                            aria-label=${label}
                            title=${label}
                            aria-current=${isActive ? "page" : undefined}
                            onClick=${() => onOpen && onOpen(chip, seg)}
                        >
                            ${pluginIcon(chip.icon)}
                            <span class="plg-badge-val">${seg.value}</span>
                        </button>
                    `;
                }
                const chipLabel = chip.label || chip.name;
                return html`
                    <div
                        key=${chip.id}
                        class=${`plg-badge plg-multi${isPluginActive ? " on" : ""}`}
                        role="group"
                        data-plugin=${chip.id}
                        data-tone=${chip.tone}
                        data-fault=${chip.status && (chip.status.state === "error" || chip.status.state === "needs_secret" || chip.status.state === "needs_update") ? chip.status.state : undefined}
                        aria-label=${chipLabel}
                    >
                        <span class="plg-badge-brand" aria-hidden="true">${pluginIcon(chip.icon)}</span>
                        ${chip.segments.map((seg, idx) => {
                            const isActive = isPluginActive && (!active.view || active.view === seg.view);
                            const label = segmentLabel(chip, seg);
                            return html`
                                <button
                                    key=${`${seg.view || seg.icon || idx}:${idx}`}
                                    type="button"
                                    class=${`plg-seg${isActive ? " on" : ""}`}
                                    data-plugin=${chip.id}
                                    data-view=${seg.view}
                                    data-tone=${seg.tone}
                                    aria-label=${label}
                                    title=${label}
                                    aria-current=${isActive ? "page" : undefined}
                                    onClick=${() => onOpen && onOpen(chip, seg)}
                                >
                                    ${seg.icon ? pluginIcon(seg.icon) : null}
                                    <span class="plg-badge-val">${seg.value}</span>
                                </button>
                            `;
                        })}
                    </div>
                `;
            })}
        </div>
    `;
}
