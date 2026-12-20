// The existing contour fixture also exercises its registry and screenshots.
import { h, render } from "preact";
import { html } from "/src/html.js";
import { Sessions } from "/src/screens/sessions.js";
import { ProfileLimits, LimitGroup, limitGroups } from "/src/screens/sessions/limits.js";
import { Nav } from "/src/ui/nav.js";
import { GateHost } from "/src/actions/gate.js";
import { ToastHost } from "/src/ui/toasts.js";
import { counted, quiet } from "/check/fixtures/quiet.js";

const json = (body) => new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
const text = (el) => el ? el.textContent.replace(/\s+/g, " ").trim() : "";
const until = async (predicate) => {
    const end = performance.now() + 4000;
    while (!predicate() && performance.now() < end) await new Promise((r) => setTimeout(r, 4));
    if (!predicate()) throw new Error("the contour fixture did not reach the expected state");
    await quiet();
};
const click = async (selector) => {
    const target = document.querySelector(selector);
    if (!target) throw new Error(`missing control: ${selector}`);
    target.click();
    await quiet();
};
const back = async (predicate) => { history.back(); await until(predicate); };
const pickTaskTab = (id) => click(`.tqscreen [role="tab"][id="tq-4-${id}"]`);
const findTask = async (value) => {
    const input = document.querySelector(".tqsearch input");
    input.value = value;
    input.dispatchEvent(new Event("input", { bubbles: true }));
    await quiet();
};
const taskBoard = () => {
    const selected = [...document.querySelectorAll('.tqscreen [role="tab"][aria-selected="true"]')];
    const panels = [...document.querySelectorAll('.tqscreen [role="tabpanel"]')];
    return {
        tabs: [...document.querySelectorAll('.tqscreen [role="tablist"] [role="tab"]')].map(text),
        selected: selected.map(text),
        headings: [...document.querySelectorAll(".tqscreen .pjsection")].map(text),
        rows: [...document.querySelectorAll(".tqscreen .tqrow")].map(text),
        folds: [...document.querySelectorAll(".tqscreen .tqpname")].map(text),
        unfiled: text(document.querySelector(".tqnotasks")),
        hint: text(document.querySelector(".tqscreen .tqhintline")),
        periods: document.querySelectorAll(".tqscreen .tqtile").length,
        panels: panels.length,
        linked: selected.length === 1 && panels.length === 1 && selected[0].getAttribute("aria-controls") === panels[0].id
            && panels[0].getAttribute("aria-labelledby") === selected[0].id,
    };
};
const sheet = (label) => document.querySelector(`.sheet.on[aria-label="${label}"]`);
const stamp = (days = 0) => { const now = new Date(); return new Date(Date.UTC(now.getFullYear(), now.getMonth(), now.getDate() - days)).toISOString(); };
const person = { name: "work-ser1063", known: true, live: true, status: "busy", conversations: ["11111111-old", "22222222-live"] };
const task = (number, title, more = {}) => ({ projectId: 7, project: "shop", contourId: 4, contour: "Acme", number, title,
    status: "open", priority: "MEDIUM", tags: [], externalRefs: [], externalUrl: "", people: [{ name: "quiet-worker", known: true, live: false, status: "", conversations: ["aaaa1111-old"] }],
    lastEventAt: stamp(10), updatedAt: stamp(10), lastActor: "aaaa1111", lastActorName: "quiet-worker", inWork: false, ...more });
const base = [
    task(1, "SER-1063: keep inventory current", { inWork: true, lastEventAt: stamp(), priority: "HIGH", externalRefs: ["SER-1063"], people: [person], lastActor: "22222222", lastActorName: "work-ser1063" }),
    task(2, "Review the quiet importer"),
    task(3, "Deferred API work", { projectId: 8, project: "api", status: "deferred" }),
    task(4, "SER-1063: Completed inventory check", { externalRefs: ["SER-1063"], status: "done", closedAt: stamp(), lastEventAt: stamp() }),
    task(5, "LMS-42: Completed API check", { externalRefs: ["LMS-42"], projectId: 8, project: "api", status: "done", closedAt: stamp(1), lastEventAt: stamp(1) }),
    task(6, "Cancelled experiment", { status: "cancelled", closedAt: stamp(3), lastEventAt: stamp(3) }),
];
let mode = "list";
const boardTasks = () => mode === "empty" ? [] : mode !== "long" ? base : [...base,
    ...Array.from({ length: 240 }, (_, i) => task(100 + i, `Queued task ${i}`)),
    ...Array.from({ length: 300 }, (_, i) => task(400 + i, `Archived task ${i}`, { status: "done", closedAt: stamp(35 + i), lastEventAt: stamp(35 + i) }))];
const eventsOf = (row, period = false) => [{ id: row.number * 10, kind: period && row.status === "done" ? "closed" : "changed",
    at: period ? stamp(1) : row.lastEventAt, precision: "date", actor: row.lastActor, actorName: row.lastActorName, origin: "cctm", payload: {} }];
const noTask = [{ external: "SER-1064", people: [{ ...person, name: "work-ser1064", conversations: ["33333333-live"] }] }];
const profiles = [{ id: 4, name: "Acme", profile: "Acme", configDir: "/srv/account", launch: {}, groups: [
    { id: 1, name: "Services", projects: [{ id: 7, name: "shop", session: "shop", path: "/srv/shop", launch: {} }, { id: 8, name: "api", session: "api", path: "/srv/api", launch: {} }] },
    { id: 2, name: "Personal", projects: [{ id: 6, name: "home", path: "/home/u", launch: {} }] },
] }, { id: 3, name: "personal", profile: "personal", configDir: "/srv/personal", launch: {}, groups: [] }];
const now = Math.floor(Date.now() / 1000);
const windowOf = (pct, hours) => ({ pct, resetsAt: now + hours * 3600 + 1800 });
const limits = { contours: [{ profile: "Acme", contour: 4, ageSec: 30, fiveHour: windowOf(99.5, 1), sevenDay: windowOf(88, 132),
    codex: { ageSec: 30, sevenDay: windowOf(44, 132) } }] };
