// Instance settings screen (contour-scoped): schema settings, write-only secrets,
// push notification preferences, agent tool policies, and instance removal.
import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import {
    deletePluginInstance,
    deletePluginSecret,
    loadPluginInstance,
    putPluginSecret,
    updatePluginInstance,
} from "../../data/plugins.js";
import { BackHead, useBackClose } from "../../ui/back.js";
import { pluginIcon } from "../../ui/pluginchips.js";
import { coerceFieldValue, fieldLabel } from "./actionform.js";
import {
    SettingsOptionsField,
    hasNetworkFlag,
    hasOptionsConfig,
    optionsRequiresSecrets,
    resolveNetworkHost,
} from "./options.js";

const POLICIES = [
    { id: "allow", label: "Allow" },
    { id: "ask", label: "Ask" },
    { id: "off", label: "Off" },
];

function toolMetaMap(inst) {
    const map = {};
    if (!inst) return map;
    if (Array.isArray(inst.views)) {
        for (const v of inst.views) {
            if (v && v.tool) map[v.tool] = { title: v.title || v.id, kind: "read-only", danger: false, changes: false };
        }
    }
    if (Array.isArray(inst.actions)) {
        for (const a of inst.actions) {
            if (a && a.tool) {
                map[a.tool] = {
                    title: a.title || a.tool,
                    kind: a.danger ? "danger" : (a.changes ? "changes" : "read-only"),
                    danger: Boolean(a.danger),
                    changes: Boolean(a.changes),
                };
            }
        }
    }
    return map;
}

function cloneObj(val) {
    try {
        return JSON.parse(JSON.stringify(val || {}));
    } catch {
        return {};
    }
}

function cloneValue(val) {
    if (val === undefined || val === null || typeof val !== "object") return val;
    try {
        return JSON.parse(JSON.stringify(val));
    } catch {
        return val;
    }
}

function sameValue(a, b) {
    return JSON.stringify(a) === JSON.stringify(b);
}

function sameMap(a, b) {
    const left = a && typeof a === "object" ? a : {};
    const right = b && typeof b === "object" ? b : {};
    const keys = new Set([...Object.keys(left), ...Object.keys(right)]);
    for (const k of keys) {
        if (Object.hasOwn(left, k) !== Object.hasOwn(right, k)) return false;
        if (!sameValue(left[k], right[k])) return false;
    }
    return true;
}

function samePushMap(a, b) {
    const left = a && typeof a === "object" ? a : {};
    const right = b && typeof b === "object" ? b : {};
    const keys = new Set([...Object.keys(left), ...Object.keys(right)]);
    for (const k of keys) {
        if (Boolean(left[k]) !== Boolean(right[k])) return false;
    }
    return true;
}

function mergeMapDraft(draft, prevBase, nextBase) {
    const cur = draft && typeof draft === "object" ? draft : {};
    const prev = prevBase && typeof prevBase === "object" ? prevBase : {};
    const next = nextBase && typeof nextBase === "object" ? nextBase : {};
    const keys = new Set([...Object.keys(next), ...Object.keys(cur), ...Object.keys(prev)]);
    const out = {};
    for (const k of keys) {
        const hasCur = Object.hasOwn(cur, k);
        const hadPrev = Object.hasOwn(prev, k);
        const edited = hasCur !== hadPrev || (hasCur && !sameValue(cur[k], prev[k]));
        if (edited) {
            if (hasCur) out[k] = cloneValue(cur[k]);
        } else if (Object.hasOwn(next, k)) {
            out[k] = cloneValue(next[k]);
        }
    }
    return out;
}

function mergePushDraft(draft, prevBase, nextBase) {
    const cur = draft && typeof draft === "object" ? draft : {};
    const prev = prevBase && typeof prevBase === "object" ? prevBase : {};
    const next = nextBase && typeof nextBase === "object" ? nextBase : {};
    const keys = new Set([...Object.keys(next), ...Object.keys(cur), ...Object.keys(prev)]);
    const out = {};
    for (const k of keys) {
        const edited = Boolean(cur[k]) !== Boolean(prev[k]);
        if (edited) {
            out[k] = Boolean(cur[k]);
        } else if (Object.hasOwn(next, k)) {
            out[k] = Boolean(next[k]);
        }
    }
    return out;
}

