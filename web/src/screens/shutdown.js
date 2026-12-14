import { useState } from "preact/hooks";
import { html } from "../html.js";
import { useAction } from "../actions/gate.js";
import { knows, whyNot } from "../exec.js";

function activeCount(sessions) {
    return (sessions || []).filter((s) => s.sessionId && s.session && !s.outside && s.transport !== "bg" && !s.sleeping).length;
}

export function HostShutdown({ shutdown, sessions, exec, onDone }) {
    const run = useAction();
    const [busy, setBusy] = useState(false);

    const running = shutdown?.state === "running";
    const allowed = knows(exec, "host.shutdown");
    const offReason = whyNot(exec, "host.shutdown");
    const live = activeCount(sessions);

    const start = async () => {
        setBusy(true);
        try {
            const result = await run("host.shutdown", "host", {});
            if (result.ok) onDone?.();
        } finally {
            setBusy(false);
        }
    };

    const cancel = async () => {
        setBusy(true);
        try {
            const result = await run("host.shutdown", "host", { cancel: true });
            if (result.ok) onDone?.();
        } finally {
            setBusy(false);
        }
    };

    const summary = running
        ? shutdown.detail || "Shutdown notice sent"
        : shutdown?.state === "done" || shutdown?.state === "cancelled"
        ? shutdown.detail || "Last shutdown finished"
        : live > 0
        ? `Ask ${live} active ${live === 1 ? "session" : "sessions"} to save notes, stop background work, and call session_ready before poweroff`
        : "No active sessions to notify before poweroff";

    return html`
        <section class="card hostshutdown" aria-label="Host shutdown">
            <h3>Host shutdown</h3>
            <div class="panelrow">
                <div>
                    <strong>${running ? "Shutdown in progress" : "Prepare sessions for shutdown"}</strong>
                    <p class="hint">${summary}</p>
                    ${running && shutdown.waiting?.length > 0 && html`<p class="hint">Waiting on: ${shutdown.waiting.join(", ")}</p>`}
                    ${shutdown?.ready?.length > 0 && html`<p class="hint">Ready: ${shutdown.ready.join(", ")}</p>`}
                    ${!running && shutdown?.state === "done" && shutdown.unfinished?.length > 0 && html`<p class="hint">Unfinished: ${shutdown.unfinished.join(", ")}</p>`}
                </div>
                ${running
                    ? html`<button class="btn" type="button" disabled=${busy || !allowed} title=${offReason} onClick=${cancel}>${busy ? "Cancelling…" : "Cancel"}</button>`
                    : html`<button class="btn danger" type="button" disabled=${busy || !allowed} title=${offReason} onClick=${start}>${busy ? "Starting…" : "Shut down all"}</button>`}
            </div>
        </section>
    `;
}
