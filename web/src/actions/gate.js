// The single gate every state-changing action goes through.
import { createContext } from "preact";
import { useCallback, useContext, useMemo, useRef, useState } from "preact/hooks";

import { ACTIONS, known } from "./registry.js";
import { answerAction, noteAction } from "../catchup.js";
import { explainRemote, nodeIdOf, operationID, prefixKey, prepareRemoteAction, stripKey } from "../nodes.js";
import { html } from "../html.js";
import { Choice } from "../ui/choice.js";
import { Sheet } from "../ui/sheet.js";
import { useToast } from "../ui/toasts.js";

const ENDPOINT = "/api/actions";

const GateContext = createContext(null);

// A request asked to outlive the page (keepalive) is let through by the
// browser only while the bodies of such requests in flight stay within
// KEEPALIVE_MAX bytes; one past that goes as an ordinary request rather than
// be refused.
const KEEPALIVE_MAX = 64 * 1024;
let keptBytes = 0;

// send carries an action to the host with its wait around it: the wait starts
// as the action leaves, so the screen shows the consequence under way rather
// than the old state, and a refusal takes it back.
async function send(id, target, params, keepalive = false) {
    const watch = ACTIONS[id].watch;
    noteAction(watch, target, params);
    const result = await post(id, target, params, keepalive);
    const nid = nodeIdOf(target) || nodeIdOf(params && params.project);
    const rawNamed = result.ok && result.data ? result.data.session : "";
    const named = nid && rawNamed ? prefixKey(nid, rawNamed) : rawNamed;
    answerAction(watch, target, result.ok, named);
    return result;
}

async function fetchRemote(url, request, nodeName) {
    for (let attempt = 0; attempt < 2; attempt += 1) {
        try {
            const response = await fetch(url, request);
            if (response.status === 401) {
                return { ok: false, error: "the session has ended", status: 401 };
            }
            const text = await response.text();
            if (!response.ok) {
                return {
                    ok: false,
                    error: explainRemote(response.status, text, nodeName) || explain(text.trim(), response.status),
                    status: response.status,
                };
            }
            const body = text.trim();
            try {
                return { ok: true, data: body ? JSON.parse(body) : null };
            } catch {
                return { ok: true, data: null };
            }
        } catch (err) {
            if (attempt === 1) {
                return { ok: false, error: `No connection to ${nodeName}`, status: 503 };
            }
        }
    }
    return { ok: false, error: `No connection to ${nodeName}`, status: 503 };
}

async function post(id, target, params, keepalive) {
    const spec = ACTIONS[id].send;
    const remote = prepareRemoteAction(id, target, params, undefined, Boolean(spec));
    if (remote && remote.error) {
        return { ok: false, error: remote.error, status: 403 };
    }
    const url = remote ? remote.url : (spec ? spec.path(target, params) : ENDPOINT);

    const request = remote
        ? {
            method: "POST",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json", "X-Operation": operationID() },
            body: JSON.stringify({ kind: id, target: remote.target, params: remote.params }),
        }
        : spec
        ? {
            method: spec.verb,
            credentials: "same-origin",
            ...(spec.body
                ? { headers: { "Content-Type": "application/json" }, body: JSON.stringify(spec.body(target, params)) }
                : {}),
        }
        : {
            method: "POST",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ kind: id, target, params }),
        };
    const size = keepalive && request.body ? new Blob([request.body]).size : 0;
    const kept = Boolean(keepalive) && keptBytes + size <= KEEPALIVE_MAX;
    if (kept) {
        request.keepalive = true;
        keptBytes += size;
    }

    if (remote) {
        try {
            return await fetchRemote(url, request, remote.node.name || `machine ${remote.nodeId}`);
        } finally {
            if (kept) keptBytes -= size;
        }
    }

    let response;
    try {
        response = await fetch(url, request);
    } catch (err) {
        return { ok: false, error: "the network is unavailable" };
    } finally {
        if (kept) keptBytes -= size;
    }

    if (response.status === 401) return { ok: false, error: "the session has ended", status: 401 };
    if (!response.ok) {
        const text = (await response.text()).trim();
        return { ok: false, error: explain(text, response.status), status: response.status };
    }

    const body = await response.text();
    try {
        return { ok: true, data: body ? JSON.parse(body) : null };
    } catch (err) {
        return { ok: true, data: null };
    }
}