const live = [{ session: "work-ser1063", sessionId: "22222222-live", cwd: "/srv/shop", project: { id: 7, name: "shop" }, contour: 4, status: "busy", pct: 12, transport: "stream" },
    { session: "home", sessionId: "home-id", cwd: "/home/u", project: { id: 6, name: "home" }, contour: 4, home: true, status: "idle", pct: 1, transport: "stream" }];
const snapshot = { at: now, sessions: live, profileMap: profiles, host: { home: "/home/u", agents: ["claude", "codex", "agy"] }, limits };
const exec = { available: true, kinds: ["session.open", "session.send", "task.summary"] };
const wait = { opening: () => [], of: () => null };
const requests = [];
const sent = [];
const summaryCache = new Map();
const summaryProbe = { gets: [], posts: [], patches: [], markAll: [], codexModels: [], agyModels: 0, busy: false, copied: "" };
let lastVoicedAt = null;
const makeSummaryItems = () => [
    {
        id: 501,
        position: 0,
        projectId: 7,
        project: "shop",
        status: "done",
        text: "Completed inventory reconciliation for SER-1063.",
        voicedAt: null,
        tasks: [{ projectId: 7, project: "shop", number: 4, title: "SER-1063: Completed inventory check", externalRefs: ["SER-1063"] }],
    },
    {
        id: 502,
        position: 1,
        projectId: 7,
        project: "shop",
        status: "in_progress",
        text: "Keeping live stock sync up to date for SER-1063.",
        voicedAt: null,
        tasks: [{ projectId: 7, project: "shop", number: 1, title: "SER-1063: keep inventory current", externalRefs: ["SER-1063"] }],
    },
    {
        id: 503,
        position: 2,
        projectId: 8,
        project: "api",
        status: "waiting",
        text: "API migration is paused pending schema sign-off.",
        voicedAt: null,
        tasks: [{ projectId: 8, project: "api", number: 3, title: "Deferred API work", externalRefs: [] }],
    },
];
const summaryKey = (contour, mode, from, until, days) => JSON.stringify([String(contour), mode || "today", from || "", until || "", (days || []).join(",")]);
Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async (value) => { summaryProbe.copied = value; } } });
const realFetch = window.fetch.bind(window);
window.fetch = counted(async (url, init = {}) => {
    const u = new URL(String(url), location.origin);
    requests.push(u.pathname);
    if (u.pathname === "/api/exec") return json(exec);
    if (u.pathname === "/api/codex/models") {
        summaryProbe.codexModels.push(u.searchParams.get("contour") || "");
        return json({
            state: "ok",
            models: [{ model: "gpt-5.4", name: "GPT-5.4", efforts: ["low", "medium", "high", "xhigh"], effort: "medium" }],
        });
    }
    if (u.pathname === "/api/agy/models") {
        summaryProbe.agyModels += 1;
        return json({
            state: "ok",
            models: [
                { model: "gemini-3-pro", name: "Gemini 3 Pro", efforts: ["low", "medium", "high"], effort: "medium" },
                { model: "gemini-orchestrator", name: "Orchestrator", efforts: [], effort: "" },
            ],
        });
    }
    const itemMatch = u.pathname.match(/^\/api\/tasks\/summary\/items\/(\d+)$/);
    if (itemMatch && init.method === "PATCH") {
        const id = Number(itemMatch[1]);
        const body = JSON.parse(init.body);
        summaryProbe.patches.push({ id, voiced: Boolean(body.voiced) });
        let updated = null;
        for (const sum of summaryCache.values()) {
            for (const it of sum.items) {
                if (it.id === id) {
                    it.voicedAt = body.voiced ? "2025-01-01T11:00:00Z" : null;
                    updated = { ...it };
                }
            }
        }
        if (body.voiced) lastVoicedAt = "2025-01-01T11:00:00Z";
        return json({ item: updated, lastVoicedAt });
    }
    const allMatch = u.pathname.match(/^\/api\/tasks\/summary\/(\d+)\/voiced$/);
    if (allMatch && init.method === "POST") {
        const id = Number(allMatch[1]);
        const body = init.body ? JSON.parse(init.body) : { voiced: true };
        summaryProbe.markAll.push({ id, voiced: body.voiced !== false });
        let items = [];
        for (const sum of summaryCache.values()) {
            if (sum.id === id) {
                for (const it of sum.items) {
                    it.voicedAt = body.voiced !== false ? "2025-01-01T11:05:00Z" : null;
                }
                items = sum.items.map((it) => ({ ...it }));
            }
        }
        if (body.voiced !== false) lastVoicedAt = "2025-01-01T11:05:00Z";
        return json({ items, lastVoicedAt });
    }
    if (u.pathname === "/api/tasks/summary") {
        if (init.method === "POST") {
            const body = JSON.parse(init.body);
            const key = summaryKey(body.contour, body.mode, body.from, body.until, body.days);
            summaryProbe.posts.push(body);
            await new Promise(requestAnimationFrame);
            summaryProbe.busy ||= text(document.querySelector(".tqsummary")).includes("Summarizing…");
            if (summaryProbe.posts.length === 2) return new Response("The model is unavailable.", { status: 503 });
            const created = {
                id: 91,
                contourId: Number(body.contour),
                mode: body.mode || "today",
                agent: body.agent || "claude",
                model: body.model || "sonnet",
                effort: body.effort || "",
                text: "Acme\n\nshop\nDone:\n- Completed inventory reconciliation for SER-1063.",
                createdAt: "2025-01-01T10:00:00Z",
                items: makeSummaryItems(),
            };
            summaryCache.set(key, created);
            return json({
                summary: created,
                stale: false,
                lastVoicedAt,
                stats: { totalEvents: 4, unvoicedEvents: 3, unvoicedTasks: 2, alreadyVoicedTasks: 1 },
            });
        }
        const contour = u.searchParams.get("contour");
        const qMode = u.searchParams.get("mode") || "today";
        const from = u.searchParams.get("from") || "";
        const until = u.searchParams.get("until") || "";
        const windows = u.searchParams.getAll("window");
        const days = (u.searchParams.get("days") || "").split(",").filter(Boolean);
        summaryProbe.gets.push({ contour, mode: qMode, from, until, windows, days });
        const key = summaryKey(contour, qMode, from, until, days);
        const stats = contour === "4"
            ? { totalEvents: 4, unvoicedEvents: 3, unvoicedTasks: 2, alreadyVoicedTasks: 1 }
            : { totalEvents: 0, unvoicedEvents: 0, unvoicedTasks: 0, alreadyVoicedTasks: 0 };
        return json({ summary: summaryCache.get(key) || null, stale: false, lastVoicedAt, stats });
    }
    if (u.pathname === "/api/tasks/board") return json({ tasks: u.searchParams.get("contour") === "4" ? boardTasks() : [], noTask: ["empty", "filed"].includes(mode) ? [] : noTask, notes: [] });
    const detail = u.pathname.match(/^\/api\/projects\/(\d+)\/tasks\/(\d+)$/);
    if (detail) {
        const row = boardTasks().find((t) => t.projectId === Number(detail[1]) && t.number === Number(detail[2]));
        return json({ task: { ...row, markdown: "## Description\n\nKeep **stock** current.\n\n## Verify\n\n- Read the logs." }, events: eventsOf(row), handoffs: [] });
    }
    if (u.pathname === "/api/profiles") {
        return json({
            profiles,
            accounts: [],
            disk: { dirs: [] },
            models: {
                state: "ok",
                models: [
                    { id: "claude-sonnet-4-6", name: "Sonnet 4.6", window: 200000 },
                    { id: "claude-opus-4-6", name: "Opus 4.6", window: 1000000 },
                ],
            },
        });
    }
    if (u.pathname === "/api/profiles/schema") return realFetch(url, init);
    if (u.pathname === "/api/profiles/journal") return json({ entries: [] });
    if (u.pathname === "/api/actions") { sent.push(JSON.parse(init.body)); return json({ ok: true, detail: "opened" }); }
    if (u.pathname === "/api/sessions/archive") return json({ rows: [], total: 0, limit: 20, offset: 0 });
    if (u.pathname.startsWith("/api/term")) return json({ available: false });
    return json({});
});
window.EventSource = class { constructor() { this.readyState = 1; } addEventListener() {} close() {} };

