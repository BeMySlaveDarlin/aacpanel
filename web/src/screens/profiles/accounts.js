// The accounts of a contour as the map edits them: on the page of a contour
// its accounts and the form of a new one; on the pages of a contour, a group
// and a project the account each agent's sessions start on — its own, or the
// one it inherits from above it; on the card of an account its pool, its
// place and its deletion.
import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { useAction } from "../../actions/gate.js";
import { serves } from "../../actions/registry.js";
import { PERSONAL } from "../../contour.js";
import { ACCOUNT_AGENTS, agentLabel, inherited, nameProblem, peersOf, poolProblem, tokenSigned } from "../../accounts.js";

function signed(account) {
    if (account.auth === "token") return tokenSigned(account);
    if (account.signedIn === true) return account.who || "signed in";
    if (account.signedIn === false) return "signed out";
    return "sign-in not read yet";
}

// ContourAccounts lists the accounts of a contour and adds one. The personal
// contour has none: its agents keep their sign-in in their own homes.
export function ContourAccounts({ contour, onDone }) {
    const [adding, setAdding] = useState(false);
    if (contour.name === PERSONAL) {
        return html`<p class="pfhelp">the personal contour has no accounts: its agents keep their sign-in in their own homes</p>`;
    }
    const accounts = ACCOUNT_AGENTS.flatMap((agent) => peersOf(contour, { agent: agent.id })
        .map((a) => ({ ...a, agentLabel: agent.label })));
    return html`
        ${accounts.length === 0 && html`<p class="pfhelp">no accounts yet: an account is a sign-in of an agent with a home of its own</p>`}
        ${accounts.length > 0 && html`
            <div class="pfprops acmine">
                ${accounts.map((a) => html`
                    <div class="kv" key=${a.id}>
                        <span class="k">${a.agentLabel} · ${a.name}</span>
                        <span class="v">${signed(a)}${a.pool ? ` · ${a.pool}` : ""}</span>
                    </div>
                `)}
            </div>
        `}
        ${adding
            ? html`<${AddAccount} contour=${contour} onDone=${(data) => { setAdding(false); onDone(data); }}
                onCancel=${() => setAdding(false)} />`
            : html`<div class="pzgroupfoot"><button class="pzadd acadd" type="button" onClick=${() => setAdding(true)}>+ Account</button></div>`}
    `;
}

// AddAccount is the form of a new account: its agent, one the host serves —
// the host makes no account of an agent its install left out — its name, the
// name of its home by the host's rule, checked before it goes, and its pool.
// What the host refuses comes back in its own words.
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
            <div class="acform">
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
        <div class="acform">
            <div class="pffield">
                <span class="pflabel">Agent</span>
                <div class="pzopts" role="group" aria-label="agent">
                    ${agents.map((a) => html`
                        <button key=${a.id} class="pzopt" type="button" aria-pressed=${a.id === agent ? "true" : "false"}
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

// Bindings picks, for every agent the contour has accounts of, the account the
// sessions of the entry start on: inherit, or one of the contour's accounts.
// A project inherits from its group, a group and a project from the contour;
// a contour that binds none starts them on its own directory.
export function Bindings({ level, owner, contour, group, onDone }) {
    const run = useAction();
    const agents = ACCOUNT_AGENTS.filter((a) => (contour.accounts || []).some((x) => x.agent === a.id));
    if (agents.length === 0) {
        return html`<p class="pfhelp">the contour has no accounts: its sessions start on its own directory</p>`;
    }
    return agents.map((agent) => {
        const accounts = peersOf(contour, { agent: agent.id });
        const own = (owner.bindings && owner.bindings[agent.id]) || 0;
        const above = inherited(level, agent.id, contour, group);
        const nameOf = (id) => (accounts.find((a) => a.id === id) || { name: `account ${id}` }).name;
        const pick = async (account) => {
            if (account === own) return;
            const result = await run(account ? "account.bind" : "account.unbind", owner.name, {
                level, id: owner.id, agent: agent.id, agentLabel: agent.label, account, name: account ? nameOf(account) : "",
            });
            if (result && result.ok) onDone(result.data);
        };
        const said = own
            ? (above ? `bound here, over ${nameOf(above.id)} of the ${above.from} ${above.name}` : "bound here")
            : above
                ? `inherits ${nameOf(above.id)} from the ${above.from} ${above.name}`
                : "inherits nothing: the sessions start on the contour's own directory";
        return html`
            <div class="pffield acbind" key=${agent.id} data-agent=${agent.id}>
                <span class="pflabel">${agent.label}</span>
                <div class="pzopts" role="group" aria-label=${`${agent.label} account`}>
                    <button class="pzopt" type="button" aria-pressed=${own ? "false" : "true"} onClick=${() => pick(0)}>inherit</button>
                    ${accounts.map((a) => html`
                        <button key=${a.id} class="pzopt" type="button" aria-pressed=${own === a.id ? "true" : "false"}
                                onClick=${() => pick(a.id)}>${a.name}</button>
                    `)}
                </div>
                <span class="pfhelp acinherit">${said}</span>
            </div>
        `;
    });
}

// AccountEdit is the map's part of the card of an account: its pool, its place
// among the accounts of its agent in the contour, and its deletion, which
// names the bindings that go with it. onDeleted takes the map's answer, which
// names the home the host keeps.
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
    // The moved list is numbered anew, and each account whose number changed
    // is saved with it.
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
            <span class="pzdangertitle">Delete the account</span>
            <span class="pfhelp">the account leaves the map with its bindings; its home stays on the host, sign-in and all</span>
            <button class="btn danger acdelete" type="button" onClick=${remove}>Delete account</button>
        </div>
    `;
}
