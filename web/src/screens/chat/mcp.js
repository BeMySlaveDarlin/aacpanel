// The MCP servers of a session on the stream, as its claude reports them: the
// list by where each server comes from, and one server with what can be done
// to it. The panel asks the session each time the screen opens, so what it
// shows is the session's word now, not a copy from earlier.
//
// A codex thread is read the way that starts none of its servers: codex
// starts every stdio server anew to discover them, and a sheet opened in
// passing would put a process of each on the host every time. The thread
// answers for each server by name instead, which cannot tell a server edited
// in config.toml since the thread started — it reads as the thread runs it.
// The check against config is the discovery, asked for by a button.

import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { useToast } from "../../ui/toasts.js";
import { useAction } from "../../actions/gate.js";
import { knows, whyNot } from "../../exec.js";
import { plural } from "../../format.js";

export const MCP_TITLE = "MCP servers";

// Where a server comes from, in the order the client lists them.
const GROUPS = [
    { id: "user", title: "User" },
    { id: "project", title: "Project" },
    { id: "local", title: "Local" },
    { id: "claudeai", title: "claude.ai" },
    { id: "plugin", title: "Plugins and built-in" },
];

// statusOf says how a server stands, in the words and the tone of the client.
export function statusOf(server) {
    const tools = (server.tools || []).length;
    switch (server.status) {
    case "connected":
        if (server.source === "mcp_config.json" && tools === 0) {
            return { tone: "ok", word: "connected", note: "configured" };
        }
        return { tone: "ok", word: "connected", note: `${tools} ${plural(tools, "tool", "tools")}` };
    case "needs-auth":
        return { tone: "warn", word: "needs authentication", note: "needs authentication" };
    case "pending":
        return { tone: "off", word: "connecting", note: "connecting" };
    case "disabled":
        return { tone: "off", word: "disabled", note: "disabled" };
    case "failed":
        // A server with no address was never set up, and the client says so
        // rather than calling it broken.
        if (/^No URL configured/i.test(server.error || "")) {
            return { tone: "off", word: "not configured", note: "not configured" };
        }
        return { tone: "crit", word: "failed", note: server.error ? "" : "failed" };
    // The states only a codex thread has, in codex's words.
    case "starting":
        return { tone: "off", word: "starting", note: "starting" };
    case "not-started":
        return { tone: "off", word: "not started", note: "not started" };
    case "cancelled":
        return { tone: "off", word: "cancelled", note: "cancelled" };
    case "changed":
        // Codex has no word for a server whose configuration changed after
        // the thread started it: the thread keeps the one it started.
        return { tone: "warn", word: "config changed since the thread started", note: "config changed" };
    default:
        return { tone: "off", word: server.status || "unknown", note: server.status || "" };
    }
}

// groupsOf lays the servers out by where they come from; a source the list
// does not know goes last, under its own name.
export function groupsOf(servers) {
    const known = new Map(GROUPS.map((g) => [g.id, { ...g, servers: [] }]));
    const other = new Map();
    for (const s of servers || []) {
        const id = s.source || s.scope || "other";
        const group = known.get(id) || other.get(id) || { id, title: id, servers: [] };
        if (!known.has(id)) other.set(id, group);
        group.servers.push(s);
    }
    return [...known.values(), ...other.values()].filter((g) => g.servers.length);
}

function useMcp(name, tick, discover) {
    const [answer, setAnswer] = useState(null);
    useEffect(() => {
        let alive = true;
        setAnswer(null);
        const url = `/api/session/mcp?name=${encodeURIComponent(name)}${discover ? "&discover=1" : ""}`;
        fetch(url, { credentials: "same-origin" })
            .then(async (r) => {
                if (!r.ok) throw new Error((await r.text()).trim() || `the server answered ${r.status}`);
                return r.json();
            })
            .then((body) => { if (alive) setAnswer(body); })
            .catch((err) => { if (alive) setAnswer({ state: "unknown", reason: String(err.message || err) }); });
        return () => { alive = false; };
    }, [name, tick, discover]);
    return answer;
}