export async function contourScene(root, hash) {
    localStorage.removeItem("aacpanel.sessions.profile");
    localStorage.removeItem("aacpanel.tasks.summary.prefs");
    const mount = (stale = false) => render(h(ToastHost, null, h(GateHost, null, html`
        <main class="body"><${Sessions} snapshot=${snapshot} error=${null} ageSec=${stale ? null : 1} exec=${exec} wait=${wait} faults=${[]} onLayer=${() => {}} /></main>
        <${Nav} current="sessions" onSelect=${() => {}} home=${null} />
    `)), root);
    if (hash.startsWith("limits-forecast")) return forecastScene(root, hash);
    mode = ["long", "empty"].includes(hash) ? hash : "list";
    mount();
    await until(() => document.querySelectorAll(".limit-column").length === 3);
    if (hash) {
        if (hash.startsWith("limits")) {
            if (hash === "limits-stale" || hash === "limits-stale-tucked") { mount(true); await quiet(); }
            if (hash === "limits-tucked" || hash === "limits-stale-tucked") await tuckToolbar();
            if (hash === "limits-claude" || hash === "limits-codex") await vendorScene(root, hash.slice(7), false);
        } else {
            await click('.pfpage .pfaction[aria-label="Tasks"]');
            await until(() => document.querySelector(".tqscreen") && !text(document.querySelector(".tqscreen")).includes("Loading tasks"));
            if (hash === "task") await click(".tqrow");
            if (hash === "report" || hash === "summary-form") {
                await click(".phead .tqsumhead");
                await until(() => sheet("Stand-up summary"));
                if (hash === "summary-form") {
                    const daysBtn = [...sheet("Stand-up summary").querySelectorAll(".tqperiods button")].find((b) => text(b) === "Days");
                    if (daysBtn) { daysBtn.click(); await quiet(); }
                    const dayBtns = [...sheet("Stand-up summary").querySelectorAll(".tqdaybtn")];
                    if (dayBtns[2]) { dayBtns[2].click(); await quiet(); }
                }
            }
            if (hash === "summary-ready") {
                await click(".phead .tqsumhead");
                await until(() => sheet("Stand-up summary")?.querySelector(".tqsumbar .btn.primary:not([disabled])"));
                await click('.sheet.on[aria-label="Stand-up summary"] .tqsumbar .btn.primary');
                await until(() => sheet("action confirmation"));
                await click('.sheet.on[aria-label="action confirmation"] .btn.primary');
                await until(() => sheet("Stand-up summary")?.querySelector(".tqsumitem"));
                await click('.sheet.on[aria-label="Stand-up summary"] .tqsumcheck');
                await until(() => sheet("Stand-up summary")?.querySelector(".tqsumitem.voiced"));
                const srcs = sheet("Stand-up summary").querySelectorAll(".tqsumsrcbtn");
                if (srcs[1]) { srcs[1].click(); await quiet(); }
            }
            await quiet();
        }
        return { screenshot: hash };
    }
    const out = {};
    out.columns = [...document.querySelectorAll(".limit-column")].map((r) => ({ vendor: r.dataset.agent, window: text(r.querySelector(".limit-window")), percent: text(r.querySelector(".limit-percent")), label: r.getAttribute("aria-label"), tone: r.className }));
    out.actions = [...document.querySelector(".pflimitrow").querySelectorAll(".pfaction")].map((b) => b.getAttribute("aria-label"));
    out.full = readToolbar();
    out.details = await limitDetailsScene(root, mount);
    out.folding = await scrollScene(root);
    mount();
    await until(() => document.querySelectorAll(".limit-column").length === 3);
    await click('.pfpage .pfaction[aria-label="New session"]');
    await until(() => sheet("New session"));
    out.projects = [...sheet("New session").querySelectorAll(".newproject")].map(text);
    await click('.sheet.on[aria-label="New session"] .newproject');
    await until(() => sheet("action confirmation"));
    out.beforeConfirm = sent.length;
    await click('.sheet.on[aria-label="action confirmation"] .btn.primary');
    await until(() => sent.length === 1 && !sheet("action confirmation"));
    out.sent = [...sent];
    await click('.pfpage .pfaction[aria-label="Profile"]');
    await until(() => document.querySelector(".phead h2")?.textContent === "Acme" && document.querySelector(".pzroster .pzrcard"));
    out.profile = requests.includes("/api/profiles");
    await click(".pback");
    await until(() => document.querySelector(".pflimitrow"));
    await click('.pfpage .pfaction[aria-label="Tasks"]');
    await until(() => document.querySelector(".tqrow"));
    out.tabs = { initial: taskBoard() };

    // One-tap entry from the Tasks header straight into the stand-up summary sheet.
    out.oneTapButton = text(document.querySelector(".phead .tqsumhead"));
    await click(".phead .tqsumhead");
    await until(() => sheet("Stand-up summary")?.querySelector(".tqsumbar .btn.primary:not([disabled])"));
    const sumSheet = () => sheet("Stand-up summary");
    const pickRadio = async (groupLabel, labelText) => {
        const btn = [...sumSheet().querySelectorAll(`[role="radiogroup"][aria-label="${groupLabel}"] button`)]
            .find((b) => text(b) === labelText);
        if (!btn) throw new Error(`missing radio ${groupLabel}:${labelText}`);
        btn.click();
        await quiet();
    };
    const pickSelect = async (value) => {
        const sel = sumSheet().querySelector("#tqsum-model");
        sel.value = value;
        sel.dispatchEvent(new Event("change", { bubbles: true }));
        await quiet();
    };

    out.summary = {
        openedOneTap: Boolean(sumSheet()),
        contours: [...sumSheet().querySelectorAll('[role="radiogroup"][aria-label="Contour"] button')].map(text),
        periods: [...sumSheet().querySelectorAll('[role="radiogroup"][aria-label="Summary period"] button')].map(text),
        agents: [...sumSheet().querySelectorAll('[role="radiogroup"][aria-label="Agent"] button')].map(text),
        firstButton: text(sumSheet().querySelector(".tqsumbar .btn.primary")),
    };

    // Switching to an empty contour disables summarizing with a clear hint.
    await pickRadio("Contour", "personal");
    await until(() => text(sumSheet()).includes("No recorded activity in this period."));
    out.summary.emptyContourDisabled = Boolean(sumSheet().querySelector(".tqsumbar .btn.primary[disabled]"));
    await pickRadio("Contour", "Acme");
    await until(() => sumSheet().querySelector(".tqsumbar .btn.primary:not([disabled])"));

    // Period controls: Since last, Interval validation, and multi-day Days strip.
    await pickRadio("Summary period", "Since last");
    out.summary.sinceLastBefore = text(sumSheet().querySelector(".tqsumform .tqsumhint"));
    await pickRadio("Summary period", "Interval");
    const dateInputs = [...sumSheet().querySelectorAll('.tqsumrange input[type="date"]')];
    dateInputs[0].value = "2026-04-10";
    dateInputs[0].dispatchEvent(new Event("input", { bubbles: true }));
    dateInputs[1].value = "2026-04-05";
    dateInputs[1].dispatchEvent(new Event("input", { bubbles: true }));
    await quiet();
    out.summary.badRangeWarn = text(sumSheet().querySelector(".tqsumwarn"));
    dateInputs[1].value = "2026-04-12";
    dateInputs[1].dispatchEvent(new Event("input", { bubbles: true }));
    await quiet();
    await pickRadio("Summary period", "Days");
    await until(() => sumSheet().querySelectorAll(".tqdaybtn").length === 14);
    const dayBtns = [...sumSheet().querySelectorAll(".tqdaybtn")];
    dayBtns[2].click();
    await until(() => summaryProbe.gets.some((g) => g.mode === "days" && g.windows.length === 2));
    const daysGet = [...summaryProbe.gets].reverse().find((g) => g.mode === "days" && g.windows.length === 2);
    out.summary.daysQueryWindows = daysGet ? daysGet.windows.length : 0;
    out.summary.daysQueryCount = daysGet ? daysGet.days.length : 0;
    await pickRadio("Summary period", "Today");

    // Agent, model, and effort pickers (Codex lazy fetch, Gemini no-effort Orchestrator, Claude persisted choice).
    await pickRadio("Agent", "Codex");
    await until(() => sumSheet().querySelector('#tqsum-model option[value="gpt-5.4"]'));
    out.summary.codexModelsFetched = summaryProbe.codexModels.slice();
    await pickRadio("Effort", "High");
    await pickRadio("Agent", "Gemini");
    await until(() => sumSheet().querySelector('#tqsum-model option[value="gemini-orchestrator"]'));
    out.summary.agyModelsFetched = summaryProbe.agyModels;
    await pickSelect("gemini-orchestrator");
    out.summary.noEffortNote = text(sumSheet().querySelector(".tqsumform .tqsumfield:last-child .tqsumhint"));
    await pickSelect("gemini-3-pro");
    await pickRadio("Effort", "Medium");
    await pickRadio("Agent", "Claude");
    await pickSelect("opus");
    await pickRadio("Effort", "High");

    // Close and reopen via 1-tap button to confirm preferences are remembered.
    await back(() => !sumSheet());
    await click(".phead .tqsumhead");
    await until(() => sumSheet()?.querySelector(".tqsumbar .btn.primary:not([disabled])"));
    out.summary.rememberedModel = sumSheet().querySelector("#tqsum-model").value;
    out.summary.rememberedEffort = text(sumSheet().querySelector('[role="radiogroup"][aria-label="Effort"] button[aria-checked="true"]'));

    // Generate summary through confirmation gate.
    await click('.sheet.on[aria-label="Stand-up summary"] .tqsumbar .btn.primary');
    await until(() => sheet("action confirmation"));
    out.summary.confirmText = text(sheet("action confirmation"));
    out.summary.beforeConfirm = summaryProbe.posts.length;
    await click('.sheet.on[aria-label="action confirmation"] .btn.primary');
    await until(() => sumSheet()?.querySelectorAll(".tqsumitem").length === 3);
    out.summary.projects = [...sumSheet().querySelectorAll(".tqsumprojhead h3")].map(text);
    out.summary.statuses = [...sumSheet().querySelectorAll(".tqsumsthead")].map(text);
    out.summary.items = [...sumSheet().querySelectorAll(".tqsumtext")].map(text);
    out.summary.progressInitial = text(sumSheet().querySelector(".tqsumprogress"));
    out.summary.time = sumSheet().querySelector(".tqsummeta time").getAttribute("datetime");
    out.summary.again = text(sumSheet().querySelector(".tqsumbar .btn.primary"));
    const copyBtn = [...sumSheet().querySelectorAll(".tqsumbar .btn")].find((b) => text(b) === "Copy");
    copyBtn.click();
    await quiet();
    out.summary.copied = summaryProbe.copied;

    // Expand source tasks on an item and open the underlying TaskSheet.
    const srcBtns = [...sumSheet().querySelectorAll(".tqsumsrcbtn")];
    srcBtns[1].click();
    await until(() => sumSheet().querySelector(".tqsumsrclink"));
    out.summary.sourceLink = text(sumSheet().querySelector(".tqsumsrclink"));
    await click('.sheet.on[aria-label="Stand-up summary"] .tqsumsrclink');
    await until(() => sheet("Task")?.querySelector(".tqbody b"));
    out.task = { body: text(sheet("Task").querySelector(".tqbody")), people: text(sheet("Task").querySelector(".tqpeople")), events: text(sheet("Task").querySelector(".tqevents")) };
    await back(() => !sheet("Task"));
    out.taskBack = Boolean(document.querySelector(".tqscreen")) && Boolean(sumSheet());

    // Mark one item voiced, then mark all voiced, then unmark one and test failure retry.
    await click('.sheet.on[aria-label="Stand-up summary"] .tqsumcheck');
    await until(() => sumSheet().querySelectorAll(".tqsumitem.voiced").length === 1);
    out.summary.progressAfterOne = text(sumSheet().querySelector(".tqsumprogress"));
    const markAllBtn = [...sumSheet().querySelectorAll(".tqsumbar .btn")].find((b) => text(b) === "Mark all voiced");
    markAllBtn.click();
    await until(() => sumSheet().querySelectorAll(".tqsumitem.voiced").length === 3);
    out.summary.progressAfterAll = text(sumSheet().querySelector(".tqsumprogress"));
    out.summary.allVoicedButton = text([...sumSheet().querySelectorAll(".tqsumbar .btn")][1]);
    await pickRadio("Summary period", "Since last");
    out.summary.sinceLastAfter = text(sumSheet().querySelector(".tqsumform .tqsumhint"));
    await pickRadio("Summary period", "Week");
    out.summary.periodCleared = !sumSheet().querySelector(".tqsumitem");
    await pickRadio("Summary period", "Today");
    await until(() => sumSheet()?.querySelectorAll(".tqsumitem").length === 3);
    out.summary.cachedCount = sumSheet().querySelectorAll(".tqsumitem").length;

    // Unmark first item so Summarize again is enabled, then trigger 503 failure.
    await click('.sheet.on[aria-label="Stand-up summary"] .tqsumcheck');
    await until(() => sumSheet().querySelectorAll(".tqsumitem.voiced").length === 2);
    await click('.sheet.on[aria-label="Stand-up summary"] .tqsumbar .btn.primary');
    await until(() => sheet("action confirmation"));
    await click('.sheet.on[aria-label="action confirmation"] .btn.primary');
    await until(() => text(sumSheet().querySelector(".tqsummary")).includes("The model is unavailable."));
    out.summary.failure = text(sumSheet().querySelector(".tqsummary"));
    out.summary.busy = summaryProbe.busy;
    out.summary.posts = summaryProbe.posts;
    out.summary.patches = summaryProbe.patches;
    out.summary.markAll = summaryProbe.markAll;

    await back(() => !sumSheet());
    await pickTaskTab("unfiled");
    out.tabs.unfiled = taskBoard();
    out.unfiled = text(document.querySelector(".tqnotasks"));
    await pickTaskTab("quiet");
    out.tabs.quiet = taskBoard();
    out.quietBefore = document.querySelector('[aria-label="Quiet"] .tqrow') === null;
    await click('[aria-label="Quiet"] .tqpline');
    out.quietAfter = text(document.querySelector('[aria-label="Quiet"] .tqrow'));
    await findTask("SER-1063");
    out.tabs.search = taskBoard();
    await pickTaskTab("closed");
    out.tabs.searchClosed = taskBoard();
    await pickTaskTab("unfiled");
    out.tabs.emptyUnfiled = taskBoard();
    await findTask("work-ser1064");
    out.tabs.searchUnfiled = taskBoard();
    await findTask("nothing-matches");
    out.tabs.empty = taskBoard();
    await findTask("");
    await pickTaskTab("deferred");
    out.tabs.deferred = taskBoard();
    await click('[aria-label="Deferred"] .tqpline');
    out.tabs.openDeferred = taskBoard();
    await pickTaskTab("closed");
    out.tabs.closed = taskBoard();
    await click(".tqtiles .tqtile");
    out.closedToday = text(document.querySelector(".tqtiles + .tqfoldgroup"));
    await click(".tqtiles .tqtile");
    // Open task and summary sheet from Closed tab and verify back keeps Closed tab selected.
    await click(".tqfoldgroup .tqpline");
    await click(".tqfoldgroup .tqrow");
    await until(() => sheet("Task"));
    await back(() => !sheet("Task"));
    out.tabs.taskBack = taskBoard();
    await click(".tqtile.report");
    await until(() => sumSheet());
    await back(() => !sumSheet());
    out.tabs.reportBack = taskBoard();
    await back(() => !document.querySelector(".tqscreen"));
    out.screenBack = Boolean(document.querySelector(".pflimitrow"));
    mode = "long";
    await click('.pfpage .pfaction[aria-label="Tasks"]');
    await until(() => document.querySelector(".tqrow"));
    out.tabs.reopened = taskBoard();
    out.longCollapsed = document.querySelectorAll(".tqrow").length;
    await pickTaskTab("quiet");
    await click('[aria-label="Quiet"] .tqpline');
    out.longFirst = document.querySelector('[aria-label="Quiet"]').querySelectorAll(".tqrow").length;
    await click('[aria-label="Quiet"] .tqmore');
    out.longMore = document.querySelector('[aria-label="Quiet"]').querySelectorAll(".tqrow").length;
    await findTask("Queued task 239");
    out.searched = text(document.querySelector('[aria-label="Quiet"]')).includes("Queued task 239") && !text(document.querySelector('[aria-label="Quiet"]')).includes("Queued task 0");
    await findTask("");
    await back(() => !document.querySelector(".tqscreen"));
    mode = "filed";
    await click('.pfpage .pfaction[aria-label="Tasks"]');
    await until(() => document.querySelector(".tqrow"));
    out.tabs.withoutUnfiled = taskBoard();
    await back(() => !document.querySelector(".tqscreen"));
    mode = "empty";
    await click('.pfpage .pfaction[aria-label="Tasks"]');
    await until(() => document.querySelector(".tqempty"));
    out.empty = text(document.querySelector(".tqempty"));
    await back(() => !document.querySelector(".tqscreen"));
    out.emptyBack = Boolean(document.querySelector(".pflimitrow"));
    mount(true);
    await quiet();
    await moveToolbar(0);
    out.staleColumns = document.querySelectorAll(".limit-column.old").length;
    out.staleNote = text(document.querySelector(".limits-note"));
    out.staleFull = readToolbar();
    await tuckToolbar();
    out.staleFold = readToolbar();
    await foldedActions(out, mount);
    out.singleVendor = [];
    for (const vendor of ["claude", "codex"]) out.singleVendor.push(await vendorScene(root, vendor));
    out.forecasts = await forecastScene(root);
    out.chipForecast = await chipForecastScene(root);
    return out;
}


