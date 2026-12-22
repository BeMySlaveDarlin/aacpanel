// Settings controls for contours, groups and projects: segmented pickers,
// connected effort scale, unified 4-stop permissions scale, switches, model
// picker sheet/popover, and environment/argument editors.
import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { Sheet } from "../../ui/sheet.js";
import { Popover } from "../../ui/popover.js";
import { COMMANDS } from "../../actions/registry.js";
import { label, sourceOf, tokens } from "./draft.js";
import { EFFORT_LABELS, PERM_STOPS, agentDescriptor } from "./agents.js";

const ALIASES = (COMMANDS.model.args || []).filter((value) => value !== "default");

const FAMILY = /(opus|sonnet|haiku|fable)/i;

function familyOf(model) {
    const found = FAMILY.exec(String(model || ""));
    return found ? found[1].toLowerCase() : "";
}

function windowShort(tokensN) {
    if (!tokensN) return "";
    if (tokensN >= 1000000) return `${Math.round(tokensN / 100000) / 10}M`.replace(".0", "");
    return `${Math.round(tokensN / 1000)}K`;
}

export function catalogRows(catalog) {
    return (catalog && catalog.state === "ok" && catalog.models) || [];
}

// An alias of the menu is a line whose value is not the model it stands for.
function isAlias(row) {
    return Boolean(row.value) && row.value !== row.id;
}

// modelRows returns what the Claude model picker offers. The catalogue is the
// menu claude gave at a handshake on the stream: its aliases come first, each
// with the model it stands for now, then the aliases the menu does not name,
// which claude resolves on its own, then the versions the menu names that no
// alias already stands for. Its default is the "leave it to claude" line of
// the list, not a line of its own. Without a catalogue only aliases are shown.
export function modelRows(catalog) {
    const rows = catalogRows(catalog);
    const aliases = rows.filter((row) => isAlias(row) && row.value !== "default");
    const out = aliases.map((row) => {
        const wide = windowShort(row.window);
        return {
            value: row.value,
            name: row.value,
            meta: wide,
            meaning: `now ${row.name || row.id}${wide ? ` · ${wide}` : ""}`,
        };
    });
    for (const alias of ALIASES) {
        if (aliases.some((row) => row.value === alias)) continue;
        out.push({
            value: alias,
            name: alias,
            meta: alias.includes("[1m]") ? "1M" : "",
            meaning: "an alias: claude picks the model behind it",
        });
    }
    const named = new Set(aliases.map((row) => row.id));
    for (const row of rows) {
        if (isAlias(row) || named.has(row.id)) continue;
        named.add(row.id);
        const wide = windowShort(row.window);
        out.push({
            value: row.id,
            name: row.name || row.id,
            meta: wide,
            meaning: `this version and no other${wide ? ` · ${wide}` : ""}`,
        });
    }
    return out;
}

function titled(word) {
    return word ? word[0].toUpperCase() + word.slice(1) : word;
}

// traitOf returns what a Claude model takes — its efforts and whether it has
// Auto — when a stream session has reported it; null otherwise. An alias is
// read through the model the menu says it stands for.
export function traitOf(traits, catalog, model) {
    if (!traits || !model) return null;
    if (traits[model]) return traits[model];
    const row = catalogRows(catalog).find((r) => r.value === model);
    return (row && traits[row.id]) || null;
}

// struck returns why a model does not take an option, or "".
export function struck(param, value, trait, modelName) {
    if (!trait) return "";
    const name = titled(familyOf(modelName)) || modelName;
    if (param.key === "effort") {
        if (!trait.effort) return `${name} has no effort`;
        if ((trait.efforts || []).length > 0 && !trait.efforts.includes(value)) return `${name} does not take it`;
    }
    if (param.key === "permissionMode" && value === "auto" && !trait.autoMode) return `${name} has no Auto`;
    return "";
}

export function ResetIcon() {
    return Icon.resume();
}

export function AgentGlyph({ agent }) {
    return html`<span class=${`pzglyph ${agent.id}`}>${agent.glyph()}</span>`;
}

// MetaAction renders quiet origin or always-visible one-click reset on a row:
// - Set here -> always-visible reset button naming the fallback value.
// - Inherited from intermediate ancestor (Group on Project, Account on Contour) -> plain text.
// - Base contour or panel default -> silent.
export function MetaAction({ isOwn, fallback, sourceLayer, sourceName, place, onReset, label: name }) {
    if (isOwn && onReset) {
        return html`
            <button class="pzreset" type="button" onClick=${onReset}
                    title=${`Reset ${name || ""} to ${fallback}`.trim()}
                    aria-label=${`Reset ${name || "setting"} to ${fallback}`}>
                <${ResetIcon} />${fallback}
            </button>
        `;
    }
    if (place === "project" && sourceLayer === "group" && sourceName) {
        return html`<span class="pzfrom">${sourceName}</span>`;
    }
    if (place === "contour" && sourceLayer === "account") {
        return html`<span class="pzfrom">${sourceName || "account"}</span>`;
    }
    if (sourceLayer === "none" && sourceName) {
        return html`<span class="pzfrom">${sourceName}</span>`;
    }
    return null;
}

