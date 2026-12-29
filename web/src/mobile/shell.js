// The phone shell: header, tabs and the bottom menu.
import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../html.js";
import { MenuHost } from "../desktop/menu.js";
import { useBackClose } from "../ui/back.js";
import { Header, HostMenu } from "../ui/header.js";
import { Chips } from "../ui/chips.js";
import { Nav, TABS } from "../ui/nav.js";
import { HomeButton } from "../ui/home.js";
import { LogBar } from "../ui/logbar.js";
import { useToast, useToastHide } from "../ui/toasts.js";
import { Alerts } from "../screens/alerts.js";
import { Host } from "../screens/host.js";
import { Machine } from "../screens/machine.js";
import { Sessions, sessionChips } from "../screens/sessions.js";
import { Terminals } from "../screens/terms.js";
import { useTermAvailable } from "../screens/chat/term.js";
import { Devices } from "../screens/devices.js";
import { Usage } from "../screens/usage.js";
import { Accounts } from "../screens/accounts.js";
import { accountsOn } from "../accounts.js";
import { Profiles } from "../screens/profiles.js";
import { Journal } from "../screens/journal.js";
import { Briefs } from "../screens/briefs.js";
import { Settings } from "../screens/settings.js";
import { loadContourInstances, resolvePluginContour, useContourChips } from "../data/plugins.js";
import { PluginStrip } from "../ui/pluginchips.js";
import { ContourPlugins, PluginInstall, PluginPage, PluginSettings } from "../screens/plugins.js";
import { LinkContext, useSessionLinks } from "../links.js";
import { useShare } from "../share/ui.js";

const TAB_KEY = "aacpanel.tab";

// lastTab returns the tab the phone was left on. A tab the menu no longer has
// opens the host: the containers kept from before are a page of it now.
function lastTab() {
    try {
        const saved = window.localStorage.getItem(TAB_KEY);
        if (saved && TABS.some((s) => s.id === saved)) return saved;
    } catch (err) {
    }
    return "host";
}

