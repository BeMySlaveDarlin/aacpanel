// The settings page of a contour: its groups in order first, then the Who
// works here summary roster, agent tabs with unified 8-row settings card,
// Session life, accounts, host paths & journal, and deletion of an empty
// contour. Accounts and launch
// parameters share one draft and one Save bar.
import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { useWide } from "../../ui/wide.js";
import { BackHead, useBackClose } from "../../ui/back.js";
import { Icon } from "../../ui/icons.js";
import { useAction } from "../../actions/gate.js";
import { PERSONAL } from "../../contour.js";
import { plural } from "../../format.js";
import {
    bind, body, bound, count, emptyDraft, field, fieldOf, label, overlay, own, ownCount, pins, put, saveWhen,
    storedOwnCount, touched, valueOf,
} from "./draft.js";
import { ModelPopover, ModelSheet, catalogRows, traitOf } from "./controls.js";
import { paramOf, useSchema } from "./schema.js";
import { authState } from "./pick.js";
import { hooksWarning } from "./page.js";
import { effortOffer, pickList, useAgentModels } from "./codex.js";
import { ContourAccounts } from "./accounts.js";
import { ContourRules, rulesSummary } from "./rules.js";
import { bridgeless, useAccountsOn } from "../../accounts.js";
import {
    AgentSettingsCard, AgentTabs, AgentsSection, Bar, DragRows, HeaderSubline, Layer, LeaveSheet, Section, SessionLife,
    WhoWorksHere, launchAsk, modelHolds, problemOf, useAgentTab, useDraft, usePreview,
} from "./kit.js";

// The button says what the confirmation sheet will say: profile.remove.
const DELETE = "Delete profile";

const ACCOUNT_KEYS = ["model", "effort", "permissionMode"];

// accountLayer returns what a contour's projects start with where the contour
// says nothing either: the account's settings, the panel's own default, or
// the agent's default.
export function accountLayer(params, contour) {
    const account = contour.account || {};
    return params.map((p) => {
        if (ACCOUNT_KEYS.includes(p.key) && account[p.key] !== undefined) {
            return { key: p.key, value: account[p.key], layer: "account" };
        }
        if (p.default !== null && p.default !== undefined) return { key: p.key, value: p.default, layer: "panel" };
        return { key: p.key, value: null, layer: "claude" };
    });
}

export function projectsOf(contour) {
    return (contour.groups || []).flatMap((g) => g.projects || []);
}

function has(launch, key) {
    return Boolean(launch) && Object.prototype.hasOwnProperty.call(launch, key);
}

// raises returns the values most of a contour's projects store the same.
export function raises(params, contour, effective) {
    const projects = projectsOf(contour);
    const out = [];
    for (const param of params) {
        const tally = new Map();
        for (const p of projects) {
            if (!has(p.launch, param.key)) continue;
            const key = JSON.stringify(p.launch[param.key]);
            tally.set(key, (tally.get(key) || 0) + 1);
        }
        let best = null;
        for (const [key, n] of tally) if (!best || n > best.n) best = { key, n };
        if (!best || best.n < 3 || best.n * 2 <= projects.length) continue;
        const value = JSON.parse(best.key);
        if (JSON.stringify(valueOf(effective, param.key).value) === best.key) continue;
        out.push({
            key: param.key,
            value,
            text: `${param.label} is ${label(param, value)} in ${best.n} of ${projects.length} projects — make it this contour's default?`,
        });
    }
    return out;
}

// copies returns the values the contour stores that some of its projects
// still store the same themselves (skipping groups that override the key).
export function copies(params, contour) {
    const ownLaunch = contour.launch || {};
    const out = [];
    for (const param of params) {
        if (!has(ownLaunch, param.key)) continue;
        const same = (contour.groups || [])
            .filter((g) => !has(g.launch, param.key))
            .flatMap((g) => g.projects || [])
            .filter((p) => has(p.launch, param.key)
                && JSON.stringify(p.launch[param.key]) === JSON.stringify(ownLaunch[param.key]));
        if (same.length === 0) continue;
        out.push({
            key: param.key,
            label: `${param.label} ${label(param, ownLaunch[param.key])}`,
            names: same.map((p) => p.name),
            text: `${same.length} ${plural(same.length, "project", "projects")} still ${same.length === 1 ? "stores" : "store"} ${param.label} ${label(param, ownLaunch[param.key])} ${same.length === 1 ? "itself" : "themselves"} — remove the copies?`,
        });
    }
    return out;
}

