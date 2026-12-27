// The sessions of a contour as blocks of their projects. A person thinks in
// projects — "is aacpanel waiting for me", not "is session four" — so a block
// holds a project's live sessions as rows and its last conversation, and the
// list puts pinned groups first, then what needs the person, and the rest
// in the order of the map.

import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { plural } from "../../format.js";
import { Icon } from "../../ui/icons.js";
import { sessionsOf } from "./of.js";
import { itemKey, kinLabel, kinOf, layoutOf, openedLabel } from "./kin.js";
import { useFolds } from "./folds.js";
import { shownName } from "../../agent.js";
import { stripKey } from "../../nodes.js";
import { listen } from "../chat/answered.js";
import { stamp, when } from "./card.js";
import { stateOf } from "./state.js";
import { GhostCard, Glyph, HeadActs, PastCard, SessionCard, nameOf, namesOf } from "./sessioncard.js";
import { comparePins, pinAt } from "./pin.js";

// The most pressing state of a block: who waits for the person, who works —
// on an answer or in its background — and who is quiet.
export const RANK = { wait: 0, busy: 1, quiet: 2 };

// Default visible card budget (live sessions plus freshest closed cards) and
// the 5-minute window during which any newly closed conversation stays visible.
export const LIST_CARDS_DEFAULT = 30;
export const RECENT_WINDOW_MS = 5 * 60 * 1000;

// A message that says nothing about the work: "go on", "yes", the word a
// restart opens with. The card is named by the last one that says something.
const ABOUT_MIN = 12;

export { stateOf };

// splitNotes sorts the collector notes by whom they are addressed to: a note
// that opens with the name of a live session goes on its card.
export function splitNotes(notes, sessions) {
    const live = new Set(sessions.map((s) => s.session));
    const own = new Map();
    const common = [];

    for (const note of notes || []) {
        const at = note.indexOf(":");
        const name = at > 0 ? note.slice(0, at) : "";
        if (name && live.has(name)) {
            const text = note.slice(at + 1).trim();
            own.set(name, [...(own.get(name) || []), text]);
            continue;
        }
        common.push(note);
    }
    return { own, common };
}

// useAnswers redraws a list of sessions when an answer from this page marks a
// session answered, or the mark goes: the list stands beside the conversation
// at a desk, and the row should stop waiting with the head of it, not at the
// next snapshot.
export function useAnswers() {
    const [, redraw] = useState(0);
    useEffect(() => listen(() => redraw((n) => n + 1)), []);
}

export { stopsOf } from "../chat/head.js";

// intentOf returns the first message a project opens with, as its launch line
// names it: a conversation is not named by the words it was opened with.
function intentOf(project) {
    const words = (project && project.line && project.line.words) || [];
    const said = words.find((w) => w.key === "intent");
    return said ? said.text.trim() : "";
}

// aboutOf names an archived conversation by the last thing the person said in
// it that says something: not a slash command, not the project's opening
// message, and not a word or two.
export function aboutOf(row, project) {
    const intent = intentOf(project);
    const said = (row && row.prompts) || [];
    for (let i = said.length - 1; i >= 0; i--) {
        const text = String(said[i] || "").trim();
        if (text.length < ABOUT_MIN || text.startsWith("/") || (intent && text === intent)) continue;
        return text;
    }
    return "";
}

// projectsIn lists the projects of a contour's map in its order, each with the
// name of the group it stands in.
function projectsIn(profile) {
    const out = [];
    for (const group of (profile && profile.groups) || []) {
        for (const project of group.projects || []) out.push({ project, group: group.name });
    }
    return out;
}

// asClosedItem wraps an archive row as a tree node for kinOf and layoutOf.
// Explicit null on project prevents sessionsOf from guessing by name.
export function asClosedItem(row) {
    return {
        ...row,
        session: row.name,
        project: row.project || null,
        startedAt: row.startedAt || row.lastAt || "",
        closed: true,
        row,
    };
}

// blockItems returns the combined live and closed items rendered in a block.
export function blockItems(block) {
    return [...(block.live || []), ...(block.closed || [])];
}

