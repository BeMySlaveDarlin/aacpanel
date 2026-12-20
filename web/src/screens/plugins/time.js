// Formats ISO timestamps returned by plugins as relative age via ago()
// while leaving pre-formatted labels intact.
import { html } from "../../html.js";
import { ago } from "../../format.js";

const ISO_TIMESTAMP = /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2})?$/;

export function formatPluginTime(value) {
    if (typeof value !== "string") return { text: "", title: undefined };
    const raw = value.trim();
    if (!raw) return { text: "", title: undefined };
    if (ISO_TIMESTAMP.test(raw) && Number.isFinite(Date.parse(raw))) {
        return { text: ago(raw), title: raw };
    }
    return { text: raw, title: undefined };
}

export function PluginTime({ value, className }) {
    const { text, title } = formatPluginTime(value);
    if (!text) return null;
    return html`<span class=${className} title=${title}>${text}</span>`;
}