export function MobileShell({
    snapshot, sessionsSnapshot = null, nodesLoading = false,
    tree, treeError, hostError, ageSec, history, faults, alerts, openAlerts,
    exec, onRefresh, wait, conn, theme, onTheme, updateReady, updating, onApplyUpdate, installable, onInstall,
    route, jump, onJumped,
}) {
    const viewSnapshot = sessionsSnapshot || snapshot;
    const [tab, setTab] = useState(lastTab);
    const [filters, setFilters] = useState({ host: "all", sessions: "all" });
    const [open, setOpen] = useState(() => new Set());

    const [page, setPage] = useState(null);
    const [openBrief, setOpenBrief] = useState(null);
    // The account the page of the accounts opens on, from the bubble of its
    // column; any other way to the page opens it on none.
    const [accountAt, setAccountAt] = useState(0);
    useEffect(() => { if (page !== "accounts") setAccountAt(0); }, [page]);
    // A root that leaves the layout of accounts takes their page with it: no
    // door to it is left, and it would stay on accounts the root no longer
    // holds.
    const withAccounts = accountsOn(snapshot);
    useEffect(() => { if (!withAccounts) setPage((cur) => (cur === "accounts" ? null : cur)); }, [withAccounts]);
    const openAccount = useCallback((id) => {
        setPluginRoute(null);
        setAccountAt(id);
        setPage("accounts");
    }, []);
    const [menu, setMenu] = useState(false);

    const [logs, setLogs] = useState(null);
    const [logsBig, setLogsBig] = useState(true);

    const [layer, setLayer] = useState(false);
    const [chatOpen, setChatOpen] = useState(false);
    const [activeContour, setActiveContour] = useState(null);
    const [pluginRoute, setPluginRoute] = useState(null);

    useBackClose(Boolean(page), () => {
        if (page === "briefs" && openBrief) {
            setOpenBrief(null);
            return;
        }
        setPage(null);
    });

    // The note about an action belongs to the screen it was taken on.
    const showToast = useToast();
    const hideToast = useToastHide();
    useEffect(() => { hideToast(); }, [tab, page, hideToast]);
    useEffect(() => {
        if (pluginRoute && pluginRoute.toast) showToast(pluginRoute.toast);
        else hideToast();
    }, [pluginRoute, showToast, hideToast]);

    const toggleStack = useCallback((name) => {
        setOpen((prev) => {
            const next = new Set(prev);
            if (next.has(name)) next.delete(name);
            else next.add(name);
            return next;
        });
    }, []);

    const openLogs = useCallback((container) => {
        setLogs({ id: container.id, name: container.name });
        setLogsBig(true);
    }, []);

    const filter = filters[tab] || "all";
    const setFilter = useCallback((id) => setFilters((prev) => ({ ...prev, [tab]: id })), [tab]);


    const goTab = useCallback((id) => {
        setPage(null);
        setPluginRoute(null);
        setTab(id);
        try {
            window.localStorage.setItem(TAB_KEY, id);
        } catch (err) {
        }
    }, []);

    const share = useShare();
    const shareArrival = share ? share.arrival : 0;
    useEffect(() => {
        if (!shareArrival || !share || !share.pending) return;
        setMenu(false);
        goTab("sessions");
    }, [shareArrival, goTab]);

    const [want, setWant] = useState(null);
    const goHome = useCallback((name, id, toAct = null, archived = false, profile = "") => {
        setPage(null);
        setPluginRoute(null);
        goTab("sessions");
        setWant({ name, id, toAct, ...(archived ? { archived: true } : {}), ...(profile ? { profile } : {}) });
    }, [goTab]);
    const outerLinks = useSessionLinks({
        snapshot: viewSnapshot,
        onOpenChat: (talk) => goHome(talk.name, talk.live ? null : talk.id, null, !talk.live, talk.profile || ""),
    });

    // The terminals exist where the listener has the terminal route; a tab
    // kept from a listener that had it goes back to the host.
    const term = useTermAvailable();
    const [wantTerm, setWantTerm] = useState(null);
    const goTerm = useCallback((target) => {
        setPage(null);
        setPluginRoute(null);
        goTab("terminals");
        setWantTerm(target);
    }, [goTab]);
    useEffect(() => {
        if (tab === "terminals" && term.known && !term.route) goTab("host");
    }, [tab, term.known, term.route, goTab]);
    const snapshotRef = useRef(snapshot);
    snapshotRef.current = snapshot;
    const linkSeqRef = useRef(0);
    useEffect(() => {
        if (!jump) return;
        if (jump.kind === "instance") {
            const found = resolvePluginContour(snapshotRef.current && snapshotRef.current.profileMap, jump.contour);
            const contourId = found ? found.id : 0;
            const contourName = found ? found.name : (jump.contour || "");
            setPage(null);
            setChatOpen(false);
            setLayer(false);
            linkSeqRef.current += 1;
            setPluginRoute({
                kind: "plugin",
                contour: contourId,
                name: contourName,
                plugin: { id: jump.instanceId, name: jump.instanceId },
                view: jump.view || "",
                viewArgs: jump.viewArgs || {},
                fromLink: true,
                linkKey: linkSeqRef.current,
            });
            onJumped();
            return;
        }
        if (jump.kind === "plugin") {
            const found = resolvePluginContour(snapshotRef.current && snapshotRef.current.profileMap, jump.contour);
            const contourId = found ? found.id : 0;
            const contourName = found ? found.name : (jump.contour || "");
            const returnTo = contourName ? { kind: "list", contour: contourId, name: contourName } : null;
            setPage(null);
            setPluginRoute({
                kind: "install",
                contour: contourId,
                name: contourName,
                versionId: jump.versionId || 0,
                rawVersion: jump.rawVersion || "",
                pluginId: jump.pluginId || "",
                fromLink: true,
                returnTo,
            });
            onJumped();
            return;
        }
        goHome(jump.name, jump.id, jump.toAct);
        onJumped();
    }, [jump, goHome, onJumped]);
    useEffect(() => {
        if (!pluginRoute || !snapshot || !Array.isArray(snapshot.profileMap)) return;
        const routeMatch = pluginRoute.name && !pluginRoute.contour
            ? resolvePluginContour(snapshot.profileMap, pluginRoute.name)
            : null;
        const ret = pluginRoute.returnTo;
        const retMatch = ret && ret.name && !ret.contour
            ? resolvePluginContour(snapshot.profileMap, ret.name)
            : null;
        if (!routeMatch && !retMatch) return;
        setPluginRoute((cur) => {
            if (!cur) return cur;
            let next = cur;
            if (routeMatch && cur.name && !cur.contour) {
                next = { ...next, contour: routeMatch.id, name: routeMatch.name, toast: "" };
            }
            if (retMatch && cur.returnTo && cur.returnTo.name && !cur.returnTo.contour) {
                next = { ...next, returnTo: { ...cur.returnTo, contour: retMatch.id, name: retMatch.name }, toast: "" };
            }
            return next;
        });
    }, [snapshot, pluginRoute]);

    const contourForStrip = !page && !pluginRoute && !layer && tab === "sessions" ? activeContour : null;
    const pluginChips = useContourChips(
        contourForStrip ? contourForStrip.id : 0,
        contourForStrip ? contourForStrip.name : "",
    );
    const shownPluginChips = contourForStrip ? pluginChips : [];
    const openPluginsList = useCallback((target) => {
        setPage(null);
        setPluginRoute({ kind: "list", contour: (target && target.contour) || 0, name: (target && target.name) || "" });
    }, []);
    const openPluginPage = useCallback((chip, seg) => {
        if (!contourForStrip) return;
        setPage(null);
        setPluginRoute({
            kind: "plugin",
            contour: contourForStrip.id || 0,
            name: contourForStrip.name || "",
            plugin: chip,
            view: (seg && seg.view) || "",
        });
    }, [contourForStrip]);
    const openPluginTarget = useCallback((target) => {
        setPage(null);
        setPluginRoute({
            kind: "plugin",
            contour: (target && target.contour) || 0,
            name: (target && target.name) || "",
            plugin: target.plugin,
            view: (target && target.view) || "",
        });
    }, []);
    const openPluginSettings = useCallback((target) => {
        setPage(null);
        setPluginRoute((cur) => ({
            kind: "settings",
            contour: (target && target.contour) || 0,
            name: (target && target.name) || "",
            instance: (target && target.instance) || null,
            instanceId: (target && target.instanceId) || "",
            returnTo: cur,
        }));
    }, []);
    const openPluginInstall = useCallback((target) => {
        setPage(null);
        setPluginRoute((cur) => ({
            kind: "install",
            contour: (target && target.contour) || 0,
            name: (target && target.name) || "",
            versionId: (target && target.versionId) || 0,
            pluginId: (target && target.pluginId) || "",
            returnTo: cur,
        }));
    }, []);

    const chips = useMemo(() => {
        if (layer || pluginRoute) return null;
        if (tab === "sessions") return sessionChips(snapshot);
        return null;
    }, [tab, snapshot, layer, pluginRoute]);


    return html`
        <${MenuHost}><${LinkContext.Provider} value=${outerLinks}><div class=${`shell${updateReady ? " has-update" : ""}${layer || page || pluginRoute ? " no-nav" : ""}${chatOpen ? " in-chat" : ""}`}>
            ${!chatOpen && html`<${Header}
                hostName=${(snapshot && snapshot.hostName) || "host"}
                snapshot=${snapshot}
                ageSec=${ageSec}
                conn=${conn}
                route=${route}
                alerts=${openAlerts}
                onAlerts=${() => setPage("alerts")}
                onMachine=${() => setPage("machine")}
            />`}

            ${!page && chips && html`<${Chips} items=${chips} current=${filter} onSelect=${setFilter} />`}

            <main class="body">
                ${page === "machine"
                    ? html`<${Machine} snapshot=${snapshot} error=${hostError} ageSec=${ageSec}
                        history=${history} faults=${faults} exec=${exec} onDone=${onRefresh} onBack=${() => setPage(null)} />`
                    : page === "devices"
                    ? html`<${Devices} onBack=${() => setPage(null)} />`
                    : page === "usage"
                    ? html`<${Usage} snapshot=${snapshot} exec=${exec} onBack=${() => setPage(null)} onChat=${setChatOpen} />`
                    : page === "accounts"
                    ? html`<${Accounts} snapshot=${snapshot} at=${accountAt} onBack=${() => setPage(null)} onTerm=${term.route ? goTerm : null} />`
                    : page === "settings"
                    ? html`<${Settings} onClose=${() => setPage(null)} exec=${exec} installable=${installable} onInstall=${onInstall} />`
                    : page === "profiles"
                    ? html`<${Profiles} sessions=${snapshot && snapshot.sessions} />`
                    : page === "journal"
                    ? html`<${Journal} onBack=${() => setPage(null)} />`
                    : page === "briefs"
                    ? html`<${Briefs} snapshot=${snapshot} exec=${exec} onBack=${() => setPage(null)}
                        open=${openBrief} onOpen=${setOpenBrief}
                        onSession=${(name) => { setOpenBrief(null); goHome(name, null); }} />`
                    : page === "alerts"
                    ? html`<${Alerts} alerts=${alerts} onAction=${alerts.reload} onBack=${() => setPage(null)} />`
                    : pluginRoute
                    ? (pluginRoute.kind === "list"
                        ? html`<${ContourPlugins}
                            key=${`list:${pluginRoute.name ? pluginRoute.name.toLowerCase() : pluginRoute.contour}`}
                            contour=${pluginRoute.contour}
                            name=${pluginRoute.name}
                            linkError=${pluginRoute.linkError || null}
                            onBack=${() => setPluginRoute(null)}
                            onOpenPlugin=${openPluginTarget}
                            onOpenSettings=${openPluginSettings}
                            onOpenInstall=${openPluginInstall}
                        />`
                        : pluginRoute.kind === "settings"
                        ? html`<${PluginSettings}
                            key=${`settings:${pluginRoute.instanceId || (pluginRoute.instance && pluginRoute.instance.id)}`}
                            contour=${pluginRoute.contour}
                            name=${pluginRoute.name}
                            instance=${pluginRoute.instance}
                            instanceId=${pluginRoute.instanceId}
                            onBack=${() => setPluginRoute(pluginRoute.returnTo || { kind: "list", contour: pluginRoute.contour, name: pluginRoute.name })}
                            onRemoved=${() => {
                                if (pluginRoute.contour > 0) loadContourInstances(pluginRoute.contour, true);
                                setPluginRoute({ kind: "list", contour: pluginRoute.contour, name: pluginRoute.name });
                            }}
                        />`
                        : pluginRoute.kind === "install"
                        ? html`<${PluginInstall}
                            key=${pluginRoute.fromLink
                                ? `install:link:${pluginRoute.pluginId}:${pluginRoute.versionId || pluginRoute.rawVersion || "pending"}`
                                : `install:${pluginRoute.contour}:${pluginRoute.versionId || pluginRoute.pluginId || "new"}`}
                            contour=${pluginRoute.contour}
                            name=${pluginRoute.name}
                            versionId=${pluginRoute.versionId}
                            rawVersion=${pluginRoute.rawVersion || ""}
                            pluginId=${pluginRoute.pluginId}
                            fromLink=${Boolean(pluginRoute.fromLink)}
                            onNoPending=${() => {
                                const fallback = activeContour || (() => {
                                    const first = snapshot && Array.isArray(snapshot.profileMap) && snapshot.profileMap[0];
                                    return first ? { id: Number(first.id) || 0, name: first.profile || first.name || "" } : { id: 0, name: "" };
                                })();
                                setPluginRoute({
                                    kind: "list",
                                    contour: pluginRoute.contour || fallback.id || 0,
                                    name: pluginRoute.name || fallback.name || "",
                                });
                            }}
                            onBack=${() => setPluginRoute(
                                pluginRoute.returnTo !== undefined
                                    ? pluginRoute.returnTo
                                    : { kind: "list", contour: pluginRoute.contour, name: pluginRoute.name },
                            )}
                            onOpenSettings=${openPluginSettings}
                            onAttached=${(instance, pluginName) => {
                                if (pluginRoute.contour > 0) loadContourInstances(pluginRoute.contour, true);
                                const cName = pluginRoute.name || (instance && instance.contourName) || "contour";
                                const pName = pluginName || (instance && (instance.pluginName || instance.pluginId)) || "Plugin";
                                setPluginRoute({
                                    kind: "settings",
                                    contour: pluginRoute.contour,
                                    name: pluginRoute.name,
                                    instance,
                                    instanceId: instance ? instance.id : "",
                                    returnTo: { kind: "list", contour: pluginRoute.contour, name: pluginRoute.name },
                                    toast: `${pName} added to ${cName}`,
                                });
                            }}
                            onDone=${() => {
                                if (pluginRoute.contour > 0) loadContourInstances(pluginRoute.contour, true);
                            }}
                        />`
                        : html`<${PluginPage}
                            key=${pluginRoute.fromLink
                                ? `plugin:link:${pluginRoute.plugin && pluginRoute.plugin.id}`
                                : `plugin:${pluginRoute.contour}:${pluginRoute.plugin && pluginRoute.plugin.id}`}
                            contour=${pluginRoute.contour}
                            name=${pluginRoute.name}
                            plugin=${pluginRoute.plugin}
                            view=${pluginRoute.view}
                            viewArgs=${pluginRoute.viewArgs || null}
                            fromLink=${Boolean(pluginRoute.fromLink)}
                            linkKey=${pluginRoute.linkKey || 0}
                            snapshot=${snapshot}
                            exec=${exec}
                            onSession=${(target) => { setPluginRoute(null); goHome(target.name, target.id); }}
                            onOpenSettings=${openPluginSettings}
                            onOpenInstall=${openPluginInstall}
                            onLinkError=${(info) => {
                                const fallback = activeContour || (() => {
                                    const first = snapshot && Array.isArray(snapshot.profileMap) && snapshot.profileMap[0];
                                    return first ? { id: Number(first.id) || 0, name: first.profile || first.name || "" } : { id: 0, name: "" };
                                })();
                                setPluginRoute({
                                    kind: "list",
                                    contour: (info && info.contour) || pluginRoute.contour || fallback.id || 0,
                                    name: (info && info.name) || pluginRoute.name || fallback.name || "",
                                    linkError: info ? { title: info.title, message: info.message } : null,
                                });
                            }}
                            onBack=${() => setPluginRoute(null)}
                        />`)
                    : html`<${Screen}
                    tab=${tab}
                    tree=${tree}
                    snapshot=${snapshot}
                    sessionsSnapshot=${viewSnapshot}
                    nodesLoading=${nodesLoading}
                    filter=${filter}
                    onFilter=${setFilter}
                    open=${open}
                    onToggle=${toggleStack}
                    onLogs=${openLogs}
                    onDone=${onRefresh}
                    wait=${wait}
                    exec=${exec}
                    treeError=${treeError}
                    hostError=${hostError}
                    ageSec=${ageSec}
                    history=${history}
                    faults=${faults}
                    onLayer=${setLayer}
                    onChat=${setChatOpen}
                    want=${want}
                    onWanted=${() => setWant(null)}
                    terms=${term.route}
                    wantTerm=${wantTerm}
                    onWantedTerm=${() => setWantTerm(null)}
                    onSession=${(target) => goHome(target.name, target.id)}
                    onTerm=${term.route ? goTerm : null}
                    onContour=${setActiveContour}
                    onPlugins=${openPluginsList}
                    shareArrival=${shareArrival}
                onUsage=${() => setPage("usage")} onAccount=${openAccount} />`}
            </main>

            <${HostMenu}
                open=${menu}
                onClose=${() => setMenu(false)}
                onPage=${(id) => { setMenu(false); setPluginRoute(null); setPage(id); }}
                hostName=${(snapshot && snapshot.hostName) || "host"}
                snapshot=${snapshot}
                conn=${conn}
                ageSec=${ageSec}
                route=${route}
                installable=${installable}
                onInstall=${onInstall}
                updateReady=${updateReady}
                updating=${updating}
                onApplyUpdate=${onApplyUpdate}
                theme=${theme}
                onTheme=${onTheme}
            />

            ${logs && html`
                <${LogBar}
                    target=${logs}
                    expanded=${logsBig}
                    onToggle=${() => setLogsBig((v) => !v)}
                    onClose=${() => setLogs(null)}
                />
            `}

            ${updateReady && html`
                <div class="update" role="status">
                    <span>${updating ? "Updating…" : "A new version is ready"}</span>
                    <button type="button" disabled=${updating} onClick=${onApplyUpdate}>update</button>
                </div>
            `}

            ${!layer && !pluginRoute && !page && tab === "sessions" && shownPluginChips.length > 0 && html`
                <${PluginStrip} chips=${shownPluginChips} variant="above-nav" onOpen=${openPluginPage} />
            `}

            ${!layer && !pluginRoute && (!page || page === "profiles") && html`
                <${Nav}
                    current=${page || tab}
                    onSelect=${goTab}
                    onMenu=${() => setMenu(true)}
                    menu=${menu}
                    flag=${!!installable}
                    terminals=${term.route}
                    home=${html`
                        <${HomeButton}
                            snapshot=${snapshot}
                            exec=${exec}
                            onChat=${goHome}
                            onOpened=${() => { setPage(null); goTab("sessions"); }}
                        />
                    `}
                />
            `}
        </div><//><//>
    `;
}

