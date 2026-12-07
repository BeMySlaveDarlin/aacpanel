// The subscriptions of the machine on the phone — the personal contour's own
// and the accounts of the working contours: a page like Usage, the card of an
// account in a sheet over it; at opens the page on one account's card.
import { useState } from "preact/hooks";

import { html } from "../html.js";
import { plural } from "../format.js";
import { ownRows } from "../accounts.js";
import { BackHead } from "../ui/back.js";
import { Sheet } from "../ui/sheet.js";
import { AccountCard, AccountList, GoneNote } from "./accounts/parts.js";
import { useAccountMap } from "./profiles/state.js";

export function Accounts({ snapshot, at = 0, onBack, onTerm }) {
    const map = useAccountMap(snapshot);
    const [chosen, setChosen] = useState(at);
    const [gone, setGone] = useState(null);
    const rows = map.rows || [];
    const own = map.rows ? ownRows(snapshot) : [];
    const count = rows.length + own.length;
    const row = rows.find((r) => r.account.id === chosen) || null;
    const sessions = (snapshot && snapshot.sessions) || [];

    return html`
        <${BackHead} onBack=${onBack} label="back">
            <h2>Accounts</h2>
            <span class="where">${map.rows ? `${count} ${plural(count, "subscription", "subscriptions")} on this machine` : ""}</span>
        <//>
        ${map.error && html`<p class="hint crit">${map.error}</p>`}
        ${!map.rows && !map.error && html`<p class="empty">Loading…</p>`}
        <${GoneNote} gone=${gone} onClose=${() => setGone(null)} />
        ${map.rows && html`
            <div class="acpage">
                <${AccountList} rows=${rows} own=${own} sessions=${sessions} onChoose=${(id) => { setGone(null); setChosen(id); }} />
            </div>
        `}
        <${Sheet} open=${Boolean(row)} onClose=${() => setChosen(0)} label="account">
            ${row && html`<${AccountCard}
                row=${row}
                sessions=${sessions}
                onTerm=${onTerm}
                onDone=${map.apply}
                onDeleted=${(g) => { setChosen(0); setGone(g); map.apply(g); }}
            />`}
        <//>
    `;
}
