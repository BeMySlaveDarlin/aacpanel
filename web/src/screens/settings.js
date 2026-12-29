// The panel settings screen: what it is running with and what changing that costs.
import { useEffect, useState } from "preact/hooks";

import { html } from "../html.js";
import { BackHead, useBackClose, useScrimClose } from "../ui/back.js";
import { Icon } from "../ui/icons.js";
import { Trouble } from "../ui/trouble.js";
import { useToast } from "../ui/toasts.js";
import { useWide } from "../ui/wide.js";
import { askMicrophone, dictation, setDictation, speech } from "./chat/dictate.js";
import * as pwa from "../pwa.js";
import { byGroup, clash, costOf, SOURCE, valueText, valueTone } from "./settings/model.js";
import { SecretsShelf } from "./secrets.js";
import { BriefGuide } from "./settings/briefguide.js";
import { SessionListPrefs } from "./settings/sessions.js";
import { ConnectedPanels } from "./settings/peers.js";
import { bookmarkletURL } from "../share/store.js";

const SETTINGS_URL = "/api/settings";

function useSettings() {
    const [state, setState] = useState({ kind: "loading" });

    useEffect(() => {
        let alive = true;
        fetch(SETTINGS_URL, { credentials: "same-origin" })
            .then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
            .then((body) => alive && setState({ kind: "ready", items: body.settings || [] }))
            .catch((err) => alive && setState({ kind: "failed", error: String(err.message || err) }));
        return () => {
            alive = false;
        };
    }, []);

    return state;
}

export function Settings({ onClose, exec, installable = false, onInstall = null }) {
    const wide = useWide();
    const scrim = useScrimClose(onClose);

    useBackClose(wide, onClose);

    useEffect(() => {
        if (!wide) return undefined;
        const onKey = (event) => {
            if (event.key === "Escape") onClose();
        };
        document.addEventListener("keydown", onKey);
        return () => document.removeEventListener("keydown", onKey);
    }, [wide, onClose]);

    const state = useSettings();

    if (wide) {
        return html`
            <div class="dkscrim" ...${scrim}>
                <div
                    class="dkmodal dkmodalwide"
                    role="dialog"
                    aria-modal="true"
                    aria-label="settings"
                >
                    <div class="dkmodalhead">
                        <span class="dkmodaltitle">Settings</span>
                        <span class="dkmodalsub">what this panel is running with</span>
                        <button class="dkclose" type="button" aria-label="close" onClick=${onClose}>
                            ${Icon.close()}
                        </button>
                    </div>
                    <div class="dkmodalbody"><${List} state=${state} exec=${exec} installable=${installable} onInstall=${onInstall} /></div>
                </div>
            </div>
        `;
    }

    return html`
        <${BackHead} onBack=${onClose} label="back">
            <h2>Settings</h2>
        <//>
        <${List} state=${state} exec=${exec} installable=${installable} onInstall=${onInstall} />
    `;
}

function List({ state, exec, installable, onInstall }) {
    return html`
        <${Device} installable=${installable} onInstall=${onInstall} />

        <${SessionListPrefs} />

        <${ConnectedPanels} />

        <${BriefGuide} />

        <${SecretsShelf} exec=${exec} />

        <div class="grouphead">The host</div>
        <p class="hint sethead">
            These only show. They are changed on the host — every line says what its change costs.
        </p>

        ${state.kind === "loading" && html`<p class="hint">Loading…</p>`}

        ${state.kind === "failed" && html`
            <${Trouble} what="settings" error=${state.error}
                hint="the panel itself keeps running: this list is only a view of what it was started with." />
        `}

        ${state.kind === "ready" && state.items.length === 0 && html`
            <p class="empty">No settings are known.</p>
        `}

        ${state.kind === "ready" && byGroup(state.items).map(({ group, items }) => html`
            <div class="grouphead" key=${group.title}>${group.title}</div>
            <p class="hint">${group.hint}</p>
            ${items.map((item) => html`<${Row} key=${item.key} item=${item} />`)}
        `)}
    `;
}

// Device holds what belongs to this browser rather than to the host. The
// microphone is the device's, so a phone that dictates and a desk that does not
// is an ordinary arrangement, and the switch is kept here and nowhere else.
function Device({ installable, onInstall }) {
    const toast = useToast();
    const heard = Boolean(speech());
    const [on, setOn] = useState(() => dictation());
    const [asking, setAsking] = useState(false);

    const flip = async () => {
        if (on) {
            setOn(setDictation(false));
            return;
        }
        setAsking(true);
        const got = await askMicrophone();
        setAsking(false);
        if (!got.ok) {
            toast("Dictation stays off", got.why, true);
            return;
        }
        setOn(setDictation(true));
    };

    return html`
        <div class="grouphead">This device</div>
        <p class="hint sethead">Kept in this browser. Nothing here reaches the host or the other devices.</p>

        <section class="card setrow">
            <div class="setline">
                <span class="setkey">dictation</span>
                <span class=${`setcost ${on ? "now" : "locked"}`}>${on ? "on" : "off"}</span>
            </div>
            <p class="setval">Hold the send button in a conversation and talk; let go and the words land in the field, to read over before they go.</p>
            <p class="hint warn">
                The recognition is the browser's own: it sends the recording to Google and needs the
                network. Nothing else of what you say or do in the panel leaves the machine; the panel
                itself asks GitHub once a day for its latest release, unless that is turned off.
            </p>
            ${heard
                ? html`
                    <button class="btn" type="button" disabled=${asking} onClick=${flip}>
                        ${asking ? "asking for the microphone…" : on ? "Turn dictation off" : "Turn dictation on"}
                    </button>
                `
                : html`<p class="hint">This browser has no speech recognition, so there is nothing to turn on.</p>`}
        </section>

        <${ShareCard} installable=${installable} onInstall=${onInstall} />

        <${Installed} />
    `;
}

