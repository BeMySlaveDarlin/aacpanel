// The left column of the sessions section: the switch of contours, and under
// the selected contour heading the blocks of its projects holding both live
// sessions and dimmed closed conversations in their hierarchy, with a bar to
// open the full archive below.
//
// A contour lays out its live sessions uncapped in blocks of their projects as
// the phone has them — a heading over every project, a card a session, in an
// order that does not follow their state: a place that moved whenever a
// session started or stopped working could not be learned, and the eye and
// the arrow keys go down the column by those places. Closed conversations fill
// the remaining budget up to the configured card count newest-first (plus any
// closed in the last 5 minutes) inside their projects and under their parents.
import { useCallback, useEffect, useMemo, useState } from "preact/hooks";

import { html } from "../html.js";
import { Icon } from "../ui/icons.js";
import { knows } from "../exec.js";
import { useAction } from "../actions/gate.js";
import { liveOf, settled } from "../catchup.js";
import { accountGroups, contourOf, limitGroups, LimitGroup, windowTone, CODEX_NO_WEEK, CODEX_REACHED } from "../screens/sessions/limits.js";
import { contourName } from "../contour.js";
import { useContourChips } from "../data/plugins.js";
import { PluginStrip } from "../ui/pluginchips.js";
import { pageNames, useProfilePage } from "../screens/sessions/pages.js";
import { contourOfLive } from "../screens/sessions/map.js";
import { kinOf, layoutOf } from "../screens/sessions/kin.js";
import { comparePins, pinAt } from "../screens/sessions/pin.js";
import { useFolds } from "../screens/sessions/folds.js";
import { spoke } from "../agent.js";
import { LiveLines, aboutOf, blockItems, headed, knownOf, liveBlocksOf, splitNotes, stateOf, useAnswers } from "../screens/sessions/blocks.js";
import { GhostCard, HeadActs } from "../screens/sessions/sessioncard.js";
import { NewSessionList, newSessionGroups } from "../screens/sessions/new.js";
import { useKeptScroll, useRecentTalks } from "../screens/sessions/place.js";
import { useSessionPrefs } from "../data/sessionprefs.js";
import { Popover } from "../ui/popover.js";
import { useMenu } from "../ui/menu.js";
import { plural } from "../format.js";
import { contourLabel, contourOnline, isRemote, nodeExec, nodeIdOf, nodeStateForContour, orderContourNames, stripKey } from "../nodes.js";
import { ClosedMenu, ProjectMenu, liveMenuOf } from "./sessionmenu.js";

// Minimum rows fetched from archive when closed cards are hidden so closed
// parents remain available for ParentStub fallbacks.
const ARCHIVE_MIN_ASK = 20;

// ContourTabs is the switch of the column, as the tabs of the phone are: a tab
// a contour, and the column shows the one pressed. live and waits, maps by
// name, give how many of a contour's sessions are open, said after its name,
// and how many of them wait for the person, a dot before it.
export function ContourTabs({ names, current, onPick, live, waits, label = (n) => n, offline = null }) {
    return html`
        <div class="dkpick" role="tablist" aria-label="contours">
            ${names.map((name) => {
                const open = live.get(name) || 0;
                const waiting = waits.get(name) || 0;
                const title = label(name);
                const down = Boolean(offline && offline.has(name));
                const said = [title, down && "no connection", open > 0 && `${open} open`, waiting > 0 && `${waiting} waiting for you`].filter(Boolean).join(", ");
                return html`
                    <button class=${`dkpickbtn${down ? " node-offline" : ""}`} key=${name} type="button" role="tab" title=${said} aria-label=${said}
                            aria-selected=${name === current ? "true" : "false"}
                            onClick=${() => onPick(name)}>
                        ${waiting > 0 && html`<span class="waitn" aria-hidden="true"><i></i></span>`}
                        <span class="dkpickname">${title}</span>
                        <span class="dkpickn" aria-hidden="true">${open}</span>
                    </button>
                `;
            })}
        </div>
    `;
}

// raising lists the sessions being started that are not in the snapshot yet.
export function raising(sessions, opening, at) {
    const names = (sessions || []).map((s) => s.session);
    return (opening || []).filter((task) => !settled(task, names, at));
}

