// The subscriptions of the machine, by agent: the personal contour's own and
// the accounts of the working contours, a row for each with where its windows
// are headed at their pace, and the card of an account — its windows and
// resets, its sign-in, where the map binds it, and the map's own edit of it.
// The phone opens the card in a sheet, the desktop in the list.
import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { alarmTime, pct, plural } from "../../format.js";
import { useAction } from "../../actions/gate.js";
import {
    ACCOUNT_AGENTS, accountTone, agentLabel, boundAt, forecastWords, ghostOf, hostSignIn, resetWords, sessionsOf, toneOf,
    tokenSigned, tokenTerm, windowsOf,
} from "../../accounts.js";
import { shownName } from "../../agent.js";
import { AccountEdit } from "../profiles/accounts.js";
import { WhoAte } from "./eaten.js";
import { TokenPart } from "../profiles/token.js";

const MARKS = { claude: Icon.claude, codex: Icon.openai, agy: Icon.gemini };

const SUMMARY = [
    ["out", "runs out before reset", "run out before reset"],
    ["tight", "tight", "tight"],
    ["fine", "lasts until reset", "last until reset"],
];

// Summary counts the subscriptions by their worst window, each by its row of
// limits; one with no forecast yet is in none of the counts.
function Summary({ limits }) {
    const tones = limits.map(accountTone);
    const items = SUMMARY.map(([tone, one, many]) => {
        const n = tones.filter((t) => t === tone).length;
        return { tone, n, text: plural(n, one, many) };
    }).filter((it) => it.n > 0);
    if (items.length === 0) return null;
    return html`
        <div class="acsum">
            ${items.map((it) => html`
                <span class="acsumi" key=${it.tone}><i class="acdot" data-tone=${it.tone}></i><b>${it.n}</b> ${it.text}</span>
            `)}
        </div>
    `;
}

// AccountList draws the subscriptions grouped by agent: in each group the
// personal contour's own (own, see ownRows) and then the accounts. card, when
// given, draws the chosen account in its row's place.
export function AccountList({ rows, own = [], sessions, chosen = 0, onChoose, card }) {
    if (rows.length === 0 && own.length === 0) {
        return html`<p class="empty">No accounts yet: one is added in the settings of a working contour.</p>`;
    }
    return html`
        <${Summary} limits=${[...own.map((o) => o.limits), ...rows.map((r) => r.account.limits)]} />
        ${ACCOUNT_AGENTS.map((agent) => {
            const mine = own.filter((o) => o.agent === agent.id);
            const accounts = rows.filter((r) => r.account.agent === agent.id);
            const count = mine.length + accounts.length;
            if (count === 0) return null;
            return html`
                <div class="acgroup" key=${agent.id}>
                    <span class="acgroupname">${agent.label}</span><span class="count">${count}</span>
                </div>
                <div class="aclist" key=${`${agent.id}-list`}>
                    ${mine.map((row) => html`<${OwnRow} key=${row.agent} row=${row} />`)}
                    ${accounts.map((row) => (card && chosen === row.account.id
                        ? html`<div key=${row.account.id}>${card(row)}</div>`
                        : html`<${AccountRow} key=${row.account.id} row=${row} sessions=${sessions}
                            onOpen=${() => onChoose(row.account.id)} />`))}
                </div>
            `;
        })}
    `;
}

// Head heads a row or a card. A row opens its card and has a chevron; the
// card, with its title, and a row with nothing to open (still) have none.
function Head({ account, live, tone, title, onClose, still = false }) {
    const Mark = MARKS[account.agent];
    return html`
        <span class="achead">
            <span class="acvendor agentword" data-agent=${account.agent} aria-hidden="true">${Mark && Mark()}</span>
            <span class="acname">${title || account.name}</span>
            ${tone && html`<i class="acdot" data-tone=${tone}></i>`}
            ${account.pool && html`<span class="acpool">${account.pool}</span>`}
            <span class="aclive">${live.length > 0 ? `${live.length} ${plural(live.length, "session", "sessions")}` : "no sessions"}</span>
            ${onClose
                ? html`<button class="acclose" type="button" aria-label="close the card" onClick=${onClose}>${Icon.close()}</button>`
                : title || still ? null : html`<span class="chev">${Icon.chevron()}</span>`}
        </span>
    `;
}

