// Generic renderer for plugin "pipeline" views (CI/CD runs and GitLab stages).
// Graph edges are drawn on canvas beneath HTML button nodes so zero raw SVG
// markup appears outside src/ui/icons.js.
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { useWide } from "../../ui/wide.js";
import { ActionConfirmBox, actionGroup, findActionSpec, groupActions } from "./actionform.js";
import { PluginTime } from "./time.js";

function runTone(status) {
    if (status === "ok") return "ok";
    if (status === "bad") return "bad";
    if (status === "running" || status === "queued" || status === "warn") return "warn";
    return "idle";
}

function statusMark(status) {
    if (status === "ok") return "✓";
    if (status === "bad") return "✕";
    if (status === "running") return "●";
    if (status === "queued") return "◷";
    return "○";
}

function statusLabel(status) {
    if (status === "ok") return "Passed";
    if (status === "bad") return "Failed";
    if (status === "running") return "Running";
    if (status === "queued") return "Queued";
    if (status === "skipped") return "Skipped";
    if (status === "cancelled") return "Cancelled";
    if (status === "warn") return "Warning";
    return "Unknown";
}

export function computePipelineLayers(jobs) {
    const list = Array.isArray(jobs) ? jobs : [];
    const byId = new Map(list.map((j) => [j.id, j]));
    const depth = new Map();
    const visiting = new Set();

    const visit = (id) => {
        if (depth.has(id)) return depth.get(id);
        if (visiting.has(id)) return 0;
        const job = byId.get(id);
        if (!job) return 0;
        visiting.add(id);
        let maxDep = -1;
        for (const dep of Array.isArray(job.needs) ? job.needs : []) {
            if (byId.has(dep)) {
                maxDep = Math.max(maxDep, visit(dep));
            }
        }
        visiting.delete(id);
        const level = maxDep + 1;
        depth.set(id, level);
        return level;
    };

    const layers = [];
    for (const job of list) {
        const lvl = visit(job.id);
        while (layers.length <= lvl) layers.push([]);
        layers[lvl].push(job);
    }
    return layers;
}

function edgeTone(src, dst) {
    if (src.status === "bad" || dst.status === "bad") return "bad";
    if (dst.status === "skipped" || dst.status === "cancelled") return "skip";
    if (src.status === "ok") return "ok";
    return "idle";
}