// orderOf lays the live sessions out in the order of the project map: the
// projects as the person arranged them, the sessions no project holds after
// them, and sessions of one place by name. The snapshot lists sessions by how
// full they are, which changes by the minute.
export function orderOf(sessions, map, wait = null) {
    const rank = new Map();
    const byPath = new Map();
    for (const entry of map || []) {
        for (const group of entry.groups || []) {
            for (const project of group.projects || []) {
                if (!rank.has(project.id)) rank.set(project.id, rank.size);
                if (project.path && !byPath.has(project.path)) byPath.set(project.path, rank.get(project.id));
            }
        }
    }
    const place = (s) => {
        if (s.project && rank.has(s.project.id)) return rank.get(s.project.id);
        if (s.cwd && byPath.has(s.cwd)) return byPath.get(s.cwd);
        return Number.MAX_SAFE_INTEGER;
    };
    const ordered = [...(sessions || [])].sort((a, b) => place(a) - place(b)
        || String(a.session).localeCompare(String(b.session)));
    if (!ordered.some((s) => pinAt(s, wait))) return ordered;
    const pageOf = contourOfLive(map || [], ordered);
    const contours = new Map((map || []).map((p) => [p.profile, []]));
    for (const s of ordered) {
        const page = pageOf(s);
        if (!contours.has(page)) contours.set(page, []);
        contours.get(page).push(s);
    }
    return [...contours.values()].flatMap((list) => {
        const { rootOf } = kinOf(list);
        const roots = list.filter((s) => rootOf(s) === s && pinAt(s, wait))
            .sort((a, b) => comparePins(pinAt(a, wait), pinAt(b, wait)));
        return [...roots.flatMap((root) => [root, ...list.filter((s) => s !== root && rootOf(s) === root)]),
            ...list.filter((s) => !roots.includes(rootOf(s)))];
    });
}

// The desktop groups a subscription's windows while sharing the phone's
// details, so adding a provider needs no separate layout. A contour with
// accounts has a chip an account (see accountGroups), and a chip opens its
// account in the page of the accounts (onAccount).
export function ContourLimits({ limits, name, profiles, accounts = [], sessions, stale = false, onAccount }) {
    const [opened, setOpened] = useState(null);
    const close = useCallback(() => setOpened(null), []);
    const toggle = (key, event) => {
        const reading = event.currentTarget.getBoundingClientRect();
        const row = event.currentTarget.closest(".dklimitrow").getBoundingClientRect();
        setOpened((current) => current && current.key === key ? null : { key, x: reading.left + reading.width / 2 - row.left });
    };
    const id = ((profiles || []).find((p) => p.profile === name) || {}).id || 0;
    const c = accounts.length > 0 ? null : contourOf(limits, name, id);
    const rank = { ok: 0, warn: 1, crit: 2 };
    const worst = (group) => Math.max(...group.windows.map((window) => rank[windowTone(window.data)]));
    const groups = (accounts.length > 0 ? accountGroups(accounts, sessions, stale) : limitGroups(c, stale)).sort((a, b) => worst(b) - worst(a));
    const missing = [c?.codex && !c.codex.sevenDay && CODEX_NO_WEEK,
        c?.codex?.reached && CODEX_REACHED].filter(Boolean).join(" · ");
    return html`
        <div class="dklimitsummary">
            <div class="dklimitrow" role="group" aria-label=${`the limits of contour ${contourLabel(name, profiles)}`}>
                ${groups.map((group) => html`<${LimitGroup} key=${group.agent} group=${group} chip
                    opened=${opened} onToggle=${toggle} onClose=${close} onAccount=${onAccount} />`)}
                ${groups.length === 0 && html`<span class="dklimitnone" title=${missing || undefined}>no numbers yet</span>`}
                ${groups.length > 0 && c && c.codex && !c.codex.sevenDay && html`<span class="dklimitnone">${CODEX_NO_WEEK}</span>`}
            </div>
        </div>
    `;
}

// NewSession starts a session in a project of the contour: the plus of its
// heading drops the projects of its map, grouped as the map groups them, and
// a press starts the session the way the projects panel does. The home
// project is left out while its session lives: the host has one.
function NewSession({ name, label = "", entry, snapshot, exec }) {
    const [open, setOpen] = useState(false);
    const close = useCallback(() => setOpen(false), []);
    const groups = newSessionGroups(entry, snapshot);
    if (groups.length === 0) return null;
    const shown = label || name;
    return html`
        <span class="dknewctl">
            <button class=${`dknew${open ? " on" : ""}`} type="button" aria-expanded=${open ? "true" : "false"}
                    aria-label=${`a new session in contour ${shown}`} data-tip="New session"
                    onClick=${() => setOpen(!open)}><${Icon.plus} /></button>
            <${Popover} open=${open} onClose=${close} label=${`a new session in contour ${shown}`}>
                <div class="dknewpop">
                    <div class="dknewhead">A new session in ${shown}</div>
                    <${NewSessionList} entry=${entry} snapshot=${snapshot} exec=${exec} onClose=${close} desktop />
                </div>
            <//>
        </span>
    `;
}