const pageOfRow = () => document.querySelector(".pfpage") || document.querySelector(".body");
const rowBox = () => pageOfRow()?.querySelector(".pflimits");

async function limitDetailsScene(root, mount) {
    const reading = (name) => `.limit-reading[aria-label^="${name}"]`;
    const tap = async (selector) => {
        const target = document.querySelector(selector);
        if (!target) throw new Error(`missing tap target: ${selector}`);
        const pointer = { bubbles: true, pointerId: 1, pointerType: "touch", isPrimary: true };
        target.dispatchEvent(new PointerEvent("pointerdown", pointer));
        target.dispatchEvent(new PointerEvent("pointerup", pointer));
        target.click();
        await quiet();
    };
    const closed = () => !document.querySelector(".limit-popover") && !document.querySelector('.limit-reading[aria-expanded="true"]');
    const details = () => {
        const pop = document.querySelector(".limit-popover");
        const time = pop?.querySelector("time");
        return {
            count: document.querySelectorAll(".limit-popover").length,
            words: text(pop), label: pop?.getAttribute("aria-label") || "", role: pop?.getAttribute("role") || "",
            resetAt: time?.dateTime || "", resetLocal: text(time),
            windows: [...(pop?.querySelectorAll(".limit-detail") || [])].map((detail) => ({
                label: detail.querySelector(".limit-detail-reading").getAttribute("aria-label"), words: text(detail),
                forecast: text(detail.querySelector(".limit-forecast")), ghost: Boolean(detail.querySelector(".limit-ghost")),
                tone: detail.className, projection: detail.querySelector(".limit-bar").style.getPropertyValue("--forecast"),
            })),
            compact: Boolean(document.querySelector('.pflimits.tucked .limit-reading[aria-expanded="true"]')),
            readings: [...rowBox().querySelectorAll(".limit-reading")].map((button) => ({
                label: button.getAttribute("aria-label"), tag: button.tagName, type: button.type,
                popup: button.getAttribute("aria-haspopup"), expanded: button.getAttribute("aria-expanded"), focusable: button.tabIndex >= 0,
            })),
        };
    };
    const at = new Date(limits.contours[0].fiveHour.resetsAt * 1000);
    const out = { expectedResetAt: at.toISOString(), expectedResetLocal: at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false }) };
    await tap(reading("Claude, 5 hours"));
    out.full = details();
    await tap(reading("Claude, 5 hours"));
    out.toggledClosed = closed();
    await tap(reading("Claude, 5 hours"));
    await tap(reading("Codex, 7 days"));
    out.week = details();
    await tap(reading("Claude, 5 hours"));
    out.other = details();
    await tap(".limit-popover strong");
    out.insideKept = details().count === 1;
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    await quiet();
    out.escapeClosed = closed();
    await tap(reading("Claude, 5 hours"));
    await tap(".pflimitrow");
    out.outsideClosed = closed();
    await tap(reading("Claude, 5 hours"));
    await tuckToolbar();
    out.foldClosed = closed();
    await tap(reading("Claude, 5 hours"));
    out.folded = details();
    await moveToolbar(0);
    out.unfoldClosed = closed();

    const own = { contours: [{ profile: "details", contour: 72, ageSec: 5400, fiveHour: windowOf(45.5, 1), sevenDay: { pct: 12.25, resetsAt: 0 },
        codex: { ageSec: 10800, reached: true, sevenDay: windowOf(100, 3) } }] };
    render(h(ToastHost, null, h(GateHost, null, html`<main class="body">
        <${ProfileLimits} key="details" profile="details" contour=${72} limits=${own} stale=${false}
            entry=${profiles[0]} snapshot=${snapshot} exec=${exec} onTasks=${() => {}} onSettings=${() => {}} />
    </main>`)), root);
    await quiet();
    await moveToolbar(0);
    await tap(reading("Claude, 5 hours"));
    out.stale = details();
    await tap(reading("Codex, 7 days"));
    out.codex = details();
    delete own.contours[0].fiveHour;
    render(h(ToastHost, null, h(GateHost, null, html`<main class="body">
        <${ProfileLimits} key="no-reset" profile="details" contour=${72} limits=${own} stale=${false}
            entry=${profiles[0]} snapshot=${snapshot} exec=${exec} onTasks=${() => {}} onSettings=${() => {}} />
    </main>`)), root);
    await quiet();
    await tap(reading("Claude, 7 days"));
    out.noReset = details();
    mount();
    await quiet();
    await moveToolbar(0);
    return out;
}