// What the service's router says of an address it has no handler for: its
// words name no reason, unlike those of a handler that refuses.
const NO_ROUTE = /^(404 page not found|Method Not Allowed)$/;

function explain(text, status) {
    try {
        const parsed = JSON.parse(text);
        if (parsed && parsed.error) return parsed.error;
    } catch (err) {
    }
    if (!text || /^\s*</.test(text) || NO_ROUTE.test(text)) return byStatus(status);
    return text.length > 300 ? `${text.slice(0, 300)}…` : text;
}

function byStatus(status) {
    if (status === 413) return "too large: the proxy in front of the host rejected the whole request";
    if (status === 404 || status === 405) return `the panel on the host does not know this action (${status})`;
    if (status >= 500) return `the host did not answer (${status})`;
    return `the server answered ${status}`;
}

// harsherOf names the action a sheet offers in place of its own, or nothing:
// an action names it outright or by its target, since not every target can be
// treated harder.
function harsherOf(action, target, params) {
    const next = typeof action.escalate === "function" ? action.escalate(target, params) : action.escalate;
    return next || null;
}

// choicesOf are the picks a sheet asks beside its question, read once as it
// opens: none, one row or several. A row with when is asked only while the
// pick of the row it names stands on its value — the account of an agent
// while that agent is the one picked.
function choicesOf(id, target, params) {
    const made = ACTIONS[id].choice ? ACTIONS[id].choice(target, params) : null;
    return made ? [].concat(made).filter(Boolean) : [];
}

// shownOf are the rows of the choices the picks bring up, with their places.
function shownOf(choices, picked) {
    return choices.map((choice, at) => ({ choice, at })).filter(({ choice }) => {
        if (!choice.when) return true;
        const on = choices.findIndex((c) => c.param === choice.when.param);
        return on >= 0 && picked[on] === choice.when.value;
    });
}