function drawEdges(container, canvas, jobs, mode, stages) {
    if (!container || !canvas) return;
    const width = Math.max(1, Math.round(container.clientWidth));
    const height = Math.max(1, Math.round(container.clientHeight));
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = Math.round(width * dpr);
    canvas.height = Math.round(height * dpr);
    canvas.style.width = `${width}px`;
    canvas.style.height = `${height}px`;

    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, width, height);

    const css = getComputedStyle(container);
    const colOk = css.getPropertyValue("--ok").trim() || "#7fe3d4";
    const colBad = css.getPropertyValue("--limit-crit").trim() || "#ec7462";
    const colSkip = css.getPropertyValue("--ink-faint").trim() || "#8189b3";

    const box = container.getBoundingClientRect();
    const byId = new Map(jobs.map((j) => [j.id, j]));
    const rects = new Map();
    for (const btn of container.querySelectorAll("[data-job]")) {
        const id = btn.getAttribute("data-job");
        const r = btn.getBoundingClientRect();
        rects.set(id, {
            left: r.left - box.left,
            right: r.right - box.left,
            top: r.top - box.top,
            bottom: r.bottom - box.top,
            cx: r.left - box.left + r.width / 2,
            cy: r.top - box.top + r.height / 2,
        });
    }

    const stageIndex = new Map((stages || []).map((s, i) => [s, i]));

    for (const dst of jobs) {
        const dstRect = rects.get(dst.id);
        if (!dstRect) continue;
        for (const depId of Array.isArray(dst.needs) ? dst.needs : []) {
            const src = byId.get(depId);
            const srcRect = rects.get(depId);
            if (!src || !srcRect) continue;

            const tone = edgeTone(src, dst);
            const isSkipStage = mode === "stages"
                && stageIndex.has(src.stage)
                && stageIndex.has(dst.stage)
                && stageIndex.get(dst.stage) - stageIndex.get(src.stage) > 1;

            ctx.save();
            ctx.beginPath();
            ctx.lineWidth = 1.5;
            if (tone === "bad") {
                ctx.strokeStyle = colBad;
            } else if (tone === "skip") {
                ctx.strokeStyle = colSkip;
                ctx.globalAlpha = 0.5;
                ctx.setLineDash([4, 3]);
            } else if (tone === "ok") {
                ctx.strokeStyle = colOk;
                ctx.globalAlpha = 0.65;
            } else {
                ctx.strokeStyle = colSkip;
                ctx.globalAlpha = 0.6;
            }

            if (isSkipStage) {
                ctx.setLineDash([4, 3]);
                const x1 = srcRect.right;
                const y1 = srcRect.bottom - 8;
                const x2 = dstRect.left;
                const y2 = dstRect.bottom - 8;
                const dip = Math.max(y1, y2) + 26;
                ctx.moveTo(x1, y1);
                ctx.bezierCurveTo((x1 + x2) / 2, dip, (x1 + x2) / 2, dip, x2, y2);
                ctx.stroke();
                ctx.fillStyle = ctx.strokeStyle;
                ctx.beginPath();
                ctx.arc(x1, y1, 2.2, 0, Math.PI * 2);
                ctx.arc(x2, y2, 2.2, 0, Math.PI * 2);
                ctx.fill();
            } else if (mode === "vertical") {
                const x1 = srcRect.cx;
                const y1 = srcRect.bottom;
                const x2 = dstRect.cx;
                const y2 = dstRect.top;
                const cy = (y1 + y2) / 2;
                ctx.moveTo(x1, y1);
                ctx.bezierCurveTo(x1, cy, x2, cy, x2, y2);
                ctx.stroke();
            } else {
                const x1 = srcRect.right;
                const y1 = srcRect.cy;
                const x2 = dstRect.left;
                const y2 = dstRect.cy;
                const cx = (x1 + x2) / 2;
                ctx.moveTo(x1, y1);
                ctx.bezierCurveTo(cx, y1, cx, y2, x2, y2);
                ctx.stroke();
            }
            ctx.restore();
        }
    }
}

function JobNode({ job, selected, onSelect }) {
    const tone = runTone(job.status);
    return html`
        <button
            type="button"
            class=${`plg2-dag-node${selected ? " sel" : ""}`}
            data-job=${job.id}
            data-tone=${tone}
            aria-pressed=${selected ? "true" : "false"}
            onClick=${() => onSelect(job.id)}
        >
            <span class="plg2-dag-name">${job.name}</span>
            <span class="plg2-dag-sub">${statusMark(job.status)} ${job.duration || statusLabel(job.status)}</span>
        </button>
    `;
}

