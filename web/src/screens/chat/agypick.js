// How a Gemini (agy) session thinks, what it may do and which slash commands
// it takes, picked from the band under the composer: model and effort behind
// one chip, permission mode behind another, and commands behind a third.
// Phones open sheets; wide screens open menus over the composer.

import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { useAction } from "../../actions/gate.js";
import { COMMANDS, REFUSED } from "../../actions/registry.js";
import { knows, whyNot } from "../../exec.js";
import { Icon } from "../../ui/icons.js";
import { Sheet } from "../../ui/sheet.js";
import { useToast } from "../../ui/toasts.js";
import { EffortScale, effortName, PickRow } from "./picker.js";

// The four permission modes a Gemini session takes, aligned with the panel's
// unified permission scale (action.AgyModes) and mapped to ACP modes on the
// executor. The short label fits a narrow phone band beside the model name.
export const AGY_MODES = [
    { value: "plan", name: "Plan", short: "Plan", desc: "Plans before editing; read-only tools only", icon: Icon.plan, tone: "plan" },
    { value: "ask", name: "Ask", short: "Ask", desc: "Asks before file edits and shell commands", icon: Icon.hand, tone: "manual" },
    { value: "acceptEdits", name: "Accept edits", short: "Edits", desc: "Accepts file edits; asks for shell commands", icon: Icon.braces, tone: "edits" },
    { value: "auto", name: "Auto", short: "Auto", desc: "Runs tools automatically without asking", icon: Icon.bolt, tone: "auto" },
];

const MENUS = new Set(["think", "perm", "commands"]);

// normalizeAgyMode translates both ACP mode ids (from holder state) and
// unified panel stops (from /api/session/models) onto AGY_MODES values.
export function normalizeAgyMode(mode) {
    switch (mode) {
    case "plan":
        return "plan";
    case "ask":
    case "default":
        return "ask";
    case "acceptEdits":
    case "accept-edits":
        return "acceptEdits";
    case "auto":
        return "auto";
    default:
        return "";
    }
}

// agyModeOf describes the active permission mode for the band and pickers.
export function agyModeOf(mode) {
    const normalized = normalizeAgyMode(mode);
    const preset = AGY_MODES.find((m) => m.value === normalized) || null;
    if (preset) return { preset, value: preset.value, word: preset.name, short: preset.short };
    return { preset: null, value: "", word: mode || "Mode", short: mode || "Mode" };
}

function modelsOf(catalog) {
    return (catalog && catalog.state === "ok" && catalog.models) || [];
}

function activeModelOf(catalog, model) {
    return modelsOf(catalog).find((m) => m.model === model) || null;
}

// levelsOf returns the thinking levels the model supports; an empty array means
// the model exposes no thought_level option (such as Orchestrator), so the
// effort scale is hidden rather than disabled.
function levelsOf(catalog, model) {
    const found = activeModelOf(catalog, model);
    return found && Array.isArray(found.efforts) ? found.efforts : [];
}

function catalogNote(catalog) {
    if (!catalog) return "asking Gemini for its models…";
    if (catalog.state === "ok") return modelsOf(catalog).length ? "" : "Gemini lists no models";
    return `the models of Gemini were not read: ${catalog.reason || "the panel did not answer"}`;
}

// commandsList merges /compact with the slash commands the session advertised,
// dropping refused panel commands and keeping /compact first.
export function commandsList(commands) {
    const raw = (commands && commands.state === "ok" && Array.isArray(commands.list)) ? commands.list : [];
    const seen = new Set();
    const out = [];
    const add = (one) => {
        if (!one || !one.name) return;
        const key = String(one.name).toLowerCase();
        if (REFUSED[key] || seen.has(key)) return;
        seen.add(key);
        out.push({ name: one.name, description: one.description || "" });
    };
    const compact = raw.find((c) => c && String(c.name).toLowerCase() === "compact");
    add({ name: "compact", description: (compact && compact.description) || COMMANDS.compact.name });
    for (const one of raw) add(one);
    return out;
}

function commandsNote(commands) {
    if (!commands) return "asking Gemini for its commands…";
    if (commands.state === "ok") return "";
    return `session commands were not read: ${commands.reason || "the panel did not answer"}`;
}

