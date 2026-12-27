// Waiting for an action to show up in the host snapshot.
import { useEffect, useRef, useState } from "preact/hooks";
import { isCodex } from "./agent.js";
import { isRemote, nodeIdOf, pollRemoteNode, remoteAt, remoteSessions, useNodeTick } from "./nodes.js";
import { openedBy } from "./screens/sessions/kin.js";

export const CATCH_UP_MS = 750;

export const CATCH_UP_LIMIT = 60000;

let held = null;

// noteAction starts the wait for what a confirmed action changes, as the
// person presses: the executor answers once the whole of it is done, and a
// move or a start takes seconds the screen would otherwise spend saying
// nothing. Until the executor answers the wait is in flight and does not run
// out.
export function noteAction(kind, target, params) {
    if (kind && target && held) held.start(kind, target, params);
}

// answerAction lands a wait in flight: an action done leaves it to the
// snapshot and to the ceiling from now on, a refused one takes it away —
// nothing is coming to wait for. A New that names the session it brought up
// is waited for by that name: a codex thread comes up under a name of its
// own, not the project's.
export function answerAction(kind, target, ok, named) {
    if (kind && target && held) held.answer(kind, target, ok, named);
}

// liveOf finds the live session a conversation on screen belongs to. A
// conversation is known by its id first: the session holding it is its own,
// under whatever name it goes now. By the name alone it is found only when it
// has no id yet, or when it was seen live and follows its session (see follow).
// An archived conversation can become live by its exact id. Its name alone
// cannot match: whatever is typed would go into a different conversation.
export function liveOf(sessions, target) {
    const list = sessions || [];
    if (!target) return null;
    if (target.id) {
        const own = list.find((s) => s.sessionId === target.id);
        if (own || target.archived || !target.follow) return own || null;
    }
    if (target.archived) return null;
    return list.find((s) => s.session === target.name) || null;
}

// follow keeps an open conversation on its session and returns the target to
// show, the same object when nothing moved. A renamed session keeps its
// conversation and changes its name; a restarted one keeps its name and starts
// a new conversation, and a conversation once seen live goes on to the new one
// — or the screen goes on showing the old feed under the live session's head.
export function follow(sessions, target) {
    const live = liveOf(sessions, target);
    if (!live) return target;
    const id = live.sessionId || target.id || null;
    if (target.follow && !target.archived && live.session === target.name && id === target.id) return target;
    return { ...target, name: live.session, id, follow: true, ...(target.archived ? { archived: false } : {}) };
}

export function ownName(name, session) {
    return name === session || new RegExp(`^${session.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}-\\d+$`).test(name);
}

function waitKey(kind, target) {
    return `${kind}:${target}`;
}

// identity tells one run of a session from the next one under the same name:
// a restarted claude session keeps its name, and only the conversation behind it
// changes; a switched one keeps its conversation too, and only where it lives
// changes.
function identity(s) {
    return `${(s && s.sessionId) || ""}|${(s && s.startedAt) || ""}|${(s && s.transport) || ""}`;
}

// expired says the snapshot never showed what the executor reported done.
function expired(task, now) {
    return !task.flying && now - task.answered > CATCH_UP_LIMIT;
}

export function settled(task, names, at = 0, ids = {}, pins = {}, sessions = []) {
    // The service lays the phase of a preparation over whatever snapshot it
    // has, so neither wait of one asks for a newer read of the host. A cancel
    // waits for the phase to go. A preparation waits for it to come: from then
    // on the row says how it stands and offers its cancel, which a wait kept
    // any longer would hold back; one taken with no phase to show for it — over
    // or cancelled meanwhile — ends with the next snapshot after the answer.
    if (task.kind === "cancel" || task.params?.prepare) {
        const row = sessions.find((s) => s.session === task.target);
        if (!row) return true;
        return task.kind === "cancel" ? !row.restartPhase : Boolean(row.restartPhase) || (!task.flying && at > task.seen);
    }
    if (at && task.seen && at <= task.seen) return false;
    if (task.kind === "close") return !names.includes(task.target);
    if (task.kind === "pin") {
        return !names.includes(task.target) || Boolean(pins[task.target]) === Boolean(task.params.on);
    }
    // Codex gives the replacement a new name. A disappearance alone could be
    // a close; wait for a new thread in the same place in the same contour.
    if (task.kind === "restart" && task.replacing) {
        const old = task.replacing;
        // Reload keeps the identity; the executor's answer proves it finished.
        if (task.params?.resume) return !task.flying && sessions.some((s) => s.session === task.target && s.sessionId === old.sessionId);
        return !names.includes(task.target) && sessions.some((s) => isCodex(s) && !s.outside
            && !task.before.includes(s.session) && (!task.named || s.session === task.named)
            && s.cwd === old.cwd && s.codexHome === old.codexHome
            && s.transport === old.transport
            && s.contour === old.contour && s.profile === old.profile && openedBy(s) === openedBy(old));
    }
    if (task.kind === "restart" || task.kind === "switch") {
        return names.includes(task.target) && ids[task.target] !== task.was;
    }
    if (task.named) return names.includes(task.named);
    return names.some((name) => !task.before.includes(name) && ownName(name, task.target));
}