// selectClosed chooses which archived conversations join a contour list:
// newest-first up to max(0, listCards - sessions.length), plus any closed
// within RECENT_WINDOW_MS even when live sessions fill or exceed listCards.
// A closed session is a name, not a conversation: a restart, a reset or a
// switch of agent ends a conversation while its session goes on under the
// same name. So a conversation whose name a live session holds does not
// stand in the list, and of the closed ones of one name in one project only
// the freshest does.
export function selectClosed({ sessions = [], recent = [], showClosed = true, listCards = LIST_CARDS_DEFAULT, now = Date.now(), live = null } = {}) {
    if (!showClosed) return [];
    const liveIds = new Set((live || sessions).map((s) => s.sessionId).filter(Boolean));
    const liveNames = new Set((live || sessions).map((s) => s.session).filter(Boolean));
    const closedAt = (row) => Date.parse((row && (row.lastAt || row.startedAt)) || "") || 0;
    const seen = new Set();
    const sorted = [];
    for (const row of [...(recent || [])].filter(Boolean).sort((a, b) => closedAt(b) - closedAt(a))) {
        if ((row.sessionId && liveIds.has(row.sessionId)) || (row.name && liveNames.has(row.name))) continue;
        const key = row.sessionId || `${row.name}\0${row.lastAt || ""}`;
        const named = row.name ? `${row.project?.name || row.cwd || ""}\0${row.name}` : "";
        if (seen.has(key) || (named && seen.has(named))) continue;
        seen.add(key);
        if (named) seen.add(named);
        sorted.push(row);
    }
    const n = Number(listCards);
    const cap = Number.isFinite(n) && n > 0 ? Math.trunc(n) : LIST_CARDS_DEFAULT;
    const quota = Math.max(0, cap - sessions.length);
    return sorted.filter((row, index) => {
        if (index < quota) return true;
        const at = closedAt(row);
        return at > 0 && now - at <= RECENT_WINDOW_MS;
    });
}

// liveBlocksOf lays the sessions of a contour out as blocks of their
// projects, in the order of the map: every live session and selected closed
// conversation in the block of its project, and a session being raised in the
// block of the project it is raised in; items no project holds stand in blocks
// of their own after them.
// A session another started — live or closed — stands in the block of the
// eldest of them, whatever its own project: the group is read as one.
export function liveBlocksOf({ profile, sessions = [], recent = [], opening = [], wait = null, showClosed = true, listCards = LIST_CARDS_DEFAULT, now = Date.now(), live = null } = {}) {
    const picked = selectClosed({ sessions, recent, showClosed, listCards, now, live });
    const closedItems = picked.map(asClosedItem);
    const combined = [...sessions, ...closedItems];
    const { rootOf } = kinOf(combined);
    const tops = combined.filter((s) => rootOf(s) === s);
    const projects = projectsIn(profile);
    const out = new Map();
    const put = (key, init) => {
        if (!out.has(key)) out.set(key, { key, live: [], closed: [], ghosts: [], home: false, ...init });
        return out.get(key);
    };
    const pushItem = (block, item) => {
        if (item.closed) block.closed.push(item);
        else block.live.push(item);
        block.home = block.home || Boolean(item.home);
    };

    const claimed = new Set();
    const raised = new Set();
    for (const { project, group } of projects) {
        const own = sessionsOf(project, tops);
        const ghosts = opening.filter((task) => !raised.has(task) && task.target === project.session);
        if (own.length === 0 && ghosts.length === 0) continue;
        const block = put(`p${project.id}`, { name: project.name, group, project });
        for (const s of own) {
            pushItem(block, s);
            claimed.add(itemKey(s));
        }
        for (const task of ghosts) {
            block.ghosts.push(task);
            raised.add(task);
        }
    }
    for (const s of tops) {
        if (claimed.has(itemKey(s))) continue;
        const key = s.closed
            ? (s.project && s.project.id ? `p${s.project.id}` : `d:${s.cwd || s.session}`)
            : `s:${s.session}`;
        const name = s.closed && s.project && s.project.name ? s.project.name : s.session;
        const group = s.closed
            ? ((s.project && s.project.group) || (s.home ? "the home session" : "outside the map"))
            : (s.home ? "the home session" : "outside the map");
        const block = put(key, { name, group, project: null });
        pushItem(block, s);
    }
    const blockOf = new Map();
    for (const block of out.values()) {
        for (const s of blockItems(block)) blockOf.set(itemKey(s), block);
    }
    for (const s of combined) {
        const root = rootOf(s);
        if (root !== s && blockOf.has(itemKey(root))) pushItem(blockOf.get(itemKey(root)), s);
    }
    for (const task of opening) {
        if (!raised.has(task)) put(`s:${task.target}`, { name: task.target, group: "", project: null }).ghosts.push(task);
    }
    // Only the pinned root and its children move. Moving its whole project
    // would lift unrelated sessions and mix the order of several pins.
    const pinned = [];
    const rest = [];
    for (const block of out.values()) {
        const roots = block.live.filter((s) => rootOf(s) === s && pinAt(s, wait));
        for (const root of roots) {
            const pinnedLive = block.live.filter((s) => rootOf(s) === root);
            const pinnedClosed = block.closed.filter((s) => rootOf(s) === root);
            pinned.push({ ...block, key: `pin:${root.session}`, live: pinnedLive, closed: pinnedClosed, ghosts: [],
                home: [...pinnedLive, ...pinnedClosed].some((s) => s.home), pinnedAt: pinAt(root, wait) });
        }
        block.live = block.live.filter((s) => !roots.includes(rootOf(s)));
        block.closed = block.closed.filter((s) => !roots.includes(rootOf(s)));
        if (block.live.length || block.closed.length || block.ghosts.length) rest.push(block);
    }
    return [...pinned.sort((a, b) => comparePins(a.pinnedAt, b.pinnedAt)), ...rest];
}