// useAgyPick holds optimistic selections until the next live update reflects them.
// Switching to a model without thinking levels clears the shown effort at once
// so the chip and effort scale stay honest before the holder echoes back.
export function useAgyPick(name, live, catalog) {
    const run = useAction();
    const toast = useToast();
    const [chosen, setChosen] = useState({});
    useEffect(() => { setChosen({}); }, [name, live.model, live.effort, live.mode]);

    const model = chosen.model || live.model || (catalog && catalog.picked) || "";
    const effort = "effort" in chosen ? chosen.effort : (live.effort || (catalog && catalog.effort) || "");
    const mode = normalizeAgyMode(chosen.mode || live.mode || (catalog && catalog.mode) || "");
    const now = { model, effort, mode };

    const set = async (setting, said) => {
        const result = await run("session.set", name, setting);
        if (!result.ok) return result;
        const detail = result.data && result.data.detail;
        toast(said, detail || "from the next message");
        const next = { ...setting };
        if (setting.model) {
            const found = modelsOf(catalog).find((m) => m.model === setting.model);
            if (found) {
                const levels = found.efforts || [];
                if (!levels.length) next.effort = "";
                else if (!levels.includes(now.effort)) next.effort = found.effort || levels[0];
            }
        }
        setChosen((was) => ({ ...was, ...next }));
        return result;
    };
    return { now, set };
}

function ThinkWord({ now, catalog }) {
    const active = activeModelOf(catalog, now.model);
    const label = (active && active.name) || now.model || "model";
    const effort = now.effort ? html`<span class="pkeff">· ${effortName(now.effort)}</span>` : "";
    return html`${Icon.thinking()}<span class="cxword">${label}${effort}</span>`;
}

// AgyStrip is the composer band for a Gemini session: model + effort,
// permission mode, and slash commands. On wide screens each chip opens a menu
// over the composer; on phones each opens a sheet via AgySheets.
export function AgyStrip({ wide, exec, now, open, onOpen, onCompact, onCommand, catalog, commands, set }) {
    const canSet = knows(exec, "session.set");
    const setWhy = canSet ? "" : whyNot(exec, "session.set");
    const canCompact = knows(exec, "session.command");
    const mode = agyModeOf(now.mode);
    const box = useRef(null);
    const close = () => onOpen("");
    const menu = wide && MENUS.has(open) ? open : "";
    const models = modelsOf(catalog);
    const levels = levelsOf(catalog, now.model);
    const cmds = commandsList(commands);

    const choose = (setting, said) => {
        close();
        return set(setting, said);
    };
    const pickCommand = (cmd) => {
        if (cmd.name === "compact") {
            if (!canCompact) return;
            close();
            onCompact();
            return;
        }
        close();
        onCommand(cmd);
    };

    useLayoutEffect(() => {
        if (!menu) return undefined;
        const away = (event) => { if (box.current && !box.current.contains(event.target)) close(); };
        const keys = (event) => {
            if (event.key === "Escape") { close(); return; }
            const n = Number(event.key);
            if (!Number.isInteger(n) || n < 1) return;
            if (menu === "commands") {
                const one = cmds[n - 1];
                if (!one) return;
                event.preventDefault();
                pickCommand(one);
                return;
            }
            const one = menu === "perm" ? AGY_MODES[n - 1] : menu === "think" ? models[n - 1] : null;
            if (!one) return;
            event.preventDefault();
            if (menu === "perm") choose({ mode: one.value }, `Mode: ${one.name}`);
            else choose({ model: one.model }, `Model: ${one.name || one.model}`);
        };
        document.addEventListener("pointerdown", away);
        document.addEventListener("keydown", keys);
        return () => {
            document.removeEventListener("pointerdown", away);
            document.removeEventListener("keydown", keys);
        };
    }, [menu, catalog, commands, now.model, now.effort, now.mode, canCompact]);

    const toggle = (which) => onOpen(open === which ? "" : which);
    const chips = html`
        <button type="button" class=${`pkchip cxchip cxthink agychip${menu === "think" ? " open" : ""}`} data-pick="think"
                disabled=${!canSet} title=${setWhy || undefined} aria-expanded=${menu === "think" ? "true" : "false"}
                aria-label=${canSet ? "Gemini model and effort — pick another" : "Gemini model and effort"}
                onClick=${() => toggle("think")}><${ThinkWord} now=${now} catalog=${catalog} /></button>
        <button type="button" class=${`pkchip cxchip agychip${menu === "perm" ? " open" : ""}`} data-pick="perm"
                disabled=${!canSet} title=${setWhy || undefined} aria-expanded=${menu === "perm" ? "true" : "false"}
                aria-label=${canSet ? `Gemini permission mode: ${mode.word} — pick another` : `Gemini permission mode: ${mode.word}`}
                onClick=${() => toggle("perm")}>${mode.preset ? mode.preset.icon() : Icon.bolt()}<span class="cxword">${wide ? mode.word : mode.short}</span></button>
        <button type="button" class=${`pkchip cxchip cxthread agychip agycmds${menu === "commands" ? " open" : ""}`} data-pick="commands"
                aria-expanded=${menu === "commands" ? "true" : "false"} aria-label="Gemini commands"
                onClick=${() => toggle("commands")}>${Icon.command()}${wide && html`<span class="cxword">Commands</span>`}</button>
    `;
    if (!wide) return chips;
    return html`
        <div class="pickbar cxbar agybar" ref=${box}>
            ${chips}
            ${menu === "think" && html`
                <div class="pkmenu left cxmenu agymenu" role="menu" aria-label="Gemini model and effort">
                    <div class="pkmenuhead">Model<span class="cxwhen">from the next message</span></div>
                    ${catalogNote(catalog) && html`<p class="pknote cxnote">${catalogNote(catalog)}</p>`}
                    ${models.map((m, i) => html`
                        <${PickRow} key=${m.model} on=${m.model === now.model} name=${m.name || m.model} number=${i + 1}
                                onPick=${() => choose({ model: m.model }, `Model: ${m.name || m.model}`)} />
                    `)}
                    ${levels.length > 0 && html`
                        <div class="pkmenusep"></div>
                        <div class="pkmenuhead"><span>Effort</span><b>${effortName(now.effort)}</b></div>
                        <div class="cxscale">
                            <${EffortScale} levels=${levels} value=${now.effort} ultra=${false}
                                            onPick=${(level) => choose({ effort: level }, `Effort: ${effortName(level)}`)} />
                        </div>
                    `}
                </div>
            `}
            ${menu === "perm" && html`
                <div class="pkmenu left cxmenu agymenu" role="menu" aria-label="Gemini permission mode">
                    <div class="pkmenuhead">Permission mode</div>
                    ${AGY_MODES.map((m, i) => html`
                        <${PickRow} key=${m.value} on=${m.value === mode.value} name=${m.name} desc=${m.desc} number=${i + 1}
                                onPick=${() => choose({ mode: m.value }, `Mode: ${m.name}`)} />
                    `)}
                </div>
            `}
            ${menu === "commands" && html`
                <div class="pkmenu left cxmenu agymenu" role="menu" aria-label="Gemini commands">
                    <div class="pkmenuhead">Commands</div>
                    ${commandsNote(commands) && html`<p class="pknote cxnote">${commandsNote(commands)}</p>`}
                    ${cmds.map((c, i) => {
                        const off = c.name === "compact" && !canCompact;
                        return html`
                            <${PickRow} key=${c.name} name=${`/${c.name}`} desc=${off ? whyNot(exec, "session.command") : c.description}
                                    number=${i < 9 ? i + 1 : 0} disabled=${off} onPick=${() => pickCommand(c)} />
                        `;
                    })}
                </div>
            `}
        </div>
    `;
}