function mergeBoolDraft(draft, prevBase, nextBase) {
    return Boolean(draft) === Boolean(prevBase) ? Boolean(nextBase) : Boolean(draft);
}

function StringArrayField({ name, prop, value, onChange }) {
    const [draft, setDraft] = useState("");
    const items = Array.isArray(value) ? value : [];
    const add = () => {
        const next = draft.trim();
        if (!next) return;
        if (!items.includes(next)) onChange(name, [...items, next]);
        setDraft("");
    };
    return html`
        <div class="plg2-field">
            <span class="plg2-field-label">${fieldLabel(name, prop)}</span>
            <div class="plg-tag-list">
                ${items.map((item) => html`
                    <span key=${item} class="plg-tag-chip">
                        <span>${item}</span>
                        <button
                            type="button"
                            aria-label=${`Remove ${item}`}
                            onClick=${() => onChange(name, items.filter((it) => it !== item))}
                        >×</button>
                    </span>
                `)}
            </div>
            <div class="plg-inline-add">
                <input
                    type="text"
                    class="plg2-input"
                    name=${name}
                    placeholder="Add entry…"
                    value=${draft}
                    onInput=${(e) => setDraft(e.currentTarget.value)}
                    onKeyDown=${(e) => {
                        if (e.key === "Enter") {
                            e.preventDefault();
                            add();
                        }
                    }}
                />
                <button type="button" class="plg-btn-sm" onClick=${add}>Add</button>
            </div>
            ${prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
        </div>
    `;
}

function SettingsField({
    instanceId,
    name,
    prop,
    value,
    optionsReloadTick = 0,
    instanceStatus = null,
    savedValue = undefined,
    networkHosts = null,
    onChange,
    onFocusSecret,
}) {
    if (hasOptionsConfig(prop)) {
        return html`
            <${SettingsOptionsField}
                instanceId=${instanceId}
                name=${name}
                prop=${prop}
                value=${value}
                reloadTick=${optionsReloadTick}
                instanceStatus=${instanceStatus}
                savedValue=${savedValue}
                networkHosts=${networkHosts}
                onChange=${onChange}
                onFocusSecret=${onFocusSecret}
            />
        `;
    }
    const label = fieldLabel(name, prop);
    if (prop && prop.type === "array") {
        return html`<${StringArrayField} name=${name} prop=${prop} value=${value} onChange=${onChange} />`;
    }
    if (prop && prop.type === "boolean") {
        const checked = Boolean(value);
        return html`
            <div class="plg-set-row">
                <div class="plg-row-info">
                    <span class="plg-set-label">${label}</span>
                    ${prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
                </div>
                <button
                    type="button"
                    role="switch"
                    class=${`plg-switch${checked ? " on" : ""}`}
                    aria-checked=${checked ? "true" : "false"}
                    aria-label=${label}
                    onClick=${() => onChange(name, !checked)}
                ><span class="plg-switch-thumb"></span></button>
            </div>
        `;
    }
    if (prop && Array.isArray(prop.enum) && prop.enum.length > 0) {
        return html`
            <label class="plg2-field">
                <span class="plg2-field-label">${label}</span>
                <select
                    class="plg2-input"
                    name=${name}
                    value=${value === undefined || value === null ? "" : String(value)}
                    onChange=${(e) => onChange(name, e.currentTarget.value)}
                >
                    <option value="">Select…</option>
                    ${prop.enum.map((opt) => html`<option key=${String(opt)} value=${String(opt)}>${String(opt)}</option>`)}
                </select>
                ${prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
            </label>
        `;
    }
    if (prop && (prop.type === "integer" || prop.type === "number")) {
        return html`
            <label class="plg2-field">
                <span class="plg2-field-label">${label}</span>
                <input
                    type="number"
                    class="plg2-input"
                    name=${name}
                    step=${prop.type === "integer" ? "1" : "any"}
                    value=${value === undefined || value === null ? "" : String(value)}
                    onInput=${(e) => onChange(name, coerceFieldValue(prop, e.currentTarget.value))}
                />
                ${prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
            </label>
        `;
    }
    const isNetwork = hasNetworkFlag(prop);
    const netHost = isNetwork
        ? resolveNetworkHost(name, value === undefined || value === null ? "" : String(value), savedValue, networkHosts)
        : "";
    return html`
        <label class="plg2-field">
            <span class="plg2-field-label">${label}</span>
            <input
                type="text"
                class="plg2-input"
                name=${name}
                value=${value === undefined || value === null ? "" : String(value)}
                onInput=${(e) => onChange(name, e.currentTarget.value)}
            />
            ${isNetwork
                ? netHost
                    ? html`<span class="plg-dim plg-field-desc plg-network-hint" data-network-hint=${name}>The plugin connects to <code>${netHost}</code></span>`
                    : html`<span class="plg-dim plg-field-desc" data-network-hint=${name}>${prop.description || "Detected from contour remotes"}</span>`
                : prop.description && html`<span class="plg-dim plg-field-desc">${prop.description}</span>`}
        </label>
    `;
}

