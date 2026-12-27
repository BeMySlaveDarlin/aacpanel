// The shelf: briefs the sessions have published, newest first.
import { useEffect, useMemo, useState } from "preact/hooks";

import { html } from "../html.js";
import { Brief } from "./brief.js";
import { UNTOLD, dismiss, drop, shelf, state } from "../data/briefs.js";
import { useToast } from "../ui/toasts.js";
import { BackHead } from "../ui/back.js";

function when(at) {
    if (!at) return "";
    const t = new Date(at);
    if (Number.isNaN(t.getTime())) return "";
    const today = new Date();
    const sameDay = t.toDateString() === today.toDateString();
    return sameDay
        ? t.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })
        : t.toLocaleDateString(undefined, { day: "2-digit", month: "short" });
}

// from says who wrote the document: the session by name while it is running,
// and the directory it worked in once it is gone. A brief is answered days
// later, so the second case is the usual one.
function from(card, snapshot) {
    const list = (snapshot && snapshot.sessions) || [];
    const live = list.find((s) => s && s.sessionId === card.sessionId);
    if (live) return { name: live.session, live: true };
    const cwd = card.cwd || "";
    const tail = cwd.split("/").filter(Boolean).pop();
    return { name: tail || "a session that has ended", live: false };
}

// A card is a button that opens the document, so the way to remove one sits
// beside it rather than inside it: a button within a button is a tap that lands
// on whichever the browser feels like. It asks before it does anything — the
// first press turns it into the question. A brief still to be decided is
// dismissed, so its session hears of it; one sent, or in a form nobody can
// answer, is only removed.
const leaves = (card) => (card.sent || !card.decisions ? "remove" : "dismiss");

function Card({ card, snapshot, onOpen, onDrop, asking, onAsk }) {
    const mark = state(card);
    const who = from(card, snapshot);
    return html`
      <div class="bcard-row">
        <button type="button" class=${`bcard is-${mark.tone}`} onClick=${() => onOpen(card.id)}>
            <span class="bcard-t">${card.title}</span>
            <span class="bcard-meta">
                <span class=${who.live ? "bcard-live" : ""}>${who.name}</span>
                ${when(card.at) && html`<span class="bcard-at">${when(card.at)}</span>`}
            </span>
            <span class="bcard-state">${mark.word}</span>
            <span class="bcard-bar" aria-hidden="true">
                <i style=${`width:${Math.round(mark.share * 100)}%`}></i>
            </span>
        </button>
        <button
            type="button"
            class=${`bcard-x${asking ? " asking" : ""}`}
            aria-label=${`${leaves(card)} ${card.title}${asking ? "?" : ""}`}
            onClick=${() => (asking ? onDrop(card) : onAsk(card.id))}
        >${asking ? `${leaves(card)}?` : "×"}</button>
      </div>
    `;
}

export function Briefs({ snapshot, exec, onSession, open, onOpen, onLeave, onBack }) {
    const [cards, setCards] = useState(null);
    // Which card is being asked about, so only one question stands at a time.
    const [asking, setAsking] = useState("");
    const toast = useToast();
    const [error, setError] = useState("");


    // A card in the feed of a session opens the document it names. Coming back
    // from that document leaves the shelf, which is where the person would
    // have been had they walked in through the menu.
    // Which document is open lives in the shell, not here: the back gesture is
    // claimed once, by the page, and the page has to know what is on it to
    // decide what the gesture takes off.

    useEffect(() => {
        if (open) return undefined;
        let gone = false;
        shelf()
            .then((rows) => { if (!gone) { setCards(rows); setError(""); } })
            .catch((e) => { if (!gone) setError(String(e.message || e)); });
        return () => { gone = true; };
    }, [open]);

    // What the shelf is asking of the person, counted once for the head.
    const sums = useMemo(() => {
        const rows = cards || [];
        let waiting = 0;
        let ready = 0;
        for (const card of rows) {
            if (card.sent) continue;
            const total = card.decisions;
            if (total && card.answered >= total) ready++;
            else waiting++;
        }
        return { all: rows.length, waiting, ready };
    }, [cards]);

    if (open) {
        return html`<${Brief} id=${open} snapshot=${snapshot} exec=${exec}
            onBack=${onLeave || (() => onOpen(null))}
            onSession=${onSession} />`;
    }

    const say = !cards
        ? "opening…"
        : error
        ? error
        : sums.ready && sums.waiting
        ? `${sums.ready} ready to send · ${sums.waiting} still open`
        : sums.ready
        ? `${sums.ready} ready to send`
        : sums.waiting
        ? `${sums.waiting} waiting for an answer`
        : sums.all
        ? "all answered and sent"
        : "nothing waiting";

    return html`
        <div class="bshelf">
            ${onBack
                ? html`
                    <${BackHead} onBack=${onBack} label="back">
                        <h2>Briefs</h2>
                        <span class=${`where bshelf-s${error ? " crit" : ""}`}>${say}</span>
                    <//>`
                : html`
                    <header class="bshelf-h">
                        <h2>Briefs</h2>
                        <span class=${`bshelf-s${error ? " crit" : ""}`}>${say}</span>
                    </header>`}

            ${cards && !cards.length && !error && html`
                <p class="bshelf-none">
                    A session publishes one when what it has to ask does not fit a
                    question in the conversation: several questions at once, or an option
                    that takes a paragraph to explain.
                </p>
            `}

            ${cards && cards.length > 0 && html`
                <div class="bcards">
                    ${cards.map((card) => html`
                        <${Card} key=${card.id} card=${card} snapshot=${snapshot} onOpen=${onOpen}
                                 asking=${asking === card.id} onAsk=${setAsking}
                                 onDrop=${async (gone) => {
                                     setAsking("");
                                     try {
                                         const reply = await (leaves(gone) === "remove" ? drop : dismiss)(gone.id);
                                         if (reply.told === false) toast(UNTOLD);
                                     } catch (e) {
                                         toast(String((e && e.message) || e));
                                         return;
                                     }
                                     setCards((was) => (was || []).filter((c) => c.id !== gone.id));
                                 }} />
                    `)}
                </div>
            `}
        </div>
    `;
}
