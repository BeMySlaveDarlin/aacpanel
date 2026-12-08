import { useCallback, useRef } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { Popover } from "../../ui/popover.js";
import { placeOf } from "../sessions/kin.js";
import { SessionTools } from "./sessiontools.js";

// SessionButton is the wide screen's control for the session: its face says
// where the session lives, whether a window shows it and whether Remote Control
// is on; clicking it opens the phone's SessionTools list in a drop-down panel
// anchored to the button.
export function SessionButton(props) {
    const { live, win, open, onOpen } = props;
    const button = useRef(null);
    const close = useCallback((reason) => {
        onOpen(false);
        if (reason === "escape") button.current?.focus({ preventScroll: true });
    }, [onOpen]);
    return html`
        <span class="dksessctl">
            <button type="button" ref=${button} class=${`dkplace${open ? " on" : ""}`} aria-expanded=${open}
                    aria-label="the session: where it lives, Remote Control and what can be done to it"
                    onClick=${() => onOpen(!open)}>
                <span class="dkplaceicon">${Icon.pin()}</span><span>${placeOf(live)}</span>
                ${live.transport !== "stream" && win.kind === "open" && html`<span class="dkplacewin">window</span>`}
                ${(live.remote || live.remoteControl) && html`<span class="dkrc">RC</span>`}
                <span class="dkplacechev">${Icon.chevron()}</span>
            </button>
            <${Popover} open=${open} onClose=${close} label="the session">
                <${SessionTools} ...${props} panel onDone=${close} />
            <//>
        </span>
    `;
}