export function useCatchUp(snapshot, refresh) {
    const [waits, setWaits] = useState({});
    const [ticks, tick] = useState(0);
    const nodeTick = useNodeTick();
    const alive = [...((snapshot && snapshot.sessions) || []), ...remoteSessions()];
    // A snapshot the executor woke the collector for comes within the second
    // of the one before it: the milliseconds tell them apart.
    const localAt = (snapshot && (snapshot.atMs || (snapshot.at || 0) * 1000)) || 0;

    const latest = useRef(null);
    latest.current = { alive, localAt, refresh };
    const waitsRef = useRef(waits);
    waitsRef.current = waits;

    const pollFor = (target) => {
        const nid = nodeIdOf(target);
        if (nid) pollRemoteNode(nid);
        else if (latest.current.refresh) latest.current.refresh();
    };

    useEffect(() => {
        const start = (kind, target, params) => {
            const now = latest.current;
            const live = now.alive.find((s) => s.session === target);
            const nid = nodeIdOf(target) || nodeIdOf(params && params.project);
            const seen = nid ? remoteAt(nid) : now.localAt;
            setWaits((prev) => ({
                ...prev,
                [waitKey(kind, target)]: {
                    kind,
                    target,
                    nodeId: nid,
                    params: params || {},
                    since: Date.now(),
                    flying: true,
                    seen,
                    before: now.alive.map((s) => s.session),
                    was: identity(live),
                    replacing: kind === "restart" && isCodex(live) ? live : null,
                },
            }));
            if (nid) pollRemoteNode(nid);
            else if (now.refresh) now.refresh();
        };
        const answer = (kind, target, ok, named) => {
            const key = waitKey(kind, target);
            setWaits((prev) => {
                const task = prev[key];
                if (!task || !task.flying) return prev;
                const next = { ...prev };
                const seen = task.nodeId ? remoteAt(task.nodeId) : latest.current.localAt;
                if (ok) next[key] = { ...task, flying: false, answered: Date.now(), ...(named ? { named } : {}),
                    ...(task.params.prepare ? { seen } : {}) };
                else delete next[key];
                return next;
            });
            if (ok) pollFor(target);
        };
        const hooks = { start, answer };
        held = hooks;
        return () => { if (held === hooks) held = null; };
    }, []);

    const busy = Object.keys(waits).length > 0;
    useEffect(() => {
        if (!busy) return undefined;
        const timer = setInterval(() => {
            tick((n) => n + 1);
            const active = Object.values(waitsRef.current);
            const remoteNodes = new Set();
            let needLocal = false;
            for (const task of active) {
                if (task.nodeId || isRemote(task.target)) remoteNodes.add(task.nodeId || nodeIdOf(task.target));
                else needLocal = true;
            }
            if (needLocal && refresh) refresh();
            for (const nid of remoteNodes) if (nid) pollRemoteNode(nid);
        }, CATCH_UP_MS);
        return () => clearInterval(timer);
    }, [busy, refresh]);

    // The ceiling must run even when a failed refresh leaves the same
    // snapshot on the screen.
    useEffect(() => {
        setWaits((prev) => {
            const names = alive.map((s) => s.session);
            const ids = Object.fromEntries(alive.map((s) => [s.session, identity(s)]));
            const pins = Object.fromEntries(alive.map((s) => [s.session, s.pinnedAt]));
            const next = {};
            let changed = false;
            for (const [key, task] of Object.entries(prev)) {
                const at = task.nodeId ? remoteAt(task.nodeId) : localAt;
                if (settled(task, names, at, ids, pins, alive) || expired(task, Date.now())) {
                    changed = true;
                    continue;
                }
                next[key] = task;
            }
            return changed ? next : prev;
        });
    }, [snapshot, nodeTick, ticks]);

    return {
        of: (kind, target) => waits[waitKey(kind, target)] || null,
        opening: () => Object.values(waits).filter((task) => task.kind === "open"),
        busy,
    };
}
