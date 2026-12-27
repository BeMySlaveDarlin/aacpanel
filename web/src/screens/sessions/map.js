// Profiles, groups and projects: whose project it is, where it lies and what is
// alive in it.

import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { BackHead, useBackClose } from "../../ui/back.js";
import { LaunchLine, drift, onStream } from "../../ui/launchline.js";
import { ownLabel } from "../../ui/own.js";
import { plural } from "../../format.js";
import { contourName } from "../../contour.js";
import { Icon } from "../../ui/icons.js";
import { useAction } from "../../actions/gate.js";
import { knows, whyNot } from "../../exec.js";
import { inOrder, sessionsOf } from "./of.js";

export { sessionsOf };
import { LiveLines, aboutOf } from "./blocks.js";
import { GhostCard, PastCard, namesOf } from "./sessioncard.js";
import { useArchiveSearch, useSessionsArchive } from "../../history.js";
import { spoke } from "../../agent.js";
import { ProjectDoor } from "../profiles/door.js";

// contoursOf returns which profile each session lives in.
export function contoursOf(profiles, sessions) {
    const byPath = new Map();
    const out = new Map();
    for (const profile of profiles) {
        for (const group of profile.groups) {
            for (const project of group.projects) {
                if (project.path) byPath.set(project.path, profile.profile);
                for (const s of sessionsOf(project, sessions)) out.set(s.session, profile.profile);
            }
        }
    }
    for (const s of sessions) {
        if (out.has(s.session)) continue;
        const known = s.cwd && byPath.get(s.cwd);
        if (known) out.set(s.session, known);
    }
    const byID = new Map((profiles || []).map((p) => [p.id, p.profile]));
    for (const s of sessions) {
        const named = s.contour && byID.get(s.contour);
        if (named) {
            out.set(s.session, named);
            continue;
        }
        if (s.profile) out.set(s.session, s.profile);
    }
    return out;
}

// personalOf names the personal contour of the map: the one it marks default,
// kept in the default config directory of the owner, or the first where none
// is. A session no contour of the map claims stands there, wherever the map
// puts it: taken for the first instead, it lands in a work contour on a
// machine whose map lists the personal one second. null for an empty map.
export function personalOf(profiles) {
    const local = (profiles || []).filter((p) => !p.remote);
    const found = local.find((p) => p.default) || local[0];
    return found ? found.profile : null;
}

// contourOfLive answers the contour a live session stands in on the wide
// screen, in its column and in the graph of the home alike: the one the map
// gives it, else the personal contour of the map, else the one the session
// names itself.
export function contourOfLive(profiles, sessions) {
    const where = contoursOf(profiles, sessions);
    const personal = personalOf(profiles);
    return (s) => where.get(s.session) || personal || contourName(s.profile);
}

// pagesOf returns the sessions laid out across the profile pages: each on the
// page of its contour, one whose contour has no page on the personal one.
export function pagesOf(profiles, sessions, names) {
    const where = contoursOf(profiles, sessions);
    const pages = names && names.length ? names : profiles.map((p) => p.profile);
    const out = new Map(pages.map((name) => [name, []]));
    const personal = personalOf(profiles);
    const localPage = contourName("");
    const fallback = out.has(personal) ? personal : out.has(localPage) ? localPage : (pages.length > 0 ? pages[0] : null);
    for (const s of sessions) {
        const page = out.get(where.get(s.session)) || (fallback !== null ? out.get(fallback) : null);
        if (page) page.push(s);
    }
    return out;
}

// placesOf returns where each session lives.
export function placesOf(profiles, sessions) {
    const places = new Map();
    for (const profile of profiles) {
        for (const group of profile.groups) {
            for (const project of group.projects) {
                for (const s of sessionsOf(project, sessions)) {
                    places.set(s.session, { profile: profile.profile, group: group.name });
                }
            }
        }
    }
    return places;
}

export function Groups({ profile, sessions, onOpen, exec }) {
    const [open, setOpen] = useState(() => new Set());
    const run = useAction();
    const ready = knows(exec, "session.open");
    const why = whyNot(exec, "session.open");

    const groups = profile.groups
        .map((group) => ({ ...group, shown: group.projects }))
        .filter((group) => group.shown.length > 0);

    if (groups.length === 0) return null;

    const toggle = (name) => setOpen((prev) => {
        const next = new Set(prev);
        if (next.has(name)) next.delete(name);
        else next.add(name);
        return next;
    });

    return html`
        <div class="grouphead">project groups</div>
        ${groups.map((group) => {
            const live = group.shown.filter((p) => sessionsOf(p, sessions).length > 0).length;
            const expanded = open.has(group.name);
            return html`
                <section class="stack" key=${group.name} data-open=${expanded ? "1" : "0"}>
                    <div class="stackhead">
                        <button class="stacktoggle" type="button" onClick=${() => toggle(group.name)}>
                            <span class="dot ${live > 0 ? "ok" : "off"}"></span>
                            <span class="stackname">${group.name}</span>
                            <span class="count">${live > 0
                                ? `${live} live`
                                : `${group.shown.length} ${plural(group.shown.length, "project", "projects")}`}</span>
                            <span class="chev">${Icon.chevron()}</span>
                        </button>
                    </div>
                    <div class="rows">
                        ${group.shown.map((p) => {
                            const own = sessionsOf(p, sessions);
                            const differs = p.own || [];
                            return html`
                                <div class="prow ${own.length > 0 ? "live" : ""}" key=${p.path}>
                                    <button class="pmain" type="button" onClick=${() => onOpen({ ...p, profile: profile.profile, contour: profile.id, group: group.name })}>
                                        <div class="r1">
                                            <span class="nm">${p.name}</span>
                                            <span class="dot ${own.length > 0 ? "ok" : "off"}"></span>
                                        </div>
                                        <div class="meta">
                                            <div class="mline"><span class="path">${p.path}</span></div>
                                            ${differs.length > 0 && html`
                                                <div class="mline pown">
                                                    ${differs.map((v) => html`<span class="ownchip" key=${v.key}>${ownLabel(v)}</span>`)}
                                                </div>
                                            `}
                                            ${own.length > 0 && html`
                                                <div class="mline">
                                                    <span>${own.length} ${plural(own.length, "live session", "live sessions")}</span>
                                                </div>
                                            `}
                                        </div>
                                        <span class="chev">${Icon.chevron()}</span>
                                    </button>
                                    <button
                                        class="iconbtn accent"
                                        type="button"
                                        aria-label=${own.length > 0 ? `open one more session of ${p.name}` : `open a session of ${p.name}`}
                                        disabled=${!ready}
                                        title=${ready ? "open a session" : why}
                                        onClick=${async () => {
                                            await run("session.open", p.session, { project: p.id });
                                        }}
                                    >${Icon.plus()}</button>
                                </div>
                            `;
                        })}
                    </div>
                </section>
            `;
        })}
    `;
}

