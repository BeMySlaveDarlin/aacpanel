// The desktop shell: the section decides what stands left, centre and right.
import { useCallback, useEffect, useRef, useState } from "preact/hooks";

import { html } from "../html.js";
import { Icon } from "../ui/icons.js";
import { terminalOnScreen, typing } from "../ui/focus.js";
import { MenuItem, useMenu } from "../ui/menu.js";
import { useColumnWidth } from "../ui/resize.js";
import { attachTips } from "./tip.js";
import { logout } from "../auth.js";
import { Chat } from "../screens/chat.js";
import { follow, liveOf } from "../catchup.js";
import { ChatEmpty } from "../screens/chat/empty.js";
import { Alerts } from "../screens/alerts.js";
import { HeadLoad } from "./load.js";
import { Devices } from "../screens/devices.js";
import { Settings } from "../screens/settings.js";
import { Tasks } from "../screens/tasks.js";
import { loadContourInstances, resolvePluginContour } from "../data/plugins.js";
import { ContourPlugins, PluginInstall, PluginPage, PluginSettings } from "../screens/plugins.js";
import { Accounts } from "../screens/accounts.js";
import { ContourLimits, SessionColumn } from "./sessions.js";
import { TermsDesk } from "./terms.js";
import { useTermAvailable } from "../screens/chat/term.js";
import { StackColumn, ContainersCenter } from "./containers.js";
import { MachineCats, MachineCenter } from "./machine.js";
import { routeChip } from "../ui/route.js";
import { useToast, useToastHide } from "../ui/toasts.js";
import { Home } from "./home.js";
import { accountsOn, contourAccounts } from "../accounts.js";
import { contourLabel, contourOnline, isRemote, looksRemoteKey, useNodeTick } from "../nodes.js";
import { JOURNAL, PANELS, RightPanel } from "./panels.js";
import { MapSettings } from "./settings.js";
import { MenuHost } from "./menu.js";
import { MAX, MIN, useScale } from "./scale.js";
import { LinkContext, linkChat, useSessionLinks } from "../links.js";
import { ShareBanner, useShare } from "../share/ui.js";

export const SECTIONS = [
    { id: "home", label: "Home", icon: Icon.orbit },
    { id: "sessions", label: "Sessions", icon: Icon.sessions },
    { id: "terminals", label: "Terminals", icon: Icon.prompt },
    { id: "containers", label: "Containers", icon: Icon.containers },
    { id: "machine", label: "Machine", icon: Icon.cpu },
];

// The pages stand over a section rather than beside it: each has a way back,
// and it leads to the section the page was opened over.
const PAGES = ["devices", "alerts", "accounts"];

// The page of the accounts stands in the rail beside the sections on a root
// laid out for accounts alone, as the phone's host menu offers it.
const ACCOUNTS_PAGE = { id: "accounts", label: "Accounts", icon: Icon.key };

// Plugins opens the contour's plugin list in the centre beside the sessions column.
const PLUGINS_PANEL = { id: "plugins", label: "Plugins", icon: Icon.plug };

// Every section the shell can stand on. A kept section that is not among them
// opens home.
const PLACES = [...SECTIONS.map((s) => s.id), ...PAGES];

const PLACE_KEY = "aacpanel.desktop.place";
const LABELS_KEY = "aacpanel.desktop.labels";

function readLabels() {
    try {
        return localStorage.getItem(LABELS_KEY) !== "false";
    } catch {
        return true;
    }
}

// talkOf keeps what names a conversation and drops what it was drawn from: an
// archive row is a copy of a list as it stood then, and the conversation opens
// by its id without one.
function talkOf(chat) {
    if (!chat || typeof chat.name !== "string" || !chat.name) return null;
    const talk = { name: chat.name, id: typeof chat.id === "string" && chat.id ? chat.id : null };
    if (chat.follow === true) talk.follow = true;
    if (chat.archived === true) talk.archived = true;
    if (typeof chat.profile === "string" && chat.profile) talk.profile = chat.profile;
    return talk;
}

