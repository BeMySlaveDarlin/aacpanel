// Install from host path, review manifest permissions, inspect update diffs,
// approve or reject pending versions, and attach approved plugins to a contour.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import {
    approvePluginVersion,
    createPluginInstance,
    installPlugin,
    listPlugins,
    loadPluginVersion,
    rejectPluginVersion,
    useContourInstances,
} from "../../data/plugins.js";
import { BackHead, useBackClose } from "../../ui/back.js";

function DiffBucketSection({ title, bucket, kind }) {
    if (!bucket) return null;
    const added = Array.isArray(bucket.added) ? bucket.added : [];
    const removed = Array.isArray(bucket.removed) ? bucket.removed : [];
    const changed = Array.isArray(bucket.changed) ? bucket.changed : [];
    if (added.length === 0 && removed.length === 0 && changed.length === 0) return null;
    return html`
        <div class="plg2-diff-group" data-diff-section=${kind}>
            ${added.map((it) => html`
                <div key=${`add:${it.key}`} class="plg-diff-row plg-diff-add">
                    <span class="plg-diff-badge plg-bad">+ ${title}: ${it.key}</span>
                    <span class="plg-dim">${it.summary}</span>
                </div>
            `)}
            ${removed.map((it) => html`
                <div key=${`rem:${it.key}`} class="plg-diff-row">
                    <span class="plg-diff-badge plg-warn">− ${title}: ${it.key}</span>
                    <span class="plg-dim">${it.summary}</span>
                </div>
            `)}
            ${changed.map((it) => html`
                <div key=${`chg:${it.key}`} class="plg-diff-row">
                    <span class="plg-diff-badge plg-warn">~ ${title}: ${it.key}</span>
                    <span class="plg-dim">${it.summary}</span>
                </div>
            `)}
        </div>
    `;
}

