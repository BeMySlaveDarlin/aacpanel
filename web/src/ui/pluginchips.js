// Textless plugin chips shown in the contour strip on phone and desktop.
import { html } from "../html.js";
import { Icon } from "./icons.js";

function safeMaskUrl(url) {
    if (typeof url !== "string") return "";
    const trimmed = url.trim();
    if (!trimmed || /[\x00-\x1f\x7f]/.test(trimmed)) return "";
    return trimmed.replace(/["\\]/g, "\\$&");
}

export function pluginIcon(key, url = "") {
    if (key && Object.hasOwn(Icon, key) && typeof Icon[key] === "function") return Icon[key]();
    const safe = safeMaskUrl(url);
    if (safe) {
        return html`<span
            class="plg-icon-mask"
            data-icon-url=${url.trim()}
            aria-hidden="true"
            style=${`-webkit-mask-image:url("${safe}");mask-image:url("${safe}")`}
        ></span>`;
    }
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
                if (chip.segments.length === 1 && !chip.segments[0].icon && !chip.segments[0].iconUrl) {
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
                            ${pluginIcon(chip.icon, chip.iconUrl)}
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
                        <span class="plg-badge-brand" aria-hidden="true">${pluginIcon(chip.icon, chip.iconUrl)}</span>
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
                                    ${(seg.icon || seg.iconUrl) ? pluginIcon(seg.icon, seg.iconUrl) : null}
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
