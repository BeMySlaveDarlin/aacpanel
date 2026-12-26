import { useState } from "preact/hooks";
import { html } from "../html.js";
import { useAction } from "../actions/gate.js";
import { knows, whyNot } from "../exec.js";

const RELEASE_RE = /^(\d+)\.(\d+)\.(\d+)(?:-|$)/;

// compareRelease compares the X.Y.Z numbers of two release strings, ignoring
// any suffix: returns -1, 0, 1, or null when either is unreadable.
export function compareRelease(a, b) {
    const ma = typeof a === "string" && RELEASE_RE.exec(a.trim());
    const mb = typeof b === "string" && RELEASE_RE.exec(b.trim());
    if (!ma || !mb) return null;
    for (let i = 1; i <= 3; i++) {
        const diff = Number(ma[i]) - Number(mb[i]);
        if (diff !== 0) return diff < 0 ? -1 : 1;
    }
    return 0;
}

export function claudeView(claude, exec) {
    const channel = claude?.channel === "stable" ? "stable" : "latest";
    const schedule = claude?.version && !claude?.nonNative ? (claude.autoUpdate ? "Auto-update daily" : "Auto-update off") : "";
    const out = {
        version: claude?.version || "unknown",
        channel,
        schedule,
        hint: claude?.version ? "Release channel not checked yet" : "Not installed natively",
        newer: "",
        checkTitle: "",
        canUpdate: knows(exec, "claude.update"),
        updateTitle: whyNot(exec, "claude.update"),
    };
    if (claude?.nonNative) {
        out.hint = "Not from the native installer · updates are not checked here";
        out.canUpdate = false;
        out.updateTitle = "Only native Claude installations can be updated here";
    } else {
        const cmp = claude?.latest && claude?.version ? compareRelease(claude.latest, claude.version) : null;
        const rejCmp = claude?.rejected && claude?.version ? compareRelease(claude.rejected, claude.version) : null;
        const rejected = rejCmp !== null && rejCmp > 0 && (!claude.latest || (cmp !== null && cmp > 0 && (compareRelease(claude.latest, claude.rejected) ?? 0) <= 0));
        const checkErr = claude?.latestError || "";
        if (rejected) {
            out.hint = `${claude.rejected} did not pass the feed check, stayed on ${claude.version}`;
            out.checkTitle = checkErr;
        } else if (cmp !== null && cmp > 0) {
            out.hint = "";
            out.newer = claude.latest;
            out.checkTitle = checkErr;
        } else if (checkErr) {
            out.hint = `Could not check the ${channel} channel`;
            out.checkTitle = checkErr;
        } else if (cmp !== null) {
            out.hint = `Up to date · ${channel} channel`;
        }
    }
    return out;
}

const ALL_AGENTS = ["codex", "claude", "agy"];

// visibleAgents returns the agents shown in the Agents card in display order:
// every agent when the host names none, otherwise only those in AACP_AGENTS.
export function visibleAgents(agents) {
    if (!Array.isArray(agents) || agents.length === 0) return ALL_AGENTS.slice();
    return ALL_AGENTS.filter((id) => agents.includes(id));
}

export function Programs({ programs, agents, exec, onDone }) {
    const run = useAction();
    const [busy, setBusy] = useState("");
    const shown = visibleAgents(agents);
    if (shown.length === 0) return null;
    const update = async (kind) => {
        setBusy(kind);
        try {
            const result = await run(kind, "host");
            if (result.ok) onDone?.();
        } finally {
            setBusy("");
        }
    };
    const showCodex = shown.includes("codex");
    const showClaude = shown.includes("claude");
    const showAgy = shown.includes("agy");
    const claude = showClaude ? claudeView(programs?.claude, exec) : null;
    return html`
        <section class="card programs" aria-label="Agent versions">
            <h3>Agents</h3>
            ${showCodex && html`
                <div class="program-row">
                    <div><strong>Codex</strong><span class="program-version">${programs?.codex?.version || "unknown"}</span>
                        <p class="hint">Updated by the panel · every six hours</p></div>
                    <button class="btn" type="button" disabled=${!!busy || !knows(exec, "codex.update")}
                        title=${whyNot(exec, "codex.update")} onClick=${() => update("codex.update")}>
                        ${busy === "codex.update" ? "Updating…" : "Update now"}
                    </button>
                </div>
                ${programs?.codex?.verdict && html`
                    <details class="program-verdict"><summary>Codex ${programs.codex.checkedVersion || ""} · ${programs.codex.verdict}</summary>
                        <pre>${programs.codex.detail}</pre></details>
                `}
                ${programs?.codex?.updateError && html`<p class="hint">${programs.codex.updateError}</p>`}
                ${Object.entries(programs?.codex?.restartPending || {}).map(([contour, reason]) => html`
                    <p class="hint" key=${contour}>${contour}: ${reason}</p>
                `)}
            `}
            ${showClaude && html`
                <div class="program-row">
                    <div><strong>Claude</strong><span class="program-version">${claude.version}</span>
                        ${claude.newer ? html`
                            <p class="program-new">${claude.newer} is out · ${claude.channel} channel</p>
                            ${claude.checkTitle && html`<p class="hint" title=${claude.checkTitle}>Could not refresh the ${claude.channel} channel</p>`}
                            ${claude.schedule && html`<p class="hint">${claude.schedule}</p>`}
                        ` : html`
                            <p class="hint" title=${claude.checkTitle || undefined}>${claude.schedule ? `${claude.hint} · ${claude.schedule}` : claude.hint}</p>
                        `}</div>
                    <button class=${claude.newer ? "btn primary" : "btn"} type="button" disabled=${!!busy || !claude.canUpdate}
                        title=${claude.updateTitle} onClick=${() => update("claude.update")}>
                        ${busy === "claude.update" ? "Updating…" : "Update now"}
                    </button>
                </div>
                ${programs?.claude?.verdict && html`
                    <details class="program-verdict"><summary>Claude ${programs.claude.checkedVersion || ""} · ${programs.claude.verdict}</summary>
                        <pre>${programs.claude.detail}</pre></details>
                `}
                ${programs?.claude?.updateError && html`<p class="hint">${programs.claude.updateError}</p>`}
            `}
            ${showAgy && html`
                <div class="program-row">
                    <div><strong>Gemini</strong><span class="program-version">${programs?.agy?.version || "unknown"}</span>
                        <p class="hint">Updated outside the panel</p></div>
                </div>
            `}
        </section>
    `;
}
