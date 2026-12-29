// Registry of state-changing actions: what to tell the person before it happens.

import { AGY_RESTART, AGY_STOP, CODEX_RESTART, agentName, canCloseOutside, isAgy, isCodex } from "../agent.js";
import { stopsOf } from "../screens/chat/head.js";
import { openedBy } from "../screens/sessions/kin.js";
import { pluginActionMeta } from "../data/pluginmeta.js";
import { isRemote, nodeOf, remoteSessions } from "../nodes.js";

let hostName = "";
let profileMap = null;
let liveSessions = [];
let servedAgents = null;

export function setHostName(name) {
    if (name) hostName = name;
}

// hostLabel returns the name to call the host by in texts.
export function hostLabel() {
    return hostName || "this machine";
}

// setProfileMap keeps the map the host last gave: the sheet of New reads
// from it which agent a project starts and whether its contour has codex.
export function setProfileMap(map) {
    profileMap = Array.isArray(map) ? map : null;
}

// setAgents keeps the agents the host serves, as its install chose them: the
// sheet of New offers those alone. A host that names none was installed
// before the choice, and serves every agent.
export function setAgents(list) {
    servedAgents = Array.isArray(list) ? list : null;
}

// serves tells whether the host serves the agent: a screen offers no start
// and no account of one the install left out.
export function serves(agent) {
    return !servedAgents || servedAgents.includes(agent);
}

export function completionSources() {
    return { profiles: profileMap, sessions: liveSessions };
}

// setLiveSessions keeps the live sessions the host last listed: the sheet of
// a close reads from them whether it closes a claude or a codex thread.
export function setLiveSessions(list) {
    liveSessions = Array.isArray(list) ? list : [];
}

function allLiveSessions() {
    return [...liveSessions, ...remoteSessions()];
}

function liveTarget(target, params) {
    const all = allLiveSessions();
    if (params && params.conversation) {
        const byConv = all.find((s) => s.sessionId === params.conversation);
        if (byConv) return byConv;
    }
    return all.find((s) => s.session === target);
}

// closeParams includes conversation only when another live session shares the
// same name (such as a conversion whose outgoing session has not ended yet),
// so close and kill reach the specific session while single-session closes
// keep empty params.
export function closeParams(s, state = null) {
    if (!s || !s.sessionId) return {};
    const list = state && Array.isArray(state.sessions) ? state.sessions : allLiveSessions();
    return list.filter((row) => row.session === s.session).length > 1 ? { conversation: s.sessionId } : {};
}

// codexTarget reports whether the live session an action names is a codex
// thread.
function codexTarget(target, params) {
    return isCodex(liveTarget(target, params));
}

// agyTarget reports whether the live session an action names is a Gemini
// session.
function agyTarget(target, params) {
    return isAgy(liveTarget(target, params));
}

// agyOutsideTarget reports whether the live session an action names is a
// Gemini session started outside the panel.
function agyOutsideTarget(target, params) {
    return canCloseOutside(liveTarget(target, params));
}

// parentOf names the session the live session an action names stands under.
function parentOf(target) {
    return openedBy(allLiveSessions().find((s) => s.session === target));
}

const AGENTS = [["claude", "Claude Code"], ["codex", "Codex"], ["agy", "Gemini"]];

// agentChoice is what the sheet of New offers: the agent the project starts,
// marked as the project's and picked already, and the other ones beside it for
// this start alone. Codex runs in the daemon of the project's contour, and
// Gemini in its contour home or bound account, so each is offered switched off
// with the reason where none is available. Claude is switched off alike where
// its contour has no directory of its own and no account of claude is bound.
// An agent the host does not serve is not offered at all, and a project of
// such an agent starts the first one it serves. The accounts of an agent
// switched off are not asked.
function agentChoice(target, params) {
    if (isRemote(target) || isRemote(params && params.project)) return null;
    const offered = AGENTS.filter(([value]) => serves(value));
    if (offered.length === 0) return null;
    const found = onTheMap(params && params.project);
    const mapped = found && (found.project.agent === "codex" || found.project.agent === "agy")
        ? found.project.agent : "claude";
    const own = offered.some(([value]) => value === mapped) ? mapped : offered[0][0];
    const noCodex = !found
        ? "the project is not on the map"
        : !found.contour.codexHome
            ? `contour ${found.contour.profile} has no codex home: AACP_CODEX_HOMES names none for it`
            : found.project.codexOff || "";
    const noAgy = !found ? "the project is not on the map" : found.project.agyOff || "";
    const off = { codex: noCodex, claude: found ? found.project.claudeOff || "" : "", agy: noAgy };
    const agent = {
        param: "agent",
        label: "agent to start",
        value: own,
        options: offered.map(([value, label]) => ({
            value,
            label,
            mark: found && value === mapped ? "project" : "",
            off: off[value],
        })),
    };
    return [agent, ...offered.filter(([value]) => !off[value]).map(([value]) => accountChoice(found, value))];
}

// CONTOUR stands for the start on the contour's own home where no account of
// the agent is bound to the project.
const CONTOUR = "";

// accountChoice is the account of the agent New starts on, asked while that
// agent is picked and only where the contour of the project has several of
// its accounts: the one the project is bound to taken and marked, the others
// beside it for this start. Where none is bound the start goes on the
// contour's own home as the map says, and that is taken. The pick goes by
// the account's name, and the contour's home with none.
function accountChoice(found, agent) {
    if (!found) return null;
    const accounts = (found.contour.accounts || []).filter((a) => a.agent === agent)
        .sort((a, b) => a.sort - b.sort || a.id - b.id);
    if (accounts.length < 2) return null;
    const bound = accounts.find((a) => a.id === (found.project.bound || {})[agent]);
    const options = accounts.map((a) => ({ value: a.name, label: a.name, mark: a === bound ? "bound" : "" }));
    return {
        param: "account",
        label: `${agentName(agent).toLowerCase()} account to start on`,
        when: { param: "agent", value: agent },
        value: bound ? bound.name : CONTOUR,
        options: bound ? options : [{ value: CONTOUR, label: "contour home", mark: "map" }, ...options],
        apply: (value) => (value === CONTOUR ? {} : { account: value }),
    };
}

function restartChoice(target) {
    const live = allLiveSessions().find((s) => s.session === target);
    const codex = isCodex(live);
    const agy = isAgy(live);
    const lost = stopsOf(live);
    const stops = lost ? ` Stops ${lost}.` : "";
    const continueLost = stopsOf(live, { keepHeld: true });
    const continueStops = continueLost ? ` Stops ${continueLost}.` : "";
    return {
        label: "restart mode", layout: "list", value: "prepare",
        apply: (value) => value === "continue" ? { resume: true } : value === "prepare" ? { prepare: true } : { clean: true },
        options: [
            { value: "prepare", label: "Restart with handoff", note: "Ask the session to save its work and a handoff, stop background work, wait for readiness, then start a fresh "
                + (codex ? "thread with its restart message. After a reminder, unfinished preparation has five minutes."
                    : "conversation with its restart message." + stops) },
            { value: "continue", label: "Restart and continue", note: codex
                ? "Unload and reload this same thread with its conversation intact, without a first message. Interrupts the running turn and ends background terminals; the shared daemon keeps running."
                : agy
                ? "Restart the holder and reload this same Gemini conversation intact, without a first message." + continueStops
                : "Restart the process and resume this same conversation." + continueStops },
            { value: "clean", label: "Clean restart", note: codex
                ? "A fresh thread in the same directory and under the same parent, with an empty context and no first message; the old thread stays in the archive. Interrupts the running turn; background terminals end when the daemon unloads the old thread."
                : agy
                ? "A fresh Gemini conversation in the same directory and under the same parent, with an empty context and no first message; the old transcript stays in the archive." + stops
                : "A new conversation with an empty context and no first message; the old transcript stays in the archive." + stops },
        ],
    };
}

function shutdownChoice(_target, params) {
    if (params && params.cancel) return null;
    return {
        param: "minutes",
        label: "countdown",
        value: 5,
        options: [
            { value: 2, label: "2 min" },
            { value: 5, label: "5 min" },
            { value: 10, label: "10 min" },
            { value: 15, label: "15 min" },
        ],
    };
}

function closeChoice(target, params) {
    if (params && params.conversation) return null;
    const live = liveTarget(target, params);
    if (!live?.prepareAvailable || live.outside) return null;
    return {
        label: "close mode", layout: "list", value: "prepare",
        apply: (value) => ({ prepare: value === "prepare", conversation: live.sessionId }),
        options: [
            { value: "prepare", label: "Save and close", note: "Ask the session to save its work and stop background work, wait for readiness, then close. A finalized session closes at once. After a reminder, unfinished preparation has five minutes." },
            { value: "immediate", label: "Close immediately", note: "Skip saving and close now. Unfinished work and background processes end with the session." },
        ],
    };
}

// onTheMap finds a project of the map by its id, with its contour.
function onTheMap(id, map = profileMap) {
    if (!id) return null;
    for (const contour of map || []) {
        for (const group of contour.groups || []) {
            const project = (group.projects || []).find((p) => p.id === id);
            if (project) return { contour, project };
        }
    }
    return null;
}

// projectForLive finds a live session's project and contour on the map, first
// by the project id the service attached and then by longest matching path.
function projectForLive(live, map = profileMap) {
    if (!live) return null;
    if (live.project && live.project.id) return onTheMap(live.project.id, map);
    if (live.project === null || !live.cwd) return null;
    let best = null;
    for (const contour of map || []) {
        for (const group of contour.groups || []) {
            for (const project of group.projects || []) {
                if (!project.path) continue;
                const clean = project.path.replace(/\/+$/, "");
                if (live.cwd === clean || live.cwd.startsWith(`${clean}/`)) {
                    if (!best || clean.length > best.len) best = { contour, project, len: clean.length };
                }
            }
        }
    }
    return best ? { contour: best.contour, project: best.project } : null;
}