// blocksOf lays the sessions of a contour out as the blocks of the list: live
// sessions uncapped, with closed conversations filling up to listCards
// newest-first plus any closed in the last 5 minutes, each standing in its
// project and parent hierarchy. After the pins, a block that needs the person
// comes first; the rest keep the map's order whatever their activity.
export function blocksOf({ profile, sessions = [], recent = [], opening = [], wait = null, limits = null, showClosed = true, listCards = LIST_CARDS_DEFAULT, now = Date.now(), live = null } = {}) {
    // The snapshot follows context fill; names keep rows within a project
    // and outside the map from moving whenever their work changes.
    const ordered = [...sessions].sort((a, b) => a.session.localeCompare(b.session));
    const blocks = liveBlocksOf({ profile, sessions: ordered, recent, opening, wait, showClosed, listCards, now, live });
    for (const block of blocks) {
        const tones = block.live.map((s) => stateOf(s, limits).tone);
        block.rank = tones.includes("wait") ? RANK.wait
            : tones.includes("busy") || tones.includes("bg") || block.ghosts.length > 0 ? RANK.busy
                : RANK.quiet;
    }
    // liveBlocksOf supplies the map's order; only attention lifts an unpinned block.
    const attention = (b) => !b.pinnedAt && b.rank === RANK.wait ? 0 : 1;
    return blocks.sort((a, b) => comparePins(a.pinnedAt, b.pinnedAt) || attention(a) - attention(b));
}

// headed says whether a block stands under a heading of its own: every
// project of the map, a lone card or a quiet one included, and a group of
// two cards or more that no project holds. The heading says the project and
// carries its plus, so a card under it is the session alone; a lone session
// no project holds has no heading and reads by its whole name. Without the
// heading a card named as its project reads as a session outside the map.
export function headed(block) {
    return Boolean(block.project) || block.live.length + block.ghosts.length + (block.closed ? block.closed.length : 0) > 1;
}

// knownOf is what the heading of a block says of the names of its cards
// already: the session of its project, which they drop. A heading over cards
// no project holds says nothing of their names.
export function knownOf(block) {
    return namesOf(block.project);
}

// ProjectBlock is one project: a heading with its name, its group and its
// controls (see headed); its live sessions, those being raised and, with
// none, its last conversation. Given onToggle, the name folds the project the
// way the desktop column does — the folded heading keeps how many sessions it
// holds and who of them waits — and the page of the project moves to a button
// of the heading; the rows stay mounted so their own folds survive.
export function ProjectBlock({ block, profile, profiles, exec, wait, notes, live, past, onOpen, onProject, limits, folded = false, onToggle = null, showClosed = true, offline = false }) {
    const project = block.project;
    const known = knownOf(block);
    const sessions = live || block.live;
    const closed = headed(block) && folded;
    const count = block.live.length + (block.closed ? block.closed.length : 0);
    const waits = closed && !offline ? block.live.filter((s) => stateOf(s, limits).tone === "wait").length : 0;
    const toPage = project && onProject ? () => onProject(project, block.group) : null;
    const blockLabel = stripKey(block.name);
    return html`
        <section class=${`pjblock${block.live.length === 0 && block.ghosts.length === 0 ? " pjquiet" : ""}${closed ? " pjfolded" : ""}`}>
            ${headed(block) && html`
                <div class="pjhead">
                    ${onToggle
                        ? html`<button class="pjname" type="button" aria-expanded=${closed ? "false" : "true"}
                                       onClick=${onToggle}>${blockLabel}</button>`
                        : toPage
                        ? html`<button class="pjname" type="button" aria-label=${`project ${blockLabel}`}
                                       onClick=${toPage}>${blockLabel}</button>`
                        : html`<span class="pjname">${blockLabel}</span>`}
                    ${block.group && html`<span class="pjgroup">${block.group}</span>`}
                    ${closed && html`<span class="pjgroup pjfoldcount">${count} ${plural(count, "session", "sessions")}</span>`}
                    ${closed && waits > 0 && html`<span class="waitn" role="img" aria-label=${`${waits} waiting for you`}><i></i>${waits}</span>`}
                    <${HeadActs} block=${block} profile=${profile} sessions=${sessions} exec=${exec} wait=${wait}
                                 onPage=${onToggle ? toPage : null} />
                </div>
            `}
            <div class="pjrows" hidden=${closed}>
                <${LiveLines} limits=${limits} list=${blockItems(block)} live=${live} past=${past} notes=${notes} wait=${wait}
                              onOpen=${onOpen} exec=${exec} profile=${profile} profiles=${profiles} project=${project} known=${known}
                              showClosed=${showClosed} />
                ${block.ghosts.map((task) => html`<${GhostCard} key=${task.target} task=${task} known=${known} />`)}
            </div>
        </section>
    `;
}

