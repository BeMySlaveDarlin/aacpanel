// Contour plugin list and standalone tabbed plugin page with view renderers.
import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../html.js";
import {
    applyPluginViewArgs,
    prefetchPluginView,
    useContourChips,
    useContourInstances,
    usePluginAction,
    usePluginInstanceState,
    usePluginView,
    viewFreshMs,
} from "../data/plugins.js";
import { BackHead, useBackClose } from "../ui/back.js";
import { Icon } from "../ui/icons.js";
import { pluginIcon } from "../ui/pluginchips.js";
import { Popover } from "../ui/popover.js";
import { useWide } from "../ui/wide.js";
import { PluginDetailHead } from "./plugins/detailhead.js";
import { PluginListView } from "./plugins/list.js";
import { PluginCardView } from "./plugins/card.js";
import { PluginPipelineView } from "./plugins/pipeline.js";
import { BoardFilterForm, PluginBoardView } from "./plugins/board.js";
import { PluginTilesView } from "./plugins/tiles.js";
import { PluginToggleView } from "./plugins/toggle.js";
import { PluginSandboxPage } from "./plugins/sandbox.js";

export { PluginSettings } from "./plugins/settings.js";
export { PluginInstall } from "./plugins/install.js";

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

export function ContourPlugins({ contour = 0, name = "", linkError = null, onBack, onOpenPlugin, onOpenSettings, onOpenInstall }) {
    const close = useBackClose(true, onBack);
    const instances = useContourInstances(contour, name);
    const chips = useContourChips(contour, name, { passive: true });

    const rows = useMemo(() => {
        if (instances.length > 0) {
            return instances.map((inst) => ({
                id: inst.id,
                name: inst.pluginName || inst.pluginId || inst.id,
                version: inst.version || "",
                status: inst.status || null,
                pendingUpdate: inst.pendingUpdate || null,
                instance: inst,
                view: (inst.views && inst.views.find((v) => v.tab) && inst.views.find((v) => v.tab).id)
                    || (inst.views && inst.views[0] && inst.views[0].id)
                    || "",
                plugin: {
                    id: inst.id,
                    pluginId: inst.pluginId || inst.id,
                    name: inst.pluginName || inst.pluginId || inst.id,
                    icon: inst.pluginId || "",
                    iconUrl: inst.iconUrl || "",
                    icons: inst.icons || {},
                    instance: inst,
                    segments: (inst.chip && Array.isArray(inst.chip.segments)) ? inst.chip.segments : [],
                },
            }));
        }
        return chips.map((chip) => ({
            id: chip.id,
            name: chip.name,
            version: "",
            status: chip.status || null,
            pendingUpdate: null,
            instance: null,
            view: (chip.segments[0] && chip.segments[0].view) || "",
            plugin: chip,
        }));
    }, [instances, chips]);

    const headTools = onOpenInstall ? html`
        <button
            type="button"
            class="plg-btn-sm primary"
            data-plugin-add="true"
            onClick=${() => onOpenInstall({ contour, name })}
        >${Icon.plus()}<span>Add plugin</span></button>
    ` : null;

    return html`
        <${BackHead} onBack=${close} label="back to sessions" tools=${headTools}>
            <h2>Plugins${name ? ` · ${name}` : ""}</h2>
        <//>
        <section
            class="plg-stub"
            data-plugin-route="list"
            data-contour=${contour || 0}
            aria-label=${name ? `Plugins in ${name}` : "Plugins"}
        >
            ${linkError && html`
                <div class="plg-err-card" data-plugin-link-error="true" role="alert">
                    <div class="plg-err-title">${linkError.title || "Cannot open plugin"}</div>
                    <div class="plg-err-sub">${linkError.message}</div>
                </div>
            `}
            ${rows.length === 0
                ? html`<p class="empty">No plugins installed on ${name || "this contour"} yet.</p>`
                : html`
                    <div class="plg-stub-list">
                        ${rows.map((row) => (row.instance ? html`
                            <div
                                key=${row.id}
                                class="plg-inst-row"
                                data-plugin-instance-row=${row.id}
                                data-status=${(row.status && row.status.state) || "idle"}
                            >
                                <button
                                    type="button"
                                    class="plg-stub-row plg-inst-open"
                                    data-plugin=${row.id}
                                    onClick=${() => onOpenPlugin && onOpenPlugin({
                                        contour,
                                        name,
                                        plugin: row.plugin,
                                        view: row.view,
                                    })}
                                >
                                    <span class="plg-stub-name">
                                        <span class="plg-brand-icon" aria-hidden="true">${pluginIcon(row.plugin.icon, row.plugin.iconUrl)}</span>
                                        <span>${row.name}</span>
                                    </span>
                                    <span class="plg2-item-right">
                                        ${row.version && html`<span class="plg-prnum">v${row.version}</span>`}
                                        ${row.status && row.status.state && html`
                                            <span class="plg-status-pill" data-tone=${statusTone(row.status.state)}>
                                                ${statusLabel(row.status.state)}
                                            </span>
                                        `}
                                        <span class="chev">${Icon.chevron()}</span>
                                    </span>
                                </button>
                                <div class="plg-inst-meta">
                                    ${row.status && row.status.message && row.status.state !== "ok" && row.status.state !== "idle" && html`
                                        <span class="plg-bad plg-field-desc">${row.status.message}</span>
                                    `}
                                    <span class="plg-inst-acts">
                                        ${row.pendingUpdate && onOpenInstall && html`
                                            <button
                                                type="button"
                                                class="plg-btn-sm warn"
                                                data-plugin-update=${row.id}
                                                onClick=${() => onOpenInstall({ contour, name, versionId: row.pendingUpdate.id })}
                                            >Update v${row.pendingUpdate.version}</button>
                                        `}
                                        ${onOpenSettings && html`
                                            <button
                                                type="button"
                                                class="plg-btn-sm ghost"
                                                data-plugin-settings=${row.id}
                                                aria-label=${`Settings for ${row.name}`}
                                                onClick=${() => onOpenSettings({ contour, name, instance: row.instance })}
                                            >${Icon.settings()}<span>Settings</span></button>
                                        `}
                                    </span>
                                </div>
                            </div>
                        ` : html`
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
                                <span class="plg-stub-name">
                                    <span class="plg-brand-icon" aria-hidden="true">${pluginIcon(row.plugin.icon, row.plugin.iconUrl)}</span>
                                    <span>${row.name}</span>
                                </span>
                                <span class="plg2-item-right">
                                    ${row.status && row.status.state && row.status.state !== "ok" && row.status.state !== "idle" && html`
                                        <span class="plg-status-pill" data-tone=${statusTone(row.status.state)}>
                                            ${statusLabel(row.status.state)}
                                        </span>
                                    `}
                                    <span class="chev">${Icon.chevron()}</span>
                                </span>
                            </button>
                        `))}
                    </div>
                `}
        </section>
    `;
}