// convertTargets lists the target agents a live session can convert to, with
// the reason each unavailable target is disabled (missing account or home in
// the contour, agent not installed on the host, or a session-level blocker).
export function convertTargets(live, state = null, hostOff = "") {
    const cur = isCodex(live) ? "codex" : isAgy(live) ? "agy" : "claude";
    const map = (state && state.profileMap) || profileMap || [];
    const served = state && state.host && Array.isArray(state.host.agents)
        ? state.host.agents : servedAgents;
    const hasAgent = (agent) => !served || served.includes(agent);
    const found = projectForLive(live, map);

    let sessionWhy = "";
    if (!live) sessionWhy = "the session is not live";
    else if (live.sleeping) sessionWhy = "sleeping";
    else if (live.outside) sessionWhy = "the panel did not start this session and cannot convert it";
    else if (live.transport === "bg") sessionWhy = "background sessions cannot be converted";
    else if (live.restarting) sessionWhy = "the session is already restarting or converting";
    else if (cur === "codex" && live.transport === "tmux") sessionWhy = "Codex in tmux cannot be converted from the panel";
    else if (cur === "agy" && live.transport === "tmux") sessionWhy = "Gemini in tmux must move to the stream before converting";
    else if (!live.sessionId) sessionWhy = "the conversation is not known yet";
    else if (hostOff) sessionWhy = hostOff;

    const targets = AGENTS.filter(([value]) => value !== cur).map(([value, label]) => {
        let off = sessionWhy;
        if (!off && !hasAgent(value)) {
            off = `${label} is not installed or served on this host`;
        } else if (!off && !found) {
            off = "the session is not in a project of the map";
        } else if (!off && value === "codex") {
            const bound = Boolean(found.project.bound && found.project.bound.codex);
            if (!bound && !found.contour.codexHome) {
                off = `contour ${found.contour.profile} has no codex account or home`;
            } else if (!bound && found.project.codexOff) {
                off = found.project.codexOff;
            }
        } else if (!off && value === "agy") {
            off = found.project.agyOff || "";
        } else if (!off && value === "claude") {
            off = found.project.claudeOff || "";
        }
        return { value, label, off };
    });

    const why = sessionWhy
        || (targets.every((t) => t.off) ? targets.map((t) => `${t.label}: ${t.off}`).join("; ") : "");
    return { current: cur, sessionWhy, targets, why };
}

function convertChoice(target, params) {
    const live = allLiveSessions().find((s) => s.session === target);
    const info = convertTargets(live);
    const wanted = params && params.agent;
    const picked = info.targets.find((t) => t.value === wanted && !t.off)?.value
        || info.targets.find((t) => !t.off)?.value
        || wanted
        || (info.targets[0] && info.targets[0].value)
        || "";
    return {
        param: "agent",
        label: "target agent",
        value: picked,
        options: info.targets.map((t) => ({
            value: t.value,
            label: t.label,
            off: t.off,
        })),
    };
}

function count(n, one, many) {
    return `${n} ${n === 1 ? one : many}`;
}

const KEPT = "Directories on disk stay where they are: what disappears from the map is the entry, not the code. "
    + "Live sessions will not close — they live on the host, and they are closed on the sessions screen.";

// COMMANDS lists the slash commands the panel can send into a session.
export const COMMANDS = {
    clear: {
        name: "Clear the conversation",
        effect: "The session will forget the whole conversation: the context starts from zero. The transcript on disk stays, but the only way back into it is resuming the session.",
        danger: true,
    },
    compact: {
        name: "Compact the context",
        effect: "The conversation collapses into a retelling: the details of its beginning are lost, and the compaction itself costs a request to the model.",
        danger: true,
    },
    context: {
        name: "Context usage",
        effect: "The session draws how full its context is and with what, as a card in the feed. It is claude's own count: no request goes to the model.",
    },
    usage: {
        name: "Plan usage",
        effect: "The session draws its limits and what spent them, as a card in the feed. It is claude's own count: no request goes to the model.",
    },
    "reload-plugins": {
        name: "Reload plugins",
        effect: "The session reads its plugins again, and with them the skills, agents, hooks, MCP and language servers they bring. No request goes to the model, and the conversation stays as it is.",
    },
    "reload-skills": {
        name: "Reload skills",
        effect: "The session reads its skills again, and nothing else. No request goes to the model, and the conversation stays as it is.",
    },
    model: {
        name: "Model",
        args: ["default", "fable", "opus", "opus[1m]", "sonnet", "haiku"],
        effect: "The model changes starting with the next request. The context stays where it is, while the price and the speed of the answer change.",
    },
    effort: {
        name: "Effort",
        args: ["low", "medium", "high", "xhigh", "max", "ultracode"],
        effect: "The effort changes starting with the next request: the higher it is, the longer the model thinks over an answer and the faster the limits melt away.",
    },
};

// CODEX_COMMANDS are the commands of codex's own client a codex thread takes
// from the panel, as COMMANDS are claude's: a claude session refuses these and
// a codex thread refuses claude's, compact alone being in both. A review and a
// goal say what they do in a field of their own, not in words after the
// command.
export const CODEX_COMMANDS = {
    compact: {
        name: "Compact the context",
        effect: "The conversation collapses into a retelling: the details of its beginning are lost, and the compaction itself costs a request to the model.",
        danger: true,
    },
    review: {
        name: "Review",
        effect: "Codex looks at what it is pointed at in a turn of its own and answers in the feed with what it found. It changes nothing, and the turn spends the limit as any other.",
    },
    goal: {
        name: "Goal",
        effect: (params) => GOAL_EFFECTS[(params && params.goal && params.goal.do) || ""] || "",
    },
    stop: {
        name: "Stop the background processes",
        effect: "Every command codex left running in this thread breaks off wherever it has got to: a server stops serving, a test run stops halfway. Codex starts them again only when asked.",
        danger: true,
    },
};

const GOAL_EFFECTS = {
    set: "Codex takes the goal and starts working towards it at once, turn after turn between your messages, until it is met, paused or its budget is spent.",
    pause: "Codex stops working towards the goal after the turn under way; the goal stays, with what it has spent.",
    resume: "Codex goes on working towards the goal, starting a turn at once.",
    clear: "The goal goes: codex stops working towards it after the turn under way, and what it spent stays spent.",
};

// SCREENS lists the slash commands the panel answers with a screen of its own
// rather than sending them: the session is asked for the data. In tmux each
// is a screen driven by keys, and the composer does not type into it —
// unless the panel has the data without it, as it has what /status shows.
export const SCREENS = {
    mcp: { name: "MCP servers" },
    status: { name: "Session info", console: true },
    hooks: { name: "Hooks, read-only" },
    memory: { name: "Memory, read-only" },
    skills: { name: "Skills, read-only" },
    agents: { name: "Kinds of subagents" },
    config: { name: "Merged settings, read-only" },
    rename: { name: "Rename the session" },
};

// REFUSED lists the slash commands the panel does not send in any form, not
// even as a message: the rules of permissions are a screen driven by keys, and
// the panel does not open it. The host refuses them too; the composer says so
// before the press.
export const REFUSED = {
    finalize: "use Wrap up to save through the panel’s readiness cycle",
    permissions: "not sent from the panel: the rules of permissions are a screen driven by keys",
    "allowed-tools": "not sent from the panel: the rules of permissions are a screen driven by keys",
};

// switchEffect tells what a switch keeps and what it ends. The conversation
// comes up on the other side whole; what ran inside the process does not.
function switchEffect(params, target) {
    const agent = agyTarget(target) ? "Gemini" : "claude";
    const tmux = params.window
        ? "A window shows a session in tmux, not on the stream: the session comes up in a terminal on " + hostLabel()
            + " and a window attaches to it there. While the window is open the session stays in tmux. "
        : "The session comes up in a terminal on " + hostLabel() + ", with every screen " + agent + " has there. ";
    const where = params.to === "console"
        ? tmux
        : "The session leaves tmux and comes up on the stream, answered with structure. "
            + "Remote control does not come along. ";
    const kept = "The same conversation, the same history, the model, the effort and the permission mode it runs with now. ";
    const lost = params.stops
        ? `Stops for good: ${params.stops} — they live inside the process, and resuming does not bring them back. Wait for them if they matter.`
        : "Background tasks, Monitor and wakeups live inside the process and would stop — none are running now.";
    return where + kept + lost;
}

function mcpDone(params) {
    const done = { reconnect: "reconnected", enable: "enabled", disable: "disabled" };
    return done[params && params.do] || "changed";
}

function command(params) {
    return (params && (COMMANDS[params.command] || CODEX_COMMANDS[params.command])) || {};
}

// commandLine renders how a command looks in the session composer. A command
// of codex's carries what it does in a field, and its line names that.
export function commandLine(params) {
    if (!params) return "";
    if (params.review) return `/review ${params.review.target}`;
    if (params.goal) return `/goal ${params.goal.do}`;
    if (!COMMANDS[params.command] && !CODEX_COMMANDS[params.command]) return "";
    return params.arg ? `/${params.command} ${params.arg}` : `/${params.command}`;
}