// shown reads what a person sees of a part: nothing once it is hidden or
// faded out.
const shown = (el) => el && getComputedStyle(el).visibility !== "hidden" && Number(getComputedStyle(el).opacity) > 0 ? text(el) : "";

function readToolbar() {
    const box = rowBox();
    const page = pageOfRow();
    const head = page.querySelector(".grouphead");
    return {
        tucked: box.classList.contains("tucked"),
        stuck: box.classList.contains("stuck"),
        fold: Number(box.style.getPropertyValue("--fold") || 0),
        // Where the list under the row stands in the list itself: the row
        // folding moves it no more than the scroll does.
        listAt: head ? Math.round((head.getBoundingClientRect().top - page.getBoundingClientRect().top + page.scrollTop) * 10) / 10 : -1,
        words: text(box.querySelector(".pflimitrow")),
        vendors: [...box.querySelectorAll(".limit-group")].map((group) => group.dataset.agent),
        frames: [...box.querySelectorAll("fieldset.limit-group")].map((frame) => ({ vendor: frame.dataset.agent, accounts: frame.querySelectorAll(".limit-reading").length })),
        readings: [...box.querySelectorAll(".limit-reading")].map((reading) => ({
            vendor: reading.dataset.agent, percent: text(reading.querySelector(".limit-percent")),
            label: reading.getAttribute("aria-label"), title: reading.title, tone: reading.className,
            old: reading.classList.contains("old"), clock: Boolean(reading.querySelector(".limit-old")),
            column: reading.classList.contains("limit-column"), share: reading.style.getPropertyValue("--share"), bar: Boolean(reading.querySelector(".limit-bar")),
            projection: reading.style.getPropertyValue("--forecast"),
            window: shown(reading.querySelector(".limit-window")), cap: shown(reading.querySelector(".limit-cap")), ghost: reading.classList.contains("forecast"),
        })),
        actions: [...box.querySelectorAll(".pfaction")].map((button) => ({
            label: button.getAttribute("aria-label"), title: button.title, words: text(button),
            available: !button.disabled && button.getClientRects().length > 0 && getComputedStyle(button).visibility !== "hidden",
            icon: Boolean(button.querySelector("svg")), framedByVendor: Boolean(button.closest("fieldset")),
        })),
    };
}

