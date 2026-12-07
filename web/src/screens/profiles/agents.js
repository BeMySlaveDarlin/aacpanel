// Declarative descriptors for launchable agents on the settings screens.
// Adding another launchable agent is a new entry in LAUNCH_AGENTS without new
// layout code in the screens.
import { Icon } from "../../ui/icons.js";

export const EFFORT_LABELS = {
    minimal: "Minimal",
    low: "Low",
    medium: "Medium",
    high: "High",
    xhigh: "Extra",
    max: "Max",
    ultra: "Ultra",
};

export const PERM_STOPS = [
    { id: "plan", label: "Plan", short: "Plan", icon: Icon.plan },
    { id: "ask", label: "Ask", short: "Ask", icon: Icon.hand },
    { id: "acceptEdits", label: "Accept edits", short: "Edits", icon: Icon.braces },
    { id: "auto", label: "Auto", short: "Auto", icon: Icon.bolt },
];

export const WHERE_STOPS = [
    { id: "panel", label: "In panel", short: "Panel", icon: Icon.monitor },
    { id: "terminal", label: "In terminal", short: "Terminal", icon: Icon.terminal },
];

export const LAUNCH_AGENTS = [
    {
        id: "claude",
        name: "Claude",
        fullName: "Claude Code",
        leaveToName: "claude",
        glyph: Icon.claude,
        keys: {
            model: "model",
            effort: "effort",
            permissions: "permissionMode",
            transport: "transport",
            panelTools: "panelTools",
            remoteControl: "remoteControl",
            env: "env",
            args: "args",
        },
        permToStored: { plan: "plan", ask: "default", acceptEdits: "acceptEdits", auto: "auto" },
        storedToPerm: { plan: "plan", default: "ask", acceptEdits: "acceptEdits", auto: "auto" },
        defaultPerm: "ask",
        unsetPermLabel: "Ask",
        whereToStored: { panel: "stream", terminal: "tmux" },
        storedToWhere: { stream: "panel", tmux: "terminal" },
        defaultWhere: "terminal",
        terminalAutoRestart: true,
        supportsRemoteControl: true,
        remoteControlOnlyIn: "",
        supportsProcessEnv: true,
        remoteNote: "",
        processNote: "",
    },
    {
        id: "codex",
        name: "Codex",
        fullName: "Codex",
        leaveToName: "codex",
        glyph: Icon.openai,
        keys: {
            model: "codexModel",
            effort: "codexEffort",
            permissions: "codexPermissionMode",
            transport: "codexTransport",
            panelTools: "panelTools",
            remoteControl: "",
            env: "",
            args: "",
        },
        permToStored: { plan: "plan", ask: "ask", acceptEdits: "acceptEdits", auto: "auto" },
        storedToPerm: { plan: "plan", ask: "ask", acceptEdits: "acceptEdits", auto: "auto" },
        defaultPerm: "",
        unsetPermLabel: "Config",
        whereToStored: { panel: "daemon", terminal: "tmux" },
        storedToWhere: { daemon: "panel", tmux: "terminal" },
        defaultWhere: "panel",
        terminalAutoRestart: false,
        supportsRemoteControl: false,
        remoteControlOnlyIn: "",
        supportsProcessEnv: false,
        remoteNote: "Contour-wide in Codex",
        processNote: "Shared across contour",
    },
    {
        id: "agy",
        name: "Gemini",
        fullName: "Gemini",
        leaveToName: "Gemini",
        glyph: Icon.gemini,
        keys: {
            model: "agyModel",
            effort: "agyEffort",
            permissions: "agyPermissionMode",
            transport: "agyTransport",
            panelTools: "panelTools",
            remoteControl: "agyRemoteControl",
            env: "",
            args: "",
        },
        permToStored: { plan: "plan", ask: "ask", acceptEdits: "acceptEdits", auto: "auto" },
        storedToPerm: { plan: "plan", ask: "ask", acceptEdits: "acceptEdits", auto: "auto" },
        defaultPerm: "",
        unsetPermLabel: "Default",
        whereToStored: { panel: "stream", terminal: "tmux" },
        storedToWhere: { stream: "panel", tmux: "terminal" },
        defaultWhere: "panel",
        terminalAutoRestart: false,
        supportsRemoteControl: true,
        remoteControlOnlyIn: "terminal",
        supportsProcessEnv: false,
        remoteNote: "Terminal mode only",
        processNote: "Not configurable in Gemini",
    },
];

export function agentDescriptor(id) {
    return LAUNCH_AGENTS.find((a) => a.id === id) || LAUNCH_AGENTS[0];
}

// permStop maps a stored schema value to its unified scale stop id, or "" for
// held or unset values.
export function permStop(agent, param, stored) {
    if (stored === null || stored === undefined || stored === "") return agent.defaultPerm;
    if (param && (param.held || []).includes(stored)) return "";
    return agent.storedToPerm[stored] || "";
}

// permShort returns the concise permission word used in compact summaries.
export function permShort(agent, param, stored) {
    if (stored && param && (param.held || []).includes(stored)) return stored;
    const id = permStop(agent, param, stored);
    const stop = PERM_STOPS.find((s) => s.id === id);
    return stop ? stop.short : "";
}

// whereStop maps a stored transport value to "panel" or "terminal".
export function whereStop(agent, stored) {
    if (!stored) return agent.defaultWhere;
    return agent.storedToWhere[stored] || agent.defaultWhere;
}

export function whereShort(agent, stored) {
    const id = whereStop(agent, stored);
    const stop = WHERE_STOPS.find((s) => s.id === id);
    return stop ? stop.short : "";
}

export function effortLabel(value) {
    return EFFORT_LABELS[value] || (value ? String(value) : "");
}
