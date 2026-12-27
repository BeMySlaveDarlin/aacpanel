// Renaming a session on the stream, in its header or a sheet: a field with
// the name the session has, saved when the person says so. The
// name is the key the panel and the host find the session by, so it keeps to
// what those take, and a name another live session answers to is refused
// before it is sent. The open conversation follows the session to the name.

import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { useAction } from "../../actions/gate.js";
import { knows, whyNot } from "../../exec.js";
import { nodeIdOf, remoteSessions, stripKey } from "../../nodes.js";

const NAME = /^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$/;

// nameTrouble says what keeps a typed name from being saved, or nothing.
export function nameTrouble(value, current, taken) {
    const name = String(value || "").trim();
    if (!name) return "Enter a name.";
    if (name === current) return "";
    if (!NAME.test(name)) return "A name keeps to latin letters, digits, - _ and . and does not start with - or .";
    if ((taken || []).includes(name)) return "A live session is called so already.";
    return "";
}

// takenNames are the names the live sessions of the snapshot answer to, the
// ones a new name is refused for.
export function takenNames(snapshot, name = "") {
    const nid = nodeIdOf(name);
    const all = (snapshot && snapshot.sessions) || (nid ? remoteSessions() : []);
    return all.filter((s) => nodeIdOf(s.session) === nid).map((s) => stripKey(s.session));
}

// useRename renames the session called name. current is what the field
// starts from and check what it is held to: the session's name by default,
// a codex thread's title with its own check.
export function useRename({ name, current = stripKey(name), check, exec, taken, onDone }) {
    const run = useAction();
    const cleanName = stripKey(name);
    const [value, setValue] = useState(current);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const can = knows(exec, "session.rename");
    const next = value.trim();
    const trouble = check ? check(value) : nameTrouble(value, cleanName, (taken || []).filter((n) => n !== cleanName));
    const ready = can && !busy && !trouble && next !== current;

    const save = async () => {
        if (!ready) return;
        setBusy(true);
        setError("");
        const result = await run("session.rename", name, { name: next });
        setBusy(false);
        if (result && result.ok) onDone(next);
        else if (result && result.error) setError(result.error);
    };

    const change = (value) => {
        setValue(value);
        setError("");
    };
    return { value, change, busy, can, trouble, error, ready, save };
}

export function RenameSheet({ name, exec, taken, onDone }) {
    const { value, change, busy, can, trouble, error, ready, save } = useRename({ name, exec, taken, onDone });
    return html`
        <div class="cmdsheet">
            <div class="shead cmdtitle"><span class="cmdhead">Rename the session</span></div>
            <p class="cmdnote">Enter a new name for this session. Its conversation stays as it is; the panel and the host
                find the session by the new name.</p>
            <input class="rnname" type="text" aria-label="the new name of the session" value=${value}
                   autocomplete="off" autocapitalize="off" spellcheck=${false}
                   disabled=${busy} onInput=${(e) => change(e.currentTarget.value)}
                   onKeyDown=${(e) => { if (e.key === "Enter") { e.preventDefault(); save(); } }} />
            ${trouble && html`<p class="cmdnote stpwarn">${trouble}</p>`}
            ${error && html`<p class="cmdnote stpwarn">${error}</p>`}
            ${!can && html`<p class="cmdnote">${whyNot(exec, "session.rename")}</p>`}
            <div class="btnrow">
                <button class="btn" type="button" onClick=${onDone}>Cancel</button>
                <button class="btn primary" type="button" disabled=${!ready} onClick=${save}>
                    ${busy ? "Saving…" : "Save"}
                </button>
            </div>
        </div>
    `;
}