async function moveToolbar(y) {
    pageOfRow().scrollTop = y;
    // Read once the scroll has had its turn and an end of the fold its render.
    for (let i = 0; i < 2; i += 1) await new Promise(requestAnimationFrame);
    await quiet();
    return readToolbar();
}

async function tuckToolbar() {
    const page = pageOfRow();
    const content = page.querySelector(".pfcol") || page;
    // A scene drawn into the same main keeps the room an earlier scene added,
    // and preact leaves it before the new row: it goes back to the end, under
    // the row it makes room to scroll past.
    let room = content.querySelector("[data-limit-scroll-room]");
    if (!room) {
        room = document.createElement("div");
        room.dataset.limitScrollRoom = "";
        room.setAttribute("aria-hidden", "true");
        room.style.cssText = "height:100vh;flex:none";
    }
    content.append(room);
    await moveToolbar(0);
    const edge = rowBox().getBoundingClientRect().bottom - page.getBoundingClientRect().top;
    await moveToolbar(edge + 40);
    await until(() => rowBox().classList.contains("tucked"));
}

// This census exercises the contour pager separately from registry actions.
// Its windows and conversations also cover a reset with a fractional share.
async function scrollScene(root) {
    const part = (pct, hours) => ({ pct, resetsAt: now + hours * 3600 + 1800 });
    const profileMap = [{ id: 4, profile: "Acme", name: "Acme", groups: [] }, { id: 3, profile: "personal", name: "personal", groups: [] }];
    const limits = { contours: [
        { profile: "Acme", contour: 4, ageSec: 30, fiveHour: part(99.5, 1), sevenDay: part(88, 132),
          codex: { at: now - 30, ageSec: 30, codexHome: "/home/u/.codex", windows: [], sevenDay: part(44, 132) } },
        { profile: "personal", contour: 3, ageSec: 30, fiveHour: part(12, 2), sevenDay: part(24, 100) },
    ] };
    const run = (session, contour) => ({ session, sessionId: `${session}-id`, status: "idle", transport: "stream",
        pct: 12, tokens: 100000, limit: 1000000, cwd: `/srv/${session}`, model: "claude-opus-5-5", contour });
    const sessions = Array.from({ length: 14 }, (_, i) => run(`shop${i}`, 4)).concat([run("notes", 3)]);
    render(h(ToastHost, null, h(GateHost, null, html`
        <main class="body"><${Sessions} key="scroll" snapshot=${{ at: 1, sessions, profileMap, limits }} error=${null} ageSec=${1}
            exec=${{ available: true, kinds: ["session.send"] }} wait=${wait} faults=${[]} onLayer=${() => {}} /></main>
        <${Nav} current="sessions" onSelect=${() => {}} home=${null} />
    `)), root);
    await until(() => document.querySelectorAll(".pfpage .pflimits .limit-column").length >= 2);
    await document.fonts.ready;
    await moveToolbar(0);
    const edge = Math.round(rowBox().getBoundingClientRect().bottom - pageOfRow().getBoundingClientRect().top);
    const stops = [];
    for (const y of [0, Math.round(edge / 2), edge - 1, edge + 40, Math.round(edge / 2), 1, 0]) stops.push(await moveToolbar(y));
    return stops;
}

