import { useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { inline, PathRoot, render } from "../../md.js";
import { LinkContext } from "../../links.js";
import { useDocPaths } from "../repo/docfile.js";
import { knows, useExec, whyNot } from "../../exec.js";
import { useAction } from "../../actions/gate.js";
import { serves } from "../../actions/registry.js";
import { Icon } from "../../ui/icons.js";
import { Sheet } from "../../ui/sheet.js";
import { Trouble } from "../../ui/trouble.js";
import { EFFORT_LABELS, LAUNCH_AGENTS } from "../profiles/agents.js";
import { modelRows, traitOf } from "../profiles/controls.js";
import { markSummaryAllVoiced, setSummaryItemVoiced } from "../../data/summary.js";
import { Issue } from "./parts.js";
import {
    loadSummaryPrefs,
    localDateString,
    parseLocalDate,
    recentLocalDays,
    saveSummaryPrefs,
    summaryPeriodParams,
    summaryQueryString,
} from "./state.js";

export const TASK_PERIODS = [
    { id: "today", label: "Today" },
    { id: "yesterday", label: "Yesterday" },
    { id: "week", label: "Week" },
];

export const SUMMARY_PERIODS = [
    { id: "today", label: "Today" },
    { id: "yesterday", label: "Yesterday" },
    { id: "week", label: "Week" },
    { id: "since_last", label: "Since last" },
    { id: "range", label: "Interval" },
    { id: "days", label: "Days" },
];

export const SUMMARY_STATUSES = [
    { id: "done", label: "Done" },
    { id: "in_progress", label: "In progress" },
    { id: "waiting", label: "Waiting" },
    { id: "new", label: "New" },
    { id: "cancelled", label: "Cancelled" },
];

const DEFAULT_EFFORTS = {
    claude: ["low", "medium", "high", "xhigh", "max"],
    codex: ["low", "medium", "high", "xhigh", "max", "ultra"],
    agy: ["low", "medium", "high", "xhigh"],
};

function contourEntries(contours, fallbackId, fallbackName, loadedProfiles) {
    const source = (loadedProfiles && loadedProfiles.length > 0) ? loadedProfiles : (contours || []);
    const out = [];
    const seen = new Set();
    for (const c of source) {
        const id = Number(c && c.id);
        const label = (c && (c.name || c.profile)) || "";
        if (!id || !label || seen.has(id)) continue;
        seen.add(id);
        out.push({ id, name: label });
    }
    if (fallbackId && !seen.has(Number(fallbackId))) {
        out.unshift({ id: Number(fallbackId), name: fallbackName || String(fallbackId) });
    }
    return out;
}

function availableAgents(snapshot) {
    const listed = snapshot && snapshot.host && Array.isArray(snapshot.host.agents)
        ? snapshot.host.agents
        : null;
    const out = LAUNCH_AGENTS.filter((a) => (listed ? listed.includes(a.id) : serves(a.id)));
    return out.length > 0 ? out : LAUNCH_AGENTS;
}

function defaultRangeDates() {
    const today = new Date();
    const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
    return { from: localDateString(yesterday), to: localDateString(today) };
}

function formatSummaryCopy(contourName, summary) {
    if (!summary) return "";
    if (!summary.items || summary.items.length === 0) return summary.text || "";
    const groups = groupSummaryItems(summary.items);
    const lines = [];
    if (contourName) lines.push(contourName);
    for (const proj of groups) {
        if (lines.length > 0) lines.push("");
        lines.push(proj.project);
        for (const sec of proj.sections) {
            lines.push(`${sec.label}:`);
            for (const item of sec.items) {
                lines.push(`- ${item.text}`);
            }
        }
    }
    return lines.join("\n").trim();
}

export function groupSummaryItems(items) {
    const byProject = new Map();
    for (const item of items || []) {
        const key = item.project || "Other";
        let bucket = byProject.get(key);
        if (!bucket) {
            bucket = { project: key, projectPath: item.projectPath || "", items: [] };
            byProject.set(key, bucket);
        } else if (!bucket.projectPath && item.projectPath) {
            bucket.projectPath = item.projectPath;
        }
        bucket.items.push(item);
    }
    const out = [];
    for (const bucket of byProject.values()) {
        const sections = [];
        for (const st of SUMMARY_STATUSES) {
            const list = bucket.items.filter((it) => it.status === st.id);
            if (list.length > 0) {
                sections.push({ id: st.id, label: st.label, items: list });
            }
        }
        if (sections.length > 0) {
            out.push({ project: bucket.project, projectPath: bucket.projectPath, total: bucket.items.length, voiced: bucket.items.filter((it) => Boolean(it.voicedAt)).length, sections });
        }
    }
    return out;
}

export function SummarySheet({ contour, name, contours = [], snapshot = null, initialContour = null, period: initialPeriod = null, onClose, onOpen }) {
    const run = useAction();
    const exec = useExec();
    const alive = useRef(true);
    useEffect(() => {
        alive.current = true;
        return () => { alive.current = false; };
    }, []);

    const agents = useMemo(() => availableAgents(snapshot), [snapshot]);

    const [loadedProfiles, setLoadedProfiles] = useState(null);
    const [claudeCatalog, setClaudeCatalog] = useState(null);
    const [schemaTraits, setSchemaTraits] = useState(null);
    const [codexCatalogs, setCodexCatalogs] = useState({});
    const [agyCatalog, setAgyCatalog] = useState(null);

    const contourList = useMemo(
        () => contourEntries(contours, contour, name, loadedProfiles),
        [contours, contour, name, loadedProfiles],
    );

    const [pickedContour, setPickedContour] = useState(() => {
        if (initialContour) return Number(initialContour);
        const saved = loadSummaryPrefs().contour;
        if (saved && contourEntries(contours, contour, name, null).some((c) => c.id === saved)) return saved;
        return Number(contour) || 0;
    });

    const activeContourObj = contourList.find((c) => c.id === pickedContour)
        || contourList.find((c) => c.id === Number(contour))
        || contourList[0]
        || { id: Number(contour), name: name || "" };
    const activeContour = activeContourObj.id;
    const activeContourName = activeContourObj.name;

    const [mode, setMode] = useState(() => {
        if (initialPeriod && SUMMARY_PERIODS.some((p) => p.id === initialPeriod)) return initialPeriod;
        const saved = loadSummaryPrefs().mode;
        if (saved && SUMMARY_PERIODS.some((p) => p.id === saved)) return saved;
        return "today";
    });
    const initRange = useMemo(defaultRangeDates, []);
    const [rangeFrom, setRangeFrom] = useState(initRange.from);
    const [rangeTo, setRangeTo] = useState(initRange.to);
    const [days, setDays] = useState(() => [localDateString()]);
    const [dayInput, setDayInput] = useState(() => localDateString());
    const quickDays = useMemo(() => recentLocalDays(14), []);

    const [agent, setAgent] = useState(() => {
        const saved = loadSummaryPrefs().agent;
        if (saved && agents.some((a) => a.id === saved)) return saved;
        return agents[0].id;
    });
    const [modelsByAgent, setModelsByAgent] = useState(() => ({
        claude: "sonnet",
        codex: "",
        agy: "",
        ...(loadSummaryPrefs().models || {}),
    }));
    const [effortsByAgent, setEffortsByAgent] = useState(() => ({
        claude: "",
        codex: "",
        agy: "",
        ...(loadSummaryPrefs().efforts || {}),
    }));

    const selectedModel = modelsByAgent[agent] || "";
    const selectedEffort = effortsByAgent[agent] || "";

    // Persist contour, period mode, agent, model and effort choices across opens.
    useEffect(() => {
        const next = {
            contour: activeContour,
            mode,
            agent,
            models: modelsByAgent,
            efforts: effortsByAgent,
        };
        saveSummaryPrefs(next);
    }, [activeContour, mode, agent, modelsByAgent, effortsByAgent]);

    // Load contour list + Claude model catalog + schema model traits once on open.
    useEffect(() => {
        const controller = new AbortController();
        (async () => {
            try {
                const [pRes, sRes] = await Promise.all([
                    fetch("/api/profiles", { credentials: "same-origin", signal: controller.signal }),
                    fetch("/api/profiles/schema", { credentials: "same-origin", signal: controller.signal }),
                ]);
                if (pRes.ok) {
                    const body = await pRes.json();
                    if (alive.current) {
                        if (Array.isArray(body.profiles) && body.profiles.length > 0) setLoadedProfiles(body.profiles);
                        if (body.models) setClaudeCatalog(body.models);
                    }
                }
                if (sRes.ok) {
                    const body = await sRes.json();
                    if (alive.current && body.modelTraits) setSchemaTraits(body.modelTraits);
                }
            } catch {
            }
        })();
        return () => controller.abort();
    }, []);

    const safeCodexContour = /^[A-Za-z0-9._-]+$/.test(activeContourName) ? activeContourName : "";
    const codexKey = safeCodexContour || "_default";

    // Fetch Codex or Gemini model catalogs lazily only when selected.
    useEffect(() => {
        if (agent !== "codex" || codexCatalogs[codexKey]) return undefined;
        const controller = new AbortController();
        const url = safeCodexContour
            ? `/api/codex/models?contour=${encodeURIComponent(safeCodexContour)}`
            : "/api/codex/models";
        (async () => {
            try {
                const res = await fetch(url, { credentials: "same-origin", signal: controller.signal });
                const body = res.ok ? await res.json() : { state: "unknown", reason: `the server answered ${res.status}` };
                if (alive.current) setCodexCatalogs((prev) => ({ ...prev, [codexKey]: body }));
            } catch {
                if (alive.current && !controller.signal.aborted) {
                    setCodexCatalogs((prev) => ({ ...prev, [codexKey]: { state: "unknown", reason: "the network is unavailable" } }));
                }
            }
        })();
        return () => controller.abort();
    }, [agent, safeCodexContour, codexKey, codexCatalogs]);

    useEffect(() => {
        if (agent !== "agy" || agyCatalog) return undefined;
        const controller = new AbortController();
        (async () => {
            try {
                const res = await fetch("/api/agy/models", { credentials: "same-origin", signal: controller.signal });
                const body = res.ok ? await res.json() : { state: "unknown", reason: `the server answered ${res.status}` };
                if (alive.current) setAgyCatalog(body);
            } catch {
                if (alive.current && !controller.signal.aborted) {
                    setAgyCatalog({ state: "unknown", reason: "the network is unavailable" });
                }
            }
        })();
        return () => controller.abort();
    }, [agent, agyCatalog]);

    // Build model options and allowed efforts for the selected agent.
    const modelState = useMemo(() => {
        if (agent === "claude") {
            const rows = modelRows(claudeCatalog);
            const trait = traitOf(schemaTraits, claudeCatalog, selectedModel || "sonnet");
            let efforts = DEFAULT_EFFORTS.claude;
            let noEffort = "";
            if (trait) {
                if (!trait.effort) {
                    efforts = [];
                    noEffort = `${selectedModel || "This model"} has no effort setting`;
                } else if (Array.isArray(trait.efforts) && trait.efforts.length > 0) {
                    efforts = trait.efforts.filter((e) => e !== "ultracode");
                }
            }
            return { options: rows.map((r) => ({ value: r.value, label: r.name })), loading: false, note: "", efforts, noEffort };
        }
        const data = agent === "codex" ? codexCatalogs[codexKey] : agyCatalog;
        if (!data) {
            return {
                options: [],
                loading: true,
                note: agent === "codex" ? "Loading Codex models…" : "Loading Gemini models…",
                efforts: DEFAULT_EFFORTS[agent] || [],
                noEffort: "",
            };
        }
        const list = (data.state === "ok" && Array.isArray(data.models)) ? data.models : [];
        const options = list.map((m) => ({ value: m.model, label: m.name || m.model, efforts: m.efforts || [], defaultEffort: m.effort || "" }));
        const found = list.find((m) => m.model === selectedModel);
        let efforts = DEFAULT_EFFORTS[agent] || [];
        let noEffort = "";
        if (found) {
            efforts = Array.isArray(found.efforts) ? found.efforts : [];
            if (efforts.length === 0) noEffort = `${found.name || found.model} has no effort setting`;
        }
        const note = data.state === "ok" ? "" : (data.reason || "The model catalog could not be loaded.");
        return { options, loading: false, note, efforts, noEffort };
    }, [agent, claudeCatalog, schemaTraits, codexCatalogs, codexKey, agyCatalog, selectedModel]);

    // Auto-select first catalog model for Codex/Gemini when empty, and clear unsupported effort.
    useEffect(() => {
        if (agent !== "claude" && !selectedModel && modelState.options.length > 0) {
            setModelsByAgent((prev) => (prev[agent] ? prev : { ...prev, [agent]: modelState.options[0].value }));
        }
    }, [agent, selectedModel, modelState.options]);

    useEffect(() => {
        if (selectedEffort && !modelState.loading && !modelState.efforts.includes(selectedEffort)) {
            setEffortsByAgent((prev) => ({ ...prev, [agent]: "" }));
        }
    }, [agent, selectedEffort, modelState.loading, modelState.efforts]);

    const period = useMemo(
        () => summaryPeriodParams({ mode, rangeFrom, rangeTo, days }),
        [mode, rangeFrom, rangeTo, days],
    );
    const queryStr = useMemo(
        () => (activeContour && period.valid ? summaryQueryString(activeContour, period) : ""),
        [activeContour, period],
    );

    const [state, setState] = useState({ loading: true, summary: null, stale: false, lastVoicedAt: null, stats: null, error: "", running: false });
    const [copied, setCopied] = useState(false);
    const [busyItems, setBusyItems] = useState({});
    const [busyAll, setBusyAll] = useState(false);
    const [openSources, setOpenSources] = useState({});

    useEffect(() => {
        if (!queryStr) {
            setState((was) => ({ ...was, loading: false, summary: null, stale: false, stats: null, error: "" }));
            return undefined;
        }
        const controller = new AbortController();
        setState((was) => ({ ...was, loading: true, error: "" }));
        setOpenSources({});
        (async () => {
            try {
                const response = await fetch(`/api/tasks/summary?${queryStr}`, { credentials: "same-origin", signal: controller.signal });
                if (!response.ok) throw new Error(`The summary is unavailable (${response.status}).`);
                const body = await response.json();
                if (!alive.current || controller.signal.aborted) return;
                setState({
                    loading: false,
                    running: false,
                    summary: body.summary || null,
                    stale: Boolean(body.stale),
                    lastVoicedAt: body.lastVoicedAt || null,
                    stats: body.stats || null,
                    error: "",
                });
            } catch (err) {
                if (!alive.current || controller.signal.aborted) return;
                setState((was) => ({ ...was, loading: false, running: false, summary: null, error: err.message }));
            }
        })();
        return () => controller.abort();
    }, [queryStr]);

    const summarize = async () => {
        if (!period.valid) return;
        const result = await run("task.summary", String(activeContour), {
            contour: activeContour,
            mode: period.mode,
            from: period.from,
            until: period.until,
            windows: period.windows,
            days: period.days,
            agent,
            model: selectedModel,
            effort: selectedEffort,
        }, {
            onSend: () => { if (alive.current) setState((was) => ({ ...was, running: true, error: "" })); },
        });
        if (!alive.current) return;
        if (result.ok && result.data && result.data.summary) {
            setOpenSources({});
            setState({
                loading: false,
                running: false,
                summary: result.data.summary,
                stale: Boolean(result.data.stale),
                lastVoicedAt: result.data.lastVoicedAt || state.lastVoicedAt,
                stats: result.data.stats || state.stats,
                error: "",
            });
        } else if (result.ok && result.data && result.data.stats && result.data.stats.unvoicedEvents === 0) {
            setState((was) => ({ ...was, running: false, stats: result.data.stats, error: "" }));
        } else if (result.ok) {
            setState((was) => ({ ...was, running: false, error: "The host returned no summary." }));
        } else {
            setState((was) => ({ ...was, running: false, error: result.cancelled ? "" : result.error }));
        }
    };

    const toggleVoiced = async (item) => {
        if (busyItems[item.id]) return;
        const nextVoiced = !item.voicedAt;
        setBusyItems((prev) => ({ ...prev, [item.id]: true }));
        try {
            const body = await setSummaryItemVoiced(item.id, nextVoiced);
            if (!alive.current) return;
            setState((was) => {
                if (!was.summary) return was;
                const items = (was.summary.items || []).map((row) => (row.id === item.id ? body.item : row));
                return {
                    ...was,
                    lastVoicedAt: body.lastVoicedAt !== undefined ? body.lastVoicedAt : was.lastVoicedAt,
                    summary: { ...was.summary, items },
                    error: "",
                };
            });
        } catch (err) {
            if (alive.current) setState((was) => ({ ...was, error: err.message }));
        } finally {
            if (alive.current) setBusyItems((prev) => ({ ...prev, [item.id]: false }));
        }
    };

    const markAllVoiced = async () => {
        if (!state.summary || busyAll) return;
        setBusyAll(true);
        try {
            const body = await markSummaryAllVoiced(state.summary.id, true);
            if (!alive.current) return;
            setState((was) => {
                if (!was.summary) return was;
                return {
                    ...was,
                    lastVoicedAt: body.lastVoicedAt !== undefined ? body.lastVoicedAt : was.lastVoicedAt,
                    summary: { ...was.summary, items: body.items || was.summary.items },
                    error: "",
                };
            });
        } catch (err) {
            if (alive.current) setState((was) => ({ ...was, error: err.message }));
        } finally {
            if (alive.current) setBusyAll(false);
        }
    };

    const copy = async () => {
        try {
            await navigator.clipboard.writeText(formatSummaryCopy(activeContourName, state.summary));
            if (alive.current) {
                setCopied(true);
                setTimeout(() => { if (alive.current) setCopied(false); }, 1500);
            }
        } catch {
            if (alive.current) setState((was) => ({ ...was, error: "The summary could not be copied." }));
        }
    };

    const toggleDay = (dateStr) => {
        setDays((prev) => (prev.includes(dateStr) ? prev.filter((d) => d !== dateStr) : [...prev, dateStr].sort()));
    };
    const addDay = () => {
        if (!parseLocalDate(dayInput)) return;
        setDays((prev) => (prev.includes(dayInput) ? prev : [...prev, dayInput].sort()));
    };

    const groups = useMemo(
        () => (state.summary ? groupSummaryItems(state.summary.items) : []),
        [state.summary],
    );
    const totalItems = state.summary && state.summary.items ? state.summary.items.length : 0;
    const voicedItems = state.summary && state.summary.items ? state.summary.items.filter((it) => Boolean(it.voicedAt)).length : 0;
    const allVoiced = totalItems > 0 && voicedItems === totalItems;
    const hasUnvoicedWork = !state.stats || state.stats.unvoicedEvents > 0 || (totalItems > 0 && !allVoiced);
    const canSummarize = !state.loading && !state.running && period.valid && knows(exec, "task.summary") && hasUnvoicedWork;
    const extraDays = days.filter((d) => !quickDays.some((q) => q.date === d));
    const statsHint = !state.loading && state.stats && period.valid ? (
        state.stats.totalEvents === 0
            ? "No recorded activity in this period."
            : state.stats.unvoicedEvents === 0 && (totalItems === 0 || allVoiced)
                ? `Everything in this period has already been voiced (${state.stats.alreadyVoicedTasks} ${state.stats.alreadyVoicedTasks === 1 ? "task" : "tasks"}).`
                : state.stats.unvoicedEvents > 0
                    ? `${state.stats.unvoicedTasks} ${state.stats.unvoicedTasks === 1 ? "task" : "tasks"} with unvoiced activity${state.stats.alreadyVoicedTasks > 0 ? ` · ${state.stats.alreadyVoicedTasks} already voiced skipped` : ""}${state.stale ? " · new activity since last summary" : ""}`
                    : ""
    ) : "";

    const summaryAgentLabel = (id) => ({ claude: "Claude", codex: "Codex", agy: "Gemini" }[id] || id || "Claude");

    return html`<${Sheet} open tall onClose=${onClose} label="Stand-up summary">
        <div class="tqsumsheet">
            <div class="shead"><span class="stitle">Stand-up summary · ${activeContourName}</span></div>

            <div class="tqsumform">
                ${contourList.length > 1 && html`
                    <div class="tqsumfield">
                        <span class="tqsumlabel">Contour</span>
                        <div class="tqsumchips" role="radiogroup" aria-label="Contour">
                            ${contourList.map((c) => html`
                                <button class="chip" type="button" role="radio" key=${c.id}
                                    aria-checked=${activeContour === c.id ? "true" : "false"}
                                    aria-pressed=${activeContour === c.id ? "true" : "false"}
                                    onClick=${() => setPickedContour(c.id)}>${c.name}</button>
                            `)}
                        </div>
                    </div>
                `}

                <div class="tqsumfield">
                    <span class="tqsumlabel">Period</span>
                    <div class="tqsumchips tqperiods" role="radiogroup" aria-label="Summary period">
                        ${SUMMARY_PERIODS.map((item) => html`
                            <button class="chip" type="button" role="radio" key=${item.id}
                                aria-checked=${mode === item.id ? "true" : "false"}
                                aria-pressed=${mode === item.id ? "true" : "false"}
                                onClick=${() => setMode(item.id)}>${item.label}</button>
                        `)}
                    </div>
                    ${mode === "since_last" && html`
                        <p class="tqsumhint">
                            ${state.lastVoicedAt
                                ? html`Since last voiced stand-up: <time datetime=${state.lastVoicedAt}>${new Date(state.lastVoicedAt).toLocaleString()}</time>`
                                : "No stand-up marked voiced in this contour yet — using today."}
                        </p>
                    `}
                    ${mode === "range" && html`
                        <div class="tqsumrange">
                            <label><span>From</span><input type="date" aria-label="From date" value=${rangeFrom}
                                onInput=${(e) => setRangeFrom(e.currentTarget.value)} /></label>
                            <label><span>To</span><input type="date" aria-label="To date" value=${rangeTo}
                                onInput=${(e) => setRangeTo(e.currentTarget.value)} /></label>
                        </div>
                    `}
                    ${mode === "days" && html`
                        <div class="tqsumdays">
                            <div class="tqsumdaystrip" role="group" aria-label="Pick days">
                                ${quickDays.map((d) => {
                                    const on = days.includes(d.date);
                                    return html`<button class=${`tqdaybtn${on ? " on" : ""}`} type="button" key=${d.date}
                                        data-date=${d.date} aria-pressed=${on ? "true" : "false"}
                                        onClick=${() => toggleDay(d.date)}>
                                        <small>${d.weekday}</small><b>${d.day}</b>
                                    </button>`;
                                })}
                            </div>
                            <div class="tqsumdayadd">
                                <input type="date" aria-label="Add day" value=${dayInput}
                                    onInput=${(e) => setDayInput(e.currentTarget.value)} />
                                <button class="btn" type="button" onClick=${addDay}>Add day</button>
                            </div>
                            ${extraDays.length > 0 && html`
                                <div class="tqsumchips">
                                    ${extraDays.map((d) => html`
                                        <button class="chip" type="button" key=${d} aria-pressed="true"
                                            onClick=${() => toggleDay(d)}>${d} ×</button>
                                    `)}
                                </div>
                            `}
                        </div>
                    `}
                    ${!period.valid && html`<p class="tqsumwarn">${period.reason}</p>`}
                </div>

                <div class="tqsummodelgrid">
                    <div class="tqsumfield">
                        <span class="tqsumlabel">Agent</span>
                        <div class="tqsumchips" role="radiogroup" aria-label="Agent">
                            ${agents.map((a) => html`
                                <button class="chip tqagentchip" type="button" role="radio" key=${a.id}
                                    data-agent=${a.id}
                                    aria-checked=${agent === a.id ? "true" : "false"}
                                    aria-pressed=${agent === a.id ? "true" : "false"}
                                    onClick=${() => setAgent(a.id)}>${a.glyph()}<span>${a.name}</span></button>
                            `)}
                        </div>
                    </div>

                    <div class="tqsumfield">
                        <label class="tqsumlabel" for="tqsum-model">Model</label>
                        <select id="tqsum-model" class="tqsumsel" aria-label="Model"
                            value=${selectedModel}
                            disabled=${modelState.loading}
                            onChange=${(e) => setModelsByAgent((prev) => ({ ...prev, [agent]: e.currentTarget.value }))}>
                            ${modelState.options.length === 0 && html`<option value=${selectedModel}>${modelState.loading ? "Loading models…" : (selectedModel || "Default")}</option>`}
                            ${selectedModel && modelState.options.length > 0 && !modelState.options.some((o) => o.value === selectedModel) && html`
                                <option value=${selectedModel}>${selectedModel}</option>
                            `}
                            ${modelState.options.map((o) => html`<option key=${o.value} value=${o.value}>${o.label}</option>`)}
                        </select>
                        ${modelState.note && html`<p class="tqsumhint">${modelState.note}</p>`}
                    </div>
                </div>

                <div class="tqsumfield">
                    <span class="tqsumlabel">Effort</span>
                    ${modelState.noEffort
                        ? html`<p class="tqsumhint">${modelState.noEffort}</p>`
                        : html`<div class="tqsumchips" role="radiogroup" aria-label="Effort">
                            <button class="chip" type="button" role="radio"
                                aria-checked=${selectedEffort === "" ? "true" : "false"}
                                aria-pressed=${selectedEffort === "" ? "true" : "false"}
                                onClick=${() => setEffortsByAgent((prev) => ({ ...prev, [agent]: "" }))}>Default</button>
                            ${modelState.efforts.map((id) => html`
                                <button class="chip" type="button" role="radio" key=${id}
                                    aria-checked=${selectedEffort === id ? "true" : "false"}
                                    aria-pressed=${selectedEffort === id ? "true" : "false"}
                                    onClick=${() => setEffortsByAgent((prev) => ({ ...prev, [agent]: id }))}>${EFFORT_LABELS[id] || id}</button>
                            `)}
                        </div>`}
                </div>
            </div>

            <section class="tqtask tqsummary" aria-label="Stand-up summary result" aria-busy=${state.running ? "true" : "false"}>
                <div class="tqsumbar">
                    <button class="btn primary" type="button"
                        disabled=${!canSummarize}
                        title=${whyNot(exec, "task.summary")}
                        onClick=${summarize}>
                        ${state.running ? "Summarizing…" : state.summary ? "Summarize again" : "Summarize"}
                    </button>
                    ${state.summary && totalItems > 0 && html`
                        <button class="btn" type="button" disabled=${allVoiced || busyAll} onClick=${markAllVoiced}>
                            ${allVoiced ? "All voiced" : "Mark all voiced"}
                        </button>
                    `}
                    ${state.summary && html`
                        <button class="btn" type="button" onClick=${copy}>${copied ? "Copied" : "Copy"}</button>
                    `}
                </div>

                ${state.loading && html`<p class="tqsumhint">Checking activity…</p>`}
                ${statsHint && html`<p class="tqsumhint">${statsHint}</p>`}

                ${state.error && html`<${Trouble} what="Summary" error=${state.error} />`}

                ${state.summary && groups.length > 0 && html`
                    <div class="tqsumout">
                        <div class="tqsumprogress">
                            <span>${voicedItems} / ${totalItems} voiced</span>
                            <span class="tqsummeta">
                                <time datetime=${state.summary.createdAt}>${new Date(state.summary.createdAt).toLocaleString()}</time>
                                ${` · ${summaryAgentLabel(state.summary.agent)} · ${state.summary.model}${state.summary.effort ? ` · ${EFFORT_LABELS[state.summary.effort] || state.summary.effort}` : ""}`}
                            </span>
                        </div>
                        ${groups.map((proj) => html`
                            <${SummaryProject} key=${proj.project} proj=${proj}
                                openSources=${openSources} busyItems=${busyItems}
                                toggleVoiced=${toggleVoiced}
                                onToggle=${(id) => setOpenSources((prev) => ({ ...prev, [id]: !prev[id] }))}
                                onOpen=${onOpen} />
                        `)}
                    </div>
                `}

                ${state.summary && groups.length === 0 && state.summary.text && html`
                    <${SummaryFallback} text=${state.summary.text} />
                    <p class="hint"><time datetime=${state.summary.createdAt}>${new Date(state.summary.createdAt).toLocaleString()}</time> · ${state.summary.model}</p>
                `}
            </section>
        </div>
    <//>`;
}

function SummaryProject({ proj, openSources, busyItems, toggleVoiced, onToggle, onOpen }) {
    const docs = useDocPaths(proj.projectPath || "");
    return html`<${PathRoot.Provider} value=${proj.projectPath || ""}>
        <${LinkContext.Provider} value=${docs.links}>
            <section class="pjblock tqsumproj" aria-label=${`Project ${proj.project}`}>
                <header class="tqsumprojhead">
                    <h3>${proj.project}</h3>
                    <span class="tqsumprojcount">${proj.voiced}/${proj.total}</span>
                </header>
                ${proj.sections.map((sec) => html`
                    <div class="tqsumst" data-status=${sec.id} key=${sec.id}>
                        <h4 class="tqsumsthead">${sec.label}</h4>
                        <ul class="tqsumlist">
                            ${sec.items.map((item) => {
                                const voiced = Boolean(item.voicedAt);
                                const expanded = Boolean(openSources[item.id]);
                                const hasTasks = Array.isArray(item.tasks) && item.tasks.length > 0;
                                return html`<li class=${`tqsumitem${voiced ? " voiced" : ""}`} key=${item.id}>
                                    <div class="tqsumitemrow">
                                        <button class=${`tqsumcheck${voiced ? " on" : ""}`} type="button"
                                            role="checkbox"
                                            aria-checked=${voiced ? "true" : "false"}
                                            aria-label=${voiced ? `Unmark voiced: ${item.text}` : `Mark voiced: ${item.text}`}
                                            disabled=${Boolean(busyItems[item.id])}
                                            onClick=${() => toggleVoiced(item)}>
                                            ${voiced ? Icon.check() : ""}
                                        </button>
                                        <span class="tqsumtext">${inline(item.text, { links: docs.links })}</span>
                                        ${hasTasks && html`
                                            <button class=${`tqsumsrcbtn${expanded ? " open" : ""}`} type="button"
                                                aria-expanded=${expanded ? "true" : "false"}
                                                aria-label="Source tasks"
                                                title="Show source tasks"
                                                onClick=${() => onToggle(item.id)}>
                                                <span>${item.tasks.length}</span><span class="chev" aria-hidden="true">${Icon.chevron()}</span>
                                            </button>
                                        `}
                                    </div>
                                    ${expanded && hasTasks && html`
                                        <div class="tqsumsrcs">
                                            ${item.tasks.map((t) => html`
                                                <button class="tqsumsrclink" type="button" key=${`${t.projectId}:${t.number}`}
                                                    onClick=${() => onOpen && onOpen({ projectId: t.projectId, project: t.project || proj.project, number: t.number, title: t.title })}>
                                                    <span class="tqid">#${t.number}</span>
                                                    <span class="tqsumsrctitle">${t.title || `Task #${t.number}`}</span>
                                                    ${(t.externalRefs || []).map((ref) => html`<${Issue} key=${ref} value=${ref} />`)}
                                                </button>
                                            `)}
                                        </div>
                                    `}
                                </li>`;
                            })}
                        </ul>
                    </div>
                `)}
            </section>
        <//>
        ${docs.sheet}
    <//>`;
}

function SummaryFallback({ text }) {
    const docs = useDocPaths("");
    return html`<${LinkContext.Provider} value=${docs.links}>
        <div class="msg tqbody">${render(text, { links: docs.links })}</div>
    <//>`;
}

export const ReportSheet = SummarySheet;
