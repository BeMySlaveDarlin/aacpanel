// Landing page for /share#...: stores the fragment in IndexedDB and opens /app.
// It runs without sign-in or panel data, so anything shown to the person is text only.
import { addShare, parseShareHash } from "./share/store.js";

export async function runSharePage({
    hash = typeof location !== "undefined" ? location.hash : "",
    save = addShare,
    go = (url) => { location.replace(url); },
    statusEl = typeof document !== "undefined" ? document.getElementById("status") : null,
} = {}) {
    const parsed = parseShareHash(hash);
    if (parsed) {
        try {
            await save(parsed);
        } catch (err) {
            if (statusEl) {
                const reason = err && err.message ? String(err.message) : "browser storage refused the item";
                statusEl.textContent = `Could not save shared item: ${reason}`;
                const link = statusEl.ownerDocument && statusEl.ownerDocument.createElement("a");
                if (link) {
                    link.href = "/app";
                    link.textContent = "Open aacpanel";
                    const parent = statusEl.parentNode || statusEl;
                    parent.appendChild(link);
                }
            }
            return { saved: false, redirected: false, item: parsed };
        }
    }
    go("/app");
    return { saved: Boolean(parsed), redirected: true, item: parsed };
}

if (typeof document !== "undefined" && document.getElementById("status")) {
    runSharePage();
}
