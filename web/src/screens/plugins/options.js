// Dynamic option picker for plugin settings fields declaring x-options.
// Renders inline with search on desktop and inside a full-height sheet on phone.
import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { loadPluginSettingOptions } from "../../data/plugins.js";
import { Icon } from "../../ui/icons.js";
import { Sheet } from "../../ui/sheet.js";
import { useWide } from "../../ui/wide.js";
import { fieldLabel } from "./actionform.js";

export function hasOptionsConfig(prop) {
    if (!prop || typeof prop !== "object") return false;
    const opt = prop["x-options"];
    if (!opt || typeof opt !== "object" || typeof opt.tool !== "string" || !opt.tool.trim()) {
        return false;
    }
    if (prop.type === "string") return true;
    if (prop.type === "array") {
        return !prop.items || prop.items.type === "string";
    }
    return false;
}

function organizeOptions(options, query) {
    const q = String(query || "").trim().toLowerCase();
    const filtered = q
        ? options.filter((opt) => (
            opt.label.toLowerCase().includes(q)
            || opt.value.toLowerCase().includes(q)
            || opt.hint.toLowerCase().includes(q)
        ))
        : options;

    const suggested = [];
    const groups = new Map();
    const ungrouped = [];
    for (const opt of filtered) {
        if (opt.suggested) {
            suggested.push(opt);
            continue;
        }
        if (opt.group) {
            if (!groups.has(opt.group)) groups.set(opt.group, []);
            groups.get(opt.group).push(opt);
        } else {
            ungrouped.push(opt);
        }
    }

    const sections = [];
    if (suggested.length > 0) {
        sections.push({
            key: "__suggested",
            title: "Suggested",
            badge: "from contour projects",
            items: suggested,
        });
    }
    for (const [groupName, items] of groups.entries()) {
        sections.push({
            key: `group:${groupName}`,
            title: groupName,
            badge: "",
            items,
        });
    }
    if (ungrouped.length > 0) {
        sections.push({
            key: "__other",
            title: sections.length > 0 ? "Other" : "",
            badge: "",
            items: ungrouped,
        });
    }
    return { sections, count: filtered.length };
}

function OptionsSkeleton() {
    return html`
        <div class="plg-opt-skel-list" data-options-loading="true" aria-busy="true" aria-label="Loading options">
            <div class="plg-opt-skel"></div>
            <div class="plg-opt-skel short"></div>
            <div class="plg-opt-skel"></div>
            <div class="plg-opt-skel mid"></div>
        </div>
    `;
}