// parseCommand reads what is typed in the composer as a slash command. On the
// stream a command that holds in tmux only is never ready: sent as a
// plain message it would be run all the same. A Gemini session routes only
// /compact through session.command; its other slash commands go as messages.
export function parseCommand(text, stream = false, agy = false) {
    const line = String(text || "").trim();
    if (!line.startsWith("/")) return null;
    const space = line.search(/\s/);
    const name = space < 0 ? line.slice(1) : line.slice(1, space);
    if (REFUSED[name.toLowerCase()]) return { command: name, arg: "", ready: false, refused: true };
    if (agy) {
        if (name !== "compact") return null;
        const arg = space < 0 ? "" : line.slice(space + 1).trim();
        return { command: "compact", arg: "", ready: arg === "" };
    }
    if (SCREENS[name]) {
        const here = stream || Boolean(SCREENS[name].console);
        return { command: name, arg: "", ready: false, screen: here, keys: !here };
    }
    const spec = COMMANDS[name];
    if (!spec) return null;
    if (stream && spec.console) return { command: name, arg: "", ready: false, console: true };
    const arg = space < 0 ? "" : line.slice(space + 1).trim();
    const args = spec.args || [];
    if (args.length === 0) return { command: name, arg: "", ready: arg === "" };
    return { command: name, arg, ready: args.includes(arg) };
}

// commandHints returns the suggestions to show under the line being typed.
export function commandHints(text, stream = false, agy = false) {
    const line = String(text || "");
    if (!line.startsWith("/")) return [];
    const space = line.search(/\s/);
    const name = space < 0 ? line.slice(1) : line.slice(1, space);
    if (REFUSED[name.toLowerCase()]) {
        return [{ value: line, label: `/${name}`, hint: REFUSED[name.toLowerCase()] }];
    }
    if (agy) {
        if (space >= 0) return [];
        const typed = name.toLowerCase();
        return "compact".startsWith(typed)
            ? [{ value: "/compact", label: "/compact", hint: COMMANDS.compact.name }]
            : [];
    }
    if (SCREENS[name] && !stream && !SCREENS[name].console) {
        return [{ value: line, label: `/${name}`, hint: "on the stream only: in tmux it is a screen driven by keys" }];
    }
    if (stream && COMMANDS[name] && COMMANDS[name].console) {
        return [{ value: line, label: `/${name}`, hint: "in tmux only: on the stream it drops the session off the panel" }];
    }
    const spec = space < 0 ? null : COMMANDS[name];
    if (spec && spec.args) {
        const typed = line.slice(space + 1).trim().toLowerCase();
        return spec.args
            .filter((value) => value.toLowerCase().startsWith(typed))
            .map((value) => ({ value: `/${name} ${value}`, label: value, hint: "" }));
    }
    if (spec) return [];
    const typed = name.toLowerCase();
    const screens = Object.keys(SCREENS)
        .filter((id) => id.startsWith(typed) && (stream || SCREENS[id].console))
        .map((id) => ({ value: `/${id}`, label: `/${id}`, hint: SCREENS[id].name }));
    return Object.keys(COMMANDS)
        .filter((id) => id.startsWith(typed) && !(stream && COMMANDS[id].console))
        .map((id) => ({
            value: COMMANDS[id].args ? `/${id} ` : `/${id}`,
            label: `/${id}`,
            hint: COMMANDS[id].name,
        }))
        .concat(screens);
}

// BTW is the question aside. On the stream the panel asks it itself, and it
// reaches neither the conversation nor its transcript: the answer comes back
// to a side chat of the panel.
export const BTW = {
    name: "btw",
    description: "Ask a quick side question without interrupting the main conversation",
};

// parseSide reads what is typed as a question aside: /btw and the question.
// Without the question it only opens the side chat.
export function parseSide(text) {
    const line = String(text || "").trim();
    const found = /^\/btw(?:\s+([\s\S]*))?$/i.exec(line);
    return found ? { question: (found[1] || "").trim() } : null;
}

// ownCommands are what the panel itself knows to offer on the stream, in case
// the session's list leaves them out: the question aside, the screens the panel
// answers, and the commands it sends with options of its own.
function ownCommands() {
    const own = [{ name: BTW.name, description: BTW.description }];
    for (const id of Object.keys(SCREENS)) own.push({ name: id, description: SCREENS[id].name });
    for (const id of Object.keys(COMMANDS)) own.push({ name: id, description: COMMANDS[id].name });
    return own;
}

// sessionHints returns the suggestions from a session's own list of commands:
// every command and skill it takes, with what each does, filtered by what is
// typed — the names that start with it first, then the ones that hold it. A
// command the panel answers with a screen stays a screen; one the panel does
// not send is listed and cannot be picked, with the reason in its place.
export function sessionHints(text, list, agy = false) {
    const line = String(text || "");
    if (!line.startsWith("/")) return [];
    const space = line.search(/\s/);
    if (space >= 0) {
        if (agy) return [];
        const name = line.slice(1, space);
        return COMMANDS[name] && COMMANDS[name].args ? commandHints(line, true) : [];
    }
    const typed = line.slice(1).toLowerCase();
    const seen = new Set();
    const all = [];
    const extras = agy ? [{ name: "compact", description: COMMANDS.compact.name }] : ownCommands();
    for (const one of (list || []).concat(extras)) {
        const key = String(one && one.name || "").toLowerCase();
        if (!key || seen.has(key)) continue;
        seen.add(key);
        all.push(one);
    }
    const low = (one) => one.name.toLowerCase();
    const first = all.filter((one) => low(one).startsWith(typed));
    const then = typed ? all.filter((one) => !low(one).startsWith(typed) && low(one).includes(typed)) : [];
    return first.concat(then).map((one) => (agy ? agySessionHint(one) : sessionHint(one)));
}

function agySessionHint(one) {
    const name = one.name;
    const label = `/${name}`;
    const refused = REFUSED[name.toLowerCase()];
    if (refused) return { value: label, label, hint: refused, off: true };
    if (name === "compact") return { value: "/compact", label, hint: one.description || COMMANDS.compact.name };
    return { value: `${label} `, label, hint: one.description || "", arg: one.hint || "" };
}

function sessionHint(one) {
    const name = one.name;
    const label = `/${name}`;
    const refused = REFUSED[name.toLowerCase()];
    if (refused) return { value: label, label, hint: refused, off: true };
    if (COMMANDS[name] && COMMANDS[name].console) {
        return { value: label, label, hint: "in tmux only: on the stream it drops the session off the panel", off: true };
    }
    if (SCREENS[name]) return { value: `${label} `, label, hint: one.description || SCREENS[name].name, screen: true };
    return { value: `${label} `, label, hint: one.description || "", arg: one.hint || "" };
}

