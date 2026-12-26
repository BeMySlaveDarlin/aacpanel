// An update tapped while the old worker streams answers that never end: an
// answer of the api from the nearest panel and a file of code. The test
// bundles this page with the panel's own modules and serves both versions of
// the worker; the page leaves what it saw in window.result, on the load that
// saw it — the takeover reloads the page, and the note in sessionStorage is
// what carries the tap over to the load after it.
import { render } from "preact";

import * as api from "../../src/api.js";
import { html } from "../../src/html.js";
import { ToastHost } from "../../src/ui/toasts.js";
import { UpdateStuck } from "../../src/main.js";
import * as pwa from "../../src/pwa.js";
import { Shots } from "../../src/screens/chat/shots.js";
import { useContourChips } from "../../src/data/plugins.js";
import { PluginStrip } from "../../src/ui/pluginchips.js";
import { PluginSandboxPage } from "../../src/screens/plugins/sandbox.js";

const params = new URLSearchParams(location.search);
const NEAR = params.get("near");
// "takeover": both versions are the panel's own worker. "silent": the old one
// is a worker from before the questions about what it has out. "answers": the
// old one answers what it has out but cannot be made to let go. "asking": the
// panel's own worker under a page that lives the way the phone does and keeps
// asking. "pictures": the panel's own worker under a feed that keeps loading
// pictures. "pressed": the panel's own worker on a phone that opened the panel
// from a notification, its press still waiting for the window. "opened",
// "left", "another": the panel's own worker held by an event nobody can cut,
// under a page that knows its version — opened after a deploy, left open
// through one and tapped, left open while another window lets the worker in.
const old = params.get("old");
const noteKey = "fixture";
const reloadKey = "aacpanel:self-reload";

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function until(check, ms) {
    const end = Date.now() + ms;
    for (;;) {
        const value = await check();
        if (value) return value;
        if (Date.now() > end) return null;
        await sleep(25);
    }
}

async function firstLoad() {
    let announced = false;
    const registration = await pwa.register(() => { announced = true; });
    if (!(await until(() => navigator.serviceWorker.controller, 10000))) return { error: "no worker took the page" };
    pwa.tellEndpoints([NEAR]);
    navigator.serviceWorker.controller.postMessage({ type: "BASE", base: NEAR });
    // The worker has heard both once it answers a question asked after them.
    if (old === "takeover") await pwa.runningVersion();

    fetch(NEAR + "/api/stall?session=a").then((r) => r.text()).catch(() => {});
    const script = document.createElement("script");
    script.src = "/dist/stall.js?v=1";
    document.head.append(script);
    const stalled = await until(async () => (await (await fetch("/held")).json()).count >= 2, 10000);
    if (!stalled) return { error: "the answers never reached the servers" };

    await fetch("/bump");
    await registration.update();
    if (!(await until(() => announced, 10000))) return { error: "the new version was never offered" };

    let stuck = false;
    render(html`<${ToastHost}><${UpdateStuck} onStuck=${() => { stuck = true; }} /><//>`, document.getElementById("root"));

    // The tap. Where the old worker holds, the page has been round once
    // already: it came back from a reload over the grace and carries the note.
    if (old !== "takeover") sessionStorage.setItem(reloadKey, JSON.stringify({ why: "grace", at: Date.now() }));
    const tapAt = Date.now();
    sessionStorage.setItem(noteKey, JSON.stringify({ tapAt }));
    api.install();
    pwa.apply();
    if (old === "takeover") return null;

    const toast = await until(() => document.querySelector(".toast.on"), 25000);
    const seen = {
        reloaded: false,
        stuck,
        afterTap: Date.now() - tapAt,
        toast: toast ? toast.querySelector(".tmain").textContent : "",
        sub: toast && toast.querySelector(".tsub") ? toast.querySelector(".tsub").textContent : "",
    };
    // The page held its requests of the api while it waited; an update that
    // did not install gives them back, and the page asks again.
    seen.asks = await Promise.race([
        fetch("/api/after").then(() => true, () => true),
        sleep(5000).then(() => false),
    ]);
    return seen;
}

