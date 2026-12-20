// Generic renderer for plugin "list" views (PRs, MRs, workflow runs, pipelines).
import { useMemo, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { ActionConfirmBox, findActionSpec, matchSessionByBranch } from "./actionform.js";
import { PluginTime } from "./time.js";

function itemTone(item) {
    if (Array.isArray(item.badges)) {
        if (item.badges.some((b) => b && b.tone === "bad")) return "bad";
        if (item.badges.some((b) => b && b.tone === "warn")) return "warn";
        if (item.badges.some((b) => b && b.tone === "ok")) return "ok";
    }
    return "idle";
}

function ListRow({
    item,
    instance,
    manifestActions,
    actionSchemas,
    openView,
    snapshot,
    runAction,
    onOpen,
    onSession,
    onRefresh,
}) {
    const [activeAction, setActiveAction] = useState(null);
    const tone = itemTone(item);
    const branch = item.relations && item.relations.branch ? item.relations.branch : "";
    const live = matchSessionByBranch(snapshot, branch);
    const rowActions = Array.isArray(item.actions) ? item.actions : [];

    const openRow = () => {
        if (!openView || !onOpen) return;
        const args = item.openArgs && typeof item.openArgs === "object"
            ? item.openArgs
            : { id: item.id };
        onOpen(openView, args, item.title, item);
    };

    return html`
        <div class="plg2-item" data-item-id=${item.id} data-tone=${tone}>
            <div class="plg2-item-row">
                <div
                    class="plg2-item-main"
                    role=${openView ? "button" : undefined}
                    tabIndex=${openView ? 0 : undefined}
                    onClick=${openView ? openRow : undefined}
                    onKeyDown=${openView ? (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); openRow(); } } : undefined}
                >
                    <div class="plg-prtop">
                        <span class="plg-prnum">${item.id}</span>
                        ${Array.isArray(item.badges) && item.badges.map((b, idx) => html`
                            <span key=${idx} class="plg-status-pill" data-tone=${b.tone || "idle"}>${b.label}</span>
                        `)}
                        ${item.updatedAt && html`<${PluginTime} value=${item.updatedAt} className="plg-prage" />`}
                    </div>
                    <div class="plg-prtitle">${item.title}</div>
                    ${(item.subtitle || live || branch) && html`
                        <div class="plg-prmeta">
                            ${item.subtitle && html`<span>${item.subtitle}</span>`}
                            ${live && html`
                                <button
                                    type="button"
                                    class="plg-sess-link"
                                    onClick=${(e) => {
                                        e.stopPropagation();
                                        if (onSession) onSession({ name: live.session, id: live.sessionId || null });
                                    }}
                                >
                                    <span class="plg-sess-dot" data-tone=${live.ask ? "wait" : "busy"}></span>
                                    <span class="plg-sess-name">${live.session}</span>
                                </button>
                            `}
                        </div>
                    `}
                </div>
                <div class="plg2-item-right">
                    ${rowActions.map((act, idx) => html`
                        <button
                            key=${`${act.tool}:${idx}`}
                            type="button"
                            class=${`plg-btn-sm${act.primary ? " primary" : " ghost"}`}
                            data-row-action=${act.tool}
                            onClick=${(e) => {
                                e.stopPropagation();
                                setActiveAction((cur) => (cur && cur.tool === act.tool ? null : act));
                            }}
                        >${act.title || act.tool}</button>
                    `)}
                    ${item.url && !openView && html`
                        <a
                            class="plg-btn-sm ghost"
                            href=${item.url}
                            target="_blank"
                            rel="noopener noreferrer"
                            onClick=${(e) => e.stopPropagation()}
                        >Open ↗</a>
                    `}
                    ${openView && html`
                        <button
                            type="button"
                            class="plg2-open-chev"
                            aria-label=${`Open ${item.title}`}
                            onClick=${openRow}
                        ><span class="chev">${Icon.chevron()}</span></button>
                    `}
                </div>
            </div>
            ${activeAction && html`
                <div class="plg2-item-confirm">
                    <${ActionConfirmBox}
                        key=${`${item.id}:${activeAction.tool}`}
                        instance=${instance}
                        actionRef=${activeAction}
                        actionSpec=${findActionSpec(manifestActions, activeAction.tool)}
                        toolSchema=${actionSchemas && actionSchemas[activeAction.tool]}
                        runAction=${runAction}
                        onClose=${() => setActiveAction(null)}
                        onDone=${() => { if (onRefresh) onRefresh(); }}
                    />
                </div>
            `}
        </div>
    `;
}

export function PluginListView({
    data,
    viewDef,
    instance,
    manifestActions,
    actionSchemas,
    activeArgs,
    onClearArgs,
    snapshot,
    runAction,
    onOpen,
    onSession,
    onRefresh,
}) {
    const [query, setQuery] = useState("");
    const [pickedGroup, setPickedGroup] = useState("__all");
    const items = Array.isArray(data && data.items) ? data.items : [];
    const openView = viewDef && viewDef.open ? viewDef.open : "";

    const groups = useMemo(() => {
        const seen = [];
        for (const it of items) {
            if (it.group && !seen.includes(it.group)) seen.push(it.group);
        }
        return seen;
    }, [items]);

    const filtered = useMemo(() => {
        const q = query.trim().toLowerCase();
        return items.filter((it) => {
            if (pickedGroup !== "__all" && it.group !== pickedGroup) return false;
            if (!q) return true;
            const hay = [
                it.id,
                it.title,
                it.subtitle,
                it.group,
                it.relations && it.relations.repo,
                it.relations && it.relations.branch,
                it.relations && it.relations.externalKey,
            ].filter(Boolean).join(" ").toLowerCase();
            return hay.includes(q);
        });
    }, [items, query, pickedGroup]);

    const grouped = useMemo(() => {
        if (groups.length === 0) return [{ name: "", items: filtered }];
        const order = pickedGroup === "__all" ? groups : [pickedGroup];
        const buckets = [];
        for (const g of order) {
            const rows = filtered.filter((it) => it.group === g);
            if (rows.length > 0) buckets.push({ name: g, items: rows });
        }
        const rest = filtered.filter((it) => !it.group);
        if (rest.length > 0) buckets.push({ name: "Other", items: rest });
        return buckets;
    }, [filtered, groups, pickedGroup]);

    const filterEntries = activeArgs && typeof activeArgs === "object"
        ? Object.entries(activeArgs).filter(([, v]) => v !== undefined && v !== null && v !== "")
        : [];

    return html`
        <div class="plg2-page" data-view-kind="list">
            ${filterEntries.length > 0 && html`
                <div class="plg2-filter-bar">
                    <span class="plg-dim">Filtered by ${filterEntries.map(([k, v]) => `${k}: ${v}`).join(", ")}</span>
                    ${onClearArgs && html`
                        <button type="button" class="plg-btn-sm ghost" onClick=${onClearArgs}>Clear</button>
                    `}
                </div>
            `}
            ${items.length > 1 && html`
                <label class="tqsearch">
                    ${Icon.search()}
                    <input
                        type="search"
                        aria-label="Filter items"
                        placeholder="Filter by title, ID, repo, branch…"
                        value=${query}
                        onInput=${(e) => setQuery(e.currentTarget.value)}
                    />
                </label>
            `}
            ${groups.length >= 2 && html`
                <div class="plg2-pill-row">
                    <button
                        type="button"
                        class=${`plg2-btn${pickedGroup === "__all" ? " primary" : " ghost"}`}
                        onClick=${() => setPickedGroup("__all")}
                    >All ${items.length}</button>
                    ${groups.map((g) => html`
                        <button
                            key=${g}
                            type="button"
                            class=${`plg2-btn${pickedGroup === g ? " primary" : " ghost"}`}
                            onClick=${() => setPickedGroup(g)}
                        >${g} ${items.filter((it) => it.group === g).length}</button>
                    `)}
                </div>
            `}
            ${filtered.length === 0
                ? html`<p class="empty">${(data && data.emptyText) || "Nothing matches this filter."}</p>`
                : grouped.map((bucket) => html`
                    <div key=${bucket.name || "all"} class="plg2-group">
                        ${bucket.name && html`
                            <div class="plg2-sec-h">
                                <span class="plg2-sec-title">${bucket.name} (${bucket.items.length})</span>
                                ${openView && html`<span class="plg-dim plg2-sec-hint">Tap row to open</span>`}
                            </div>
                        `}
                        <div class="plg2-list">
                            ${bucket.items.map((item) => html`
                                <${ListRow}
                                    key=${item.id}
                                    item=${item}
                                    instance=${instance}
                                    manifestActions=${manifestActions}
                                    actionSchemas=${actionSchemas}
                                    openView=${openView}
                                    snapshot=${snapshot}
                                    runAction=${runAction}
                                    onOpen=${onOpen}
                                    onSession=${onSession}
                                    onRefresh=${onRefresh}
                                />
                            `)}
                        </div>
                    </div>
                `)}
        </div>
    `;
}
