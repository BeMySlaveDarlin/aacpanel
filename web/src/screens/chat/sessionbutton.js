import { useCallback, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { Popover } from "../../ui/popover.js";
import { placeOf } from "../sessions/kin.js";
import { PausePie } from "../sessions/pausedial.js";
import { SessionTools } from "./sessiontools.js";

// SessionButton is the wide screen's control for the session: its face says
// where the session lives, whether a window shows it and whether Remote Control
// is on; clicking it opens the desktop session panel anchored to the button.
export function SessionButton(props) {
    const { live, win, exec, snapshot, open, onOpen } = props;
    const button = useRef(null);
    const [pauseSpot, setPauseSpot] = useState(null);
    const close = useCallback((reason) => {
        onOpen(false);
        if (reason === "escape") button.current?.focus({ preventScroll: true });
    }, [onOpen]);
    const openPause = useCallback((event) => {
        const box = (event && event.currentTarget && event.currentTarget.getBoundingClientRect())
            || (button.current && button.current.getBoundingClientRect());
        setPauseSpot(box ? { x: box.left + box.width / 2, y: box.bottom } : { x: 0, y: 0 });
    }, []);
    const project = live && live.project && live.project.id ? live.project : null;
    const profiles = (snapshot && snapshot.profileMap) || [];
    const profile = (live && profiles.find((p) => (live.contour != null && p.id === live.contour)
        || (live.profile && p.profile === live.profile))) || null;
    const sessions = (snapshot && snapshot.sessions) || (live ? [live] : []);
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
                <${SessionTools} ...${props} panel onPause=${props.onPause || openPause} onDone=${close} />
            <//>
            ${pauseSpot && live && !live.outside && html`
                <${PausePie} project=${project} profile=${profile} sessions=${sessions}
                             session=${live} exec=${exec} spot=${pauseSpot}
                             onClose=${() => setPauseSpot(null)} />
            `}
        </span>
    `;
}
