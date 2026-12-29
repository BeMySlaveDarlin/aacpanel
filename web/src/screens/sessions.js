// The “Sessions” tab: one page per profile, paged by swipe.

import { useEffect, useLayoutEffect, useState } from "preact/hooks";

import { html } from "../html.js";
import { follow, liveOf } from "../catchup.js";
import { NotRecorded, Stale, Trouble } from "../ui/trouble.js";
import { plural } from "../format.js";
import { Icon } from "../ui/icons.js";
import { ContourDoor } from "./profiles/door.js";
import { useSessionPrefs } from "../data/sessionprefs.js";
import { spoke } from "../agent.js";
import { Chat } from "./chat.js";
import { blocksOf, ProjectBlock, RANK, splitNotes, stateOf, useAnswers } from "./sessions/blocks.js";
import { useFolds } from "./sessions/folds.js";
import { CardPieHost } from "./sessions/cardpie.js";
import { ProfileLimits } from "./sessions/limits.js";
import { pageNames, Pages, useProfilePage } from "./sessions/pages.js";
import { Past } from "./sessions/past.js";
import { useKeptScroll, useRecentTalks } from "./sessions/place.js";
import { pagesOf, Project } from "./sessions/map.js";
import { Tasks } from "./tasks.js";
import { ContourPlugins, PluginPage } from "./plugins.js";
import { contourLabel, contourOnline, isRemote, looksRemoteKey, nodeExec, nodeIdOf, nodeStateForContour, orderContourNames, useNodeTick } from "../nodes.js";
import { linkChat } from "../links.js";
import { ShareBanner, useShare } from "../share/ui.js";

// sessionChips reports that the sessions tab has no chips.
export function sessionChips() {
    return null;
}

// The default minimum floor asked of the archive when fetching recent spoken
// conversations; enlarged dynamically from the "Cards in the list" setting.
const RECENT_ASK = 20;

// Sessions renders the sessions tab, under the host of the pies of its cards.
export function Sessions(props) {
    const { snapshot, exec, wait, onTerm } = props;
    return html`
        <${CardPieHost} snapshot=${snapshot} exec=${exec} wait=${wait} onTerm=${onTerm}>
            <${SessionsTab} ...${props} />
        <//>
    `;
}