export const ACTIONS = {
    "task.summary": {
        title: () => "Summarize this period?",
        effect: (params) => {
            const label = { claude: "Claude", codex: "Codex", agy: "Gemini" }[(params && params.agent) || "claude"] || "Claude";
            const picked = [params && params.model, params && params.effort].filter(Boolean).join(" · ");
            const who = picked ? `${label} (${picked})` : label;
            return `${who} reads the unvoiced task activity for this period and writes a stand-up summary. This spends its model allowance. The summary is saved; the conversation is not saved.`;
        },
        ok: "Summarize",
        done: () => "Summary ready",
        send: {
            verb: "POST",
            path: () => "/api/tasks/summary",
            body: (target, params) => ({
                contour: params.contour,
                mode: params.mode || "range",
                ...(params.from ? { from: params.from } : {}),
                ...(params.until ? { until: params.until } : {}),
                ...(params.windows && params.windows.length ? { windows: params.windows } : {}),
                ...(params.days && params.days.length ? { days: params.days } : {}),
                agent: params.agent || "claude",
                model: params.model || "",
                effort: params.effort || "",
            }),
        },
    },
    "codex.update": {
        title: () => "Update Codex?",
        effect: "The panel installs the current release and checks its protocol. Idle daemons restart; busy daemons wait until a later update check finds their turns finished.",
        done: () => "Codex update checked",
        ok: "Update now",
    },
    "claude.update": {
        title: () => "Update Claude?",
        effect: "The native Claude installation checks for an update, then the panel checks the feed in a temporary session on Haiku, spending tokens of the default account. Running sessions keep their version until restarted.",
        done: () => "Claude update checked",
        ok: "Update now",
    },
    "container.stop": {
        title: (target) => `Stop ${target}?`,
        effect: "Dependent containers of the stack will not hear about it.",
        done: (target) => `${target} stopped`,
        ok: "Stop",
        danger: true,
    },
    "container.restart": {
        title: (target) => `Restart ${target}?`,
        effect: "Connections will drop. For a database that can mean open transactions rolled back.",
        done: (target) => `${target} restarted`,
        ok: "Restart",
        danger: true,
    },
    "container.start": {
        title: (target) => `Start ${target}?`,
        effect: "The container comes up with its current image and the variables from compose.",
        done: (target) => `${target} started`,
        ok: "Start",
    },
    "stack.up": {
        title: (target) => `Bring up stack ${target}?`,
        effect: "Every container of the stack comes up, in the dependency order from compose.",
        done: (target) => `Stack ${target} is coming up`,
        ok: "Bring up",
    },
    "stack.down": {
        title: (target) => `Bring down stack ${target}?`,
        effect: "Every container of the stack goes down, in the order reverse to bringing it up. Bringing it back means the \"Bring up stack\" button or doing it by hand from the host.",
        done: (target) => `Stack ${target} is going down`,
        ok: "Bring down",
        danger: true,
    },
    // A codex thread and a Gemini holder have no claude kill escalation on the
    // host: the close handles their shutdown directly.
    "session.close": {
        watch: "close",
        choice: closeChoice,
        title: (target) => `Close session ${target}?`,
        effect: (params, target) => (closeChoice(target, params)
            ? "Choose whether the session saves its work before closing. The transcript stays in the archive."
            : codexTarget(target, params)
            ? "The turn codex is running breaks off, and the panel lets the thread go: the daemon unloads it "
                + "once no client is left, and codex resume brings it back. A codex started in tmux closes "
                + "with its tmux session."
            : agyOutsideTarget(target, params)
                ? "Sends SIGTERM to the agy process started outside the panel and waits for it to exit; "
                    + "the conversation stays in the archive and can be resumed."
            : agyTarget(target, params)
                ? "The turn Gemini is running breaks off and the panel closes the session: the conversation stays in the archive and can be resumed."
                : "We wait up to 15 seconds for the agent to finish writing the transcript."),
        done: (target) => `Session ${target} is closing`,
        ok: (params, target) => (codexTarget(target, params) || agyTarget(target, params) || closeChoice(target, params) ? "Close" : "Close gently"),
        danger: true,
        escalate: (target, params) => (isRemote(target) || codexTarget(target, params) || (agyTarget(target, params) && !(params && params.conversation)) ? null : "session.kill"),
        escalateLabel: "Kill right now (kill -9)",
    },
    "session.finalize": {
        title: (target) => `Wrap up ${target}?`,
        effect: "Ask the session to save its task registry and handoff, commit completed work and stop background work. Readiness marks it finalized and leaves it open. This takes a turn and spends the model limit.",
        done: (target) => `Session ${target} is wrapping up`,
        ok: "Wrap up",
    },
    // A cancel breaks nothing off: the session goes on as it was, and the
    // button it stood in place of asks for the preparation again. What the
    // session was told of it is the host's answer (told says it on the screen).
    "session.prepare.cancel": {
        instant: true,
        watch: "cancel",
        told: true,
        done: (target) => `Preparation of ${target} cancelled`,
    },
    "project.pause": {
        instant: true,
        effect: "Send a pause or resume instruction to the live sessions of the selected project or group.",
        done: () => "Pause request sent",
    },
    "host.shutdown": {
        choice: shutdownChoice,
        title: (_target, params) => (params && params.cancel ? "Cancel host shutdown?" : "Shut down all sessions?"),
        effect: (params) => (params && params.cancel
            ? "Stop waiting for remaining sessions to call session_ready. Sessions already warned keep their saved notes."
            : "Send a shutdown notice into the running turn of every active session. One minute before the deadline, any session that has not called session_ready is stopped and warned in a new turn, then the final census records which conversations saved."),
        done: (_target, params) => (params && params.cancel ? "Host shutdown cancelled" : "Host shutdown started"),
        ok: (params) => (params && params.cancel ? "Cancel shutdown" : "Shut down all"),
        danger: (params) => !(params && params.cancel),
    },
    "session.restart": {
        watch: "restart",
        choice: restartChoice,
        title: (target) => `Restart ${target}?`,
        effect: (params, target) => (codexTarget(target) ? CODEX_RESTART
            : agyTarget(target) ? AGY_RESTART
            : "Choose what happens to the conversation and its work before restarting."),
        done: (target) => `Session ${target} is restarting`,
        ok: "Restart",
        danger: true,
    },
    "session.reset": {
        title: (target) => `Reset context of ${target}?`,
        effect: (params, target) => (codexTarget(target)
            ? "Ask the thread to save its work and handoff, wait for readiness, then start a fresh thread on the same daemon with the handoff and unload the old one. After a reminder, unfinished preparation has five minutes."
            : agyTarget(target)
            ? "Ask the session to save its work and handoff, wait for readiness, then start a fresh conversation in the same Gemini process with the handoff. After a reminder, unfinished preparation has five minutes."
            : "Ask the session to save its work and handoff, wait for readiness, then clear the context inside the same process and send the restart intent. After a reminder, unfinished preparation has five minutes."),
        done: (target) => `Context reset queued for ${target}`,
        ok: "Reset context",
    },
    "session.convert": {
        choice: convertChoice,
        title: (target, params) => (params && params.agent ? `Convert ${target} to ${agentName(params.agent)}?` : `Convert ${target}?`),
        effect: "Ask the session to save a handoff and stop background work, close it, and open the target agent in the same directory under the same name with its role and checklist. Account and model come from the map.",
        done: (target, params) => (params && params.agent ? `Converting ${target} to ${agentName(params.agent)}` : `Converting ${target}`),
        ok: "Convert",
        danger: true,
    },
    "session.bgattach": {
        instant: true,
        done: (target) => `Attachment terminal opened for ${target}`,
    },
    "session.bgstop": {
        watch: "close",
        title: (target) => `Stop background session ${target}?`,
        effect: "Claude Code stops the background process. Its conversation stays on disk and can be resumed.",
        done: (target) => `Background session ${target} stopped`,
        ok: "Stop", danger: true,
    },
    "session.bgadopt": {
        watch: "switch",
        title: (target) => `Move ${target} to the panel?`,
        effect: "Stop the Claude Code background session, wait for its process to exit, then resume the same conversation on the stream with its project's settings. Running work and open prompts end with the old process.",
        done: (target) => `${target} is moving to the panel`,
        ok: "Move to panel", danger: true,
    },
    "session.switch": {
        watch: "switch",
        title: (target, params) => {
            if (params && params.window) return `Open a window to ${target} on ${hostLabel()}?`;
            return params && params.to === "console" ? `Move ${target} to tmux?` : `Move ${target} to the stream?`;
        },
        effect: (params, target) => switchEffect(params || {}, target),
        done: (target, params) => (params && params.to === "console"
            ? `${target} is moving to tmux${params.window ? ", a window follows" : ""}`
            : `${target} is moving to the stream`),
        ok: (params) => (params && params.window ? "Move and open" : "Move"),
        danger: (params) => Boolean(params && params.stops),
    },
    "session.unqueue": {
        instant: true,
        effect: "The message leaves the queue before the session reads it; editing puts its words back into the composer.",
        done: (target) => `Taken back from the queue of ${target}`,
    },
    "session.send": {
        instant: true,
        done: (target) => `Sent to ${target}`,
    },
    // The command is read in its step before Run; Stop returns that same step
    // to the person without waking the session.
    "act.run": {
        instant: true,
        done: (target) => `Step running in ${target}`,
    },
    "act.stop": {
        instant: true,
        done: (target) => `Step stopped in ${target}`,
    },
    // The card confirms a cancel itself: its press opens the reason and the
    // button that sends it.
    "act.cancel": {
        instant: true,
        done: (target) => `Chain cancelled in ${target}`,
    },
    "act.withdraw": {
        instant: true,
        done: (target) => `Claim withdrawn in ${target}`,
    },
    // A command after "!" is typed and run with no sheet in between, as in
    // the composer of a terminal: the press is the decision.
    "session.shell": {
        instant: true,
        title: (target) => `Run in ${target}?`,
        preview: (params) => params.text,
        ok: "Run",
        effect: (params, target) => (codexTarget(target)
            ? "The thread's shell runs the command in its directory with full host access beside the conversation; "
                + "what it printed is kept in the thread when it ends."
            : "The session's shell runs the command in its directory beside the conversation; "
                + "what it printed goes into the conversation when it ends, and the model answers it."),
        done: (target) => `Running in ${target}`,
    },
    "session.answer": {
        instant: true,
        done: (target) => `Answer sent to ${target}`,
    },
    "session.permit": {
        instant: true,
        done: (target) => `Permission answer sent to ${target}`,
    },
    "session.dismiss": {
        title: (target) => `Dismiss the question in ${target}?`,
        // Codex and Gemini are told what became of their question: the answer
        // comes in the conversation instead of through the question card.
        effect: (params, target) => (codexTarget(target)
            ? "the question goes unanswered: a question of codex's plan is told you will answer in the conversation, "
                + "and a form is declined to the server that sent it. There is nothing to bring the question back with"
            : agyTarget(target)
                ? "the question goes unanswered: Gemini is told you will answer in the conversation, "
                    + "and the session waits for an ordinary message. There is nothing to bring the question back with"
            : "the question disappears unanswered: the model gets neither a choice nor words, "
                + "and the session goes back to waiting for an ordinary message. There is nothing to bring the question back with"),
        done: (target) => `Question dismissed in ${target}`,
        ok: "Dismiss the question",
    },
    "task.stop": {
        title: (target, params) => `Stop the background work in ${target}?`,
        effect: "The command breaks off wherever it has got to: a half-written file stays "
            + "half-written, and the output stays whatever has piled up by then. There is nothing "
            + "on the panel to start it again, only the session itself will do that",
        done: (target) => `Background work in ${target} stopped`,
        ok: "Stop",
    },
    // The stop ends the work even when its session cannot take a letter;
    // the action answer says whether the notification reached it.
    "observer.stop": {
        title: (target, params) => `Stop the observer${params && params.name ? ` ${params.name}` : ""} in ${target}?`,
        effect: "Its command stops and its log goes with it. The session gets a letter saying it was stopped. "
            + "A session in tmux or with an old holder cannot take it; the answer says so. Only the session can start it again",
        done: (target, params) => `Observer${params && params.name ? ` ${params.name}` : ""} stopped in ${target}`,
        ok: "Stop",
    },
    "alarm.cancel": {
        title: (target, params) => `Cancel the alarm${params && params.name ? ` ${params.name}` : ""} in ${target}?`,
        effect: "It rings no more. The session gets a letter saying it was cancelled. "
            + "A session in tmux or with an old holder cannot take it; the answer says so. Only the session can set it again",
        done: (target, params) => `Alarm${params && params.name ? ` ${params.name}` : ""} cancelled in ${target}`,
        ok: "Cancel the alarm",
    },
    "agent.stop": {
        title: (target, params) => `Stop subagent${params && params.id ? ` ${params.id}` : ""}?`,
        effect: "Everything it has done and not yet handed over in a message is lost: the session "
            + "gets nothing instead of a report. Silence does not mean it has finished — claude does "
            + "not tell an interim report from the final one",
        done: (target, params) => `Subagent${params && params.id ? ` ${params.id}` : ""} stopped in ${target}`,
        ok: "Stop subagent",
        danger: true,
    },
    "session.stop": {
        instant: true,
        title: (target) => `Stop ${target}?`,
        effect: (params, target, options) => (options && options.stops
            ? `Gemini will also stop its background work: ${options.stops}.`
            : agyTarget(target) ? AGY_STOP : "Interrupt the running turn; the session stays."),
        done: (target) => `${target} stopped`,
        ok: "Stop",
        danger: true,
    },
    // A call goes to the background on the press, as Ctrl+B does in the
    // terminal: nothing of it is lost, and it is stopped from the list of
    // background work like any other task.
    "session.background": {
        instant: true,
        effect: "The call answers the session at once and runs on beside the turn; its end reaches the session "
            + "as news, and the list of background work stops it like any other task.",
        done: (target, params) => (params && params.use
            ? `The call went to the background in ${target}`
            : `The calls of ${target} went to the background`),
    },
    "session.escape": {
        instant: true,
        done: (target) => `The composer of ${target} is free`,
    },
    "session.mcp": {
        instant: true,
        effect: "One MCP server of the session reconnects, turns on or turns off; its tools come or go with the next request, and the change is undone the same way.",
        done: (target, params) => `${(params && params.server) || "The server"}: ${mcpDone(params)}`,
    },
    "session.remote": {
        instant: true,
        effect: "Remote Control makes the session reachable from the Claude app and claude.ai; switched off, the bridge goes and the session stays where it is.",
        done: (target, params) => `${target}: Remote Control ${params && params.on ? "is on" : "is off"}`,
    },
    // Choosing the parent on its sheet is the decision; Detach undoes it.
    "session.parent": {
        instant: true,
        effect: "The session stands under the chosen parent in the list and after a restart; its conversation goes on as it is.",
        done: (target, params) => `${target} stands under ${params.parent}`,
    },
    "session.detach": {
        title: (target) => `Detach ${target} from ${parentOf(target) || "its parent"}?`,
        effect: "The session stands on its own in the list of sessions and comes back on its own after a restart; "
            + "its conversation goes on as it is. Stand under… chooses a parent again.",
        done: (target) => `${target} stands on its own`,
        ok: "Detach",
    },
    "session.rename": {
        instant: true,
        effect: "The session answers to the new name: the panel and the host find it by that name, and its conversation stays as it is.",
        done: (target, params) => `${target} is called ${(params && params.name) || "otherwise"} now`,
    },
    // The sheet saves the messages with its own button, which is the decision.
    "session.intent": {
        instant: true,
        effect: "The session keeps its opening messages across a restart and a reopen; empty fields inherit the project.",
        done: (target) => `${target}: the session messages are kept`,
    },
    "session.pin": {
        instant: true,
        watch: "pin",
        effect: "The session and its children stand first in their contour on every device; a restart or a reopen keeps the pin.",
        done: (target, params) => `${target}: the group ${params && params.on ? "is pinned" : "is unpinned"}`,
    },
    // A role is typed on its sheet and saved or cleared with the sheet's own
    // button: the sheet is where the person chose, and the role can be typed
    // back the same way.
    "session.role": {
        instant: true,
        effect: "The session is told its role with its next prompt; the role stays with its name across a restart and a reopen.",
        done: (target, params) => (params && params.role ? `${target}: the role is kept` : `${target} has no role now`),
    },
    "session.checklist": {
        instant: true,
        effect: "Updates the session checklist; the session sees your changes on its next prompt or checklist call.",
        done: (target) => `${target}: checklist updated`,
    },
    "session.set": {
        instant: true,
        effect: "The session takes the new setting with its next request: nothing it has done is undone, and the setting can be picked back the same way.",
        done: (target) => `${target}: the setting is changed`,
    },
    "session.file": {
        instant: true,
        done: (target, params) => {
            const n = (params && params.files && params.files.length) || 1;
            return n > 1 ? `${count(n, "file", "files")} sent to ${target}`
                : `File sent to ${target}`;
        },
    },
    // The form's own button is the decision; another confirmation hides it.
    "secret.put": {
        instant: true,
        effect: "The host writes the text into a file of its secrets directory that only its user can read, "
            + "and tells the session the path and the names of the keys; the values do not enter the conversation.",
        done: (target, params) => `${(params && params.name) || "The secret"} is saved for ${target}`,
    },
    "secret.drop": {
        title: (target) => `Remove the secret ${target}?`,
        effect: "The file leaves the host for good: a session that uses it by its path finds nothing there, "
            + "and the values come back only by filling a notepad in again.",
        done: (target) => `The secret ${target} is removed`,
        ok: "Remove",
        danger: true,
    },
    "session.command": {
        title: (target, params) => `Send ${commandLine(params)} to ${target}?`,
        effect: (params) => {
            const said = command(params).effect;
            return typeof said === "function" ? said(params) : said;
        },
        done: (target, params) => `${commandLine(params)} sent to ${target}`,
        ok: "Send",
        danger: (params) => Boolean(command(params).danger),
    },
    "session.kill": {
        watch: "close",
        title: (target) => `Kill ${target} without warning?`,
        effect: "The transcript may not survive — the session history will not come back through /resume.",
        done: (target) => `Session ${target} killed`,
        ok: "Kill",
        danger: true,
        second: {
            title: (target) => `Really kill ${target}?`,
            effect: "The gentle close was not tried. Only file edits already written to disk will survive.",
            ok: "Kill with kill -9",
        },
    },
    "window.open": {
        title: (target) => `Open a window to ${target} on ${hostLabel()}?`,
        effect: "A terminal window attached to this session appears on the desktop of the machine. "
            + "The conversation itself is not touched: it lives in tmux, and the window only attaches to it.",
        done: (target) => `Window to ${target} opened`,
        ok: "Open window",
    },
    "window.close": {
        title: (target) => `Close window ${target} on ${hostLabel()}?`,
        effect: "The window on the desktop closes, the conversation goes on — the session lives in tmux. "
            + "Everything attached to it detaches, including a terminal attached over ssh; "
            + "the terminal inside the panel itself is not touched.",
        done: (target) => `Window ${target} closed`,
        ok: "Close window",
    },
    // A terminal of a place starts on the press of the place it starts in:
    // a shell comes up there, and nothing runs until the person types it.
    "term.start": {
        instant: true,
        effect: "A shell comes up in the directory, in a tmux of its own on the host: it runs nothing "
            + "until something is typed into it, and it lives on when the screen is closed.",
        done: (target) => `A terminal started in ${target}`,
    },
    // Closing ends the shell and whatever runs in it, so the screen asks
    // before the press with a sheet of its own that names what runs.
    "term.close": {
        instant: true,
        effect: "The shell of the tab ends, and whatever runs in it ends with it.",
        done: () => "The tab is closed",
    },
    "tmux.close": {
        instant: true,
        effect: "The tmux session ends, and whatever runs in it ends with it.",
        done: () => "The tmux terminal is closed",
    },
    "term.rename": {
        instant: true,
        effect: "The tab keeps the name given instead of the command running in it; what runs is not touched.",
        done: (target, params) => `The tab is called ${(params && params.name) || "otherwise"} now`,
    },
    "term.console": {
        instant: true,
        effect: "A terminal window attached to the same tmux appears on the desktop of the machine: "
            + "the screen of the panel and the window show one and the same shell.",
        done: () => `A window opened on ${hostLabel()}`,
    },
    "device.revoke": {
        title: (target) => `Revoke access for "${target}"?`,
        effect: "The device will not sign in any more, and its push subscription goes dark. Access comes back only through a new registration by code.",
        done: (target) => `Device "${target}" revoked`,
        ok: "Revoke",
        danger: true,
        journaled: false,
        send: { verb: "DELETE", path: (target, params) => `/api/devices/${params.id}` },
    },
    "push.disable": {
        title: () => "Turn off notifications on this device?",
        effect: "Alerts will stop arriving. You will learn about failures only by opening the panel yourself.",
        done: () => "Notifications turned off",
        ok: "Turn off",
        danger: true,
        journaled: false,
        send: { verb: "DELETE", path: () => "/api/push/subscription" },
    },
    "push.test": {
        title: () => "Send a test notification?",
        effect: "It will arrive on every subscribed device — that is how delivery is checked without waiting for a real failure.",
        done: () => "Test notification sent",
        ok: "Send",
        journaled: false,
        send: { verb: "POST", path: () => "/api/push/test" },
    },
    "device.revokeSelf": {
        title: (target) => `Revoke this device ("${target}")?`,
        effect: "You will be signed out right now. Getting back in will only be possible from another registered device or by a code from the host — the aacpanel -enroll command.",
        done: () => "Access revoked",
        ok: "Revoke and sign out",
        danger: true,
        journaled: false,
        send: { verb: "DELETE", path: (target, params) => `/api/devices/${params.id}` },
    },
    "alert.ack": {
        instant: true,
        done: () => "Marked as seen",
        journaled: false,
        send: { verb: "POST", path: (target) => `/api/alerts/${target}/ack` },
    },
    "service-alert.ack": {
        instant: true,
        done: () => "Marked as seen",
        journaled: false,
        send: { verb: "POST", path: (target) => `/api/service-alerts/${target}/ack` },
    },
    "device.rename": {
        title: (target) => `Rename "${target}"?`,
        effect: "The name is visible only in this list — it has no effect on access.",
        done: (target) => `Now it is "${target}"`,
        ok: "Rename",
        journaled: false,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/devices/${params.id}`,
            body: (target) => ({ name: target }),
        },
    },
    "enroll.issue": {
        title: () => "Issue a registration code?",
        effect: "The code is good for five minutes and goes out after the first registration. Whoever enters it gets access to the panel.",
        done: () => "Code issued",
        ok: "Issue",
        journaled: false,
        send: { verb: "POST", path: () => "/api/enroll/code" },
    },
    "node.rename": {
        title: (target) => `Rename to "${target}"?`,
        effect: "The name appears only in this panel's tabs and headers.",
        done: (target) => `Now it is "${target}"`,
        ok: "Rename",
        journaled: false,
        send: {
            verb: "PATCH",
            path: (_target, params) => `/api/nodes/${params.id}`,
            body: (target) => ({ name: target }),
        },
    },
    "node.remove": {
        title: (target) => `Disconnect "${target}"?`,
        effect: (_params, target) => `Contours of ${target} will leave the session list. The machine itself keeps running.`,
        done: (target) => `Disconnected "${target}"`,
        ok: "Disconnect",
        danger: true,
        journaled: false,
        send: { verb: "DELETE", path: (_target, params) => `/api/nodes/${params.id}` },
    },
    "peerkey.create": {
        title: (target) => `Issue a key for "${target}"?`,
        effect: "Whoever has this key can run any command as the agents of this machine. It is shown once and cannot be viewed again.",
        done: (target) => `Key issued for "${target}"`,
        ok: "Issue",
        journaled: false,
        send: {
            verb: "POST",
            path: () => "/api/peer-keys",
            body: (target) => ({ name: target, scope: "conversations" }),
        },
    },
    "peerkey.revoke": {
        title: (target) => `Revoke key "${target}"?`,
        effect: (_params, target) => `"${target}" will immediately lose access to this machine. Reconnecting requires issuing a new key.`,
        done: (target) => `Key "${target}" revoked`,
        ok: "Revoke",
        danger: true,
        journaled: false,
        send: { verb: "DELETE", path: (_target, params) => `/api/peer-keys/${params.id}` },
    },
    "session.open": {
        watch: "open",
        title: (target) => `Open session ${target}?`,
        effect: (_params, target) => `The session comes up on ${(nodeOf(target) && nodeOf(target).name) || hostLabel()}. The limits it spends come out of the shared quota.`,
        done: (target) => `Session ${target} is up`,
        ok: "Open",
        choice: agentChoice,
    },
    "session.resume": {
        watch: "open",
        title: (target) => `Resume ${target}?`,
        effect: (params) => (params && params.agent === "codex"
            ? "The panel joins the thread in the codex daemon of its contour and holds it: it is a live session again, "
                + "and nothing runs until it is written to."
            : params && params.agent === "agy"
                ? "The panel starts a Gemini holder for the conversation in its contour and resumes it: "
                    + "it is a live session again, and nothing runs until it is written to."
            : "A terminal window comes up with the previous conversation: the context returns in full and takes its share of the limit right away."),
        done: (target) => `Conversation ${target} resumed`,
        ok: "Resume",
    },
    "profile.add": {
        title: (target) => `Create profile "${target}"?`,
        effect: "The profile appears on the map. While it has no groups and no projects, there is nothing to launch from it.",
        done: (target) => `Profile "${target}" created`,
        ok: "Add",
        journaled: false,
        fieldConflict: true,
        send: {
            verb: "POST",
            path: () => "/api/profiles",
            body: (target, params) => params.fields,
        },
    },
    // Saving the draft of a contour's settings page: the bar it is pressed on
    // counts the changes, Discard stands beside it, and a draft the launch
    // would refuse never gets this far. The account's paths go as profile.edit.
    "profile.save": {
        title: (target) => `Save profile "${target}"?`,
        effect: () => "The new values go into the launch of the next sessions of its projects.",
        done: (target) => `Profile "${target}" saved`,
        ok: "Save",
        instant: true,
        journaled: false,
        fieldConflict: true,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/profiles/${params.id}`,
            body: (target, params) => params.fields,
        },
    },
    "profile.unpin": {
        title: (target, params) => `Remove the copies of ${params.label}?`,
        effect: (params) => `${count(params.names.length, "project stores", "projects store")} ${params.label} themselves — `
            + `${params.names.join(", ")}. The copies go, and they follow the contour from now on, as the rest do. `
            + "A project storing another value keeps it.",
        done: (target, params) => `Copies of ${params.label} removed`,
        ok: "Remove the copies",
        journaled: false,
        send: {
            verb: "POST",
            path: (target, params) => `/api/profiles/${params.id}/unpin`,
            body: (target, params) => ({ key: params.key }),
        },
    },
    "profile.edit": {
        title: (target) => `Save profile "${target}"?`,
        effect: "The new values go into the launch of the next sessions. Sessions already up stay the way they were — they read their settings at start.",
        done: (target) => `Profile "${target}" saved`,
        ok: "Save",
        journaled: false,
        fieldConflict: true,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/profiles/${params.id}`,
            body: (target, params) => params.fields,
        },
    },
    "profile.remove": {
        title: (target) => `Delete profile "${target}"?`,
        effect: (params) => (params.projects > 0
            ? `The profile leaves the map whole: ${count(params.groups, "group", "groups")} `
              + `and ${count(params.projects, "project", "projects")} go with it. ` + KEPT
            : `The profile leaves the map together with its empty groups (${count(params.groups, "group", "groups")}). `
              + "It has no projects — there is nothing to lose."),
        done: (target) => `Profile "${target}" deleted`,
        ok: "Delete",
        danger: true,
        journaled: false,
        send: {
            verb: "DELETE",
            path: (target, params) => `/api/profiles/${params.id}${params.cascade ? "?cascade=1" : ""}`,
        },
    },
    "group.add": {
        title: (target) => `Create group "${target}"?`,
        effect: (params) => `The group appears in profile "${params.profile}". Projects are put into it separately — that is a different job.`,
        done: (target) => `Group "${target}" created`,
        ok: "Add",
        journaled: false,
        fieldConflict: true,
        send: {
            verb: "POST",
            path: (target, params) => `/api/profiles/${params.profileId}/groups`,
            body: (target, params) => params.fields,
        },
    },
    "group.edit": {
        title: (target) => `Save group "${target}"?`,
        effect: (params) => (params.toProfile
            ? `The group moves to profile "${params.toProfile}" together with its projects`
              + (params.projects ? ` (${count(params.projects, "project", "projects")})` : "")
              + `: their sessions will come up with its token and spend its subscription, not the one of "${params.fromProfile}". `
            : "")
            + "The name is visible on the map and in the launch list. The projects stay in this same group.",
        done: (target) => `Group "${target}" saved`,
        ok: "Save",
        journaled: false,
        fieldConflict: true,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/groups/${params.id}`,
            body: (target, params) => params.fields,
        },
    },
    // Saving the name of a group from the bar of its page; a move to another
    // contour goes as group.edit, with its sheet and the consent.
    "group.save": {
        title: (target) => `Save group "${target}"?`,
        effect: () => "The name is visible on the map and in the launch list.",
        done: (target) => `Group "${target}" saved`,
        ok: "Save",
        instant: true,
        journaled: false,
        fieldConflict: true,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/groups/${params.id}`,
            body: (target, params) => params.fields,
        },
    },
    "group.move": {
        title: (target, params) => `Move the projects of "${target}" to "${params.toName}"?`,
        effect: (params) => `${count(params.n, "project", "projects")} go onto group "${params.toName}" after the ones there, `
            + "keeping what they store; the emptied group can then be deleted. Live sessions are not touched.",
        done: (target, params) => `Projects moved to "${params.toName}"`,
        ok: "Move",
        journaled: false,
        send: {
            verb: "POST",
            path: (target, params) => `/api/groups/${params.id}/move`,
            body: (target, params) => ({ to: params.to }),
        },
    },
    "group.remove": {
        title: (target) => `Delete group "${target}"?`,
        effect: (params) => (params.projects > 0
            ? `The group leaves profile "${params.profile}" together with its projects `
              + `(${count(params.projects, "project", "projects")}). ` + KEPT
            : `The empty group leaves profile "${params.profile}". Projects and directories are not affected.`),
        done: (target) => `Group "${target}" deleted`,
        ok: "Delete",
        danger: true,
        journaled: false,
        send: {
            verb: "DELETE",
            path: (target, params) => `/api/groups/${params.id}${params.cascade ? "?cascade=1" : ""}`,
        },
    },
    "project.add": {
        title: (target) => `Create project "${target}"?`,
        effect: (params) => `The project goes into group "${params.group}" and appears in the launch list. `
            + "If there is no such directory on the host, it is created, and the panel grants it trust "
            + "so that the first session opens straight away instead of stopping at the trust question. "
            + "A directory that is already there is left as it is — permissions, owner and contents alike. "
            + "A path the host does not accept as its own is refused, and then nothing is written at all.",
        done: (target) => `Project "${target}" created`,
        ok: "Add",
        journaled: false,
        fieldConflict: true,
        entails: "project.create",
        send: {
            verb: "POST",
            path: (target, params) => `/api/groups/${params.groupId}/projects`,
            body: (target, params) => params.fields,
        },
    },
    // Saving the draft of a project's settings page: the bar it is pressed on
    // says how many changes there are, Discard stands beside it, and a draft
    // the launch would refuse never gets this far. What needs a sheet of its
    // own — a new directory, another group — goes as project.edit.
    "project.save": {
        title: (target) => `Save project "${target}"?`,
        effect: () => "The new values go into the launch of the next sessions.",
        done: (target) => `Project "${target}" saved`,
        ok: "Save",
        instant: true,
        journaled: false,
        fieldConflict: true,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/projects/${params.id}`,
            body: (target, params) => params.fields,
        },
    },
    "project.edit": {
        title: (target) => `Save project "${target}"?`,
        effect: (params) => (params.moveTo
            ? `The project moves to group "${params.moveTo}" and lands at its end. `
            : "")
            + (params.pathFrom
                ? `The conversations of ${params.pathFrom} stay in the archive and no longer resume from this project. `
                : "")
            + "The new values go into the launch of the next sessions. Live sessions of this project will not change.",
        done: (target) => `Project "${target}" saved`,
        ok: "Save",
        journaled: false,
        fieldConflict: true,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/projects/${params.id}`,
            body: (target, params) => params.fields,
        },
    },
    "project.move": {
        title: (target, params) => `Move project "${params.name}"?`,
        effect: (params) => (params.history === false
            ? `Move the map entry from "${params.from}" to "${params.to}". Conversations stay with their accounts and homes: `
                + "Claude history moves only between contours that both have a Claude directory. "
                + "Close all live sessions of this project in every contour first; new sessions use the destination account."
            : `Move from "${params.from}" to "${params.to}": Claude conversation history, subagents, project memory, `
            + "file history and session files, including tasks, todos and session-keyed plans. "
            + "Close all live sessions of this project in every contour first. A differing file at the destination refuses the move. "
            + "The map changes with the files; new sessions use the destination account. A host directory router must already point there. "
            + "Codex and Gemini sessions stay in their homes. Shared prompt history, paste cache and plans without session IDs stay put."),
        done: (target, params) => `Project "${params.name}" moved`,
        ok: "Move project",
    },
    "project.remove": {
        title: (target) => `Delete project "${target}"?`,
        effect: (params) => `The project disappears from the launch list of group "${params.group}" — it will not be possible to open it from the phone. `
            + `The directory ${params.path} and everything inside it stays where it is. `
            + "A live session of this project will not close: it lives on the host, and what leaves the map is the entry. "
            + "It will still be visible in the same place, on the sessions screen — and that is where it is closed.",
        done: (target) => `Project "${target}" deleted`,
        ok: "Delete",
        danger: true,
        journaled: false,
        send: {
            verb: "DELETE",
            path: (target, params) => `/api/projects/${params.id}`,
        },
    },
    // A deletion of a project taken back from the map's journal: pressed on
    // the note about the deletion, it puts back what was there a moment ago.
    "project.restore": {
        instant: true,
        done: (target) => `Project "${target}" is back`,
        journaled: false,
        send: {
            verb: "POST",
            path: (target, params) => `/api/profiles/journal/${params.entry}/undo`,
        },
    },
    "profile.reorder": {
        instant: true,
        done: () => "Order saved",
        journaled: false,
        send: {
            verb: "PUT",
            path: () => "/api/profiles/order",
            body: (target, params) => ({ ids: params.ids }),
        },
    },
    "group.reorder": {
        instant: true,
        done: () => "Order saved",
        journaled: false,
        send: {
            verb: "PUT",
            path: (target, params) => `/api/profiles/${params.profileId}/groups/order`,
            body: (target, params) => ({ ids: params.ids }),
        },
    },
    "disk.hide": {
        instant: true,
        done: (target) => `${target} taken out of the review queue`,
        journaled: false,
        send: {
            verb: "POST",
            path: () => "/api/disk/hidden",
            body: (target) => ({ path: target }),
        },
    },
    "disk.show": {
        instant: true,
        done: (target) => `${target} is back in the review queue`,
        journaled: false,
        send: {
            verb: "DELETE",
            path: () => "/api/disk/hidden",
            body: (target) => ({ path: target }),
        },
    },
    "project.reorder": {
        instant: true,
        done: () => "Order saved",
        journaled: false,
        send: {
            verb: "PUT",
            path: (target, params) => `/api/groups/${params.groupId}/projects/order`,
            body: (target, params) => ({ ids: params.ids }),
        },
    },
    // The accounts of a working contour. The host makes the home of one as
    // the map gains it, and keeps it when the map lets it go.
    "account.add": {
        title: (target, params) => `Add ${params.agentLabel} account "${target}" to ${params.contour}?`,
        effect: (params) => (params.agent === "agy"
            ? `The host makes the home of the account under contour ${params.contour}, all of it the account's own. `
                + "It runs on the sign-in of agy on the host, which every Gemini account shares."
            : `The host makes the home of the account under contour ${params.contour}: its own sign-in, `
                + `and everything else ${params.agentLabel} keeps shared with the other accounts of the contour. `
                + "It starts signed out: Sign in on its card signs it in."),
        done: (target) => `Account "${target}" added`,
        ok: "Add",
        journaled: false,
        fieldConflict: true,
        send: {
            verb: "POST",
            path: (target, params) => `/api/profiles/${params.profileId}/accounts`,
            body: (target, params) => params.fields,
        },
    },
    "account.save": {
        title: (target) => `Save account "${target}"?`,
        effect: "The pool and the place of the account change on the map; its home and its sessions stay as they are.",
        done: (target) => `Account "${target}" saved`,
        ok: "Save",
        instant: true,
        journaled: false,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/accounts/${params.id}`,
            body: (target, params) => params.fields,
        },
    },
    "account.signin": {
        title: (target) => `Sign account "${target}" in?`,
        effect: (params) => `A terminal of the panel opens in the home of the account and runs `
            + `${params.agent === "codex" ? "codex login --device-auth" : "claude auth login"}: the sign-in is finished there.`,
        done: (target) => `The sign-in of "${target}" is open`,
        ok: "Sign in",
        instant: true,
        journaled: false,
        send: {
            verb: "POST",
            path: (target, params) => `/api/accounts/${params.id}/login`,
        },
    },
    // The token a claude account runs on: the service hands it to the host,
    // which keeps it, and the map keeps its print and its term.
    "account.puttoken": {
        title: (target, params) => (params.first ? `Run account "${target}" on a token?`
            : params.replace ? `Replace the token of account "${target}"?` : `Put the token of account "${target}"?`),
        effect: (params) => (params.first
            ? "New, resumed and restarted sessions of the account start on the token, with no Remote Control or connectors of claude.ai. "
            : "New, resumed and restarted sessions start on this token; live ones keep the one they started on. ")
            + "The host keeps the token in a file only you read; the panel keeps its print and its term.",
        done: (target) => `The token of "${target}" is put`,
        ok: (params) => (params.first ? "Run on it" : params.replace ? "Replace" : "Put"),
        journaled: false,
        send: {
            verb: "PUT",
            path: (target, params) => `/api/accounts/${params.id}/token`,
            body: (target, params) => (params.until ? { token: params.token, until: params.until } : { token: params.token }),
        },
    },
    "account.tokenuntil": {
        title: (target) => `Change the term of the token of account "${target}"?`,
        effect: "The map keeps the new term and warns by it; the token itself stays as it is.",
        done: (target) => `The term of the token of "${target}" saved`,
        ok: "Save",
        instant: true,
        journaled: false,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/accounts/${params.id}`,
            body: (target, params) => ({ tokenUntil: params.until }),
        },
    },
    "account.droptoken": {
        title: (target) => `Take the token of account "${target}" off?`,
        effect: "The token leaves the host. The account stays on a token: its new, resumed and restarted sessions do not start "
            + "until another is put, rather than start on the sign-in of its home. Live sessions keep running.",
        done: (target) => `The token of "${target}" is off`,
        ok: "Take off",
        danger: true,
        journaled: false,
        send: {
            verb: "DELETE",
            path: (target, params) => `/api/accounts/${params.id}/token`,
        },
    },
    "account.tohome": {
        title: (target) => `Run account "${target}" on the sign-in of its home?`,
        effect: "The token leaves the host. New, resumed and restarted sessions start on the sign-in its home holds, "
            + "and Sign in on its card signs it in where it holds none. Live sessions keep the token they started on.",
        done: (target) => `"${target}" runs on the sign-in of its home`,
        ok: "Go back",
        journaled: false,
        send: {
            verb: "PATCH",
            path: (target, params) => `/api/accounts/${params.id}`,
            body: () => ({ auth: "home" }),
        },
    },
    "account.remove": {
        title: (target) => `Delete account "${target}"?`,
        effect: (params) => "The account leaves the map"
            + (params.bound.length > 0 ? ` with its bindings — ${params.bound.join(", ")}` : "")
            + ". Its home stays on the host: the sign-in, the settings and what its sessions left; the note after names the directory.",
        done: (target) => `Account "${target}" deleted`,
        ok: "Delete",
        danger: true,
        journaled: false,
        send: {
            verb: "DELETE",
            path: (target, params) => `/api/accounts/${params.id}`,
        },
    },
    "account.bind": {
        title: (target, params) => `Start the ${params.agentLabel} sessions of ${target} on account "${params.name}"?`,
        effect: "New sessions start on the account; live ones keep the home they started on.",
        done: (target) => `${target} bound`,
        ok: "Bind",
        instant: true,
        journaled: false,
        send: {
            verb: "PUT",
            path: (target, params) => `/api/${BIND_PATHS[params.level]}/${params.id}/bindings/${params.agent}`,
            body: (target, params) => ({ account: params.account }),
        },
    },
    "account.unbind": {
        title: (target, params) => `Let the ${params.agentLabel} sessions of ${target} inherit their account?`,
        effect: "New sessions start on the account bound above, or on the contour's own directory where nothing is; live ones keep theirs.",
        done: (target) => `${target} inherits`,
        ok: "Inherit",
        instant: true,
        journaled: false,
        send: {
            verb: "DELETE",
            path: (target, params) => `/api/${BIND_PATHS[params.level]}/${params.id}/bindings/${params.agent}`,
        },
    },
    "contourrule.add": {
        title: (target) => `Add rule to ${target}?`,
        effect: "New sessions of this contour receive it at start; live ones keep what they started with.",
        done: (target) => `Rule added to ${target}`,
        ok: "Add rule",
        instant: true,
        journaled: false,
        send: {
            verb: "POST",
            path: (_, params) => `/api/profiles/${params.profileId}/rules`,
            body: (_, params) => ({ text: params.text }),
        },
    },
    "contourrule.save": {
        title: (target) => `Update rule on ${target}?`,
        effect: "New sessions of this contour receive the updated rule at start; live ones keep what they started with.",
        done: () => "Rule updated",
        ok: "Save rule",
        instant: true,
        journaled: false,
        send: {
            verb: "PATCH",
            path: (_, params) => `/api/contour-rules/${params.id}`,
            body: (_, params) => params.fields,
        },
    },
    "contourrule.reorder": {
        title: (target) => `Reorder rules on ${target}?`,
        effect: "New sessions of this contour receive rules in this order at start; live ones keep what they started with.",
        done: () => "Rules reordered",
        ok: "Reorder",
        instant: true,
        journaled: false,
        send: {
            verb: "PUT",
            path: (_, params) => `/api/profiles/${params.profileId}/rules/order`,
            body: (_, params) => ({ ids: params.ids }),
        },
    },
    "contourrule.remove": {
        title: (target) => `Delete rule from ${target}?`,
        effect: "New sessions stop receiving this rule at start; live ones keep what they started with.",
        done: () => "Rule deleted",
        ok: "Delete",
        danger: true,
        journaled: false,
        send: {
            verb: "DELETE",
            path: (_, params) => `/api/contour-rules/${params.id}`,
        },
    },
    // Plugin screens confirm mutating actions inline on the page, including
    // typed name confirmation for danger actions; instant prevents a second
    // gate sheet from appearing over the inline confirmation.
    "plugin.action": {
        instant: true,
        title: (target, params) => {
            const meta = pluginActionMeta(target, params && params.tool);
            return meta ? `Run "${meta.title}" on ${meta.pluginName}?` : `Run "${(params && params.tool) || "plugin action"}"?`;
        },
        effect: (params, target) => {
            const meta = pluginActionMeta(target, params && params.tool);
            const name = meta ? `${meta.pluginName} (${meta.title})` : ((params && params.tool) || "plugin tool");
            return meta && meta.danger
                ? `Calls ${name} in this contour. This action is marked dangerous and cannot be undone automatically.`
                : `Calls ${name} in this contour and records the tool name and argument keys in the journal.`;
        },
        done: (target, params) => {
            const meta = pluginActionMeta(target, params && params.tool);
            return meta ? `${meta.title} completed` : "Plugin action completed";
        },
        ok: (params, target) => {
            const meta = pluginActionMeta(target, params && params.tool);
            return (meta && meta.title) || "Run";
        },
        danger: (params) => Boolean(pluginActionMeta("", params && params.tool)?.danger),
        second: {
            title: (target, params) => {
                const meta = pluginActionMeta(target, params && params.tool);
                return `Confirm "${(meta && meta.title) || (params && params.tool) || "plugin action"}"`;
            },
            effect: "This plugin action is marked dangerous. Confirm once more to execute it and write it to the journal.",
            ok: (params, target) => {
                const meta = pluginActionMeta(target, params && params.tool);
                return (meta && meta.title) || "Run";
            },
        },
    },
};

