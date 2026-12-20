// Application data and the choice of shell by screen width.
import { useCallback, useEffect, useRef, useState } from "preact/hooks";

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
import { tellViewing } from "./viewing.js";
import { useWindowTimer, windowMoments } from "./commandwindow.js";


const REFRESH_MS = 15000;

const HISTORY_POINTS = 240;

const PICK_MS = 5 * 60 * 1000;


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

    const refresh = useCallback(async () => {
        const [treeResult, hostResult] = await Promise.allSettled([loadTree(), loadHost()]);

        if (treeResult.status === "fulfilled") {
            setTree(treeResult.value.tree);
            setTreeError(null);
            lastTree.current = treeResult.value.at;
            setConn({ kind: treeResult.value.stale ? "stale" : "live", at: treeResult.value.at });
            if (!routed.current) {
                routed.current = true;
                repick().then((changed) => changed && refresh());
            }
        } else {
            const err = treeResult.reason;
            if (err && err.unauthorized) {
                toLogin(err);
                return;
            }
            setTreeError(err ? err.message : "the tree is unavailable");
            // The panel itself refusing the tree is docker silent behind it:
            // the link is up, and the screen of the containers says what
            // broke. A refusal from a proxy in front of the panel, or no
            // answer at all, is the link.
            const answered = Boolean(err && err.fromPanel);
            setConn((prev) => ({ ...prev, kind: answered ? "live" : "offline", at: lastTree.current || prev.at }));
            if (!routed.current && err && (answered || !err.status)) {
                routed.current = true;
                repick().then((changed) => changed && refresh());
            }
        }

        if (hostResult.status === "fulfilled") {
            const { snapshot: fresh, ageSec: age } = hostResult.value;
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
    }, []);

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

    // A feed opening is told to the host at once: it is what clears the
    // mark of a call on every device.
    useEffect(() => {
        tellViewing(refresh);
        return () => tellViewing(null);
    }, [refresh]);

    useEffect(() => {
        refresh();
        const timer = setInterval(() => {
            if (document.visibilityState === "visible") refresh();
        }, REFRESH_MS);
        const onVisible = () => document.visibilityState === "visible" && refresh();
        document.addEventListener("visibilitychange", onVisible);
        window.addEventListener("online", refresh);
        return () => {
            clearInterval(timer);
            document.removeEventListener("visibilitychange", onVisible);
            window.removeEventListener("online", refresh);
        };
    }, [refresh]);

    const onTree = useCallback((fresh) => {
        lastTree.current = new Date();
        setTree(fresh);
        setTreeError(null);
        setConn((prev) => (prev.kind === "live" ? prev : { kind: "live", at: lastTree.current }));
    }, []);
    useTreeStream(onTree);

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

    const shared = {
        snapshot, tree, treeError, hostError, ageSec, history: hostHistory, faults,
        alerts, openAlerts, exec, onRefresh: refresh, wait, theme, onTheme,
        updateReady, updating, onApplyUpdate, jump, onJumped,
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
            <${AsOf.Provider} value=${still}>
                <${DesktopShell} ...${shared} />
            <//>
            ${sheet}
        `;
    }

    return html`
        <${AsOf.Provider} value=${still}>
            <${MobileShell}
                ...${shared}
                conn=${conn}
                installable=${installable}
                onInstall=${onInstall}
            />
        <//>
        ${sheet}
    `;
}