// lastPlace reads where the shell stood when the page was left, so a reload
// comes back to the same section and the same conversation instead of home.
// With nothing kept — the first visit — it is home.
function lastPlace() {
    const first = { section: "home", from: "", chat: null };
    try {
        const kept = JSON.parse(localStorage.getItem(PLACE_KEY) || "null");
        if (!kept || typeof kept !== "object") return first;
        const section = PLACES.includes(kept.section) ? kept.section : "home";
        const from = PAGES.includes(section) && PLACES.includes(kept.from) && !PAGES.includes(kept.from) ? kept.from : "";
        return { section, from, chat: talkOf(kept.chat) };
    } catch {
        return first;
    }
}

function keepPlace(section, from, chat) {
    try {
        localStorage.setItem(PLACE_KEY, JSON.stringify({ section, from, chat: talkOf(chat) }));
    } catch {
    }
}

function useJSON(url) {
    const [state, setState] = useState({ data: null, error: "" });
    useEffect(() => {
        if (!url) return undefined;
        let alive = true;
        fetch(url, { credentials: "same-origin" })
            .then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
            .then((d) => alive && setState({ data: d, error: "" }))
            .catch((e) => alive && setState({ data: null, error: String(e.message || e) }));
        return () => { alive = false; };
    }, [url]);
    return state;
}

// Zoom is the pair of buttons that sets how large the shell is drawn, with
// the scale in force between them so a press has something to read against.
function Zoom({ scale, onSmaller, onBigger }) {
    return html`
        <div class="dkzoom">
            <button
                class="dkzoombtn"
                type="button"
                aria-label="Draw the interface smaller"
                disabled=${scale <= MIN}
                onClick=${onSmaller}
            >−</button>
            <span class="dkzoomnum">${Math.round(scale * 100)}%</span>
            <button
                class="dkzoombtn"
                type="button"
                aria-label="Draw the interface larger"
                disabled=${scale >= MAX}
                onClick=${onBigger}
            >+</button>
        </div>
    `;
}

function NavButton({ item, active, onClick, tipSide, count = 0 }) {
    return html`
        <button
            class=${`dkrailbtn${active ? " on" : ""}`}
            type="button"
            aria-label=${count > 0 ? `${item.label}, ${count} unread` : item.label}
            aria-pressed=${Boolean(active)}
            data-tip=${item.label}
            data-tipside=${tipSide}
            onClick=${onClick}
        ><${item.icon} /><span class="dknavlabel">${item.name || item.label}</span>
            ${count > 0 && html`<span class="dkibnum">${count}</span>`}
        </button>
    `;
}

function YouMenu({ onDevices, theme, onTheme }) {
    return html`
        <${MenuItem} label="Devices" onPick=${onDevices} />
        <${MenuItem} label=${theme === "sky" ? "Dark theme" : "Light theme"} onPick=${onTheme} />
        <${MenuItem} label="Sign out" onPick=${logout} />
    `;
}

function AlertsButton({ count, active, onClick }) {
    return html`<${NavButton} item=${{ label: "Alerts", icon: Icon.alerts }} count=${count}
        active=${active} onClick=${onClick} />`;
}

function YouButton({ onDevices, theme, onTheme }) {
    const menuOf = useMenu();
    return html`<${NavButton} item=${{ label: "You", icon: Icon.settings }}
        onClick=${menuOf && menuOf(YouMenu, { onDevices, theme, onTheme }, "You")} />`;
}