export function RowLabel({ label: name, isOwn, unsaved, fallback, sourceLayer, sourceName, place, onReset }) {
    return html`
        <div class="pzrowhead">
            <span class="pzlblwrap">
                <span class="pzname">${name}</span>
                ${unsaved && html`<span class="pzdotdraft" title="Unsaved"></span>`}
            </span>
            <${MetaAction} isOwn=${isOwn} fallback=${fallback} sourceLayer=${sourceLayer}
                           sourceName=${sourceName} place=${place} onReset=${onReset} label=${name} />
        </div>
    `;
}

export function Segmented({ options, value, isOwn, compact = false, full = false, ariaLabel, onPick }) {
    return html`
        <div class=${`pzseg${compact ? " compact" : ""}${full ? " full" : ""}`} role="group" aria-label=${ariaLabel}>
            ${options.map((o) => {
                const on = value === o.id;
                return html`
                    <button key=${String(o.id)} type="button"
                            class=${`pzsegbtn${on ? " on" : ""}${on && isOwn ? " own" : ""}`}
                            aria-pressed=${on ? "true" : "false"}
                            onClick=${() => onPick(o.id, on)}>
                        ${o.icon && o.icon()}
                        <span>${o.label}</span>
                    </button>
                `;
            })}
        </div>
    `;
}

export function EffortScale({ offers, value, isOwn, why, onPick }) {
    const idx = offers.indexOf(value);
    return html`
        <div class="pzscale" data-own=${isOwn ? "1" : "0"} role="radiogroup" aria-label="Effort">
            ${offers.map((id, i) => {
                const on = id === value;
                const past = idx >= 0 && i < idx && id !== "ultra";
                const strike = why ? why(id) : "";
                return html`
                    <button key=${id} type="button" role="radio" aria-checked=${on ? "true" : "false"}
                            data-struck=${strike ? "1" : "0"}
                            title=${strike || undefined}
                            class=${`pzstep${on ? " on" : ""}${on && isOwn ? " own" : ""}${past ? " past" : ""}${id === "ultra" ? " ultra" : ""}`}
                            onClick=${() => onPick(id, on)}>
                        ${EFFORT_LABELS[id] || id}
                    </button>
                `;
            })}
        </div>
    `;
}

export function PermScale({ value, isOwn, held = "", why, onPick, onUseScale }) {
    return html`
        <div class="pzpermwrap">
            <div class="pzperm" role="radiogroup" aria-label="Permissions">
                ${PERM_STOPS.map((p) => {
                    const on = !held && value === p.id;
                    const strike = why ? why(p.id) : "";
                    return html`
                        <button key=${p.id} type="button" role="radio" aria-checked=${on ? "true" : "false"}
                                data-struck=${strike ? "1" : "0"}
                                title=${strike || undefined}
                                class=${`pzpstop${on ? " on" : ""}${on && isOwn ? " own" : ""}`}
                                onClick=${() => onPick(p.id, on)}>
                            ${p.icon()}<span>${p.label}</span>
                        </button>
                    `;
                })}
            </div>
            ${held && html`
                <div class="pzheld">
                    <span>Map holds <code>${held}</code> (off-scale)</span>
                    <button class="pzreset" type="button" onClick=${onUseScale}>
                        <${ResetIcon} />Use scale
                    </button>
                </div>
            `}
        </div>
    `;
}

export function Toggle({ checked, isOwn, label: name, onToggle }) {
    return html`
        <button class="pzsw" type="button" role="switch" aria-label=${name}
                aria-checked=${checked ? "true" : "false"} data-own=${isOwn ? "1" : "0"}
                onClick=${onToggle}></button>
    `;
}

// ModelSheet is the list of models as a sheet, on the phone.
export function ModelSheet({ open, param, onClose, ...rest }) {
    return html`
        <${Sheet} open=${open} onClose=${onClose} label=${param.label}>
            <${ModelList} param=${param} ...${rest} />
        <//>
    `;
}

// ModelPopover is the same list dropped from the model's row on a wide
// screen, with the draft's bar at its foot.
export function ModelPopover({ open, param, onClose, ...rest }) {
    return html`
        <${Popover} open=${open} onClose=${onClose} label=${param.label}>
            <${ModelList} param=${param} ...${rest} />
        <//>
    `;
}

