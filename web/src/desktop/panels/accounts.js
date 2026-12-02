// The accounts of the working contours in the right-hand panel: the list of
// the phone's page, the card of an account opening in its row's place.
import { useState } from "preact/hooks";

import { html } from "../../html.js";
import { AccountCard, AccountList, GoneNote } from "../../screens/accounts/parts.js";
import { useAccountMap } from "../../screens/profiles/state.js";

export function AccountsPanel({ snapshot, onTerm }) {
    const map = useAccountMap(snapshot);
    const [chosen, setChosen] = useState(0);
    const [gone, setGone] = useState(null);
    const sessions = (snapshot && snapshot.sessions) || [];

    if (!map.rows) {
        return html`<div class="dkscroll"><p class="dkempty">${map.error || "asking the host…"}</p></div>`;
    }
    return html`
        <div class="dkscroll acpanel">
            ${map.error && html`<p class="dkempty">${map.error}</p>`}
            <${GoneNote} gone=${gone} onClose=${() => setGone(null)} />
            <${AccountList}
                rows=${map.rows}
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
