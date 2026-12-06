// The settings page of a group: a full inheritance level between contour and
// project (contour -> group -> project), sharing the same Who works here
// roster, agent tabs, 8-row agent settings card, Session life, unified Save
// bar, projects list with quiet override counts, nearby directories on disk,
// group identity and deletion.
import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { BackHead, useBackClose } from "../../ui/back.js";
import { Icon } from "../../ui/icons.js";
import { useWide } from "../../ui/wide.js";
import { useAction } from "../../actions/gate.js";
import { plural } from "../../format.js";
import {
    bind, body, bound, count, emptyDraft, field, fieldOf, overlay, own, ownCount, put, resetAll, revert, saveWhen,
    storedOwnCount, touched, valueOf,
} from "./draft.js";
import { ModelPopover, ModelSheet, Segmented, traitOf } from "./controls.js";
import { paramOf, useSchema } from "./schema.js";
import { marks } from "./disk.js";
import { effortOffer, pickList, useCodexModels } from "./codex.js";
import {
    AgentSettingsCard, AgentTabs, Bar, DragRows, HeaderSubline, Layer, LeaveSheet, SessionLife, WhoWorksHere,
    launchAsk, modelHolds, problemOf, useAgentTab, useDraft, usePreview,
} from "./kit.js";
import { bridgeless, useAccountsOn } from "../../accounts.js";

// The button says what the confirmation sheet will say: group.remove.
const DELETE = "Delete group";

function parent(path) {
    return String(path || "").replace(/\/+$/, "").split("/").slice(0, -1).join("/");
}

// nearby returns directories found on disk next to the group's projects,
// those with Claude history first.
export function nearby(disk, projects) {
    if (!disk || disk.state !== "ok") return [];
    const folders = new Set(projects.map((p) => parent(p.path)).filter(Boolean));
    return (disk.dirs || [])
        .filter((d) => folders.has(parent(d.path)))
        .sort((a, b) => Number(Boolean(b.claude)) - Number(Boolean(a.claude)));
}

// contourMove describes what moving the group to another contour means and
// whether a routed machine prevents it.
export function contourMove(group, from, to, routed, accounts) {
    const projects = group.projects || [];
    const n = `${projects.length} ${plural(projects.length, "project", "projects")}`;
    if (routed) {
        const dirs = [...new Set(projects.map((p) => parent(p.path)))].join(", ");
        return {
            said: `the directory decides the account here: these ${n}${dirs ? ` in ${dirs}` : ""} stay ${from.name}`,
            holds: true,
        };
    }
    const rc = projects.filter((p) => valueOf(p.effective, "remoteControl").value === true).length;
    return {
        said: `${n} start under ${to.name}: its token, limits, archive`
            + (rc > 0 && bridgeless(accounts, to) ? `. ${rc} of them have Remote Control on — ${to.name} has no bridge` : ""),
        holds: false,
    };
}