function ModelList({ param, eff, mine, catalog, contour, rows: given, note, onPick, bar }) {
    const rows = given || modelRows(catalog);
    const fromCatalogue = catalogRows(catalog).length > 0;
    const below = eff.below || { layer: "claude", value: null };
    const agent = agentDescriptor(param.agent || "claude").leaveToName;
    return html`
        <div class="pzsheet">
            <h3>${param.label}</h3>
            <p class="pzhelp">${note !== undefined ? note : fromCatalogue
                ? "the menu claude gave the last session on the stream: an alias follows the model behind it, a version stays"
                : `account ${contour}: its models are listed after its first session on the stream — until then, aliases`}</p>
            <div class="pzlist" role="listbox" aria-label=${param.label}>
                ${rows.map((r) => html`
                    <button key=${r.value} class="pzline" type="button" role="option"
                            aria-selected=${mine === r.value ? "true" : "false"}
                            onClick=${() => onPick(r.value)}>
                        <span class="pzcheck">${mine === r.value ? Icon.check() : ""}</span>
                        <span class="pzlinebody">
                            <span class="pzlinename">${r.name}</span>
                            <span class="pzhelp">${r.meaning}</span>
                        </span>
                    </button>
                `)}
                <button class="pzline" type="button" role="option"
                        aria-selected=${mine === null ? "true" : "false"}
                        onClick=${() => onPick(null)}>
                    <span class="pzcheck">${mine === null ? Icon.check() : ""}</span>
                    <span class="pzlinebody">
                        <span class="pzlinename">${below.layer === "claude"
                            ? `Leave it to ${agent}`
                            : `Use ${sourceOf(below.layer)}'s value (${label(param, below.value)})`}</span>
                        <span class="pzhelp">${below.layer === "claude" ? param.unset : "followed when it changes there"}</span>
                    </span>
                </button>
            </div>
            ${bar}
        </div>
    `;
}

// EnvRows renders KEY = value lines: own entries are removable, inherited
// entries show their origin layer and can be overridden by adding the same key.
export function EnvRows({ eff, mine, layer, onSet }) {
    const [key, setKey] = useState("");
    const [value, setValue] = useState("");
    const [adding, setAdding] = useState(false);
    const ownEnv = mine || {};
    const all = eff.value && typeof eff.value === "object" ? eff.value : {};
    const from = eff.from || {};
    const below = Object.keys(all).filter((k) => !(k in ownEnv) && from[k] !== layer);
    const add = () => {
        const k = key.trim();
        if (!k) return;
        onSet({ ...ownEnv, [k]: value });
        setKey("");
        setValue("");
        setAdding(false);
    };
    const drop = (k) => {
        const next = { ...ownEnv };
        delete next[k];
        onSet(Object.keys(next).length > 0 ? next : null);
    };
    return html`
        <div class="pzkv">
            ${Object.entries(ownEnv).map(([k, v]) => html`
                <div class="pzkvrow" key=${k}>
                    <code class="pzkvk">${k}</code><span class="pzkveq">=</span><code class="pzkvv">${v}</code>
                    <button class="pzx" type="button" aria-label=${`remove ${k}`} onClick=${() => drop(k)}>${Icon.close()}</button>
                </div>
            `)}
            ${below.map((k) => html`
                <div class="pzkvrow" key=${k} data-inherited="1">
                    <code class="pzkvk">${k}</code><span class="pzkveq">=</span><code class="pzkvv">${all[k]}</code>
                    <span class="pzhelp">${sourceOf(from[k])}</span>
                </div>
            `)}
            ${adding
                ? html`
                    <div class="pzkvadd">
                        <input class="search" spellcheck=${false} placeholder="KEY" value=${key}
                               onInput=${(e) => setKey(e.target.value)} />
                        <input class="search" spellcheck=${false} placeholder="value" value=${value}
                               onInput=${(e) => setValue(e.target.value)}
                               onKeyDown=${(e) => { if (e.key === "Enter") add(); }} />
                        <button class="btn" type="button" onClick=${add}>Add</button>
                    </div>
                `
                : html`<button class="pzadd" type="button" onClick=${() => setAdding(true)}>+ Add variable</button>`}
        </div>
    `;
}

// ArgTokens renders extra CLI arguments word by word: setting a list on this
// level replaces the inherited list.
export function ArgTokens({ eff, mine, layer, onSet }) {
    const [text, setText] = useState("");
    const list = Array.isArray(mine) ? mine : [];
    const below = mine === null && Array.isArray(eff.value) && eff.layer !== layer ? eff.value : [];
    const add = () => {
        const words = tokens(text);
        if (words.length === 0) return;
        onSet([...list, ...words]);
        setText("");
    };
    const drop = (at) => {
        const next = list.filter((_, i) => i !== at);
        onSet(next.length > 0 ? next : null);
    };
    return html`
        <div class="pztokens">
            ${list.map((word, i) => html`
                <span class="pztoken" key=${`${i}:${word}`}>
                    <code>${word}</code>
                    <button class="pzx" type="button" aria-label=${`remove ${word}`} onClick=${() => drop(i)}>${Icon.close()}</button>
                </span>
            `)}
            ${below.map((word, i) => html`<span class="pztoken" data-inherited="1" key=${`b${i}`}><code>${word}</code></span>`)}
            <span class="pztokenadd">
                <input class="search" spellcheck=${false} placeholder="+ Add argument" value=${text}
                       onInput=${(e) => setText(e.target.value)}
                       onKeyDown=${(e) => { if (e.key === "Enter") add(); }} />
                ${text.trim() && html`<button class="btn" type="button" onClick=${add}>Add</button>`}
            </span>
        </div>
    `;
}