export function DesktopShell({
    snapshot, sessionsSnapshot = null, nodesLoading = false,
    tree, treeError, hostError, ageSec, history, faults, alerts, openAlerts,
    exec, onRefresh, wait, theme, onTheme, updateReady, updating, onApplyUpdate, route, jump, onJumped,
    installable = false, onInstall = null,
}) {
    const viewSnapshot = sessionsSnapshot || snapshot;
    // Read once, as the shell starts: afterwards the state is the truth and
    // storage only follows it.
    const [start] = useState(lastPlace);
    // from is the section an open page goes back to, empty on a section.
    const [place, setPlace] = useState({ section: start.section, from: start.from });
    const { section, from } = place;
    const [chat, setChat] = useState(start.chat);
    useEffect(() => { keepPlace(section, from, chat); }, [section, from, chat]);
    useNodeTick();
    // The task registry of a contour, by its entry of the map, stands in the
    // centre over the conversation, and the conversation is there again once
    // it closes. A conversation picked while it is open takes its place.
    const [tasks, setTasks] = useState(null);
    const [pluginRoute, setPluginRoute] = useState(null);
    const chatLive = chat ? liveOf((viewSnapshot && viewSnapshot.sessions) || [], chat) : null;
    const missingRemote = Boolean(chat && looksRemoteKey(chat.name) && !nodesLoading && !isRemote(chat.name) && !chatLive);
    useEffect(() => {
        if (missingRemote) setChat(null);
    }, [missingRemote]);
    const showChat = useCallback((target) => {
        setTasks(null);
        setPluginRoute(null);
        setChat(target);
    }, []);
    const openTasks = useCallback((entry) => {
        setPluginRoute(null);
        setTasks(entry);
    }, []);
    const openPluginsFromHead = useCallback((target) => {
        setTasks(null);
        setPluginRoute({ kind: "list", contour: (target && target.contour) || 0, name: (target && target.name) || "" });
    }, []);
    const openPluginPage = useCallback((target) => {
        setTasks(null);
        setPluginRoute({
            kind: "plugin",
            contour: (target && target.contour) || 0,
            name: (target && target.name) || "",
            plugin: target.plugin,
            view: (target && target.view) || "",
        });
    }, []);
    const openPluginSettings = useCallback((target) => {
        setTasks(null);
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
        setTasks(null);
        setPluginRoute((cur) => ({
            kind: "install",
            contour: (target && target.contour) || 0,
            name: (target && target.name) || "",
            versionId: (target && target.versionId) || 0,
            pluginId: (target && target.pluginId) || "",
            returnTo: cur,
        }));
    }, []);
    // A conversation opened from outside the sessions column, held until the
    // column has moved its switch to the conversation's contour.
    const [reveal, setReveal] = useState(null);
    const revealed = useCallback(() => setReveal(null), []);
    const [stack, setStack] = useState(null);
    const [cont, setCont] = useState(null);
    const [cat, setCat] = useState("cpu");
    const [panel, setPanel] = useState(null);

    // The note about an action belongs to the section and the conversation it was taken in.
    const showToast = useToast();
    const hideToast = useToastHide();
    useEffect(() => { hideToast(); }, [section, chat, hideToast]);
    useEffect(() => {
        if (pluginRoute && pluginRoute.toast) showToast(pluginRoute.toast);
        else hideToast();
    }, [pluginRoute, showToast, hideToast]);
    // The open conversation follows its session: to a new name when it is
    // renamed, to a new conversation when it is restarted.
    useEffect(() => {
        if (!chat) return;
        if (looksRemoteKey(chat.name) && nodesLoading) return;
        const next = follow((viewSnapshot && viewSnapshot.sessions) || [], chat);
        if (next !== chat) setChat(next);
    }, [viewSnapshot, chat, nodesLoading]);
    const [names, setNames] = useState([]);
    // The contour the sessions column stands on: the settings of the map open
    // on it.
    const [shown, setShown] = useState("");
    // The archive filters by contour on its own: the panel stands beside the
    // column, and a pick made in one list that quietly moved the other read as
    // the archive having no filter at all.
    const [archPicks, setArchPicks] = useState([]);
    const [settings, setSettings] = useState(false);
    // The settings of the map open over the shell and come back where they
    // were left, for as long as the page lives.
    const [mapOpen, setMapOpen] = useState(false);
    const [mapAt, setMapAt] = useState(null);
    // The menu of a project opens them on its page.
    const openMapAt = useCallback((at) => {
        setMapAt(at);
        setMapOpen(true);
    }, []);
    const [order, setOrder] = useState([]);

    const zoom = useScale();
    const [labels, setLabels] = useState(readLabels);
    useEffect(() => {
        try { localStorage.setItem(LABELS_KEY, String(labels)); } catch {
        }
    }, [labels]);
    const column = useColumnWidth({ key: "aacpanel.desktop.column", min: 16, max: 32, initial: 19.5, label: "Resize section column" });

    const shellRef = useRef(null);
    const tipRef = useRef(null);
    useEffect(() => attachTips(shellRef.current, tipRef.current), []);

    const [wantProfiles, setWantProfiles] = useState(false);
    const [wantMachine, setWantMachine] = useState(() => start.section === "machine");
    useEffect(() => { if (panel === "archive") setWantProfiles(true); }, [panel]);
    useEffect(() => { if (section === "machine") setWantMachine(true); }, [section]);

    const needProfiles = wantProfiles || panel === "archive";
    const needMachine = wantMachine || section === "machine";
    const profilesReq = useJSON(needProfiles ? "/api/profiles" : "");
    const probesReq = useJSON(needMachine ? "/api/probes" : "");
    const topCpu = useJSON(needMachine ? "/api/history/top?period=1h&metric=cpu&limit=12" : "").data;
    const topMem = useJSON(needMachine ? "/api/history/top?period=1h&metric=mem&limit=12" : "").data;
    const profiles = profilesReq.data;
    const probes = (probesReq.data && probesReq.data.probes) || null;

    const stacks = (tree && tree.stacks) || [];
    const current = stacks.find((s) => s.name === stack) || stacks[0] || null;
    const container = current ? (current.containers || []).find((c) => c.id === cont) || null : null;

    // A page opened from another page goes back to the section under both:
    // two pages replace each other, and neither is where the
    // person came from.
    const goSection = useCallback((id) => {
        setPlace((cur) => ({
            section: id,
            from: PAGES.includes(id) ? (PAGES.includes(cur.section) ? cur.from : cur.section) : "",
        }));
        setPanel((cur) => (cur === "journal" || (PANELS[id] || []).some((p) => p.id === cur) ? cur : null));
    }, []);
    const goBack = useCallback(() => goSection(from || "home"), [goSection, from]);

    const share = useShare();
    const shareArrival = share ? share.arrival : 0;
    useEffect(() => {
        if (!shareArrival || !share || !share.pending) return;
        setTasks(null);
        setPluginRoute(null);
        setSettings(false);
        setMapOpen(false);
        goSection("sessions");
    }, [shareArrival, goSection]);
    useEffect(() => {
        if (share && share.picked && !chat) share.unpick();
    }, [Boolean(share && share.picked), Boolean(chat)]);

    // A chip of the status line opens the page of the accounts on its card;
    // opening the page otherwise opens it on none.
    const [accountAt, setAccountAt] = useState(null);
    useEffect(() => { if (section !== "accounts") setAccountAt(null); }, [section]);
    // A root that leaves the layout of accounts takes their page with it: it
    // goes back to the section under it once a snapshot says so.
    const withAccounts = accountsOn(snapshot);
    useEffect(() => {
        if (section === "accounts" && snapshot && !withAccounts) goSection(from || "home");
    }, [section, snapshot, withAccounts, from, goSection]);
    const openAccount = useCallback((id) => {
        goSection("accounts");
        setAccountAt({ id });
    }, [goSection]);

    useEffect(() => {
        const onKey = (e) => {
            if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
            if (typing()) return;
            if (settings || mapOpen) return;
            if (terminalOnScreen()) return;

            if (e.key === "Escape") {
                if (panel) {
                    setPanel(null);
                    e.preventDefault();
                }
                return;
            }

            // Over the registry the arrow keys scroll it: the conversations
            // they walk are under it.
            if (section !== "sessions" || order.length === 0 || tasks || pluginRoute) return;

            if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                const at = order.findIndex((t) => chat && t.name === chat.name);
                const step = e.key === "ArrowDown" ? 1 : -1;
                const next = at < 0
                    ? (step > 0 ? 0 : order.length - 1)
                    : Math.min(order.length - 1, Math.max(0, at + step));
                setChat(order[next]);
                e.preventDefault();
            }
        };
        window.addEventListener("keydown", onKey);
        return () => window.removeEventListener("keydown", onKey);
    }, [section, order, chat, panel, settings, mapOpen, tasks]);

    const openChat = useCallback((target) => {
        showChat(target);
        setReveal(target);
        goSection("sessions");
    }, [goSection, showChat]);
    const outerLinks = useSessionLinks({
        snapshot: viewSnapshot,
        onOpenChat: (talk) => openChat(talk.live
            ? { name: talk.name, id: talk.id || null, follow: true }
            : { name: talk.name, id: talk.id, archived: true, row: null, profile: talk.profile || "" }),
    });

    // The terminals are a section where the listener has the terminal route:
    // elsewhere the section has no button, and a kept one opens home.
    const term = useTermAvailable();
    const [termOpen, setTermOpen] = useState(null);
    const openTerm = useCallback((target) => {
        setTermOpen(target);
        goSection("terminals");
    }, [goSection]);
    useEffect(() => {
        if (section === "terminals" && term.known && !term.route) goSection("home");
    }, [section, term.known, term.route, goSection]);
    const snapshotRef = useRef(snapshot);
    snapshotRef.current = snapshot;
    const linkSeqRef = useRef(0);
    useEffect(() => {
        if (!jump) return;
        if (jump.kind === "instance") {
            const found = resolvePluginContour(snapshotRef.current && snapshotRef.current.profileMap, jump.contour);
            const contourId = found ? found.id : 0;
            const contourName = found ? found.name : (jump.contour || "");
            setTasks(null);
            setSettings(false);
            setMapOpen(false);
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
            goSection("sessions");
            onJumped();
            return;
        }
        if (jump.kind === "plugin") {
            const found = resolvePluginContour(snapshotRef.current && snapshotRef.current.profileMap, jump.contour);
            const contourId = found ? found.id : 0;
            const contourName = found ? found.name : (jump.contour || "");
            const returnTo = contourName ? { kind: "list", contour: contourId, name: contourName } : null;
            setTasks(null);
            setSettings(false);
            setMapOpen(false);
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
            goSection("sessions");
            onJumped();
            return;
        }
        openChat({ name: jump.name, id: jump.id, toAct: jump.toAct });
        onJumped();
    }, [jump, openChat, goSection, onJumped]);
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

    const left = () => {
        if (section === "containers") {
            return html`<${StackColumn} tree=${tree} current=${stack} onPick=${setStack} exec=${exec} onDone=${onRefresh} />`;
        }
        if (section === "machine") {
            return html`<${MachineCats} snapshot=${snapshot} probes=${probes} current=${cat} onPick=${setCat} />`;
        }
        return html`<${SessionColumn}
            snapshot=${viewSnapshot}
            limits=${viewSnapshot && viewSnapshot.limits}
            current=${chat && chat.name}
            currentId=${chat && chat.id}
            onPick=${(target) => {
                showChat(target);
                if (share && share.pending) share.pick();
            }}
            shareBanner=${share && share.pending && (!share.picked || Boolean(share.refusal))
                ? html`<${ShareBanner} bundle=${share.pending} hint="Tap a session" onDismiss=${share.dismiss} />`
                : null}
            onTerm=${term.route ? openTerm : null}
            onSettings=${openMapAt}
            onTasks=${openTasks}
            onPlugins=${openPluginsFromHead}
            onOpenPlugin=${openPluginPage}
            activePlugin=${pluginRoute && pluginRoute.kind === "plugin" && pluginRoute.plugin ? { id: pluginRoute.plugin.id, view: pluginRoute.view } : null}
            onNames=${setNames}
            onShown=${setShown}
            reveal=${reveal}
            onRevealed=${revealed}
            onOrder=${setOrder}
            onArchive=${() => setPanel("archive")}
            exec=${exec}
            wait=${wait}
        />`;
    };

    const center = () => {
        if (section === "home") {
            return html`<${Home}
                snapshot=${snapshot}
                tree=${tree}
                exec=${exec}
                wait=${wait}
                theme=${theme}
                onSection=${goSection}
                onSession=${openChat}
                onTerm=${term.route ? openTerm : null}
            />`;
        }
        if (section === "containers") {
            return html`<${ContainersCenter}
                tree=${tree}
                stack=${stack}
                current=${cont}
                onPick=${setCont}
                exec=${exec}
                onDone=${onRefresh}
                onLogs=${(c) => { setCont(c.id); setPanel("logs"); }}
            />`;
        }
        if (section === "machine") {
            return html`<${MachineCenter}
                snapshot=${snapshot}
                exec=${exec} onDone=${onRefresh}
                probes=${probes}
                history=${history}
                topCpu=${topCpu}
                topMem=${topMem}
                cat=${cat}
            />`;
        }
        if (section === "terminals") {
            return term.route
                ? html`<${TermsDesk} snapshot=${snapshot} exec=${exec} open=${termOpen} onOpen=${setTermOpen} onSession=${openChat} />`
                : null;
        }
        if (section === "devices") return html`<div class="dkpage"><${Devices} onBack=${goBack} /></div>`;
        // The card of an account opens in a sheet: like the registry's, it
        // keeps the whole window rather than the width of the page.
        if (section === "accounts") {
            return html`<div class="dkpage"><div>
                <${Accounts} snapshot=${snapshot} at=${accountAt} onBack=${goBack} onTerm=${term.route ? openTerm : null} />
            </div></div>`;
        }
        if (section === "alerts") {
            return html`<div class="dkpage"><${Alerts} alerts=${alerts} onAction=${alerts.reload} onBack=${goBack} /></div>`;
        }
        // The registry draws its sheets beside its page: one box under the
        // page takes the width the page gives its children, and the sheets
        // inside it keep the whole window.
        if (tasks) {
            return html`<div class="dkpage"><div>
                <${Tasks} key=${tasks.id} contour=${tasks.id} name=${tasks.profile} contours=${(snapshot && snapshot.profileMap) || []} snapshot=${snapshot} onClose=${() => setTasks(null)} />
            </div></div>`;
        }
        if (pluginRoute) {
            return html`<div class="dkpage"><div>
                ${pluginRoute.kind === "list"
                    ? html`<${ContourPlugins}
                        key=${`list:${pluginRoute.name ? pluginRoute.name.toLowerCase() : pluginRoute.contour}`}
                        contour=${pluginRoute.contour}
                        name=${pluginRoute.name}
                        linkError=${pluginRoute.linkError || null}
                        onBack=${() => setPluginRoute(null)}
                        onOpenPlugin=${openPluginPage}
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
                            const target = (() => {
                                if (pluginRoute.contour > 0 || pluginRoute.name) {
                                    return { contour: pluginRoute.contour || 0, name: pluginRoute.name || "" };
                                }
                                const profiles = (snapshot && snapshot.profileMap) || [];
                                const entry = profiles.find((p) => p && p.profile === shown) || profiles[0] || null;
                                return entry
                                    ? { contour: Number(entry.id) || 0, name: entry.profile || entry.name || "" }
                                    : { contour: 0, name: "" };
                            })();
                            setPluginRoute({ kind: "list", contour: target.contour, name: target.name });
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
                        onSession=${(target) => openChat(target)}
                        onOpenSettings=${openPluginSettings}
                        onOpenInstall=${openPluginInstall}
                        onLinkError=${(info) => {
                            const target = (() => {
                                const cId = (info && info.contour) || pluginRoute.contour || 0;
                                const cName = (info && info.name) || pluginRoute.name || "";
                                if (cId > 0 || cName) return { contour: cId, name: cName };
                                const profiles = (snapshot && snapshot.profileMap) || [];
                                const entry = profiles.find((p) => p && p.profile === shown) || profiles[0] || null;
                                return entry
                                    ? { contour: Number(entry.id) || 0, name: entry.profile || entry.name || "" }
                                    : { contour: 0, name: "" };
                            })();
                            setPluginRoute({
                                kind: "list",
                                contour: target.contour,
                                name: target.name,
                                linkError: info ? { title: info.title, message: info.message } : null,
                            });
                        }}
                        onBack=${() => setPluginRoute(null)}
                    />`}
            </div></div>`;
        }
        if (!chat || missingRemote) return html`<${ChatEmpty} />`;
        if (looksRemoteKey(chat.name) && nodesLoading) {
            return html`<section class="dkcenter dkchat"><p class="hint">Connecting…</p></section>`;
        }
        const live = chatLive;
        const remoteChat = isRemote(chat.name);
        return html`<section class="dkcenter dkchat">
            <${Chat}
                name=${chat.name}
                id=${chat.id}
                live=${live}
                snapshot=${viewSnapshot}
                exec=${exec}
                wait=${wait}
                archive=${chat.archived ? chat.row : null}
                toAct=${chat.toAct || null}
                shareAccept=${Boolean(share && share.picked)}
                onBack=${() => {
                    if (chat && chat.from) {
                        openChat(chat.from);
                        return;
                    }
                    setChat(null);
                }}
                onUsage=${() => { setChat(null); goSection("home"); }}
                onTerm=${term.route && !remoteChat ? openTerm : null}
                onOpenChat=${(talk) => {
                    const next = talk.live
                        ? { name: talk.name, id: talk.id || null, follow: true }
                        : { name: talk.name, id: talk.id, archived: true, row: null, profile: talk.profile || "" };
                    const target = linkChat(chat, next);
                    if (target !== chat) openChat(target);
                }}
            />
        </section>`;
    };

    const troubles = [
        hostError && `the agent is silent: ${hostError}`,
        treeError && `docker is silent: ${treeError}`,
        profilesReq.error && `the profile map is unavailable: ${profilesReq.error}`,
        faults && faults.blocks && faults.blocks.length > 0 && `the collector is not writing: ${faults.blocks.join(", ")}`,
        ageSec !== null && ageSec > 120 && `the agent snapshot is ${Math.round(ageSec / 60)} min old`,
    ].filter(Boolean);

    const chip = routeChip(route);
    const hostName = (snapshot && snapshot.hostName) || "host";
    const connectionWhy = hostError || (ageSec > 120 ? `the agent snapshot is ${Math.round(ageSec / 60)} min old` : "");
    const panels = PANELS[section] || [];
    // The status line names the contour of the column and its limits: the
    // chips of its accounts where it has them, its own windows otherwise.
    const footAccounts = accountsOn(snapshot)
        ? contourAccounts(((snapshot && snapshot.profileMap) || []).find((p) => p.profile === shown), snapshot && snapshot.limits)
        : [];
    const togglePluginsFromRail = useCallback(() => {
        const entry = ((snapshot && snapshot.profileMap) || []).find((p) => p.profile === shown) || null;
        setTasks(null);
        setPluginRoute((cur) => (cur && cur.kind === "list" && cur.name === shown
            ? null
            : { kind: "list", contour: entry ? entry.id : 0, name: shown }));
    }, [snapshot, shown]);

    const panelTitle = ([...panels, JOURNAL].find((p) => p.id === panel) || {}).label || "";
    const wide = section === "home" || section === "terminals" || PAGES.includes(section);

    // The menu of the right click stands inside the shell, where the tips of
    // its items are read.
    return html`
        <div class=${`deskshell${labels ? "" : " compact"}`} ref=${shellRef}>
            <${MenuHost}>
            <${LinkContext.Provider} value=${outerLinks}>
                <div class="dktip" ref=${tipRef} role="tooltip"></div>
                <div class="dkworkspace">
                    <nav class="dkrail" aria-label="Sections">
                        <button class="dkhost" type="button" aria-label=${labels ? "Settings" : `${hostName} settings`}
                                data-tip=${labels ? "Settings" : `${hostName} · Settings`}
                                onClick=${() => setSettings(true)}>
                            <i class=${`dkconnection${connectionWhy ? " silent" : ""}`} role="img"
                               aria-label=${connectionWhy || "connected"} data-tip=${connectionWhy || "connected"}></i>
                            <span class="dkhostname">${labels ? hostName : Array.from(hostName)[0].toUpperCase()}</span>
                            ${labels && html`<span class="caret">▾</span>`}
                        </button>
                        <div class="dksections">
                            ${SECTIONS.filter((it) => it.id !== "terminals" || term.route).map((it) => html`
                                <${NavButton} key=${it.id} item=${it} active=${section === it.id} onClick=${() => goSection(it.id)} />
                            `)}
                            ${withAccounts && html`
                                <${NavButton} item=${ACCOUNTS_PAGE} active=${section === "accounts"} onClick=${() => goSection("accounts")} />
                            `}
                            <div class="dkrailstatus">
                                ${route && route.here && html`
                                    <button class=${`dkroute${chip.near ? " on" : ""}`} type="button" data-tip=${chip.tip}
                                            onClick=${route.onOpen}>${chip.text}</button>
                                `}
                                <${HeadLoad} snapshot=${snapshot} onOpen=${() => goSection("machine")} />
                            </div>
                        </div>
                        <div class="dkrailbottom">
                            <button class="dkrailbtn dkcollapse" type="button" aria-label=${labels ? "Hide navigation labels" : "Show navigation labels"}
                                    data-tip=${labels ? "Hide navigation labels" : "Show navigation labels"} aria-pressed=${!labels}
                                    onClick=${() => setLabels((v) => !v)}><${Icon.chevron} /></button>
                            <${AlertsButton} count=${openAlerts} active=${section === "alerts"} onClick=${() => goSection("alerts")} />
                            <${YouButton} onDevices=${() => goSection("devices")} theme=${theme} onTheme=${onTheme} />
                        </div>
                    </nav>

                <div class=${`dkbody${panel ? " withpanel" : ""}${wide ? " full" : ""}`} style=${`--column-width:${column.width}rem`}>
                    ${!wide && html`<div class="dkcolumn" ref=${column.ref}>
                        ${left()}${column.edge}
                    </div>`}
                    ${center()}
                    ${panel && html`
                        <${RightPanel}
                            snapshot=${snapshot}
                            tab=${panel}
                            title=${panelTitle}
                            profiles=${profiles}
                            names=${names}
                            archPicks=${archPicks}
                            setArchPicks=${setArchPicks}
                            container=${container}
                            exec=${exec}
                            onOpen=${openChat}
                            onClose=${() => setPanel(null)}
                        />
                    `}
                </div>
                    <nav class="dkstripe" aria-label="Panels">
                        <div class="dksectionpanels">
                            ${panels.map((it) => html`
                                <${NavButton} key=${it.id} item=${it} tipSide="left"
                                    active=${it.layer ? mapOpen : panel === it.id}
                                    onClick=${() => (it.layer ? setMapOpen(true) : setPanel((cur) => (cur === it.id ? null : it.id)))} />
                            `)}
                            ${section === "sessions" && !isRemote(shown) && html`
                                <${NavButton}
                                    item=${PLUGINS_PANEL}
                                    tipSide="left"
                                    active=${Boolean(pluginRoute && pluginRoute.kind === "list")}
                                    onClick=${togglePluginsFromRail}
                                />
                            `}
                        </div>
                        <div class="dkrailbottom">
                            <${Zoom} scale=${zoom.scale} onSmaller=${zoom.smaller} onBigger=${zoom.bigger} />
                            <${NavButton} item=${JOURNAL} tipSide="left" active=${panel === "journal"}
                                onClick=${() => setPanel((cur) => cur === "journal" ? null : "journal")} />
                        </div>
                    </nav>
                </div>
                <footer class="dkstatus">
                    ${shown && html`
                        <span class="dkstatuscontour" title=${contourLabel(shown, viewSnapshot && viewSnapshot.profileMap)}>${contourLabel(shown, viewSnapshot && viewSnapshot.profileMap)}</span>
                        <${ContourLimits} key=${shown} limits=${viewSnapshot && viewSnapshot.limits} name=${shown}
                            profiles=${viewSnapshot && viewSnapshot.profileMap} accounts=${isRemote(shown) ? [] : footAccounts}
                            sessions=${viewSnapshot && viewSnapshot.sessions}
                            stale=${isRemote(shown) && !contourOnline(shown, viewSnapshot)}
                            onAccount=${isRemote(shown) ? null : openAccount} />
                    `}
                    <div class="dkstatusalerts">
                        ${snapshot && snapshot.cookieInsecure && html`
                            <span class="dkalert" data-tip="AACP_SECURE=0 in .env while the panel is reached over https: the session cookie has no Secure flag and travels over plain http as well">
                                cookie without Secure
                            </span>
                        `}
                        ${troubles.length > 0 && html`
                            <span class="dkalert silent" data-tip=${troubles.join(" · ")}><${Icon.alerts} />silent <b>${troubles.length}</b></span>
                        `}
                    </div>
                </footer>


                ${settings && html`<${Settings} onClose=${() => setSettings(false)} exec=${exec} installable=${installable} onInstall=${onInstall} />`}

                ${mapOpen && html`
                    <${MapSettings}
                        shown=${shown}
                        last=${mapAt}
                        exec=${exec}
                        sessions=${snapshot && snapshot.sessions}
                        onPick=${setMapAt}
                        onClose=${() => setMapOpen(false)}
                    />
                `}

                ${updateReady && html`
                    <div class="update" role="status">
                        <span>${updating ? "Updating…" : "A new version is ready"}</span>
                        <button type="button" disabled=${updating} onClick=${onApplyUpdate}>update</button>
                    </div>
                `}
            <//>
            <//>
        </div>
    `;
}