// followers says, for a change of the contour's value, how many of its
// projects inherit it and how many keep their own or their group's override.
export function followers(contour, key) {
    const groups = contour.groups || [];
    const projects = projectsOf(contour);
    if (projects.length === 0) return "no projects yet: new ones get it";
    let overridden = 0;
    for (const g of groups) {
        const groupHas = has(g.launch, key);
        for (const p of g.projects || []) {
            if (groupHas || has(p.launch, key)) overridden += 1;
        }
    }
    const follow = projects.length - overridden;
    return `${follow} of ${projects.length} ${plural(projects.length, "project", "projects")} follow it`
        + (overridden > 0 ? ` · ${overridden} ${overridden === 1 ? "sets its" : "set their"} own and ${overridden === 1 ? "stays" : "stay"}` : "");
}

function absolute(path) {
    return path.startsWith("/") && !path.split("/").includes("..");
}

function fieldIssues(draft, contour) {
    const out = [];
    const name = String(fieldOf(draft, contour, "name") || "").trim();
    const dir = String(fieldOf(draft, contour, "configDir") || "").trim();
    const prefix = String(fieldOf(draft, contour, "prefix") || "").trim();
    const bin = String(fieldOf(draft, contour, "claudeBin") || "").trim();
    if (!name) out.push({ key: "name", why: "without a name a contour cannot be told from its neighbour" });
    if (dir && !absolute(dir)) out.push({ key: "configDir", why: "the config directory has to be an absolute path" });
    if (prefix && !absolute(prefix)) out.push({ key: "prefix", why: "the path prefix has to be an absolute path" });
    if (bin && !absolute(bin)) out.push({ key: "claudeBin", why: "the path to claude has to be absolute: a relative one is picked by PATH" });
    return out;
}

