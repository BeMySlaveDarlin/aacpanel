// The feed as a column of prose with the timeline of the work beside it.
//
// book() takes the rows feed.js folds and splits them: what is said and what
// arrives — answers, thoughts, the person, letters, files, tasks done — stays
// in the column; a run of calls and the end of a turn become a mark on the
// timeline, tied to the row that follows them.
//
// The timeline scrolls with the feed because it is in the feed: one scroll
// box, two columns, and every mark stands at the height of its row.
//   phone — a strip as wide as a finger; a work is a stack of badges, one
//           under another, one for each kind of what it did; works too close
//           together for a stack of each share one that sums them; a badge
//           opens its calls.
//   desk  — a column with the time, what the work was, its calls by name and
//           the files it touched; works too close together for an entry of
//           each share one that sums them.

import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { same as alike } from "../../ui/pure.js";
import { stopwatch } from "../../format.js";
import { callWord, countCalls, KIND_NAMES, kindIcon, stampText, turnLeft, turnTook } from "./labels.js";
import { ChecklistBlock } from "./checklist.js";
import { LinkContext, SessionRef } from "../../links.js";

const WORK = new Set(["toolrow", "turn"]);

// The height of a badge on the strip, the room between two badges of one
// stack and the wider room between two stacks: the hairline of the strip
// shows through both, so the eye sees where one stack ends.
export const BADGE_H = 26;
export const BADGE_GAP = 4;
export const STACK_GAP = 8;

// Heights of the rows inside a desk entry and the gaps between them, in rem
// (scaled by the root font size, as feed.css is), plus the gap between two
// entries in pixels. DeskColumn passes the rem constants to CSS so layout and
// drawing read the same numbers at every desktop scale.
export const ENTRY_LINE = 1.15;
export const ENTRY_ROW_GAP = 0.12;
export const ENTRY_FILES = 1.25;
export const ENTRY_FILES_GAP = 0.15;
export const ENTRY_GAP = 10;
const BASE_REM = 15;

function doneName(summary) {
    const quoted = /"(.+)"/.exec(summary || "");
    return quoted ? quoted[1] : (summary || "a background task");
}

function mindKey(r, fallback) {
    return r.pos != null ? `${r.pos}:${r.nth || 0}` : `i:${fallback}`;
}

