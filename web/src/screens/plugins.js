// Contour plugin list and standalone tabbed plugin page with view renderers.
import { useCallback, useEffect, useMemo, useState } from "preact/hooks";

import { html } from "../html.js";
import { useContourChips, useContourInstances, usePluginAction, usePluginInstance, usePluginView } from "../data/plugins.js";
import { BackHead, useBackClose } from "../ui/back.js";
import { Icon } from "../ui/icons.js";
import { useWide } from "../ui/wide.js";
import { PluginListView } from "./plugins/list.js";
import { PluginCardView } from "./plugins/card.js";
import { PluginPipelineView } from "./plugins/pipeline.js";

function statusTone(state) {
    if (state === "ok") return "ok";
    if (state === "error" || state === "needs_secret" || state === "needs_update") return "bad";
    return "idle";
}

function statusLabel(state) {
    if (state === "needs_secret") return "Needs secret";
    if (state === "needs_update") return "Needs update";
    if (state === "error") return "Error";
    if (state === "ok") return "OK";
    return "Idle";
}

export function ContourPlugins({ contour = 0, name = "", onBack, onOpenPlugin }) {
    const close = useBackClose(true, onBack);
    const instances = useContourInstances(contour, name);
    const chips = useContourChips(contour, name);

    const rows = useMemo(() => {
        if (instances.length > 0) {
            return instances.map((inst) => ({
                id: inst.id,
                name: inst.pluginName || inst.pluginId || inst.id,
                status: inst.status || null,
                view: (inst.views && inst.views.find((v) => v.tab) && inst.views.find((v) => v.tab).id)
                    || (inst.views && inst.views[0] && inst.views[0].id)
                    || "",
                plugin: {
                    id: inst.id,
                    pluginId: inst.pluginId || inst.id,
                    name: inst.pluginName || inst.pluginId || inst.id,
                    icon: inst.pluginId || "",
                    iconUrl: inst.iconUrl || "",
                    instance: inst,
                    segments: (inst.chip && Array.isArray(inst.chip.segments)) ? inst.chip.segments : [],
                },
            }));
        }
        return chips.map((chip) => ({
            id: chip.id,
            name: chip.name,
            status: chip.status || null,
            view: (chip.segments[0] && chip.segments[0].view) || "",
            plugin: chip,
        }));
    }, [instances, chips]);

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
            ${rows.length === 0
                ? html`<p class="empty">No plugins installed on ${name || "this contour"} yet.</p>`
                : html`
                    <div class="plg-stub-list">
                        ${rows.map((row) => html`
                            <button
                                key=${row.id}
                                type="button"
                                class="plg-stub-row"
                                data-plugin=${row.id}
                                onClick=${() => onOpenPlugin && onOpenPlugin({
                                    contour,
                                    name,
                                    plugin: row.plugin,
                                    view: row.view,
                                })}
                            >
                                <span class="plg-stub-name">${row.name}</span>
                                <span class="plg2-item-right">
                                    ${row.status && row.status.state && row.status.state !== "ok" && row.status.state !== "idle" && html`
                                        <span class="plg-status-pill" data-tone=${statusTone(row.status.state)}>
                                            ${statusLabel(row.status.state)}
                                        </span>
                                    `}
                                    <span class="chev">${Icon.chevron()}</span>
                                </span>
                            </button>
                        `)}
                    </div>
                `}
        </section>
    `;
}

function viewTitle(views, id, fallback = "") {
    const found = views.find((v) => v.id === id);
    return (found && found.title) || fallback || id;
}

function PluginStateBox({ state, pluginName, onRetry }) {
    const code = state.errorCode || (state.instanceStatus && state.instanceStatus.state) || "";
    const missing = (state.missingSecrets && state.missingSecrets.length > 0)
        ? state.missingSecrets
        : (state.instanceStatus && Array.isArray(state.instanceStatus.missingSecrets) ? state.instanceStatus.missingSecrets : []);
    const fields = Array.isArray(state.errorFields) ? state.errorFields : [];
    const heading = code === "needs_secret"
        ? `${pluginName} needs secrets before it can run`
        : code === "needs_update"
            ? `${pluginName} needs an update`
            : `${pluginName} could not load this view`;

    return html`
        <div class="plg2-state-box" data-plugin-state=${code || "error"} role="alert">
            <div class="plg2-inline-confirm-title">${heading}</div>
            ${state.error && html`<div class="plg-dim">${state.error}</div>`}
            ${missing.length > 0 && html`
                <div class="plg2-needs-row">
                    <span>Missing secrets:</span>
                    ${missing.map((s) => html`<span key=${s} class="plg2-needs-chip">${s}</span>`)}
                </div>
            `}
            ${fields.length > 0 && html`
                <div class="plg-check-err">
                    ${fields.map((f) => `${f.path}: ${f.message}`).join("\n")}
                </div>
            `}
            <div class="plg2-btnrow">
                <button type="button" class="plg-btn-sm primary" onClick=${onRetry}>Retry</button>
            </div>
        </div>
    `;
}

export function PluginPage({
    contour = 0,
    name = "",
    plugin,
    view = "",
    snapshot = null,
    exec = null,
    onSession = null,
    onBack,
}) {
    const wide = useWide();
    const inst = usePluginInstance(plugin);
    const runAction = usePluginAction(exec);

    const instanceId = (inst && inst.id) || (plugin && plugin.id) || "";
    const pluginName = (inst && (inst.pluginName || inst.pluginId))
        || (plugin && plugin.name)
        || instanceId
        || "Plugin";
    const manifestViews = useMemo(
        () => (inst && Array.isArray(inst.views) ? inst.views : []),
        [inst],
    );
    const manifestActions = useMemo(
        () => (inst && Array.isArray(inst.actions) ? inst.actions : []),
        [inst],
    );
    const tabs = useMemo(() => {
        const declared = manifestViews.filter((v) => v && v.tab === true);
        if (declared.length > 0) {
            return declared.map((v) => ({ id: v.id, title: v.title || v.id }));
        }
        const fallback = [];
        for (const seg of (plugin && plugin.segments) || []) {
            if (seg.view && !fallback.some((t) => t.id === seg.view)) {
                fallback.push({ id: seg.view, title: seg.view });
            }
        }
        if (view && !fallback.some((t) => t.id === view)) {
            fallback.push({ id: view, title: view });
        }
        return fallback;
    }, [manifestViews, plugin, view]);

    const initialTab = useMemo(() => {
        if (view && tabs.some((t) => t.id === view)) return view;
        return tabs[0] ? tabs[0].id : (view || "");
    }, [tabs, view]);

    const [activeTab, setActiveTab] = useState(initialTab);
    const [tabArgs, setTabArgs] = useState({});
    const [stack, setStack] = useState([]);

    useEffect(() => {
        const isTab = tabs.some((t) => t.id === view);
        if (isTab) {
            setActiveTab(view);
            setStack([]);
            setTabArgs({});
        } else if (view && manifestViews.some((v) => v.id === view)) {
            setActiveTab(tabs[0] ? tabs[0].id : view);
            setStack([{ view, args: {}, title: viewTitle(manifestViews, view), fromTitle: tabs[0] ? tabs[0].title : pluginName }]);
        } else {
            setActiveTab(initialTab);
            setStack([]);
            setTabArgs({});
        }
    }, [instanceId, view, tabs.length > 0 ? tabs[0].id : ""]);

    const top = stack.length > 0 ? stack[stack.length - 1] : null;
    const currentView = top ? top.view : activeTab;
    const currentArgs = top ? top.args : (tabArgs[activeTab] || {});
    const currentViewDef = useMemo(
        () => manifestViews.find((v) => v.id === currentView) || null,
        [manifestViews, currentView],
    );

    const popDetail = useCallback(() => {
        setStack((prev) => (prev.length > 0 ? prev.slice(0, -1) : prev));
    }, []);

    const closePage = useBackClose(true, onBack);
    useBackClose(stack.length > 0, popDetail);

    const viewState = usePluginView(instanceId, currentView, currentArgs);
    const effectiveKind = viewState.kind || (currentViewDef && currentViewDef.kind) || "";

    const navigate = useCallback((nextView, nextArgs = {}, nextTitle = "") => {
        if (!nextView) return;
        const targetTab = tabs.find((t) => t.id === nextView);
        if (targetTab) {
            setStack([]);
            setActiveTab(nextView);
            setTabArgs((prev) => ({ ...prev, [nextView]: nextArgs || {} }));
            return;
        }
        const fromTitle = top
            ? top.title
            : (tabs.find((t) => t.id === activeTab)?.title || pluginName);
        setStack((prev) => [
            ...prev,
            {
                view: nextView,
                args: nextArgs || {},
                title: nextTitle || viewTitle(manifestViews, nextView),
                fromTitle,
            },
        ]);
    }, [tabs, top, activeTab, pluginName, manifestViews]);

    const switchTab = useCallback((tabId) => {
        setStack([]);
        setActiveTab(tabId);
        setTabArgs((prev) => {
            if (!Object.hasOwn(prev, tabId)) return prev;
            const copy = { ...prev };
            delete copy[tabId];
            return copy;
        });
    }, []);

    const clearCurrentArgs = useCallback(() => {
        setTabArgs((prev) => {
            if (!Object.hasOwn(prev, activeTab)) return prev;
            const copy = { ...prev };
            delete copy[activeTab];
            return copy;
        });
    }, [activeTab]);

    const externalUrl = (viewState.data && typeof viewState.data.url === "string" && viewState.data.url)
        || (viewState.data && Array.isArray(viewState.data.links) && (viewState.data.links.find((l) => l && l.url) || {}).url)
        || "";
    const detailRef = (() => {
        if (!top || !viewState.data || !viewState.data.id) return "";
        const rawId = String(viewState.data.id);
        const relKey = viewState.data.relations && viewState.data.relations.externalKey
            ? String(viewState.data.relations.externalKey)
            : `#${rawId}`;
        if (effectiveKind === "pipeline") return `Run ${relKey.startsWith("#") ? relKey : `#${rawId}`}`;
        if (currentView === "pr_detail") return `PR ${relKey}`;
        if (currentView === "mr_detail") return `MR ${relKey}`;
        return relKey;
    })();
    const headTitle = top
        ? (wide
            ? `${pluginName} · ${detailRef || viewTitle(manifestViews, currentView)}`
            : (detailRef || viewTitle(manifestViews, currentView)))
        : pluginName;
    const headSub = top
        ? (name ? `${name} contour · ${viewTitle(manifestViews, currentView)}` : viewTitle(manifestViews, currentView))
        : name;

    const headTools = html`
        ${top && html`
            <button
                type="button"
                class="plg-btn-sm plg-back-btn"
                data-plugin-back="true"
                onClick=${popDetail}
            >← Back to ${top.fromTitle}</button>
        `}
        <button
            type="button"
            class="plg-btn-sm"
            data-plugin-refresh="true"
            aria-label="Refresh view"
            onClick=${viewState.refresh}
        >${Icon.refresh()}${wide ? html`<span>Refresh</span>` : null}</button>
        ${externalUrl && html`
            <a
                class="plg-btn-sm ghost"
                href=${externalUrl}
                target="_blank"
                rel="noopener noreferrer"
            >${pluginName} ↗</a>
        `}
    `;

    const showTabs = tabs.length > 0 && (wide || !top);

    return html`
        <${BackHead} onBack=${closePage} label="back to sessions" tools=${headTools}>
            <h2>${headTitle}</h2>
            ${headSub && html`<span class="where">${headSub}</span>`}
        <//>
        <section
            class="plg-page"
            data-plugin-route="plugin"
            data-plugin=${instanceId}
            data-view=${currentView}
            data-detail=${top ? "true" : "false"}
            aria-label=${pluginName}
        >
            ${showTabs && html`
                <div class="pztabs tqtabs plg-tabs" role="tablist" aria-label=${`${pluginName} views`}>
                    ${tabs.map((tab) => html`
                        <button
                            key=${tab.id}
                            type="button"
                            role="tab"
                            class="pztab"
                            data-view=${tab.id}
                            aria-selected=${tab.id === activeTab ? "true" : "false"}
                            onClick=${() => switchTab(tab.id)}
                        >${tab.title}</button>
                    `)}
                </div>
            `}

            ${viewState.status === "loading" && html`<p class="empty">Loading ${viewTitle(manifestViews, currentView)}…</p>`}
            ${viewState.status === "empty" && html`<p class="empty">${pluginName}</p>`}
            ${viewState.status === "error" && html`
                <${PluginStateBox} state=${viewState} pluginName=${pluginName} onRetry=${viewState.refresh} />
            `}
            ${viewState.status === "ready" && viewState.data && (
                effectiveKind === "list"
                    ? html`<${PluginListView}
                        data=${viewState.data}
                        viewDef=${currentViewDef}
                        instance=${instanceId}
                        manifestActions=${manifestActions}
                        actionSchemas=${viewState.actionSchemas}
                        activeArgs=${currentArgs}
                        onClearArgs=${clearCurrentArgs}
                        snapshot=${snapshot}
                        runAction=${runAction}
                        onOpen=${navigate}
                        onSession=${onSession}
                        onRefresh=${viewState.refresh}
                    />`
                    : effectiveKind === "card"
                    ? html`<${PluginCardView}
                        data=${viewState.data}
                        instance=${instanceId}
                        manifestActions=${manifestActions}
                        actionSchemas=${viewState.actionSchemas}
                        snapshot=${snapshot}
                        runAction=${runAction}
                        onNavigate=${navigate}
                        onSession=${onSession}
                        onRefresh=${viewState.refresh}
                    />`
                    : effectiveKind === "pipeline"
                    ? html`<${PluginPipelineView}
                        data=${viewState.data}
                        instance=${instanceId}
                        manifestActions=${manifestActions}
                        actionSchemas=${viewState.actionSchemas}
                        runAction=${runAction}
                        onNavigate=${navigate}
                        onRefresh=${viewState.refresh}
                    />`
                    : html`<p class="empty">View kind "${effectiveKind || currentView}" is not supported yet.</p>`
            )}
        </section>
    `;
}
