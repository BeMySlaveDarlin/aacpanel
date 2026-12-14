// Contour rules table: ordered instructions delivered to every session in the
// contour at start and refreshed live when edited here or through MCP.
import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { useAction } from "../../actions/gate.js";
import { ago } from "../../format.js";

const MAX_RULE = 500;
const MAX_RULES = 50;
const MAX_ENABLED = 8000;

function runeCount(s) {
    return Array.from(s || "").length;
}

function isoTime(unixSec) {
    return unixSec ? new Date(unixSec * 1000).toISOString() : "";
}

export function rulesSummary(contour) {
    const rules = Array.isArray(contour.rules) ? contour.rules : [];
    if (rules.length === 0) return "none";
    const active = rules.filter((r) => r.enabled).length;
    return `${active} of ${rules.length} active`;
}

// ContourRules displays and manages one contour's ordered rules table across
// both phone cards and desktop table columns.
export function ContourRules({ contour, onDone }) {
    const run = useAction();
    const [newText, setNewText] = useState("");
    const [editingId, setEditingId] = useState(0);
    const [editText, setEditText] = useState("");
    const [busy, setBusy] = useState(false);
    const [err, setErr] = useState("");

    const rules = Array.isArray(contour.rules) ? contour.rules : [];
    const activeChars = rules
        .filter((r) => r.enabled)
        .reduce((n, r) => n + runeCount(r.text), 0);
    const newTrimmed = newText.trim();
    const newRunes = runeCount(newTrimmed);
    const editTrimmed = editText.trim();
    const editRunes = runeCount(editTrimmed);
    const editInvalid = editTrimmed === "" || editRunes > MAX_RULE;

    const add = async () => {
        if (busy || newTrimmed === "" || newRunes > MAX_RULE) return;
        setBusy(true);
        setErr("");
        const res = await run("contourrule.add", contour.name, { profileId: contour.id, text: newTrimmed });
        setBusy(false);
        if (!res || !res.ok) {
            setErr((res && res.error) || "Could not add rule");
            return;
        }
        setNewText("");
        onDone(res.data);
    };

    const toggle = async (rule) => {
        if (busy) return;
        setBusy(true);
        setErr("");
        const res = await run("contourrule.save", contour.name, {
            id: rule.id,
            fields: { enabled: !rule.enabled },
        });
        setBusy(false);
        if (!res || !res.ok) {
            setErr((res && res.error) || "Could not update rule");
            return;
        }
        onDone(res.data);
    };

    const startEdit = (rule) => {
        setErr("");
        setEditingId(rule.id);
        setEditText(rule.text || "");
    };

    const cancelEdit = () => {
        setEditingId(0);
        setEditText("");
    };

    const saveEdit = async (rule) => {
        if (busy || editInvalid) return;
        setBusy(true);
        setErr("");
        const res = await run("contourrule.save", contour.name, {
            id: rule.id,
            fields: { text: editTrimmed },
        });
        setBusy(false);
        if (!res || !res.ok) {
            setErr((res && res.error) || "Could not save rule");
            return;
        }
        setEditingId(0);
        setEditText("");
        onDone(res.data);
    };

    const move = async (idx, delta) => {
        const nextIdx = idx + delta;
        if (busy || nextIdx < 0 || nextIdx >= rules.length) return;
        const ids = rules.map((r) => r.id);
        [ids[idx], ids[nextIdx]] = [ids[nextIdx], ids[idx]];
        setBusy(true);
        setErr("");
        const res = await run("contourrule.reorder", contour.name, { profileId: contour.id, ids });
        setBusy(false);
        if (!res || !res.ok) {
            setErr((res && res.error) || "Could not reorder rules");
            return;
        }
        onDone(res.data);
    };

    const remove = async (rule) => {
        if (busy) return;
        setBusy(true);
        setErr("");
        const res = await run("contourrule.remove", contour.name, { id: rule.id });
        setBusy(false);
        if (!res || !res.ok) {
            if (res && res.error) setErr(res.error);
            return;
        }
        if (editingId === rule.id) {
            setEditingId(0);
            setEditText("");
        }
        onDone(res.data);
    };

    return html`
        <div class="crwrap">
            ${rules.length === 0
                ? html`<p class="crempty pfhelp">No rules yet. Rules here are delivered at the start of every session in this contour.</p>`
                : html`
                    <table class="crtable" aria-label="Contour rules">
                        <thead>
                            <tr>
                                <th class="crcol-ord">#</th>
                                <th class="crcol-on">Active</th>
                                <th class="crcol-text">Rule</th>
                                <th class="crcol-who">Author</th>
                                <th class="crcol-act">Actions</th>
                            </tr>
                        </thead>
                        <tbody>
                            ${rules.map((rule, idx) => {
                                const editing = editingId === rule.id;
                                const stamp = isoTime(rule.updatedAt || rule.createdAt);
                                return html`
                                    <tr key=${rule.id} class=${`crrow${rule.enabled ? "" : " croff"}`} data-rule-id=${rule.id}>
                                        <td class="crord">
                                            <span class="cridx">${idx + 1}</span>
                                            <span class="crmove">
                                                <button class="btn crbtn" type="button" aria-label=${`Move rule ${idx + 1} up`}
                                                        disabled=${busy || idx === 0} onClick=${() => move(idx, -1)}>Up</button>
                                                <button class="btn crbtn" type="button" aria-label=${`Move rule ${idx + 1} down`}
                                                        disabled=${busy || idx === rules.length - 1} onClick=${() => move(idx, 1)}>Down</button>
                                            </span>
                                        </td>
                                        <td class="cron">
                                            <button class="pzsw" type="button" role="switch"
                                                    aria-label=${`Toggle rule ${idx + 1}`}
                                                    aria-checked=${rule.enabled ? "true" : "false"}
                                                    data-own="1"
                                                    disabled=${busy}
                                                    onClick=${() => toggle(rule)}></button>
                                        </td>
                                        <td class="crtext">
                                            ${editing
                                                ? html`
                                                    <div class="credit">
                                                        <textarea class="search pztext crarea" rows="3" maxlength=${MAX_RULE}
                                                                  spellcheck=${false} aria-label="Edit rule text"
                                                                  value=${editText}
                                                                  onInput=${(e) => setEditText(e.target.value)} />
                                                        <div class="crcountrow">
                                                            <span class=${editRunes > MAX_RULE ? "pfhelp warn" : "pfhelp"}>${editRunes}/${MAX_RULE}</span>
                                                            <span class="crbtns">
                                                                <button class="btn crbtn" type="button" disabled=${busy} onClick=${cancelEdit}>Cancel</button>
                                                                <button class="btn primary crbtn" type="button" disabled=${busy || editInvalid}
                                                                        onClick=${() => saveEdit(rule)}>Save</button>
                                                            </span>
                                                        </div>
                                                    </div>
                                                `
                                                : html`<span class="crbody">${rule.text}</span>`}
                                        </td>
                                        <td class="crwho">
                                            <span class="crauthor">${rule.author || "panel"}</span>
                                            ${stamp && html`<span class="crago" title=${stamp}> · ${ago(stamp)}</span>`}
                                        </td>
                                        <td class="cract">
                                            <span class="crbtns">
                                                <button class="btn crbtn" type="button" disabled=${busy} onClick=${() => startEdit(rule)}>Edit</button>
                                                <button class="btn danger crbtn" type="button" disabled=${busy} onClick=${() => remove(rule)}>Delete</button>
                                            </span>
                                        </td>
                                    </tr>
                                `;
                            })}
                        </tbody>
                    </table>
                `}

            ${err && html`<p class="pfhelp warn crerr" role="alert">${err}</p>`}

            ${rules.length >= MAX_RULES
                ? html`<p class="pfhelp warn craddlimit">All ${MAX_RULES} rule slots for this contour are used. Remove or shorten one to add another.</p>`
                : html`
                    <div class="cradd">
                        <textarea class="search pztext crarea" rows="2" maxlength=${MAX_RULE} spellcheck=${false}
                                  placeholder="Add a rule for every session in this contour…"
                                  aria-label="New rule text"
                                  value=${newText}
                                  onInput=${(e) => { setNewText(e.target.value); if (err) setErr(""); }} />
                        <div class="crcountrow">
                            <span class=${newRunes > MAX_RULE || activeChars > MAX_ENABLED ? "pfhelp warn" : "pfhelp"}>
                                ${newRunes}/${MAX_RULE}${rules.length > 0 ? ` · ${activeChars}/${MAX_ENABLED} active` : ""}
                            </span>
                            <button class="btn primary craddgo" type="button"
                                    disabled=${busy || newTrimmed === "" || newRunes > MAX_RULE}
                                    onClick=${add}>Add rule</button>
                        </div>
                    </div>
                `}
        </div>
    `;
}