// mindParagraphs splits markdown text into paragraph blocks separated by blank
// lines without breaking inside fenced code blocks.
export function mindParagraphs(text) {
    const src = String(text || "").replace(/\r\n?/g, "\n");
    const lines = src.split("\n");
    const parts = [];
    let buf = [];
    let fenceChar = "";
    let fenceLen = 0;
    const flush = () => {
        const chunk = buf.join("\n").trim();
        if (chunk) parts.push(chunk);
        buf = [];
    };
    for (const line of lines) {
        const trimmed = line.trim();
        if (!fenceChar) {
            const open = /^(`{3,}|~{3,})/.exec(trimmed);
            if (open) {
                fenceChar = open[1][0];
                fenceLen = open[1].length;
                buf.push(line);
                continue;
            }
            if (trimmed === "") {
                flush();
                continue;
            }
            buf.push(line);
            continue;
        }
        buf.push(line);
        if (trimmed.length >= fenceLen && trimmed.startsWith(fenceChar.repeat(fenceLen))
            && new RegExp(`^${fenceChar}{${fenceLen},}\\s*$`).test(trimmed)) {
            fenceChar = "";
            fenceLen = 0;
        }
    }
    flush();
    return parts;
}

// book splits the rows into the column and the marks of the timeline. A mark
// knows the index of the row it stands beside: the first row after its work,
// or the end of the column when nothing has followed it yet. Tasks that ended
// side by side become one row; consecutive thoughts form one chain keyed by
// its first block so extra paragraphs and follower blocks fold to the first
// paragraph under one toggle at the end of an open run; a letter of a
// subagent is signed with the task the subagent ran.
export function book(rows) {
    const names = new Map();
    for (const r of rows) {
        for (const x of r.role === "toolrow" ? (r.lines || []) : [r]) {
            if (x.role === "taskdone" && x.task) names.set(x.task, doneName(x.summary));
        }
    }
    const prose = [];
    const marks = [];
    let pending = [];
    let mindHead = null;
    let mindLast = null;
    const closeMind = () => {
        if (mindHead && mindHead.mindMore > 0 && mindLast) mindLast.mindTail = true;
        mindHead = null;
        mindLast = null;
    };
    const push = (r) => {
        const had = pending.length > 0;
        if (had) {
            marks.push({ at: prose.length, rows: pending });
            pending = [];
        }
        const last = prose[prose.length - 1];
        if (r.role === "taskdone") {
            closeMind();
            if (!had && last && last.role === "tasks") {
                last.list = [...last.list, r];
                return;
            }
            prose.push({ role: "tasks", pos: r.pos, at: r.at, list: [r] });
            return;
        }
        if (r.role === "mind") {
            const paras = mindParagraphs(r.text);
            const count = Math.max(1, paras.length);
            if (last && last.role === "mind" && mindHead) {
                mindHead.mindMore += count;
                const entry = { ...r, head: false, mindChain: mindHead.mindChain };
                mindLast = entry;
                prose.push(entry);
            } else {
                const entry = {
                    ...r,
                    head: true,
                    mindChain: mindKey(r, prose.length),
                    mindMore: count - 1,
                    mindLead: paras.length > 1 ? paras[0] : null,
                    mindOpen: false,
                };
                mindHead = entry;
                mindLast = entry;
                prose.push(entry);
            }
            return;
        }
        closeMind();
        if (r.role === "mail" && names.has(r.from)) {
            prose.push({ ...r, whoName: names.get(r.from) });
            return;
        }
        prose.push(r);
    };
    for (const r of rows) {
        if (WORK.has(r.role)) {
            pending.push(r);
            for (const line of r.lines || []) push(line);
            continue;
        }
        push(r);
    }
    if (pending.length) marks.push({ at: prose.length, rows: pending, end: true });
    if (mindHead) {
        mindHead.mindOpen = true;
        if (mindHead.mindMore > 0 && mindLast) mindLast.mindTail = true;
    }
    return { prose, marks };
}

// sumOf is what a group of marks did: calls by kind, thinking, the ends of
// turns, the runs to open and the calls themselves in order.
export function sumOf(rows) {
    const kinds = new Map();
    let think = 0;
    const runs = [];
    const turns = [];
    const calls = [];
    for (const r of rows) {
        if (r.role === "turn") {
            turns.push(r);
            continue;
        }
        runs.push(r.run);
        if (r.think) think += r.think.count || 0;
        for (const g of r.groups || []) {
            const k = kinds.get(g.kind) || { kind: g.kind, count: 0, failed: 0 };
            for (const c of g.calls || []) {
                k.count += 1;
                if (c.failed) k.failed += 1;
                calls.push({ ...c, kind: g.kind });
            }
            kinds.set(g.kind, k);
        }
    }
    calls.sort((a, b) => (a.pos - b.pos) || ((a.index || 0) - (b.index || 0)));
    const list = [...kinds.values()].filter((k) => k.count).sort((a, b) => b.count - a.count);
    const total = list.reduce((n, k) => n + k.count, 0);
    const failed = list.reduce((n, k) => n + k.failed, 0);
    return { kinds: list, total, failed, think, runs, turns, calls };
}

const ONE = {
    bash: "command", files: "file", web: "web", agents: "agent", skill: "skill", ask: "question",
    artifact: "artifact", time: "schedule", browser: "browser", mcp: "mcp", hook: "hook", other: "other",
};

// kindSaid is the calls of one kind in words: 1 command, 3 files.
function kindSaid(k) {
    return `${k.count} ${k.count === 1 ? (ONE[k.kind] || "call") : (KIND_NAMES[k.kind] || KIND_NAMES.other)}`;
}

// turnOf is the ends of the turns of a group as one: the turn itself when
// there is one; for several, how many they are, the time they worked and the
// calls they made added up, and what the last of them left at work.
function turnOf(turns) {
    if (turns.length < 2) return turns[0];
    const add = (key) => turns.reduce((n, t) => n + (t[key] || 0), 0);
    return { ...turns[turns.length - 1], ms: add("ms"), calls: add("calls"), ends: turns.length };
}

// turnSaid is the end of a turn in words: how long it took, the calls it made
// and what it left at work; the ends of several turns say how many they are.
function turnSaid(t) {
    return [t.ends > 1 && `${t.ends} turns`, turnTook(t), t.calls > 0 && countCalls(t.calls), turnLeft(t)]
        .filter(Boolean).join(" · ");
}

// said is a group in words: its calls by kind, a run that only thought, the
// end of its turns with how long they took, the calls they made and what
// they left.
export function said(sum) {
    const parts = sum.kinds.map(kindSaid);
    if (sum.think && !sum.kinds.length) parts.push("thinking");
    if (sum.turns.length) parts.push(turnSaid(turnOf(sum.turns)));
    return parts.join(" · ");
}

const ms = (iso) => (iso ? Date.parse(iso) : NaN);

// hhmm is the time of day an entry began, in the words stampText uses.
function hhmm(iso) {
    const full = stampText(iso);
    return full ? full.split(" · ").pop() : "";
}

const base = (p) => String(p || "").split("/").filter(Boolean).pop() || String(p || "");

const FILE_TOOLS = new Set(["Read", "Edit", "Write", "MultiEdit", "NotebookEdit"]);
const WRITES = new Set(["Edit", "Write", "MultiEdit", "NotebookEdit"]);

// callLabel is a call in a few words: the command a shell ran, the tool of a
// server with what it was given, the name and the argument of anything else.
export function callLabel(c) {
    const arg = String(c.arg || "").split(" ⏎ ")[0].trim();
    if (FILE_TOOLS.has(c.name)) return base(arg);
    if (c.name.includes(": ")) return c.name.split(": ").pop() + (arg ? ` ${arg}` : "");
    if (c.name === "Bash") return arg || c.name;
    return arg ? `${c.name} ${arg}` : c.name;
}

// filesOf is the files a group touched, each once: written if any call of the
// group wrote it.
export function filesOf(calls) {
    const seen = new Map();
    for (const c of calls) {
        if (!FILE_TOOLS.has(c.name) || !c.arg) continue;
        const name = base(c.arg);
        const was = seen.get(c.arg);
        seen.set(c.arg, { name, path: c.arg, wrote: Boolean(was && was.wrote) || WRITES.has(c.name) });
    }
    return [...seen.values()];
}

// useGeometry measures where every row of the column stands, and again
// whenever the column changes its size: a block coloured, a letter opened, a
// font come in.
function useGeometry(box, count, layoutKey) {
    const [geo, setGeo] = useState(null);
    const measure = () => {
        const el = box.current;
        if (!el) return;
        // From the top of the column: the timeline beside it starts there.
        const zero = el.offsetTop;
        const tops = [];
        const bottoms = [];
        for (const kid of el.children) {
            tops.push(kid.offsetTop - zero);
            bottoms.push(kid.offsetTop - zero + kid.offsetHeight);
        }
        const rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || BASE_REM;
        setGeo((was) => (was && was.rem === rem && same(was.tops, tops) && same(was.bottoms, bottoms) ? was : { tops, bottoms, rem }));
    };
    useLayoutEffect(measure, [count, layoutKey]);
    useEffect(() => {
        const el = box.current;
        if (!el || typeof ResizeObserver === "undefined") return undefined;
        let frame = 0;
        const eye = new ResizeObserver(() => {
            cancelAnimationFrame(frame);
            frame = requestAnimationFrame(measure);
        });
        eye.observe(el);
        for (const kid of el.children) eye.observe(kid);
        return () => {
            eye.disconnect();
            cancelAnimationFrame(frame);
        };
    }, [count]);
    return geo;
}

function same(a, b) {
    if (!a || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) if (a[i] !== b[i]) return false;
    return true;
}

// anchorY is the height a mark stands at: the top of the row after its work,
// or just under the last row when the work is the last thing so far.
export function anchorY(mark, geo) {
    if (!geo || !geo.tops.length) return 0;
    if (mark.at < geo.tops.length) return geo.tops[mark.at];
    return geo.bottoms[geo.bottoms.length - 1] + 6;
}

// The kinds in the order the labels list them: a stack reads top down in it.
const ORDER = Object.keys(KIND_NAMES);
const rank = (kind) => (ORDER.includes(kind) ? ORDER.indexOf(kind) : ORDER.indexOf("other"));

// badgesOf is the stack of a group of works, top down: its thinking, its
// calls kind by kind in the order of the labels, and the end of the turns it
// closed. A group with none of these still stands as one badge, without a
// number.
export function badgesOf(sum) {
    const out = [];
    if (sum.think) out.push({ kind: "think", count: sum.think, failed: 0 });
    for (const k of [...sum.kinds].sort((a, b) => rank(a.kind) - rank(b.kind))) {
        out.push({ kind: k.kind, count: k.count, failed: k.failed });
    }
    if (sum.turns.length) {
        const turn = turnOf(sum.turns);
        out.push({ kind: "turn", count: turn.calls || 0, failed: 0, turn, turns: sum.turns });
    }
    if (!out.length) out.push({ kind: "think", count: 0, failed: 0 });
    return out;
}

// kindsOf is the kinds of the badges badgesOf draws for a group, all but the
// badge without a number of a group that did nothing else.
function kindsOf(sum) {
    return [sum.think && "think", ...sum.kinds.map((k) => k.kind), sum.turns.length && "turn"].filter(Boolean);
}

const stackH = (badges) => Math.max(1, badges) * (BADGE_H + BADGE_GAP) - BADGE_GAP;

// railStacks lays the works out on the strip. A work is a stack of badges at
// the height of the row it led to. A row can be shorter than a stack, and
// stacks pushed under one another would drift far below the rows they belong
// to, so a work whose stack would run into the stack above — its row starts
// before that stack ends, with the gap after it — joins that stack instead.
// The stack above ends where the lowest of its works would end standing
// alone, or where their sum ends, whichever is further down; a chain of
// works that run into each other is one stack. It counts what its works did
// kind by kind and stands at the row of the first of them. The joining reads
// the rows and the works, never a drawn stack, so a sum cannot undo itself;
// no stack is pushed, and a work with room beside its row keeps a stack of
// its own.
export function railStacks(marks, geo) {
    const groups = [];
    for (const m of marks) {
        const sum = sumOf(m.rows);
        const kinds = kindsOf(sum);
        const y = anchorY(m, geo);
        const alone = y + stackH(kinds.length);
        const g = groups[groups.length - 1];
        if (g && y < Math.max(g.alone, g.y + stackH(g.kinds.size)) + STACK_GAP) {
            g.marks.push(m);
            g.alone = Math.max(g.alone, alone);
            for (const k of kinds) g.kinds.add(k);
            continue;
        }
        groups.push({ y, alone, marks: [m], sum, kinds: new Set(kinds) });
    }
    return groups.map((g) => {
        const rows = g.marks.length === 1 ? g.marks[0].rows : g.marks.flatMap((m) => m.rows);
        const sum = g.marks.length === 1 ? g.sum : sumOf(rows);
        const badges = badgesOf(sum);
        return { at: g.marks[0].at, y: g.y, rows, sum, badges, h: stackH(badges.length) };
    });
}

function entryShape(sum) {
    let lineCalls = 0;
    let hasFiles = false;
    for (const c of sum.calls) {
        if (FILE_TOOLS.has(c.name)) {
            if (c.arg) hasFiles = true;
        } else {
            lineCalls += 1;
        }
    }
    return { lineCalls, hasFiles };
}

export function entryH(lineCalls, hasFiles, rem = BASE_REM) {
    const lines = 1 + Math.min(3, lineCalls) + (lineCalls > 3 ? 1 : 0);
    const items = lines + (hasFiles ? 1 : 0);
    const hRem = lines * ENTRY_LINE
        + (hasFiles ? ENTRY_FILES + ENTRY_FILES_GAP : 0)
        + (items - 1) * ENTRY_ROW_GAP;
    return Math.ceil(hRem * rem);
}

// deskGroups lays the works out on the desk column. A work stands at the
// height of the row it led to, sized from its rows (head, up to three
// non-file call lines, an overflow line and a single-line row of file chips).
// A work whose row starts before the entry above ends, with ENTRY_GAP after
// it, joins that entry instead of being shifted down. The entry above ends
// where the lowest of its works would end standing alone, or where their sum
// ends, whichever is further down; a chain of overlapping works becomes one
// entry. It stands at the row of its first work, takes the first work's start
// time and spans until the prose row after its last work. The joining reads
// only the rows and the works, never a drawn entry, so a sum cannot undo
// itself and the layout stays stable across frames.
export function deskGroups(marks, geo, prose = []) {
    const rem = (geo && geo.rem) || BASE_REM;
    const groups = [];
    for (const m of marks) {
        const sum = sumOf(m.rows);
        const { lineCalls, hasFiles } = entryShape(sum);
        const y = anchorY(m, geo);
        const alone = y + entryH(lineCalls, hasFiles, rem);
        const g = groups[groups.length - 1];
        if (g && y < Math.max(g.alone, g.y + entryH(g.lineCalls, g.hasFiles, rem)) + ENTRY_GAP) {
            g.marks.push(m);
            g.alone = Math.max(g.alone, alone);
            g.lineCalls += lineCalls;
            g.hasFiles = g.hasFiles || hasFiles;
            continue;
        }
        groups.push({ y, alone, marks: [m], sum, lineCalls, hasFiles });
    }
    return groups.map((g) => {
        const rows = g.marks.length === 1 ? g.marks[0].rows : g.marks.flatMap((m) => m.rows);
        const sum = g.marks.length === 1 ? g.sum : sumOf(rows);
        const first = (g.sum.calls[0] && g.sum.calls[0].at)
            || (g.marks[0].rows[0] && g.marks[0].rows[0].at)
            || (sum.calls[0] && sum.calls[0].at)
            || "";
        const last = g.marks[g.marks.length - 1];
        const next = prose && prose[last.at];
        return {
            at: g.marks[0].at,
            y: g.y,
            h: entryH(g.lineCalls, g.hasFiles, rem),
            rows,
            sum,
            first,
            from: ms(first),
            until: next ? ms(next.at) : NaN,
        };
    });
}

function toneOf(sum) {
    if (sum.kinds.length) return `k-${sum.kinds[0].kind}`;
    return sum.turns.length && !sum.think ? "k-turn" : "k-think";
}

// badgeSaid is a badge in words, the way its stack says that part of it.
function badgeSaid(b) {
    if (b.kind === "turn") return turnSaid(b.turn);
    if (b.kind === "think") return b.count ? `thinking: ${b.count}` : "work";
    return kindSaid(b) + (b.failed ? ` · ${b.failed} failed` : "");
}

function badgeIcon(kind) {
    if (kind === "turn") return Icon.hourglass();
    if (kind === "think") return Icon.thinking();
    return kindIcon(kind);
}

// A stack is as tall as its badges say it is: the layout and the drawing
// read the same numbers, so a stack cannot run into the next behind its back.
function RailStack({ g, onOpen }) {
    return html`
        <div class="railstack" role="group"
             style=${`top:${Math.round(g.y)}px;height:${g.h}px;--badge-h:${BADGE_H}px;--badge-gap:${BADGE_GAP}px`}
             aria-label=${said(g.sum) || "work"}>
            ${g.badges.map((b) => {
                const words = badgeSaid(b);
                return html`
                    <button type="button" key=${b.kind}
                            class=${`railbadge k-${b.kind}${b.failed ? " failed" : ""}`}
                            onClick=${() => onOpen(g, b)} title=${words} aria-label=${`${words} — open the calls`}>
                        <span class="rbicon">${badgeIcon(b.kind)}</span>
                        ${b.count > 0 && html`<span class="rbnum">${b.count}</span>`}
                    </button>
                `;
            })}
        </div>
    `;
}

// linked reports whether a call names a session the feed can open.
function linked(c, links) {
    return Boolean(c.session && links && links.openSession && links.session(c.session));
}

function CallWords({ c, links }) {
    const label = callLabel(c);
    if (!linked(c, links) || !label.endsWith(c.session)) return label;
    return html`${label.slice(0, -c.session.length)}<${SessionRef} name=${c.session} />`;
}

// An entry is one button that opens its calls. One that names a session holds a
// link as well, and a link cannot stand inside a button: there the head is the
// button, and a press past the link still opens the calls.
function DeskEntry({ g, onOpen }) {
    const links = useContext(LinkContext);
    const s = g.sum;
    // A file tool says itself by its file: those calls are the chips under
    // the lines, the rest are lines.
    const lines = s.calls.filter((c) => !FILE_TOOLS.has(c.name));
    const shown = lines.slice(0, 3);
    const rest = lines.length - shown.length;
    const files = filesOf(s.calls);
    const took = Number.isFinite(g.until) && Number.isFinite(g.from) && g.until >= g.from
        ? stopwatch((g.until - g.from) / 1000)
        : "";
    const words = said(s) || "work";
    const label = `${words} — open the calls`;
    const look = `tlentry ${toneOf(s)}${s.failed ? " failed" : ""}`;
    const place = `top:${Math.round(g.y)}px;height:${g.h}px`;
    const head = html`
        <span class="tltime">${hhmm(g.first)}</span>
        <span class="tlsum">${words}</span>
        ${took && html`<span class="tldur">${took}</span>`}
    `;
    const body = html`
        ${shown.map((c, i) => html`
            <span class=${`tlcall k-${c.kind}${c.failed ? " failed" : ""}`} key=${`${c.pos}-${c.index}-${i}`}>
                <span class="tlicon">${kindIcon(c.kind)}</span>
                <span class="tlarg"><${CallWords} c=${c} links=${links} /></span>
            </span>
        `)}
        ${rest > 0 && html`<span class="tlmore">+${rest} more ${callWord(rest)}</span>`}
        ${files.length > 0 && html`
            <span class="tlfiles">
                ${files.slice(0, 4).map((f) => html`
                    <span class=${`tlfile${f.wrote ? " wrote" : ""}`} key=${f.path} title=${f.path}>${f.name}</span>
                `)}
                ${files.length > 4 && html`<span class="tlfile">+${files.length - 4}</span>`}
            </span>
        `}
    `;
    if (shown.some((c) => linked(c, links))) {
        const past = (event) => { if (!event.target.closest("a.sesref, button")) onOpen(g); };
        return html`
            <div class=${`${look} tlentry-split`} style=${place} onClick=${past}>
                <button type="button" class="tlhead tlhead-btn" onClick=${() => onOpen(g)} aria-label=${label}>${head}</button>
                ${body}
            </div>
        `;
    }
    return html`
        <button type="button" class=${look} style=${place} onClick=${() => onOpen(g)} aria-label=${label}>
            <span class="tlhead">${head}</span>
            ${body}
        </button>
    `;
}

// The checklist of the work stands first in the column and is held at its top
// while the feed scrolls: the entries under it are the past of the checklist,
// and the checklist is what the eye comes to the column for.
function DeskColumn({ groups, floor, checklist, onOpen }) {
    const style = [
        floor ? `min-height:${floor}px` : "",
        `--entry-line:${ENTRY_LINE}rem`,
        `--entry-row-gap:${ENTRY_ROW_GAP}rem`,
        `--entry-files:${ENTRY_FILES}rem`,
        `--entry-files-gap:${ENTRY_FILES_GAP}rem`,
    ].filter(Boolean).join(";");
    return html`
        <div class="tline" aria-label="timeline of the work" style=${style}>
            <${ChecklistBlock} checklist=${checklist} />
            ${groups.map((g) => html`<${DeskEntry} key=${g.at} g=${g} onOpen=${onOpen} />`)}
        </div>
    `;
}

// useKept returns the rows of the render before while every row in its place
// is alike (see ui/pure.js): the screen folds its rows again on every render,
// and rows that only look new would be split, laid out and measured anew, and
// every row on screen drawn again, with nothing in them changed.
function useKept(rows) {
    const kept = useRef(rows);
    const was = kept.current;
    if (was !== rows && !(was.length === rows.length && rows.every((r, n) => alike(r, was[n])))) {
        kept.current = rows;
    }
    return kept.current;
}

// FeedGrid draws the column and its timeline in one scroll box. row draws a
// row of the column; tail is what follows the rows — the messages on their
// way, as { key, role, node } — set as rows are, so a message keeps its place
// when the transcript echoes it; onOpen gets a group of marks when one is
// tapped; checklist is the checklist of the work, drawn at the top of the desk
// column. A row carries the position of its item and its number among the
// rows of one role its record gave: the search names a match by them, and
// finds its row on screen by them. of names the earlier conversation the rows
// belong to: their positions are places in another transcript, where the same
// numbers stand for other rows, so they carry none.
// jumpBand is the height the jump buttons take at the end of the feed: their
// size and the gap above them, as the stylesheet gives them.
function jumpBand(el) {
    if (!el) return 0;
    const size = parseFloat(getComputedStyle(el).getPropertyValue("--feedjump-size")) || 0;
    const gap = parseFloat(getComputedStyle(document.documentElement).fontSize) / 2;
    return size + gap;
}

export function FeedGrid({ rows, wide, busy, row, tail, checklist, onOpen, scope, of }) {
    const kept = useKept(rows);
    const { prose, marks } = useMemo(() => book(kept), [kept]);
    const [expanded, setExpanded] = useState(() => new Set());
    useEffect(() => {
        setExpanded((was) => (was.size ? new Set() : was));
    }, [scope]);
    const toggleMind = (key) => {
        setExpanded((was) => {
            const next = new Set(was);
            if (next.has(key)) next.delete(key);
            else next.add(key);
            return next;
        });
    };
    const col = useRef(null);
    const geo = useGeometry(col, prose.length, expanded);
    // The bar above the composer carries the unfinished run until it has a
    // reply or its turn ends. Filter before grouping so its work cannot leak
    // into the timeline or a neighbouring stack on the phone's rail.
    const groups = useMemo(() => {
        if (!geo) return [];
        const shown = busy ? marks.filter((m) => !m.end) : marks;
        return wide ? deskGroups(shown, geo, prose) : railStacks(shown, geo);
    }, [marks, geo, wide, prose, busy]);
    // A group can reach past the last row: the timeline column is as tall as
    // its lowest group, so the feed scrolls to it.
    const last = groups[groups.length - 1];
    const floor = last ? Math.ceil(last.y + last.h) : 0;
    // The jump to the previous message stands over the end of the strip. Only
    // a stack reaching into its band asks for room under the feed instead, so
    // a feed without work at its end keeps no gap above the composer.
    const end = geo && geo.bottoms.length ? geo.bottoms[geo.bottoms.length - 1] : 0;
    const endBadge = !wide && !of && Boolean(last) && floor > end - jumpBand(col.current);
    return html`
        <div class=${`feedgrid${wide ? " desk" : ""}${endBadge ? " endbadge" : ""}`} data-of=${of}>
            <div class="feedcol" ref=${col}>
                ${prose.map((item, n) => {
                    const isMind = item.role === "mind";
                    const open = isMind && expanded.has(item.mindChain);
                    const folded = isMind && item.head === false && !open;
                    const showMore = isMind && item.head && item.mindMore > 0 && !open;
                    const showLess = isMind && item.mindTail && open;
                    const shown = isMind && item.head && !open && item.mindLead != null
                        ? { ...item, text: item.mindLead, cut: false }
                        : item;
                    return html`
                        <div class=${`feedrow r-${item.role}${folded ? " mindfold" : ""}`} key=${`${item.pos}-${item.role}-${n}`}
                             data-pos=${of ? undefined : item.pos} data-nth=${item.nth || undefined}
                             aria-hidden=${folded ? "true" : undefined}>
                            ${!folded && row(shown, n)}
                            ${showMore && html`
                                <button class="mmindmore" type="button" aria-expanded="false"
                                        onClick=${() => toggleMind(item.mindChain)}>
                                    ${item.mindOpen ? `Show more (${item.mindMore})` : "Show more"}
                                </button>
                            `}
                            ${showLess && html`
                                <button class="mmindmore" type="button" aria-expanded="true"
                                        onClick=${() => toggleMind(item.mindChain)}>
                                    Show less
                                </button>
                            `}
                        </div>
                    `;
                })}
                ${(tail || []).map((t) => html`<div class=${`feedrow r-${t.role}`} key=${t.key}>${t.node}</div>`)}
            </div>
            ${wide
                ? html`<${DeskColumn} groups=${groups} floor=${floor} checklist=${checklist} onOpen=${onOpen} />`
                : html`
                    <div class="rail" aria-label="timeline of the work" style=${`min-height:${floor}px`}>
                        ${groups.map((g) => html`<${RailStack} key=${g.at} g=${g} onOpen=${onOpen} />`)}
                    </div>
                `}
        </div>
    `;
}

// callsOf is what a tapped group opens: the calls of its runs, or, for the
// end of a turn alone, the calls of that turn. A badge of a stack opens its
// own part of every work the stack sums: the calls of its kind, its
// thoughts, the calls of its turns; a badge whose part the feed does not list
// opens the whole group.
export function callsOf(g, feed, runCalls, turnCalls, badge) {
    if (badge && badge.kind === "turn") {
        const list = badge.turns.flatMap((t) => turnCalls(feed, t.pos));
        return { list, turn: badge.turn };
    }
    const turn = g.rows.find((r) => r.role === "turn");
    const list = g.sum.runs.flatMap((run) => runCalls(feed, run))
        .sort((a, b) => (a.pos - b.pos) || ((a.index || 0) - (b.index || 0)));
    if (!badge) {
        if (!list.length && g.sum.turns.length) {
            const turns = g.sum.turns;
            const all = turns.flatMap((t) => turnCalls(feed, t.pos))
                .sort((a, b) => (a.pos - b.pos) || ((a.index || 0) - (b.index || 0)));
            return { list: all, turn: turnOf(turns) };
        }
        return { list };
    }
    const own = list.filter((c) => c.kind === badge.kind);
    return { list: own.length ? own : list };
}
