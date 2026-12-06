// The accounts of a contour as the map edits them: on the page of a contour
// its accounts and the form of a new one; on the card of an account its pool,
// its place and its deletion. Account bindings live in the unified settings
// draft of each contour, group and project.
import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { useAction } from "../../actions/gate.js";
import { serves } from "../../actions/registry.js";
import { PERSONAL } from "../../contour.js";
import { ACCOUNT_AGENTS, agentLabel, nameProblem, peersOf, poolProblem, tokenSigned } from "../../accounts.js";

function signed(account) {
    if (account.auth === "token") return tokenSigned(account);
    if (account.signedIn === true) return account.who || "signed in";
    if (account.signedIn === false) return "signed out";
    return "sign-in not read yet";
}

function glyphOf(agent) {
    if (agent === "claude") return html`<span class="pzglyph claude">${Icon.claude()}</span>`;
    if (agent === "codex") return html`<span class="pzglyph codex">${Icon.openai()}</span>`;
    if (agent === "agy") return html`<span class="pzglyph agy">${Icon.gemini()}</span>`;
    return null;
}

// ContourAccounts lists the accounts of a contour and adds one. The personal
// contour has none: its agents keep their sign-in in their own homes.
export function ContourAccounts({ contour, onDone }) {
    const [adding, setAdding] = useState(false);
    if (contour.name === PERSONAL) {
        return html`
            <div class="pzrow">
                <span class="pzhelp">The personal contour has no accounts: its agents keep their sign-in in their own homes.</span>
            </div>
        `;
    }
    const accounts = ACCOUNT_AGENTS.flatMap((agent) => peersOf(contour, { agent: agent.id })
        .map((a) => ({ ...a, agentLabel: agent.label })));
    return html`
        ${accounts.length === 0 && !adding && html`
            <div class="pzrow">
                <span class="pzhelp">No accounts yet: an account is a sign-in of an agent with a home of its own.</span>
            </div>
        `}
        ${accounts.map((a) => html`
            <div class="pzitem acmine" key=${a.id} data-agent=${a.agent}>
                ${glyphOf(a.agent)}
                <span class="pzitemname">${a.name}</span>
                <span class="pzitemsub">${signed(a)}${a.pool ? ` · ${a.pool}` : ""}</span>
            </div>
        `)}
        ${adding
            ? html`<${AddAccount} contour=${contour} onDone=${(data) => { setAdding(false); onDone(data); }}
                onCancel=${() => setAdding(false)} />`
            : html`
                <div class="pzaddrow">
                    <button class="pzaddbtn acadd" type="button" onClick=${() => setAdding(true)}>
                        ${Icon.plus()}Account
                    </button>
                </div>
            `}
    `;
}

// AddAccount is the form of a new account: its agent, one the host serves,
// its name checked before it goes, and its optional pool.
function AddAccount({ contour, onDone, onCancel }) {
    const run = useAction();
    const agents = ACCOUNT_AGENTS.filter((a) => serves(a.id));
    const [agent, setAgent] = useState(agents.length > 0 ? agents[0].id : "");
    const [name, setName] = useState("");
    const [pool, setPool] = useState("");
    const [tried, setTried] = useState(false);
    const [refused, setRefused] = useState("");
    const [busy, setBusy] = useState(false);
    if (agents.length === 0) {
        return html`
            <div class="acform pzexpand">
                <p class="pfhelp">this host serves no agent that keeps accounts</p>
                <div class="btnrow"><button class="btn" type="button" onClick=${onCancel}>Cancel</button></div>
            </div>
        `;
    }
    const label = agents.find((a) => a.id === agent).label;
    const why = nameProblem(name) || poolProblem(pool);

    const add = async () => {
        setTried(true);
        setRefused("");
        if (why) return;
        setBusy(true);
        const result = await run("account.add", name, {
            profileId: contour.id, contour: contour.name, agent, agentLabel: label,
            fields: { agent, name, pool: pool.trim() },
        });
        setBusy(false);
        if (result && result.ok) onDone(result.data);
        else if (result && result.status === 409) setRefused(result.error);
    };

    return html`
        <div class="acform pzexpand">
            <div class="pffield">
                <span class="pflabel">Agent</span>
                <div class="pzseg compact" role="group" aria-label="agent">
                    ${agents.map((a) => html`
                        <button key=${a.id} class=${`pzsegbtn${a.id === agent ? " on own" : ""}`} type="button"
                                aria-pressed=${a.id === agent ? "true" : "false"}
                                onClick=${() => setAgent(a.id)}>${a.label}</button>
                    `)}
                </div>
            </div>
            <label class="pffield">
                <span class="pflabel">Name</span>
                <input class="search acnamein" spellcheck=${false} value=${name} onInput=${(e) => setName(e.target.value)} />
                <span class=${tried && nameProblem(name) ? "pfhelp warn" : "pfhelp"}>${(tried && nameProblem(name))
                    || "the name of its home on the host: letters, digits, spaces, dashes, underscores and dots; it is not changed after"}</span>
            </label>
            <label class="pffield">
                <span class="pflabel">Pool</span>
                <input class="search acpoolin" spellcheck=${false} placeholder="none" value=${pool} onInput=${(e) => setPool(e.target.value)} />
                <span class=${poolProblem(pool) ? "pfhelp warn" : "pfhelp"}>${poolProblem(pool) || "the office the account belongs to, if any"}</span>
            </label>
            ${refused && html`<p class="pfhelp warn acrefused">${refused}</p>`}
            <div class="btnrow">
                <button class="btn" type="button" onClick=${onCancel}>Cancel</button>
                <button class="btn primary acaddgo" type="button" disabled=${busy} onClick=${add}>Add</button>
            </div>
        </div>
    `;
}