// asking is a page the way the phone keeps it: its api on the panel of the
// local network, past the worker's origin, with a bearer; the snapshot and the
// feed as streams; a screen that asks again as soon as an answer comes, each
// answer taking seconds, and one that polls. The update is tapped while all
// of it goes on.
async function asking() {
    let announced = false;
    const registration = await pwa.register(() => { announced = true; });
    if (!(await until(() => navigator.serviceWorker.controller, 10000))) return { error: "no worker took the page" };
    api.install();
    api.use({ base: NEAR, via: "lan", token: "probe" });
    pwa.tellEndpoints([NEAR]);
    await pwa.runningVersion();

    for (const path of ["/api/stream", "/api/chat/stream?session=a"]) new EventSource(path);
    (async () => {
        for (;;) await fetch("/api/slow").then((r) => r.text(), () => {});
    })();
    (async () => {
        for (;;) {
            await fetch("/api/poll").then((r) => r.text(), () => {});
            await sleep(700);
        }
    })();
    const busy = await until(async () => {
        const seen = await (await fetch("/seen")).json();
        return seen.streams >= 2 && seen.slow >= 1 && seen.polls >= 1;
    }, 10000);
    if (!busy) return { error: "the page never got to asking" };

    await fetch("/bump");
    await registration.update();
    if (!(await until(() => announced, 10000))) return { error: "the new version was never offered" };
    sessionStorage.setItem(noteKey, JSON.stringify({ tapAt: Date.now() }));
    pwa.apply();
    return null;
}

// pictures is the feed of a session that works with pictures, on a page kept
// the way the phone keeps it: a new picture comes into the feed every few
// hundred milliseconds and takes seconds to arrive, so one is always on its
// way. The tiles are the feed's own, and the update is tapped while they load.
async function pictures() {
    let announced = false;
    const registration = await pwa.register(() => { announced = true; });
    if (!(await until(() => navigator.serviceWorker.controller, 10000))) return { error: "no worker took the page" };
    api.install();
    api.use({ base: NEAR, via: "lan", token: "probe" });
    pwa.tellEndpoints([NEAR]);
    await pwa.runningVersion();

    // The newest row stands first, where the screen is: a tile loads its
    // picture only once it comes near the screen.
    let pos = 0;
    const rows = [];
    setInterval(() => {
        rows.unshift(++pos);
        rows.length = Math.min(rows.length, 8);
        render(html`
            <div class="feed">
                ${rows.map((at) => html`<${Shots} key=${at} shots=${[{ index: 0 }]} session="a" pos=${at} />`)}
            </div>
        `, document.getElementById("root"));
    }, 100);
    // The feed shows a picture already and has more on their way.
    const loading = await until(async () => {
        const shown = [...document.querySelectorAll(".mshot img")].some((img) => img.complete && img.naturalWidth > 0);
        return shown && (await (await fetch("/seen")).json()).drawing >= 2;
    }, 10000);
    if (!loading) return { error: "the feed never got to loading its pictures" };

    await fetch("/bump");
    await registration.update();
    if (!(await until(() => announced, 10000))) return { error: "the new version was never offered" };
    sessionStorage.setItem(noteKey, JSON.stringify({ tapAt: Date.now() }));
    pwa.apply();
    return null;
}

async function plugins() {
    let announced = false;
    const registration = await pwa.register(() => { announced = true; });
    if (!(await until(() => navigator.serviceWorker.controller, 10000))) return { error: "no worker took the page" };
    api.install();
    api.use({ base: NEAR, via: "lan", token: "probe" });
    pwa.tellEndpoints([NEAR]);
    await pwa.runningVersion();
    new EventSource("/api/chat/stream?session=a");

    let pos = 0;
    function Page({ at }) {
        const chips = useContourChips(4, "probe");
        return html`
            <${PluginStrip} chips=${chips} variant="phone" />
            <${Shots} shots=${[{ index: 0 }]} session="a" pos=${at} />
            <img src=${`/api/plugins/icons/probe?round=${at}`} alt="plugin" />
            <${PluginSandboxPage} instance="probe" inst=${{ id: "probe" }}
                page=${{ id: "summary", title: "Probe", resource: "ui://probe/summary" }}
                manifestViews=${[{ id: "summary", tool: "summary" }]} manifestActions=${[]}
                actionSchemas=${{ summary: {} }} />
        `;
    }
    setInterval(() => render(html`<${Page} at=${++pos} />`, document.getElementById("root")), 100);
    const busy = await until(async () => {
        const seen = await (await fetch("/seen")).json();
        return document.querySelector(".plg-strip") && seen.streams && seen.icons >= 2 && seen.pages &&
            seen.views && (old !== "plugins-peer" || seen.peers);
    }, 10000);
    if (!busy) return { error: "the feed, chips, icons, sandbox or second client never got to asking" };

    await fetch("/bump");
    await registration.update();
    if (!(await until(() => announced, 10000))) return { error: "the new version was never offered" };
    sessionStorage.setItem(noteKey, JSON.stringify({ tapAt: Date.now() }));
    pwa.apply();
    return null;
}

// inflight is what the worker that controls the page says it has out.
function inflight() {
    return new Promise((resolve) => {
        const channel = new MessageChannel();
        channel.port1.onmessage = (event) => resolve(event.data.live.map((r) => r.path));
        navigator.serviceWorker.controller.postMessage({ type: "INFLIGHT" }, [channel.port2]);
    });
}