function Screen({
    tab, tree, snapshot, sessionsSnapshot, nodesLoading, filter, onFilter, open, onToggle, onLogs, onDone, wait, exec, treeError, hostError, ageSec,
    history, faults, onLayer, onChat, want, onWanted, onUsage, terms, wantTerm, onWantedTerm, onTerm, onSession, onAccount,
    onContour, onPlugins, shareArrival = 0,
}) {
    if (tab === "sessions") {
        return html`<${Sessions} snapshot=${sessionsSnapshot || snapshot} nodesLoading=${nodesLoading} error=${hostError} ageSec=${ageSec} filter=${filter}
            exec=${exec} wait=${wait} faults=${faults} onLayer=${onLayer} onChat=${onChat}
            want=${want} onWanted=${onWanted} onUsage=${onUsage} onTerm=${onTerm} onAccount=${onAccount}
            onContour=${onContour} onPlugins=${onPlugins} shareArrival=${shareArrival} />`;
    }
    if (tab === "terminals" && terms) {
        return html`<${Terminals} snapshot=${snapshot} exec=${exec} onLayer=${onLayer}
            want=${wantTerm} onWanted=${onWantedTerm} onSession=${onSession} />`;
    }
    return html`<${Host} tree=${tree} treeError=${treeError} filter=${filter} onFilter=${onFilter}
        open=${open} onToggle=${onToggle} onLogs=${onLogs} onDone=${onDone} exec=${exec}
        snapshot=${snapshot} hostError=${hostError} ageSec=${ageSec} history=${history} faults=${faults} />`;
}