// Project renders the project screen.
// openLabel names the press by where the session will live.
function openLabel(more, stream) {
    if (stream) return more ? "Open one more on the stream" : "Open on the stream";
    return more ? "Open one more in tmux" : "Open in tmux";
}

// How many conversations of the project a press shows more of.
const PROJECT_PAGE = 10;

export function Project({ project, profile, profiles, sessions, notes, exec, wait, onBack, onChat, limits }) {
    useBackClose(true, onBack);
    const [settings, setSettings] = useState(false);
    const [shown, setShown] = useState(PROJECT_PAGE);
    const search = useArchiveSearch(() => setShown(PROJECT_PAGE));

    const run = useAction();
    const own = inOrder(project, sessionsOf(project, sessions));
    const ready = knows(exec, "session.open");
    const why = whyNot(exec, "session.open");
    const opening = wait ? wait.of("open", project.session) : null;
    const past = useSessionsArchive({ limit: shown, project: project.id, contour: project.contour, profile: project.profile, q: search.q });
    const archive = past.kind === "ready" ? past.archive : null;
    const live = new Set(own.map((s) => s.sessionId).filter(Boolean));
    const earlier = ((archive && archive.rows) || []).filter((row) => spoke(row) && !live.has(row.sessionId));
    if (settings) return html`<${ProjectDoor} id=${project.id} sessions=${sessions} onClose=${() => setSettings(false)} />`;
    return html`
        <${BackHead} onBack=${onBack} label="to the projects">
            <h2>${project.name}</h2>
            <span class="path">${project.path}</span>
            <span class="where">${project.profile} · ${project.group}</span>
        <//>

        <${LaunchLine} line=${project.line} />
        ${own.flatMap((s) => drift(project.line, s)).map((said) => html`<p class="hint warn" key=${said}>${said}</p>`)}

        <div class="btnrow">
            <button
                class="btn primary"
                type="button"
                disabled=${!ready}
                onClick=${async () => {
                    await run("session.open", project.session, { project: project.id });
                }}
            >${openLabel(own.length > 0, onStream(project.line))}</button>
            <button class="btn" type="button" onClick=${() => setSettings(true)}>Settings</button>
        </div>
        ${!ready && html`<p class="hint warn">${why}</p>`}

        <section class="pjblock">
            <div class="pjhead"><span class="pjname">live</span><span class="pjgroup">${own.length || ""}</span></div>
            <${LiveLines} limits=${limits} list=${own} live=${sessions} notes=${notes} wait=${wait} onOpen=${onChat}
                          exec=${exec} profile=${profile} profiles=${profiles} known=${namesOf(project)} />
            ${opening && html`<${GhostCard} task=${opening} known=${namesOf(project)} />`}
            ${own.length === 0 && !opening && html`<p class="pjempty">There are no sessions of this project right now.</p>`}
        </section>

        <section class="pjblock pjquiet">
            <div class="pjhead"><span class="pjname">conversations</span>${archive && html`<span class="pjgroup">${archive.total}</span>`}</div>
            <input class="search archivesearch" type="search" aria-label="Find a conversation" placeholder="Conversation name"
                   spellcheck=${false} value=${search.query} onInput=${search.onInput} />
            ${past.kind === "loading" && html`<p class="pjempty">Reading the transcripts…</p>`}
            ${(past.kind === "failed" || past.kind === "unavailable") && html`<p class="pjempty">${past.error}</p>`}
            ${archive && earlier.length === 0 && html`<p class="pjempty">${search.q ? "No conversations match this name." : "No conversation of this project is kept on disk."}</p>`}
            ${earlier.map((row) => html`<${PastCard} key=${row.sessionId} row=${row} about=${aboutOf(row, project)} exec=${exec}
                                                    known=${namesOf(project)} onOpen=${(r) => onChat(r.name, r.sessionId)} />`)}
            ${archive && archive.total > shown && html`
                <button class="pjlink" type="button" onClick=${() => setShown(shown + PROJECT_PAGE)}>
                    ${Math.min(PROJECT_PAGE, archive.total - shown)} more
                    <span class="chev">${Icon.chevron()}</span>
                </button>
            `}
        </section>
    `;
}
