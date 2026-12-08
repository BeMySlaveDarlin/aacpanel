// The settings page of a project: Who works here summary roster, agent tabs
// with unified 8-row settings card (including account binding and collapsed
// Process & env with LaunchLine), Session life, Project identity, transfer,
// deletion, and one unified Save bar.
import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { useWide } from "../../ui/wide.js";
import { useAction } from "../../actions/gate.js";
import { BackHead, useBackClose } from "../../ui/back.js";
import {
    bind, body, bound, count, emptyDraft, field, fieldOf, fieldProblems, overlay, own, ownCount, pins, put, resetAll,
    saveWhen, touched, valueOf, weighty,
} from "./draft.js";
import { ModelPopover, ModelSheet, Segmented, traitOf } from "./controls.js";
import { Apply } from "./apply.js";
import { ProjectTransfer } from "./transfer.js";
import { sessionsOf } from "../sessions/of.js";
import { paramOf, useSchema } from "./schema.js";
import { bridgeless, useAccountsOn } from "../../accounts.js";
import { effortOffer, pickList, useAgentModels } from "./codex.js";
import {
    AgentSettingsCard, AgentTabs, AgentsSection, Bar, HeaderSubline, Layer, LeaveSheet, Section, SessionLife, WhoWorksHere,
    launchAsk, modelHolds, problemOf, useAgentTab, useDraft, usePreview,
} from "./kit.js";

// The button says what the confirmation sheet will say: project.remove.
const DELETE = "Delete project";

// PROJECT_FIELDS are the fields the Project section holds.
const PROJECT_FIELDS = ["name", "path", "session", "groupId", "base"];

