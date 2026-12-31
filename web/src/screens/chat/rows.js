// Feed entries: what a row of the conversation looks like.

import { createContext } from "preact";
import { useContext, useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { dedent, leadOf, render } from "../../md.js";
import { alarmTime, plural, stopwatch } from "../../format.js";
import { overdueMinutes } from "../../data/acts.js";
import { resend, useSendAgain } from "./again.js";
import { MessageMenu, LetterMenu } from "./feedmenu.js";
import { saverOf } from "./look.js";
import { quoteOf } from "./quote.js";
import { takesBack } from "./takeback.js";
import { useMenu } from "../../ui/menu.js";
import { CommandCard } from "./command.js";
import { FileAtts, HandedFiles, SentCard } from "./files.js";
import { bare } from "./feed.js";
import { pictureFiles, Shots } from "./shots.js";
import { ShellCommand, ShellOutput } from "./shell.js";
import { shortTokens, sizeOf, stampText, tokenWord } from "./labels.js";
import { pauseEnd } from "../sessions/pause.js";
import { savedAfter } from "../../data/secrets.js";
import { ActMarker, actState, AskCard } from "./actform.js";
import { RequestCard } from "./request.js";
import { actOpen, ChainCard, isChain } from "./chain.js";
import { state as briefState } from "../../data/briefs.js";
import { reading } from "../repo/notes.js";
import { AnswerRows } from "../decisioncard.js";
import { panelSaid } from "./panelsaid.js";
import { GoalCard, PlanCard, ReviewCard, SpawnCard } from "./codexrows.js";
import { pure } from "../../ui/pure.js";
import { useTick } from "./now.js";
import { PlaceCards, readPlaces } from "./place.js";
import { CutNotice, useFullText } from "./fulltext.js";
import { SessionRef, LinkContext } from "../../links.js";

// FeedWrites is what the screen of a feed lends its messages for their
// menus: quote(text) and edit(text) put words into the composer, where
// one stands under the feed, queueOf(row) is what takes a message back
// from the queue of the session (see useTakeBack), or null, and exec is the
// executor of the conversation, which the second attempt at a message that
// did not go out is asked of (see useSendAgain).
export const FeedWrites = createContext(null);

// Row renders one row of the feed: what is said and what arrives. A run of
// calls and the end of a turn are not rows — they stand on the timeline
// beside the feed (see timeline.js). chain is what the feed lends an open
// chain to be worked in its row: onAnswer, onChainRun, onChainStop,
// onChainCancel, onTerm, and the error and unavailable lines of ChainCard.
// onAct leads to an act from
// its marker; onDock puts an open request into the
// form at the end of the feed, and is absent where no form stands.
export function Row({ item, session, id, onFile, onBrief, briefs, shelved, onCommand, onShell, copies, onPage, onTask, onAgent, secrets, onSecret, act, onAct, onDock, onClaimWithdraw, chain, onCall }) {
    const menu = useMenu();
    const writes = useContext(FeedWrites) || {};
    const links = useContext(LinkContext);
    const full = useFullText(session, id, item, writes.stay);
    if (item.role === "shots") {
        return html`<${Shots} shots=${item.shots} session=${session} id=${id} pos=${item.pos} />`;
    }

    if (item.role === "note") {
        return html`<div class="mnote">${item.text}</div>`;
    }
    // A background task done is a card of the build of the files sent to the
    // person; tasks that ended side by side come as one card with a row each.
    if (item.role === "tasks" || item.role === "taskdone") {
        return html`<${TaskCard} list=${item.list || [item]} onTask=${onTask} />`;
    }
    if (item.role === "notice") {
        return html`<${Line} item=${item} />`;
    }
    // A thought is set as an answer is, in the same face and size, a fifth
    // dimmer. What marks it is a hairline on its left, and the word over the
    // first thought of a run of them.
    if (item.role === "mind") {
        return html`
            <div class="msg ai mmind">
                ${item.head !== false && html`<div class="mmtag">thinking</div>`}
                ${full.ready ? render(full.ready.text, { onRun: writes.onRun, links }) : render(item.text, { onRun: writes.onRun, links })}
                ${item.cut && html`<${CutNotice} item=${item} full=${full} kind="thinking" />`}
            </div>
        `;
    }
    if (item.role === "mail") {
        if ((item.source === "panel" && ["pause", "pause with no end", "pause over"].includes(item.from)) ||
            (item.source === "alarm" && item.from === "pause")) return html`<${PauseCard} item=${item} />`;
        return html`<${Letter} item=${item} record=${act} onWithdraw=${onClaimWithdraw} />`;
    }

    if (item.role === "wake") {
        return html`<${Letter} item=${{ ...item, source: "wake" }} />`;
    }
    // What a thread of codex nobody types into was given — the prompt of a run
    // of codex exec, the task of an agent — is a task, not a message of the
    // person.
    if (item.role === "task") {
        return html`<${Letter} item=${{ ...item, source: "task" }} />`;
    }

    if (item.role === "artifact") {
        return html`<${PageCard} item=${item} copy=${copies && copies.of(item)} onOpen=${onPage} />`;
    }

    // A secret and a plain request are their cards, and what the panel told
    // the session of their answer is not drawn under them: the card already
    // says how each was answered.
    if (item.role === "secret") {
        return html`<${SecretCard} item=${item} record=${act} shelf=${secrets} onOpen=${onSecret} />`;
    }
    if (item.role === "ask") return html`<${AskCard} item=${item} record=${act} />`;
    if (item.role === "request") {
        // A chain stands where it was posted, open or closed, and is never
        // docked at the end of the feed: a chain stays open for hours, and
        // everything said meanwhile would pile up above it. Its steps are
        // answered, run and stopped here.
        if (isChain(act)) return html`<${ChainCard} item=${item} record=${act} ...${(actOpen(act) && chain) || {}} />`;
        if (!act && isChain(item)) return html`<${ActMarker} item=${item} onOpen=${onAct} />`;
        return html`<${RequestCard} item=${item} record=${act} placed onOpen=${onDock} onRun=${writes.onRun} />`;
    }
    if (item.role === "brief") {
        const card = (briefs || []).find((c) => c.id === item.id)
            || (shelved?.has(item.id) ? { id: item.id, gone: true } : null);
        return html`<${BriefDoc} item=${item} card=${card} onOpen=${onBrief} />`;
    }

    if (item.role === "call") {
        return html`<${CallCard} item=${item} />`;
    }

    if (item.role === "asked") {
        return html`<${AskedCard} item=${item} />`;
    }

    // A question codex asked without waiting that the feed still shows — one
    // a message of the person answered in its own words, or one nobody
    // answered (see rows in feed.js) — is the card of a round of claude's,
    // its questions with nothing picked under them.
    if (item.role === "question") {
        const asked = (item.asks || []).map((q) => ({ text: q.title }));
        return html`<${AskedCard} item=${{ asked, status: item.status, at: item.at }} />`;
    }

    // Plan cards (codex and Gemini) and codex-only review, goal and spawn cards.
    if (item.role === "plan") {
        return html`<${PlanCard} item=${item} full=${full} />`;
    }
    if (item.role === "review") {
        return html`<${ReviewCard} item=${item} />`;
    }
    if (item.role === "goal") {
        return html`<${GoalCard} item=${item} />`;
    }
    if (item.role === "spawn") {
        return html`<${SpawnCard} item=${item} onAgent=${onAgent} />`;
    }

    if (item.role === "permitted") {
        return html`<${PermittedCard} item=${item} onCall=${onCall} />`;
    }

    if (item.role === "sent") {
        return html`<${SentCard} item=${item} onOpen=${onFile} onSave=${saverOf(session, id)} />`;
    }

    if (item.role === "command") {
        return html`<${CommandCard} item=${item} onOpen=${onCommand} />`;
    }

    if (item.role === "shell") {
        return html`<${ShellCommand} item=${item} />`;
    }
    if (item.role === "shellout") {
        return html`<${ShellOutput} item=${item} onOpen=${onShell} />`;
    }

    // A message the panel wrote on the person's behalf is drawn as what it
    // says. One that did not go out stays a bubble, since sending it again is
    // the bubble's, and so does one cut short: it is not the whole text.
    // What the panel told the session of an act whose own row is out of the
    // feed stands as the act's card where the last of its replies was, closed
    // as it is; the other replies, and those of an open act, draw nothing.
    if (item.actReply) {
        if (!item.actReplyCard || !act || actOpen(act)) return null;
        if (act.kind === "secret") return html`<${SecretCard} item=${act} record=${act} />`;
        if (isChain(act)) return html`<${ChainCard} item=${act} record=${act} />`;
        if (act.kind === "do") return html`<${RequestCard} item=${act} record=${act} />`;
        return null;
    }
    const saidByPanel = item.role === "me" ? panelSaid(item.text) : null;
    const panel = item.state !== "failed" && !item.cut ? saidByPanel : null;
    // The answer to a question codex asked without waiting is the card of the
    // round answered, as claude's answer is, standing where it was sent; on
    // its way it says so under the card, as a bubble does.
    if (panel && panel.kind === "asked") {
        const going = onTheWay(item.state);
        return html`
            <${AskedCard} item=${{ asked: panel.rows, status: panel.status, at: item.at }} />
            ${going && html`<div class="mstamp">${going}</div>`}
        `;
    }
    if (panel) {
        return html`<${PanelCard} said=${panel} item=${item} onBrief=${onBrief} />`;
    }

    const failed = item.state === "failed";
    const gone = item.state === "withdrawn";
    const mine = item.role === "me";
    // A message on its way says so where its stamp will be: the bubble keeps
    // its height when the transcript echoes it, and only the line under it
    // changes from the state to the time.
    const wait = onTheWay(item.state);
    const again = failed ? resend(item.from, item.error) : null;
    // The pictures the panel sent with a message stand over it, drawn the way
    // pasted ones are, and the other files it sent stand under it as files;
    // the lines of their paths leave its words.
    const sent = mine ? (item.shots || []) : [];
    const handed = mine ? (item.files || []) : [];
    const gallery = sent.length > 0 && handed.length > 0
        ? [...pictureFiles(sent, session, id, item.pos), ...handed] : undefined;
    const brought = sent.length > 0 || handed.length > 0;
    const whole = full.ready ? full.ready.text : null;
    const said = brought ? withoutSentPaths(whole ?? item.text, [...sent, ...handed]) : (whole ?? item.text);
    const placed = mine ? readPlaces(said) : null;
    // A local row may show attachment names while its actual message is empty.
    // Transcript rows carry the harness's image chips and saved file paths.
    const copied = mine ? bare(item.sent ?? said) : "";
    const save = saverOf(session, id);
    return html`
        ${sent.length > 0 && html`<${Shots} shots=${sent} session=${session} id=${id} pos=${item.pos} files=${gallery} onFile=${onFile} />`}
        ${(said || !brought || failed) && html`
            <div class=${`msg ${mine ? "me" : "ai"}${wait && !gone ? " queued" : ""}${failed ? " failed" : ""}${gone ? " withdrawn" : ""}`}
                 data-human=${mine && !saidByPanel ? "" : undefined}
                 onContextMenu=${menu && messageMenu(menu, writes, item, mine ? copied : String(said || ""), again)}>
                ${copied !== "" && html`<button class="cmdcopy msgcopy" type="button" aria-label="copy the message"
                                        data-md=${copied}>${Icon.copy()}</button>`}
                ${placed && html`<${PlaceCards} places=${placed.places} />`}
                ${placed ? render(placed.text, { breaks: mine, onRun: writes.onRun, links })
                    : render(said, { breaks: mine, onRun: writes.onRun, links })}
                ${!mine && html`<${FileAtts} files=${item.files} onOpen=${onFile} onSave=${save} />`}
                ${item.cut && html`<${CutNotice} item=${item} full=${full} kind="message" />`}
                ${failed && html`<p class="mwait crit">did not go out: ${item.error}</p>`}
                ${again && item.done && html`<${SendAgain} again=${again} onDone=${item.done} exec=${writes.exec} />`}
            </div>
        `}
        ${handed.length > 0 && html`<${HandedFiles} files=${handed} gallery=${gallery} onOpen=${onFile} onSave=${save} />`}
        ${mine && (wait || item.at) && html`<div class="mstamp">${wait || stampText(item.at)}</div>`}
    `;
}

// FeedRow is Row as a feed draws it: again only when what it is handed
// changes. The screen of a feed renders whenever the host reports, and a long
// conversation is hundreds of rows.
export const FeedRow = pure(Row);

// messageMenu is the handler that opens the menu of a bubble, md being the
// message as markdown: copied whole and, where a composer stands under the
// feed, quoted there the way a quote of a selection goes, and a message of
// the person's written again from its words; a message waiting in the queue
// is edited or taken back as its buttons do, and one that did not go out
// offers what its row offers. Nothing for a bubble with none of it.
function messageMenu(menu, writes, item, md, again) {
    const mine = item.role === "me";
    const failed = item.state === "failed";
    const queue = mine && (item.state === "queued" || item.state === "waiting") && writes.queueOf ? writes.queueOf(item) : null;
    const takes = queue && takesBack(item, queue.exec) ? { ...queue, row: item } : null;
    const second = again && item.done ? { again, onDone: item.done, exec: writes.exec } : null;
    if (!md && !takes && !second) return undefined;
    return menu(MessageMenu, {
        md, queue: takes, again: second,
        quote: !failed && md && writes.quote ? () => writes.quote(quoteOf(md)) : null,
        edit: mine && !failed && md && writes.edit ? () => writes.edit(md) : null,
    }, mine ? "your message" : "the answer");
}

// withoutSentPaths returns the words of a message without the lines naming the
// files the panel sent with it: the host puts the path of every file it saved
// on a line of its own.
function withoutSentPaths(text, files) {
    const drawn = new Set(files.map((file) => file.path));
    return String(text || "").split("\n").filter((line) => !drawn.has(line.trim())).join("\n").trim();
}

// SendAgain stands under a message a session refused because a screen of its
// own held the keyboard, and makes the second attempt (see useSendAgain).
function SendAgain({ again, onDone, exec }) {
    const { ready, why, going, fail, press } = useSendAgain(again, onDone, exec);
    return html`
        <div class="magain">
            <button class="btn" type="button" disabled=${going || !ready}
                    title=${ready ? "press Esc in the session and send this message again" : why}
                    onClick=${press}>${going ? "sending again…" : "Esc and send again"}</button>
            ${fail && html`<p class="mwait crit">${fail}</p>`}
        </div>
    `;
}

// onTheWay names the state of a message that has not reached the transcript yet.
function onTheWay(state) {
    if (state === "sending") return html`<span class="mclock">${Icon.clock()}</span> going out`;
    if (state === "queued") return "queued";
    if (state === "answered") return "went as the answer";
    if (state === "waiting") return "queued · goes out in a moment";
    if (state === "held") return "will go out when the session is free";
    if (state === "withdrawn") return "taken back — the session did not read it";
    return null;
}

// What a letter is: a session next door, an agent of this one, a hook of the
// session speaking at the end of a turn, an alarm of the session waking it up,
// an alarm or an observer the session asked the panel for, a panel instruction,
// or the task of a thread of codex another drives. All arrive among the prompts, most
// wrapped in a preamble nobody reads twice, so all are drawn the same way — a
// card of the build of the files sent to the person: who and when on its
// head, the first lines of the letter, and the rest opened by a row under
// them. A letter between
// sessions and a letter of an agent are headed alike, from agent and to agent,
// as the harness marks both: which of the two it is the feed cannot always
// tell.
const MAIL_KINDS = {
    session: "session", agent: "agent", hook: "hook", wake: "wake", task: "task", alarm: "alarm", observer: "observer",
    panel: "panel",
};

const MAIL_WHO = { session: "agent", agent: "agent", hook: "stop hook" };

// The session's own alarm and one the panel keeps for it are headed alike:
// both are a moment the session set to come back at, whichever of the two rang.
const MAIL_LABEL = {
    agent: ["from agent", "to agent"],
    session: ["from agent", "to agent"],
    hook: ["stop hook", "stop hook"],
    wake: ["alarm", "alarm"],
    task: ["task", "task"],
    alarm: ["alarm", "alarm"],
    observer: ["observer", "observer"],
    panel: ["panel", "panel"],
};

const MAIL_ICONS = {
    session: Icon.envelope, agent: Icon.envelope, hook: Icon.hook, wake: Icon.clock, task: Icon.robot,
    alarm: Icon.clock, observer: Icon.eye, panel: Icon.artifact,
};

// What the row under a letter calls it: a wake-up is the prompt the session
// set itself, a task what a thread was given, not a letter anyone wrote.
const MAIL_WORD = {
    session: "letter", agent: "letter", hook: "letter", wake: "prompt", task: "task", alarm: "letter", observer: "letter",
    panel: "message",
};

// A letter sent is drawn when it is sent, and whether it reached anyone comes
// later, from claude's answer: one that reached nobody says so on its head and
// gives claude's reason once opened. A letter copied by its head is copied by
// its menu as well.
function PauseCard({ item }) {
    const links = useContext(LinkContext);
    // A pause with no end has no moment for its envelope, and its sender says
    // what it is.
    const open = item.source === "panel" && item.from === "pause with no end";
    const paused = open || (item.source === "panel" && item.from === "pause");
    const title = open ? "Pause with no end"
        : paused ? `Pause${item.until ? ` ${pauseEnd(item.until, { full: true })}` : " requested"}`
        : item.source === "alarm" ? "Pause over" : "Pause lifted";
    return html`<div class="sent pausecard">
        <div class="senthead"><span class="sentico">${paused ? Icon.pause() : Icon.play()}</span>
            <span class="sentlabel">${title}</span>${item.at && html`<span class="sentat">${stampText(item.at)}</span>`}</div>
        <details><summary>The instruction</summary><div class="sentcap">${render(item.text, { links })}</div></details>
    </div>`;
}

function ClaimMark({ item, record, onWithdraw }) {
    useTick();
    const sending = useRef(false);
    const [busy, setBusy] = useState(false);
    const open = record?.state === "open";
    const overdue = open ? overdueMinutes(record) : null;
    const outcome = record?.outcome || record?.answer?.outcome;
    const status = record?.state === "answered" ? outcome === "done" ? "done" : "answered"
        : record?.state === "declined" ? "can't" : record?.state === "withdrawn" ? "withdrawn" : "";
    const due = record?.due ? `due ${alarmTime(Date.parse(record.due))}` : "no due";
    const text = ["claim", record?.expects || record?.body?.expects || item.expects,
        record && due, status || (overdue !== null ? `overdue ${overdue}m` : "")].filter(Boolean).join(" · ");
    const withdraw = async () => {
        if (sending.current) return;
        sending.current = true; setBusy(true);
        try { await onWithdraw(record); } finally { sending.current = false; setBusy(false); }
    };
    return html`<span class="claimmark" data-claim=${item.claim}>${text}</span>
        ${open && item.dir === "out" && !record.incoming && onWithdraw && html`
            <button class="claimwithdraw" type="button" disabled=${busy} onClick=${withdraw}>Withdraw</button>`}`;
}

function Letter({ item, record, onWithdraw }) {
    const menu = useMenu();
    const writes = useContext(FeedWrites) || {};
    const links = useContext(LinkContext);
    const [open, setOpen] = useState(false);
    const cap = useRef(null);
    const [clamped, setClamped] = useState(false);
    const kind = MAIL_KINDS[item.source] || "agent";
    const out = item.dir === "out";
    const lost = out && item.undelivered;
    const text = dedent(item.text);
    const lead = leadOf(text);
    // A letter of one long paragraph has nothing after its lead and still
    // more than the lines the card shows closed.
    useLayoutEffect(() => {
        const el = cap.current;
        if (el && !open) setClamped(el.scrollHeight > el.clientHeight + 1);
    }, [text, open]);
    // A letter that went nowhere always opens: its reason is inside.
    const more = text.trim() !== lead.trim() || clamped || Boolean(lost);
    const peer = item.re && (record?.incoming ? record.session : record?.peer);
    const who = kind === "hook" || kind === "wake" || kind === "task" ? "" : (item.whoName || item.from || peer || MAIL_WHO[kind]);
    const word = MAIL_WORD[kind];
    const copies = item.role === "mail" && Boolean(item.text && item.text.trim());
    const isChildQuestion = item.source === "panel" && item.from === "question" && Boolean(item.session);
    const whoNode = !who ? null
        : isChildQuestion ? html`question · <${SessionRef} name=${item.session} />`
        : kind === "session" ? html`<${SessionRef} name=${who} />`
        : who;
    return html`
        <div class=${`sent mletter k-${kind}${out ? " out" : ""}${open ? " open" : ""}`}
             onContextMenu=${menu && copies && menu(LetterMenu, { text: item.text }, "the letter")}>
            <div class="senthead">
                <span class="sentico">${MAIL_ICONS[kind]()}</span>
                <span class="sentlabel">${MAIL_LABEL[kind][out ? 1 : 0]}</span>
                ${item.claim && html`<${ClaimMark} item=${item} record=${record} onWithdraw=${onWithdraw} />`}
                ${lost && html`<span class="mletterlost" title=${item.undelivered}>not delivered</span>`}
                ${copies && html`
                    <button class="cmdcopy msgcopy" type="button" aria-label="copy the letter"
                            data-md=${item.text}>${Icon.copy()}</button>`}
                ${item.at && html`<span class="sentat">${stampText(item.at)}</span>`}
            </div>
            ${item.re && html`<div class="claimreply">re: ${record?.title || item.re} · ${item.outcome || "reply"}</div>`}
            ${whoNode && html`<div class="mletterwho" title=${item.from || ""}>${whoNode}</div>`}
            ${open && lost && html`<p class="hint warn mletterwhy">${item.undelivered}</p>`}
            <div class=${`sentcap mletterbody${open ? "" : " closed"}`} ref=${cap}>${render(open ? text : lead, { onRun: writes.onRun, links })}</div>
            ${open && item.cut && html`<p class="hint warn">The ${word} is longer than shown — cut.</p>`}
            ${more && html`
                <div class="mflist">
                    <button class="mfile mlettermore" type="button" onClick=${() => setOpen(!open)}
                            aria-expanded=${open ? "true" : "false"}>
                        <span class="mfico">${open ? Icon.close() : Icon.file()}</span>
                        <span class="mfname">${open ? `Fold the ${word}` : lost ? "Why it was not delivered" : `The whole ${word}`}</span>
                        <span class="mfsize">${sizeOf(text)}</span>
                    </button>
                </div>
            `}
        </div>
    `;
}

// A message the panel wrote into the session on the person's behalf: the
// secret a notepad saved, the answers to a brief or request, a reading of the branch.
// It stands where the message stands and on the person's side, in the tone of
// their bubble, and says what the message says rather than the sentence the
// session read; the sentence is one row away, word for word. The head names
// the kind, the gist is under it, and what there is more opens on a row.
const PANEL_CARDS = {
    secret: { icon: Icon.key, label: "secret saved", Gist: SecretGist },
    request: { icon: Icon.list, label: "request answered", Gist: RequestGist },
    brief: {
        icon: Icon.plan, label: "brief answers", Gist: BriefGist, Body: BriefAnswers,
        more: "The answers", fold: "Fold the answers", count: (said) => said.rows.length,
    },
    reading: {
        icon: Icon.files, label: "notes on the branch", Gist: ReadingGist, Body: ReadingNotes,
        more: "The notes", fold: "Fold the notes", count: (said) => said.notes,
    },
};

function PanelCard({ said, item, onBrief }) {
    const card = PANEL_CARDS[said.kind];
    const [body, setBody] = useState(false);
    const [raw, setRaw] = useState(false);
    // A message on its way says so under the card, where a bubble says it.
    const wait = onTheWay(item.state);
    const gone = item.state === "withdrawn";
    // The notes of a reading are fetched by the name of its file; a file
    // named otherwise leaves the card its path alone.
    const opens = Boolean(card.Body) && !said.dismissed && (said.kind !== "reading" || said.id !== "");
    return html`
        <div class=${`sent pnm k-${said.kind}${wait && !gone ? " queued" : ""}${gone ? " withdrawn" : ""}`}>
            <div class="senthead">
                <span class="sentico">${card.icon()}</span>
                <span class="sentlabel">${said.declined ? "secret declined" : said.dismissed ? "brief dismissed" : card.label}</span>
                ${item.at && html`<span class="sentat">${stampText(item.at)}</span>`}
            </div>
            <${card.Gist} said=${said} />
            ${opens && body && html`<${card.Body} said=${said} />`}
            ${raw && html`<pre class="pnmraw">${item.text}</pre>`}
            <div class="mflist">
                ${opens && html`
                    <${Unfold} open=${body} onToggle=${() => setBody(!body)}
                               more=${card.more} fold=${card.fold} count=${card.count(said)} />
                `}
                <${Unfold} open=${raw} onToggle=${() => setRaw(!raw)}
                           more="What the session got" fold="Fold the text" count=${sizeOf(item.text)} />
                ${said.kind === "brief" && !said.dismissed && onBrief && html`
                    <button class="mfile pnmgo" type="button" onClick=${() => onBrief(said.id)}>
                        <span class="mfico">${Icon.file()}</span>
                        <span class="mfname">Open the brief</span>
                        <span class="crgo">${Icon.chevron()}</span>
                    </button>
                `}
            </div>
        </div>
        ${wait && html`<div class="mstamp">${wait}</div>`}
    `;
}

// Unfold is the row that opens a part of a card and folds it back.
function Unfold({ open, onToggle, more, fold, count }) {
    return html`
        <button class="mfile pnmmore" type="button" aria-expanded=${open ? "true" : "false"} onClick=${onToggle}>
            <span class="mfico">${open ? Icon.close() : Icon.list()}</span>
            <span class="mfname">${open ? fold : more}</span>
            <span class="mfsize">${count}</span>
        </button>
    `;
}

// PathText is a path that breaks after a slash and never inside a name: only
// a name longer than the line breaks where it has to.
function PathText({ path }) {
    const parts = path.split("/").map((part, i, all) => (i < all.length - 1 ? `${part}/` : part)).filter(Boolean);
    return html`<span class="pnmpath">${parts.map((part, i) => html`<span key=${i}>${part}</span>`)}</span>`;
}

// SecretGist is the file the notepad became: its name, the variables it sets
// with the empty ones marked, its size and where it lies. A value never is.
function SecretGist({ said }) {
    if (said.declined) return html`<div class="pnmtitle">${`You won't give the secret “${said.name}”`}</div>
        ${said.note && html`<div class="pnmnote">${said.note}</div>`}`;
    const empty = new Set(said.empty);
    return html`
        <div class="pnmtitle pnmcode">${said.name}</div>
        ${said.keys.length > 0 && html`
            <div class="pnmkeys">
                ${said.keys.map((key) => (empty.has(key)
                    ? html`<span class="pnmkey empty" key=${key}>${key}<small>empty</small></span>`
                    : html`<span class="pnmkey" key=${key}>${key}</span>`))}
            </div>
        `}
        <div class="pnmmeta">
            <span>${`${said.lines} ${plural(said.lines, "line", "lines")} · 0600`}</span>
            <${PathText} path=${said.dir} />
        </div>
    `;
}

// RequestGist keeps the answer and note beside the title; the id belongs to
// the text the session got, under its fold.
function RequestGist({ said }) {
    return html`
        <div class="pnmtitle">${`You answered the request “${said.title}”: ${said.answer}`}</div>
        ${said.note && html`<div class="pnmnote">${said.note}</div>`}
    `;
}

// BriefGist is the brief and how much of it was answered.
function BriefGist({ said }) {
    if (said.dismissed) return html`<div class="pnmtitle">${`You dismissed the brief “${said.title}”`}</div>
        ${said.note && html`<div class="pnmnote">${said.note}</div>`}`;
    if (said.decisions) return html`<div class="pnmtitle">${said.title}</div>
        <div class="bdecided">decided: ${said.rows.flatMap((row) => row.picks.map((pick) => pick.label)).join(", ")}</div>
        <div class="pnmmeta">${said.answered} of ${said.total} decided</div>
        ${said.note && html`<div class="pnmnote">${said.note}</div>`}`;
    const rest = [
        said.skipped > 0 && `${said.skipped} skipped`,
        said.none > 0 && `${said.none} without an answer`,
    ].filter(Boolean).join(" · ");
    const share = said.total > 0 ? Math.round((said.answered / said.total) * 100) : 0;
    return html`
        <div class="pnmtitle">${said.title}</div>
        <div class="pnmmeta">
            <b>${`Answered ${said.answered} of ${said.total}`}</b>
            ${rest && html`<span>${rest}</span>`}
        </div>
        <div class="pnmbar" aria-hidden="true"><i style=${`width: ${share}%`}></i></div>
    `;
}

// BriefAnswers is a row a question of the brief, by its number, with what was
// picked or what stands for no answer, and the note under it.
function BriefAnswers({ said }) {
    return html`<${AnswerRows} rows=${said.rows.map((row) => ({
        title: `${row.n} · ${row.title}`,
        answers: row.picks.map((p) => p.key ? `${p.key} · ${p.label}` : p.label),
        open: row.skipped ? "Skipped" : row.none ? "No answer" : "",
        note: row.note,
    }))} />`;
}

// ReadingGist is the count of the notes and the file they were written to.
function ReadingGist({ said }) {
    return html`
        <div class="pnmtitle">${`${said.notes} ${plural(said.notes, "note", "notes")} on the lines of the branch`}</div>
        <div class="pnmmeta"><${PathText} path=${said.path} /></div>
    `;
}

// ReadingNotes are the notes as the panel keeps them: the message carries the
// file and the count, and the notes come back by the name of the file.
function ReadingNotes({ said }) {
    const [got, setGot] = useState({ kind: "loading", notes: [], error: "" });
    useEffect(() => {
        let alive = true;
        reading(said.id)
            .then((r) => alive && setGot({ kind: "ready", notes: r.notes || [], error: "" }))
            .catch((e) => alive && setGot({ kind: "failed", notes: [], error: String((e && e.message) || e) }));
        return () => { alive = false; };
    }, [said.id]);
    if (got.kind === "loading") return html`<p class="hint">Reading the notes…</p>`;
    if (got.kind === "failed") return html`<p class="hint crit">${got.error}</p>`;
    if (!got.notes.length) {
        return html`<p class="hint">The panel keeps no notes of this reading: they are in the file.</p>`;
    }
    return html`
        <div class="mflist">
            ${got.notes.map((note, n) => html`
                <div class="mfile askedrow pnmrow" key=${note.id || n}>
                    <span class="mftag" title=${note.path}>${`${String(note.path || "").split("/").pop()}:${note.line}`}</span>
                    ${note.quote && html`<span class="pnmquote">${note.quote.trim()}</span>`}
                    <span class="askeda">${note.text}</span>
                </div>
            `)}
        </div>
    `;
}

// The tone of a background task by how it ended, and its mark: a tick for one
// that did its work, a cross for one that did not.
const DONE_TONES = { completed: "ok", failed: "crit", killed: "faint", stopped: "faint" };
const doneMark = (status) => (status === "completed" ? "✓" : "✗");

// doneName is what a finished task was called: the name in the quotes of
// claude's sentence about it, or the sentence when it has none.
function doneName(summary) {
    const quoted = /"(.+)"/.exec(summary || "");
    return quoted ? quoted[1] : (summary || "a background task");
}

// isAgent tells an agent done from a command done: an agent reports what it
// spent, and claude names it so.
function isAgent(item) {
    return item.tokens > 0 || /^Agent\b/.test(item.summary || "");
}

// doneExit is the exit code a command ended with, when it is not a clean one.
function doneExit(summary) {
    const code = /exit code (\d+)/.exec(summary || "");
    return code && code[1] !== "0" ? `exit ${code[1]}` : "";
}

// The words a head names tasks by, one of a kind and several.
const TASK_NOUNS = {
    agent: ["agent", "agents"],
    command: ["command", "commands"],
    monitor: ["monitor", "monitors"],
    other: ["task", "tasks"],
};

// How a task ended, in the word of the head. A monitor watches until its
// source runs dry: it ends rather than finishes.
const TASK_ENDS = { completed: "finished", failed: "failed", killed: "stopped", stopped: "stopped" };

function endWord(kind, status) {
    if (kind === "monitor" && status === "completed") return "ended";
    return TASK_ENDS[status] || "ended";
}

const TASK_ICONS = { agent: Icon.robot, command: Icon.terminal, monitor: Icon.monitor, other: Icon.tools };

// taskKind is what ran in the background: claude names an agent, a command
// and a monitor in the first word of its sentence about them.
function taskKind(item) {
    const said = item.summary || "";
    if (isAgent(item)) return "agent";
    if (/^Monitor\b/.test(said)) return "monitor";
    if (/^Background command\b/.test(said)) return "command";
    return "other";
}

// kindsOf counts the tasks of a card by kind, in the order their rows stand.
function kindsOf(list) {
    const kinds = new Map();
    for (const item of list) {
        const kind = taskKind(item);
        kinds.set(kind, (kinds.get(kind) || 0) + 1);
    }
    return kinds;
}

// taskHead names what ended. Tasks of one kind are named by it, counted when
// there are several, with how they ended: the one ending they share, or
// "ended" when they ended apart. Tasks of several kinds are the kinds counted
// alone — the marks of the rows say how each ended, and a phone has no room
// on the head for more beside the time. A head that still does not fit wraps
// between the kinds, never between a number and its kind.
function taskHead(list, kinds) {
    if (kinds.size > 1) {
        return [...kinds].map(([kind, n]) => `${n}\u00a0${TASK_NOUNS[kind][n > 1 ? 1 : 0]}`).join(", ");
    }
    const [kind] = kinds.keys();
    const alike = list.every((t) => t.status === list[0].status);
    const verb = alike ? endWord(kind, list[0].status) : "ended";
    return list.length > 1 ? `${list.length} ${TASK_NOUNS[kind][1]} ${verb}` : `${TASK_NOUNS[kind][0]} ${verb}`;
}

// TaskCard is the background tasks that ended side by side: the head names
// what ended, a row per task marks how it ended and says what it was and
// what it took. A task that names itself opens what it left behind: an agent
// its conversation, a command its output.
function TaskCard({ list, onTask }) {
    const kinds = kindsOf(list);
    const [kind] = kinds.keys();
    const failed = list.some((t) => t.status === "failed");
    const icon = kinds.size > 1 ? Icon.list() : TASK_ICONS[kind]();
    const at = list[list.length - 1].at;
    return html`
        <div class=${`sent mtasks${failed ? " failed" : ""}`}>
            <div class="senthead">
                <span class="sentico">${icon}</span>
                <span class="sentlabel">${taskHead(list, kinds)}</span>
                ${at && html`<span class="sentat">${stampText(at)}</span>`}
            </div>
            <div class="mflist">
                ${list.map((item) => {
                    const aside = [
                        item.ms > 0 && stopwatch(item.ms / 1000),
                        item.tokens > 0 && `${shortTokens(item.tokens)} ${tokenWord(item.tokens)}`,
                        doneExit(item.summary),
                    ].filter(Boolean).join(" · ");
                    const name = doneName(item.summary);
                    const said = item.summary || "a background task ended";
                    const body = html`
                        <span class="mftag">${doneMark(item.status)}</span>
                        <span class="mfname">
                            ${name}
                            ${aside && html`<span class="mfnote">${aside}</span>`}
                        </span>
                    `;
                    const cls = `mfile tagged mtask s-${DONE_TONES[item.status] || "faint"}`;
                    if (item.task && onTask) {
                        return html`
                            <button class=${cls} type="button" key=${item.pos} aria-label=${`${said} — open`}
                                    onClick=${() => onTask({ id: item.task, name, agent: isAgent(item) })}>
                                ${body}<span class="crgo">${Icon.chevron()}</span>
                            </button>
                        `;
                    }
                    return html`<div class=${cls} key=${item.pos} role="note" aria-label=${said}>${body}</div>`;
                })}
            </div>
        </div>
    `;
}

// Line is a warning of claude or the recap after an absence: a line of its
// own, its dot saying how loud it is.
function Line({ item }) {
    return html`
        <div class=${`mside s-${item.level || "info"}`}>
            <span class="msidedot" aria-hidden="true"></span>
            <span class="msidetext">
                ${item.from && html`<b class="msidefrom">${item.from}</b>`}${item.text}
            </span>
        </div>
    `;
}

const ROUND_NAMES = {
    rejected: "rejected",
    afk: "nobody answered",
    failed: "the call never happened",
    // A question codex asked without waiting that a message answered in its
    // own words, and one no message has answered.
    said: "answered in a message",
    open: "not answered",
};

// AskedCard is a round of questions the person answered: the head says what it
// was and when, and the rows are those of the summary it was sent from.
function AskedCard({ item }) {
    const rows = item.asked || [];
    const note = ROUND_NAMES[item.status];
    return html`
        <div class=${`sent asked${item.status ? " off" : ""}`}>
            <div class="senthead">
                <span class="sentico">${Icon.ask()}</span>
                <span class="sentlabel">${rows.length > 1 ? "questions" : "question"}</span>
                ${note && html`<span class="askedwhy">${note}</span>`}
                ${item.at && html`<span class="sentat">${stampText(item.at)}</span>`}
            </div>
            <${AnswerRows} rows=${rows.map((row) => ({
                header: row.header, title: row.text, answers: row.answer, note: row.note,
                open: item.status ? "" : "Skipped",
            }))} />
        </div>
    `;
}

// permitAnswer says what a person answered, in the words of the dialog they
// answered in.
function permitAnswer(row) {
    if (row.decision === "deny") return "Denied";
    return row.lasting ? "Allowed, not asked again" : "Allowed";
}

// PermittedCard is what a person answered to the permissions of the calls
// above it: the transcript has the calls and nothing of the question. It is
// drawn as a round of questions is, the tool as the tag of its row, and the
// tag takes the tone of the answer, as the tag of a task done takes the tone
// of its end. The row has one capped line of the call, so a press on it opens
// the whole call; a row whose call was not read says no place and opens nothing.
function PermittedCard({ item, onCall }) {
    const rows = item.rows || [];
    return html`
        <div class="sent asked permitted">
            <div class="senthead">
                <span class="sentico">${Icon.hand()}</span>
                <span class="sentlabel">${rows.length > 1 ? "permissions" : "permission"}</span>
                ${item.at && html`<span class="sentat">${stampText(item.at)}</span>`}
            </div>
            <div class="mflist">
                ${rows.map((row, n) => {
                    const denied = row.decision === "deny";
                    const cls = `mfile askedrow s-${denied ? "crit" : "ok"}`;
                    const body = html`
                        <span class="mftag">${row.tool}</span>
                        ${row.subject && html`<code class="askedsubj">${row.subject}</code>`}
                        <span class=${`askeda${denied ? " denied" : ""}`}>${permitAnswer(row)}</span>
                    `;
                    if (!onCall || row.pos == null) return html`<div class=${cls} key=${n}>${body}</div>`;
                    return html`
                        <button class=${`${cls} opens`} type="button" key=${n} onClick=${() => onCall(row)}>
                            ${body}<span class="crgo">${Icon.chevron()}</span>
                        </button>
                    `;
                })}
            </div>
        </div>
    `;
}

// PageCard is a page the session published, a card of the build of the files
// sent to the person: the head says a page went out, or that one already out
// was published again, and the page is the row on the plate that opens it —
// the same row the shelf of pages lists it by.
function PageCard({ item, copy, onOpen }) {
    return html`
        <div class="sent mpage">
            <div class="senthead">
                <span class="sentico">${Icon.artifact()}</span>
                <span class="sentlabel">${item.again ? "page updated" : "page"}</span>
                ${item.at && html`<span class="sentat">${stampText(item.at)}</span>`}
            </div>
            <div class="mflist">
                <${ArtifactCard} item=${item} copy=${copy} onOpen=${onOpen} />
            </div>
        </div>
    `;
}

// BriefDoc is a brief the session published: the head says so, and the
// document is the row on the plate that opens it, as the shelf of briefs has
// it — with the mark of the shelf, so a brief whose answers went out says sent
// here as well.
function BriefDoc({ item, card, onOpen }) {
    const decisions = card?.decisions || item.decisions;
    if (decisions) return html`<div class=${`actmark briefmark${card?.sent || card?.gone ? " done" : " open"}`} data-act=${item.id}>
        <button type="button" class="actmarker" disabled=${!onOpen || card?.gone} onClick=${() => onOpen && onOpen(item.id)}>
            ${Icon.plan()}<span class="actkind">BRIEF</span><span class="acttitle">${item.title}</span>
            <small>${decisions} decisions · ${card?.gone ? briefState(card).word : card?.sent ? "sent" : onOpen ? "yours · below" : "answered on its machine"}</small>
        </button>
    </div>`;
    const row = card ? { ...item, mark: briefState(card) } : item;
    return html`
        <div class="sent mbrief">
            <div class="senthead">
                <span class="sentico">${Icon.plan()}</span>
                <span class="sentlabel">brief</span>
                ${item.at && html`<span class="sentat">${stampText(item.at)}</span>`}
            </div>
            <div class="mflist">
                <${BriefCard} item=${row} onOpen=${card?.gone ? null : onOpen} named=${false} />
            </div>
        </div>
    `;
}

// SecretCard is a secret a session asked for: what it wants, the name of the
// file it will get, and the button that opens the notepad. The act of a
// secret asked through the panel says on the head where it stands, and once
// saved, when and the file it went to; a refused one gives the person's
// reason. Without an act read, the card says when once the host holds a file
// of that name written after the question. The text itself is never on the
// card, not even the template.
function SecretCard({ item, record, shelf, onOpen }) {
    const open = !record || actOpen(record);
    const saved = record ? record.state === "answered" && { at: record.answered, path: record.answer?.path }
        : savedAfter(shelf, item);
    return html`
        <div class="sent msecret" data-act=${item.id}>
            <div class="senthead">
                <span class="sentico">${Icon.key()}</span>
                <span class="sentlabel">${record ? `secret · ${actState(record)}` : "secret"}</span>
                ${item.at && html`<span class="sentat">${stampText(item.at)}</span>`}
            </div>
            <div class="mflist">
                <div class="artifact skcard">
                    <span class="arbody">
                        <span class="artitle">${record?.title || item.title}</span>
                        <span class="armeta">
                            <span>${item.name}</span>
                            ${saved?.at && html`<span class="sksaved">saved ${stampText(saved.at)}</span>`}
                        </span>
                        ${saved?.path && html`<span class="armeta"><${PathText} path=${saved.path} /></span>`}
                        ${record?.state === "declined" && record.note && html`<span class="pnmnote">${record.note}</span>`}
                    </span>
                    ${open && onOpen && html`
                        <button class="btn primary skfill" type="button" onClick=${() => onOpen(item)}>Fill in</button>
                    `}
                </div>
            </div>
        </div>
    `;
}

// CallCard is a call of the person the session made through the panel: the
// line their phone got, under a head that says the session called. A call the
// tool refused reached nobody, and says so on its head and why under the line.
function CallCard({ item }) {
    const lost = item.undelivered;
    return html`
        <div class=${`sent mcall${lost ? " lost" : ""}`}>
            <div class="senthead">
                <span class="sentico">${Icon.alerts()}</span>
                <span class="sentlabel">${lost ? "not called" : "called you"}</span>
                ${item.at && html`<span class="sentat">${stampText(item.at)}</span>`}
            </div>
            <div class="sentcap mcallline">${item.text}</div>
            ${lost && html`<p class="hint warn mcallwhy">${lost}</p>`}
        </div>
    `;
}

// ArtifactCard renders a published artifact as the row that opens it: on the
// plate of its card in the feed and on the shelf of pages.
//
// A page goes out into the account its session works under, and the reader of
// the panel is signed into one account at a time. Where the panel kept a copy
// the card opens that, here, for anyone who can see the panel; the address it
// was published at stays available to whoever matches the account.
export function ArtifactCard({ item, copy, onOpen, onSeen }) {
    const body = html`
        <span class="arico">${item.icon || "📄"}</span>
        <span class="arbody">
            <span class="artitle">${item.again && item.label ? item.label : item.title}</span>
            ${(item.again ? item.note : item.desc) && html`
                <span class="ardesc">${item.again ? item.note : item.desc}</span>
            `}
            <span class="armeta">
                <span>${item.file}</span>
                ${item.count > 1 && html`
                    <span>${item.count} ${plural(item.count, "version", "versions")}</span>
                `}
            </span>
        </span>
        ${(copy || item.url) && html`<span class="crgo">${Icon.chevron()}</span>`}
    `;
    // Opened is opened, whether the page was read here or followed out to the
    // account it was published into: the count is of what the reader has not
    // looked at, not of what they looked at in one particular way.
    const seen = () => { if (onSeen) onSeen(); };
    if (copy && onOpen) {
        return html`
            <button type="button" class="artifact arhere"
                    onClick=${() => { seen(); onOpen(copy); }}>${body}</button>
        `;
    }
    if (!item.url) return html`<div class="artifact dead">${body}</div>`;
    return html`
        <a class="artifact" href=${item.url} target="_blank" rel="noopener noreferrer"
           onClick=${seen}>${body}</a>
    `;
}

// BriefCard renders a brief the session published: a document that waits for
// the person rather than a message they read in passing. On the plate of its
// card in the feed the head already names it a brief, and the row drops the
// word (named false).
export function BriefCard({ item, onOpen, named = true }) {
    const count = item.decisions || item.questions;
    const asks = count > 0;
    // A card listed after the document was answered says where it stands, not
    // only how much it asked: "5 of 5" and "sent" are different states, and a
    // row that says neither sends the reader in to find out.
    const mark = item.mark;
    const body = html`
        <span class="brico">${Icon.file()}</span>
        <span class="arbody">
            <span class="artitle">${item.title}</span>
            ${item.eyebrow && html`<span class="ardesc">${item.eyebrow}</span>`}
            <span class="armeta">
                ${named && html`<span class="arnew">brief</span>`}
                <span>${asks
                    ? item.decisions ? `${count} decisions` : `${count} ${plural(count, "question", "questions")}`
                    : "nothing to answer"}</span>
                ${mark && mark.word && html`
                    <span class=${`brstate is-${mark.tone}`}>${mark.word}</span>
                `}
            </span>
        </span>
        ${onOpen && html`<span class="crgo">${Icon.chevron()}</span>`}
    `;
    if (!onOpen) return html`<div class="artifact arbrief dead">${body}</div>`;
    return html`
        <button type="button" class="artifact arbrief" onClick=${() => onOpen(item.id)}>${body}</button>
    `;
}