// The entry of the map a binding is on, by its level, in the paths of the service.
const BIND_PATHS = { contour: "profiles", group: "groups", project: "projects" };

// known reports whether the identifier is a registered action.
export function known(id) {
    return Object.hasOwn(ACTIONS, id);
}

const NAMES = {
    "container.stop": "Stop",
    "container.restart": "Restart",
    "container.start": "Start",
    "stack.up": "Bring up stack",
    "codex.update": "Update Codex",
    "claude.update": "Update Claude",
    "stack.down": "Bring down stack",
    "session.close": "Close session",
    "session.finalize": "Wrap up session",
    "session.prepare.cancel": "Cancel a preparation",
    "session.restart": "Restart session",
    "session.reset": "Reset session context",
    "session.convert": "Convert session",
    "session.move": "Move session",
    "session.kill": "Kill session",
    "session.open": "Open session",
    "session.resume": "Resume session",
    "session.switch": "Move between the stream and tmux",
    "session.bgattach": "Open background session in terminal",
    "session.bgstop": "Stop background session",
    "session.bgadopt": "Move background session to panel",
    "session.send": "Write to session",
    "act.run": "Run a chain step",
    "act.stop": "Stop a chain step",
    "act.cancel": "Cancel a chain",
    "act.withdraw": "Withdraw a claim",
    "session.shell": "Run a shell command",
    // No screen sends a letter: a session writes one to another with a tool
    // of the panel's server, and the journal names it here.
    "session.letter": "Letter from another session",
    // Nor does one stand a session under another: a request on the local
    // listener does it, and the journal names it here.
    "session.parent": "Stand a session under another",
    "session.unqueue": "Take back a queued message",
    "session.answer": "Answer the question",
    "session.dismiss": "Dismiss the question",
    "session.permit": "Answer the permission request",
    "session.stop": "Stop the work",
    "session.background": "Send to the background",
    "session.escape": "Free the composer",
    "task.stop": "Stop background work",
    "agent.stop": "Stop subagent",
    // Sessions record starts after the private socket accepts them; no screen starts them.
    "session.ready": "Ready for restart",
    "session.freeze": "Put session to sleep",
    "session.thaw": "Wake session",
    "term.peek": "Read a chain step's terminal",
    // No screen makes the home of an account: the map asks for it when it
    // gains the account, and lets it go before it lets the account go; the
    // service guards the homes on its own.
    "account.make": "Make the home of an account",
    "account.drop": "Let the home of an account go",
    "account.guard": "Guard the home of an account",
    "account.login": "Sign an account in",
    "account.token": "Put the token of an account",
    "account.untoken": "Take the token of an account off",
    "project.pause": "Pause sessions",
    "host.shutdown": "Shut down all sessions",
    "observer.start": "Start an observer",
    "alarm.set": "Set an alarm",
    "observer.stop": "Stop an observer",
    "alarm.cancel": "Cancel an alarm",
    "session.file": "Send file",
    "session.command": "Slash command",
    "session.set": "Change a setting",
    "session.mcp": "Change an MCP server",
    "session.rename": "Rename the session",
    "session.role": "Set the role of the session",
    "session.checklist": "Edit the checklist of the session",
    "session.intent": "Set the messages of the session",
    "session.pin": "Pin or unpin the session group",
    "session.remote": "Remote Control",
    "session.detach": "Detach a session from its parent",
    "secret.put": "Save a secret",
    "secret.drop": "Remove a secret",
    "window.open": "Open window",
    "window.close": "Close window",
    "term.start": "Start a terminal",
    "term.close": "Close a terminal",
    "tmux.close": "Close a tmux terminal",
    "term.rename": "Rename a terminal tab",
    "term.console": "Open a terminal in a window",
    "device.revoke": "Revoke device",
    "device.revokeSelf": "Revoke device",
    "device.rename": "Rename device",
    "enroll.issue": "Issue code",
    "node.rename": "Rename connected machine",
    "node.remove": "Disconnect machine",
    "peerkey.create": "Issue peer key",
    "peerkey.revoke": "Revoke peer key",
    "push.disable": "Turn off notifications",
    "push.test": "Test notification",
    "profile.add": "Create profile",
    "profile.edit": "Edit profile",
    "profile.remove": "Delete profile",
    "group.add": "Create group",
    "group.edit": "Edit group",
    "group.remove": "Delete group",
    "project.add": "Create project",
    "profile.save": "Save profile",
    "profile.unpin": "Remove copies from projects",
    "group.save": "Save group",
    "group.move": "Move projects to another group",
    "project.save": "Save project",
    "project.edit": "Edit project",
    "project.remove": "Delete project",
    "project.move": "Move project to another contour",
    "project.restore": "Restore project",
    "disk.hide": "Hide directory",
    "disk.show": "Restore directory",
    "profile.reorder": "Reorder profile",
    "group.reorder": "Reorder group",
    "project.reorder": "Reorder project",
    "contourrule.add": "Add contour rule",
    "contourrule.save": "Update contour rule",
    "contourrule.reorder": "Reorder contour rules",
    "contourrule.remove": "Delete contour rule",
    "plugin.action": "Run plugin action",
};

export function actionName(kind) {
    return NAMES[kind] || kind;
}