function signedWords(account) {
    if (account.auth === "token") return tokenSigned(account);
    const host = hostSignIn(account.agent);
    if (account.signedIn === true) return account.who ? `signed in as ${account.who}` : host ? "signed in on the host" : "signed in";
    if (account.signedIn === false) return host ? "signed out on the host" : "signed out";
    return host ? "not read on the host yet" : "not read from its home yet";
}

// SignIn is the way to sign an account in: a terminal of the panel in its
// home. agy signs in on the host and not in a home, so its card has none, and
// an account on its token signs in by the token alone.
function SignIn({ account, onTerm, signIn }) {
    if (account.auth === "token") return null;
    if (hostSignIn(account.agent)) {
        return html`<p class="pfhelp acnosignin">agy signs in once on the host, not in the home of an account: every Gemini account runs on that sign-in</p>`;
    }
    return onTerm
        ? html`<button class="btn primary acsignin" type="button" onClick=${signIn}>${account.signedIn ? "Sign in again" : "Sign in"}</button>`
        : html`<p class="pfhelp">a sign-in runs in a terminal of the panel, and this host has none</p>`;
}

// rowSign is what the row of an account says of its sign-in beside its
// contour: nothing while it stands, and what stops its sessions or soon will.
function rowSign(account) {
    if (account.auth === "token") {
        if (!account.token) return { text: "no token", tone: "crit" };
        const term = tokenTerm(account.token);
        if (term.tone) return { text: `token ${term.text}`, tone: term.tone };
        return account.signedIn === false ? { text: "token refused", tone: "crit" } : null;
    }
    return account.signedIn === false ? { text: "signed out", tone: "" } : null;
}

// AccountRow counts the sessions on the account's home in its head; the card
// names them.
function AccountRow({ row, sessions, onOpen }) {
    const { account, contour } = row;
    const live = sessionsOf(account, sessions);
    const tone = accountTone(account.limits);
    const sign = rowSign(account);
    return html`
        <button class="acrow" type="button" data-tone=${tone || undefined} onClick=${onOpen}>
            <${Head} account=${account} live=${live} tone=${tone} />
            <span class="acbinds">
                <b>${contour.name}</b>${sign && html`<span class="acout" data-tone=${sign.tone || undefined}> · ${sign.text}</span>`}
            </span>
            <${Windows} limits=${account.limits} />
        </button>
    `;
}

// OwnRow is a subscription of the personal contour, named by the contour. It
// is no account of the map, so it opens no card: nothing of it is edited,
// bound or signed in from here, and its windows and their resets are all
// there is to say of it.
function OwnRow({ row }) {
    const tone = accountTone(row.limits);
    return html`
        <div class="acrow" data-tone=${tone || undefined}>
            <${Head} account=${{ agent: row.agent, name: row.name }} live=${row.live} tone=${tone} still />
            <span class="acbinds">${hostSignIn(row.agent) ? "host sign-in" : "own sign-in"}</span>
            <${Windows} limits=${row.limits} />
        </div>
    `;
}

function Windows({ limits, big = false }) {
    const wins = windowsOf(limits);
    if (wins.length === 0) return html`<span class="acnone">no limits read from its home yet</span>`;
    return html`
        <span class=${`acwins${big ? " big" : ""}`}>
            ${wins.map((w) => {
                const words = forecastWords(w.data);
                const reset = resetWords(w.data);
                return html`
                    <span class="acspan">${w.span}</span>
                    <span class="acbar" data-tone=${toneOf(w.data) || undefined} role="img" aria-label=${`${w.name}: ${pct(w.data.pct)} used`}
                          style=${`--now:${Math.min(100, w.data.pct)};--fore:${ghostOf(w.data)}`}></span>
                    <span class="acpct">${pct(w.data.pct)}</span>
                    ${(words || reset) && html`
                        <span class="acnote">${words && html`<b data-tone=${words.tone}>${words.text}</b>`}${words && reset ? " · " : ""}${reset}</span>
                    `}
                `;
            })}
        </span>
    `;
}