function Files({ contour, draft, catalog, setField }) {
    const auth = authState(contour);
    const account = contour.account || {};
    const defaults = ACCOUNT_KEYS.map((k) => account[k]).filter(Boolean);
    const models = new Set(catalogRows(catalog).map((row) => row.id)).size;
    const warn = hooksWarning(contour);
    const routed = Boolean(contour.route);
    const locked = contour.name === PERSONAL;
    const fieldRow = (name, title, placeholder, help) => html`
        <label class="pffield">
            <span class="pflabel">${title} ${touched(draft, name) && html`<span class="pzdraft">not saved</span>`}</span>
            <input class="search" spellcheck=${false} placeholder=${placeholder}
                   value=${fieldOf(draft, contour, name) || ""} onInput=${(e) => setField(name, e.target.value)} />
            <span class="pfhelp">${help}</span>
        </label>
    `;
    return html`
        <div class="pzexpand">
            <label class="pffield">
                <span class="pflabel">Name ${touched(draft, "name") && html`<span class="pzdraft">not saved</span>`}</span>
                <input class="search" spellcheck=${false} disabled=${locked}
                       value=${fieldOf(draft, contour, "name") || ""} onInput=${(e) => setField("name", e.target.value)} />
                <span class="pfhelp">${locked
                    ? `the personal contour is called ${PERSONAL}: by that name the panel and the collector find its directory`
                    : "unique across the machine: it is how the contour is recognised"}</span>
            </label>
            <div class="pfprops pzfacts">
                <div class="kv"><span class="k">authorization</span><span class="v"><span class=${`dot ${auth.dot}`}></span> ${auth.text}</span></div>
                <div class="kv"><span class="k">account defaults</span><span class="v">${defaults.length > 0
                    ? defaults.join(" · ") : html`<span class="pfnone">the settings of the account were not read</span>`}</span></div>
                <div class="kv"><span class="k">model catalogue</span><span class="v">${models > 0
                    ? `${models} ${plural(models, "model", "models")}` : html`<span class="pfnone">none until a session runs on the stream — aliases only</span>`}</span></div>
                ${routed && html`
                    <div class="kv"><span class="k">config directory</span><span class="v pfpath">${contour.configDir || html`<span class="pfnone">none — its accounts alone</span>`}</span></div>
                    <div class="kv"><span class="k">routed by</span><span class="v pfpath">${contour.route.prefix === "*" ? "every directory no other contour takes" : contour.route.prefix}</span></div>
                    <div class="kv"><span class="k">claude at</span><span class="v pfpath">${contour.claudeBin || html`<span class="pfnone">what the launcher finds</span>`}</span></div>
                `}
            </div>
            ${warn && html`<p class="pfhelp warn">${warn}</p>`}
            ${routed
                ? html`<p class="pfhelp">${"the account and its files are the host's: the router's registry holds them, and a session "
                    + `started ${contour.route.prefix === "*" ? "in a directory no other contour takes" : `under ${contour.route.prefix}`} `
                    + "goes into this account whatever the map says — they are changed on the host, not here"}</p>`
                : html`
                    ${fieldRow("configDir", "Config directory", "none — its accounts alone", String(fieldOf(draft, contour, "configDir") || "").trim()
                        ? "the token, the settings and the conversation archive of this contour live there"
                        : "empty — the contour has no directory of its own: its sessions start only on the accounts bound to them")}
                    ${fieldRow("prefix", "Path prefix", "/srv/proj", "the wrapper picks the contour by it for the directory it was called from")}
                    ${fieldRow("claudeBin", "What to launch with", "/usr/local/bin/claude", String(fieldOf(draft, contour, "claudeBin") || "").trim()
                        ? "the host checks the file at launch: the service lives in a container and does not see the files of the machine"
                        : "empty — the launcher looks for claude itself: AACP_CLAUDE first, then the wrapper from the delivery, then the "
                            + "first claude in PATH; the last one brings the session up in the personal account, whatever the contour is")}
                `}
        </div>
    `;
}