// ProjectHead names the project of a block (see headed): its name, the group
// of the map it stands in, and its controls — a new session in it, its pause
// and a restart of all of it (see HeadActs). The heading opens the menu of
// the project on a right click: its pause, a new session, its terminal, its
// page in the settings of the map (onSettings, with where the page stands).
function ProjectHead({ block, entry, snapshot, exec, wait, onTerm, onSettings, folded, onToggle }) {
    const run = useAction();
    const menu = useMenu();
    const p = block.project;
    const sessions = snapshot?.sessions || [];
    const waits = block.live.filter((s) => stateOf(s, snapshot?.limits).tone === "wait").length;
    const start = p && !block.home ? () => {
        if (!knows(exec, "session.open")) return;
        return run("session.open", p.session || p.name, { project: p.id });
    } : null;
    const total = block.live.length + (block.closed ? block.closed.length : 0);
    const blockLabel = stripKey(block.name);
    return html`
        <div class="dkproj" onClick=${(event) => { if (!event.target.closest("button")) onToggle(); }}
             onContextMenu=${menu && p && menu(ProjectMenu, {
            project: p, profile: entry, sessions, exec, onNew: start, onTerm,
            onSettings: onSettings && entry ? () => onSettings({ contour: entry.id, project: p.id }) : null,
        }, `project ${blockLabel}`)}>
            <button class="dkprojname" type="button" data-tip=${blockLabel}
                    aria-expanded=${folded ? "false" : "true"} onClick=${onToggle}>
                <span class="dkprojchev" aria-hidden="true"><${Icon.chevron} /></span>
                <span class="dkprojlabel">${blockLabel}</span>
            </button>
            ${block.group && html`<span class="dkprojgroup">${block.group}</span>`}
            ${folded && html`<span class="dkprojcount">${total} ${plural(total, "session", "sessions")}</span>`}
            ${folded && waits > 0 && html`<span class="waitn dkwaitn" role="img" aria-label=${`${waits} waiting for you`}><i></i>${waits}</span>`}
            <${HeadActs} block=${block} profile=${entry} sessions=${sessions} exec=${exec} wait=${wait} />
        </div>
    `;
}