// GateHost mounts once above the whole application and holds the confirmation.
export function GateHost({ children }) {
    const [pending, setPending] = useState(null);
    const fired = useRef(null);
    const toast = useToast();

    const run = useCallback(async (id, target, params = {}, options = {}) => {
        if (!known(id)) return Promise.reject(new Error(`unknown action: ${id}`));

        if (ACTIONS[id].instant && !options.confirm) {
            if (options.onSend) options.onSend();
            const result = await send(id, target, params, options.keepalive);
            const onField = ACTIONS[id].fieldConflict && result.status === 409;
            if (!result.ok && !onField) toast("Not done", result.error, true);
            if (result.ok && ACTIONS[id].told) toast(ACTIONS[id].done(stripKey(target), params), result.data?.detail || undefined);
            return result;
        }

        // A choice is read once, as the sheet opens: what the person sees on
        // it is what goes, even if a snapshot changes the map under the sheet.
        const choices = choicesOf(id, target, params);
        return new Promise((resolve) => {
            setPending({ id, target, params, options, step: 1, resolve, choices, picked: choices.map((c) => c.value),
                         onSend: options.onSend });
        });
    }, [toast]);

    const cancel = useCallback(() => {
        if (!pending) return;
        setPending(null);
        pending.resolve({ ok: false, cancelled: true });
    }, [pending]);

    const escalate = useCallback(() => {
        if (!pending) return;
        const next = harsherOf(ACTIONS[pending.id], pending.target, pending.params);
        if (!next) return;
        setPending({ ...pending, id: next, step: 1, choices: [], picked: [] });
    }, [pending]);

    const pick = useCallback((at, value) => {
        setPending((prev) => (prev ? { ...prev, picked: prev.picked.map((v, i) => (i === at ? value : v)) } : prev));
    }, []);

    const confirm = useCallback(async () => {
        if (!pending || fired.current === pending) return;
        const action = ACTIONS[pending.id];

        if (action.second && pending.step === 1) {
            setPending({ ...pending, step: 2 });
            return;
        }

        fired.current = pending;
        const { id, target, resolve } = pending;
        // The pick goes by name every time, the one left as offered too: the
        // host starts what the sheet showed rather than work it out again. A
        // row the picks did not bring up sends nothing.
        const params = shownOf(pending.choices, pending.picked).reduce((sum, { choice, at }) => ({
            ...sum,
            ...(choice.apply ? choice.apply(pending.picked[at]) : { [choice.param]: pending.picked[at] }),
        }), pending.params);
        setPending(null);

        if (pending.onSend) pending.onSend();
        const result = await send(id, target, params);
        let journal = null;
        if (action.journaled !== false) {
            const logged = !result.data || result.data.logged !== false;
            journal = logged ? "written to the journal" : "not written to the journal: the database is unavailable";
        }
        const detail = result.data && result.data.detail;
        const hideToast = !result.ok && action.fieldConflict && result.status === 409;
        const note = result.ok
            ? {
                text: action.done(stripKey(target), params),
                sub: detail && journal ? `${detail} · ${journal}` : (detail || journal || undefined),
            }
            : hideToast ? null : { text: "Not done", sub: result.error, bad: true };
        if (note) toast(note.text, note.sub, note.bad);
        resolve(result);
    }, [pending, toast]);

    const api = useMemo(() => ({ run }), [run]);
    const action = pending ? ACTIONS[pending.id] : null;
    const screen = pending && pending.step === 2 ? action.second : action;
    const danger = action && (typeof action.danger === "function"
        ? action.danger(pending.params)
        : action.danger);
    const harsher = pending && pending.step === 1 ? harsherOf(action, pending.target, pending.params) : null;
    const rows = pending ? shownOf(pending.choices, pending.picked) : [];

    return html`
        <${GateContext.Provider} value=${api}>
            ${children}
            <${Sheet} open=${Boolean(pending)} onClose=${cancel} label="action confirmation" tall=${rows.some(({ choice }) => choice.layout === "list")}>
                ${pending && html`
                    <div class="shead">
                        <span class="dot ${danger ? "crit" : "warn"}"></span>
                        <div>
                            <div class="stitle">${screen.title(stripKey(pending.target), pending.params)}</div>
                            <div class="ssub">${action.journaled === false ? "the action is not journalled" : "the action goes into the journal"}</div>
                        </div>
                    </div>
                    ${screen.preview ? html`<pre class="gtpreview">${screen.preview(pending.params)}</pre>` : html`<div class="warnline">
                        ${typeof screen.effect === "function" ? screen.effect(pending.params, pending.target, pending.options) : screen.effect}
                    </div>`}
                    ${rows.map(({ choice, at }) => html`
                        <${Choice} key=${at} choice=${choice} value=${pending.picked[at]} onPick=${(value) => pick(at, value)} />
                    `)}
                    <div class="btnrow">
                        <button class="btn" type="button" onClick=${cancel}>Cancel</button>
                        <button
                            class="btn ${danger ? "danger" : "primary"}"
                            type="button"
                            onClick=${confirm}
                        >${typeof screen.ok === "function" ? screen.ok(pending.params, pending.target) : screen.ok}</button>
                    </div>
                    ${harsher && html`
                        <button class="item danger" type="button" onClick=${escalate}>
                            ${action.escalateLabel}
                        </button>
                    `}
                `}
            <//>
        <//>
    `;
}

// useAction returns the only way to run an action: run(id, target, params).
// Options may ask for confirmation of an instant action; onSend waits for
// that decision so a cancelled command never appears in the local feed.
// keepalive lets an instant action outlive the page that sent it, within the
// browser's bound on such requests.
export function useAction() {
    const api = useContext(GateContext);
    if (!api) throw new Error("useAction outside GateHost: there is nobody to confirm the action");
    return api.run;
}