export function ContourSettings({ contour, catalog, order, onClose, onDone, onRemove, onForm, onJournal, onDirty }) {
    const { schema, error } = useSchema();
    const run = useAction();
    const [picking, setPicking] = useState("");
    const [filesOpen, setFilesOpen] = useState(false);
    const [busy, setBusy] = useState(false);
    const [conflict, setConflict] = useState("");
    const { draft, setDraft, leaving, setLeaving, leave, hold, topRef } = useDraft(onClose, picking !== "", onDirty);
    topRef.current = useBackClose(true, onClose, hold).isTop;
    const wide = useWide();
    const accountsOn = useAccountsOn();
    const preview = usePreview("contour", contour.id, JSON.stringify(contour.launch || {}), launchAsk(draft));
    const changes = count(draft);
    const [tab, setTab] = useAgentTab(own(draft, contour, "agent") || "claude", contour.id);
    const models = useAgentModels(tab);
    const groups = (contour.groups || []).filter((g) => g && g.id);
    const baseOrder = groups.map((g) => g.id);
    const groupOrder = fieldOf(draft, { order: baseOrder }, "order") || baseOrder;

    const auth = authState(contour);
    const projects = projectsOf(contour);
    const title = fieldOf(draft, contour, "name") || contour.name;
    const crumb = `${auth.text} · ${projects.length} ${plural(projects.length, "project", "projects")}`;
    const customCount = ownCount(draft, contour, accountsOn);

    const head = html`
        <${BackHead} back onBack=${leave} label="back">
            <h2>${title}</h2>
            <${HeaderSubline} crumb=${crumb} ownCount=${customCount} />
        <//>
    `;
    if (!schema) return html`<div class="pzshell">${head}<p class=${error ? "hint crit" : "empty"}>${error || "Loading…"}</p></div>`;

    const params = schema.params || [];
    const below = accountLayer(params, contour);
    const effective = (preview && preview.effective) || overlay(contour.effective, draft, below, "contour");
    const model = valueOf(effective, "model");
    const trait = traitOf(schema.traits, catalog, model.value);

    const set = (key, value) => {
        setConflict("");
        setDraft((d) => put(d, contour, key, value));
    };
    const setBind = (agent, accountId) => {
        setConflict("");
        setDraft((d) => bind(d, contour, agent, accountId));
    };
    const setField = (name, value) => {
        setConflict("");
        setDraft((d) => field(d, contour, name, value));
    };
    const setOrder = (ids) => setDraft((d) => field(d, { order: baseOrder }, "order", ids));
    const effOf = (key) => ({ ...valueOf(effective, key), below: valueOf(below, key) });

    const { blocked, strikes } = modelHolds({ schema, draft, owner: contour, effective, trait, model });
    const fields = fieldIssues(draft, contour);
    const problem = conflict ? { text: conflict, exit: null }
        : problemOf({ draft, params, preview, blocked, fields });

    const draftedContour = {
        ...contour,
        bindings: { ...(contour.bindings || {}), claude: bound(draft, contour, "claude") },
    };
    const offOf = { remoteControl: bridgeless(accountsOn, draftedContour) };

    const runExit = () => {
        if (!problem || !problem.exit) return;
        if (problem.exit.run) setDraft((d) => problem.exit.run(d));
        else set(problem.exit.remove, null);
    };

    const save = async () => {
        if (problem || count(draft) === 0) return false;
        setBusy(true);
        const { order: ids, ...patch } = body(draft);
        const name = String(fieldOf(draft, contour, "name") || contour.name).trim();
        let result = { ok: true, data: null };
        if (Object.keys(patch).length > 0) {
            const weighty = ["configDir", "prefix", "claudeBin"].some((k) => k in patch);
            result = await run(weighty ? "profile.edit" : "profile.save", name, { id: contour.id, fields: patch });
        }
        if (result && result.ok && ids) {
            result = await run("group.reorder", name, { profileId: contour.id, ids });
        }
        setBusy(false);
        if (!result || !result.ok) {
            if (result && result.status === 409) setConflict(result.error);
            return false;
        }
        onDone(result.data);
        setDraft(emptyDraft());
        return true;
    };

    const unpin = async (copy) => {
        const result = await run("profile.unpin", contour.name, {
            id: contour.id, key: copy.key, label: copy.label, names: copy.names,
        });
        if (result && result.ok) onDone(result.data);
    };

    const pickerOf = (key) => ({
        param: paramOf(schema, key),
        eff: effOf(key),
        mine: own(draft, contour, key),
        catalog,
        contour: contour.name,
        ...pickList(key, models),
        onPick: (value) => set(key, value),
        onClose: () => setPicking(""),
        bar: bar(),
    });
    const modelPicker = (key) => html`<${ModelPopover} open=${picking === key} ...${pickerOf(key)} />`;
    const when = saveWhen(draft, params, effective);
    const bar = () => html`<${Bar} changes=${changes} when=${when} problem=${problem} busy=${busy}
        onSave=${save} onDiscard=${() => { setConflict(""); setDraft(emptyDraft()); }} onExit=${runExit} />`;

    const offer = effortOffer(tab, models, effective);
    const raised = raises(params, contour, effective);
    const copied = copies(params, contour).filter((c) => !touched(draft, c.key));
    const pinned = pins(params, draft, contour, below);
    const empty = groups.length === 0;
    const filesHasTouch = ["name", "configDir", "prefix", "claudeBin"].some((k) => touched(draft, k)) || fields.length > 0;
    const showFiles = filesOpen || filesHasTouch;
    const routeSummary = contour.route
        ? (contour.route.prefix === "*" ? "All remaining paths" : contour.route.prefix)
        : (contour.prefix || contour.configDir || "Paths");
    const signedAccounts = (contour.accounts || []).length;

    return html`
        <div class="pzshell">
            ${head}

            <${Section} kind="groups" title="Groups" meta=${`${groups.length} ${plural(groups.length, "group", "groups")}`}
                    unsaved=${touched(draft, "order")}>
                <div class="pzcard">
                    ${groups.length === 0 && html`
                        <div class="pzrow"><span class="pzhelp">No groups yet: a group holds projects and their shared launch defaults.</span></div>
                    `}
                    ${groups.length > 0 && html`
                        <${DragRows}
                            items=${groups}
                            order=${groupOrder}
                            onOrder=${setOrder}
                            name=${(g) => `group ${g.name}`}
                            row=${(g) => {
                                const custom = storedOwnCount(g, accountsOn);
                                const n = (g.projects || []).length;
                                return html`
                                    <button class="pzgroupmain" type="button" onClick=${() => onForm({ kind: "group", mode: "edit", profile: contour, group: g })}>
                                        <span class="pzgroupname">${g.name}</span>
                                        ${custom > 0 && html`<span class="pzitemcustom">${custom} custom</span>`}
                                        <span class="pzitemsub">${n} ${plural(n, "project", "projects")}</span>
                                        <span class="chev">${Icon.chevron()}</span>
                                    </button>
                                `;
                            }}
                        />
                    `}
                    <div class="pzaddrow pzgroupfoot">
                        ${touched(draft, "order") && html`<span class="pzdraft">order not saved</span>`}
                        <button class="pzaddbtn" type="button" onClick=${() => onForm({ kind: "group", mode: "add", profile: contour })}>
                            ${Icon.plus()}Group
                        </button>
                    </div>
                </div>
            <//>

            ${(raised.length > 0 || copied.length > 0 || pinned.length > 0) && html`
                <div class="pzhints">
                    ${raised.map((h) => html`
                        <div class="pzhint" key=${`raise-${h.key}`}>
                            <span>${h.text}</span>
                            <button class="btn" type="button" onClick=${() => set(h.key, h.value)}>Make it the default</button>
                        </div>
                    `)}
                    ${copied.map((c) => html`
                        <div class="pzhint" key=${`copy-${c.key}`}>
                            <span>${c.text}</span>
                            <button class="btn" type="button" onClick=${() => unpin(c)}>Remove the copies</button>
                        </div>
                    `)}
                    ${pinned.map((h) => html`
                        <div class="pzhint" key=${`pin-${h.key}`}>
                            <span>${h.text}</span>
                            <button class="btn" type="button" onClick=${() => set(h.key, null)}>Remove</button>
                        </div>
                    `)}
                </div>
            `}

            <${WhoWorksHere}
                place="contour"
                draft=${draft}
                owner=${contour}
                contour=${contour}
                group=${null}
                schema=${schema}
                effective=${effective}
                below=${below}
                catalog=${catalog}
                models=${models}
                accountsOn=${accountsOn}
                onDefault=${(id) => set("agent", id)}
                onResetDefault=${() => set("agent", null)}
            />

            <${AgentsSection} draft=${draft}>
                <${AgentTabs} open=${tab} onOpen=${setTab} draft=${draft} />
                <${AgentSettingsCard}
                    place="contour"
                    agentId=${tab}
                    schema=${schema}
                    draft=${draft}
                    owner=${contour}
                    contour=${contour}
                    group=${null}
                    effective=${effective}
                    below=${below}
                    catalog=${catalog}
                    models=${models}
                    trait=${trait}
                    model=${model}
                    strikes=${strikes}
                    offer=${offer}
                    accountsOn=${accountsOn}
                    wide=${wide}
                    offOf=${offOf}
                    line=${null}
                    followersOf=${(key) => followers(contour, key)}
                    onSet=${set}
                    onBind=${setBind}
                    onModel=${(key) => setPicking(key)}
                    picker=${modelPicker}
                    preview=${preview}
                />
            <//>

            <${SessionLife}
                place="contour"
                schema=${schema}
                draft=${draft}
                owner=${contour}
                effective=${effective}
                below=${below}
                tab=${tab}
                groupName=""
                followersOf=${(key) => followers(contour, key)}
                onSet=${set}
            />

            <${Section} kind="rules" title="Contour rules" meta=${rulesSummary(contour)}>
                <div class="pzcard">
                    <${ContourRules} contour=${contour} onDone=${onDone} />
                </div>
            <//>

            ${accountsOn && html`
                <${Section} kind="accounts" title="Accounts"
                        meta=${contour.name !== PERSONAL && `${signedAccounts} ${plural(signedAccounts, "account", "accounts")}`}>
                    <div class="pzcard">
                        <${ContourAccounts} contour=${contour} onDone=${onDone} />
                    </div>
                <//>
            `}

            <${Section} kind="host" title="Host & map" unsaved=${filesHasTouch}>
                <div class="pzcard">
                    <div class=${`pzrow${showFiles ? " expanded" : " inline"}`} data-key="paths">
                        <div class="pzdischead">
                            <span class="pzlblwrap">
                                <span class="pzname">Paths & routing</span>
                                ${filesHasTouch && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                            </span>
                            <button class="pzlinkbtn" type="button" aria-expanded=${showFiles ? "true" : "false"}
                                    onClick=${() => setFilesOpen(!showFiles)}>
                                <span class="pzlinkval">
                                    <span class="pzmono">${routeSummary}</span>
                                    <span class=${`chev${showFiles ? " down" : ""}`}>${Icon.chevron()}</span>
                                </span>
                            </button>
                        </div>
                        ${showFiles && html`<${Files} contour=${contour} draft=${draft} catalog=${catalog} setField=${setField} />`}
                    </div>

                    <div class="pzrow inline">
                        <span class="pzname">Map journal</span>
                        <div class="pzrowright">
                            <button class="pzlinkbtn pzjournal" type="button" onClick=${onJournal}>
                                <span class="pzlinkval dim">
                                    <span>History</span>
                                    <span class="chev">${Icon.chevron()}</span>
                                </span>
                            </button>
                        </div>
                    </div>

                    ${order && html`
                        <div class="pzrow inline">
                            <span class="pzname">Order among contours</span>
                            <div class="pzrowright">
                                <span class="pzitemsub">${order.index + 1} of ${order.total}</span>
                                <button class="btn" type="button" disabled=${order.index === 0} onClick=${() => order.move("up")}>Up</button>
                                <button class="btn" type="button" disabled=${order.index === order.total - 1}
                                        onClick=${() => order.move("down")}>Down</button>
                            </div>
                        </div>
                    `}
                </div>
            <//>

            <div class="pzdanger">
                <div class="pzdangertext">
                    <span class="pzdangertitle">Delete contour</span>
                    <span class="pzdangersub">${contour.name === PERSONAL
                        ? "The personal contour stays: the panel finds its account by it"
                        : empty
                            ? "Removes from map; account, directory and token stay on the host"
                            : `Empty its ${groups.length} ${plural(groups.length, "group", "groups")} first`}</span>
                </div>
                <button class="pzdangerbtn" type="button" disabled=${!empty || contour.name === PERSONAL} onClick=${async () => {
                    const result = await onRemove({ kind: "profile", profile: contour });
                    if (result && result.ok) onClose();
                }}>${DELETE}</button>
            </div>

            ${bar()}

            ${!wide && html`<${ModelSheet} open=${picking !== ""} ...${pickerOf(picking || "model")} />`}

            <${LeaveSheet}
                open=${leaving}
                changes=${changes}
                problem=${problem}
                busy=${busy}
                onStay=${() => setLeaving(false)}
                onDiscard=${() => { setLeaving(false); onClose(); }}
                onSave=${async () => {
                    if (await save()) {
                        setLeaving(false);
                        onClose();
                    }
                }}
            />
        </div>
    `;
}

export function ContourLayer(props) {
    return html`<${Layer} label=${props.contour.name} onClose=${props.onClose}><${ContourSettings} ...${props} /><//>`;
}
