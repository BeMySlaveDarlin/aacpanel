// Application data and the choice of shell by screen width.
import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "./html.js";
import { loadHost, loadTree } from "./data.js";
import { setAgents, setHostName, setLiveSessions, setProfileMap } from "./actions/registry.js";
import { setLayout } from "./accounts.js";
import { useCatchUp } from "./catchup.js";
import { useFaults } from "./faults.js";
import { useExec, useTreeStream } from "./exec.js";
import { useWide } from "./ui/wide.js";
import { openCount, useAlerts } from "./alerts.js";
import { MobileShell } from "./mobile/shell.js";
import { RouteSheet, asOf } from "./ui/route.js";
import { AsOf } from "./ui/asof.js";
import { DesktopShell } from "./desktop/shell.js";
import { failed, pick } from "./router.js";
import * as api from "./api.js";
import { tellEndpoints, watchOpen } from "./pwa.js";
import { tellViewing, viewing } from "./viewing.js";
import { mergeSnapshots, parseKey, useNodes } from "./nodes.js";
import { useWindowTimer, windowMoments } from "./commandwindow.js";
import { useToast } from "./ui/toasts.js";
import { ShareContext, useShareInbox, watchShareError } from "./share/ui.js";


const REFRESH_MS = 15000;

// The hub broadcasts a tree frame at least every 30 s; past this window
// without a valid frame an OPEN stream is treated as silent (e.g. Docker down).
const STREAM_FRESH_MS = 40000;

const HISTORY_POINTS = 240;

const PICK_MS = 5 * 60 * 1000;


function linkOf(res) {
    if (res.status === "fulfilled") {
        return { kind: res.value.stale ? "stale" : "live", at: res.value.at, route: true };
    }
    const err = res.reason;
    // The panel itself refusing the request (X-Aacpanel) means the link is up
    // and only the backend behind it failed. A proxy refusal or no response is the link.
    const answered = Boolean(err && err.fromPanel);
    return { kind: answered ? "live" : "offline", at: null, route: Boolean(err && (answered || !err.status)) };
}

function toLogin(err) {
    const params = new URLSearchParams({ next: location.pathname + location.search });
    if (err.reason) params.set("reason", err.reason);
    if (err.afterSec) params.set("after", String(err.afterSec));
    location.href = `/login?${params}`;
}

function point(snapshot) {
    const host = snapshot.host || {};
    const net = (host.net || []).reduce(
        (sum, n) => ({ rx: sum.rx + (n.rxRate || 0), tx: sum.tx + (n.txRate || 0) }),
        { rx: 0, tx: 0 },
    );
    return {
        t: snapshot.at || Math.floor(Date.now() / 1000),
        cpu: host.cpuPct || 0,
        mem: (host.mem && host.mem.pct) || 0,
        rx: net.rx,
        tx: net.tx,
    };
}

function trim(points) {
    return points.length > HISTORY_POINTS ? points.slice(-HISTORY_POINTS) : points;
}

const THEME_KEY = "aacpanel.theme";

function parseViewArgs(raw) {
    const trimmed = (raw || "").trim();
    if (!trimmed) return {};
    try {
        const parsed = JSON.parse(trimmed);
        return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : {};
    } catch {
        return {};
    }
}

// wanted reads the target an address asks to open:
// /app?instance=<id>[&contour=<name>][&view=<id>][&viewArgs=<json>] opens a
// plugin instance view, legacy /app?plugin=<id>&view=<id>[&viewArgs=<json>]
// pushes map to the same instance route, /app?plugin=<id>[&version=<id>][&contour=<name>]
// opens a plugin version review, and /app?session=<name>[&act=<id>] opens a conversation.
function wanted(search) {
    const params = new URLSearchParams(search);
    const instanceId = (params.get("instance") || "").trim();
    const contour = (params.get("contour") || "").trim();
    const view = (params.get("view") || "").trim();
    const rawViewArgs = (params.get("viewArgs") || "").trim();
    if (instanceId) {
        return { kind: "instance", instanceId, contour, view, viewArgs: parseViewArgs(rawViewArgs) };
    }
    const pluginId = (params.get("plugin") || "").trim();
    if (pluginId) {
        if (view || rawViewArgs) {
            return { kind: "instance", instanceId: pluginId, contour, view, viewArgs: parseViewArgs(rawViewArgs) };
        }
        const rawVersion = (params.get("version") || "").trim();
        const versionId = /^[1-9]\d*$/.test(rawVersion) ? Number(rawVersion) : 0;
        return { kind: "plugin", pluginId, versionId, rawVersion, contour };
    }
    const name = params.get("session") || "";
    const act = params.get("act") || "";
    return name ? { name, id: null, toAct: act ? { id: act } : null } : null;
}

