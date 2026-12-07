// The subscriptions of the machine in the right-hand panel: the list of the
// phone's page, the card of an account opening in its row's place.
import { useEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { ownRows } from "../../accounts.js";
import { AccountCard, AccountList, GoneNote } from "../../screens/accounts/parts.js";
import { useAccountMap } from "../../screens/profiles/state.js";

// at, a new object each time, opens the card of the account it names: a chip
// of the status line asks for one, with the panel open or not, and the card
// is brought into sight once the list is there.
export function AccountsPanel({ snapshot, onTerm, at = null }) {
    const map = useAccountMap(snapshot);
    const [chosen, setChosen] = useState(at ? at.id : 0);
    const [gone, setGone] = useState(null);
    const sessions = (snapshot && snapshot.sessions) || [];
    const box = useRef(null);
    useEffect(() => {
        if (!at) return;
        setGone(null);
        setChosen(at.id);
    }, [at]);
    const listed = Boolean(map.rows);
    useEffect(() => {
        const card = at && box.current && box.current.querySelector(".accard");
        if (card) card.scrollIntoView({ block: "nearest" });
    }, [at, listed, chosen]);

    if (!map.rows) {
        return html`<div class="dkscroll"><p class="dkempty">${map.error || "asking the host…"}</p></div>`;
    }
    return html`
        <div class="dkscroll acpanel" ref=${box}>
            ${map.error && html`<p class="dkempty">${map.error}</p>`}
            <${GoneNote} gone=${gone} onClose=${() => setGone(null)} />
            <${AccountList}
                rows=${map.rows}
                own=${ownRows(snapshot)}
                sessions=${sessions}
                chosen=${chosen}
                onChoose=${(id) => { setGone(null); setChosen(id); }}
                card=${(row) => html`<${AccountCard}
                    row=${row}
                    sessions=${sessions}
                    onTerm=${onTerm}
                    onDone=${map.apply}
                    onDeleted=${(g) => { setChosen(0); setGone(g); map.apply(g); }}
                    onClose=${() => setChosen(0)}
                />`}
            />
        </div>
    `;
}