function ShareCard({ installable, onInstall }) {
    const wide = useWide();
    const toast = useToast();
    const standalone = typeof window !== "undefined"
        && ((window.matchMedia && window.matchMedia("(display-mode: standalone)").matches) || Boolean(navigator.standalone));
    const canInstall = !standalone && Boolean(installable && onInstall);
    const origin = typeof location !== "undefined" ? location.origin : "";
    const bookmark = bookmarkletURL(origin);

    return html`
        <section class="card setrow">
            <div class="setline">
                <span class="setkey">share to a session</span>
            </div>
            ${wide
                ? html`
                    <p class="setval">Drag this button to the bookmarks bar. On any page it sends the address and the selected text here.</p>
                    <a class="btn sharebm" href=${bookmark}
                       onClick=${(event) => {
                           event.preventDefault();
                           toast("Drag to the bookmarks bar", "Drop this button onto your browser's bookmarks bar.");
                       }}>
                        ${Icon.send()}
                        <span>Share to aacpanel</span>
                    </a>
                    <p class="setval">Installed as an app, the panel also stands in Open with, and in the Share menu of Windows.</p>
                `
                : html`
                    <p class="setval">Installed as an app, the panel stands in the Share menu of this phone.</p>
                `}
            ${canInstall && html`
                <button class="btn sharebtn" type="button" onClick=${onInstall}>Install the app</button>
            `}
        </section>
    `;
}

// Installed says which version of the panel this device is actually running
// and which one the server hands out, and gives the way out when the two will
// not come together. A worker that refuses to step aside is otherwise
// unreachable from a phone: there are no developer tools there, and closing
// the application does not always end it.
function Installed() {
    const toast = useToast();
    const [seen, setSeen] = useState(null);
    const [busy, setBusy] = useState(false);

    useEffect(() => {
        let alive = true;
        Promise.all([pwa.runningVersion(), pwa.servedVersion()])
            .then(([running, served]) => alive && setSeen({ running, served }));
        return () => {
            alive = false;
        };
    }, []);

    // Three answers, not two: a page no worker controls is neither up to date
    // nor behind — there is nothing installed on this device to be either.
    const behind = Boolean(seen && seen.running && seen.served && seen.running !== seen.served);
    const state = !seen ? "reading…" : !seen.running ? "not installed" : behind ? "behind the server" : "up to date";

    const again = async () => {
        setBusy(true);
        try {
            await pwa.reinstall();
        } catch (err) {
            setBusy(false);
            toast("The panel was not reinstalled", String((err && err.message) || err), true);
        }
    };

    return html`
        <section class="card setrow">
            <div class="setline">
                <span class="setkey">installed panel</span>
                <span class=${`setcost ${behind || (seen && !seen.running) ? "locked" : "now"}`}>${state}</span>
            </div>
            <p class="setval">
                ${!seen
                    ? "Asking the worker of this device and the server."
                    : html`
                        running <b>${seen.running || "no worker"}</b>,
                        served <b>${seen.served || "unknown"}</b>
                    `}
            </p>
            ${behind && html`
                <p class="hint warn">
                    This device is running an older build than the server hands out. It usually
                    catches up by itself; when it does not, the worker below is what holds it.
                </p>
            `}
            <p class="hint">
                Reinstalling takes the worker off this device, drops what the panel cached here and
                loads the page from the server. Nothing on the host is touched, and the session stays
                open — what goes is a build that got stuck on this phone.
            </p>
            <button class="btn" type="button" disabled=${busy} onClick=${again}>
                ${busy ? "reinstalling…" : "Reinstall the panel"}
            </button>
        </section>
    `;
}

function Row({ item }) {
    const cost = costOf(item.cost);
    const file = clash(item);

    return html`
        <section class="card setrow">
            <div class="setline">
                <span class="setkey">${item.key}</span>
                <span class=${`setcost ${cost.tone}`}>${cost.text}</span>
            </div>

            <div class=${`setval ${valueTone(item)}`}>${valueText(item)}</div>

            <div class="setmeta">
                <span>${SOURCE[item.source] || item.source}</span>
                ${item.note && html`<span class="setnote">${item.note}</span>`}
            </div>

            ${file && html`
                <div class="setclash">
                    <div class="setclashrow">
                        <span class="setclashk">the machine description says</span>
                        <span class="setclashv">${file}</span>
                    </div>
                    <p class="hint">
                        The environment was read when the unit started and wins over the file.
                        This value applies only after the restart named above.
                    </p>
                </div>
            `}
        </section>
    `;
}