function ReviewView({ data, contour, name, busy, error, decision, onApprove, onReject, onAttach }) {
    const version = data.version;
    const review = data.review || {};
    const diff = review.diff || null;
    const isUpdate = Boolean(review.isUpdate && diff);
    const manifest = (version && version.manifest) || {};
    const shortHash = version && version.hash ? String(version.hash).slice(0, 12) : "";

    const views = Array.isArray(review.views) ? review.views : [];
    const pages = Array.isArray(review.pages) ? review.pages : [];
    const actions = Array.isArray(review.actions) ? review.actions : [];
    const events = Array.isArray(review.events) ? review.events : [];
    const network = Array.isArray(review.network) ? review.network : [];
    const networkFromSettings = Array.isArray(review.networkFromSettings) ? review.networkFromSettings : [];
    const secrets = Array.isArray(review.secrets) ? review.secrets : [];
    const agentTools = Array.isArray(review.agentTools) ? review.agentTools : [];

    return html`
        <div class="plg-install-review" data-plugin-review=${isUpdate ? "update" : "install"} data-version-id=${version.id}>
            <div class=${`plg-approval-banner${isUpdate ? " diff" : ""}`}>
                <h3>
                    ${isUpdate
                        ? `Manifest changed · ${manifest.id || version.pluginId} v${diff.versionFrom} → v${diff.versionTo}`
                        : `Approve plugin? ${manifest.name || version.pluginId} v${version.version}`}
                </h3>
                ${isUpdate && html`
                    <div><span class="plg-live-pill">v${diff.versionFrom} still running</span></div>
                `}
                <div class="plg-source-path">${version.sourcePath}</div>
                <div class="plg-dim plg-field-desc">
                    apiVersion ${version.apiVersion}${shortHash ? ` · digest ${shortHash}` : ""}${name ? ` · ${name} contour` : ""}
                </div>
                ${!version.apiSupported && html`
                    <div class="plg-bad plg-field-desc">This plugin requires an unsupported apiVersion and cannot be approved.</div>
                `}
            </div>

            ${error && html`<div class="plg2-err-line" role="alert">${error}</div>`}

            ${decision && html`
                <div class="plg2-filter-bar" role="status">
                    <span class=${decision.kind === "approved" ? "plg-ok" : "plg-warn"}>
                        ${decision.message}
                    </span>
                    ${decision.kind === "approved" && !isUpdate && contour > 0 && onAttach && html`
                        <button type="button" class="plg-btn-sm primary" disabled=${busy} onClick=${() => onAttach(version.pluginId, manifest.name || version.pluginId)}>
                            ${busy ? "Adding…" : `Add to ${name || "contour"}`}
                        </button>
                    `}
                </div>
            `}

            ${isUpdate && html`
                <div class="plg2-rowcard">
                    <div class="plg2-sec-title">Changes in new manifest</div>
                    ${(diff.network && (diff.network.added.length > 0 || diff.network.removed.length > 0)) && html`
                        <div class="plg-diff-row plg-diff-add" data-diff-section="network">
                            <span class="plg-diff-badge plg-bad">Network hosts (review only)</span>
                            <div class="plg-host-list">
                                ${diff.network.added.map((h) => html`<span key=${h} class="plg-host-chip added">+ ${h}</span>`)}
                                ${diff.network.removed.map((h) => html`<span key=${h} class="plg-host-chip">− ${h}</span>`)}
                            </div>
                        </div>
                    `}
                    <${DiffBucketSection} title="Action" bucket=${diff.actions} kind="actions" />
                    <${DiffBucketSection} title="View" bucket=${diff.views} kind="views" />
                    <${DiffBucketSection} title="Page" bucket=${diff.pages} kind="pages" />
                    <${DiffBucketSection} title="Event" bucket=${diff.events} kind="events" />
                    <${DiffBucketSection} title="Secret" bucket=${diff.secrets} kind="secrets" />
                    <${DiffBucketSection} title="Agent tool" bucket=${diff.agentTools} kind="agentTools" />
                    ${diff.settingsChanged && html`
                        <div class="plg-diff-row"><span class="plg-diff-badge plg-warn">~ Settings schema changed</span></div>
                    `}
                    ${diff.serverCommandChanged && html`
                        <div class="plg-diff-row plg-diff-add"><span class="plg-diff-badge plg-bad">~ Server command changed</span></div>
                    `}
                    ${diff.apiVersionFrom !== diff.apiVersionTo && html`
                        <div class="plg-diff-row"><span class="plg-diff-badge plg-warn">~ apiVersion ${diff.apiVersionFrom} → ${diff.apiVersionTo}</span></div>
                    `}
                    ${diff.codeChangedOnly && html`
                        <div class="plg-diff-row"><span class="plg-diff-badge">~ Code updated (manifest unchanged)</span></div>
                    `}
                </div>
            `}

            <div class="plg2-rowcard">
                <div class="plg2-sec-title">Views & sandboxed pages</div>
                ${views.length === 0 && pages.length === 0 && html`<div class="plg-dim plg-field-desc">None declared.</div>`}
                ${views.map((v) => html`
                    <div key=${v.id} class="plg-perm-row">
                        <span class="plg-perm-k">${v.title || v.id}</span>
                        <span class="plg-perm-v">${v.kind} (${v.tool})</span>
                    </div>
                `)}
                ${pages.map((p) => html`
                    <div key=${p.id} class="plg-perm-row">
                        <span class="plg-perm-k">${p.title || p.id}</span>
                        <span class="plg-perm-v">sandboxed · ${p.resource}</span>
                    </div>
                `)}
            </div>

            <div class="plg2-rowcard">
                <div class="plg2-sec-title">Actions & push events</div>
                ${actions.length === 0 && events.length === 0 && html`<div class="plg-dim plg-field-desc">None declared.</div>`}
                ${actions.map((a) => html`
                    <div key=${a.tool} class="plg-perm-row">
                        <span class="plg-perm-k">${a.tool}</span>
                        <span class="plg-perm-v">
                            ${a.danger ? "danger · type name · default off" : (a.changes ? "changes · confirm · default ask" : "read-only")}
                        </span>
                    </div>
                `)}
                ${events.map((e) => html`
                    <div key=${e.id} class="plg-perm-row">
                        <span class="plg-perm-k">${e.id}</span>
                        <span class="plg-perm-v">${e.title} · default push ${e.push ? "on" : "off"}</span>
                    </div>
                `)}
            </div>

            <div class="plg2-rowcard" data-review-network="true">
                <div class="plg2-sec-title">Declared network hosts (review only)</div>
                ${network.length === 0 && networkFromSettings.length === 0
                    ? html`<div class="plg-dim plg-field-desc">No external hosts declared.</div>`
                    : html`
                        ${network.length > 0 && html`
                            <div class="plg-host-list">
                                ${network.map((h) => html`<span key=${h} class="plg-host-chip">${h}</span>`)}
                            </div>
                        `}
                        ${networkFromSettings.map((entry, idx) => {
                            const field = (entry && entry.field) || "";
                            const title = (entry && entry.title) || field || "host";
                            return html`
                                <div key=${field || idx} class="plg-perm-row" data-review-network-setting=${field}>
                                    <span class="plg-perm-v">${`host from the "${title}" setting (set per contour)`}</span>
                                </div>
                            `;
                        })}
                        <div class="plg-dim plg-field-desc">Shown for review from manifest; outbound network locking is not enforced yet.</div>
                    `}
            </div>

            <div class="plg2-rowcard">
                <div class="plg2-sec-title">Secrets & agent tools</div>
                ${secrets.length === 0 && agentTools.length === 0 && html`<div class="plg-dim plg-field-desc">None declared.</div>`}
                ${secrets.map((s) => html`
                    <div key=${s.id} class="plg-perm-row">
                        <span class="plg-perm-k">Secret: ${s.id}</span>
                        <span class="plg-perm-v">${s.required ? "required" : "optional"} · host secret store</span>
                    </div>
                `)}
                ${agentTools.map((t) => html`
                    <div key=${t.tool} class="plg-perm-row">
                        <span class="plg-perm-k">${t.tool}</span>
                        <span class="plg-perm-v">${t.kind} · default: ${t.defaultPolicy}</span>
                    </div>
                `)}
            </div>

            ${!decision && html`
                <div class="plg-install-actions">
                    <button
                        type="button"
                        class="plg-btn-sm ghost"
                        data-review-reject="true"
                        disabled=${busy}
                        onClick=${onReject}
                    >${isUpdate ? `Keep v${diff.versionFrom}` : "Decline"}</button>
                    <button
                        type="button"
                        class="plg-btn-sm primary"
                        data-review-approve="true"
                        disabled=${busy || !version.apiSupported}
                        onClick=${onApprove}
                    >${isUpdate ? `Approve v${diff.versionTo}` : "Approve & install"}</button>
                </div>
            `}
        </div>
    `;
}

