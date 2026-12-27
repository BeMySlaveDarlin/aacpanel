import { useEffect, useRef, useState } from "preact/hooks";
import { adaptArchive, nodeIdOf } from "./nodes.js";

export const PERIODS = [
    { id: "30m", label: "30 min" },
    { id: "1h", label: "Hour" },
    { id: "24h", label: "Day" },
    { id: "7d", label: "Week" },
    { id: "30d", label: "Month" },
];

const RESOLUTION = {
    raw: "raw samples",
    "1m": "minute averages",
    "1h": "hour averages",
};

export function resolutionText(resolution, stepSec) {
    const name = RESOLUTION[resolution] || resolution;
    if (!stepSec) return name;
    if (stepSec < 60) return `${name}, step ${stepSec} s`;
    if (stepSec < 3600) return `${name}, step ${Math.round(stepSec / 60)} min`;
    return `${name}, step ${Math.round(stepSec / 3600)} h`;
}

export function bucketText(resolution, stepSec) {
    const name = resolution === "1h" ? "hour slices" : "minute slices";
    if (!stepSec) return name;
    if (stepSec < 3600) return `${name}, step ${Math.round(stepSec / 60)} min`;
    return `${name}, step ${Math.round(stepSec / 3600)} h`;
}

const LOADING = { kind: "loading" };

// useEndpoint stays loading without asking while url is empty: a caller that
// still waits for what the address depends on passes none.
export function useEndpoint(url, what) {
    const [state, setAnswer] = useState(LOADING);

    useEffect(() => {
        let alive = true;
        const setState = (answer) => setAnswer({ ...answer, url });
        setAnswer(LOADING);
        if (!url) return undefined;

        fetch(url, { credentials: "same-origin" })
            .then(async (response) => {
                if (!alive) return;
                if (response.status === 503 || response.status === 500) {
                    setState({
                        kind: "unavailable",
                        error: response.status === 503
                            ? `${what} is unavailable: the database is not answering`
                            : `${what} is unavailable: the server could not give it away`,
                    });
                    return;
                }
                if (!response.ok) {
                    setState({ kind: "failed", error: await text(response) });
                    return;
                }
                const data = await response.json();
                if (alive) setState({ kind: "ready", data });
            })
            .catch(() => {
                if (alive) setState({ kind: "failed", error: "the network is unavailable" });
            });

        return () => {
            alive = false;
        };
    }, [url, what]);

    // The answer in hand on the draw a new question comes with is to the one
    // before it.
    return state.url === url ? state : LOADING;
}

export function useHistory(subject, metric, period) {
    const query = new URLSearchParams({ subject, metric, period });
    const state = useEndpoint(`/api/history?${query}`, "the history");
    return state.kind === "ready" ? { kind: "ready", series: state.data } : state;
}

export function useSessionsHistory(period, page = {}) {
    const query = new URLSearchParams({ period });
    if (page.limit) query.set("limit", page.limit);
    if (page.offset) query.set("offset", page.offset);
    const state = useEndpoint(`/api/history/sessions?${query}`, "the session history");
    return state.kind === "ready" ? { kind: "ready", sessions: state.data } : state;
}

export function useArchiveSearch(reset) {
    const [query, setQuery] = useState("");
    const [q, setQ] = useState("");
    const timer = useRef(null);
    useEffect(() => () => clearTimeout(timer.current), []);
    const onInput = (event) => {
        const value = event.currentTarget.value;
        setQuery(value);
        clearTimeout(timer.current);
        const apply = () => {
            setQ(value.trim());
            reset();
        };
        if (value.trim()) timer.current = setTimeout(apply, 250);
        else apply();
    };
    return { query, q, onInput };
}

// useSessionsArchive asks nothing while held, so a list whose size waits for
// the session settings asks once, by the settings, not first by the default.
export function useSessionsArchive({ limit, offset, skip, profile, contour, project, q, held = false } = {}) {
    const query = new URLSearchParams();
    if (limit) query.set("limit", limit);
    if (project) query.set("project", project);
    if (offset) query.set("offset", offset);
    if (q) query.set("q", q);
    if (skip && skip.length) query.set("skip", skip.join(","));
    if (contour) query.set("contour", contour);
    else if (profile) query.set("profile", profile);
    const state = useEndpoint(held ? "" : `/api/sessions/archive?${query}`, "the session archive");
    const nodeId = nodeIdOf(contour) || nodeIdOf(profile) || nodeIdOf(project);
    if (state.kind === "ready") {
        return { kind: "ready", archive: nodeId ? adaptArchive(nodeId, state.data) : state.data };
    }
    return state;
}

export function useNetHistory(period) {
    const state = useEndpoint(`/api/history/net?period=${encodeURIComponent(period)}`, "the network history");
    return state.kind === "ready" ? { kind: "ready", net: state.data } : state;
}

// netPlot converts one interface into the uPlot format.
export function netPlot(history, iface) {
    if (!history || !history.t || history.t.length === 0 || !iface) return null;
    const has = (row) => row.some((v) => v !== null && v !== undefined);
    if (!has(iface.rx) && !has(iface.tx)) return null;
    const fix = (row) => row.map((v) => (v === undefined ? null : v));
    return [history.t, fix(iface.rx), fix(iface.tx)];
}

async function text(response) {
    const body = (await response.text()).trim();
    try {
        const parsed = JSON.parse(body);
        if (parsed && parsed.error) return parsed.error;
    } catch (err) {
    }
    return body || `the server answered ${response.status}`;
}

// toPlot converts the server response into the uPlot format.
export function toPlot(series) {
    if (!series || !series.t || series.t.length === 0) return null;

    const step = series.stepSec || 0;
    if (!step) return [series.t, series.avg, series.max];

    const t = [];
    const avg = [];
    const max = [];

    for (let i = 0; i < series.t.length; i++) {
        if (i > 0 && series.t[i] - series.t[i - 1] > step * 1.5) {
            t.push(series.t[i - 1] + step);
            avg.push(null);
            max.push(null);
        }
        t.push(series.t[i]);
        avg.push(series.avg[i]);
        max.push(series.max[i]);
    }

    return [t, avg, max];
}
