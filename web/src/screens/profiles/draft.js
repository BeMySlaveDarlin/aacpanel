// The draft of a place's settings (contour, group or project): fields, launch
// parameters and account bindings edited since the page opened. Save sends
// only what changed, and putting a value back to what is stored takes it out
// of the draft. A launch key set to null removes the place's own value; a
// binding set to 0 removes the place's own account binding.

const EMPTY = {};

export function emptyDraft() {
    return { fields: {}, launch: {}, bindings: {} };
}

function same(a, b) {
    return JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
}

function stored(owner, key) {
    const launch = (owner && owner.launch) || EMPTY;
    return Object.prototype.hasOwnProperty.call(launch, key) ? launch[key] : null;
}

function storedBinding(owner, agent) {
    const bindings = (owner && owner.bindings) || EMPTY;
    return Number(bindings[agent] || 0);
}

// put returns the draft with a launch key changed: null removes the owner's
// own value, and a value equal to the stored one takes the key out of the draft.
export function put(draft, owner, key, value) {
    const launch = { ...draft.launch };
    if (same(value, stored(owner, key))) delete launch[key];
    else launch[key] = value;
    return { ...draft, launch };
}

// bind returns the draft with an agent's account binding changed: 0 removes
// the owner's own binding so the place inherits from above.
export function bind(draft, owner, agent, accountId) {
    const bindings = { ...(draft.bindings || EMPTY) };
    const id = accountId ? Number(accountId) : 0;
    if (id === storedBinding(owner, agent)) delete bindings[agent];
    else bindings[agent] = id;
    return { ...draft, bindings };
}

// bound returns the owner's own account binding for an agent as the draft
// leaves it: 0 where the owner binds none.
export function bound(draft, owner, agent) {
    const bindings = (draft && draft.bindings) || EMPTY;
    if (agent in bindings) return bindings[agent];
    return storedBinding(owner, agent);
}

// field returns the draft with an entity field changed.
export function field(draft, owner, name, value) {
    const fields = { ...draft.fields };
    const was = owner ? owner[name] : undefined;
    if (same(value, was ?? (name === "groupId" ? null : ""))) delete fields[name];
    else fields[name] = value;
    return { ...draft, fields };
}

// revert takes a key, field or binding out of the draft.
export function revert(draft, key) {
    const fields = { ...draft.fields };
    const launch = { ...draft.launch };
    const bindings = { ...(draft.bindings || EMPTY) };
    delete fields[key];
    delete launch[key];
    delete bindings[key];
    return { fields, launch, bindings };
}

// resetAll clears every own launch override and, when accounts are enabled,
// every own account binding of the owner in the draft.
export function resetAll(draft, owner, accountsOn) {
    let next = draft;
    const launchKeys = new Set([
        ...Object.keys((owner && owner.launch) || EMPTY),
        ...Object.keys(draft.launch || EMPTY),
    ]);
    for (const key of launchKeys) next = put(next, owner, key, null);
    if (accountsOn) {
        const agents = new Set([
            ...Object.keys((owner && owner.bindings) || EMPTY),
            ...Object.keys((draft && draft.bindings) || EMPTY),
        ]);
        for (const agent of agents) next = bind(next, owner, agent, 0);
    }
    return next;
}

// ownCount counts how many launch keys and, when accounts are enabled, account
// bindings are currently overridden on the owner with the draft applied.
export function ownCount(draft, owner, accountsOn) {
    const launchKeys = new Set([
        ...Object.keys((owner && owner.launch) || EMPTY),
        ...Object.keys((draft && draft.launch) || EMPTY),
    ]);
    let n = 0;
    for (const key of launchKeys) {
        if (own(draft, owner, key) !== null) n += 1;
    }
    if (accountsOn) {
        const agents = new Set([
            ...Object.keys((owner && owner.bindings) || EMPTY),
            ...Object.keys((draft && draft.bindings) || EMPTY),
        ]);
        for (const agent of agents) {
            if (bound(draft, owner, agent) > 0) n += 1;
        }
    }
    return n;
}

// storedOwnCount counts an entity's stored launch overrides and, when accounts
// are enabled, stored account bindings.
export function storedOwnCount(owner, accountsOn) {
    const launch = Object.keys((owner && owner.launch) || EMPTY).length;
    if (!accountsOn) return launch;
    const bindings = Object.values((owner && owner.bindings) || EMPTY).filter((id) => Number(id) > 0).length;
    return launch + bindings;
}

export function count(draft) {
    return Object.keys(draft.fields).length
        + Object.keys(draft.launch).length
        + Object.keys(draft.bindings || EMPTY).length;
}

// touched says whether a launch key or field is in the draft.
export function touched(draft, key) {
    return key in draft.launch || key in draft.fields;
}

// touchedBinding says whether an agent's account binding is in the draft.
export function touchedBinding(draft, agent) {
    return Boolean(draft && draft.bindings && agent in draft.bindings);
}

// own returns the owner's own value of a launch key as the draft leaves it:
// null where the owner says nothing of it.
export function own(draft, owner, key) {
    if (key in draft.launch) return draft.launch[key];
    return stored(owner, key);
}

// fieldOf returns an entity field as the draft leaves it.
export function fieldOf(draft, owner, name) {
    if (name in draft.fields) return draft.fields[name];
    return owner ? owner[name] : undefined;
}