export function SettingsOptionsField({
    instanceId,
    name,
    prop,
    value,
    reloadTick = 0,
    onChange,
    onFocusSecret,
}) {
    const wide = useWide();
    const multi = prop.type === "array";
    const label = fieldLabel(name, prop);
    const [sheetOpen, setSheetOpen] = useState(false);
    const [query, setQuery] = useState("");
    const [state, setState] = useState({
        loading: Boolean(instanceId),
        options: [],
        note: "",
        error: "",
        errorCode: "",
        status: 0,
        missingSecrets: [],
    });
    const reqGenRef = useRef(0);

    const load = useCallback(async () => {
        if (!instanceId || !name) return;
        const gen = reqGenRef.current + 1;
        reqGenRef.current = gen;
        setState((prev) => ({
            ...prev,
            loading: true,
            error: "",
            errorCode: "",
            status: 0,
            missingSecrets: [],
        }));
        const res = await loadPluginSettingOptions(instanceId, name);
        if (gen !== reqGenRef.current) return;
        if (!res.ok) {
            setState((prev) => ({
                loading: false,
                options: res.status === 422 ? [] : prev.options,
                note: res.status === 422 ? "" : prev.note,
                error: res.error || "Could not load options.",
                errorCode: res.errorCode || "",
                status: res.status || 0,
                missingSecrets: Array.isArray(res.missingSecrets) ? res.missingSecrets : [],
            }));
            return;
        }
        setState({
            loading: false,
            options: res.options,
            note: res.note || "",
            error: "",
            errorCode: "",
            status: res.status || 200,
            missingSecrets: [],
        });
    }, [instanceId, name]);

    useEffect(() => {
        load();
    }, [load, reloadTick]);

    const selected = useMemo(() => {
        if (multi) return Array.isArray(value) ? value.map((v) => String(v)) : [];
        return typeof value === "string" && value !== "" ? [value] : [];
    }, [multi, value]);
    // Track the latest selection across synchronous taps before the next render commits.
    const selectedRef = useRef(selected);
    selectedRef.current = selected;
    const selectedSet = useMemo(() => new Set(selected), [selected]);

    const optionsByValue = useMemo(() => {
        const map = new Map();
        for (const opt of state.options) map.set(opt.value, opt);
        return map;
    }, [state.options]);

    const organized = useMemo(
        () => organizeOptions(state.options, query),
        [state.options, query],
    );

    const removeValue = (val) => {
        if (multi) {
            const next = selectedRef.current.filter((it) => it !== val);
            selectedRef.current = next;
            onChange(name, next);
        } else {
            selectedRef.current = [];
            onChange(name, "");
        }
    };

    const toggleOption = (opt) => {
        if (!opt || opt.unavailable) return;
        const cur = selectedRef.current;
        if (multi) {
            const next = cur.includes(opt.value)
                ? cur.filter((it) => it !== opt.value)
                : [...cur, opt.value];
            selectedRef.current = next;
            onChange(name, next);
            return;
        }
        const next = cur.includes(opt.value) ? "" : opt.value;
        selectedRef.current = next ? [next] : [];
        onChange(name, next);
        if (!wide) setSheetOpen(false);
    };

    const isNeedsSecret = state.errorCode === "needs_secret" || state.status === 422;
    const hasError = Boolean(state.error && !isNeedsSecret);

    const gotoSecret = () => {
        setSheetOpen(false);
        if (onFocusSecret) onFocusSecret(state.missingSecrets[0] || "");
    };

    const renderChips = (isSheet = false) => {
        if (selected.length === 0) {
            if (isSheet) return null;
            return html`
                <div class="plg-opt-empty" data-options-empty-hint="true">
                    ${prop.description || "None selected"}
                </div>
            `;
        }
        return html`
            <div class="plg-tag-list" data-options-selected=${isSheet ? undefined : name}>
                ${selected.map((val) => {
                    const meta = optionsByValue.get(val);
                    const chipText = meta ? meta.label : val;
                    return html`
                        <span key=${val} class="plg-tag-chip" data-option-chip=${val}>
                            <span>${chipText}</span>
                            <button
                                type="button"
                                data-option-remove=${isSheet ? undefined : val}
                                aria-label=${`Remove ${chipText}`}
                                onClick=${() => removeValue(val)}
                            >×</button>
                        </span>
                    `;
                })}
            </div>
        `;
    };

    const renderNotice = () => {
        if (isNeedsSecret) {
            return html`
                <div class="plg-opt-notice warn" data-options-state="needs_secret" role="status">
                    <div class="plg-opt-notice-text">
                        <strong>Set the token first</strong>
                        ${state.error && html`<span class="plg-dim plg-field-desc">${state.error}</span>`}
                    </div>
                    ${onFocusSecret && html`
                        <button
                            type="button"
                            class="plg-btn-sm primary"
                            data-options-goto-secret="true"
                            onClick=${gotoSecret}
                        >Go to secret</button>
                    `}
                </div>
            `;
        }
        if (hasError) {
            return html`
                <div class="plg-opt-notice err" data-options-state="error" role="alert">
                    <div class="plg-opt-notice-text">
                        <span>${state.error}</span>
                    </div>
                    <button
                        type="button"
                        class="plg-btn-sm"
                        data-options-retry="true"
                        disabled=${state.loading}
                        onClick=${load}
                    >Retry</button>
                </div>
            `;
        }
        return null;
    };

    const renderSearchAndList = (listClass = "") => html`
        <div class="plg-opt-search">
            <span class="plg-opt-search-ico" aria-hidden="true">${Icon.search()}</span>
            <input
                type="search"
                class="plg2-input plg-opt-search-input"
                data-options-search=${name}
                placeholder=${`Search ${label.toLowerCase()}…`}
                aria-label=${`Search ${label}`}
                value=${query}
                onInput=${(e) => setQuery(e.currentTarget.value)}
            />
            ${query && html`
                <button
                    type="button"
                    class="plg-opt-search-clear"
                    aria-label="Clear search"
                    onClick=${() => setQuery("")}
                >×</button>
            `}
        </div>
        ${state.note && html`
            <div class="plg-opt-note" data-options-note="true">${state.note}</div>
        `}
        <div class=${`plg-opt-list${listClass ? ` ${listClass}` : ""}`} role="group" aria-label=${`${label} options`}>
            ${organized.count === 0
                ? html`<div class="plg-opt-list-empty">${state.options.length === 0 ? "No options available." : "No matching options."}</div>`
                : organized.sections.map((sec) => html`
                    <div key=${sec.key} class="plg-opt-group">
                        ${sec.title && html`
                            <div class="plg-opt-group-head" data-options-group=${sec.key}>
                                <span>${sec.title}</span>
                                ${sec.badge && html`<span class="plg-opt-badge">${sec.badge}</span>`}
                            </div>
                        `}
                        ${sec.items.map((opt) => {
                            const on = selectedSet.has(opt.value);
                            return html`
                                <button
                                    key=${opt.value}
                                    type="button"
                                    class=${`plg-opt-row${on ? " on" : ""}${opt.unavailable ? " unavailable" : ""}${multi ? "" : " single"}`}
                                    data-option-value=${opt.value}
                                    data-option-selected=${on ? "true" : "false"}
                                    data-option-suggested=${opt.suggested ? "true" : "false"}
                                    data-option-unavailable=${opt.unavailable ? "true" : "false"}
                                    disabled=${opt.unavailable}
                                    aria-pressed=${on ? "true" : "false"}
                                    onClick=${() => toggleOption(opt)}
                                >
                                    <span class=${`plg-opt-check${on ? " on" : ""}${multi ? "" : " round"}`} aria-hidden="true">
                                        ${on && Icon.check()}
                                    </span>
                                    <span class="plg-opt-row-body">
                                        <span class="plg-opt-row-top">
                                            <span class="plg-opt-label">${opt.label}</span>
                                            ${opt.value !== opt.label && html`<code class="plg-opt-val">${opt.value}</code>`}
                                        </span>
                                        ${opt.hint && html`<span class="plg-opt-hint">${opt.hint}</span>`}
                                    </span>
                                </button>
                            `;
                        })}
                    </div>
                `)}
        </div>
    `;

    const triggerText = (() => {
        if (selected.length === 0) return `Choose ${label.toLowerCase()}…`;
        if (!multi) {
            const first = optionsByValue.get(selected[0]);
            return first ? first.label : selected[0];
        }
        return `${selected.length} selected · Change`;
    })();

    return html`
        <div
            class="plg2-field plg-opt-field"
            data-options-field=${name}
            data-options-multi=${multi ? "true" : "false"}
        >
            <div class="plg-opt-head">
                <span class="plg2-field-label">${label}</span>
                <div class="plg-opt-head-right">
                    ${multi && selected.length > 0 && html`
                        <span class="plg-prnum">${selected.length}</span>
                    `}
                    <button
                        type="button"
                        class="plg-btn-sm ghost plg-opt-refresh"
                        data-options-refresh=${name}
                        disabled=${state.loading}
                        onClick=${load}
                    >
                        <span class="plg-opt-refresh-ico" aria-hidden="true">${Icon.refresh()}</span>
                        <span>${state.loading ? "Refreshing…" : "Refresh"}</span>
                    </button>
                </div>
            </div>

            ${renderChips(false)}

            ${isNeedsSecret || hasError
                ? renderNotice()
                : state.loading && state.options.length === 0
                ? html`<${OptionsSkeleton} />`
                : wide
                ? html`<div class="plg-opt-box">${renderSearchAndList("")}</div>`
                : html`
                    <button
                        type="button"
                        class="plg-opt-trigger"
                        data-options-open=${name}
                        onClick=${() => setSheetOpen(true)}
                    >
                        <span>${triggerText}</span>
                        <span class="chev" aria-hidden="true">${Icon.chevron()}</span>
                    </button>
                `}

            ${selected.length > 0 && prop.description && html`
                <span class="plg-dim plg-field-desc">${prop.description}</span>
            `}

            ${!wide && html`
                <${Sheet} open=${sheetOpen} onClose=${() => setSheetOpen(false)} label=${label} tall=${true}>
                    <div class="plg-opt-sheet" data-options-sheet=${name}>
                        <div class="plg-opt-sheet-head">
                            <h3>${label}</h3>
                            <div class="plg2-btnrow">
                                <button
                                    type="button"
                                    class="plg-btn-sm ghost"
                                    aria-label="Refresh options"
                                    disabled=${state.loading}
                                    onClick=${load}
                                >Refresh</button>
                                ${multi && html`
                                    <button
                                        type="button"
                                        class="plg-btn-sm primary"
                                        data-options-done=${name}
                                        onClick=${() => setSheetOpen(false)}
                                    >Done</button>
                                `}
                            </div>
                        </div>
                        ${renderChips(true)}
                        ${isNeedsSecret || hasError
                            ? renderNotice()
                            : state.loading && state.options.length === 0
                            ? html`<${OptionsSkeleton} />`
                            : renderSearchAndList("plg-opt-sheet-list")}
                    </div>
                <//>
            `}
        </div>
    `;
}