async function vendorScene(root, vendor, fold = true) {
    const name = `${vendor} only`;
    const own = vendor === "claude"
        ? { ageSec: 30, fiveHour: windowOf(59, 1), sevenDay: windowOf(60, 100) }
        : { codex: { ageSec: 4000, sevenDay: windowOf(85, 100) } };
    const limits = { contours: [{ profile: name, contour: 71, ...own }] };
    render(h(ToastHost, null, h(GateHost, null, html`<main class="body">
        <${ProfileLimits} key=${vendor} profile=${name} contour=${71} limits=${limits} stale=${false}
            entry=${profiles[0]} snapshot=${snapshot} exec=${exec} onTasks=${() => {}} onSettings=${() => {}} />
    </main>`)), root);
    await quiet();
    await moveToolbar(0);
    const full = readToolbar();
    if (!fold) return { vendor, full };
    await tuckToolbar();
    return { vendor, full, folded: readToolbar() };
}


async function forecastScene(root, shot = "") {
    const forecast = (pct, atReset, tone, hours, runsOut) => ({
        ...windowOf(pct, hours), forecast: { pace: 18, pct: atReset, tone, ...(runsOut ? { runsOutAt: now + runsOut } : {}) },
    });
    const samples = [
        { name: "out", fiveHour: forecast(42, 131.5, "out", 3, 8100), sevenDay: forecast(88, 92, "fine", 132) },
        { name: "tight", fiveHour: forecast(64, 96, "tight", 3), sevenDay: forecast(90, 92, "fine", 132) },
        { name: "tie", fiveHour: forecast(70, 80, "fine", 3), sevenDay: forecast(85, 90, "fine", 132) },
        { name: "threshold", fiveHour: windowOf(59, 3), sevenDay: windowOf(60, 132) },
        { name: "edge", fiveHour: forecast(72, 100, "tight", 3), sevenDay: forecast(60, 90, "fine", 132) },
        { name: "day", gemini: { ageSec: 30, day: forecast(8, 22, "fine", 12) } },
    ];
    const mount = (sample, screenshot = false) => {
        const contour = { profile: "personal", contour: 4, ageSec: 30, ...sample };
        const ownLimits = { contours: [contour] };
        if (screenshot) {
            const entry = { ...profiles[0], name: "personal", profile: "personal" };
            const sessions = [
                { ...live[0], session: "shop", model: "claude-opus-5-5" },
                { ...live[0], session: "api", sessionId: "codex-id", agent: "codex", model: "gpt-6-astra", status: "idle", project: { id: 8, name: "api" }, cwd: "/srv/api" },
            ];
            render(h(ToastHost, null, h(GateHost, null, html`
                <main class="body"><${Sessions} key=${sample.name} snapshot=${{ ...snapshot, sessions, profileMap: [entry], limits: ownLimits }}
                    error=${null} ageSec=${1} exec=${exec} wait=${wait} faults=${[]} onLayer=${() => {}} /></main>
                <${Nav} current="sessions" onSelect=${() => {}} home=${null} />
            `)), root);
        } else {
            render(h(ToastHost, null, h(GateHost, null, html`<main class="body">
                <${ProfileLimits} key=${sample.name} profile="personal" contour=${4} limits=${ownLimits} stale=${false}
                    entry=${profiles[0]} snapshot=${snapshot} exec=${exec} onTasks=${() => {}} onSettings=${() => {}} />
            </main>`)), root);
        }
    };
    const bubble = () => [...document.querySelectorAll(".limit-popover .limit-detail")].map((detail) => ({
        label: detail.querySelector(".limit-detail-reading").getAttribute("aria-label"),
        words: text(detail), forecast: text(detail.querySelector(".limit-forecast")), ghost: Boolean(detail.querySelector(".limit-ghost")),
                tone: detail.className, projection: detail.querySelector(".limit-bar").style.getPropertyValue("--forecast"),
    }));
    if (shot) {
        const sample = shot.endsWith("personal")
            ? { name: "personal", fiveHour: forecast(23, 38, "fine", 3), sevenDay: forecast(52, 81, "fine", 132) }
            : samples[shot.endsWith("tight") ? 1 : 0];
        mount({ ...sample, codex: { ageSec: 30, fiveHour: forecast(64, 96, "tight", 3), sevenDay: forecast(30, 78, "fine", 132) } }, true);
        await quiet();
        if (shot.endsWith("tucked")) await tuckToolbar();
        if (shot.endsWith("popover")) { document.querySelector(".limit-column").click(); await quiet(); }
        return { screenshot: shot };
    }
    const out = [];
    for (const sample of samples) {
        mount(sample);
        await quiet();
        await moveToolbar(0);
        const full = readToolbar();
        document.querySelector(".limit-column").click();
        await quiet();
        const windows = bubble();
        await tuckToolbar();
        const folded = readToolbar();
        out.push({ name: sample.name, full, folded, windows });
    }
    return out;
}