// AccountEdit is the map's part of the card of an account: its pool, its place
// among the accounts of its agent in the contour, and its deletion, which
// names the bindings that go with it.
export function AccountEdit({ row, bound, onDone, onDeleted }) {
    const { account, contour } = row;
    const run = useAction();
    const [pool, setPool] = useState(account.pool || "");
    useEffect(() => setPool(account.pool || ""), [account.id, account.pool]);
    const peers = peersOf(contour, account);
    const at = peers.findIndex((a) => a.id === account.id);
    const poolBad = poolProblem(pool);
    const poolMoved = pool.trim() !== (account.pool || "");

    const savePool = async () => {
        const result = await run("account.save", account.name, { id: account.id, fields: { pool: pool.trim() } });
        if (result && result.ok) onDone(result.data);
    };
    const move = async (by) => {
        const order = peers.slice();
        const [it] = order.splice(at, 1);
        order.splice(at + by, 0, it);
        let saved = null;
        for (const [i, a] of order.entries()) {
            if (a.sort === i) continue;
            saved = await run("account.save", a.name, { id: a.id, fields: { sort: i } });
            if (!saved || !saved.ok) return;
        }
        if (saved) onDone(saved.data);
    };
    const remove = async () => {
        const result = await run("account.remove", account.name, {
            id: account.id, bound: bound.map((b) => `${b.level} ${b.name}`),
        });
        if (result && result.ok) onDeleted({ name: account.name, ...(result.data || {}) });
    };

    return html`
        <label class="pffield">
            <span class="pflabel">Pool</span>
            <span class="acpoolrow">
                <input class="search" spellcheck=${false} placeholder="none" value=${pool} onInput=${(e) => setPool(e.target.value)} />
                <button class="btn" type="button" disabled=${!poolMoved || Boolean(poolBad)} onClick=${savePool}>Save</button>
            </span>
            <span class=${poolBad ? "pfhelp warn" : "pfhelp"}>${poolBad || "the office the account belongs to: a label for telling accounts apart"}</span>
        </label>

        ${peers.length > 1 && html`
            <div class="pforder acorder">
                <span class="pfhelp">${at + 1} of ${peers.length} ${agentLabel(account.agent)} accounts of ${contour.name}</span>
                <button class="btn" type="button" disabled=${at === 0} onClick=${() => move(-1)}>Up</button>
                <button class="btn" type="button" disabled=${at === peers.length - 1} onClick=${() => move(1)}>Down</button>
            </div>
        `}

        <div class="pzdanger">
            <div class="pzdangertext">
                <span class="pzdangertitle">Delete the account</span>
                <span class="pzdangersub">the account leaves the map with its bindings; its home stays on the host, sign-in and all</span>
            </div>
            <button class="pzdangerbtn acdelete" type="button" onClick=${remove}>Delete account</button>
        </div>
    `;
}