function PipelineGraph({ jobs, stages, selectedId, wide, onSelect }) {
    const wrapRef = useRef(null);
    const canvasRef = useRef(null);
    const hasStages = Array.isArray(stages) && stages.length > 0;
    const mode = hasStages ? "stages" : (wide ? "horizontal" : "vertical");

    const layers = useMemo(() => (hasStages ? [] : computePipelineLayers(jobs)), [hasStages, jobs]);

    const stageGroups = useMemo(() => {
        if (!hasStages) return [];
        const groups = stages.map((st) => ({
            name: st,
            jobs: jobs.filter((j) => j.stage === st),
        }));
        const extras = jobs.filter((j) => !stages.includes(j.stage));
        if (extras.length > 0) groups.push({ name: "other", jobs: extras });
        return groups;
    }, [hasStages, stages, jobs]);

    useLayoutEffect(() => {
        const el = wrapRef.current;
        const cv = canvasRef.current;
        const paint = () => drawEdges(el, cv, jobs, mode, stages);
        paint();
        if (!el || typeof ResizeObserver === "undefined") return undefined;
        const ro = new ResizeObserver(paint);
        ro.observe(el);
        return () => ro.disconnect();
    }, [jobs, mode, stages, selectedId]);

    return html`
        <div class="plg2-dag-box" data-graph-mode=${mode}>
            <div class=${`plg2-dag-wrap ${mode}`} ref=${wrapRef}>
                <canvas class="plg2-dag-canvas" ref=${canvasRef} aria-hidden="true"></canvas>
                ${hasStages
                    ? html`
                        <div class="plg2-dag-stages">
                            ${stageGroups.map((st) => {
                                const okCount = st.jobs.filter((j) => j.status === "ok").length;
                                const stTone = st.jobs.some((j) => j.status === "bad")
                                    ? "bad"
                                    : st.jobs.every((j) => j.status === "ok")
                                        ? "ok"
                                        : "warn";
                                return html`
                                    <div key=${st.name} class="plg2-stage-col" data-stage=${st.name}>
                                        <div class="plg2-stage-head">
                                            <span>${st.name}</span>
                                            <b class=${stTone === "bad" ? "plg-bad" : stTone === "ok" ? "plg-ok" : "plg-warn"}>
                                                ${okCount}/${st.jobs.length}
                                            </b>
                                        </div>
                                        <div class="plg2-stage-jobs">
                                            ${st.jobs.map((job) => html`
                                                <${JobNode} key=${job.id} job=${job} selected=${job.id === selectedId} onSelect=${onSelect} />
                                            `)}
                                        </div>
                                    </div>
                                `;
                            })}
                        </div>
                    `
                    : html`
                        <div class=${`plg2-dag-layers ${mode}`}>
                            ${layers.map((layer, idx) => html`
                                <div key=${idx} class="plg2-dag-layer">
                                    ${layer.map((job) => html`
                                        <${JobNode} key=${job.id} job=${job} selected=${job.id === selectedId} onSelect=${onSelect} />
                                    `)}
                                </div>
                            `)}
                        </div>
                    `}
            </div>
            ${hasStages && html`
                <div class="plg2-dag-legend">Columns = stages · Solid / dashed curves = needs</div>
            `}
        </div>
    `;
}

