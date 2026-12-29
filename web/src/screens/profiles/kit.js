// Shared blocks of the contour, group and project settings screens:
// header with inheritance trail, sections that fold by their titles, Who
// works here roster, declarative agent tabs
// and unified 8-row agent settings card, Session life section, live draft
// preview, unified Save bar, leave guard, modal frame and drag reorder list.
import { createContext } from "preact";
import { useContext, useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { useScrimClose } from "../../ui/back.js";
import { Icon } from "../../ui/icons.js";
import { Sheet } from "../../ui/sheet.js";
import { LaunchLine } from "../../ui/launchline.js";
import { useWide } from "../../ui/wide.js";
import { plural } from "../../format.js";
import { inherited, peersOf } from "../../accounts.js";
import {
    body, bound, count, emptyDraft, exit, label, own, revert, sourceOf, touched, touchedBinding, valueOf,
} from "./draft.js";
import {
    AgentGlyph, ArgTokens, EffortScale, EnvRows, MetaAction, PermScale, ResetIcon, RowLabel, Segmented, Toggle,
    modelRows, struck,
} from "./controls.js";
import {
    LAUNCH_AGENTS, WHERE_STOPS, agentDescriptor, effortLabel, permShort, permStop, whereShort, whereStop,
} from "./agents.js";
import { paramOf } from "./schema.js";
import { hasModelList, pickList } from "./codex.js";
import { useFold } from "../sessions/folds.js";

const CAP_PRESETS = [50, 60, 70, 80, 90];

// SECTION_FOLDS keeps the kinds of settings sections the person folded.
const SECTION_FOLDS = "aacpanel.settings.folds";

// LIFE_KEYS are the settings Session life holds.
const LIFE_KEYS = [
    "contextCap", "autoRestart", "reviveAfterReboot", "reviveAtOnce", "parentQuestions", "parentQuestionWait", "claimDue",
    "intent", "restartIntent", "quick",
];

// Section is a titled section of a settings page that folds by its title.
// The fold is kept on the device by the kind of the section, not by the
// place: a section folded on one contour stands folded on every other. The
// title marks the section that holds unsaved edits, so a fold never hides
// one; tools stand in the title row beside the title and keep their own
// presses. The body stays mounted while folded and keeps its own state.
export function Section({ kind, title, meta, unsaved = false, tools, children }) {
    const [folded, toggle] = useFold(SECTION_FOLDS, kind);
    return html`
        <section class="pzsec" data-kind=${kind}>
            <div class="pzsechead">
                <button class="pzsecfold" type="button" aria-expanded=${folded ? "false" : "true"} onClick=${toggle}>
                    <span class="pzsectitle">${title}</span>
                    <span class="chev">${Icon.chevron()}</span>
                    ${unsaved && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                    ${meta && html`<span class="pzsecmeta">${meta}</span>`}
                </button>
                ${tools}
            </div>
            <div class="pzsecbody" hidden=${folded}>${children}</div>
        </section>
    `;
}

// AgentsSection is the agent tabs and the settings card of the open agent:
// its title marks an unsaved edit of any agent, not only of the open one.
export function AgentsSection({ draft, children }) {
    return html`
        <${Section} kind="agents" title="How they work" unsaved=${LAUNCH_AGENTS.some((ag) => agentUnsaved(ag, draft))}>
            ${children}
        <//>
    `;
}

// useAgentTab tracks which agent tab is open. It opens on the place's default
// agent and stays where the user switches it while editing the same place.
export function useAgentTab(initialAgent, ownerKey) {
    const [open, setOpen] = useState(initialAgent || "claude");
    const lastOwner = useRef(ownerKey);
    useEffect(() => {
        if (lastOwner.current !== ownerKey) {
            lastOwner.current = ownerKey;
            setOpen(initialAgent || "claude");
        }
    }, [ownerKey, initialAgent]);
    return [open, setOpen];
}

// usePreview asks the service what a draft would come to if it were saved:
// the effective values, what the launch would refuse and, for a project, the
// command. With nothing asked, the stored answer stands.
export function usePreview(kind, id, stamp, ask) {
    const [got, setGot] = useState(null);
    const key = ask ? JSON.stringify(ask) : "";
    const url = kind === "project"
        ? `/api/projects/${id}/preview`
        : kind === "group"
            ? `/api/groups/${id}/preview`
            : `/api/profiles/${id}/preview`;
    useEffect(() => {
        if (!ask) {
            setGot(null);
            return undefined;
        }
        const ctl = new AbortController();
        const timer = setTimeout(async () => {
            try {
                const response = await fetch(url, {
                    method: "POST",
                    credentials: "same-origin",
                    headers: { "Content-Type": "application/json" },
                    body: key,
                    signal: ctl.signal,
                });
                const text = await response.text();
                if (!response.ok) {
                    setGot({ error: text.trim() || `the server answered ${response.status}`, key });
                    return;
                }
                setGot({ ...JSON.parse(text), key });
            } catch (err) {
                if (err.name !== "AbortError") setGot({ error: "the preview did not come: the network is unavailable", key });
            }
        }, 180);
        return () => {
            clearTimeout(timer);
            ctl.abort();
        };
    }, [url, key, stamp]);
    return got && got.key === key ? got : null;
}

// launchAsk returns the launch keys of a draft for preview, along with any
// listed fields that influence preview resolution; null when nothing applies.
export function launchAsk(draft, fields = []) {
    const out = body(draft);
    const ask = {};
    if (out.launchSet) ask.launchSet = out.launchSet;
    if (out.launchUnset) ask.launchUnset = out.launchUnset;
    for (const name of fields) {
        if (name in out) ask[name] = out[name];
    }
    return Object.keys(ask).length > 0 ? ask : null;
}

// effectiveAccount resolves the active account binding and its inheritance
// source for one agent on a place.
function effectiveAccount({ place, agentId, draft, owner, contour, group }) {
    const peers = peersOf(contour, { agent: agentId });
    const nameOf = (id) => (peers.find((a) => a.id === id) || { name: `account ${id}` }).name;
    const ownId = bound(draft, owner, agentId);
    const above = inherited(place, agentId, contour, group);
    if (ownId > 0) {
        return {
            peers,
            value: ownId,
            name: nameOf(ownId),
            isOwn: true,
            fallback: above ? nameOf(above.id) : "Contour home",
            sourceLayer: place,
            sourceName: "",
        };
    }
    if (above) {
        return {
            peers,
            value: above.id,
            name: nameOf(above.id),
            isOwn: false,
            fallback: "",
            sourceLayer: above.from,
            sourceName: above.name,
        };
    }
    return {
        peers,
        value: 0,
        name: "",
        isOwn: false,
        fallback: "",
        sourceLayer: "none",
        sourceName: "Contour home",
    };
}

function modelDisplay(key, value, catalog, models) {
    if (!value) return { name: "Default", meta: "" };
    const picked = pickList(key, models);
    if (picked.rows) {
        const found = picked.rows.find((r) => r.value === value);
        return { name: found ? found.name : String(value), meta: "" };
    }
    const found = modelRows(catalog).find((r) => r.value === value);
    return { name: found ? found.name : String(value), meta: found ? found.meta || "" : "" };
}

function fallbackText(param, belowVal, agent, catalog, models) {
    if (!param) return "Default";
    const v = belowVal ? belowVal.value : null;
    if (param.key === "agent") return agentDescriptor(v || "claude").name;
    if (agent && param.key === agent.keys.model) {
        return v ? modelDisplay(param.key, v, catalog, models).name : "Default";
    }
    if (agent && param.key === agent.keys.effort) {
        return v ? effortLabel(v) : "Default";
    }
    if (agent && param.key === agent.keys.permissions) {
        if (!v) return agent.unsetPermLabel || "Default";
        const stop = permStop(agent, param, v);
        if (!stop) return String(v);
        return stop === "acceptEdits" ? "Accept edits" : permShort(agent, param, v);
    }
    if (agent && param.key === agent.keys.transport) {
        return whereShort(agent, v);
    }
    if (param.kind === "bool") return v ? "On" : "Off";
    if (param.kind === "int") return v != null ? `${v}${param.unit || ""}` : "Off";
    if (param.kind === "text") {
        if (v === null || v === undefined || v === "") return "None";
        if (param.key === "quick") {
            const lines = String(v).split("\n").map((l) => l.trim()).filter(Boolean);
            return `${lines.length} ${plural(lines.length, "phrase", "phrases")}`;
        }
        return String(v).slice(0, 20);
    }
    return v != null ? label(param, v) : "Default";
}

function quickLines(text) {
    if (!text) return [];
    return String(text).split("\n").map((l) => l.trim()).filter(Boolean);
}

// HeaderSubline renders the breadcrumb, override count and Reset all action
// inside a page's BackHead.
export function HeaderSubline({ crumb, ownCount, onResetAll }) {
    return html`
        <div class="pzsubline">
            <span class="pzcrumb">${crumb}</span>
            ${ownCount > 0 && html`
                <span>·</span>
                <span class="pzcustomcount">${ownCount} set here</span>
                ${onResetAll && html`<button class="pzresetall" type="button" onClick=${onResetAll}>Reset all</button>`}
            `}
        </div>
    `;
}

// WhoWorksHere renders the top summary roster: one row/column per agent with
// its Default selector and one-line effective summary. Clicking a card does
// not switch agent tabs; the tabs below control the active settings card.
export function WhoWorksHere({
    place, draft, owner, contour, group, schema, effective, below, catalog, models, accountsOn, onDefault, onResetDefault,
}) {
    const defEff = valueOf(effective, "agent");
    const defBelow = valueOf(below, "agent");
    const defValue = defEff.value || "claude";
    const defOwn = own(draft, owner, "agent") !== null;
    const defUnsaved = touched(draft, "agent");
    const groupName = (group && group.name) || "";
    const agentParam = paramOf(schema, "agent");

    return html`
        <${Section} kind="who" title="Who works here" unsaved=${defUnsaved} tools=${html`
            <${MetaAction}
                isOwn=${defOwn}
                fallback=${fallbackText(agentParam, defBelow, agentDescriptor("claude"), catalog, models)}
                sourceLayer=${defEff.layer}
                sourceName=${groupName}
                place=${place}
                onReset=${onResetDefault}
                label="Default agent"
            />
        `}>
            <div class="pzroster" style=${`--pz-agents:${LAUNCH_AGENTS.length}`}>
                ${LAUNCH_AGENTS.map((ag) => {
                    const isDef = defValue === ag.id;
                    const acc = accountsOn
                        ? effectiveAccount({ place, agentId: ag.id, draft, owner, contour, group })
                        : null;
                    const modelVal = valueOf(effective, ag.keys.model).value;
                    const modelWord = modelDisplay(ag.keys.model, modelVal, catalog, models).name;
                    const effortVal = valueOf(effective, ag.keys.effort).value;
                    const effortWord = effortVal ? effortLabel(effortVal) : "";
                    const permParam = paramOf(schema, ag.keys.permissions);
                    const permVal = valueOf(effective, ag.keys.permissions).value;
                    const permWord = permShort(ag, permParam, permVal);
                    const whereVal = valueOf(effective, ag.keys.transport).value;
                    const whereWord = whereShort(ag, whereVal);
                    const parts = [modelWord, effortWord, permWord, whereWord].filter(Boolean);
                    return html`
                        <div class="pzrcard" key=${ag.id} data-agent=${ag.id}>
                            <div class="pzrtop">
                                <span class="pzagent"><${AgentGlyph} agent=${ag} />${ag.name}</span>
                                <button class="pzrdef" type="button"
                                        data-on=${isDef ? "1" : "0"}
                                        data-own=${isDef && defOwn ? "1" : "0"}
                                        aria-pressed=${isDef ? "true" : "false"}
                                        aria-label=${isDef ? `${ag.name} is default` : `Set ${ag.name} as default`}
                                        onClick=${() => !isDef && onDefault(ag.id)}>
                                    <span class="pzrdefdot"></span>${isDef ? "Default" : "Set default"}
                                </button>
                            </div>
                            <div class="pzrsum">
                                ${acc && acc.name && html`<b>${acc.name}</b><span class="pzsep">·</span>`}
                                ${parts.map((part, i) => html`${i > 0 && html`<span class="pzsep">·</span>`}${part}`)}
                            </div>
                        </div>
                    `;
                })}
            </div>
        <//>
    `;
}

function agentUnsaved(agent, draft) {
    if (touchedBinding(draft, agent.id)) return true;
    for (const key of Object.values(agent.keys)) {
        if (key && touched(draft, key)) return true;
    }
    return false;
}

// AgentTabs switches the active launchable agent card below the roster.
export function AgentTabs({ open, onOpen, draft }) {
    return html`
        <div class="pztabs" role="tablist" aria-label="agent">
            ${LAUNCH_AGENTS.map((ag) => html`
                <button key=${ag.id} class="pztab" type="button" role="tab"
                        aria-selected=${open === ag.id ? "true" : "false"}
                        onClick=${() => onOpen(ag.id)}>
                    <${AgentGlyph} agent=${ag} />
                    <span>${ag.name}</span>
                    ${agentUnsaved(ag, draft) && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                </button>
            `)}
        </div>
    `;
}

// AgentSettingsCard draws the identical 8-row settings skeleton for whichever
// agent descriptor is active under the tabs.
export function AgentSettingsCard({
    place, agentId, schema, draft, owner, contour, group, effective, below, catalog, models,
    trait, model, strikes, offer, accountsOn, wide, offOf, line, followersOf,
    onSet, onBind, onModel, picker, preview,
}) {
    const ag = agentDescriptor(agentId);
    const groupName = (group && group.name) || "";
    const [procOpen, setProcOpen] = useState(false);

    // Auto-open Process & env when the service flags a problem on env or args.
    const procProblem = Boolean(((preview && preview.problems) || []).some((p) => p.key === "env" || p.key === "args"));
    const showProc = procOpen || procProblem;

    const effOf = (key) => ({ ...valueOf(effective, key), below: valueOf(below, key) });
    const noteOf = (key) => (followersOf && touched(draft, key) ? followersOf(key) : "");

    // 1. Account binding (shown when host accounts layout is enabled and contour has accounts for this agent)
    const acc = accountsOn ? effectiveAccount({ place, agentId: ag.id, draft, owner, contour, group }) : null;
    const showAccount = Boolean(acc && acc.peers.length > 0);

    // 2. Model
    const modelKey = ag.keys.model;
    const modelParam = paramOf(schema, modelKey);
    const modelEff = effOf(modelKey);
    const modelOwn = own(draft, owner, modelKey) !== null;
    const modelView = modelDisplay(modelKey, modelEff.value, catalog, models);

    // 3. Effort
    const effortKey = ag.keys.effort;
    const effortParam = paramOf(schema, effortKey);
    const effortEff = effOf(effortKey);
    const effortOwn = own(draft, owner, effortKey) !== null;
    const listed = hasModelList(ag.id);
    const effortOffers = listed && offer && offer.efforts && offer.efforts.length > 0
        ? offer.efforts
        : (effortParam && effortParam.options ? effortParam.options.map((o) => o.value) : []);
    const effortStrike = listed ? (offer ? offer.strike : "") : (strikes ? strikes[effortKey] : "");
    const effortWhy = effortKey === "effort" && effortParam
        ? (v) => struck(effortParam, v, trait, model.value)
        : listed && offer && Array.isArray(offer.efforts) && offer.efforts.length === 0
            ? () => offer.noEffort || ""
            : null;

    // 4. Permissions
    const permKey = ag.keys.permissions;
    const permParam = paramOf(schema, permKey);
    const permEff = effOf(permKey);
    const permMine = own(draft, owner, permKey);
    const permOwn = permMine !== null;
    const permRaw = permMine !== null ? permMine : permEff.value;
    const permHeld = permParam && (permParam.held || []).includes(permRaw) ? permRaw : "";
    const permVal = permStop(ag, permParam, permRaw);
    const permStrike = strikes ? strikes[permKey] : "";
    const permWhy = permKey === "permissionMode" && permParam
        ? (stopId) => struck(permParam, ag.permToStored[stopId], trait, model.value)
        : null;
    const onUseScale = () => {
        const belowVal = permEff.below ? permEff.below.value : null;
        const belowHeld = permParam && (permParam.held || []).includes(belowVal);
        if (permOwn && !belowHeld) onSet(permKey, null);
        else onSet(permKey, ag.permToStored.ask);
    };

    // 5. Where it lives
    const whereKey = ag.keys.transport;
    const whereParam = paramOf(schema, whereKey);
    const whereEff = effOf(whereKey);
    const whereOwn = own(draft, owner, whereKey) !== null;
    const whereVal = whereStop(ag, whereEff.value);

    // 6. Panel tools (shared across agents via the same key)
    const toolsParam = paramOf(schema, "panelTools");
    const toolsEff = effOf("panelTools");
    const toolsOwn = own(draft, owner, "panelTools") !== null;
    const toolsVal = toolsEff.value !== false;
    const toggleBool = (key, current, isOwnFlag, belowEff) => {
        const next = !current;
        const belowBool = key === "panelTools" || key === "reviveAfterReboot" || key === "parentQuestions"
            ? belowEff.value !== false
            : Boolean(belowEff.value);
        onSet(key, isOwnFlag && next === belowBool ? null : next);
    };

    // 7. Remote Control
    const rcKey = ag.keys.remoteControl;
    const rcParam = ag.supportsRemoteControl ? paramOf(schema, rcKey) : null;
    const rcEff = ag.supportsRemoteControl ? effOf(rcKey) : null;
    const rcOwn = ag.supportsRemoteControl && own(draft, owner, rcKey) !== null;
    const rcTransportOff = Boolean(ag.remoteControlOnlyIn && whereVal !== ag.remoteControlOnlyIn);
    const rcOff = !ag.supportsRemoteControl
        ? ag.remoteNote
        : rcTransportOff
            ? ag.remoteNote
            : ag.id === "claude"
                ? (offOf && offOf.remoteControl) || ""
                : "";
    const rcVal = Boolean(rcEff && rcEff.value);

    // 8. Process & env
    const envParam = ag.supportsProcessEnv ? paramOf(schema, ag.keys.env) : null;
    const argsParam = ag.supportsProcessEnv ? paramOf(schema, ag.keys.args) : null;
    const envEff = ag.supportsProcessEnv ? effOf(ag.keys.env) : null;
    const argsEff = ag.supportsProcessEnv ? effOf(ag.keys.args) : null;
    const envMine = ag.supportsProcessEnv ? own(draft, owner, ag.keys.env) : null;
    const argsMine = ag.supportsProcessEnv ? own(draft, owner, ag.keys.args) : null;
    const procOwn = envMine !== null || argsMine !== null;
    const procUnsaved = ag.supportsProcessEnv && (touched(draft, ag.keys.env) || touched(draft, ag.keys.args));
    const envCount = envEff && envEff.value && typeof envEff.value === "object" ? Object.keys(envEff.value).length : 0;
    const argsCount = argsEff && Array.isArray(argsEff.value) ? argsEff.value.length : 0;
    const procParts = [
        envCount > 0 ? `${envCount} ${plural(envCount, "var", "vars")}` : "",
        argsCount > 0 ? `${argsCount} ${plural(argsCount, "arg", "args")}` : "",
    ].filter(Boolean);
    const procSummary = procParts.length > 0 ? procParts.join(" · ") : "Default";
    const pastAccount = ag.id === "claude"
        ? ["model", "effort", "permissionMode"]
            .map((k) => valueOf(effective, k))
            .filter((v) => v.layer === "account" && v.value !== null)
            .map((v) => String(v.value))
        : [];
    const draftedLaunchWords = new Set([
        ...Object.keys(draft.launch || {}),
        ...("session" in (draft.fields || {}) ? ["session"] : []),
    ]);

    return html`
        <div class="pzcard pztabpanel" role="tabpanel" data-agent=${ag.id}>
            ${showAccount && html`
                <div class="pzrow" data-key=${`account:${ag.id}`} data-own=${acc.isOwn ? "1" : "0"}
                     data-unsaved=${touchedBinding(draft, ag.id) ? "1" : "0"}>
                    <${RowLabel}
                        label="Account"
                        isOwn=${acc.isOwn}
                        unsaved=${touchedBinding(draft, ag.id)}
                        fallback=${acc.fallback}
                        sourceLayer=${acc.sourceLayer}
                        sourceName=${acc.sourceName}
                        place=${place}
                        onReset=${() => onBind(ag.id, 0)}
                    />
                    <${Segmented}
                        options=${acc.peers.map((a) => ({ id: a.id, label: a.name }))}
                        value=${acc.value}
                        isOwn=${acc.isOwn}
                        full=${true}
                        ariaLabel=${`${ag.name} account`}
                        onPick=${(id, on) => onBind(ag.id, on && acc.isOwn ? 0 : id)}
                    />
                </div>
            `}

            <div class="pzrow inline" data-key=${modelKey} data-own=${modelOwn ? "1" : "0"}
                 data-unsaved=${touched(draft, modelKey) ? "1" : "0"}>
                <${RowLabel}
                    label="Model"
                    isOwn=${modelOwn}
                    unsaved=${touched(draft, modelKey)}
                    fallback=${fallbackText(modelParam, modelEff.below, ag, catalog, models)}
                    sourceLayer=${modelEff.layer}
                    sourceName=${groupName}
                    place=${place}
                    onReset=${() => onSet(modelKey, null)}
                />
                <div class="pzrowright">
                    <div class="pzanchor">
                        <button class="pzpick" type="button" data-own=${modelOwn ? "1" : "0"}
                                aria-label=${`${ag.name} model: ${modelView.name}`}
                                onClick=${() => onModel(modelKey)}>
                            <span class="pzpickval">${modelView.name}</span>
                            ${modelView.meta && html`<span class="pzpickmeta">${modelView.meta}</span>`}
                            <span class="chev">${Icon.chevron()}</span>
                        </button>
                        ${wide && picker ? picker(modelKey) : null}
                    </div>
                </div>
                ${noteOf(modelKey) && html`<span class="pzhelp pznote pzrowfoot">${noteOf(modelKey)}</span>`}
            </div>

            <div class="pzrow" data-key=${effortKey} data-own=${effortOwn ? "1" : "0"}
                 data-unsaved=${touched(draft, effortKey) ? "1" : "0"}>
                <${RowLabel}
                    label="Effort"
                    isOwn=${effortOwn}
                    unsaved=${touched(draft, effortKey)}
                    fallback=${fallbackText(effortParam, effortEff.below, ag, catalog, models)}
                    sourceLayer=${effortEff.layer}
                    sourceName=${groupName}
                    place=${place}
                    onReset=${() => onSet(effortKey, null)}
                />
                <div class="pzcontrol">
                    <${EffortScale}
                        offers=${effortOffers}
                        value=${effortEff.value || ""}
                        isOwn=${effortOwn}
                        why=${effortWhy}
                        onPick=${(val, on) => onSet(effortKey, on && effortOwn ? null : val)}
                    />
                    ${effortStrike && html`<span class="pzhelp warn">${effortStrike}</span>`}
                    ${noteOf(effortKey) && html`<span class="pzhelp pznote">${noteOf(effortKey)}</span>`}
                </div>
            </div>

            <div class="pzrow" data-key=${permKey} data-own=${permOwn ? "1" : "0"}
                 data-unsaved=${touched(draft, permKey) ? "1" : "0"}>
                <${RowLabel}
                    label="Permissions"
                    isOwn=${permOwn}
                    unsaved=${touched(draft, permKey)}
                    fallback=${fallbackText(permParam, permEff.below, ag, catalog, models)}
                    sourceLayer=${permEff.layer}
                    sourceName=${groupName}
                    place=${place}
                    onReset=${() => onSet(permKey, null)}
                />
                <div class="pzcontrol">
                    <${PermScale}
                        value=${permVal}
                        isOwn=${permOwn}
                        held=${permHeld}
                        why=${permWhy}
                        onPick=${(stopId, on) => onSet(permKey, on && permOwn ? null : ag.permToStored[stopId])}
                        onUseScale=${onUseScale}
                    />
                    ${permStrike && html`<span class="pzhelp warn">${permStrike}</span>`}
                    ${noteOf(permKey) && html`<span class="pzhelp pznote">${noteOf(permKey)}</span>`}
                </div>
            </div>

            <div class="pzrow" data-key=${whereKey} data-own=${whereOwn ? "1" : "0"}
                 data-unsaved=${touched(draft, whereKey) ? "1" : "0"}>
                <${RowLabel}
                    label="Where it lives"
                    isOwn=${whereOwn}
                    unsaved=${touched(draft, whereKey)}
                    fallback=${fallbackText(whereParam, whereEff.below, ag, catalog, models)}
                    sourceLayer=${whereEff.layer}
                    sourceName=${groupName}
                    place=${place}
                    onReset=${() => onSet(whereKey, null)}
                />
                <div class="pzcontrol">
                    <${Segmented}
                        options=${WHERE_STOPS}
                        value=${whereVal}
                        isOwn=${whereOwn}
                        full=${true}
                        ariaLabel="Where it lives"
                        onPick=${(stopId, on) => onSet(whereKey, on && whereOwn ? null : ag.whereToStored[stopId])}
                    />
                    ${noteOf(whereKey) && html`<span class="pzhelp pznote">${noteOf(whereKey)}</span>`}
                </div>
            </div>

            <div class="pzrow inline" data-key="panelTools" data-own=${toolsOwn ? "1" : "0"}
                 data-unsaved=${touched(draft, "panelTools") ? "1" : "0"}>
                <${RowLabel}
                    label="Panel tools"
                    isOwn=${toolsOwn}
                    unsaved=${touched(draft, "panelTools")}
                    fallback=${fallbackText(toolsParam, toolsEff.below, ag, catalog, models)}
                    sourceLayer=${toolsEff.layer}
                    sourceName=${groupName}
                    place=${place}
                    onReset=${() => onSet("panelTools", null)}
                />
                <div class="pzrowright">
                    <${Toggle} checked=${toolsVal} isOwn=${toolsOwn} label="Panel tools"
                               onToggle=${() => toggleBool("panelTools", toolsVal, toolsOwn, toolsEff.below)} />
                </div>
                ${noteOf("panelTools") && html`<span class="pzhelp pznote pzrowfoot">${noteOf("panelTools")}</span>`}
            </div>

            <div class=${`pzrow inline${rcOff ? " muted" : ""}`} data-key=${rcKey || "remoteControl"}
                 data-own=${rcOwn ? "1" : "0"}
                 data-unsaved=${ag.supportsRemoteControl && touched(draft, rcKey) ? "1" : "0"}>
                <${RowLabel}
                    label="Remote Control"
                    isOwn=${rcOwn}
                    unsaved=${ag.supportsRemoteControl && touched(draft, rcKey)}
                    fallback=${rcParam ? fallbackText(rcParam, rcEff.below, ag, catalog, models) : ""}
                    sourceLayer=${rcEff ? rcEff.layer : ""}
                    sourceName=${groupName}
                    place=${place}
                    onReset=${ag.supportsRemoteControl ? () => onSet(rcKey, null) : null}
                />
                <div class="pzrowright">
                    ${rcOff
                        ? html`<span class="pzreason" title=${rcOff}>${rcOff}</span>`
                        : html`<${Toggle} checked=${rcVal} isOwn=${rcOwn} label="Remote Control"
                                          onToggle=${() => toggleBool(rcKey, rcVal, rcOwn, rcEff.below)} />`}
                </div>
                ${ag.supportsRemoteControl && noteOf(rcKey) && html`
                    <span class="pzhelp pznote pzrowfoot">${noteOf(rcKey)}</span>
                `}
            </div>

            <div class=${`pzrow${ag.supportsProcessEnv ? (showProc ? " expanded" : " inline") : " inline muted"}`}
                 data-key="processEnv" data-own=${procOwn ? "1" : "0"} data-unsaved=${procUnsaved ? "1" : "0"}>
                ${ag.supportsProcessEnv
                    ? html`
                        <div class="pzdischead">
                            <span class="pzlblwrap">
                                <span class="pzname">Process & env</span>
                                ${procUnsaved && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                            </span>
                            <button class="pzlinkbtn" type="button" aria-expanded=${showProc ? "true" : "false"}
                                    onClick=${() => setProcOpen(!showProc)}>
                                <span class=${`pzlinkval${procParts.length === 0 ? " dim" : ""}`}>
                                    <span>${procSummary}</span>
                                    <span class=${`chev${showProc ? " down" : ""}`}>${Icon.chevron()}</span>
                                </span>
                            </button>
                        </div>
                        ${showProc && html`
                            <div class="pzexpand">
                                ${line && html`
                                    <div class="pzlineblock">
                                        <${LaunchLine} line=${line} changed=${draftedLaunchWords} />
                                        <div class="pzacct">
                                            <span>account ${contour.name} · ${whereVal === "panel" ? "In panel" : "In terminal"}</span>
                                            ${pastAccount.length > 0 && html`<span>from the account, not in the command: ${pastAccount.join(" · ")}</span>`}
                                        </div>
                                    </div>
                                `}
                                <div class="pzsubblock">
                                    <div class="pzrowhead">
                                        <span class="pzsublabel">Environment</span>
                                        ${envMine !== null && html`
                                            <button class="pzreset" type="button" onClick=${() => onSet(ag.keys.env, null)}>
                                                <${ResetIcon} />Reset
                                            </button>
                                        `}
                                    </div>
                                    <${EnvRows} eff=${envEff} mine=${envMine} layer=${place}
                                                onSet=${(v) => onSet(ag.keys.env, v)} />
                                </div>
                                <div class="pzsubblock">
                                    <div class="pzrowhead">
                                        <span class="pzsublabel">Extra arguments</span>
                                        ${argsMine !== null && html`
                                            <button class="pzreset" type="button" onClick=${() => onSet(ag.keys.args, null)}>
                                                <${ResetIcon} />Reset
                                            </button>
                                        `}
                                    </div>
                                    <${ArgTokens} eff=${argsEff} mine=${argsMine} layer=${place}
                                                  onSet=${(v) => onSet(ag.keys.args, v)} />
                                    ${argsParam && argsParam.help && html`<span class="pzhelp">${argsParam.help}</span>`}
                                </div>
                            </div>
                        `}
                    `
                    : html`
                        <span class="pzname">Process & env</span>
                        <div class="pzrowright"><span class="pzreason">${ag.processNote}</span></div>
                    `}
            </div>
        </div>
    `;
}

// SessionLife renders the shared session lifecycle controls: Context cap,
// Auto restart, Revive after reboot, Questions to parent (with inline wait),
// Claim due, and collapsed disclosure rows for First message, After restart
// and Quick phrases.
export function SessionLife({ place, schema, draft, owner, effective, below, tab, groupName, followersOf, onSet }) {
    const [openText, setOpenText] = useState({});
    const toggleOpen = (key) => setOpenText((prev) => ({ ...prev, [key]: !prev[key] }));

    const effOf = (key) => ({ ...valueOf(effective, key), below: valueOf(below, key) });
    const noteOf = (key) => (followersOf && touched(draft, key) ? followersOf(key) : "");
    const ag = agentDescriptor("claude");
    const tabAgent = agentDescriptor(tab);

    // Only Claude supports context-cap auto-restart in terminal mode; Codex and
    // Gemini in tmux cannot be auto-restarted by the panel.
    const hideAutoRestart = !tabAgent.terminalAutoRestart
        && whereStop(tabAgent, valueOf(effective, tabAgent.keys.transport).value) === "terminal";

    // Context cap presets: 50/60/70/80/90 plus any off-preset numeric value in the map.
    const capParam = paramOf(schema, "contextCap");
    const capEff = effOf("contextCap");
    const capOwn = own(draft, owner, "contextCap") !== null;
    const capVal = capEff.value;
    const capNums = CAP_PRESETS.slice();
    if (typeof capVal === "number" && Number.isFinite(capVal) && !capNums.includes(capVal)) {
        capNums.push(capVal);
        capNums.sort((a, b) => a - b);
    }
    const capOpts = capNums.map((n) => ({ id: n, label: `${n}%` }));

    const toggleBool = (key, current, isOwnFlag, belowEff) => {
        const next = !current;
        const belowBool = key === "reviveAfterReboot" || key === "parentQuestions"
            ? belowEff.value !== false
            : Boolean(belowEff.value);
        onSet(key, isOwnFlag && next === belowBool ? null : next);
    };

    const arParam = paramOf(schema, "autoRestart");
    const arEff = effOf("autoRestart");
    const arOwn = own(draft, owner, "autoRestart") !== null;
    const arVal = Boolean(arEff.value);

    const revParam = paramOf(schema, "reviveAfterReboot");
    const revEff = effOf("reviveAfterReboot");
    const revOwn = own(draft, owner, "reviveAfterReboot") !== null;
    const revVal = revEff.value !== false;

    const revNowParam = paramOf(schema, "reviveAtOnce");
    const revNowEff = effOf("reviveAtOnce");
    const revNowOwn = own(draft, owner, "reviveAtOnce") !== null;
    const revNowVal = Boolean(revNowEff.value);

    const pqParam = paramOf(schema, "parentQuestions");
    const pwParam = paramOf(schema, "parentQuestionWait");
    const pqEff = effOf("parentQuestions");
    const pwEff = effOf("parentQuestionWait");
    const pqOwn = own(draft, owner, "parentQuestions") !== null;
    const pwOwn = own(draft, owner, "parentQuestionWait") !== null;
    const pqAnyOwn = pqOwn || pwOwn;
    const pqAnyUnsaved = touched(draft, "parentQuestions") || touched(draft, "parentQuestionWait");
    const pqVal = pqEff.value !== false;
    const pwVal = pwEff.value;
    const pqFallback = pqOwn && pwOwn
        ? `${fallbackText(pqParam, pqEff.below, ag)} · ${fallbackText(pwParam, pwEff.below, ag)}`
        : pwOwn
            ? fallbackText(pwParam, pwEff.below, ag)
            : fallbackText(pqParam, pqEff.below, ag);
    const pqReset = () => {
        if (pqOwn) onSet("parentQuestions", null);
        if (pwOwn) onSet("parentQuestionWait", null);
    };

    const claimParam = paramOf(schema, "claimDue");
    const claimEff = effOf("claimDue");
    const claimOwn = own(draft, owner, "claimDue") !== null;
    const claimVal = claimEff.value;

    const parseIntInput = (raw) => {
        const trimmed = String(raw || "").trim();
        if (trimmed === "") return null;
        const n = Number(trimmed);
        return Number.isInteger(n) ? n : trimmed;
    };

    const textRow = (key, title, rows = 2) => {
        const param = paramOf(schema, key);
        if (!param) return null;
        const eff = effOf(key);
        const mine = own(draft, owner, key);
        const isOwn = mine !== null;
        const unsaved = touched(draft, key);
        const expanded = Boolean(openText[key]);
        const value = eff.value;
        let summary = "None";
        let dim = true;
        if (key === "quick") {
            const lines = quickLines(value);
            if (lines.length > 0) {
                summary = `${lines.length} ${plural(lines.length, "phrase", "phrases")}`;
                dim = false;
            }
        } else if (value) {
            summary = String(value).split("\n")[0];
            dim = false;
        }
        return html`
            <div class=${`pzrow${expanded ? " expanded" : " inline"}`} key=${key} data-key=${key}
                 data-own=${isOwn ? "1" : "0"} data-unsaved=${unsaved ? "1" : "0"}>
                <div class="pzdischead">
                    <${RowLabel}
                        label=${title}
                        isOwn=${isOwn}
                        unsaved=${unsaved}
                        fallback=${fallbackText(param, eff.below, ag)}
                        sourceLayer=${eff.layer}
                        sourceName=${groupName}
                        place=${place}
                        onReset=${() => onSet(key, null)}
                    />
                    <button class="pzlinkbtn" type="button" aria-expanded=${expanded ? "true" : "false"}
                            aria-label=${`${title}: ${summary}`}
                            onClick=${() => toggleOpen(key)}>
                        <span class=${`pzlinkval${dim ? " dim" : ""}`}>
                            <span>${summary}</span>
                            <span class=${`chev${expanded ? " down" : ""}`}>${Icon.chevron()}</span>
                        </span>
                    </button>
                </div>
                ${expanded && html`
                    <div class="pzexpand">
                        <textarea class="search pztext" rows=${rows} spellcheck=${false}
                                  maxlength=${param.maxLen || undefined}
                                  aria-label=${title}
                                  placeholder=${eff.below && eff.below.value ? String(eff.below.value) : param.unset}
                                  value=${mine !== null ? String(mine) : (value != null ? String(value) : "")}
                                  onInput=${(e) => onSet(key, e.target.value === "" ? null : e.target.value)}></textarea>
                        ${noteOf(key) && html`<span class="pzhelp pznote">${noteOf(key)}</span>`}
                    </div>
                `}
            </div>
        `;
    };

    return html`
        <${Section} kind="life" title="Session life" unsaved=${LIFE_KEYS.some((key) => touched(draft, key))}>
            <div class="pzcard">
                <div class="pzrow" data-key="contextCap" data-own=${capOwn ? "1" : "0"}
                     data-unsaved=${touched(draft, "contextCap") ? "1" : "0"}>
                    <${RowLabel}
                        label="Context cap"
                        isOwn=${capOwn}
                        unsaved=${touched(draft, "contextCap")}
                        fallback=${fallbackText(capParam, capEff.below, ag)}
                        sourceLayer=${capEff.layer}
                        sourceName=${groupName}
                        place=${place}
                        onReset=${() => onSet("contextCap", null)}
                    />
                    <div class="pzcontrol">
                        <${Segmented}
                            options=${capOpts}
                            value=${capVal}
                            isOwn=${capOwn}
                            compact=${true}
                            full=${true}
                            ariaLabel="Context cap"
                            onPick=${(n, on) => onSet("contextCap", on && capOwn ? null : n)}
                        />
                        ${noteOf("contextCap") && html`<span class="pzhelp pznote">${noteOf("contextCap")}</span>`}
                    </div>
                </div>

                ${!hideAutoRestart && html`
                    <div class="pzrow inline" data-key="autoRestart" data-own=${arOwn ? "1" : "0"}
                         data-unsaved=${touched(draft, "autoRestart") ? "1" : "0"}>
                        <${RowLabel}
                            label="Auto restart"
                            isOwn=${arOwn}
                            unsaved=${touched(draft, "autoRestart")}
                            fallback=${fallbackText(arParam, arEff.below, ag)}
                            sourceLayer=${arEff.layer}
                            sourceName=${groupName}
                            place=${place}
                            onReset=${() => onSet("autoRestart", null)}
                        />
                        <div class="pzrowright">
                            <${Toggle} checked=${arVal} isOwn=${arOwn} label="Auto restart"
                                       onToggle=${() => toggleBool("autoRestart", arVal, arOwn, arEff.below)} />
                        </div>
                        ${noteOf("autoRestart") && html`<span class="pzhelp pznote pzrowfoot">${noteOf("autoRestart")}</span>`}
                    </div>
                `}

                <div class="pzrow inline" data-key="reviveAfterReboot" data-own=${revOwn ? "1" : "0"}
                     data-unsaved=${touched(draft, "reviveAfterReboot") ? "1" : "0"}>
                    <${RowLabel}
                        label="Revive after reboot"
                        isOwn=${revOwn}
                        unsaved=${touched(draft, "reviveAfterReboot")}
                        fallback=${fallbackText(revParam, revEff.below, ag)}
                        sourceLayer=${revEff.layer}
                        sourceName=${groupName}
                        place=${place}
                        onReset=${() => onSet("reviveAfterReboot", null)}
                    />
                    <div class="pzrowright">
                        <${Toggle} checked=${revVal} isOwn=${revOwn} label="Revive after reboot"
                                   onToggle=${() => toggleBool("reviveAfterReboot", revVal, revOwn, revEff.below)} />
                    </div>
                </div>

                <div class="pzrow inline" data-key="reviveAtOnce" data-own=${revNowOwn ? "1" : "0"}
                     data-unsaved=${touched(draft, "reviveAtOnce") ? "1" : "0"}>
                    <${RowLabel}
                        label="Revive at once"
                        isOwn=${revNowOwn}
                        unsaved=${touched(draft, "reviveAtOnce")}
                        fallback=${fallbackText(revNowParam, revNowEff.below, ag)}
                        sourceLayer=${revNowEff.layer}
                        sourceName=${groupName}
                        place=${place}
                        onReset=${() => onSet("reviveAtOnce", null)}
                    />
                    <div class="pzrowright">
                        <${Toggle} checked=${revNowVal} isOwn=${revNowOwn} label="Revive at once"
                                   onToggle=${() => toggleBool("reviveAtOnce", revNowVal, revNowOwn, revNowEff.below)} />
                    </div>
                </div>

                <div class="pzrow inline" data-key="parentQuestions" data-own=${pqAnyOwn ? "1" : "0"}
                     data-unsaved=${pqAnyUnsaved ? "1" : "0"}>
                    <${RowLabel}
                        label="Questions to parent"
                        isOwn=${pqAnyOwn}
                        unsaved=${pqAnyUnsaved}
                        fallback=${pqFallback}
                        sourceLayer=${pqEff.layer === "group" || pwEff.layer === "group" ? "group" : pqEff.layer}
                        sourceName=${groupName}
                        place=${place}
                        onReset=${pqReset}
                    />
                    <div class="pzrowright">
                        <span class=${`pznumwrap${pqVal ? "" : " dim"}`}>
                            <input class="pznum" type="number" inputmode="numeric"
                                   min=${pwParam ? pwParam.min : 1} max=${pwParam ? pwParam.max : 60} step="1"
                                   aria-label="Wait for parent"
                                   value=${pwVal == null ? "" : String(pwVal)}
                                   onInput=${(e) => onSet("parentQuestionWait", parseIntInput(e.target.value))} />
                            <span class="pzunit">min</span>
                        </span>
                        <${Toggle} checked=${pqVal} isOwn=${pqOwn} label="Questions to parent"
                                   onToggle=${() => toggleBool("parentQuestions", pqVal, pqOwn, pqEff.below)} />
                    </div>
                </div>

                <div class="pzrow inline" data-key="claimDue" data-own=${claimOwn ? "1" : "0"}
                     data-unsaved=${touched(draft, "claimDue") ? "1" : "0"}>
                    <${RowLabel}
                        label="Claim due"
                        isOwn=${claimOwn}
                        unsaved=${touched(draft, "claimDue")}
                        fallback=${fallbackText(claimParam, claimEff.below, ag)}
                        sourceLayer=${claimEff.layer}
                        sourceName=${groupName}
                        place=${place}
                        onReset=${() => onSet("claimDue", null)}
                    />
                    <div class="pzrowright">
                        <span class="pznumwrap">
                            <input class="pznum" type="number" inputmode="numeric"
                                   min=${claimParam ? claimParam.min : 1} max=${claimParam ? claimParam.max : 1440} step="1"
                                   placeholder="Off"
                                   aria-label="Claim due"
                                   value=${claimVal == null ? "" : String(claimVal)}
                                   onInput=${(e) => onSet("claimDue", parseIntInput(e.target.value))} />
                            <span class="pzunit">min</span>
                        </span>
                    </div>
                </div>

                ${textRow("intent", "First message", 2)}
                ${!hideAutoRestart && textRow("restartIntent", "After restart", 2)}
                ${textRow("quick", "Quick phrases", 5)}
            </div>
        <//>
    `;
}

// Bar is the unified sticky Save bar for the draft: change count + single
// timing note, or the blocking problem with its one-click exit.
export function Bar({ changes, when, problem, busy, onSave, onDiscard, onExit }) {
    if (changes === 0 && !problem) return null;
    return html`
        <div class="pzbar" data-blocked=${problem ? "1" : "0"}>
            <div class="pzsavemeta">
                <span class="pzbarsay">${problem ? problem.text : `${changes} ${changes === 1 ? "change" : "changes"}`}</span>
                ${!problem && when && html`<span class="pzsavewhen">${when}</span>`}
            </div>
            ${problem && problem.exit && html`<button class="btn" type="button" onClick=${onExit}>${problem.exit.text}</button>`}
            ${changes > 0 && html`
                <button class="btn" type="button" disabled=${busy} onClick=${onDiscard}>Discard</button>
                <button class="btn primary pzsavebtn" type="button" disabled=${busy || Boolean(problem)} onClick=${onSave}>Save</button>
            `}
        </div>
    `;
}

// problemOf returns the first thing that holds Save: a field the map needs,
// a value the launch would refuse, or a value the model does not take.
export function problemOf({ draft, params, preview, blocked, fields }) {
    for (const p of fields) {
        return { text: p.why, exit: touched(draft, p.key) ? { text: "Undo the change", run: (d) => revert(d, p.key) } : null };
    }
    for (const p of (preview && preview.problems) || []) {
        const param = params.find((x) => x.key === p.key);
        return { text: `${param ? param.label : p.key}: ${p.why}`, exit: exit(draft, param, p.key) };
    }
    if (preview && preview.error) return { text: preview.error, exit: null };
    for (const b of blocked) return b;
    return null;
}

// modelHolds says what the model does not take: a value the owner stores
// itself holds Save; one from below is noted under its row and dropped at start.
export function modelHolds({ schema, draft, owner, effective, trait, model }) {
    const blocked = [];
    const strikes = {};
    for (const key of ["effort", "permissionMode"]) {
        const param = paramOf(schema, key);
        const value = valueOf(effective, key).value;
        const why = param && value !== null ? struck(param, value, trait, model.value) : "";
        if (!why) continue;
        if (own(draft, owner, key) !== null) {
            blocked.push({ text: `${why} — ${label(param, value)} would not start`, exit: exit(draft, param, key) });
        } else {
            const from = sourceOf(valueOf(effective, key).layer);
            strikes[key] = key === "permissionMode"
                ? `${why}: ${label(param, value)} from ${from} would start as Ask`
                : `${why}: ${label(param, value)} from ${from} is dropped at the start`;
        }
    }
    return { blocked, strikes };
}

// useDraft holds a page's draft and asks before leaving it behind.
export function useDraft(onClose, sheetOpen, onDirty) {
    const [draft, setDraft] = useState(emptyDraft);
    const [leaving, setLeaving] = useState(false);
    const topRef = useRef(null);
    const changes = count(draft);
    useLayoutEffect(() => {
        if (onDirty) onDirty(changes);
    }, [changes]);
    const leave = () => {
        if (sheetOpen || leaving) return;
        if (count(draft) > 0) setLeaving(true);
        else onClose();
    };
    const hold = () => {
        if (count(draft) === 0) return false;
        setLeaving(true);
        return true;
    };
    const wide = useWide();
    const leaveRef = useRef(leave);
    leaveRef.current = leave;
    useEffect(() => {
        if (!wide) return undefined;
        const onKey = (event) => {
            if (event.key !== "Escape" || event.defaultPrevented) return;
            if (topRef.current && !topRef.current()) return;
            leaveRef.current();
        };
        document.addEventListener("keydown", onKey);
        return () => document.removeEventListener("keydown", onKey);
    }, [wide]);
    useLayerClose(leave);
    return { draft, setDraft, leaving, setLeaving, leave, hold, topRef };
}

const LayerClose = createContext(null);

// useLayerClose hands a page's leave handler to its modal frame so pressing the
// scrim runs the same unsaved-changes check as back and Escape.
function useLayerClose(onLeave) {
    const target = useContext(LayerClose);
    const latest = useRef(onLeave);
    latest.current = onLeave;
    useLayoutEffect(() => {
        if (!target) return undefined;
        const call = () => latest.current();
        target.current = call;
        return () => {
            if (target.current === call) target.current = null;
        };
    }, [target]);
}

export function LeaveSheet({ open, changes, problem, busy, onStay, onDiscard, onSave }) {
    return html`
        <${Sheet} open=${open} onClose=${onStay} label="changes not saved">
            <div class="pzleave">
                <h3>${changes} ${changes === 1 ? "change" : "changes"} not saved</h3>
                ${problem && html`<p class="pfhelp warn">${problem.text}</p>`}
                <div class="btnrow">
                    <button class="btn" type="button" onClick=${onDiscard}>Discard</button>
                    <button class="btn primary" type="button" disabled=${busy || Boolean(problem)} onClick=${onSave}>Save</button>
                </div>
            </div>
        <//>
    `;
}

// Layer is a settings page as a layer: full screen on the phone, a dialog on
// a wide screen.
export function Layer({ label: name, onClose, children }) {
    const wide = useWide();
    const closeRef = useRef(null);
    const scrim = useScrimClose(() => (closeRef.current || onClose)?.());
    const body = html`<${LayerClose.Provider} value=${closeRef}>${children}<//>`;
    if (!wide) return html`<div class="pzpage">${body}</div>`;
    return html`
        <div class="dkscrim" ...${scrim}>
            <div class="dkmodal pzmodal" role="dialog" aria-modal="true" aria-label=${name}>
                <div class="dkmodalbody">${body}</div>
            </div>
        </div>
    `;
}

// useRowDrag tracks pointer reordering of rows by id and stops pointer
// propagation on the handle so a sheet holding the list does not drag with it.
export function useRowDrag({ order, onOrder, onDrop = null }) {
    const refs = useRef(new Map());
    const drag = useRef(null);
    const [dragging, setDragging] = useState(0);
    const [dy, setDy] = useState(0);
    const [dx, setDx] = useState(0);

    const down = (event, id) => {
        event.stopPropagation();
        event.preventDefault();
        try {
            event.currentTarget.setPointerCapture(event.pointerId);
        } catch {
            // Pointer capture can be unavailable for synthetic events.
        }
        drag.current = { id, x: event.clientX, y: event.clientY, list: order.slice(), start: order.slice() };
        setDragging(id);
        setDy(0);
        setDx(0);
    };
    const move = (event) => {
        const d = drag.current;
        if (!d) return;
        event.stopPropagation();
        let shift = event.clientY - d.y;
        const at = d.list.indexOf(d.id);
        const next = shift > 0 ? d.list[at + 1] : d.list[at - 1];
        const el = next !== undefined && refs.current.get(next);
        const height = el ? el.getBoundingClientRect().height : 0;
        if (el && Math.abs(shift) > height / 2) {
            const list = d.list.slice();
            list.splice(at, 1);
            list.splice(shift > 0 ? at + 1 : at - 1, 0, d.id);
            d.list = list;
            d.y += shift > 0 ? height : -height;
            shift = event.clientY - d.y;
            onOrder(list);
        }
        setDy(shift);
        if (onDrop) setDx(event.clientX - d.x);
    };
    const up = (event) => {
        const d = drag.current;
        if (!d) return;
        event.stopPropagation();
        drag.current = null;
        setDragging(0);
        setDy(0);
        setDx(0);
        if (!onDrop || !event || typeof document.elementFromPoint !== "function") return;
        const under = document.elementFromPoint(event.clientX, event.clientY);
        const place = under && under.closest("[data-drop]");
        if (!place) return;
        if (d.list.join() !== d.start.join()) onOrder(d.start);
        onDrop(d.id, place.dataset.drop);
    };

    const bindRow = (id) => (el) => (el ? refs.current.set(id, el) : refs.current.delete(id));
    const handleProps = (id) => ({
        onPointerDown: (e) => down(e, id),
        onPointerMove: move,
        onPointerUp: up,
        onPointerCancel: up,
    });
    const rowStyle = (id) => (dragging === id ? `transform: translate(${dx}px, ${dy}px)` : "");
    return { dragging, bindRow, handleProps, rowStyle };
}

// DragRows lays items out in the given order, each with a drag handle.
export function DragRows({ items, order, onOrder, name, row, onDrop }) {
    const rows = order.map((id) => items.find((it) => it.id === id)).filter(Boolean);
    const { dragging, bindRow, handleProps, rowStyle } = useRowDrag({ order, onOrder, onDrop });

    return html`
        <div class="pzgroups">
            ${rows.map((it) => html`
                <div class="pzgroup" key=${it.id} ref=${bindRow(it.id)}
                     data-dragging=${dragging === it.id ? "1" : "0"}
                     style=${rowStyle(it.id)}>
                    <button class="pzhandle" type="button" aria-label=${`move ${name(it)}`} ...${handleProps(it.id)}>
                        <span></span><span></span><span></span>
                    </button>
                    ${row(it)}
                </div>
            `)}
        </div>
    `;
}
