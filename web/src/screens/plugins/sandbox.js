// Sandboxed custom plugin page (ui://) with an MCP Apps postMessage bridge.
// Strictly omits allow-same-origin so plugin HTML runs in an opaque null origin.
import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { fetchPluginView, loadPluginTools, pluginPageUrl } from "../../data/plugins.js";
import { ActionConfirmBox, findActionSpec, missingRequiredFields } from "./actionform.js";

const MAX_FRAME_HEIGHT = 1200;
const MIN_FRAME_HEIGHT = 280;

function replyFrame(frame, id, payload) {
    if (!frame || !frame.contentWindow || id === undefined || id === null) return;
    frame.contentWindow.postMessage({ jsonrpc: "2.0", id, ...payload }, "*");
}

function isToolAllowed(toolName, params, inst, manifestViews, manifestActions) {
    if (typeof toolName !== "string" || !toolName || toolName.includes("__")) {
        return { ok: false, reason: "Tool name is invalid or references another plugin." };
    }
    const instId = inst && inst.id ? inst.id : "";
    const pluginId = inst && inst.pluginId ? inst.pluginId : "";
    if (params && typeof params === "object") {
        if (params.instanceId && params.instanceId !== instId) {
            return { ok: false, reason: "Cross-instance tool calls are denied." };
        }
        if (params.pluginId && params.pluginId !== pluginId) {
            return { ok: false, reason: "Cross-plugin tool calls are denied." };
        }
    }
    const viewSpec = manifestViews.find((v) => v && v.tool === toolName) || null;
    const actionSpec = findActionSpec(manifestActions, toolName);
    if (!viewSpec && !actionSpec) {
        return { ok: false, reason: `Tool "${toolName}" is not declared by this plugin.` };
    }
    return { ok: true, viewSpec, actionSpec };
}

function buildDeclaredTools(manifestViews, manifestActions) {
    const tools = [];
    for (const v of manifestViews) {
        if (!v || !v.tool) continue;
        tools.push({
            name: v.tool,
            description: v.title || v.id,
            annotations: { readOnlyHint: true },
        });
    }
    for (const a of manifestActions) {
        if (!a || !a.tool) continue;
        tools.push({
            name: a.tool,
            description: a.title || a.tool,
            annotations: { readOnlyHint: !a.changes, destructiveHint: Boolean(a.danger) },
        });
    }
    return tools;
}