function previewTone(item) {
    if (!item || typeof item !== "object") return "idle";
    if (typeof item.tone === "string" && item.tone) return item.tone;
    if (Array.isArray(item.badges)) {
        if (item.badges.some((b) => b && b.tone === "bad")) return "bad";
        if (item.badges.some((b) => b && b.tone === "warn")) return "warn";
        if (item.badges.some((b) => b && b.tone === "ok")) return "ok";
    }
    return "idle";
}

function buildDetailPreview(targetViewDef, sourceItem, fallbackTitle) {
    if (!sourceItem || typeof sourceItem !== "object") return null;
    const kind = (targetViewDef && targetViewDef.kind) || "";
    if (kind !== "card" && kind !== "pipeline") return null;
    const title = sourceItem.title || sourceItem.label || fallbackTitle || "";
    if (!title) return null;
    const tone = previewTone(sourceItem);
    const relations = sourceItem.relations && typeof sourceItem.relations === "object"
        ? sourceItem.relations
        : null;
    const badges = Array.isArray(sourceItem.badges)
        ? sourceItem.badges.filter((b) => b && b.label)
        : [];
    const subtitle = sourceItem.subtitle || sourceItem.hint || "";
    const fields = [];
    if (relations && relations.repo) fields.push({ label: "Repository", value: relations.repo });
    if (relations && relations.branch) fields.push({ label: "Branch", value: relations.branch });
    if (kind === "pipeline") {
        const status = tone === "bad" ? "bad" : tone === "ok" ? "ok" : tone === "warn" ? "running" : "unknown";
        return {
            kind: "pipeline",
            data: {
                id: sourceItem.id !== undefined && sourceItem.id !== null ? String(sourceItem.id) : "",
                title,
                subtitle,
                status,
                url: sourceItem.url || "",
                jobs: [],
            },
        };
    }
    return {
        kind: "card",
        data: {
            id: sourceItem.id !== undefined && sourceItem.id !== null ? String(sourceItem.id) : "",
            title,
            subtitle,
            tone,
            badges,
            fields,
            ...(relations ? { relations } : {}),
            ...(sourceItem.url ? { links: [{ title: "Open", url: sourceItem.url }] } : {}),
        },
    };
}