function rate(pace) {
    return `${pace < 1 ? Math.round(pace * 10) / 10 : Math.round(pace)}%`;
}

// Pace says what the forecast stands on: the pace of each window and when
// each starts over.
function Pace({ limits }) {
    const wins = windowsOf(limits);
    const paces = wins.filter((w) => w.data.forecast && typeof w.data.forecast.pace === "number")
        .map((w) => `${w.span} ${rate(w.data.forecast.pace)}`);
    const resets = wins.filter((w) => w.data.resetsAt)
        .map((w) => `${w.span} at ${alarmTime(w.data.resetsAt * 1000, w.span !== "5h")}`);
    if (paces.length === 0 && resets.length === 0) return null;
    return html`
        <p class="acpace">
            ${paces.length > 0 && `Pace: ${paces.join(", ")} an hour lately; the hatched part of a bar is where its window gets by the reset at this pace. `}
            ${resets.length > 0 && `Resets: ${resets.join(", ")}.`}
        </p>
    `;
}

// AccountCard is the card of one account. onTerm opens a terminal of the
// panel by its id, and is absent where the host has none; onDone takes the
// map's answer to a change, onDeleted the answer to the deletion.
export function AccountCard({ row, sessions, onTerm, onDone, onDeleted, onClose }) {
    const { account, contour } = row;
    const run = useAction();
    const live = sessionsOf(account, sessions);
    const tone = accountTone(account.limits);
    const bound = boundAt(contour, account);

    const signIn = async () => {
        const result = await run("account.signin", account.name, { id: account.id, agent: account.agent });
        if (result && result.ok && result.data && result.data.id) onTerm({ id: result.data.id });
    };

    return html`
        <section class="accard" data-tone=${tone || undefined}>
            <${Head} account=${account} live=${live} tone=${tone} title=${`${agentLabel(account.agent)} · ${account.name}`}
                onClose=${onClose} />
            <span class="acbinds"><b>${contour.name}</b>${live.length > 0 ? ` · sessions now: ${live.map((s) => shownName(s)).join(", ")}` : ""}</span>
            <${Windows} limits=${account.limits} big />
            <${Pace} limits=${account.limits} />
            <${WhoAte} account=${account} sessions=${sessions} />

            <div class="pfprops acfacts">
                <div class="kv"><span class="k">sign-in</span><span class="v acsigned" data-in=${account.signedIn === true ? "1" : account.signedIn === false ? "0" : undefined}>${signedWords(account)}</span></div>
                <div class="kv"><span class="k">bound to</span><span class="v acbound">${bound.length > 0
                    ? bound.map((b) => `${b.level} ${b.name}`).join(", ")
                    : "nothing binds it yet"}</span></div>
            </div>
            <${SignIn} account=${account} onTerm=${onTerm} signIn=${signIn} />
            ${account.agent === "claude" && html`<${TokenPart} account=${account} onDone=${onDone} />`}

            <${AccountEdit} row=${row} bound=${bound} onDone=${onDone} onDeleted=${onDeleted} />
        </section>
    `;
}

// GoneNote says where the home of a deleted account stays on the host.
export function GoneNote({ gone, onClose }) {
    if (!gone) return null;
    return html`
        <div class="acgone" role="status">
            <span>${gone.home && gone.home.dir
                ? html`Account ${gone.name} left the map. Its home stays on the host: <code class="acdir">${gone.home.dir}</code>`
                : `Account ${gone.name} left the map. Where its home stays is not known: ${gone.homeError || "the host did not say"}`}</span>
            <button class="acclose" type="button" aria-label="close the note" onClick=${onClose}>${Icon.close()}</button>
        </div>
    `;
}