function JobDetailCard({ job, instance, manifestActions, actionSchemas, runAction, onRefresh }) {
    const [activeAction, setActiveAction] = useState(null);
    useEffect(() => { setActiveAction(null); }, [job && job.id]);
    if (!job) return null;
    const tone = runTone(job.status);
    const steps = Array.isArray(job.steps) ? job.steps : [];
    const needs = Array.isArray(job.needs) ? job.needs : [];
    const actions = Array.isArray(job.actions) ? job.actions : [];

    return html`
        <div class="plg2-job-card" data-selected-job=${job.id} data-tone=${job.status}>
            <div class="plg2-job-head">
                <span class="plg2-job-name">
                    <span class=${tone === "bad" ? "plg-bad" : tone === "ok" ? "plg-ok" : tone === "warn" ? "plg-warn" : "plg-dim"}>
                        ${statusMark(job.status)}
                    </span>
                    <span>${job.name}</span>
                </span>
                <span class="plg-status-pill" data-tone=${tone}>${job.duration || statusLabel(job.status)}</span>
            </div>
            ${(job.stage || needs.length > 0) && html`
                <div class="plg2-needs-row">
                    ${job.stage && html`<span class="plg2-needs-chip">stage: ${job.stage}</span>`}
                    ${needs.length > 0 && html`
                        <span>needs:</span>
                        ${needs.map((d) => html`<span key=${d} class="plg2-needs-chip">${d}</span>`)}
                    `}
                </div>
            `}
            ${job.note && html`<div class="plg-dim plg2-job-note">${job.note}</div>`}
            ${steps.length > 0 && html`
                <div class="plg2-steps" data-job-steps="true">
                    ${steps.map((s, idx) => {
                        const sTone = runTone(s.status);
                        return html`
                            <div key=${`${s.name}:${idx}`} class=${`plg2-step${sTone === "bad" ? " bad" : ""}`}>
                                <span>
                                    ${statusMark(s.status)} ${s.name}
                                    ${s.logUrl && html` <a href=${s.logUrl} target="_blank" rel="noopener noreferrer">↗</a>`}
                                </span>
                                <span>${s.duration || ""}</span>
                            </div>
                        `;
                    })}
                </div>
            `}
            ${job.errorLog && html`<pre class="plg-check-err">${job.errorLog}</pre>`}
            ${(actions.length > 0 || job.logUrl) && html`
                <div class="plg2-btnrow">
                    ${actions.map((act, idx) => html`
                        <button
                            key=${`${act.tool}:${idx}`}
                            type="button"
                            class=${`plg-btn-sm${act.primary ? " primary" : " ghost"}`}
                            data-job-action=${act.tool}
                            onClick=${() => setActiveAction((cur) => (cur && cur.tool === act.tool ? null : act))}
                        >${act.title || act.tool}</button>
                    `)}
                    ${job.logUrl && html`
                        <a
                            class="plg-btn-sm ghost"
                            data-job-log="true"
                            href=${job.logUrl}
                            target="_blank"
                            rel="noopener noreferrer"
                        >Full log ↗</a>
                    `}
                </div>
            `}
            ${activeAction && html`
                <${ActionConfirmBox}
                    key=${`${job.id}:${activeAction.tool}`}
                    instance=${instance}
                    actionRef=${activeAction}
                    actionSpec=${findActionSpec(manifestActions, activeAction.tool)}
                    toolSchema=${actionSchemas && actionSchemas[activeAction.tool]}
                    runAction=${runAction}
                    onClose=${() => setActiveAction(null)}
                    onDone=${() => { if (onRefresh) onRefresh(); }}
                />
            `}
        </div>
    `;
}