// ContourSection is one contour in the column: its heading in two rows — the
// name with how many of its sessions wait for the person, and at the edge the
// contour's actions as the phone has them over its page: its task registry
// (onTasks, with its entry of the map), its page in the settings of the map
// (onSettings) and a new session. A contour the map
// does not hold has neither a registry nor a page, and says so with the two
// buttons off. Then its projects, each under its heading, with the cards of
// their live sessions, the sessions those opened and the runs they started
// under them, and the sessions being raised in them. blocks holds the
// projects as the column lays them out.
function ContourSection({ name, label = "", entry, list, blocks, archive, folds, projectFolds, limits, map, snapshot, current, currentId, showClosed, onPick, onTerm, onSettings, onTasks, onPlugins, onOpenPlugin, activePlugin, exec, wait }) {
    const menu = useMenu();
    const remoteState = nodeStateForContour(name, entry, snapshot);
    const isOffline = Boolean(remoteState && remoteState.status !== "online");
    const pageExec = remoteState ? nodeExec(remoteState.node, remoteState) : exec;
    const shownLabel = label || name;
    const waits = isOffline ? 0 : list.filter((s) => stateOf(s, snapshot && snapshot.limits).tone === "wait").length;
    const pluginChips = useContourChips(remoteState ? 0 : (entry ? entry.id : 0), remoteState ? "" : name);
    const hasPluginAlert = pluginChips.some((c) => c.tone === "bad");
    const open = (session, id) => onPick({ name: session, id });
    const openClosed = (row) => onPick({ name: row.name, id: row.sessionId, archived: true, row });
    const menuOf = (s) => menu && menu(...liveMenuOf(s, {
        exec: pageExec, snapshot, wait, onOpen: () => open(s.session, s.sessionId),
        onTerm: remoteState ? null : onTerm, profile: entry,
    }));
    const closedMenuOf = (row) => menu && menu(ClosedMenu, {
        row, exec: pageExec, onOpen: () => openClosed(row), snapshot,
    }, `conversation ${stripKey(row.name)}`);
    const notes = splitNotes((snapshot && snapshot.sessionNotes) || [], (snapshot && snapshot.sessions) || []).own;
    const [folded, toggle] = projectFolds;
    return html`
        <section>
            <div class="dkcontour dklimhead">
                <div class="dkcontourrow">
                    <span class="dkcontourname">${shownLabel}</span>
                    ${waits > 0 && html`
                        <span class="waitn dkwaitn" data-tip=${`${waits} ${plural(waits, "session waits", "sessions wait")} for you`}>
                            <i></i>${waits}
                        </span>
                    `}
                    <span class="dkcontouracts" role="group" aria-label=${`the actions of contour ${shownLabel}`}>
                        ${remoteState
                            ? html`
                                <a class="dkopen" href=${remoteState.node.address} target="_blank" rel="noopener noreferrer"
                                   data-tip=${`Open ${remoteState.node.name}`} aria-label=${`Open ${remoteState.node.name}`}>
                                    <${Icon.globe} /><span>Open ${remoteState.node.name}</span>
                                </a>
                                ${entry && !entry.placeholder && html`
                                    <${NewSession} name=${name} label=${shownLabel} entry=${entry} snapshot=${snapshot} exec=${pageExec} />
                                `}
                            `
                            : html`
                                ${onPlugins && html`
                                    <button class="dknew plg-dknew-btn" type="button" aria-label="Plugins" data-tip="Plugins"
                                            onClick=${() => onPlugins({ contour: entry ? entry.id : 0, name })}>
                                        <${Icon.plug} />
                                        ${hasPluginAlert && html`<span class="plg-dot-alert" aria-hidden="true"></span>`}
                                    </button>
                                `}
                                ${onTasks && html`
                                    <button class="dknew" type="button" aria-label="Tasks" data-tip="Tasks" disabled=${!entry}
                                            onClick=${() => onTasks(entry)}><${Icon.checklist} /></button>
                                `}
                                ${onSettings && html`
                                    <button class="dknew" type="button" aria-label="Profile" data-tip="Profile" disabled=${!entry}
                                            onClick=${() => onSettings({ contour: entry.id })}><${Icon.badge} /></button>
                                `}
                                <${NewSession} name=${name} label=${shownLabel} entry=${entry} snapshot=${snapshot} exec=${pageExec} />
                            `}
                    </span>
                </div>
                ${!remoteState && html`<${PluginStrip}
                    chips=${pluginChips}
                    variant="dk-contour-strip"
                    active=${activePlugin}
                    onOpen=${(chip, seg) => onOpenPlugin && onOpenPlugin({ contour: entry ? entry.id : 0, name, plugin: chip, view: (seg && seg.view) || "" })}
                />`}
            </div>
            ${remoteState && remoteState.banner && html`
                <p class="stale-note"><span class="dot warn"></span>${remoteState.banner}</p>
            `}
            ${remoteState && remoteState.commonNotes.map((note) => html`<p class="hint warn" key=${note}>${note}</p>`)}
            <div class=${isOffline ? "node-muted" : undefined}>
            ${blocks.map((block) => {
                const known = knownOf(block);
                const closed = headed(block) && folded.has(block.key);
                return html`
                    <div class="dkblock" key=${block.key}>
                        ${headed(block) && html`<${ProjectHead} block=${block} entry=${entry} snapshot=${snapshot} exec=${pageExec} wait=${wait}
                                                                onTerm=${remoteState ? null : onTerm} onSettings=${remoteState ? null : onSettings} folded=${closed}
                                                                onToggle=${() => toggle(block.key)} />`}
                        <div class="dkprojectrows" hidden=${closed}>
                        <${LiveLines} list=${blockItems(block)} live=${snapshot?.sessions || []} past=${archive} limits=${limits} wait=${wait} notes=${notes}
                                      exec=${pageExec} profile=${entry} profiles=${map} project=${block.project} known=${known}
                                      folds=${folds} desk current=${current} currentId=${currentId} showClosed=${showClosed}
                                      menuOf=${menuOf} closedMenuOf=${closedMenuOf} onOpen=${open} onStub=${openClosed} />
                        ${block.ghosts.map((task) => html`<${GhostCard} key=${`+${task.target}`} task=${task} known=${known} />`)}
                        </div>
                    </div>
                `;
            })}
            ${blocks.length === 0 && !isOffline && html`<p class="dkempty">nothing live</p>`}
            </div>
        </section>
    `;
}

