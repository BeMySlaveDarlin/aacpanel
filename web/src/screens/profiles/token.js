// The token a claude account runs on in place of the sign-in of its home, the
// one claude setup-token prints: put once on the card, kept by the host alone
// — the screens see its print and its term, never itself — replaced, taken
// off, or given up for the sign-in of the home again.
import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { useAction } from "../../actions/gate.js";
import { NO_BRIDGE, tokenTerm } from "../../accounts.js";

const pad = (n) => String(n).padStart(2, "0");

// dayOf is the day of a time in Unix seconds as a date input takes it, in the
// person's own calendar.
function dayOf(sec) {
    const d = new Date(sec * 1000);
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

// endOf is the last second of a day of a date input: a token good until a day
// is good through it, and a term set to today is not already past.
function endOf(day) {
    const [y, m, d] = day.split("-").map(Number);
    return Math.floor(new Date(y, m - 1, d, 23, 59, 59).getTime() / 1000);
}

// yearOn is the day a token put now runs out unless the person says otherwise:
// the host keeps a year from the put.
function yearOn() {
    return dayOf(Date.now() / 1000 + 365 * 86400);
}

// TokenPart is the token part of the card of a claude account. onDone takes
// the map's answer to a change.
export function TokenPart({ account, onDone }) {
    const run = useAction();
    const on = account.auth === "token";
    const [token, setToken] = useState("");
    const [term, setTerm] = useState("");
    const [day, setDay] = useState("");
    const [open, setOpen] = useState(false);
    useEffect(() => {
        setToken("");
        setTerm("");
        setOpen(false);
    }, [account.id, on]);
    useEffect(() => setDay(account.token ? dayOf(account.token.until) : ""), [account.id, account.token && account.token.until]);
    const shown = tokenTerm(account.token);

    const put = async () => {
        const params = { id: account.id, token: token.trim(), first: !on, replace: Boolean(account.token) };
        if (term) params.until = endOf(term);
        const result = await run("account.puttoken", account.name, params);
        if (result && result.ok) {
            setToken("");
            setTerm("");
            setOpen(false);
            onDone(result.data);
        }
    };
    const saveDay = async () => {
        const result = await run("account.tokenuntil", account.name, { id: account.id, until: endOf(day) });
        if (result && result.ok) onDone(result.data);
    };
    const drop = async () => {
        const result = await run("account.droptoken", account.name, { id: account.id });
        if (result && result.ok) onDone(result.data);
    };
    const home = async () => {
        const result = await run("account.tohome", account.name, { id: account.id });
        if (result && result.ok) onDone(result.data);
    };

    const form = html`
        <div class="acform actokenform">
            <label class="pffield">
                <span class="pflabel">Token</span>
                <input class="search actokenin" type="password" autocomplete="off" spellcheck=${false}
                       placeholder="the line claude setup-token printed" value=${token}
                       onInput=${(e) => setToken(e.target.value)} />
                <span class="pfhelp">the host keeps it in a file only you read; the panel keeps its print and its term, never the token</span>
            </label>
            <label class="pffield">
                <span class="pflabel">Good until</span>
                <input class="search actokenterm" type="date" value=${term || yearOn()} onInput=${(e) => setTerm(e.target.value)} />
                <span class="pfhelp">a token of claude setup-token lives a year; the panel warns before it runs out</span>
            </label>
            <div class="btnrow">
                ${(!on || account.token) && html`<button class="btn" type="button" onClick=${() => setOpen(false)}>Cancel</button>`}
                <button class="btn primary actokenput" type="button" disabled=${!token.trim()} onClick=${put}>
                    ${account.token ? "Replace" : "Put"}
                </button>
            </div>
        </div>
    `;

    if (!on) {
        return html`
            <div class="actoken" data-auth="home">
                ${open ? form : html`
                    <span class="pfhelp">sessions start on the sign-in of its home; a token of claude setup-token runs them on its own, with no Remote Control or connectors of claude.ai</span>
                    <div class="btnrow"><button class="btn actokenopen" type="button" onClick=${() => setOpen(true)}>Run on a token</button></div>
                `}
            </div>
        `;
    }
    return html`
        <div class="actoken" data-auth="token">
            <div class="pfprops acfacts">
                <div class="kv"><span class="k">token</span><span class="v actokenprint">${account.token
                    ? `print ${account.token.print}` : "none on the host: its sessions do not start until one is put"}</span></div>
                ${shown && html`<div class="kv"><span class="k">good</span><span class="v actokenleft" data-tone=${shown.tone || undefined}>${shown.text}</span></div>`}
                <div class="kv"><span class="k">bridge</span><span class="v">${NO_BRIDGE}</span></div>
            </div>
            ${account.token && html`
                <label class="pffield">
                    <span class="pflabel">Good until</span>
                    <span class="acpoolrow">
                        <input class="search actokenday" type="date" value=${day} onInput=${(e) => setDay(e.target.value)} />
                        <button class="btn actokenday-save" type="button" disabled=${!day || day === dayOf(account.token.until)}
                                onClick=${saveDay}>Save</button>
                    </span>
                </label>
            `}
            ${open || !account.token ? form : html`
                <div class="btnrow"><button class="btn actokenopen" type="button" onClick=${() => setOpen(true)}>Replace the token</button></div>
            `}
            <div class="pzdanger actokenways">
                <span class="pzdangertitle">Token</span>
                ${account.token && html`
                    <div class="actokenway">
                        <span class="pfhelp">taken off, the token leaves the host and the account stays on a token: its sessions do not start until another is put</span>
                        <button class="btn danger actokendrop" type="button" onClick=${drop}>Take off</button>
                    </div>
                `}
                <div class="actokenway">
                    <span class="pfhelp">back on the sign-in of its home, the account starts its sessions on what its home holds; the token leaves the host</span>
                    <button class="btn actokenhome" type="button" onClick=${home}>Back to sign-in</button>
                </div>
            </div>
        </div>
    `;
}