export function App({ updateReady, updating, onApplyUpdate, installable, onInstall }) {
    const [tree, setTree] = useState(null);
    const [snapshot, setSnapshot] = useState(null);
    useWindowTimer(windowMoments((snapshot?.sessions || []).flatMap((s) => s.waiting || [])));
    const [treeError, setTreeError] = useState(null);
    const [hostError, setHostError] = useState(null);
    const [hostHistory, setHostHistory] = useState([]);
    const [ageSec, setAgeSec] = useState(null);
    const [conn, setConn] = useState({ kind: "loading" });
    // When the screens last had the tree: the time a link that drops says its
    // data is from. A live link keeps it here rather than in conn: conn is
    // handed to the header and the sheet of the route, and a new one on every
    // frame of the stream is a change for both with nothing in it changed.
    const lastTree = useRef(null);
    const faults = useFaults();

    const routed = useRef(false);
    const picking = useRef(false);
    const [here, setHere] = useState("");
    const [via, setVia] = useState("");
    const [routeWhy, setRouteWhy] = useState("");
    const repick = useCallback(async (avoid = "") => {
        if (picking.current) return false;
        picking.current = true;
        try {
            const was = api.current().base;
            const r = await pick({ fetch: api.direct, token: api.fetchToken, avoid });
            api.use({ base: r.base, via: r.via, token: r.token });
            tellEndpoints(r.endpoints.map((e) => e.url));
            setHere(r.here);
            setVia(r.via);
            setRouteWhy(r.why);
            return r.base !== was;
        } finally {
            picking.current = false;
        }
    }, []);
    const onRecheck = useCallback(() => { repick(); }, [repick]);
    const [routeOpen, setRouteOpen] = useState(false);
    const openRoute = useCallback(() => setRouteOpen(true), []);
    const closeRoute = useCallback(() => setRouteOpen(false), []);

    // When the stream last delivered a valid frame, including identical ones.
    // An OPEN EventSource stays silent when Docker stalls, so freshness is
    // measured from received frames rather than readyState.
    const streamAt = useRef(0);
    const streamFresh = () => streamAt.current > 0 && Date.now() - streamAt.current < STREAM_FRESH_MS;

    const load = useCallback(async ({ withTree = true } = {}) => {
        const [treeResult, hostResult] = withTree
            ? await Promise.allSettled([loadTree(), loadHost()])
            : [null, (await Promise.allSettled([loadHost()]))[0]];

        const results = treeResult ? [treeResult, hostResult] : [hostResult];
        const auth = results.find((r) => r.status === "rejected" && r.reason && r.reason.unauthorized);
        if (auth) {
            toLogin(auth.reason);
            return;
        }

        if (treeResult) {
            if (treeResult.status === "fulfilled") {
                setTree(treeResult.value.tree);
                setTreeError(null);
                lastTree.current = treeResult.value.at;
            } else {
                const err = treeResult.reason;
                setTreeError(err ? err.message : "the tree is unavailable");
            }
        }

        if (hostResult.status === "fulfilled") {
            const { snapshot: fresh, ageSec: age } = hostResult.value;
            if (!lastTree.current) lastTree.current = hostResult.value.at;
            setSnapshot(fresh);
            setAgeSec(age);
            setHostHistory((prev) => trim([...prev, point(fresh)]));
            setHostError(null);
            setHostName(fresh.hostName);
            setProfileMap(fresh.profileMap);
            setAgents(fresh.host && fresh.host.agents);
            setLiveSessions(fresh.sessions);
            setLayout(fresh);
            if (fresh.hostName) document.title = fresh.hostName;
        } else {
            setAgeSec(null);
            setHostError(hostResult.reason ? hostResult.reason.message : "the agent snapshot is unavailable");
        }

        // Worst status across asked endpoints wins: a proxy 502 on /api/tree
        // marks the link offline even if /api/host answered, while a panel
        // refusal (X-Aacpanel) keeps the link live.
        const links = results.map(linkOf);
        const kind = links.some((l) => l.kind === "offline")
            ? "offline"
            : links.some((l) => l.kind === "stale")
            ? "stale"
            : "live";
        const at = (links.find((l) => l.kind === kind && l.at) || links.find((l) => l.at) || {}).at;
        setConn((prev) => ({ ...prev, kind, at: at || lastTree.current || prev.at }));

        if (!routed.current && links.every((l) => l.route)) {
            routed.current = true;
            repick().then((changed) => changed && load({ withTree: true }));
        }
    }, [repick]);
    const refresh = useCallback(() => load({ withTree: true }), [load]);

    const asking = useRef("");
    useEffect(() => {
        api.watchFailures(async (dead) => {
            if (asking.current === dead) return;
            asking.current = dead;
            try {
                if (!(await failed(dead, { fetch: api.direct }))) return;
                api.use({});
                setVia("");
                repick(dead);
            } finally {
                asking.current = "";
            }
        });
        return () => api.watchFailures(null);
    }, [repick]);
    useEffect(() => {
        const timer = setInterval(() => {
            if (document.visibilityState === "visible" && routed.current) repick();
        }, PICK_MS);
        return () => clearInterval(timer);
    }, [repick]);

    const cluster = useNodes({ onUnauthorized: toLogin });
    const sessionsSnapshot = useMemo(() => mergeSnapshots(snapshot, cluster.states), [snapshot, cluster.states]);

    // A feed opening, switching, or closing is told to the relevant hosts at
    // once: it clears calls and updates view marks without waiting for a tick.
    useEffect(() => {
        tellViewing((next, prev) => {
            const remoteNext = parseKey(next);
            const remotePrev = parseKey(prev);
            if (remotePrev && (!remoteNext || remoteNext.nodeId !== remotePrev.nodeId)) {
                cluster.pollNode(remotePrev.nodeId);
            }
            if (remoteNext) cluster.pollNode(remoteNext.nodeId);
            load({ withTree: false });
        });
        return () => tellViewing(null);
    }, [load, cluster.pollNode]);

    useEffect(() => {
        refresh();
        const timer = setInterval(() => {
            if (document.visibilityState === "visible") {
                load({ withTree: !streamFresh() });
                cluster.pollAll();
            }
        }, REFRESH_MS);
        const onVisible = () => document.visibilityState === "visible" && refresh();
        document.addEventListener("visibilitychange", onVisible);
        window.addEventListener("online", refresh);
        return () => {
            clearInterval(timer);
            document.removeEventListener("visibilitychange", onVisible);
            window.removeEventListener("online", refresh);
        };
    }, [load, refresh, cluster.pollAll]);

    const onTreeFrame = useCallback(() => {
        streamAt.current = Date.now();
        lastTree.current = new Date();
        setTreeError(null);
        setConn((prev) => (prev.kind === "live" ? prev : { kind: "live", at: lastTree.current }));
    }, []);
    const onTreeError = useCallback(() => {
        streamAt.current = 0;
    }, []);
    const onTree = useCallback((fresh) => {
        setTree(fresh);
    }, []);
    useTreeStream(onTree, onTreeError, onTreeFrame);

    const exec = useExec();

    const wait = useCatchUp(snapshot, refresh);


    const alerts = useAlerts();
    const openAlerts = openCount(alerts);

    const [theme, setTheme] = useState(() => {
        try {
            return localStorage.getItem(THEME_KEY) === "sky" ? "sky" : "space";
        } catch {
            return "space";
        }
    });
    useEffect(() => {
        document.documentElement.classList.toggle("sky", theme === "sky");
        try {
            localStorage.setItem(THEME_KEY, theme);
        } catch {
        }
    }, [theme]);
    const onTheme = useCallback(() => setTheme((t) => (t === "sky" ? "space" : "sky")), []);

    const [jump, setJump] = useState(() => wanted(location.search));
    useEffect(() => {
        watchOpen((url) => setJump(wanted(new URL(url, location.href).search)));
    }, []);
    const onJumped = useCallback(() => {
        setJump(null);
        if (location.search) history.replaceState(history.state, "", location.pathname);
    }, []);

    const toast = useToast();
    const share = useShareInbox();
    useEffect(() => watchShareError((reason) => {
        toast("Could not open shared file", reason, true);
    }), [toast]);
    useEffect(() => {
        const params = new URLSearchParams(location.search);
        const flag = params.get("share");
        if (flag !== "retry" && flag !== "failed") return;
        params.delete("share");
        const query = params.toString();
        history.replaceState(history.state, "", location.pathname + (query ? `?${query}` : ""));
        if (flag === "failed") {
            toast("Share failed", "The shared item could not be saved — try sharing it again.", true);
        } else {
            toast("Share again", "The panel was not ready yet — share it one more time.", true);
        }
    }, [toast]);
    useEffect(() => {
        const hasFiles = (event) => {
            const types = event.dataTransfer && event.dataTransfer.types;
            return Boolean(types && Array.from(types).includes("Files"));
        };
        const stopFileNav = (event) => {
            if (hasFiles(event)) event.preventDefault();
        };
        window.addEventListener("dragover", stopFileNav);
        window.addEventListener("drop", stopFileNav);
        return () => {
            window.removeEventListener("dragover", stopFileNav);
            window.removeEventListener("drop", stopFileNav);
        };
    }, []);

    const shared = {
        snapshot, sessionsSnapshot, nodesLoading: cluster.loading,
        tree, treeError, hostError, ageSec, history: hostHistory, faults,
        alerts, openAlerts, exec, onRefresh: refresh, wait, theme, onTheme,
        updateReady, updating, onApplyUpdate, jump, onJumped,
        installable, onInstall,
        route: { here, via, why: routeWhy, onRecheck, onOpen: openRoute },
    };

    const wide = useWide();
    const still = asOf({ conn, ageSec, snapshot });
    const sheet = html`
        <${RouteSheet}
            open=${routeOpen}
            onClose=${closeRoute}
            route=${shared.route}
            conn=${conn}
            ageSec=${ageSec}
            insecure=${!!(snapshot && snapshot.cookieInsecure)}
            onRetry=${refresh}
        />
    `;
    if (wide) {
        return html`
            <${ShareContext.Provider} value=${share}>
                <${AsOf.Provider} value=${still}>
                    <${DesktopShell} ...${shared} />
                <//>
                ${sheet}
            <//>
        `;
    }

    return html`
        <${ShareContext.Provider} value=${share}>
            <${AsOf.Provider} value=${still}>
                <${MobileShell}
                    ...${shared}
                    conn=${conn}
                />
            <//>
            ${sheet}
        <//>
    `;
}