export function PluginInstall({
    contour = 0,
    name = "",
    versionId = 0,
    rawVersion = "",
    pluginId = "",
    fromLink = false,
    onNoPending = null,
    onOpenSettings = null,
    onAttached = null,
    onBack,
    onDone,
}) {
    const close = useBackClose(true, onBack);
    const noPendingRef = useRef(onNoPending);
    noPendingRef.current = onNoPending;
    const contourInstances = useContourInstances(contour);
    const installedByPlugin = useMemo(() => {
        const map = new Map();
        for (const inst of contourInstances) {
            if (inst && inst.pluginId && !map.has(inst.pluginId)) {
                map.set(inst.pluginId, inst);
            }
        }
        return map;
    }, [contourInstances]);
    const [path, setPath] = useState("");
    const [plugins, setPlugins] = useState([]);
    const [reviewData, setReviewData] = useState(null);
    const [loading, setLoading] = useState(Boolean(versionId || pluginId || (fromLink && rawVersion)));
    const [busy, setBusy] = useState(false);
    const busyRef = useRef(false);
    const [error, setError] = useState("");
    const [pathBusy, setPathBusy] = useState(false);
    const pathBusyRef = useRef(false);
    const [pathError, setPathError] = useState("");
    const [rowBusy, setRowBusy] = useState({});
    const rowBusyRef = useRef(new Set());
    const [rowErrors, setRowErrors] = useState({});
    const [decision, setDecision] = useState(null);

    useEffect(() => {
        let alive = true;
        if (fromLink) {
            setError("");
            setDecision(null);
            setReviewData(null);
            if (rawVersion && !versionId) {
                setLoading(false);
                setError(`Invalid plugin version "${rawVersion}".`);
                return () => { alive = false; };
            }
            if (versionId > 0) {
                setLoading(true);
                loadPluginVersion(versionId).then((res) => {
                    if (!alive) return;
                    setLoading(false);
                    if (!res.ok) {
                        setError(res.error || `Plugin version ${versionId} was not found.`);
                    } else if (pluginId && res.version && res.version.pluginId && res.version.pluginId !== pluginId) {
                        setError(`Version ${versionId} does not belong to plugin "${pluginId}".`);
                    } else {
                        setReviewData({ version: res.version, review: res.review });
                    }
                });
                return () => { alive = false; };
            }
            setLoading(true);
            listPlugins().then((res) => {
                if (!alive) return;
                if (!res.ok) {
                    setLoading(false);
                    setError(res.error || "Could not load plugins list.");
                    return;
                }
                const pl = res.plugins.find((p) => p && p.id === pluginId);
                if (!pl) {
                    setLoading(false);
                    setError(`Plugin "${pluginId}" was not found.`);
                    return;
                }
                if (!pl.pendingVersion || !pl.pendingVersion.id) {
                    if (noPendingRef.current) {
                        noPendingRef.current();
                    } else {
                        setLoading(false);
                        setError(`Plugin "${pluginId}" has no pending version to review.`);
                    }
                    return;
                }
                loadPluginVersion(pl.pendingVersion.id).then((verRes) => {
                    if (!alive) return;
                    setLoading(false);
                    if (!verRes.ok) {
                        setError(verRes.error || `Could not load pending version of "${pluginId}".`);
                    } else {
                        setReviewData({ version: verRes.version, review: verRes.review });
                    }
                });
            });
            return () => { alive = false; };
        }
        if (versionId) {
            setLoading(true);
            loadPluginVersion(versionId).then((res) => {
                if (!alive) return;
                setLoading(false);
                if (!res.ok) setError(res.error || "Could not load plugin version.");
                else setReviewData({ version: res.version, review: res.review });
            });
            return () => { alive = false; };
        }
        if (pluginId) {
            setLoading(true);
            installPlugin({ pluginId }).then((res) => {
                if (!alive) return;
                setLoading(false);
                if (!res.ok) setError(res.error || "Could not inspect plugin update.");
                else setReviewData({ version: res.version, review: res.review });
            });
            return () => { alive = false; };
        }
        listPlugins().then((res) => {
            if (!alive) return;
            if (res.ok) setPlugins(res.plugins);
        });
        return () => { alive = false; };
    }, [versionId, pluginId, fromLink, rawVersion]);

    const setRowState = (id, state) => {
        setRowBusy((prev) => {
            if (!state) {
                if (!Object.hasOwn(prev, id)) return prev;
                const next = { ...prev };
                delete next[id];
                return next;
            }
            return { ...prev, [id]: state };
        });
    };

    const setRowErr = (id, msg) => {
        setRowErrors((prev) => {
            if (!msg) {
                if (!Object.hasOwn(prev, id)) return prev;
                const next = { ...prev };
                delete next[id];
                return next;
            }
            return { ...prev, [id]: msg };
        });
    };

    const inspectPath = async (e) => {
        if (e && typeof e.preventDefault === "function") e.preventDefault();
        const trimmed = path.trim();
        if (!trimmed || pathBusyRef.current) return;
        pathBusyRef.current = true;
        setPathBusy(true);
        setPathError("");
        setDecision(null);
        try {
            const res = await installPlugin({ path: trimmed });
            if (!res.ok) {
                setPathError(res.error || "Could not inspect plugin path.");
                return;
            }
            setReviewData({ version: res.version, review: res.review });
        } finally {
            pathBusyRef.current = false;
            setPathBusy(false);
        }
    };

    const inspectUpdate = async (targetPluginId) => {
        if (!targetPluginId || rowBusyRef.current.has(targetPluginId)) return;
        rowBusyRef.current.add(targetPluginId);
        setRowState(targetPluginId, "updating");
        setRowErr(targetPluginId, "");
        setDecision(null);
        try {
            const res = await installPlugin({ pluginId: targetPluginId });
            if (!res.ok) {
                setRowErr(targetPluginId, res.error || "Could not inspect plugin update.");
                return;
            }
            setReviewData({ version: res.version, review: res.review });
        } finally {
            rowBusyRef.current.delete(targetPluginId);
            setRowState(targetPluginId, "");
        }
    };

    const openVersion = async (vid, targetPluginId = "") => {
        if (!vid) return;
        if (targetPluginId) {
            if (rowBusyRef.current.has(targetPluginId)) return;
            rowBusyRef.current.add(targetPluginId);
            setRowState(targetPluginId, "reviewing");
            setRowErr(targetPluginId, "");
            setDecision(null);
            try {
                const res = await loadPluginVersion(vid);
                if (!res.ok) {
                    setRowErr(targetPluginId, res.error || "Could not load version review.");
                    return;
                }
                setReviewData({ version: res.version, review: res.review });
            } finally {
                rowBusyRef.current.delete(targetPluginId);
                setRowState(targetPluginId, "");
            }
            return;
        }
        if (busyRef.current) return;
        busyRef.current = true;
        setBusy(true);
        setError("");
        setDecision(null);
        try {
            const res = await loadPluginVersion(vid);
            if (!res.ok) {
                setError(res.error || "Could not load version review.");
                return;
            }
            setReviewData({ version: res.version, review: res.review });
        } finally {
            busyRef.current = false;
            setBusy(false);
        }
    };

    const approve = async () => {
        if (!reviewData || !reviewData.version || busyRef.current) return;
        busyRef.current = true;
        setBusy(true);
        setError("");
        try {
            const res = await approvePluginVersion(reviewData.version.id);
            if (!res.ok) {
                setError(res.error || "Approval failed.");
                return;
            }
            setDecision({ kind: "approved", message: `Approved v${reviewData.version.version}.` });
            if (onDone && reviewData.review && reviewData.review.isUpdate) onDone();
        } finally {
            busyRef.current = false;
            setBusy(false);
        }
    };

    const reject = async () => {
        if (!reviewData || !reviewData.version || busyRef.current) return;
        busyRef.current = true;
        setBusy(true);
        setError("");
        try {
            const res = await rejectPluginVersion(reviewData.version.id);
            if (!res.ok) {
                setError(res.error || "Rejection failed.");
                return;
            }
            setDecision({ kind: "rejected", message: `Rejected v${reviewData.version.version}.` });
        } finally {
            busyRef.current = false;
            setBusy(false);
        }
    };

    const attach = async (targetPluginId, targetName = "", { fromRow = false } = {}) => {
        if (!targetPluginId || !contour) return;
        if (fromRow) {
            if (rowBusyRef.current.has(targetPluginId)) return;
            rowBusyRef.current.add(targetPluginId);
            setRowState(targetPluginId, "adding");
            setRowErr(targetPluginId, "");
        } else {
            if (busyRef.current) return;
            busyRef.current = true;
            setBusy(true);
            setError("");
        }
        try {
            const res = await createPluginInstance({ pluginId: targetPluginId, profileId: contour, settings: {} });
            if (!res.ok) {
                const msg = res.error || "Could not attach plugin to contour.";
                if (fromRow) setRowErr(targetPluginId, msg);
                else setError(msg);
                return;
            }
            const resolvedName = targetName
                || (res.instance && (res.instance.pluginName || res.instance.pluginId))
                || targetPluginId;
            if (onAttached && res.instance) onAttached(res.instance, resolvedName);
            else if (onDone) onDone();
            else if (onBack) onBack();
        } finally {
            if (fromRow) {
                rowBusyRef.current.delete(targetPluginId);
                setRowState(targetPluginId, "");
            } else {
                busyRef.current = false;
                setBusy(false);
            }
        }
    };

    const isUpdate = Boolean(reviewData && reviewData.review && reviewData.review.isUpdate);
    const title = reviewData ? (isUpdate ? "Update plugin" : "Approve plugin") : (fromLink ? "Plugin review" : "Add plugin");

    return html`
        <${BackHead} onBack=${close} label="back">
            <h2>${title}</h2>
            ${name && html`<span class="where">${name} contour</span>`}
        <//>
        <section
            class="plg2-page plg-install-page"
            data-plugin-route="install"
            data-contour=${contour || 0}
            aria-label=${title}
        >
            ${loading && html`<p class="empty">Inspecting plugin…</p>`}
            ${!loading && reviewData && html`
                <${ReviewView}
                    data=${reviewData}
                    contour=${contour}
                    name=${name}
                    busy=${busy}
                    error=${error}
                    decision=${decision}
                    onApprove=${approve}
                    onReject=${reject}
                    onAttach=${(pid, pname) => attach(pid, pname, { fromRow: false })}
                />
            `}
            ${!loading && !reviewData && fromLink && html`
                <div class="plg-err-card" data-install-link-error="true" role="alert">
                    <div class="plg-err-title">Cannot open plugin review</div>
                    <div class="plg-err-sub">${error || "Plugin version was not found."}</div>
                    <div class="plg2-btnrow">
                        <button type="button" class="plg-btn-sm primary" onClick=${close}>
                            ${name ? `Open ${name} plugins` : "Back"}
                        </button>
                    </div>
                </div>
            `}
            ${!loading && !reviewData && !fromLink && html`
                <form class="plg2-rowcard plg-install-form" onSubmit=${inspectPath}>
                    <div class="plg2-sec-title">Install from host path</div>
                    <input
                        type="text"
                        class="plg2-input"
                        data-install-path="true"
                        placeholder="/srv/plugins/my-plugin"
                        value=${path}
                        onInput=${(e) => { setPath(e.currentTarget.value); if (pathError) setPathError(""); }}
                    />
                    ${pathError && html`<div class="plg2-err-line" data-install-path-error="true" role="alert">${pathError}</div>`}
                    <div class="plg2-btnrow end">
                        <button type="submit" class="plg-btn-sm primary" data-install-inspect="true" disabled=${pathBusy}>
                            ${pathBusy ? "Inspecting…" : "Inspect plugin"}
                        </button>
                    </div>
                </form>

                ${plugins.length > 0 && html`
                    <div class="plg2-rowcard">
                        <div class="plg2-sec-title">Plugins on host</div>
                        <div class="plg-stub-list">
                            ${plugins.map((pl) => {
                                const installed = contour > 0 ? installedByPlugin.get(pl.id) || null : null;
                                const rowState = rowBusy[pl.id] || "";
                                const rowErr = rowErrors[pl.id] || "";
                                return html`
                                    <div key=${pl.id} class="plg-host-row" data-host-plugin=${pl.id}>
                                        <div class="plg-row-info">
                                            <div class="plg-host-name-row">
                                                <span class="plg-stub-name">${pl.name}</span>
                                                ${installed && html`
                                                    <span class="plg-status-pill" data-tone="ok" data-host-installed="true">
                                                        On ${name || "contour"}
                                                    </span>
                                                `}
                                            </div>
                                            <span class="plg-dim plg-field-desc">
                                                ${pl.approvedVersion ? `v${pl.approvedVersion.version}` : "not approved"}
                                                ${pl.sourcePath ? ` · ${pl.sourcePath}` : ""}
                                            </span>
                                        </div>
                                        <div class="plg2-btnrow">
                                            ${pl.pendingVersion && html`
                                                <button type="button" class="plg-btn-sm warn" disabled=${Boolean(rowState)} onClick=${() => openVersion(pl.pendingVersion.id, pl.id)}>
                                                    Review v${pl.pendingVersion.version}
                                                </button>
                                            `}
                                            ${installed && html`
                                                <button
                                                    type="button"
                                                    class="plg-btn-sm"
                                                    data-host-settings=${pl.id}
                                                    disabled=${Boolean(rowState)}
                                                    onClick=${() => onOpenSettings && onOpenSettings({
                                                        contour,
                                                        name,
                                                        instance: installed,
                                                        instanceId: installed.id,
                                                    })}
                                                >Settings</button>
                                            `}
                                            ${!installed && pl.approvedVersion && contour > 0 && html`
                                                <button
                                                    type="button"
                                                    class="plg-btn-sm primary"
                                                    data-host-add=${pl.id}
                                                    disabled=${Boolean(rowState)}
                                                    onClick=${() => attach(pl.id, pl.name, { fromRow: true })}
                                                >${rowState === "adding" ? "Adding…" : `Add to ${name || "contour"}`}</button>
                                            `}
                                            ${pl.approvedVersion && html`
                                                <button type="button" class="plg-btn-sm ghost" disabled=${Boolean(rowState)} onClick=${() => inspectUpdate(pl.id)}>
                                                    Check update
                                                </button>
                                            `}
                                        </div>
                                        ${rowErr && html`
                                            <div class="plg2-err-line plg-host-row-err" data-host-plugin-error=${pl.id} role="alert">${rowErr}</div>
                                        `}
                                    </div>
                                `;
                            })}
                        </div>
                    </div>
                `}
            `}
        </section>
    `;
}