function SessionsTab({ snapshot, nodesLoading = false, error, ageSec, exec, wait, faults = [], onLayer, onChat, want, onWanted, pick, onUsage, onTerm, onAccount, onContour, onPlugins, shareArrival = 0 }) {
    useNodeTick();
    const share = useShare();
    const [project, setProject] = useState(null);
    useAnswers();

    const profiles = (snapshot && snapshot.profileMap) || [];
    const limits = (snapshot && snapshot.limits) || null;
    const allSessions = (snapshot && snapshot.sessions) || [];
    const names = orderContourNames(pageNames(profiles, limits), profiles, allSessions);
    const [profile, pickProfile] = useProfilePage(names);
    const contour = (profiles.find((p) => p.profile === profile) || {}).id || 0;
    const stale = ageSec === null || ageSec === undefined;

    const [past, setPast] = useState(false);
    const [settings, setSettings] = useState(0);
    const [tasks, setTasks] = useState(null);
    const [localPlugins, setLocalPlugins] = useState(null);

    const openPlugins = (target) => (onPlugins ? onPlugins(target) : setLocalPlugins({ kind: "list", ...target }));

    const [shown, setShown] = useState([]);

    const [chat, setChat] = useState(null);
    const openChat = (name, id) => {
        if (share && share.pending) share.pick();
        if (pick) pick({ name, id: id || null });
        else setChat({ name, id: id || null });
    };

    useEffect(() => {
        if (!shareArrival || !share || !share.pending) return;
        setChat(null);
        setProject(null);
        setPast(false);
        setSettings(0);
        setTasks(null);
        setLocalPlugins(null);
    }, [shareArrival]);

    useEffect(() => {
        if (share && share.picked && !chat && !pick) share.unpick();
    }, [Boolean(share && share.picked), Boolean(chat)]);

    useEffect(() => {
        if (!want) return;
        const target = {
            name: want.name,
            id: want.id || null,
            toAct: want.toAct || null,
            ...(want.archived ? { archived: true } : {}),
            ...(want.profile ? { profile: want.profile } : {}),
        };
        if (pick) pick(target);
        else setChat(target);
        if (onWanted) onWanted();
    }, [want, onWanted, pick]);

    // The open conversation follows its session: to a new name when it is
    // renamed, to a new conversation when it is restarted.
    const chatLive = chat ? liveOf((snapshot && snapshot.sessions) || [], chat) : null;
    const missingRemote = Boolean(chat && looksRemoteKey(chat.name) && !nodesLoading && !isRemote(chat.name) && !chatLive);
    useEffect(() => {
        if (missingRemote) setChat(null);
    }, [missingRemote]);
    useEffect(() => {
        if (!chat || missingRemote) return;
        const next = follow((snapshot && snapshot.sessions) || [], chat);
        if (next !== chat) setChat(next);
    }, [chat, missingRemote, snapshot]);

    const layer = Boolean(project) || past || Boolean(chat && !missingRemote) || Boolean(localPlugins);
    useEffect(() => {
        if (onLayer) onLayer(layer);
    }, [layer, onLayer]);

    const showingList = !(chat && !missingRemote) && !settings && !tasks && !project && !past && !error && !localPlugins;
    const isRemotePage = isRemote(profile);
    const activeRemoteState = isRemotePage ? nodeStateForContour(profile, profiles.find((p) => p.profile === profile) || null, snapshot) : null;
    useEffect(() => {
        if (!onContour) return undefined;
        onContour(showingList && !isRemotePage ? { id: contour, name: profile } : null);
        return () => onContour(null);
    }, [showingList, isRemotePage, contour, profile, onContour]);

    useLayoutEffect(() => {
        if (onChat) onChat(Boolean(chat && !missingRemote));
        return () => { if (onChat) onChat(false); };
    }, [Boolean(chat && !missingRemote), onChat]);

    const { prefs, kind: prefsKind } = useSessionPrefs();
    // The ask waits for the settings: its size depends on them.
    const archiveAsk = prefs.showClosed ? Math.min(100, Math.max((prefs.listCards || 30) + 20, 50)) : RECENT_ASK;
    const activeNodeId = nodeIdOf(profile);
    const skip = allSessions.filter((s) => nodeIdOf(s.session) === activeNodeId).map((s) => s.sessionId).filter(Boolean).sort();
    const holdArchive = prefsKind === "idle" || Boolean(activeRemoteState && activeRemoteState.status !== "online")
        || Boolean(profiles.find((p) => p.profile === profile && p.placeholder));
    const { rowsOf } = useRecentTalks({ limit: archiveAsk, profile, contour, skip, held: holdArchive });
    const recentOf = (name) => spoken(rowsOf((profiles.find((p) => p.profile === name) || {}).id, name));
    const recent = recentOf(profile);

    if (chat && !missingRemote) {
        if (looksRemoteKey(chat.name) && nodesLoading) {
            return html`<p class="hint">Connecting…</p>`;
        }
        return html`<${Chat}
            name=${chat.name}
            id=${chat.id}
            snapshot=${snapshot}
            live=${chatLive}
            exec=${exec}
            wait=${wait}
            archive=${recent.find((r) => r.sessionId === chat.id) || null}
            toAct=${chat.toAct || null}
            shareAccept=${Boolean(share && share.picked)}
            onBack=${() => setChat((cur) => (cur && cur.from) || null)}
            onUsage=${onUsage}
            onTerm=${isRemote(chat.name) ? null : onTerm}
            onOpenChat=${(talk) => setChat((cur) => {
                const next = talk.live
                    ? { name: talk.name, id: talk.id || null, follow: true }
                    : { name: talk.name, id: talk.id, archived: true, profile: talk.profile || "" };
                return linkChat(cur, next);
            })}
        />`;
    }

    if (localPlugins) {
        return localPlugins.kind === "list"
            ? html`<${ContourPlugins}
                contour=${localPlugins.contour}
                name=${localPlugins.name}
                onBack=${() => setLocalPlugins(null)}
                onOpenPlugin=${(target) => setLocalPlugins({ kind: "plugin", ...target })}
            />`
            : html`<${PluginPage}
                contour=${localPlugins.contour}
                name=${localPlugins.name}
                plugin=${localPlugins.plugin}
                view=${localPlugins.view}
                onBack=${() => setLocalPlugins(null)}
            />`;
    }
    if (settings) return html`<${ContourDoor} id=${settings} onClose=${() => setSettings(0)} />`;
    if (tasks) return html`<${Tasks} contour=${tasks.id} name=${tasks.profile} contours=${profiles} snapshot=${snapshot} onClose=${() => setTasks(null)} />`;

    // A project opened from the archive comes back to the archive: the project
    // is looked at before it.
    const sessionsNow = (snapshot && snapshot.sessions) || [];
    if (project) {
        return html`<${Project}
            project=${project}
            profile=${profiles.find((p) => p.id === project.contour) || null}
            profiles=${profiles}
            limits=${limits}
            sessions=${sessionsNow}
            notes=${splitNotes((snapshot && snapshot.sessionNotes) || [], sessionsNow).own}
            exec=${exec}
            wait=${wait}
            onBack=${() => setProject(null)}
            onChat=${openChat}
        />`;
    }

    if (past) {
        return html`<${Past}
            profile=${profile}
            contour=${contour}
            map=${profiles.find((p) => p.profile === profile) || null}
            sessions=${sessionsNow}
            onBack=${() => setPast(false)}
            onProject=${setProject}
            exec=${exec}
            chat=${openChat}
        />`;
    }

    if (error) {
        return html`
            <${Trouble} what="claude sessions" error=${error} hint="they are read by aacpanel-agent on the host — check whether it is running." />
            <${PastButton} onOpen=${() => setPast(true)} />
        `;
    }

    const sessions = (snapshot && snapshot.sessions) || [];
    const notes = splitNotes((snapshot && snapshot.sessionNotes) || [], sessions);
    const blind = sessions.length === 0 && notes.common.length > 0;

    const byPage = pagesOf(profiles, sessions, names);
    const ghosts = ghostsOf(profiles, wait.opening());
    const live = new Map([...byPage].map(([name, own]) => [name, own.length]));
    const waits = new Map([...byPage].map(([name, own]) => [
        name,
        contourOnline(name, snapshot) ? own.filter((s) => stateOf(s, limits).tone === "wait").length : 0,
    ]));

    return html`
        <${Stale} ageSec=${ageSec} />
        <${NotRecorded} faults=${faults} blocks=${["sessions"]} />
        <${Notes} list=${notes.common} />
        ${blind && html`
            <${Trouble}
                what="claude sessions"
                error="the session collector did not run — the list is empty not because there are no sessions"
                hint="they are counted by aacpanel-agent on the host — why it did not work is said in the line above."
            />
        `}

        ${share && share.pending && html`
            <${ShareBanner} bundle=${share.pending} hint="Tap a session" onDismiss=${share.dismiss} />
        `}

        <${Pages}
            names=${names}
            current=${profile}
            onPick=${pickProfile}
            onShown=${setShown}
            label=${(name) => contourLabel(name, profiles)}
            live=${live}
            waits=${waits}
            page=${(name) => html`
                <${Page}
                    key=${name}
                    name=${name}
                    label=${contourLabel(name, profiles)}
                    profile=${profiles.find((p) => p.profile === name) || null}
                    limits=${limits}
                    stale=${stale}
                    sessions=${profiles.length > 0 ? byPage.get(name) || [] : sessions}
                    everyone=${sessions}
                    snapshot=${snapshot}
                    opening=${profiles.length > 0 ? ghosts.get(name) || [] : wait.opening()}
                    recent=${recentOf(name)}
                    showClosed=${prefs.showClosed}
                    listCards=${prefs.listCards}
                    notes=${notes.own}
                    blind=${blind}
                    exec=${exec}
                    wait=${wait}
                    onProject=${setProject}
                    onChat=${openChat}
                    onPast=${() => setPast(true)}
                    onSettings=${setSettings}
                    onTasks=${setTasks}
                    onPlugins=${openPlugins}
                    onAccount=${onAccount}
                />
            `}
        />
    `;
}