// body returns what a Save sends: the fields changed, launch keys set or
// removed, and account bindings changed (null to unbind, id to bind).
export function body(draft) {
    const out = { ...draft.fields };
    const set = {};
    const unset = [];
    for (const [key, value] of Object.entries(draft.launch)) {
        if (value === null) unset.push(key);
        else set[key] = value;
    }
    if (Object.keys(set).length > 0) out.launchSet = set;
    if (unset.length > 0) out.launchUnset = unset;
    const binds = draft.bindings || EMPTY;
    if (Object.keys(binds).length > 0) {
        out.bindings = {};
        for (const [agent, id] of Object.entries(binds)) {
            out.bindings[agent] = id > 0 ? id : null;
        }
    }
    return out;
}

// weighty says whether a project Save needs its own sheet: a new directory
// leaves the conversations of the old one behind, a new group moves the project.
export function weighty(draft) {
    return "path" in draft.fields || "groupId" in draft.fields;
}

// valueOf returns an effective value of a key, as the service laid it.
export function valueOf(effective, key) {
    return (effective || []).find((v) => v.key === key) || { key, value: null, layer: "claude" };
}

// overlay returns the effective values the draft leads to while the service's
// preview answer is on its way: a key the draft sets belongs to layer, a key
// it removes falls back to belowEffective.
export function overlay(effective, draft, belowEffective, layer = "project") {
    const base = (effective && effective.length > 0 ? effective : belowEffective) || [];
    return base.map((v) => {
        if (!(v.key in draft.launch)) return v;
        const value = draft.launch[v.key];
        if (value === null) return valueOf(belowEffective, v.key);
        return { key: v.key, value, layer };
    });
}

const SOURCES = {
    account: "the account",
    contour: "the contour",
    group: "the group",
    panel: "the panel's default",
    project: "this project",
};

export function sourceOf(layer) {
    return SOURCES[layer] || "";
}

// label returns how a value reads on the page: the option's own label where
// the schema has one, on and off for a switch, the number with its unit.
export function label(param, value) {
    if (value === null || value === undefined) return "";
    if (param.kind === "bool") return value ? "On" : "Off";
    if (param.kind === "int") return `${value}${param.unit || ""}`;
    const option = (param.options || []).find((o) => o.value === value);
    if (option) return option.label;
    if (Array.isArray(value)) return value.join(" ");
    if (typeof value === "object") return Object.keys(value).join(", ");
    return String(value);
}

// outcome says what a parameter comes to where the owner says nothing of it:
// the value the layers below give with where it came from, or what the schema
// says an absent value leaves to.
export function outcome(param, eff) {
    if (eff.layer === "claude" || eff.value === null || eff.value === undefined) {
        return param.unset;
    }
    const text = param.kind === "text" && eff.value === "" ? "none" : label(param, eff.value);
    return `${text} — ${sourceOf(eff.layer)}`;
}

// liveOf returns when a running session takes a change of the parameter,
// where the session lives as the draft leaves it.
export function liveOf(param, transport) {
    const live = param.live || EMPTY;
    return live[transport || "tmux"] || "";
}

// saveWhen summarizes once for the Save bar when the drafted changes take
// effect, replacing per-row timing badges.
export function saveWhen(draft, params, effective) {
    const claudeTransport = valueOf(effective, "transport").value || "tmux";
    const codexTransport = valueOf(effective, "codexTransport").value || "daemon";
    let hasLive = false;
    let hasNext = false;
    for (const key of Object.keys(draft.launch || EMPTY)) {
        const param = (params || []).find((p) => p.key === key);
        if (!param) continue;
        const transport = param.agent === "codex"
            ? (codexTransport === "tmux" ? "tmux" : "stream")
            : claudeTransport;
        const timing = liveOf(param, transport);
        if (timing === "now") hasLive = true;
        else hasNext = true;
    }
    if (Object.keys(draft.bindings || EMPTY).length > 0) hasNext = true;
    for (const name of Object.keys(draft.fields || EMPTY)) {
        if (name !== "order" && name !== "name" && name !== "base") hasNext = true;
    }
    if (hasLive && hasNext) return "Live & next start";
    if (hasLive) return "Applies live";
    if (hasNext) return "Takes effect on next start";
    return count(draft) > 0 ? "Saved to the map" : "";
}

// pins returns the owner's own values that repeat what a lower layer would
// give anyway: pinned, they stop following changes down there.
export function pins(params, draft, owner, belowEffective) {
    const out = [];
    for (const param of params) {
        const mine = own(draft, owner, param.key);
        if (mine === null) continue;
        const below = valueOf(belowEffective, param.key);
        if (below.layer === "claude" || below.layer === "panel" || !same(mine, below.value)) continue;
        out.push({
            key: param.key,
            text: `${param.label} ${label(param, mine)} here is the same as ${sourceOf(below.layer)} — remove the pin?`,
        });
    }
    return out;
}

// exit returns the one press that takes a problem away: undoing the change
// when the draft made it, removing the owner's value when it was stored.
export function exit(draft, param, key) {
    const name = param ? param.label : key;
    if (touched(draft, key)) return { text: "Undo the change", run: (d) => revert(d, key) };
    return { text: `Remove ${name}`, remove: key };
}

// fieldProblems returns what in the project's own fields Save must not send.
export function fieldProblems(draft, project) {
    const out = [];
    const name = String(fieldOf(draft, project, "name") || "").trim();
    const path = String(fieldOf(draft, project, "path") || "").trim();
    if (!name) out.push({ key: "name", why: "without a caption the project cannot be found in the launch list" });
    if (!path) out.push({ key: "path", why: "the directory is required: the session is brought up in it" });
    else if (!path.startsWith("/") || path.split("/").includes("..")) {
        out.push({ key: "path", why: "the directory has to be an absolute path, without “..”" });
    }
    return out;
}

// tokens reads extra arguments typed into a field: a word each, split on
// spaces — there are no quotes and no escaping.
export function tokens(text) {
    return String(text || "").split(/\s+/).filter(Boolean);
}