export function GroupSettings({ group, contour, profiles, disk, catalog, onClose, onDone, onRemove, onForm, onDirty }) {
    const { schema, error } = useSchema();
    const accountsOn = useAccountsOn();
    const run = useAction();
    const [picking, setPicking] = useState("");
    const [busy, setBusy] = useState(false);
    const [conflict, setConflict] = useState("");
    const { draft, setDraft, leaving, setLeaving, leave, hold, topRef } = useDraft(onClose, picking !== "", onDirty);
    topRef.current = useBackClose(true, onClose, hold).isTop;
    const wide = useWide();
    const preview = usePreview("group", group.id, JSON.stringify(group.launch || {}), launchAsk(draft));
    const changes = count(draft);
    const below = contour.effective || [];
    const effectiveNow = (preview && preview.effective) || overlay(group.effective, draft, below, "group");
    const [tab, setTab] = useAgentTab(valueOf(effectiveNow, "agent").value || "claude", group.id);
    const codex = useCodexModels(tab === "codex");

    const projects = group.projects || [];
    const baseOrder = projects.map((p) => p.id);
    const order = fieldOf(draft, { order: baseOrder }, "order") || baseOrder;
    const contours = profiles || [];
    const routed = contours.some((p) => p.route);
    const contourNow = fieldOf(draft, { profileId: contour.id }, "profileId") ?? contour.id;
    const target = contours.find((p) => p.id === contourNow) || contour;
    const move = contourNow !== contour.id ? contourMove(group, contour, target, routed, accountsOn) : null;

    const name = String(fieldOf(draft, group, "name") || "").trim();
    const customCount = ownCount(draft, group, accountsOn);
    const crumb = `${target.name} · ${projects.length} ${plural(projects.length, "project", "projects")}`;

    const head = html`
        <${BackHead} onBack=${leave} label="back">
            <h2>${name || group.name}</h2>
            <${HeaderSubline}
                crumb=${crumb}
                ownCount=${customCount}
                onResetAll=${() => { setConflict(""); setDraft((d) => resetAll(d, group, accountsOn)); }}
            />
        <//>
    `;
    if (!schema) return html`<div class="pzshell">${head}<p class=${error ? "hint crit" : "empty"}>${error || "Loading…"}</p></div>`;

    const params = schema.params || [];
    const effective = effectiveNow;
    const model = valueOf(effective, "model");
    const trait = traitOf(schema.traits, catalog, model.value);

    const set = (key, value) => {
        setConflict("");
        setDraft((d) => put(d, group, key, value));
    };
    const setBind = (agent, accountId) => {
        setConflict("");
        setDraft((d) => bind(d, group, agent, accountId));
    };
    const setField = (key, value, base = group) => {
        setConflict("");
        setDraft((d) => field(d, base, key, value));
    };
    const effOf = (key) => ({ ...valueOf(effective, key), below: valueOf(below, key) });

    const { blocked, strikes } = modelHolds({ schema, draft, owner: group, effective, trait, model });
    const fields = [];
    if (!name) fields.push({ key: "name", why: "a group has to have a name — that is what it is called on the map" });
    let problem = null;
    if (conflict) problem = { text: conflict, exit: null };
    else if (move && move.holds) problem = { text: move.said, exit: { text: `Back to ${contour.name}`, run: (d) => revert(d, "profileId") } };
    else problem = problemOf({ draft, params, preview, blocked, fields });

    const draftedGroup = {
        ...group,
        bindings: { ...(group.bindings || {}), claude: bound(draft, group, "claude") },
    };
    const offOf = { remoteControl: bridgeless(accountsOn, contour, draftedGroup) };

    const runExit = () => {
        if (!problem || !problem.exit) return;
        if (problem.exit.run) setDraft((d) => problem.exit.run(d));
        else set(problem.exit.remove, null);
    };

    const save = async () => {
        if (problem || count(draft) === 0) return false;
        setBusy(true);
        const { order: ids, ...patch } = body(draft);
        let result = { ok: true, data: null };
        if (Object.keys(patch).length > 0) {
            if (move) Object.assign(patch, { name, profileId: contourNow, moveProfile: true });
            result = await run(move ? "group.edit" : "group.save", name, move
                ? { id: group.id, fields: patch, toProfile: target.name, fromProfile: contour.name, projects: projects.length }
                : { id: group.id, fields: patch });
        }
        if (result && result.ok && ids) {
            result = await run("project.reorder", name, { groupId: group.id, ids });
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

    const take = async (dir) => {
        const title = dir.path.split("/").filter(Boolean).pop() || dir.path;
        const result = await run("project.add", title, {
            groupId: group.id, group: group.name, profile: contour.name,
            fields: { name: title, path: dir.path, session: "", launch: {} },
        });
        if (result && result.ok) onDone(result.data);
    };
    const hide = async (dir) => {
        const result = await run("disk.hide", dir.path);
        if (result && result.ok) onDone(result.data);
    };
    // A project dropped on a group of the tree, on a wide screen, moves there.
    const dropOn = async (projectId, dropTarget) => {
        const to = (contour.groups || []).find((g) => String(g.id) === String(dropTarget));
        const p = projects.find((x) => x.id === projectId);
        if (!to || !p || to.id === group.id) return;
        const result = await run("project.edit", p.name, { id: p.id, fields: { groupId: to.id }, moveTo: to.name });
        if (result && result.ok) onDone(result.data);
    };
    const moveAll = async (to) => {
        const result = await run("group.move", group.name, { id: group.id, to: to.id, toName: to.name, n: projects.length });
        if (result && result.ok) onDone(result.data);
    };

    const pickerOf = (key) => ({
        param: paramOf(schema, key),
        eff: effOf(key),
        mine: own(draft, group, key),
        catalog,
        contour: contour.name,
        ...pickList(key, codex),
        onPick: (value) => set(key, value),
        onClose: () => setPicking(""),
        bar: bar(),
    });
    const modelPicker = (key) => html`<${ModelPopover} open=${picking === key} ...${pickerOf(key)} />`;
    const when = saveWhen(draft, params, effective);
    const bar = () => html`<${Bar} changes=${changes} when=${when} problem=${problem} busy=${busy}
        onSave=${save} onDiscard=${() => { setConflict(""); setDraft(emptyDraft()); }} onExit=${runExit} />`;

    const offer = effortOffer(codex, effective);
    const found = nearby(disk, projects);
    const others = (contour.groups || []).filter((g) => g.id !== group.id);

    return html`
        <div class="pzshell">
            ${head}

            <${WhoWorksHere}
                place="group"
                draft=${draft}
                owner=${group}
                contour=${contour}
                group=${null}
                schema=${schema}
                effective=${effective}
                below=${below}
                catalog=${catalog}
                codex=${codex}
                accountsOn=${accountsOn}
                onDefault=${(id) => set("agent", id)}
                onResetDefault=${() => set("agent", null)}
            />

            <section class="pzsec">
                <${AgentTabs} open=${tab} onOpen=${setTab} draft=${draft} />
                <${AgentSettingsCard}
                    place="group"
                    agentId=${tab}
                    schema=${schema}
                    draft=${draft}
                    owner=${group}
                    contour=${contour}
                    group=${null}
                    effective=${effective}
                    below=${below}
                    catalog=${catalog}
                    codex=${codex}
                    trait=${trait}
                    model=${model}
                    strikes=${strikes}
                    offer=${offer}
                    accountsOn=${accountsOn}
                    wide=${wide}
                    offOf=${offOf}
                    line=${null}
                    followersOf=${null}
                    onSet=${set}
                    onBind=${setBind}
                    onModel=${(key) => setPicking(key)}
                    picker=${modelPicker}
                    preview=${preview}
                />
            </section>

            <${SessionLife}
                place="group"
                schema=${schema}
                draft=${draft}
                owner=${group}
                effective=${effective}
                below=${below}
                tab=${tab}
                groupName=""
                followersOf=${null}
                onSet=${set}
            />

            <section class="pzsec">
                <div class="pzsechead">
                    <span class="pzsectitle">Projects</span>
                    <span class="pzsecmeta">${projects.length} ${plural(projects.length, "project", "projects")}</span>
                </div>
                <div class="pzcard">
                    ${projects.length === 0 && html`
                        <div class="pzrow"><span class="pzhelp">No projects in this group yet.</span></div>
                    `}
                    ${projects.length > 0 && html`
                        <${DragRows}
                            items=${projects}
                            order=${order}
                            onOrder=${(ids) => setField("order", ids, { order: baseOrder })}
                            onDrop=${wide ? dropOn : null}
                            name=${(p) => `project ${p.name}`}
                            row=${(p) => {
                                const custom = storedOwnCount(p, accountsOn);
                                return html`
                                    <button class="pzgroupmain" type="button"
                                            onClick=${() => onForm({ kind: "project", mode: "edit", profile: contour, group, project: p })}>
                                        <span class="pzgroupname">${p.name}</span>
                                        ${custom > 0 && html`<span class="pzitemcustom">${custom} custom</span>`}
                                        <span class="chev">${Icon.chevron()}</span>
                                    </button>
                                `;
                            }}
                        />
                    `}
                    <div class="pzaddrow pzgroupfoot">
                        ${touched(draft, "order") && html`<span class="pzdraft">order not saved</span>`}
                        <button class="pzaddbtn" type="button" onClick=${() => onForm({ kind: "project", mode: "add", profile: contour, group })}>
                            ${Icon.plus()}Project
                        </button>
                    </div>
                </div>
            </section>

            ${found.length > 0 && html`
                <section class="pzsec">
                    <div class="pzsechead"><span class="pzsectitle">Found on disk</span></div>
                    <div class="pzcard">
                        ${found.map((d) => html`
                            <div class="pznear" key=${d.path}>
                                <span class="pznearpath">${d.path}</span>
                                ${marks(d) && html`<span class="pzhelp">${marks(d)}</span>`}
                                <span class="pzneardo">
                                    <button class="btn" type="button" onClick=${() => take(d)}>Add</button>
                                    <button class="btn" type="button" onClick=${() => hide(d)}>Hide</button>
                                </span>
                            </div>
                        `)}
                    </div>
                </section>
            `}

            <section class="pzsec">
                <div class="pzsechead"><span class="pzsectitle">Group</span></div>
                <div class="pzcard">
                    <div class="pzinputrow" data-unsaved=${touched(draft, "name") ? "1" : "0"}>
                        <span class="pzlblwrap">
                            <span class="pzname">Name</span>
                            ${touched(draft, "name") && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                        </span>
                        <input class="pzin" type="text" aria-label="Name"
                               value=${fieldOf(draft, group, "name") || ""}
                               onInput=${(e) => setField("name", e.target.value)} />
                    </div>
                    ${contours.length > 1 && html`
                        <div class="pzrow" data-key="profileId" data-unsaved=${touched(draft, "profileId") ? "1" : "0"}>
                            <span class="pzlblwrap">
                                <span class="pzname">Contour</span>
                                ${touched(draft, "profileId") && html`<span class="pzdotdraft" title="Unsaved"></span>`}
                            </span>
                            <div class="pzcontrol">
                                <${Segmented}
                                    options=${contours.map((p) => ({ id: p.id, label: p.name }))}
                                    value=${contourNow}
                                    isOwn=${touched(draft, "profileId")}
                                    compact=${true}
                                    ariaLabel="Contour"
                                    onPick=${(id) => setField("profileId", id, { profileId: contour.id })}
                                />
                                <span class=${move ? "pzhelp warn" : "pzhelp"}>${move ? move.said : routed
                                    ? "The directory picks the account on this machine: the group stays where its projects live."
                                    : "Moving the group moves all of its projects to the chosen contour."}</span>
                            </div>
                        </div>
                    `}
                </div>
            </section>

            <div class="pzdanger">
                <div class="pzdangertext">
                    <span class="pzdangertitle">Delete group</span>
                    ${projects.length === 0
                        ? html`<span class="pzdangersub">Removes the empty group from the map</span>`
                        : others.length > 0
                            ? html`
                                <span class="pzdangersub">Move its ${projects.length} ${plural(projects.length, "project", "projects")} to another group first:</span>
                                <div class="pzmovebtns">
                                    ${others.map((g) => html`
                                        <button key=${g.id} class="btn" type="button" onClick=${() => moveAll(g)}>${g.name}</button>
                                    `)}
                                </div>
                            `
                            : html`<span class="pzdangersub">Only an empty group can be deleted, and this contour has no other group</span>`}
                </div>
                ${projects.length === 0 && html`
                    <button class="pzdangerbtn" type="button" onClick=${async () => {
                        const result = await onRemove({ kind: "group", profile: contour, group });
                        if (result && result.ok) onClose();
                    }}>${DELETE}</button>
                `}
                ${projects.length > 0 && html`
                    <button class="pzdangerbtn" type="button" disabled>${DELETE}</button>
                `}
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

export function GroupLayer(props) {
    return html`<${Layer} label=${props.group.name}><${GroupSettings} ...${props} /><//>`;
}