// pressed is the panel a phone opened from a notification: nothing is asked of
// the worker, and the press it was opened with is still under way.
async function pressed() {
    let announced = false;
    const registration = await pwa.register(() => { announced = true; });
    if (!(await until(() => navigator.serviceWorker.controller, 10000))) return { error: "no worker took the page" };
    api.install();
    navigator.serviceWorker.controller.postMessage({ type: "PRESS" });

    await fetch("/bump");
    await registration.update();
    if (!(await until(() => announced, 10000))) return { error: "the new version was never offered" };
    const named = await inflight();
    sessionStorage.setItem(noteKey, JSON.stringify({ tapAt: Date.now(), named }));
    pwa.apply();
    return null;
}

const worker = () => navigator.serviceWorker.controller;

// deployed is a page of a panel that knows its version, up under the first
// worker with an event of ms held in it, and the second version on the server.
async function deployed(ms) {
    let offers = 0;
    const registration = await pwa.register(() => { offers++; });
    if (!(await until(worker, 10000))) return { error: "no worker took the page" };
    worker().postMessage({ type: "LEAN", ms });
    await pwa.runningVersion();
    await fetch("/bump");
    return { registration, offers: () => offers };
}

async function opened() {
    const scene = await deployed(3500);
    if (scene.error) return scene;
    sessionStorage.setItem(noteKey, JSON.stringify({ tapAt: Date.now() }));
    location.reload();
    return null;
}

async function left() {
    const scene = await deployed(60000);
    if (scene.error) return scene;
    await scene.registration.update();
    if (!(await until(scene.offers, 10000))) return { error: "the page left open was not offered the new version" };
    sessionStorage.setItem(noteKey, JSON.stringify({ tapAt: Date.now() }));
    pwa.apply();
    return null;
}

// The window of this scene has a worker from its first moment, as any window
// but the very first one does: the page comes up once more under it.
async function another() {
    if (!sessionStorage.getItem("primed")) {
        await pwa.register(() => {});
        if (!(await until(worker, 10000))) return { error: "no worker took the page" };
        sessionStorage.setItem("primed", "1");
        location.reload();
        return null;
    }
    const scene = await deployed(0);
    if (scene.error) return scene;
    await scene.registration.update();
    if (!(await until(scene.offers, 10000))) return { error: "the page left open was not offered the new version" };
    const before = scene.offers();
    const note = { tapAt: Date.now() };
    sessionStorage.setItem(noteKey, JSON.stringify(note));
    scene.registration.waiting.postMessage({ type: "SKIP_WAITING" });
    await until(() => scene.offers() > before, 5000);
    return { reloads: 0, build: pwa.BUILD, offered: scene.offers() > before, under: await pwa.runningVersion() };
}

// settled is a page that knows its version on the load after the deploy: it
// registers as the panel does and is watched until the new worker is in, or
// for as long as the held one gives it, and a moment past that.
async function settled(note) {
    note.reloads = (note.reloads || 0) + 1;
    sessionStorage.setItem(noteKey, JSON.stringify(note));
    let offered = false;
    let stuck = false;
    // The browser says when the worker changes. Asking the old one over and
    // over would be work that keeps it from leaving.
    let changed = false;
    navigator.serviceWorker.addEventListener("controllerchange", () => { changed = true; });
    pwa.watchStuck(() => { stuck = true; });
    const registration = await pwa.register(() => { offered = true; });
    if (!(await until(() => registration.waiting, 10000))) return { error: "the new worker never waited behind the held one" };
    if (old === "opened") await until(() => changed, 10000);
    await sleep(400);
    return { reloads: note.reloads, build: pwa.BUILD, offered, stuck, under: await pwa.runningVersion() };
}

async function afterReload(note) {
    note.reloads = (note.reloads || 0) + 1;
    sessionStorage.setItem(noteKey, JSON.stringify(note));
    const mark = JSON.parse(sessionStorage.getItem(reloadKey) || "null");
    return {
        reloaded: true,
        reloads: note.reloads,
        afterTap: Date.now() - note.tapAt,
        version: await pwa.runningVersion(),
        why: mark ? mark.why : "",
        named: note.named,
    };
}

const note = JSON.parse(sessionStorage.getItem(noteKey) || "null");
const scenes = { asking, pictures, pressed, opened, left, another, plugins, "plugins-peer": plugins };
(note ? (scenes[old] === opened || scenes[old] === left || scenes[old] === another ? settled : afterReload)(note) : (scenes[old] || firstLoad)()).then(
    (result) => { if (result) window.result = result; },
    (err) => { window.result = { error: String(err && err.stack || err) }; },
);