export function PluginSandboxPage({
    instance,
    inst,
    page,
    manifestViews,
    manifestActions,
    actionSchemas = {},
    runAction,
    onOpenSettings,
}) {
    const frameRef = useRef(null);
    const [reloadTick, setReloadTick] = useState(0);
    const [frameHeight, setFrameHeight] = useState(460);
    const [pendingCall, setPendingCall] = useState(null);
    const [bridgeError, setBridgeError] = useState("");
    const [bridgeStatus, setBridgeStatus] = useState("");
    const [loadedSchemas, setLoadedSchemas] = useState({});
    const [bridgeReady, setBridgeReady] = useState(false);
    const pendingRef = useRef(null);
    pendingRef.current = pendingCall;

    useEffect(() => {
        if (!instance || (actionSchemas && Object.keys(actionSchemas).length > 0)) return undefined;
        let alive = true;
        loadPluginTools(instance).then((res) => {
            if (!alive || !res || !res.ok || !Array.isArray(res.tools)) return;
            const map = {};
            for (const tool of res.tools) {
                if (tool && tool.name && tool.inputSchema && typeof tool.inputSchema === "object") {
                    map[tool.name] = tool.inputSchema;
                }
            }
            if (Object.keys(map).length > 0) setLoadedSchemas(map);
        });
        return () => { alive = false; };
    }, [instance, actionSchemas]);

    const effectiveSchemas = useMemo(
        () => (actionSchemas && Object.keys(actionSchemas).length > 0 ? actionSchemas : loadedSchemas),
        [actionSchemas, loadedSchemas],
    );

    const declaredTools = useMemo(
        () => buildDeclaredTools(manifestViews, manifestActions),
        [manifestViews, manifestActions],
    );
    const networkHosts = useMemo(
        () => (inst && Array.isArray(inst.network) ? inst.network : []),
        [inst],
    );
    const src = pluginPageUrl(instance, page && page.id);

    const resolvePending = useCallback((payload) => {
        const cur = pendingRef.current;
        if (!cur) return;
        replyFrame(frameRef.current, cur.id, payload);
        pendingRef.current = null;
        setPendingCall(null);
    }, []);

    const cancelPending = useCallback(() => {
        resolvePending({ error: { code: -32000, message: "Action cancelled by user." } });
    }, [resolvePending]);

    const runConfirmedAction = useCallback(async (targetInst, tool, args, opts) => {
        const res = await runAction(targetInst, tool, args, opts);
        if (res && res.ok) {
            const payload = res.data && res.data.result
                ? res.data.result
                : { content: [{ type: "text", text: res.message || "Completed." }] };
            resolvePending({ result: payload });
            setBridgeStatus(`Executed ${tool} via panel gate.`);
        }
        return res;
    }, [runAction, resolvePending]);

    const latestRef = useRef(null);
    latestRef.current = {
        instance,
        inst,
        page,
        manifestViews,
        manifestActions,
        effectiveSchemas,
        declaredTools,
        runAction,
    };

    useEffect(() => {
        const onMessage = async (event) => {
            const frame = frameRef.current;
            if (!frame || event.source !== frame.contentWindow) return;
            if (event.origin !== "null") return;
            const msg = event.data;
            if (!msg || typeof msg !== "object" || msg.jsonrpc !== "2.0" || typeof msg.method !== "string") return;

            const cur = latestRef.current;
            if (!cur) return;
            const { id, method, params } = msg;
            if (method === "ui/initialize") {
                replyFrame(frame, id, {
                    result: {
                        protocolVersion: "2025-11-21",
                        hostInfo: { name: "aacpanel", version: "1" },
                        hostCapabilities: { openLinks: {} },
                        hostContext: { instanceId: cur.instance, pageId: cur.page && cur.page.id },
                    },
                });
                return;
            }
            if (method === "ui/notifications/initialized") {
                setBridgeStatus("Bridge ready.");
                return;
            }
            if (method === "ui/notifications/size-changed") {
                const h = Number(params && params.height);
                if (Number.isFinite(h) && h > 0) {
                    setFrameHeight(Math.max(MIN_FRAME_HEIGHT, Math.min(MAX_FRAME_HEIGHT, Math.round(h))));
                }
                return;
            }
            if (method === "tools/list") {
                replyFrame(frame, id, { result: { tools: cur.declaredTools } });
                return;
            }
            if (method === "tools/call") {
                const toolName = params && typeof params.name === "string" ? params.name : "";
                const toolArgs = params && params.arguments && typeof params.arguments === "object"
                    ? params.arguments
                    : {};
                const check = isToolAllowed(toolName, params, cur.inst, cur.manifestViews, cur.manifestActions);
                if (!check.ok) {
                    setBridgeError(`Denied "${toolName || "unknown"}": ${check.reason}`);
                    replyFrame(frame, id, { error: { code: -32602, message: check.reason } });
                    return;
                }
                setBridgeError("");
                if (check.viewSpec) {
                    const res = await fetchPluginView(cur.instance, check.viewSpec.id, toolArgs);
                    if (!res.ok) {
                        replyFrame(frame, id, { error: { code: -32000, message: res.error || "View call failed." } });
                        return;
                    }
                    replyFrame(frame, id, {
                        result: {
                            content: [{ type: "text", text: JSON.stringify(res.data) }],
                            structuredContent: res.data,
                        },
                    });
                    return;
                }
                const spec = check.actionSpec;
                const schema = cur.effectiveSchemas && cur.effectiveSchemas[spec.tool];
                const missing = missingRequiredFields(schema, toolArgs);
                if (spec.changes || spec.danger || missing.length > 0) {
                    if (pendingRef.current) {
                        replyFrame(frame, id, { error: { code: -32000, message: "Another confirmation is already open." } });
                        return;
                    }
                    setPendingCall({
                        id,
                        actionRef: { tool: spec.tool, title: spec.title || spec.tool, args: toolArgs },
                        actionSpec: spec,
                        toolSchema: schema || null,
                    });
                    return;
                }
                const res = await cur.runAction(cur.instance, spec.tool, toolArgs, {});
                if (!res || !res.ok) {
                    replyFrame(frame, id, { error: { code: -32000, message: (res && res.error) || "Action failed." } });
                    return;
                }
                replyFrame(frame, id, {
                    result: (res.data && res.data.result) || {
                        content: [{ type: "text", text: res.message || "Completed." }],
                    },
                });
                return;
            }
            if (id !== undefined && id !== null) {
                replyFrame(frame, id, { error: { code: -32601, message: `Unsupported method "${method}".` } });
            }
        };

        window.addEventListener("message", onMessage);
        setBridgeReady(true);
        return () => window.removeEventListener("message", onMessage);
    }, []);

    if (!page || !src) {
        return html`<p class="empty">Plugin page is unavailable.</p>`;
    }

    return html`
        <div class="plg-docbody" data-plugin-view-kind="page">
            <div class="plg-trustbar">
                <span class="plg-trust-pill">Sandboxed · ${page.resource}</span>
                <span>null origin · no panel auth or cookies</span>
                ${networkHosts.length > 0 && html`<span>CSP hosts: ${networkHosts.join(", ")}</span>`}
                <span class="plg-trust-acts">
                    <button
                        type="button"
                        class="plg-btn-sm ghost"
                        data-sandbox-reload="true"
                        onClick=${() => {
                            cancelPending();
                            setBridgeError("");
                            setBridgeStatus("");
                            setReloadTick((n) => n + 1);
                        }}
                    >Reload</button>
                    ${onOpenSettings && html`
                        <button type="button" class="plg-btn-sm ghost" onClick=${onOpenSettings}>Settings</button>
                    `}
                </span>
            </div>

            ${pendingCall && html`
                <div class="plg2-sandbox-confirm" data-sandbox-confirm=${pendingCall.actionRef.tool}>
                    <${ActionConfirmBox}
                        key=${`${pendingCall.id}:${pendingCall.actionRef.tool}`}
                        instance=${instance}
                        actionRef=${pendingCall.actionRef}
                        actionSpec=${pendingCall.actionSpec}
                        toolSchema=${pendingCall.toolSchema}
                        runAction=${runConfirmedAction}
                        onClose=${cancelPending}
                    />
                </div>
            `}

            ${bridgeReady && html`
                <iframe
                    ref=${frameRef}
                    key=${`${instance}:${page.id}:${reloadTick}`}
                    class="plg-sandbox-frame"
                    src=${pluginPageUrl(instance, page && page.id)}
                    sandbox="allow-scripts allow-forms"
                    referrerpolicy="no-referrer"
                    title=${page.title || page.id}
                    data-plugin-sandbox=${instance}
                    data-plugin-page=${page.id}
                    style=${`height:${frameHeight}px`}
                ></iframe>
            `}

            <div class="plg-bridge-note">
                <span>postMessage (MCP Apps): allows ${instance} declared tools only</span>
                ${bridgeError && html`<span class="plg-bad" data-sandbox-error="true">${bridgeError}</span>`}
                ${!bridgeError && bridgeStatus && html`<span class="plg-ok">${bridgeStatus}</span>`}
            </div>
        </div>
    `;
}