function SecretRow({ instanceId, secret, focusTick = 0, onUpdated }) {
    const [editing, setEditing] = useState(!secret.set);
    const [value, setValue] = useState("");
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const [note, setNote] = useState("");
    const rowRef = useRef(null);
    const inputRef = useRef(null);
    const pendingFocusRef = useRef(false);

    // A secret that is gone opens its editor; one that is there never closes
    // an editor the person opened or is typing into. Save and remove close
    // and open it themselves.
    useEffect(() => {
        if (!secret.set) setEditing(true);
    }, [secret.id, secret.set]);

    useEffect(() => {
        if (focusTick <= 0) return;
        pendingFocusRef.current = true;
        setEditing(true);
    }, [focusTick]);

    useEffect(() => {
        if (!pendingFocusRef.current || !editing) return;
        pendingFocusRef.current = false;
        if (rowRef.current && typeof rowRef.current.scrollIntoView === "function") {
            rowRef.current.scrollIntoView({ block: "center" });
        }
        if (inputRef.current && typeof inputRef.current.focus === "function") {
            inputRef.current.focus();
        }
    }, [focusTick, editing]);

    const save = async (e) => {
        if (e && typeof e.preventDefault === "function") e.preventDefault();
        if (busy) return;
        const raw = value;
        if (!raw.trim()) {
            setError("Enter a secret value before saving.");
            return;
        }
        setBusy(true);
        setError("");
        setNote("");
        // Clear the local secret draft immediately after handing it to the request.
        setValue("");
        const res = await putPluginSecret(instanceId, secret.id, raw);
        setBusy(false);
        if (!res.ok) {
            setError(res.error || "Failed to save secret.");
            return;
        }
        setEditing(false);
        setNote("Saved on host (value never shown).");
        if (onUpdated) onUpdated(res.secret, res.status);
    };

    const remove = async () => {
        if (busy) return;
        setBusy(true);
        setError("");
        setNote("");
        const res = await deletePluginSecret(instanceId, secret.id);
        setBusy(false);
        if (!res.ok) {
            setError(res.error || "Failed to remove secret.");
            return;
        }
        setValue("");
        setEditing(true);
        setNote("Secret removed from host.");
        if (onUpdated) onUpdated(res.secret, res.status);
    };

    return html`
        <div ref=${rowRef} class="plg-secret-box" data-secret-row=${secret.id} data-secret-set=${secret.set ? "true" : "false"}>
            <div class="plg-toggle-top">
                <div class="plg-row-info">
                    <div class="plg-set-label">
                        <span>${secret.title || secret.id}</span>
                        ${secret.required && html`<span class="plg-tool-tag danger">required</span>`}
                    </div>
                    ${secret.hint && html`<span class="plg-dim plg-field-desc">${secret.hint}</span>`}
                </div>
                ${secret.set && !editing && html`
                    <div class="plg2-btnrow">
                        <button type="button" class="plg-btn-sm" data-secret-replace=${secret.id} onClick=${() => { setValue(""); setEditing(true); }}>Replace</button>
                        <button type="button" class="plg-btn-sm danger" data-secret-remove=${secret.id} disabled=${busy} onClick=${remove}>Remove</button>
                    </div>
                `}
            </div>
            ${secret.set && !editing && html`
                <div class="plg-secret-saved">Saved on host · value never shown</div>
            `}
            ${editing && html`
                <form class="plg-secret-form" onSubmit=${save}>
                    <input
                        ref=${inputRef}
                        type="password"
                        class="plg2-input"
                        data-secret-input=${secret.id}
                        autocomplete="new-password"
                        placeholder="Enter secret value — stored on host only"
                        value=${value}
                        onInput=${(e) => { setValue(e.currentTarget.value); if (error) setError(""); }}
                    />
                    <div class="plg2-btnrow end">
                        ${secret.set && html`
                            <button type="button" class="plg-btn-sm ghost" onClick=${() => { setValue(""); setEditing(false); setError(""); }}>Cancel</button>
                        `}
                        <button type="submit" class="plg-btn-sm primary" data-secret-save=${secret.id} disabled=${busy}>
                            ${busy ? "Saving…" : "Save to host"}
                        </button>
                    </div>
                </form>
            `}
            ${note && html`<div class="plg-ok plg-field-desc" role="status">${note}</div>`}
            ${error && html`<div class="plg2-err-line" role="alert">${error}</div>`}
        </div>
    `;
}