// McpSheet is what /mcp opens in a session on the stream. Codex sets its
// servers in its config; reconnecting the panel's server restarts every
// server of the thread. Asking again only reads the thread's connections.
export function McpSheet({ name, exec }) {
    const [tick, setTick] = useState(0);
    const [open, setOpen] = useState("");
    const [discover, setDiscover] = useState(false);
    const data = useMcp(name, tick, discover);
    const again = () => { setDiscover(false); setTick((n) => n + 1); };
    const check = () => { setDiscover(true); setTick((n) => n + 1); };

    const head = html`
        <div class="shead cmdtitle">
            <span class="cmdhead">${MCP_TITLE}</span>
            <button class="cmdcopy" type="button" aria-label="ask the session again" onClick=${again}>
                ${Icon.refresh()}
            </button>
        </div>
    `;
    if (!data) {
        const wait = discover ? "Starting every server to check it against the config…" : "Asking the session…";
        return html`<div class="cmdsheet">${head}<p class="cmdnote">${wait}</p></div>`;
    }
    if (data.state !== "ok") {
        return html`<div class="cmdsheet">${head}<p class="cmdnote">${data.reason || "The session did not answer."}</p></div>`;
    }
    if (data.transport !== "stream") {
        return html`
            <div class="cmdsheet">${head}
                <p class="cmdnote">This session lives in tmux: its servers are on its own screen, /mcp with keys.
                    The panel lists them for a session on the stream.</p>
            </div>
        `;
    }
    const servers = data.servers || [];
    const chosen = open && servers.find((s) => s.name === open);
    if (chosen) {
        return html`<${McpServer} name=${name} exec=${exec} server=${chosen} codex=${data.agent === "codex"}
                                  agy=${data.agent === "agy"} onBack=${() => setOpen("")} onDone=${again} />`;
    }
    return html`
        <div class="cmdsheet">
            ${head}
            <p class="cmdsum">${servers.length} ${plural(servers.length, "server", "servers")}</p>
            ${groupsOf(servers).map((g) => html`
                <section key=${g.id} class="cmdsec">
                    <div class="cmdsechead"><span>${g.title}</span></div>
                    <ul class="mcplist">
                        ${g.servers.map((s) => {
                            const st = statusOf(s);
                            return html`
                                <li key=${s.name}>
                                    <button type="button" class="mcprow" onClick=${() => setOpen(s.name)}>
                                        <i class=${`mcpdot ${st.tone}`} aria-hidden="true"></i>
                                        <span class="cmdname">${s.name}</span>
                                        <span class="cmdrownote">${st.note}</span>
                                        <span class="crgo">${Icon.chevron()}</span>
                                    </button>
                                </li>
                            `;
                        })}
                    </ul>
                </section>
            `)}
            ${data.agent === "codex" && html`
                <p class="cmdnote mcpview">${discover
                    ? "Checked against the config: every server was started anew, and one changed since the thread started reads \"config changed\"."
                    : "As the thread runs them: a server edited in config.toml since the thread started reads as the thread has it. The check starts every server anew."}</p>
                <div class="mcpacts">
                    <button type="button" class="btn mcpcheck" onClick=${check}>Check against config</button>
                </div>`}
            ${data.agent === "codex" && html`<p class="cmdnote">Codex's servers are set in config.toml. Open aacpanel to reconnect the thread's servers.</p>`}
            ${data.agent === "agy" && html`<p class="cmdnote">Gemini's servers are configured in config/mcp_config.json. Open any server to reconnect them all by reloading the session.</p>`}
        </div>
    `;
}

// McpServer is one server: how it stands, where it lives, and what can be
// done to it. Authentication goes through a browser that comes back to the
// host, and a phone is not that browser — it is left to the host.
function McpServer({ name, exec, server, codex, agy, onBack, onDone }) {
    const run = useAction();
    const toast = useToast();
    const [busy, setBusy] = useState("");
    const st = statusOf(server);
    const can = knows(exec, "session.mcp");
    const why = can ? "" : whyNot(exec, "session.mcp");
    const off = server.status === "disabled";
    const reconnect = codex ? server.name === "aacpanel" : agy ? true : !off;

    // The list is asked again whatever the answer: claude refuses to turn on a
    // server it cannot reach, and has turned it on all the same.
    const act = async (what) => {
        if (!can || busy) return;
        setBusy(what);
        const result = await run("session.mcp", name, { server: server.name, do: what });
        setBusy("");
        if ((codex || agy) && result && result.ok) toast("MCP servers reconnected", result.data && result.data.detail);
        if (!result || !result.cancelled) onDone();
    };
    const where = server.url || server.command || "";
    const tools = server.tools || [];

    return html`
        <div class="cmdsheet">
            <div class="shead cmdtitle">
                <button class="cmdcopy mcpback" type="button" aria-label="back to the list" onClick=${onBack}>
                    ${Icon.chevron()}
                </button>
                <span class="cmdhead">${server.name}</span>
            </div>
            <ul class="cmdrows mcpfacts">
                <li><span class="cmdname">Status</span>
                    <span class="cmdtok"><i class=${`mcpdot ${st.tone}`} aria-hidden="true"></i>${st.word}</span></li>
                ${server.error && html`<li><span class="cmdname">Issue</span><span class="cmdtok mcpissue">${server.error}</span></li>`}
                ${where && html`<li><span class="cmdname">${server.url ? "URL" : "Command"}</span><span class="cmdtok mcpwhere">${where}</span></li>`}
                ${server.type && html`<li><span class="cmdname">Transport</span><span class="cmdtok">${server.type}</span></li>`}
                ${server.title && html`<li><span class="cmdname">Server</span>
                    <span class="cmdtok">${server.title}${server.version ? ` ${server.version}` : ""}</span></li>`}
                <li><span class="cmdname">Tools</span><span class="cmdtok">${tools.length}</span></li>
            </ul>
            ${server.description && html`<p class="cmdnote">${server.description}</p>`}
            ${server.status === "needs-auth" && html`
                <p class="cmdnote">Authentication opens a browser and comes back to the host: do it in the terminal on the host.</p>`}
            ${server.status === "changed" && html`
                <p class="cmdnote">The server's configuration changed after the thread started: the thread keeps the
                    server as it started it, and one added since is not in the thread at all. A new thread starts it
                    as configured now.</p>`}
            ${codex && reconnect && html`<p class="cmdnote">Reconnect starts every MCP server of this thread anew, including aacpanel.
                The thread must be idle, with no background work, and held by the panel.</p>`}
            ${agy && reconnect && html`<p class="cmdnote">Reconnect reloads this Gemini session to start every MCP server anew from config/mcp_config.json.
                The session must be idle.</p>`}
            ${(reconnect || (!codex && !agy)) && html`<div class="mcpacts">
                ${reconnect && html`
                    <button type="button" class="btn" disabled=${!can || Boolean(busy)} title=${why || undefined}
                            onClick=${() => act("reconnect")}>${busy === "reconnect" ? "Reconnecting…" : "Reconnect"}</button>`}
                ${!codex && !agy && html`<button type="button" class="btn" disabled=${!can || Boolean(busy)} title=${why || undefined}
                        onClick=${() => act(off ? "enable" : "disable")}>${off ? "Enable" : "Disable"}</button>`}
            </div>`}
            ${tools.length > 0 && html`
                <section class="cmdsec">
                    <div class="cmdsechead"><span>Tools</span><span class="cmdaside">${tools.length}</span></div>
                    <ul class="cmdrows">${tools.map((t) => html`<li key=${t}><span class="cmdname">${t}</span></li>`)}</ul>
                </section>
            `}
        </div>
    `;
}