// AgyCommandsPane lists Gemini's slash commands inside a sheet (on phones from
// the band chip, and from QuickCommands "All commands").
export function AgyCommandsPane({ exec, commands, onCompact, onCommand }) {
    const canCompact = knows(exec, "session.command");
    const compactWhy = canCompact ? "" : whyNot(exec, "session.command");
    const list = commandsList(commands);
    const note = commandsNote(commands);
    return html`
        <div class="cmdsheet agycmdsheet">
            <div class="shead cmdtitle"><span class="cmdhead">Commands</span></div>
            <p class="cmdnote">Slash commands advertised by this Gemini session. Compact runs with confirmation; other commands fill the composer.</p>
            ${note && html`<p class="cmdnote">${note}</p>`}
            <ul class="mcplist">
                ${list.map((c) => {
                    const isCompact = c.name === "compact";
                    const off = isCompact && !canCompact;
                    return html`
                        <li key=${c.name}>
                            <button type="button" class="mcprow" disabled=${off}
                                    onClick=${() => (isCompact ? onCompact() : onCommand(c))}>
                                <span class="cmdname">/${c.name}</span>
                                <span class="cmdrownote">${off ? compactWhy : c.description}</span>
                                <span class="crgo">${Icon.chevron()}</span>
                            </button>
                        </li>
                    `;
                })}
            </ul>
        </div>
    `;
}