// tools, when given, stand at the right of the heading: the columns of a desk
// put the start of a new session of the project there.
export function ProjectSettings({ project, contour, group, catalog, sessions, tools, profiles, onClose, onDone, onRemove, onDirty }) {
    const { schema, error } = useSchema();
    const run = useAction();
    const [picking, setPicking] = useState("");
    const [transferOpen, setTransferOpen] = useState(false);
    const [busy, setBusy] = useState(false);
    const [conflict, setConflict] = useState("");
    const [saved, setSaved] = useState(null);
    const { draft, setDraft, leaving, setLeaving, leave, hold, topRef } = useDraft(onClose, picking !== "", onDirty);
    topRef.current = useBackClose(true, onClose, hold).isTop;
    const wide = useWide();
    const accountsOn = useAccountsOn();
    const preview = usePreview("project", project.id,
        `${JSON.stringify(project.launch || {})}:${project.session}:${project.path}:${project.groupId}`,
        launchAsk(draft, ["session", "path", "groupId"]));
    const changes = count(draft);

    const groups = (contour.groups || []).filter((g) => g && g.id);
    const groupNow = fieldOf(draft, project, "groupId") ?? project.groupId;
    const activeGroup = groups.find((g) => g.id === groupNow) || group;
    const below = (activeGroup && activeGroup.effective && activeGroup.effective.length > 0)
        ? activeGroup.effective
        : (contour.effective || []);
    const effectiveNow = (preview && preview.effective) || overlay(project.effective, draft, below, "project");
    const [tab, setTab] = useAgentTab(valueOf(effectiveNow, "agent").value || "claude", project.id);
    const models = useAgentModels(tab);

    const title = fieldOf(draft, project, "name") || project.name;
    const crumb = `${contour.name} · ${(activeGroup && activeGroup.name) || ""}`;
    const customCount = ownCount(draft, project, accountsOn);

    const head = html`
        <${BackHead} back onBack=${leave} label="back" tools=${tools}>
            <h2>${title}</h2>
            <${HeaderSubline}
                crumb=${crumb}
                ownCount=${customCount}
                onResetAll=${() => { setConflict(""); setDraft((d) => resetAll(d, project, accountsOn)); }}
            />
        <//>
    `;
    if (!schema) return html`<div class="pzshell">${head}<p class=${error ? "hint crit" : "empty"}>${error || "Loading…"}</p></div>`;

    const params = schema.params || [];
    const effective = effectiveNow;
    const line = (preview && preview.line) || project.line;
    const model = valueOf(effective, "model");
    const trait = traitOf(schema.traits, catalog, model.value);

    const set = (key, value) => {
        setConflict("");
        setDraft((d) => put(d, project, key, value));
    };
    const setBind = (agent, accountId) => {
        setConflict("");
        setDraft((d) => bind(d, project, agent, accountId));
    };
    const setField = (name, value) => {
        setConflict("");
        setDraft((d) => field(d, project, name, value));
    };
    const effOf = (key) => ({ ...valueOf(effective, key), below: valueOf(below, key) });

    const { blocked, strikes } = modelHolds({ schema, draft, owner: project, effective, trait, model });
    const problem = conflict ? { text: conflict, exit: null }
        : problemOf({ draft, params, preview, blocked, fields: fieldProblems(draft, project) });

    const draftedProject = {
        ...project,
        bindings: { ...(project.bindings || {}), claude: bound(draft, project, "claude") },
    };
    const offOf = { remoteControl: bridgeless(accountsOn, contour, activeGroup, draftedProject) };

    const runExit = () => {
        if (!problem || !problem.exit) return;
        if (problem.exit.run) setDraft((d) => problem.exit.run(d));
        else set(problem.exit.remove, null);
    };

    const save = async () => {
        if (problem || count(draft) === 0) return false;
        setBusy(true);
        const fields = body(draft);
        const name = String(fieldOf(draft, project, "name") || project.name).trim();
        const moveTo = "groupId" in draft.fields
            ? ((groups.find((g) => g.id === draft.fields.groupId) || {}).name || "")
            : "";
        const kind = weighty(draft) ? "project.edit" : "project.save";
        const result = await run(kind, name, {
            id: project.id,
            fields,
            moveTo,
            pathFrom: "path" in draft.fields ? project.path : "",
        });
        setBusy(false);
        if (!result || !result.ok) {
            if (result && result.status === 409) setConflict(result.error);
            return false;
        }
        onDone(result.data);
        const fresh = result.data && result.data.project;
        setSaved({ keys: Object.keys(draft.launch), effective: fresh ? fresh.effective : effective });
        setDraft(emptyDraft());
        return true;
    };

    const pickerOf = (key) => ({
        param: paramOf(schema, key),
        eff: effOf(key),
        mine: own(draft, project, key),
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
    const hints = pins(params, draft, project, below);
    const pathNow = String(fieldOf(draft, project, "path") || "");
    const dirName = pathNow.split("/").filter(Boolean).pop() || "";
    const running = sessionsOf(project, sessions || []);

    return html`
        <div class="pzshell">
            ${head}

            <${Apply} saved=${saved && saved.keys.length > 0 ? saved : null} params=${params}
                sessions=${running} onClose=${() => setSaved(null)} />

            ${hints.length > 0 && html`
                <div class="pzhints">
                    ${hints.map((h) => html`
                        <div class="pzhint" key=${h.key}>
                            <span>${h.text}</span>
                            <button class="btn" type="button" onClick=${() => set(h.key, null)}>Remove</button>
                        </div>
                    `)}
                </div>
            `}

            <${WhoWorksHere}
                place="project"
                draft=${draft}
                owner=${project}
                contour=${contour}
                group=${activeGroup}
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
                    place="project"
                    agentId=${tab}
                    schema=${schema}
                    draft=${draft}
                    owner=${project}
                    contour=${contour}
                    group=${activeGroup}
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
                    line=${line}
                    followersOf=${null}
                    onSet=${set}
                    onBind=${setBind}
                    onModel=${(key) => setPicking(key)}
                    picker=${modelPicker}
                    preview=${preview}
                />
            <//>

            <${SessionLife}
                place="project"
                schema=${schema}
                draft=${draft}
                owner=${project}
                effective=${effective}
                below=${below}
                tab=${tab}
                groupName=${(activeGroup && activeGroup.name) || ""}
                followersOf=${null}
                onSet=${set}
            />

            <${Section} kind="project" title="Project" unsaved=${PROJECT_FIELDS.some((name) => touched(draft, name))}>
                <div class="pzcard">
                    <div class="pzinputrow" data-unsaved=${touched(draft, "name") ? "1" : "0"}>
                        <span class="pzlblwrap">
                            <span class="pzname">Name</span>
                            ${touched(draft, "name") && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                        </span>
                        <input class="pzin" type="text" aria-label="Name"
                               value=${fieldOf(draft, project, "name") || ""}
                               onInput=${(e) => setField("name", e.target.value)} />
                    </div>
                    <div class="pzinputrow" data-unsaved=${touched(draft, "path") ? "1" : "0"}>
                        <span class="pzlblwrap">
                            <span class="pzname">Directory</span>
                            ${touched(draft, "path") && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                        </span>
                        <div class="pzcontrol">
                            <input class="pzin mono" type="text" spellcheck=${false} aria-label="Directory"
                                   value=${pathNow}
                                   onInput=${(e) => setField("path", e.target.value)} />
                            ${touched(draft, "path") && html`
                                <span class="pzhelp warn">the conversations of ${project.path} stay in the archive and no longer resume here</span>
                            `}
                        </div>
                    </div>
                    <div class="pzinputrow" data-unsaved=${touched(draft, "session") ? "1" : "0"}>
                        <span class="pzlblwrap">
                            <span class="pzname">Session name</span>
                            ${touched(draft, "session") && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                        </span>
                        <input class="pzin" type="text" spellcheck=${false} aria-label="Session name"
                               placeholder=${`From directory (${dirName})`}
                               value=${fieldOf(draft, project, "session") || ""}
                               onInput=${(e) => setField("session", e.target.value)} />
                    </div>
                    ${groups.length > 1 && html`
                        <div class="pzrow" data-key="groupId" data-unsaved=${touched(draft, "groupId") ? "1" : "0"}>
                            <span class="pzlblwrap">
                                <span class="pzname">Group</span>
                                ${touched(draft, "groupId") && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                            </span>
                            <${Segmented}
                                options=${groups.map((g) => ({ id: g.id, label: g.name }))}
                                value=${groupNow}
                                isOwn=${touched(draft, "groupId")}
                                compact=${true}
                                full=${true}
                                ariaLabel="Group"
                                onPick=${(id) => setField("groupId", id)}
                            />
                        </div>
                    `}
                    <div class="pzinputrow" data-unsaved=${touched(draft, "base") ? "1" : "0"}>
                        <span class="pzlblwrap">
                            <span class="pzname">Base branch</span>
                            ${touched(draft, "base") && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                        </span>
                        <input class="pzin mono" type="text" spellcheck=${false} aria-label="Base branch"
                               placeholder="main"
                               value=${fieldOf(draft, project, "base") || ""}
                               onInput=${(e) => setField("base", e.target.value)} />
                    </div>
                    <div class=${`pzrow${transferOpen ? " expanded" : " inline"}`} data-key="transfer">
                        <div class="pzdischead">
                            <span class="pzname">Move to another contour</span>
                            <button class="pzlinkbtn" type="button" aria-expanded=${transferOpen ? "true" : "false"}
                                    onClick=${() => setTransferOpen(!transferOpen)}>
                                <span class="pzlinkval dim">
                                    <span>${contour.name}</span>
                                    <span class=${`chev${transferOpen ? " down" : ""}`}>${Icon.chevron()}</span>
                                </span>
                            </button>
                        </div>
                        ${transferOpen && html`
                            <div class="pzexpand">
                                <${ProjectTransfer} project=${project} contour=${contour} profiles=${profiles}
                                    dirty=${changes > 0} onDone=${onDone} onClose=${onClose} />
                            </div>
                        `}
                    </div>
                </div>
            <//>

            <div class="pzdanger">
                <div class="pzdangertext">
                    <span class="pzdangertitle">Delete project</span>
                    <span class="pzdangersub">Removes from map; directory and archives stay on disk</span>
                </div>
                <button class="pzdangerbtn" type="button" onClick=${async () => {
                    const result = await onRemove({ kind: "project", profile: contour, group, project });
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

// locate finds a project on the map as the map has it now: after a Save the
// page shows what was saved, not what it was opened with.
export function locate(profiles, id) {
    for (const contour of profiles || []) {
        for (const group of contour.groups || []) {
            for (const project of group.projects || []) {
                if (project.id === id) return { contour, group, project };
            }
        }
    }
    return {};
}

export function ProjectLayer(props) {
    return html`<${Layer} label=${props.project.name} onClose=${props.onClose}><${ProjectSettings} ...${props} /><//>`;
}