// ArchiveBar closes the contour column with the button to open the full archive
// panel and surfaces any archive fetch error.
function ArchiveBar({ past, onArchive }) {
    if (!onArchive && past.kind !== "error") return null;
    return html`
        <section class="dkshelf">
            <div class="dkshelfhead">
                <span class="dkshelftitle">archive</span>
                ${onArchive && html`
                    <button class="dkshelfall" type="button" onClick=${onArchive}>the archive <${Icon.chevron} /></button>
                `}
            </div>
            ${past.kind === "error" && html`<p class="dkempty">${past.error}</p>`}
        </section>
    `;
}

// contourOfTask finds the contour a session is being raised in: by the project
// it was opened from, then by its name among the projects of the map; nothing
// for one the map does not know.
function contourOfTask(task, map) {
    const project = task.params && task.params.project;
    for (const entry of map) {
        for (const group of entry.groups || []) {
            for (const p of group.projects || []) {
                if ((project && p.id === project) || (!project && p.session === task.target)) return entry.profile;
            }
        }
    }
    return "";
}

// contourOfTalk finds the contour of a conversation opened in the centre: a
// live one stands where its session stands (pageOf); a closed one stands in
// the contour of the map that holds its project, else in the one the
// collector names it by — through the id the limits give that name, or the
// name itself where there is no map. Nothing when its row is not at hand.
function contourOfTalk(talk, { all, pageOf, map, limits }) {
    const live = liveOf(all, talk);
    if (live) return pageOf(live);
    const row = talk && talk.row;
    if (!row) {
        if (!talk || !talk.profile) return "";
        const byProfile = ((limits && limits.contours) || []).find((c) => c.profile === talk.profile);
        const mapped = byProfile && map.find((e) => e.id === byProfile.contour);
        return mapped ? mapped.profile : contourName(talk.profile);
    }
    const project = row.project && row.project.id;
    const holder = project && map.find((e) => (e.groups || []).some((g) => (g.projects || []).some((p) => p.id === project)));
    if (holder) return holder.profile;
    const known = ((limits && limits.contours) || []).find((c) => c.profile === row.profile);
    const entry = known && map.find((e) => e.id === known.contour);
    return entry ? entry.profile : contourName(row.profile);
}