// AgySheets renders the mobile sheets behind the band chips.
export function AgySheets({ wide, exec, open, onClose, onCompact, onCommand, now, catalog, commands, set }) {
    const pane = wide && MENUS.has(open) ? "" : open;
    const labels = { think: "Gemini model and effort", perm: "Gemini permission mode", commands: "Gemini commands" };
    const mode = agyModeOf(now.mode);
    const models = modelsOf(catalog);
    const levels = levelsOf(catalog, now.model);
    return html`
        <${Sheet} open=${Boolean(pane)} onClose=${onClose} label=${labels[pane] || "Gemini"} inner>
            ${pane === "think" && html`
                <div class="shead pkhead">
                    <div class="pktitles">
                        <span class="stitle">Model</span>
                        <span class="ssub">From the next message</span>
                    </div>
                </div>
                ${catalogNote(catalog) && html`<p class="hint pknote">${catalogNote(catalog)}</p>`}
                ${models.length > 0 && html`
                    <div class="pklist">
                        ${models.map((m) => html`
                            <${PickRow} key=${m.model} on=${m.model === now.model} name=${m.name || m.model}
                                    desc=${m.name && m.name !== m.model ? m.model : ""}
                                    onPick=${() => set({ model: m.model }, `Model: ${m.name || m.model}`)} />
                        `)}
                    </div>
                `}
                ${levels.length > 0 && html`
                    <div class="pkgroup">Effort · <span class="pkval">${effortName(now.effort)}</span></div>
                    <${EffortScale} levels=${levels} value=${now.effort} ultra=${false}
                                    onPick=${(level) => set({ effort: level }, `Effort: ${effortName(level)}`)} />
                `}
            `}
            ${pane === "perm" && html`
                <div class="shead pkhead">
                    <div class="pktitles">
                        <span class="stitle">Permission mode</span>
                        <span class="ssub">Which of Gemini's actions ask you first</span>
                    </div>
                </div>
                <div class="pklist">
                    ${AGY_MODES.map((m) => html`
                        <${PickRow} key=${m.value} on=${m.value === mode.value} icon=${m.icon} tone=${m.tone}
                                name=${m.name} desc=${m.desc}
                                onPick=${() => set({ mode: m.value }, `Mode: ${m.name}`)} />
                    `)}
                </div>
            `}
            ${pane === "commands" && html`
                <${AgyCommandsPane} exec=${exec} commands=${commands}
                                    onCompact=${() => { onClose(); onCompact(); }}
                                    onCommand=${(cmd) => { onClose(); onCommand(cmd); }} />
            `}
        <//>
    `;
}

// useAgyCatalog fetches /api/session/models lazily whenever the model picker
// opens, guarding empty slices omitted by Go JSON encoding.
export function useAgyCatalog(name, open) {
    const [got, setGot] = useState(null);
    const wanted = open === "think";
    useEffect(() => { setGot(null); }, [name]);
    useEffect(() => {
        if (!wanted || !name) return undefined;
        let alive = true;
        (async () => {
            let body;
            try {
                const r = await fetch(`/api/session/models?name=${encodeURIComponent(name)}`, { credentials: "same-origin" });
                body = r.ok ? await r.json() : { state: "unknown", reason: `the server answered ${r.status}` };
            } catch {
                body = { state: "unknown", reason: "the network is unavailable" };
            }
            if (alive) setGot(catalogOf(body));
        })();
        return () => { alive = false; };
    }, [name, wanted]);
    return got;
}

function catalogOf(body) {
    if (!body || body.state !== "ok" || !body.session) {
        return { state: "unknown", reason: (body && body.reason) || "the panel did not answer" };
    }
    const list = Array.isArray(body.session.list) ? body.session.list : [];
    return {
        state: "ok",
        picked: body.session.picked || "",
        effort: body.session.effort || "",
        mode: body.session.mode || "",
        models: list.map((m) => ({
            model: m.value,
            name: m.name || m.value,
            efforts: Array.isArray(m.efforts) ? m.efforts : [],
            effort: m.effort || "",
        })),
    };
}

// useAgyCommands fetches /api/session/commands lazily when the commands menu or
// sheet opens.
export function useAgyCommands(name, wanted) {
    const [got, setGot] = useState(null);
    useEffect(() => { setGot(null); }, [name]);
    useEffect(() => {
        if (!wanted || !name) return undefined;
        let alive = true;
        (async () => {
            let body;
            try {
                const r = await fetch(`/api/session/commands?name=${encodeURIComponent(name)}`, { credentials: "same-origin" });
                body = r.ok ? await r.json() : { state: "unknown", reason: `the server answered ${r.status}` };
            } catch {
                body = { state: "unknown", reason: "the network is unavailable" };
            }
            if (alive) {
                setGot(body && body.state === "ok"
                    ? { state: "ok", list: Array.isArray(body.list) ? body.list : [] }
                    : { state: "unknown", reason: (body && body.reason) || "the panel did not answer" });
            }
        })();
        return () => { alive = false; };
    }, [name, wanted]);
    return got;
}