// ghostsOf returns on whose page to show each session being raised.
export function ghostsOf(profiles, opening) {
    const out = new Map(profiles.map((p) => [p.profile, []]));
    const fallback = profiles.length > 0 ? profiles[0].profile : null;
    for (const task of opening) {
        const own = profiles.find((profile) => profile.groups
            .some((group) => group.projects.some((p) => p.session === task.target)));
        const page = out.get(own ? own.profile : fallback);
        if (page) page.push(task);
    }
    return out;
}

// The sections of a contour's page, in the order the list is read.
const SECTIONS = [
    { title: "pinned", tone: "", count: true, has: (b) => Boolean(b.pinnedAt) },
    { title: "needs you", tone: " pjwaits", count: true, has: (b) => !b.pinnedAt && b.rank === RANK.wait },
    { title: "sessions", tone: "", has: (b) => !b.pinnedAt && b.rank !== RANK.wait },
];

function Page({ name, label = "", profile, limits, stale, sessions, everyone, snapshot, opening, recent, showClosed = true, listCards = 30, notes, blind, exec, wait, onProject, onChat, onPast, onSettings, onTasks, onPlugins, onAccount }) {
    // The list scrolls in its page of the pager, or in the body where there is no
    // pager, as the limits read it (see useFold).
    const keep = useKeptScroll(name, ".pfpage, .body");
    const remoteState = nodeStateForContour(name, profile, snapshot);
    const offline = Boolean(remoteState && remoteState.status !== "online");
    const pageExec = remoteState ? nodeExec(remoteState.node, remoteState) : exec;
    const blocks = blocksOf({ profile, sessions, recent, opening, wait, limits, showClosed, listCards, live: everyone });
    const toProject = remoteState ? null : (project, group) => onProject({ ...project, profile: name, contour: profile ? profile.id : 0, group });
    // The same folds as the desktop column: one device keeps one set of folded projects.
    const [projectFolds, toggleProject] = useFolds("aacpanel.project-folds");
    const sections = offline
        ? [
            { title: "pinned", tone: "", count: true, has: (b) => Boolean(b.pinnedAt) },
            { title: "sessions", tone: "", has: (b) => !b.pinnedAt },
        ]
        : SECTIONS;
    return html`
        ${remoteState && remoteState.banner && html`
            <p class="stale-note"><span class="dot warn"></span>${remoteState.banner}</p>
        `}
        ${remoteState && html`<${Notes} list=${remoteState.commonNotes} />`}
        <${ProfileLimits} limits=${limits} profile=${name} label=${label} contour=${profile ? profile.id : 0} stale=${stale || offline}
                          entry=${profile} snapshot=${snapshot} exec=${pageExec} remote=${remoteState ? remoteState.node : null}
                          onTasks=${() => onTasks(profile)} onSettings=${onSettings}
                          onPlugins=${onPlugins} onAccount=${remoteState ? null : onAccount} />
        <div class=${offline ? "node-muted" : undefined}>
        ${blocks.length === 0
            ? !blind && !offline && html`<p class="empty">There are no live sessions.</p>`
            : sections.map((section) => {
                const list = blocks.filter(section.has);
                if (list.length === 0) return null;
                return html`
                    <div class=${`grouphead pjsection${section.tone}`} key=${section.title}>
                        ${section.title}${section.count && html`<span class="pjcount">${list.length}</span>`}
                    </div>
                    ${list.map((block) => html`
                        <${ProjectBlock} limits=${limits} key=${block.key} block=${block} profile=${profile} exec=${pageExec} wait=${wait} notes=${notes}
                                         live=${everyone} past=${recent} profiles=${snapshot?.profileMap || []} offline=${offline}
                                         onOpen=${onChat} onProject=${toProject}
                                         folded=${projectFolds.has(block.key)} onToggle=${() => toggleProject(block.key)}
                                         showClosed=${showClosed} />
                    `)}
                `;
            })}
        </div>
        ${remoteState
            ? html`<div ref=${keep}></div>`
            : html`<nav class="scfoot" ref=${keep}>
                <button class="scfootlink" type="button" onClick=${onPast}>All projects and archive<span class="chev">${Icon.chevron()}</span></button>
                ${profile && html`
                    <button class="scfootlink" type="button" onClick=${() => onSettings(profile.id)}>Contour settings<span class="chev">${Icon.chevron()}</span></button>
                `}
            </nav>`}
    `;
}

function PastButton({ onOpen }) {
    return html`
        <button class="crumb wide" type="button" onClick=${onOpen}>
            session archive
            <span class="chev">${Icon.chevron()}</span>
        </button>
    `;
}

// spoken drops the conversations that never said a word. A transcript can hold
// nothing but a snapshot of file history or a summary, and a codex thread may
// never have run a turn, and a card for one names a talk that never happened.
// The archive counts and pages every conversation it has; which of them are
// worth a card is the screen's question.
export function spoken(rows) {
    return (rows || []).filter(spoke);
}

const NOTES_SHOWN = 3;

function Notes({ list }) {
    const [all, setAll] = useState(false);
    if (!list || list.length === 0) return null;

    const shown = all ? list : list.slice(0, NOTES_SHOWN);
    const rest = list.length - shown.length;
    return html`
        <div class="notes">
            ${shown.map((note) => html`<p class="hint warn" key=${note}>${note}</p>`)}
            ${rest > 0 && html`
                <button class="ghost" type="button" onClick=${() => setAll(true)}>
                    ${rest} more ${plural(rest, "note", "notes")}
                </button>
            `}
        </div>
    `;
}