async function foldedActions(out, mount) {
    mode = "list";
    mount();
    await quiet();
    await tuckToolbar();
    out.tuckedNew = readToolbar();
    const before = sent.length;
    await click('.pfpage .pfaction[aria-label="New session"]');
    await until(() => sheet("New session"));
    await click('.sheet.on[aria-label="New session"] .newproject');
    await until(() => sheet("action confirmation"));
    out.foldedBeforeConfirm = sent.length - before;
    await click('.sheet.on[aria-label="action confirmation"] .btn.primary');
    await until(() => sent.length === before + 1 && !sheet("action confirmation"));
    out.foldedSent = sent.slice(before);
    await tuckToolbar();
    out.tuckedProfile = readToolbar();
    await click('.pfpage .pfaction[aria-label="Profile"]');
    await until(() => document.querySelector(".phead h2")?.textContent === "Acme" && document.querySelector(".pzroster .pzrcard"));
    out.foldedProfile = true;
    await click(".pback");
    await until(() => document.querySelector(".pflimitrow"));
    await tuckToolbar();
    out.tuckedTasks = readToolbar();
    await click('.pfpage .pfaction[aria-label="Tasks"]');
    await until(() => document.querySelector(".tqrow"));
    out.foldedTasks = Boolean(document.querySelector(".tqscreen"));
    await back(() => !document.querySelector(".tqscreen"));
}

async function chipForecastScene(root) {
    const group = limitGroups({ ageSec: 30,
        fiveHour: { ...windowOf(42, 3), forecast: { tone: "out", pct: 131.5, pace: 18, runsOutAt: now + 8100 } },
        sevenDay: { ...windowOf(88, 132), forecast: { tone: "fine", pct: 92, pace: 1 } },
    })[0];
    const mount = (opened = null) => render(html`<div class="dklimitrow">
        <${LimitGroup} group=${group} chip opened=${opened} onToggle=${(key) => mount({ key, x: 20 })} onClose=${() => mount()} />
    </div>`, root);
    mount();
    await quiet();
    document.querySelector(".limit-chip").click();
    await quiet();
    return [...document.querySelectorAll(".limit-detail")].map((detail) => ({
        label: detail.querySelector(".limit-detail-reading").getAttribute("aria-label"), words: text(detail),
        forecast: text(detail.querySelector(".limit-forecast")), ghost: Boolean(detail.querySelector(".limit-ghost")),
                tone: detail.className, projection: detail.querySelector(".limit-bar").style.getPropertyValue("--forecast"),
    }));
}