// LiveLines lays out the live sessions of a project as cards: the sessions a
// session had the panel open stand a step in under it, behind a fold that is
// open until the person closes it and says who of them waits; the runs it
// started inside its work fold under it, closed; the sessions of a parent
// that closed stand under what is left of it. live is every live session the
// screen knows of, and past the closed conversations it has read: they tell a
// parent alive elsewhere from one that closed, and when it closed. known is
// what the heading over the cards says of their names already. A desk hands
// its own folds — its arrow keys go down the same rows — the conversation
// open beside the column (current), the menu of a card (menuOf) and how a
// closed parent opens (onStub).
export function LiveLines({ list, live = null, past = [], notes, wait, exec, onOpen, limits, profile = null, profiles = [], project = null, known = "",
    folds = null, desk = false, current = "", currentId = "", menuOf = null, closedMenuOf = null, onStub = null, showClosed = true }) {
    const own = useFolds();
    const [folded, fold] = folds || own;
    const projects = projectsIn(profile);
    // The service resolves worktrees to their main project's id. The same
    // sessionsOf lookup as the block also supports an unplaced snapshot. A
    // name that says its project already — the project's own session name,
    // or one that starts with it — is not marked twice.
    const projectName = (s) => {
        const at = projects.find((p) => sessionsOf(p.project, [s]).length)?.project || s.project;
        if (!at || !project || at.id === project.id) return "";
        const names = namesOf(at);
        const name = s.closed ? s.session : shownName(s);
        return names.includes(name) || nameOf(name, names) !== name ? "" : at.name;
    };
    const openStub = onStub || ((row) => onOpen && onOpen(row.name, row.sessionId));
    const card = (s, depth = 0, from = "", parent = "") => s.closed ? html`
        <${PastCard} key=${itemKey(s)} row=${s.row || s} about=${aboutOf(s.row || s, project)} exec=${exec}
                     known=${parent ? [parent, known] : known} projectName=${projectName(s)} depth=${depth} from=${from}
                     desk=${desk} current=${Boolean(currentId) && currentId === (s.row || s).sessionId}
                     onMenu=${closedMenuOf ? closedMenuOf(s.row || s) : null} onOpen=${openStub} />
    ` : html`
        <${SessionCard} key=${s.session} s=${s} depth=${depth} from=${from} limits=${limits} wait=${wait} exec=${exec}
                        profile=${profile} profiles=${profiles} notes=${notes && notes.get(s.session)}
                        known=${parent ? [parent, known] : known} projectName=${projectName(s)}
                        desk=${desk} current=${current === s.session} onMenu=${menuOf ? menuOf(s) : null}
                        onOpen=${(row) => onOpen && onOpen(row.session, row.sessionId)} />
    `;
    const row = (e) => {
        switch (e.kind) {
        case "fold":
            return html`<${OpenedFold} limits=${limits} key=${`fold:${itemKey(e.parent)}`} kids=${e.kids} hidden=${e.hidden} open=${e.open}
                                      depth=${e.depth} known=${known} onToggle=${() => fold(itemKey(e.parent))} />`;
        case "runs":
            return html`<${KinFold} limits=${limits} key=${`kin:${itemKey(e.parent)}`} kids=${e.kids} depth=${e.depth}
                                   line=${(s) => card(s, e.depth, "", e.parent.session)} />`;
        case "stub": {
            const parentRow = closedRow(past, e.parent);
            if (showClosed && parentRow) {
                return html`<${PastCard} key=${`stub:${e.parent}`} row=${parentRow} about=${aboutOf(parentRow, project)} exec=${exec}
                                         known=${known} desk=${desk} current=${Boolean(currentId) && currentId === parentRow.sessionId}
                                         onMenu=${closedMenuOf ? closedMenuOf(parentRow) : null} onOpen=${openStub} />`;
            }
            return html`<${ParentStub} key=${`stub:${e.parent}`} parent=${e.parent} row=${parentRow} onOpen=${openStub} />`;
        }
        default:
            return card(e.s, e.depth - 1, e.from || "", e.s.parent ? e.s.parent.session : "");
        }
    };
    return layoutOf(list, live, folded).map((e) => html`
        <div key=${`${e.kind}:${e.s ? itemKey(e.s) : (typeof e.parent === "string" ? e.parent : itemKey(e.parent))}`} class="pjtree">${row(e)}</div>
    `);
}