function viewTitle(views, id, fallback = "") {
    const found = views.find((v) => v.id === id);
    return (found && found.title) || fallback || id;
}

function formatDetailRef(data, currentView, effectiveKind, pluginId, args) {
    const rawId = data && data.id !== undefined && data.id !== null ? String(data.id) : "";
    const refMatch = /[!#](\d+)$/.exec(rawId) || /^(\d+)$/.exec(rawId);
    const argNum = args && (args.iid || args.number || args.pipeline_id || args.pipelineId || args.run_id || args.runId);
    const num = refMatch ? refMatch[1] : (argNum !== undefined && argNum !== null && String(argNum) !== "" ? String(argNum) : "");
    if (effectiveKind === "pipeline") {
        if (/pipeline/i.test(currentView) || pluginId === "gitlab") {
            return num ? `Pipeline #${num}` : ((data && data.title) || "Pipeline");
        }
        return num ? `Run #${num}` : ((data && data.title) || "Run");
    }
    if (/^mr(_detail)?$/i.test(currentView) || /!\d+$/.test(rawId) || (args && args.iid)) {
        return num ? `MR !${num}` : "";
    }
    if (/^pr(_detail)?$/i.test(currentView) || (args && args.number)) {
        return num ? `PR #${num}` : "";
    }
    return rawId && !rawId.includes("/") ? rawId : "";
}

function detailRepo(data, args) {
    if (data && data.relations && data.relations.repo) return String(data.relations.repo);
    if (args && (args.repo || args.project)) return String(args.repo || args.project);
    const m = /^(.+?)[#!]\d+$/.exec(String((data && data.id) || ""));
    if (m && m[1].includes("/")) return m[1];
    return "";
}

function PluginStateBox({ state, inst, pluginName, onRetry, onOpenSettings, onOpenInstall }) {
    const code = state.errorCode || (state.instanceStatus && state.instanceStatus.state) || "";
    const missing = (state.missingSecrets && state.missingSecrets.length > 0)
        ? state.missingSecrets
        : (state.instanceStatus && Array.isArray(state.instanceStatus.missingSecrets) ? state.instanceStatus.missingSecrets : []);
    const fields = Array.isArray(state.errorFields) ? state.errorFields : [];
    const isUpdate = code === "needs_update";
    const isSecret = code === "needs_secret";
    const heading = isSecret
        ? `${pluginName} needs secrets before it can run`
        : isUpdate
            ? `${pluginName} requires an update`
            : `${pluginName} could not load this view`;

    return html`
        <div
            class=${`plg-err-card${isUpdate ? " warn" : ""}`}
            data-plugin-state=${code || "error"}
            role="alert"
        >
            <div class="plg-err-title">
                <span>${heading}</span>
                ${code && html`<span class="plg-status-pill" data-tone=${isUpdate ? "warn" : "bad"}>${code}</span>`}
            </div>
            ${state.error && html`<div class="plg-err-sub">${state.error}</div>`}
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
                ${isSecret && onOpenSettings && html`
                    <button type="button" class="plg-btn-sm primary" data-state-settings="true" onClick=${onOpenSettings}>
                        Open settings
                    </button>
                `}
                ${isUpdate && onOpenInstall && html`
                    <button
                        type="button"
                        class="plg-btn-sm primary"
                        data-state-update="true"
                        onClick=${onOpenInstall}
                    >${inst && inst.pendingUpdate ? `Review v${inst.pendingUpdate.version}` : "Re-install from path"}</button>
                `}
                <button type="button" class="plg-btn-sm" onClick=${onRetry}>Retry</button>
                ${!isSecret && onOpenSettings && html`
                    <button type="button" class="plg-btn-sm ghost" onClick=${onOpenSettings}>Settings</button>
                `}
            </div>
        </div>
    `;
}

function normalizeViewArgs(raw) {
    return raw && typeof raw === "object" && !Array.isArray(raw) ? raw : {};
}

function buildInitialViewState({ inst, tabs, manifestViews, view, viewArgs, pluginName, fromLink }) {
    if (fromLink && !inst) return { activeTab: "", tabArgs: {}, stack: [] };
    const args = normalizeViewArgs(viewArgs);
    const hasArgs = Object.keys(args).length > 0;
    if (view && tabs.some((t) => t.id === view)) {
        return {
            activeTab: view,
            tabArgs: hasArgs ? { [view]: args } : {},
            stack: [],
        };
    }
    if (view && manifestViews.some((v) => v && v.id === view)) {
        const rootTab = tabs[0] || null;
        return {
            activeTab: rootTab ? rootTab.id : view,
            tabArgs: {},
            stack: [{
                view,
                args,
                title: viewTitle(manifestViews, view),
                fromTitle: rootTab ? rootTab.title : pluginName,
            }],
        };
    }
    const fallbackTab = tabs[0]
        ? tabs[0].id
        : (manifestViews[0] ? manifestViews[0].id : (fromLink ? "" : (view || "")));
    return {
        activeTab: fallbackTab,
        tabArgs: fallbackTab && hasArgs && !view ? { [fallbackTab]: args } : {},
        stack: [],
    };
}

export function PluginPage({
    contour = 0,
    name = "",
    plugin,
    view = "",
    viewArgs = null,
    fromLink = false,
    linkKey = 0,
    snapshot = null,
    exec = null,
    onSession = null,
    onOpenSettings = null,
    onOpenInstall = null,
    onLinkError = null,
    onBack,
}) {
    const wide = useWide();
    const instState = usePluginInstanceState(plugin);
    const inst = instState.inst;
    const runAction = usePluginAction(exec);

    const instanceId = (inst && inst.id) || (plugin && plugin.id) || "";
    const effectiveContour = contour || (inst && Number(inst.profileId)) || 0;
    const effectiveName = name || (inst && inst.contourName) || "";
    const pluginName = (inst && (inst.pluginName || inst.pluginId))
        || (plugin && plugin.name)
        || instanceId
        || "Plugin";
    const manifestViews = useMemo(
        () => (inst && Array.isArray(inst.views) ? inst.views : []),
        [inst],
    );
    const manifestPages = useMemo(
        () => (inst && Array.isArray(inst.pages) ? inst.pages : []),
        [inst],
    );
    const manifestActions = useMemo(
        () => (inst && Array.isArray(inst.actions) ? inst.actions : []),
        [inst],
    );
    const waitingForInstance = Boolean(fromLink && !inst);
    const hasDeclaredView = Boolean(
        !view
        || manifestViews.some((v) => v && v.id === view)
        || manifestPages.some((p) => p && p.id === view),
    );
    const missingView = Boolean(fromLink && inst && view && !hasDeclaredView);
    const linkError = fromLink && !inst && !instState.loading && instState.error
        ? { title: "Cannot open plugin", message: instState.error }
        : missingView
        ? { title: "Cannot open plugin view", message: `View "${view}" was not found in ${pluginName}.` }
        : null;
    const linkErrorKey = linkError ? `${linkError.title}\0${linkError.message}` : "";
    const readyForView = !waitingForInstance && !linkError;
    const linkErrorRef = useRef(onLinkError);
    linkErrorRef.current = onLinkError;
    useEffect(() => {
        if (!linkError || !linkErrorRef.current) return;
        linkErrorRef.current({
            title: linkError.title,
            message: linkError.message,
            contour: effectiveContour,
            name: effectiveName,
        });
    }, [linkErrorKey, effectiveContour, effectiveName]);

    const tabs = useMemo(() => {
        const out = [];
        const declared = manifestViews.filter((v) => v && v.tab === true);
        if (declared.length > 0) {
            for (const v of declared) out.push({ id: v.id, title: v.title || v.id, kind: "view" });
        } else if (!waitingForInstance && !missingView) {
            for (const seg of (plugin && plugin.segments) || []) {
                if (seg.view && !out.some((t) => t.id === seg.view)) {
                    out.push({ id: seg.view, title: seg.view, kind: "view" });
                }
            }
            if (view && !manifestPages.some((p) => p && p.id === view) && !out.some((t) => t.id === view)) {
                out.push({ id: view, title: view, kind: "view" });
            }
        }
        for (const p of manifestPages) {
            if (!p || !p.id || out.some((t) => t.id === p.id)) continue;
            out.push({ id: p.id, title: p.title || p.id, kind: "page", page: p });
        }
        return out;
    }, [manifestViews, manifestPages, plugin, view, waitingForInstance, missingView]);

    const normalizedViewArgs = useMemo(() => normalizeViewArgs(viewArgs), [viewArgs]);
    const viewArgsKey = useMemo(() => JSON.stringify(normalizedViewArgs), [normalizedViewArgs]);
    const targetSig = `${instanceId}\0${inst ? inst.id : ""}\0${view}\0${viewArgsKey}\0${tabs[0] ? tabs[0].id : ""}\0${linkKey}`;
    const derivedRoute = useMemo(
        () => buildInitialViewState({
            inst,
            tabs,
            manifestViews,
            view,
            viewArgs: normalizedViewArgs,
            pluginName,
            fromLink,
        }),
        [inst, tabs, manifestViews, view, normalizedViewArgs, pluginName, fromLink],
    );
    const [routeState, setRouteState] = useState(() => ({ sig: targetSig, ...derivedRoute }));
    const [moreOpen, setMoreOpen] = useState(false);
    const closeMore = useCallback(() => setMoreOpen(false), []);

    useEffect(() => {
        setRouteState((prev) => (prev.sig === targetSig ? prev : { sig: targetSig, ...derivedRoute }));
    }, [targetSig, derivedRoute]);

    const effectiveRoute = routeState.sig === targetSig ? routeState : derivedRoute;
    const { activeTab, tabArgs, stack } = effectiveRoute;

    const top = stack.length > 0 ? stack[stack.length - 1] : null;
    const topIsFilterForm = Boolean(top && top.kind === "filter-form");
    const activeTabDef = !top ? (tabs.find((t) => t.id === activeTab) || null) : null;
    const activePage = activeTabDef && activeTabDef.kind === "page" ? activeTabDef.page : null;
    const currentView = activePage || topIsFilterForm ? "" : (top ? top.view : activeTab);
    const currentArgs = top ? (top.args || {}) : (tabArgs[activeTab] || {});
    const currentViewDef = useMemo(
        () => (currentView ? (manifestViews.find((v) => v.id === currentView) || null) : null),
        [manifestViews, currentView],
    );

    const popDetail = useCallback(() => {
        setRouteState((prev) => {
            const base = prev.sig === targetSig ? prev : { sig: targetSig, ...derivedRoute };
            if (base.stack.length === 0) return base;
            return { ...base, stack: base.stack.slice(0, -1) };
        });
    }, [targetSig, derivedRoute]);

    const closePage = useBackClose(true, onBack);

    const viewState = usePluginView(instanceId, readyForView ? currentView : "", currentArgs, {
        viewDef: currentViewDef,
        preview: top ? top.preview : null,
    });
    const effectiveKind = activePage ? "page" : (viewState.kind || (currentViewDef && currentViewDef.kind) || "");

    useEffect(() => {
        setMoreOpen(false);
    }, [instanceId, currentView, stack.length]);

    const instStatusState = inst && inst.status ? inst.status.state : "";
    const tabPrefetchKey = useMemo(
        () => manifestViews
            .filter((v) => v && v.tab === true && v.id)
            .map((v) => v.id)
            .join("\0"),
        [manifestViews],
    );
    // Warm sibling tab views in parallel on page open so switching tabs renders immediately.
    useEffect(() => {
        if (!instanceId || !tabPrefetchKey || !readyForView) return;
        if (instStatusState === "needs_secret" || instStatusState === "needs_update") return;
        for (const v of manifestViews) {
            if (!v || v.tab !== true || !v.id || v.id === currentView) continue;
            prefetchPluginView(instanceId, v.id, {}, { freshMs: viewFreshMs(v) });
        }
    }, [instanceId, tabPrefetchKey, instStatusState, readyForView]);

    const openSettingsHere = onOpenSettings && inst
        ? () => onOpenSettings({ contour: effectiveContour, name: effectiveName, instance: inst })
        : null;
    const openInstallHere = onOpenInstall && inst
        ? () => onOpenInstall({
            contour: effectiveContour,
            name: effectiveName,
            versionId: inst.pendingUpdate ? inst.pendingUpdate.id : 0,
            pluginId: !inst.pendingUpdate ? (inst.pluginId || "") : "",
        })
        : null;

    const navigate = useCallback((nextView, nextArgs = {}, nextTitle = "", sourceItem = null) => {
        if (!nextView) return;
        setRouteState((prev) => {
            const base = prev.sig === targetSig ? prev : { sig: targetSig, ...derivedRoute };
            const targetTab = tabs.find((t) => t.id === nextView);
            if (targetTab) {
                return {
                    ...base,
                    stack: [],
                    activeTab: nextView,
                    tabArgs: { ...base.tabArgs, [nextView]: nextArgs || {} },
                };
            }
            const curTop = base.stack.length > 0 ? base.stack[base.stack.length - 1] : null;
            const fromTitle = curTop
                ? curTop.title
                : (tabs.find((t) => t.id === base.activeTab)?.title || pluginName);
            const targetViewDef = manifestViews.find((v) => v && v.id === nextView) || null;
            const preview = buildDetailPreview(targetViewDef, sourceItem, nextTitle);
            return {
                ...base,
                stack: [
                    ...base.stack,
                    {
                        view: nextView,
                        args: nextArgs || {},
                        title: nextTitle || viewTitle(manifestViews, nextView),
                        fromTitle,
                        preview,
                    },
                ],
            };
        });
    }, [targetSig, derivedRoute, tabs, pluginName, manifestViews]);

    const switchTab = useCallback((tabId) => {
        setRouteState((prev) => {
            const base = prev.sig === targetSig ? prev : { sig: targetSig, ...derivedRoute };
            const nextTabArgs = Object.hasOwn(base.tabArgs, tabId)
                ? (() => {
                    const copy = { ...base.tabArgs };
                    delete copy[tabId];
                    return copy;
                })()
                : base.tabArgs;
            return {
                ...base,
                stack: [],
                activeTab: tabId,
                tabArgs: nextTabArgs,
            };
        });
    }, [targetSig, derivedRoute]);

    const clearCurrentArgs = useCallback(() => {
        setRouteState((prev) => {
            const base = prev.sig === targetSig ? prev : { sig: targetSig, ...derivedRoute };
            if (!Object.hasOwn(base.tabArgs, base.activeTab)) return base;
            const copy = { ...base.tabArgs };
            delete copy[base.activeTab];
            return { ...base, tabArgs: copy };
        });
    }, [targetSig, derivedRoute]);

    const applyFilterArgs = useCallback(
        (nextArgs) => applyPluginViewArgs(instanceId, currentView, currentArgs, nextArgs),
        [instanceId, currentView, currentArgs],
    );

    const openFilterForm = useCallback(({ mode, item, saveRef, deleteRef }) => {
        if (!saveRef || !saveRef.tool) return;
        setRouteState((prev) => {
            const base = prev.sig === targetSig ? prev : { sig: targetSig, ...derivedRoute };
            const curTop = base.stack.length > 0 ? base.stack[base.stack.length - 1] : null;
            const fromTitle = curTop
                ? curTop.title
                : (tabs.find((t) => t.id === base.activeTab)?.title || pluginName);
            return {
                ...base,
                stack: [
                    ...base.stack,
                    {
                        kind: "filter-form",
                        mode: mode === "edit" ? "edit" : "new",
                        title: mode === "edit" ? "Edit filter" : "New filter",
                        fromTitle,
                        item: item || null,
                        saveRef,
                        deleteRef: deleteRef || null,
                        actionSchemas: viewState.actionSchemas || {},
                    },
                ],
            };
        });
    }, [targetSig, derivedRoute, tabs, pluginName, viewState.actionSchemas]);

    const onFilterSaved = useCallback(() => {
        popDetail();
        viewState.refresh();
    }, [popDetail, viewState.refresh]);

    const brandKey = (inst && inst.pluginId) || (plugin && (plugin.icon || plugin.pluginId)) || "";
    const brandUrl = (inst && inst.iconUrl) || (plugin && plugin.iconUrl) || "";
    const externalUrl = (viewState.data && typeof viewState.data.url === "string" && viewState.data.url)
        || (viewState.data && Array.isArray(viewState.data.links) && (viewState.data.links.find((l) => l && l.url) || {}).url)
        || "";
    const detailRef = top && !topIsFilterForm ? formatDetailRef(viewState.data, currentView, effectiveKind, brandKey, currentArgs) : "";
    const repoName = top && !topIsFilterForm ? detailRepo(viewState.data, currentArgs) : "";
    const headTitle = topIsFilterForm
        ? top.title
        : (top
            ? (detailRef || viewTitle(manifestViews, currentView))
            : pluginName);
    const headSub = top
        ? (repoName ? `${pluginName} · ${repoName}` : (effectiveName ? `${pluginName} · ${effectiveName}` : pluginName))
        : effectiveName;

    const detailHeadTools = topIsFilterForm ? null : html`
        ${externalUrl && html`
            <a
                class="plg-btn-sm ghost"
                data-plugin-external="true"
                href=${externalUrl}
                target="_blank"
                rel="noopener noreferrer"
            >${pluginName} ↗</a>
        `}
        ${!activePage && html`
            <div class="plg-more-wrap">
                <button
                    type="button"
                    class="plg-btn-sm ghost plg-more-btn"
                    data-plugin-more="true"
                    aria-label="More actions"
                    aria-expanded=${moreOpen ? "true" : "false"}
                    onClick=${() => setMoreOpen((v) => !v)}
                >${Icon.more()}</button>
                <${Popover} open=${moreOpen} onClose=${closeMore} label="Detail actions" className="plg-more-pop">
                    <button
                        type="button"
                        class="plg-more-item"
                        data-plugin-refresh="true"
                        onClick=${() => { setMoreOpen(false); viewState.refresh(); }}
                    >${Icon.refresh()}<span>Refresh</span></button>
                <//>
            </div>
        `}
    `;

    const rootHeadTools = html`
        ${!activePage && html`
            <button
                type="button"
                class="plg-btn-sm"
                data-plugin-refresh="true"
                aria-label="Refresh view"
                onClick=${viewState.refresh}
            >${Icon.refresh()}${wide ? html`<span>Refresh</span>` : null}</button>
        `}
        ${openSettingsHere && html`
            <button
                type="button"
                class="plg-btn-sm ghost"
                data-plugin-settings-btn="true"
                aria-label="Plugin settings"
                onClick=${openSettingsHere}
            >${Icon.settings()}${wide ? html`<span>Settings</span>` : null}</button>
        `}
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
        ${top ? html`
            <${PluginDetailHead}
                title=${headTitle}
                sub=${headSub}
                fromTitle=${top.fromTitle}
                onBack=${popDetail}
                tools=${detailHeadTools}
            />
        ` : html`
            <${BackHead} onBack=${closePage} label="back to sessions" tools=${rootHeadTools}>
                <h2 class="plg-head-title">
                    <span class="plg-brand-icon" aria-hidden="true">${pluginIcon(brandKey, brandUrl)}</span>
                    <span>${headTitle}</span>
                </h2>
                ${headSub && html`<span class="where">${headSub}</span>`}
            <//>
        `}
        <section
            class="plg-page"
            data-plugin-route="plugin"
            data-contour=${effectiveContour || 0}
            data-plugin=${instanceId}
            data-view=${activePage ? activePage.id : currentView}
            data-detail=${top ? "true" : "false"}
            aria-label=${pluginName}
        >
            ${readyForView && showTabs && html`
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

            ${waitingForInstance && instState.loading && html`<p class="empty">Loading plugin…</p>`}
            ${linkError && html`
                <div class="plg-err-card" data-plugin-link-error="true" role="alert">
                    <div class="plg-err-title">${linkError.title}</div>
                    <div class="plg-err-sub">${linkError.message}</div>
                    <div class="plg2-btnrow">
                        <button type="button" class="plg-btn-sm primary" onClick=${closePage}>
                            ${effectiveName ? `Open ${effectiveName} plugins` : "Back"}
                        </button>
                    </div>
                </div>
            `}
            ${readyForView && topIsFilterForm && html`
                <${BoardFilterForm}
                    key=${`${top.mode}:${(top.item && top.item.id) || "new"}`}
                    mode=${top.mode}
                    instance=${instanceId}
                    saveRef=${top.saveRef}
                    deleteRef=${top.deleteRef}
                    manifestActions=${manifestActions}
                    actionSchemas=${top.actionSchemas}
                    runAction=${runAction}
                    onClose=${popDetail}
                    onSaved=${onFilterSaved}
                />
            `}
            ${readyForView && !topIsFilterForm && activePage && html`
                <${PluginSandboxPage}
                    instance=${instanceId}
                    inst=${inst}
                    page=${activePage}
                    manifestViews=${manifestViews}
                    manifestActions=${manifestActions}
                    actionSchemas=${viewState.actionSchemas}
                    runAction=${runAction}
                    onOpenSettings=${openSettingsHere}
                />
            `}
            ${readyForView && !topIsFilterForm && !activePage && viewState.status === "ready" && viewState.refreshing && html`
                <div class="plg2-refresh-bar" data-plugin-refreshing="true" role="status" aria-label="Refreshing view">
                    <span class="plg2-refresh-track"></span>
                </div>
            `}
            ${readyForView && !topIsFilterForm && !activePage && viewState.status === "ready" && viewState.refreshError && html`
                <div class="plg2-refresh-err" data-plugin-refresh-error="true" role="status">
                    <span>Couldn't refresh · ${viewState.refreshError}</span>
                    <button
                        type="button"
                        class="plg-btn-sm ghost"
                        data-plugin-refresh-retry="true"
                        onClick=${viewState.refresh}
                    >Retry</button>
                </div>
            `}
            ${readyForView && !topIsFilterForm && !activePage && viewState.status === "loading" && html`<p class="empty">Loading ${viewTitle(manifestViews, currentView)}…</p>`}
            ${readyForView && !topIsFilterForm && !activePage && viewState.status === "empty" && html`<p class="empty">${pluginName}</p>`}
            ${readyForView && !topIsFilterForm && !activePage && viewState.status === "error" && html`
                <${PluginStateBox}
                    state=${viewState}
                    inst=${inst}
                    pluginName=${pluginName}
                    onRetry=${viewState.refresh}
                    onOpenSettings=${openSettingsHere}
                    onOpenInstall=${openInstallHere}
                />
            `}
            ${readyForView && !topIsFilterForm && !activePage && viewState.status === "ready" && viewState.data && (
                effectiveKind === "list"
                    ? html`<${PluginListView}
                        key=${`${instanceId}:${currentView}`}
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
                        key=${`${instanceId}:${currentView}`}
                        data=${viewState.data}
                        viewId=${currentView}
                        manifestViews=${manifestViews}
                        isPreview=${Boolean(viewState.isPreview)}
                        externalUrl=${externalUrl}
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
                        key=${`${instanceId}:${currentView}`}
                        data=${viewState.data}
                        headTitle=${headTitle}
                        externalUrl=${externalUrl}
                        instance=${instanceId}
                        manifestActions=${manifestActions}
                        actionSchemas=${viewState.actionSchemas}
                        runAction=${runAction}
                        onNavigate=${navigate}
                        onRefresh=${viewState.refresh}
                    />`
                    : effectiveKind === "board"
                    ? html`<${PluginBoardView}
                        key=${`${instanceId}:${currentView}`}
                        data=${viewState.data}
                        viewDef=${currentViewDef}
                        instance=${instanceId}
                        manifestActions=${manifestActions}
                        actionSchemas=${viewState.actionSchemas}
                        snapshot=${snapshot}
                        runAction=${runAction}
                        onOpen=${navigate}
                        onSession=${onSession}
                        onRefresh=${viewState.refresh}
                        onApplyFilterArgs=${applyFilterArgs}
                        onOpenFilterForm=${openFilterForm}
                    />`
                    : effectiveKind === "tiles"
                    ? html`<${PluginTilesView}
                        key=${`${instanceId}:${currentView}`}
                        data=${viewState.data}
                        viewDef=${currentViewDef}
                        instance=${instanceId}
                        manifestActions=${manifestActions}
                        actionSchemas=${viewState.actionSchemas}
                        runAction=${runAction}
                        onOpen=${navigate}
                        onRefresh=${viewState.refresh}
                    />`
                    : effectiveKind === "toggle"
                    ? html`<${PluginToggleView}
                        key=${`${instanceId}:${currentView}`}
                        data=${viewState.data}
                        instance=${instanceId}
                        manifestActions=${manifestActions}
                        actionSchemas=${viewState.actionSchemas}
                        runAction=${runAction}
                        onRefresh=${viewState.refresh}
                    />`
                    : html`<p class="empty">View kind "${effectiveKind || currentView}" is not supported yet.</p>`
            )}
        </section>
    `;
}