export function SessionColumn({ snapshot, limits, current, currentId, onPick, onTerm, onSettings, onTasks, onPlugins, onOpenPlugin, activePlugin = null, onNames, onShown, onOrder, onArchive, reveal, onRevealed, exec, wait, shareBanner = null }) {
    const all = (snapshot && snapshot.sessions) || [];
    // A row stops waiting with the head of its conversation, not at the next
    // snapshot.
    useAnswers();

    const map = (snapshot && snapshot.profileMap) || [];
    const names = useMemo(() => {
        const known = pageNames(map, limits);
        return orderContourNames(known.length ? known : [...new Set(all.map((s) => contourName(s.profile)))], map, all);
    }, [map, limits, all]);

    // A session that names no contour and that no contour of the map claims
    // stands in the personal contour of the map, as on the phone; with no map
    // at all, in the one the panel calls personal. Either way it stands in one
    // of names, so every live session has a tab to be found under.
    const pageOf = useMemo(() => contourOfLive(map, all), [map, all]);
    useEffect(() => { if (onNames) onNames(names); }, [names.join("\n")]);

    // The contour the switch stands on is kept as the phone keeps the page of
    // its sessions tab, under the same key: one device keeps one choice of
    // contour, as it keeps one set of folded projects. With none kept, or one
    // no longer among the contours, it is the first contour.
    const [shown, show] = useProfilePage(names);
    useEffect(() => { if (onShown) onShown(shown); }, [shown]);
    const keep = useKeptScroll(shown, ".dkscroll");

    // A conversation opened from outside the column — a push, home, a
    // terminal, the archive — moves the switch to its contour as a press on
    // its tab would, so its row stands lit and the arrow keys go on from it.
    // One whose contour has no tab leaves the switch where it is. It is read
    // once the snapshot is there, and once only: the shell lets go of it on
    // onRevealed, so the column drawn again later keeps the tab it was left on.
    useEffect(() => {
        if (!reveal || !snapshot) return;
        const contour = contourOfTalk(reveal, { all, pageOf, map, limits });
        if (names.includes(contour) && contour !== shown) show(contour);
        if (onRevealed) onRevealed();
    }, [reveal, snapshot]);

    const ordered = useMemo(() => orderOf(all, map, wait), [all, map, wait]);
    const list = ordered.filter((s) => pageOf(s) === shown);

    // What the switch says of every contour, shown or not: its open sessions
    // and those of them that wait for the person.
    const live = new Map();
    const waits = new Map();
    const offline = new Set();
    for (const n of names) {
        if (!contourOnline(n, snapshot)) offline.add(n);
    }
    for (const s of all) {
        const key = pageOf(s);
        live.set(key, (live.get(key) || 0) + 1);
        if (!offline.has(key) && stateOf(s, snapshot && snapshot.limits).tone === "wait") waits.set(key, (waits.get(key) || 0) + 1);
    }

    // A session being raised stands in its contour, and one the map does not
    // know in the contour shown, so it is seen while it comes up.
    const ghosts = raising(all, wait ? wait.opening() : [], (snapshot && snapshot.at) || 0);
    const opening = ghosts.filter((task) => [shown, ""].includes(contourOfTask(task, map)));

    // The rows of the contour as they stand: its projects in the order of the
    // map, a block each as the phone lays them out, and in a block its live
    // sessions with the sessions a session opened under it while their fold is
    // open. The arrow keys go down the same rows, block after block; a run and
    // a session still being raised are not among them.
    const entry = map.find((p) => p.profile === shown) || null;
    const isRemoteShown = isRemote(shown);
    const { prefs, kind: prefsKind } = useSessionPrefs();
    // Closed conversations are fetched for the contour shown, in snapshot order
    // for skip, so live sessions are never duplicated as closed cards. The ask
    // waits for the settings: its size depends on them.
    const shownNodeId = nodeIdOf(shown);
    const skip = all.filter((s) => nodeIdOf(s.session) === shownNodeId).map((s) => s.sessionId).filter(Boolean);
    const archiveAsk = prefs.showClosed ? Math.min(100, Math.max((prefs.listCards || 30) + 20, 50)) : ARCHIVE_MIN_ASK;
    const held = prefsKind === "idle" || (isRemoteShown && offline.has(shown)) || Boolean(entry && entry.placeholder);
    const contour = entry && entry.id;
    const { state: past, rowsOf } = useRecentTalks({ limit: archiveAsk, contour, profile: shown, skip, held });
    const archive = rowsOf(contour, shown);
    const recent = archive.filter(spoke);

    const folds = useFolds();
    const projectFolds = useFolds("aacpanel.project-folds");
    const [folded] = folds;
    const [projectsFolded] = projectFolds;
    const blocks = liveBlocksOf({
        profile: entry,
        sessions: list,
        recent,
        opening,
        wait,
        showClosed: prefs.showClosed,
        listCards: prefs.listCards,
        live: all,
    });
    const flat = blocks.flatMap((block) =>
        headed(block) && projectsFolded.has(block.key) ? [] : layoutOf(block.live, all, folded))
        .filter((e) => e.kind === "row").map((e) => e.s);

    useEffect(() => {
        if (onOrder) onOrder(flat.map((s) => ({ name: s.session, id: s.sessionId })));
    }, [flat.map((s) => s.session).join("\n")]);

    const labelOf = (n) => contourLabel(n, map);
    return html`
        <aside class="dkleft">
            ${shareBanner}
            <${ContourTabs} names=${names} current=${shown} onPick=${show} live=${live} waits=${waits} label=${labelOf} offline=${offline} />
            <div class="dkscroll" ref=${keep} role=${shown ? "tabpanel" : undefined} aria-label=${shown ? labelOf(shown) : undefined}>
                ${shown && html`
                    <${ContourSection} key=${shown} name=${shown} label=${labelOf(shown)} entry=${entry} list=${list} blocks=${blocks}
                                       archive=${archive} folds=${folds} projectFolds=${projectFolds} limits=${limits} map=${map}
                                       snapshot=${snapshot} current=${current} currentId=${currentId} showClosed=${prefs.showClosed}
                                       onPick=${onPick} onTerm=${onTerm} onSettings=${onSettings} onTasks=${onTasks}
                                       onPlugins=${onPlugins} onOpenPlugin=${onOpenPlugin} activePlugin=${activePlugin}
                                       exec=${exec} wait=${wait} />
                    ${!isRemoteShown && html`<${ArchiveBar} past=${past} onArchive=${onArchive} />`}
                `}
                ${!shown && ghosts.map((task) => html`<${GhostCard} key=${`+${task.target}`} task=${task} />`)}
                ${!shown && ghosts.length === 0 && html`<p class="dkempty">there are no live sessions</p>`}
            </div>
        </aside>
    `;
}
