// The right-hand panel: what belongs to the open section but not to the centre.
import { html } from "../html.js";
import { Icon } from "../ui/icons.js";
import { AccountsPanel } from "./panels/accounts.js";
import { Archive } from "./panels/archive.js";
import { Journal } from "./panels/journal.js";
import { Logs } from "./panels/logs.js";
import { Procs } from "./panels/procs.js";

export function RightPanel({ tab, title, profiles, names, archPicks, setArchPicks, container, exec, onOpen, onClose, onTerm, snapshot, accountAt }) {
    return html`
        <aside class="dkright">
            <div class="dkpanelhead">
                <span class="dkpaneltitle">${title}</span>
                <button class="dkclose" type="button" onClick=${onClose}><${Icon.close} /></button>
            </div>
            ${tab === "archive" && html`<${Archive}
                profiles=${profiles}
                names=${names}
                picks=${archPicks}
                setPicks=${setArchPicks}
                onOpen=${onOpen}
                exec=${exec}
                snapshot=${snapshot}
            />`}
            ${tab === "journal" && html`<${Journal} />`}
            ${tab === "logs" && html`<${Logs} container=${container} />`}
            ${tab === "procs" && html`<${Procs} />`}
            ${tab === "accounts" && html`<${AccountsPanel} snapshot=${snapshot} onTerm=${onTerm} at=${accountAt} />`}
        </aside>
    `;
}

export const JOURNAL = { id: "journal", label: "Action journal", name: "Journal", icon: Icon.list };

// The accounts of the working contours stand beside the sessions they run and
// on home, where the usage is; a host whose root holds no accounts has no such
// panel (accounts).
const ACCOUNTS = { id: "accounts", label: "Accounts", icon: Icon.key, accounts: true };

// A layer opens over the whole shell: the map's settings need three columns.
export const PANELS = {
    sessions: [
        { id: "archive", label: "Session archive", icon: Icon.clock },
        { id: "projects", label: "Projects", icon: Icon.cube, layer: true },
        ACCOUNTS,
    ],
    containers: [
        { id: "logs", label: "Container logs", icon: Icon.terminal },
    ],
    machine: [
        { id: "procs", label: "Processes", icon: Icon.tools },
    ],
    devices: [],
    home: [ACCOUNTS],
};