export function PluginSettings({ contour = 0, name = "", instance: initialInst = null, instanceId = "", onBack, onRemoved }) {
    const close = useBackClose(true, onBack);
    const id = instanceId || (initialInst && initialInst.id) || "";
    const [inst, setInst] = useState(initialInst);
    const [loading, setLoading] = useState(!initialInst && Boolean(id));
    const [settingsDraft, setSettingsDraft] = useState(() => cloneObj(initialInst && initialInst.settings));
    const [exposeDraft, setExposeDraft] = useState(() => Boolean(initialInst && initialInst.exposeToAgents));
    const [policyDraft, setPolicyDraft] = useState(() => cloneObj(initialInst && initialInst.toolPolicy));
    const [pushDraft, setPushDraft] = useState(() => cloneObj(initialInst && initialInst.pushPrefs));
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const [savedMsg, setSavedMsg] = useState("");
    const [confirmRemove, setConfirmRemove] = useState(false);
    const [secretFocus, setSecretFocus] = useState({ id: "", tick: 0 });
    const [optionsReloadTick, setOptionsReloadTick] = useState(0);
    const baseRef = useRef(initialInst);
    const loadGenRef = useRef(0);

    useEffect(() => {
        if (!id) return;
        let alive = true;
        const gen = loadGenRef.current + 1;
        loadGenRef.current = gen;
        if (!inst || inst.id !== id) setLoading(true);
        loadPluginInstance(id).then((fresh) => {
            if (!alive || gen !== loadGenRef.current) return;
            setLoading(false);
            if (!fresh) return;
            const prevBase = baseRef.current;
            baseRef.current = fresh;
            setInst(fresh);
            // Keep edits the user made before the refresh landed, while adopting
            // fresh host values for untouched fields.
            if (!prevBase || prevBase.id !== fresh.id) {
                setSettingsDraft(cloneObj(fresh.settings));
                setExposeDraft(Boolean(fresh.exposeToAgents));
                setPolicyDraft(cloneObj(fresh.toolPolicy));
                setPushDraft(cloneObj(fresh.pushPrefs));
                return;
            }
            setSettingsDraft((cur) => mergeMapDraft(cur, prevBase.settings, fresh.settings));
            setExposeDraft((cur) => mergeBoolDraft(cur, prevBase.exposeToAgents, fresh.exposeToAgents));
            setPolicyDraft((cur) => mergeMapDraft(cur, prevBase.toolPolicy, fresh.toolPolicy));
            setPushDraft((cur) => mergePushDraft(cur, prevBase.pushPrefs, fresh.pushPrefs));
        });
        return () => { alive = false; };
    }, [id]);

    const schemaProps = useMemo(() => {
        if (!inst || !inst.settingsSchema || !inst.settingsSchema.properties) return [];
        const entries = Object.entries(inst.settingsSchema.properties);
        const rank = (prop) => (hasOptionsConfig(prop) && !optionsRequiresSecrets(prop) ? 0 : 1);
        return entries
            .map((entry, idx) => ({ entry, idx, rank: rank(entry[1]) }))
            .sort((a, b) => (a.rank !== b.rank ? a.rank - b.rank : a.idx - b.idx))
            .map((it) => it.entry);
    }, [inst]);
    const secrets = inst && Array.isArray(inst.secrets) ? inst.secrets : [];
    const focusSecret = useCallback((wantedId) => {
        if (secrets.length === 0) return;
        const match = (wantedId && secrets.find((s) => s && s.id === wantedId))
            || secrets.find((s) => s && s.required && !s.set)
            || secrets.find((s) => s && !s.set)
            || secrets[0];
        if (!match) return;
        setSecretFocus((prev) => ({ id: match.id, tick: prev.tick + 1 }));
    }, [secrets]);
    const events = inst && Array.isArray(inst.events) ? inst.events : [];
    const toolMeta = useMemo(() => toolMetaMap(inst), [inst]);
    const toolNames = useMemo(() => Object.keys(policyDraft || {}), [policyDraft]);

    const dirtyPatch = useMemo(() => {
        if (!inst) return {};
        const patch = {};
        if (!sameMap(settingsDraft, inst.settings)) {
            patch.settings = settingsDraft;
        }
        if (Boolean(exposeDraft) !== Boolean(inst.exposeToAgents)) {
            patch.exposeToAgents = Boolean(exposeDraft);
        }
        if (!sameMap(policyDraft, inst.toolPolicy)) {
            patch.toolPolicy = policyDraft;
        }
        if (!samePushMap(pushDraft, inst.pushPrefs)) {
            patch.pushPrefs = pushDraft;
        }
        return patch;
    }, [inst, settingsDraft, exposeDraft, policyDraft, pushDraft]);
    const dirtyCount = Object.keys(dirtyPatch).length;

    const discard = () => {
        if (!inst) return;
        setSettingsDraft(cloneObj(inst.settings));
        setExposeDraft(Boolean(inst.exposeToAgents));
        setPolicyDraft(cloneObj(inst.toolPolicy));
        setPushDraft(cloneObj(inst.pushPrefs));
        setError("");
        setSavedMsg("");
    };

    const save = async () => {
        if (!inst || dirtyCount === 0 || busy) return;
        setBusy(true);
        setError("");
        setSavedMsg("");
        const res = await updatePluginInstance(inst.id, dirtyPatch);
        setBusy(false);
        if (!res.ok) {
            setError(res.error || "Failed to save settings.");
            return;
        }
        if (res.instance) {
            loadGenRef.current += 1;
            baseRef.current = res.instance;
            setInst(res.instance);
            setSettingsDraft(cloneObj(res.instance.settings));
            setExposeDraft(Boolean(res.instance.exposeToAgents));
            setPolicyDraft(cloneObj(res.instance.toolPolicy));
            setPushDraft(cloneObj(res.instance.pushPrefs));
        }
        setSavedMsg("Settings saved.");
    };

    const removeInstance = async () => {
        if (!inst || busy) return;
        setBusy(true);
        setError("");
        const res = await deletePluginInstance(inst.id);
        setBusy(false);
        if (!res.ok) {
            setError(res.error || "Failed to remove instance.");
            return;
        }
        if (onRemoved) onRemoved(inst.id);
        else onBack();
    };

    const pluginName = (inst && (inst.pluginName || inst.pluginId)) || id || "Plugin";
    const contourName = name || (inst && inst.contourName) || "";

    return html`
        <${BackHead} onBack=${close} label="back">
            <h2 class="plg-head-title">
                ${inst && html`<span class="plg-brand-icon" aria-hidden="true">${pluginIcon(inst.pluginId || "", inst.iconUrl || "")}</span>`}
                <span>${pluginName} · Settings</span>
            </h2>
            ${contourName && html`<span class="where">${contourName} contour</span>`}
        <//>
        <section
            class="plg2-page plg-settings-page"
            data-plugin-route="settings"
            data-plugin=${id}
            data-contour=${contour || 0}
            aria-label=${`${pluginName} settings`}
        >
            ${loading && html`<p class="empty">Loading settings…</p>`}
            ${!loading && !inst && html`<p class="empty">Plugin instance not found.</p>`}
            ${inst && html`
                <div key="meta" class="plg-prmeta">
                    <span>${contourName ? `${contourName} contour` : "Contour scope"}</span>
                    <span>· v${inst.version}</span>
                    ${dirtyCount > 0 && html`<span class="plg-warn">${dirtyCount} unsaved ${dirtyCount === 1 ? "change" : "changes"}</span>`}
                </div>

                ${savedMsg && html`<div key="saved" class="plg2-filter-bar" role="status"><span class="plg-ok">${savedMsg}</span></div>`}
                ${error && html`<div key="err" class="plg2-err-line" role="alert">${error}</div>`}

                ${schemaProps.length > 0 && html`
                    <div key="settings" class="plg2-rowcard">
                        <div class="plg2-sec-title">Settings</div>
                        <div class="plg-set-stack">
                            ${schemaProps.map(([key, prop]) => html`
                                <${SettingsField}
                                    key=${key}
                                    instanceId=${inst.id}
                                    name=${key}
                                    prop=${prop}
                                    value=${settingsDraft[key]}
                                    optionsReloadTick=${optionsReloadTick}
                                    instanceStatus=${inst.status}
                                    savedValue=${inst.settings ? inst.settings[key] : undefined}
                                    networkHosts=${inst.networkHosts}
                                    onFocusSecret=${focusSecret}
                                    onChange=${(k, v) => {
                                        setSettingsDraft((prev) => ({ ...prev, [k]: v }));
                                        setSavedMsg("");
                                    }}
                                />
                            `)}
                        </div>
                    </div>
                `}

                ${secrets.length > 0 && html`
                    <div key="secrets" class="plg2-rowcard">
                        <div class="plg2-sec-title">Secrets (host store)</div>
                        <div class="plg-set-stack">
                            ${secrets.map((sec) => html`
                                <${SecretRow}
                                    key=${sec.id}
                                    instanceId=${inst.id}
                                    secret=${sec}
                                    focusTick=${secretFocus.id === sec.id ? secretFocus.tick : 0}
                                    onUpdated=${(updatedSecret, updatedStatus) => {
                                        setInst((prev) => {
                                            if (!prev) return prev;
                                            const next = {
                                                ...prev,
                                                secrets: (prev.secrets || []).map((it) => (it.id === updatedSecret.id ? { ...it, ...updatedSecret } : it)),
                                                ...(updatedStatus ? { status: updatedStatus } : {}),
                                            };
                                            baseRef.current = next;
                                            return next;
                                        });
                                        setOptionsReloadTick((n) => n + 1);
                                    }}
                                />
                            `)}
                        </div>
                    </div>
                `}

                ${events.length > 0 && html`
                    <div key="push" class="plg2-rowcard">
                        <div class="plg2-sec-title">Push notifications</div>
                        <div class="plg-dim plg-field-desc">Applies to this device only.</div>
                        <div class="plg-set-stack">
                            ${events.map((ev) => {
                                const on = Boolean(pushDraft[ev.id]);
                                return html`
                                    <div key=${ev.id} class="plg-set-row" data-push-event=${ev.id}>
                                        <div class="plg-row-info">
                                            <span class="plg-set-label">${ev.title || ev.id}</span>
                                        </div>
                                        <button
                                            type="button"
                                            role="switch"
                                            class=${`plg-switch${on ? " on" : ""}`}
                                            data-push-switch=${ev.id}
                                            aria-checked=${on ? "true" : "false"}
                                            aria-label=${`Push ${ev.title || ev.id}`}
                                            onClick=${() => {
                                                setPushDraft((prev) => ({ ...prev, [ev.id]: !on }));
                                                setSavedMsg("");
                                            }}
                                        ><span class="plg-switch-thumb"></span></button>
                                    </div>
                                `;
                            })}
                        </div>
                    </div>
                `}

                <div key="tools" class="plg2-rowcard">
                    <div class="plg2-sec-title">Agent tools</div>
                    <div class="plg-set-row">
                        <div class="plg-row-info">
                            <span class="plg-set-label">Expose to contour sessions</span>
                            <span class="plg-dim plg-field-desc">Grants tools to sessions in ${contourName || "this contour"} via MCP</span>
                        </div>
                        <button
                            type="button"
                            role="switch"
                            class=${`plg-switch${exposeDraft ? " on" : ""}`}
                            data-expose-agents="true"
                            aria-checked=${exposeDraft ? "true" : "false"}
                            aria-label="Expose to contour sessions"
                            onClick=${() => { setExposeDraft((v) => !v); setSavedMsg(""); }}
                        ><span class="plg-switch-thumb"></span></button>
                    </div>
                    ${toolNames.map((toolName) => {
                        const meta = toolMeta[toolName] || { title: toolName, kind: "read-only", danger: false, changes: false };
                        const cur = policyDraft[toolName] || "ask";
                        return html`
                            <div key=${toolName} class="plg-tool-policy-row" data-tool-policy-row=${toolName}>
                                <div class="plg-row-info">
                                    <div class="plg-set-label">
                                        <code>${toolName}</code>
                                        <span class=${`plg-tool-tag${meta.danger ? " danger" : (meta.changes ? " mut" : "")}`}>
                                            ${meta.kind}
                                        </span>
                                    </div>
                                    ${meta.title && meta.title !== toolName && html`<span class="plg-dim plg-field-desc">${meta.title}</span>`}
                                </div>
                                <div class="plg-policy-seg" role="group" aria-label=${`Policy for ${toolName}`}>
                                    ${POLICIES.map((pol) => html`
                                        <button
                                            key=${pol.id}
                                            type="button"
                                            class=${`plg-policy-btn${cur === pol.id ? " on" : ""}`}
                                            data-policy=${pol.id}
                                            aria-pressed=${cur === pol.id ? "true" : "false"}
                                            onClick=${() => {
                                                setPolicyDraft((prev) => ({ ...prev, [toolName]: pol.id }));
                                                setSavedMsg("");
                                            }}
                                        >${pol.label}</button>
                                    `)}
                                </div>
                            </div>
                        `;
                    })}
                </div>

                <div key="remove" class="plg2-rowcard plg-remove-box">
                    <div class="plg-set-row">
                        <div class="plg-row-info">
                            <span class="plg-set-label">Remove instance</span>
                            <span class="plg-dim plg-field-desc">Detaches ${pluginName} from ${contourName || "this contour"}</span>
                        </div>
                        ${!confirmRemove
                            ? html`<button type="button" class="plg-btn-sm danger" onClick=${() => setConfirmRemove(true)}>Remove</button>`
                            : html`
                                <div class="plg2-btnrow">
                                    <button type="button" class="plg-btn-sm ghost" onClick=${() => setConfirmRemove(false)}>Cancel</button>
                                    <button type="button" class="plg-btn-sm danger" disabled=${busy} onClick=${removeInstance}>Confirm remove</button>
                                </div>
                            `}
                    </div>
                </div>

                ${dirtyCount > 0 && html`
                    <div key="savebar" class="plg-save-bar" data-settings-dirty="true">
                        <span class="plg-dim">${dirtyCount} unsaved ${dirtyCount === 1 ? "change" : "changes"}</span>
                        <div class="plg2-btnrow">
                            <button type="button" class="plg-btn-sm ghost" onClick=${discard}>Discard</button>
                            <button type="button" class="plg-btn-sm primary" data-settings-save="true" disabled=${busy} onClick=${save}>
                                ${busy ? "Saving…" : "Save"}
                            </button>
                        </div>
                    </div>
                `}
            `}
        </section>
    `;
}