export function PluginPipelineView({
    data,
    headTitle = "",
    externalUrl = "",
    instance,
    manifestActions,
    actionSchemas,
    runAction,
    onNavigate,
    onRefresh,
}) {
    const wide = useWide();
    const jobs = Array.isArray(data && data.jobs) ? data.jobs : [];
    const stages = Array.isArray(data && data.stages) ? data.stages : [];
    const links = Array.isArray(data && data.links) ? data.links : [];
    const visibleLinks = links.filter((l) => l && (l.view || (!externalUrl && l.url)));
    const grouped = useMemo(() => groupActions(data && data.actions), [data && data.actions]);
    const topActions = grouped.ci.length > 0 ? grouped.ci : grouped.lifecycle;

    const initialJobId = useMemo(() => {
        const failed = jobs.find((j) => j.status === "bad");
        if (failed) return failed.id;
        const running = jobs.find((j) => j.status === "running");
        if (running) return running.id;
        return jobs[0] ? jobs[0].id : "";
    }, [data && data.id, jobs.length]);

    const [selectedId, setSelectedId] = useState(initialJobId);
    const [mode, setMode] = useState("graph");
    const [topAction, setTopAction] = useState(null);

    useEffect(() => {
        setSelectedId((cur) => (cur && jobs.some((j) => j.id === cur) ? cur : initialJobId));
    }, [initialJobId, jobs]);

    const selectedJob = jobs.find((j) => j.id === selectedId) || jobs[0] || null;
    const tone = runTone(data && data.status);
    const hasStages = stages.length > 0;
    const rawTitle = data && typeof data.title === "string" ? data.title.trim() : "";
    const showBodyTitle = Boolean(rawTitle && rawTitle.toLowerCase() !== String(headTitle || "").trim().toLowerCase());
    const showStartedAt = Boolean(
        data
        && data.startedAt
        && !String(data.subtitle || "").includes(String(data.startedAt)),
    );

    return html`
        <div class="plg2-page" data-view-kind="pipeline">
            <div class="plg2-pr-head">
                ${(data.subtitle || showStartedAt) && html`
                    <div class="plg2-mono-sub">
                        ${data.subtitle && html`<span>${data.subtitle}</span>`}
                        ${showStartedAt && html`<span>·</span><${PluginTime} value=${data.startedAt} />`}
                    </div>
                `}
                ${showBodyTitle && html`<h1 class="plg2-pr-h1">${rawTitle}</h1>`}
                <div class="plg2-pill-row plg2-between">
                    <div class="plg2-pill-row">
                        <span class="plg-status-pill" data-tone=${tone}>
                            ${statusLabel(data.status)}${data.duration ? ` · ${data.duration}` : ""}
                        </span>
                        ${visibleLinks.map((link, idx) => link.view ? html`
                            <button
                                key=${idx}
                                type="button"
                                class="plg-btn-sm"
                                data-link-view=${link.view}
                                onClick=${() => onNavigate && onNavigate(link.view, link.args || {}, link.title)}
                            >${link.title} ›</button>
                        ` : html`
                            <a key=${idx} class="plg-btn-sm ghost" href=${link.url} target="_blank" rel="noopener noreferrer">${link.title} ↗</a>
                        `)}
                        ${topActions.map((act, idx) => html`
                            <button
                                key=${`${act.tool}:${idx}`}
                                type="button"
                                class=${`plg-btn-sm${act.primary || idx === 0 ? " primary" : " ghost"}`}
                                data-pipeline-action=${act.tool}
                                data-action-group=${actionGroup(act)}
                                onClick=${() => setTopAction((cur) => (cur && cur.tool === act.tool ? null : act))}
                            >${act.title || act.tool}</button>
                        `)}
                    </div>
                    ${wide && html`
                        <div class="pzseg compact" role="tablist" aria-label="Pipeline view mode">
                            <button
                                type="button"
                                role="tab"
                                class=${`pzsegbtn${mode === "graph" ? " on" : ""}`}
                                data-mode="graph"
                                aria-selected=${mode === "graph" ? "true" : "false"}
                                onClick=${() => setMode("graph")}
                            >Graph + List</button>
                            <button
                                type="button"
                                role="tab"
                                class=${`pzsegbtn${mode === "list" ? " on" : ""}`}
                                data-mode="list"
                                aria-selected=${mode === "list" ? "true" : "false"}
                                onClick=${() => setMode("list")}
                            >List only</button>
                        </div>
                    `}
                </div>
            </div>

            ${topAction && html`
                <${ActionConfirmBox}
                    key=${`top:${topAction.tool}`}
                    instance=${instance}
                    actionRef=${topAction}
                    actionSpec=${findActionSpec(manifestActions, topAction.tool)}
                    toolSchema=${actionSchemas && actionSchemas[topAction.tool]}
                    runAction=${runAction}
                    onClose=${() => setTopAction(null)}
                    onDone=${() => { if (onRefresh) onRefresh(); }}
                />
            `}

            ${!wide && html`
                <div class="pzseg full" role="tablist" aria-label="Pipeline view mode">
                    <button
                        type="button"
                        role="tab"
                        class=${`pzsegbtn${mode === "list" ? " on" : ""}`}
                        data-mode="list"
                        aria-selected=${mode === "list" ? "true" : "false"}
                        onClick=${() => setMode("list")}
                    >List (${jobs.length})</button>
                    <button
                        type="button"
                        role="tab"
                        class=${`pzsegbtn${mode === "graph" ? " on" : ""}`}
                        data-mode="graph"
                        aria-selected=${mode === "graph" ? "true" : "false"}
                        onClick=${() => setMode("graph")}
                    >${hasStages ? "Stages + needs" : "Graph (needs)"}</button>
                </div>
            `}

            ${mode === "graph" && html`
                <${PipelineGraph}
                    jobs=${jobs}
                    stages=${stages}
                    selectedId=${selectedJob ? selectedJob.id : ""}
                    wide=${wide}
                    onSelect=${setSelectedId}
                />
            `}

            ${wide ? html`
                <div class="plg2-run-desk-split">
                    <div class="plg2-run-jobs-col" data-pipeline-list="true">
                        ${jobs.map((j) => {
                            const jTone = runTone(j.status);
                            return html`
                                <button
                                    key=${j.id}
                                    type="button"
                                    class=${`plg2-item plg2-job-row${selectedJob && j.id === selectedJob.id ? " selected" : ""}`}
                                    data-job-row=${j.id}
                                    data-tone=${jTone}
                                    onClick=${() => setSelectedId(j.id)}
                                >
                                    <div class="plg2-item-main">
                                        <div class="plg2-job-head">
                                            <span class="plg2-job-name">
                                                <span class=${jTone === "bad" ? "plg-bad" : jTone === "ok" ? "plg-ok" : jTone === "warn" ? "plg-warn" : "plg-dim"}>
                                                    ${statusMark(j.status)}
                                                </span>
                                                <span>${j.name}</span>
                                            </span>
                                            <span class="plg-dim pzmono">${j.duration || statusLabel(j.status)}</span>
                                        </div>
                                        ${Array.isArray(j.needs) && j.needs.length > 0 && html`
                                            <div class="plg2-needs-row">needs: ${j.needs.join(", ")}</div>
                                        `}
                                    </div>
                                </button>
                            `;
                        })}
                    </div>
                    <div class="plg2-run-detail-col">
                        <${JobDetailCard}
                            job=${selectedJob}
                            instance=${instance}
                            manifestActions=${manifestActions}
                            actionSchemas=${actionSchemas}
                            runAction=${runAction}
                            onRefresh=${onRefresh}
                        />
                    </div>
                </div>
            ` : html`
                ${mode === "list" && html`
                    <div class="plg2-list" data-pipeline-list="true">
                        ${jobs.map((j) => {
                            const jTone = runTone(j.status);
                            return html`
                                <div key=${j.id} class="plg2-job-list-item">
                                    <button
                                        type="button"
                                        class=${`plg2-item plg2-job-row${selectedJob && j.id === selectedJob.id ? " selected" : ""}`}
                                        data-job-row=${j.id}
                                        data-tone=${jTone}
                                        onClick=${() => setSelectedId(j.id)}
                                    >
                                        <div class="plg2-item-main">
                                            <div class="plg2-job-head">
                                                <span class="plg2-job-name">
                                                    <span class=${jTone === "bad" ? "plg-bad" : jTone === "ok" ? "plg-ok" : jTone === "warn" ? "plg-warn" : "plg-dim"}>
                                                        ${statusMark(j.status)}
                                                    </span>
                                                    <span>${j.name}</span>
                                                </span>
                                                <span class="plg-dim pzmono">${j.duration || statusLabel(j.status)}</span>
                                            </div>
                                            ${Array.isArray(j.needs) && j.needs.length > 0 && html`
                                                <div class="plg2-needs-row">needs: ${j.needs.join(", ")}</div>
                                            `}
                                        </div>
                                    </button>
                                </div>
                            `;
                        })}
                    </div>
                `}
                ${selectedJob && html`
                    <div class="plg2-sec-h">
                        <span class="plg2-sec-title">
                            Selected job${selectedJob.stage ? ` · stage: ${selectedJob.stage}` : ` · ${selectedJob.name}`}
                        </span>
                        <span class="plg-dim plg2-sec-hint">Tap node to inspect</span>
                    </div>
                    <${JobDetailCard}
                        job=${selectedJob}
                        instance=${instance}
                        manifestActions=${manifestActions}
                        actionSchemas=${actionSchemas}
                        runAction=${runAction}
                        onRefresh=${onRefresh}
                    />
                `}
            `}
        </div>
    `;
}