// waitsOf says who under a fold waits for the person: the one that does, by
// its name and the state its glyph is drawn from, or how many do. Its name
// drops its parent's part, or the project's (known), as its card does.
export function waitsOf(kids, limits = null, known = "") {
    const waiting = kids.filter((s) => !s.closed).map((s) => ({ s, state: stateOf(s, limits) })).filter((k) => k.state.tone === "wait");
    if (waiting.length === 0) return null;
    if (waiting.length > 1) return { count: waiting.length, name: "", state: waiting[0].state };
    const s = waiting[0].s;
    return { count: 1, name: nameOf(shownName(s), s.parent ? [s.parent.session, known] : known), state: waiting[0].state };
}

// Waits is what waitsOf found, in the colour of waiting: a closed fold does
// not hide a question. One that waits is its glyph and its name, several
// are a count.
export function Waits({ waits }) {
    if (!waits) return null;
    if (waits.count > 1) return html`<span class="scfoldwaits">${waits.count} wait for you</span>`;
    return html`<span class="scfoldwaits" title=${`${waits.name}: ${waits.state.text}`}><${Glyph} state=${waits.state} />${waits.name}</span>`;
}

// closedRow is the latest closed conversation of a session, by its name, among
// the ones a screen has read; null when it has read none.
export function closedRow(past, name) {
    return (past || []).find((row) => row.name === name) || null;
}

// OpenedFold heads the sessions a session had the panel open: how many, and
// who in their subtree waits for the person. Its count names only the
// children standing directly under it.
function OpenedFold({ kids, hidden, open, onToggle, limits, depth = 1, known = "" }) {
    return html`
        <button class="scfold" type="button" aria-expanded=${open ? "true" : "false"} style=${`--depth:${depth}`}
                onClick=${onToggle}>
            <span class=${`scfoldchev${open ? " open" : ""}`}>${Icon.chevron()}</span>
            <span class="scfoldtext">${openedLabel(kids)}</span>
            <${Waits} waits=${waitsOf(hidden, limits, known)} />
        </button>
    `;
}

// ParentStub holds the place of a parent that closed, over the sessions it
// opened: its name, struck through, and when it closed. Where the screen has
// read its conversation a press opens it, as a closed conversation opens.
function ParentStub({ parent, row, onOpen }) {
    const closed = row ? `closed ${when(stamp(row.lastAt))}` : "closed";
    const shown = stripKey(parent);
    if (!row || !onOpen) {
        return html`
            <div class="scstub"><span class="scstubname">${shown}</span><span class="scstubnote">${closed}</span></div>
        `;
    }
    return html`
        <button class="scstub" type="button" aria-label=${`open the closed conversation ${shown}`}
                onClick=${() => onOpen(row)}>
            <span class="scstubname">${shown}</span>
            <span class="scstubnote">${closed}</span>
            <span class="chev">${Icon.chevron()}</span>
        </button>
    `;
}

// KinFold holds the runs a session started inside its work under it, closed
// until the person opens it. A run that waits for the person stands outside
// the fold, where it is seen; the fold keeps the rest.
function KinFold({ kids, line, limits, depth = 1 }) {
    const [open, setOpen] = useState(false);
    const waiting = kids.filter((s) => !s.closed && stateOf(s, limits).tone === "wait");
    const rest = kids.filter((s) => !waiting.includes(s));
    return html`
        ${waiting.map((s) => line(s))}
        ${rest.length > 0 && html`
            <button class="scfold" type="button" aria-expanded=${open ? "true" : "false"} style=${`--depth:${depth}`}
                    onClick=${() => setOpen(!open)}>
                <span class=${`scfoldchev${open ? " open" : ""}`}>${Icon.chevron()}</span>
                <span class="scfoldtext">${waiting.length > 0 ? `${rest.length} more ${plural(rest.length, "run", "runs")}` : kinLabel(rest.length)}</span>
            </button>
            ${open && rest.map((s) => line(s))}
        `}
    `;
}
