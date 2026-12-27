// A session question and the answer to it.
import { useEffect, useRef, useState } from "preact/hooks";

import { html } from "../html.js";
import { useAction } from "../actions/gate.js";
import { knows, whyNot } from "../exec.js";
import { Icon } from "../ui/icons.js";
import { asyncAnswer, asyncPutAway } from "./chat/panelsaid.js";
import { stampText } from "./chat/labels.js";
import { AskText } from "./asktext.js";
import { AnswerRows, DecisionNote, DecisionOption, DecisionSteps, DecisionSummary, OptionMore, SummaryRow, bare, recommends } from "./decisioncard.js";

const OWN_MAX = 4000;

// Ask renders the open question in the form at the end of the feed, on the
// card a brief's decisions are answered on (decisioncard.js, brief.css). On
// the stream an answer is structure rather than keys, so the limits a
// terminal dialog puts on a layout do not hold there, and a note can go beside
// a pick. A codex thread is answered by its protocol wherever it lives, and
// what an MCP server asks through it is a form rather than a round of
// questions. A question codex asked without waiting (async) is a round like
// any other, answered the way claude's is; only the answer travels otherwise
// — see Round.
export function Ask(props) {
    const { ask, codex } = props;
    return codex && ask && (ask.server || ask.message)
        ? html`<${Form} ...${props} />`
        : html`<${Round} ...${props} />`;
}

// StaleAsk renders an unanswered transcript question whose live session no
// longer holds it after a restart: read-only, with the options and a note
// to answer as an ordinary message.
export function StaleAsk({ ask }) {
    const rows = (ask && ask.questions) || [];
    if (!rows.length) return null;
    return html`
        <div class="sent asked off askstale">
            <div class="senthead">
                <span class="sentico">${Icon.ask()}</span>
                <span class="sentlabel">${rows.length > 1 ? "questions" : "question"}</span>
                <span class="askedwhy">session restarted</span>
                ${ask.at && html`<span class="sentat">${stampText(ask.at)}</span>`}
            </div>
            <${AnswerRows} rows=${rows.map((row) => ({
                header: row.header,
                title: html`<${AskText} text=${row.text} />`,
                more: row.options && row.options.length > 0 && html`
                    <ul class="askstaleopts">
                        ${row.options.map((opt, k) => html`
                            <li key=${k}>
                                <span class="askstalename">${opt.label}</span>
                                ${opt.description && html`<span class="askstaledesc">${opt.description}</span>`}
                            </li>
                        `)}
                    </ul>
                `,
            }))} />
            <p class="askstalenote">The session was restarted after this question — reply with an ordinary message below.</p>
        </div>
    `;
}

// askLabel names who asks over a question: its header for claude, and for
// codex the header beside the word that the question is codex's — a question
// of codex that holds its turn comes from plan mode, and one it asked without
// waiting has no header at all.
function askLabel(q, name, codex, goesOn) {
    if (codex && goesOn) return q.header ? `${q.header} · codex asks` : "codex asks";
    if (codex) return `${q.header || "Plan"} · codex asks`;
    return q.header || `${name} asks`;
}

// AskHead is the head of the card: who asks and how much, in the colour of a
// wait, and the time at the right. Why the host cannot take the answer stands
// on a line of its own under it.
function AskHead({ ask, label, what, why = "" }) {
    return html`<header class="bdecision-head askhead" aria-label=${label}>
        <span>${Icon.ask()} ${what}</span>
        ${ask.at && html`<span class="sentat">${stampText(ask.at)}</span>`}
    </header>
    ${why && html`<p class="askwhy">${why}</p>`}`;
}

// counted is a count with the word for what is counted.
const counted = (n, one, many) => `${n} ${n === 1 ? one : many}`;

// useAnswer keeps an answer as the inputs leave it. Two inputs can come before
// the card is drawn again — two options of a multiple choice, a pick and a tap
// on Send — and the second has to build on what the first left: built on the
// values of the last drawing, it puts back what was there before the first
// and drops it. The state draws the card; an input reads and changes latest,
// and the answer goes out of it.
function useAnswer(blank) {
    const [given, setGiven] = useState(blank);
    const latest = useRef(given);
    const change = (fn) => {
        latest.current = { ...latest.current, ...fn(latest.current) };
        setGiven(latest.current);
    };
    const reset = (fresh) => {
        latest.current = fresh;
        setGiven(fresh);
    };
    return { given, latest, change, reset };
}

// useSending says whether an answer or a dismissal is on its way. A second tap
// on Send can come before the card is drawn again, and the state of the last
// drawing still says nothing is going: what the tap asks is kept beside it, so
// one card sends one answer.
function useSending() {
    const [sending, setSending] = useState(false);
    const going = useRef(false);
    const begin = () => {
        if (going.current) return false;
        going.current = true;
        setSending(true);
        return true;
    };
    const end = () => {
        going.current = false;
        setSending(false);
    };
    return { sending, begin, end };
}

// walkOptions takes the keys of the options from the browser. An arrow on a
// radio picks the next one, and a pick here can be the whole answer, gone to
// the session: so an arrow only moves the focus, and Space or Enter picks.
function walkOptions(event) {
    const { key, target, currentTarget } = event;
    if (!target.matches(".bchoice-pick > input")) return;
    if (key === "Enter") {
        event.preventDefault();
        target.click();
        return;
    }
    const by = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[key];
    if (!by) return;
    event.preventDefault();
    const inputs = [...currentTarget.querySelectorAll(".bchoice-pick > input:enabled")];
    inputs[(inputs.indexOf(target) + by + inputs.length) % inputs.length].focus();
}

// blankAnswer is a round answered in nothing: no picks, no words, no notes and
// no field of one's own words open.
function blankAnswer(questions) {
    return {
        picks: questions.map(() => []),
        texts: questions.map(() => ""),
        notes: questions.map(() => ""),
        writing: -1,
    };
}

// Round is a round of questions: one at a time when there are several, under
// the strip of the steps that goes to any of them, with a review of every
// answer before it goes; an option picked or words of the person's own.
//
// A question of codex says itself whether it takes words beside its options
// (other), and one without options takes nothing else; words it asks to keep
// out of sight (secret) are typed into a field that hides them.
//
// A question codex asked without waiting (async) holds nothing: codex goes
// on, and nothing in its protocol takes the answer but a message of the
// person. So Send writes the answer as words and sends them as a message
// naming the question; putting it away sends that the person will answer in
// the conversation.
//
// Any step of a round can be passed without an answer, and the way on from one
// says Skip; the answer names the question skipped. A round with nothing
// answered is not sent: that is what dismissing is for. The host cannot skip
// one question in the dialog of a Gemini session in a terminal (agy with no
// stream), so there the round waits for every answer and says why.
//
// The form always draws its own way to dismiss the question, whether or not
// the message field under it dismisses the question too: the field does it
// only with words typed into it, and a person with nothing to type yet
// dismisses with a press. The press does what the field does before its words
// go — the question dismissed by its id — and a question codex did not wait
// for is put away as above.
function Round({ ask, name, exec, stream, codex, agy, onSend, onDrop, onAnswered }) {
    const run = useAction();
    const [step, setStep] = useState(0);
    const [review, setReview] = useState(false);
    const { sending, begin, end } = useSending();
    const [open, setOpen] = useState(true);
    const [fail, setFail] = useState("");

    const id = ask && ask.toolUseId;
    const questions = (ask && ask.questions) || [];

    // The picks, the words, the notes and the question whose own words are
    // open, as the inputs leave them.
    const { given, latest, change, reset } = useAnswer(() => blankAnswer(questions));
    const { picks, texts, notes, writing } = given;

    useEffect(() => {
        reset(blankAnswer(questions));
        setStep(0);
        setReview(false);
        end();
        setOpen(true);
        setFail("");
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [id]);

    if (!questions.length) return null;

    // Panel acts, stream sessions and codex take structured answers.
    const proto = Boolean(onSend || stream || codex);
    // A question codex did not wait for is answered by a message, and so is
    // putting it away.
    const goesOn = Boolean(codex && ask.async);
    const many = questions.length;
    const stepped = many > 1;
    const free = (n) => !(questions[n].options || []).length;
    const hasPreview = questions.some((q) => (q.options || []).some((o) => o.preview));
    const instant = !goesOn && many === 1 && !questions[0].multi && !hasPreview && !free(0);
    const action = onSend || goesOn ? "session.send" : "session.answer";
    const ready = Boolean(id) && knows(exec, action);
    const why = !id
        ? "the question came without an id — there is nothing to match it against on the host"
        : whyNot(exec, action);

    const dropReady = Boolean(id) && (onDrop || goesOn ? knows(exec, "session.send") : knows(exec, "session.dismiss"));
    const dropWhy = !id
        ? "the question came without an id — there is nothing to match it against on the host"
        : onDrop || goesOn ? whyNot(exec, "session.send") : whyNot(exec, "session.dismiss");

    const ownReady = ready && dropReady;

    const dropBlocked = !onDrop && !proto && (questions[0].options || []).some((o) => o.preview)
        ? "the options have previews, and in that layout the “discuss” item is drawn without a number"
        : "";

    const chosen = (n) => picks[n] || [];
    const own = (n) => texts[n] || "";
    // Words of codex's own question go with the answer and need nothing else
    // of the host.
    const offersOwn = (n) => !codex || Boolean(questions[n].other);
    const ownBlocked = (n) => {
        if (onSend) return ready ? "" : why;
        if (codex) return ready ? "" : why;
        if (proto) return ownReady ? "" : dropWhy;
        if (questions[n].multi) {
            return "this one takes several choices, and a free answer in tmux is a checkbox, not a field";
        }
        if ((questions[n].options || []).some((o) => o.preview)) {
            return "the options have previews, and in that layout there is no free answer at all";
        }
        if (!ownReady) return dropWhy;
        return "";
    };
    const answered = (n) => chosen(n).length > 0 || own(n).trim() !== "";

    const send = async (all, words) => {
        if (!begin()) return;
        setFail("");
        setOpen(false);
        const params = { ask: id, picks: all };
        if (words.some((text) => text !== "")) params.texts = words;
        const noted = all.map((list, n) => (proto && list.length ? (latest.current.notes[n] || "").trim() : ""));
        if (noted.some((note) => note !== "")) params.notes = noted;
        const text = goesOn ? asyncAnswer(questions, all, words, noted) : "";
        const result = onSend ? await onSend(all, words, noted) : goesOn
            ? await run("session.send", name, { text, asked: id })
            : await run("session.answer", name, params);
        end();
        if (!result.ok) {
            setFail(result.error || "the answer did not go out");
            setOpen(true);
            return;
        }
        // What was picked, a line a question, stands in the feed until the
        // transcript brings the card of the answer.
        // Picks count from one; the words of a secret question are never shown.
        const summary = questions.map((q, n) => [...(all[n] || []).map((k) => (q.options || [])[k - 1]?.label),
            q.secret ? ((words[n] || "").trim() && "your own words") : (words[n] || "").trim()]
            .filter(Boolean).join(", ")).filter(Boolean);
        if (onAnswered) onAnswered(id, text, summary);
    };

    const drop = async () => {
        if (!dropReady || dropBlocked || !begin()) return;
        setFail("");
        const text = goesOn ? asyncPutAway(questions) : "";
        const result = onDrop ? await onDrop()
            : goesOn ? await run("session.send", name, { text, asked: id })
            : await run("session.dismiss", name, { ask: id });
        end();
        if (!result.ok) {
            if (!result.cancelled) setFail(result.error || "the question was not dismissed");
            return;
        }
        setOpen(false);
        if (onAnswered) onAnswered(id, text);
    };

    // one puts value in place of question n's in a list of the answer.
    const one = (list, n, value, blank) => questions.map((_, i) => (i === n ? value : list[i] || blank));
    const words = (n, text) => change((a) => ({ texts: one(a.texts, n, text, "") }));
    const setNote = (n, text) => change((a) => ({ notes: one(a.notes, n, text, "") }));
    // sendAll sends the answer as the inputs left it, whatever was drawn last.
    const sendAll = () => {
        const a = latest.current;
        // A field left with nothing but spaces in it is a question skipped.
        send(questions.map((_, i) => a.picks[i] || []), questions.map((_, i) => ((a.texts[i] || "").trim() ? a.texts[i] : "")));
    };

    // Words of one's own stand in place of the pick of a single choice, and
    // beside the picks of a multiple one, as one more item of it.
    const openOwn = (n) => {
        if (ownBlocked(n) || sending) return;
        if (latest.current.writing === n) {
            change((a) => ({ texts: one(a.texts, n, "", ""), writing: -1 }));
            return;
        }
        if (questions[n].multi) change(() => ({ writing: n }));
        else change((a) => ({ picks: one(a.picks, n, [], []), writing: n }));
    };

    const pick = (n, k) => {
        if (!ready || sending) return;
        if (latest.current.writing === n && !questions[n].multi) {
            change((a) => ({ texts: one(a.texts, n, "", ""), writing: -1 }));
        }
        if (instant) return send([[k + 1]], questions.map(() => ""));

        const list = [...(latest.current.picks[n] || [])];
        const at = list.indexOf(k + 1);
        if (at >= 0) list.splice(at, 1);
        else if (questions[n].multi) list.push(k + 1);
        else list.splice(0, list.length, k + 1);
        change((a) => ({ picks: one(a.picks, n, list, []) }));

        // A single pick of a step is its whole answer: the next step comes by
        // itself, a moment after the pick is seen.
        if (stepped && !questions[n].multi && list.length) {
            setTimeout(() => {
                if (n < many - 1) setStep(n + 1);
                else setReview(true);
            }, 180);
        }
    };
    const forward = () => {
        if (step < many - 1) setStep(step + 1);
        else setReview(true);
    };
    const backward = () => {
        if (review) setReview(false);
        else if (step > 0) setStep(step - 1);
    };
    const nothing = !questions.some((_, n) => answered(n));
    const count = questions.filter((_, n) => answered(n)).length;
    const whole = Boolean(agy && !proto);
    const skips = stepped && !review && !whole && !answered(step);
    const shown = stepped && !review ? [step] : review ? [] : [0];

    // Where the card stands: the step of a round and the header of the
    // question on it, which a single question shows as well.
    const where = review ? "Summary"
        : [stepped ? `Question ${step + 1} of ${many}` : "", questions[shown[0]].header].filter(Boolean).join(" · ");
    const jump = (n) => { setReview(false); setStep(n); };
    // The options of a question are one group of the page, of rings or boxes.
    const group = (n) => `ask-${id || "question"}-${n}`;
    const dropping = !onSend || onDrop;
    const dropSays = dropBlocked || (!dropReady ? dropWhy
        : onDrop ? "Dismiss: the session hears that you will answer in the conversation"
        : goesOn ? "Dismiss: codex hears that you will answer in the conversation"
        : "Dismiss: the session will wait for an ordinary message");

    return html`
        ${!open ? html`<${WaitBar} sending=${sending} fail=${fail} onOpen=${() => setOpen(true)} />` : html`
        <div class="askround brief-decisions embedded">
            <div class="bdecision-body">
                <${AskHead} ask=${ask} label=${askLabel(questions[0], name, codex, goesOn)} why=${!ready ? why : ""}
                    what=${`${codex ? "codex" : name} asks · ${counted(many, "question", "questions")}`} />
                ${stepped && html`<${DecisionSteps} label="Questions" current=${review ? -1 : step} onStep=${jump}
                    steps=${questions.map((q, n) => ({ key: n, title: q.header || q.text, answered: answered(n) }))} />`}
                ${where && html`<div class="bdecision-position" role="status">${where}</div>`}
                ${review && html`<${Review} questions=${questions} picks=${picks} texts=${texts} notes=${notes} onEdit=${jump} />`}
                ${review && whole && count < many && html`<p class="bdecision-hint askwhole">This session runs in a terminal,
                    where the panel cannot skip one question of a round. Answer the rest, or dismiss them all.</p>`}
                ${shown.map((n) => {
                    const q = questions[n];
                    return html`
                    <article class="bdecision" key=${n}>
                        <div class="bdecision-q"><${AskText} text=${q.text} /></div>
                        ${q.multi && html`<p class="bdecision-hint">Several may be picked.${stepped ? " Press Next when ready." : ""}</p>`}
                        ${free(n) ? html`<${Words} text=${own(n)} secret=${Boolean(q.secret)}
                            disabled=${Boolean(ownBlocked(n)) || sending} why=${ownBlocked(n)} onText=${(text) => words(n, text)} />`
                        : html`<div class="bdecision-options" role=${q.multi ? "group" : "radiogroup"}
                            aria-label=${q.header || q.text} onKeyDown=${walkOptions}>
                            ${(q.options || []).map((opt, k) => html`<${Option} key=${k} opt=${opt} name=${group(n)} multi=${Boolean(q.multi)}
                                picked=${chosen(n).includes(k + 1)} disabled=${!ready || sending} onPick=${() => pick(n, k)} />`)}
                            ${offersOwn(n) && html`<${OwnWords} open=${writing === n} text=${own(n)} stepped=${stepped} name=${group(n)}
                                multi=${Boolean(q.multi)} secret=${Boolean(q.secret)} disabled=${Boolean(ownBlocked(n)) || sending}
                                why=${ownBlocked(n)} onOpen=${() => openOwn(n)} onText=${(text) => words(n, text)} />`}
                        </div>`}
                        ${proto && !instant && chosen(n).length > 0 && html`<${DecisionNote} note=${notes[n]} name="Note beside the pick"
                            label="The session reads it with the answer" placeholder="A note beside the pick" max=${OWN_MAX} rows=${2}
                            field="asknote" disabled=${sending} onNote=${(text) => setNote(n, text)} />`}
                    </article>`;
                })}
            </div>
            <footer class="bdecision-foot">
                <span class="bdecision-progress">
                    <span class="askcount" role="status">${instant && writing < 0 ? "A tap on an option is the answer" : `${count} of ${many} answered`}</span>
                    ${dropping && html`<span class="askdropwhy">${dropSays}</span>`}
                </span>
                ${fail && html`<p class="bdecision-error" role="alert">${fail}</p>`}
                ${dropping && html`<button class="btn askdrop" type="button" disabled=${!dropReady || Boolean(dropBlocked) || sending}
                    onClick=${drop}>Dismiss</button>`}
                ${stepped && html`
                    <button class="btn bdecision-prev" type="button" aria-label="Previous question"
                        disabled=${sending || (!review && step === 0)} onClick=${backward}>‹</button>
                    <button class="btn bdecision-next" type="button" aria-label=${skips ? "Skip this question" : "Next question"}
                        disabled=${sending || review} onClick=${forward}>${skips ? "Skip ›" : !review && questions[step].multi ? "Next ›" : "›"}</button>`}
                ${(!instant || writing >= 0) && (stepped && !review
                    ? html`<button class="btn primary bdecision-review" type="button" disabled=${sending}
                        onClick=${() => setReview(true)}>Review answers</button>`
                    : html`<button class="btn primary bdecision-send" type="button" disabled=${!ready || sending || nothing || whole && count < many}
                        onClick=${sendAll}>${sending ? "Sending…" : stepped ? "Send answers" : "Send"}</button>`)}
            </footer>
        </div>`}
    `;
}

// Review is the summary of the card: a row a question with its answer, and the
// row is the way back to it; a secret answer is never shown, and a note goes
// only beside a pick.
function Review({ questions, picks, texts, notes, onEdit }) {
    return html`<${DecisionSummary} title="Review answers">${questions.map((q, n) => {
        const labels = (picks[n] || []).map((pick) => bare(((q.options || [])[pick - 1] || {}).label)).filter(Boolean);
        const said = (texts[n] || "").trim();
        const shown = said && q.secret ? "•••••• (hidden)" : said;
        return html`<${SummaryRow} key=${n} index=${n} title=${q.header || q.text}
            answer=${[...labels, shown].filter(Boolean).join(", ")} open="Skipped"
            note=${labels.length ? (notes[n] || "").trim() : ""} onOpen=${() => onEdit(n)} />`;
    })}<//>`;
}

// WaitBar stands where the card was while it is put down: what became of the
// answer, and the way back to the card. Waits is what it says while nothing
// has gone. An answer on its way is "going": "sent" is a card of the feed,
// and its rules would stack the bar into a column.
function WaitBar({ sending, fail, onOpen, waits = "The session is waiting for an answer" }) {
    return html`
        <button class=${`waitbar${fail ? " bad" : sending ? " going" : ""}`} type="button" onClick=${onOpen}>
            <span class="askdot"></span>
            <span class="waittext">
                ${sending ? "Sending the answer…" : fail ? `Did not go out: ${fail}` : waits}
            </span>
            <span class="waitgo">Open</span>
        </button>
    `;
}

// Option is an option of a question on a row of the card. A mockup stands
// behind a line under the row, where a decision keeps its cost.
function Option({ opt, name, multi, picked, disabled, onPick }) {
    return html`<${DecisionOption} name=${name} multi=${multi} picked=${picked} disabled=${disabled}
        recommended=${recommends(opt.label)} label=${bare(opt.label)} reason=${opt.description} onPick=${onPick}>
        ${opt.preview && html`<${OptionMore} title="Mockup" action="Show"><pre class="askpreview">${opt.preview}</pre><//>`}
    <//>`;
}

// OwnWords is one more row of the options, its ring dashed; picked, its field
// opens inside the row.
function OwnWords({ open, text, stepped, name, multi, secret, disabled, why, onOpen, onText }) {
    return html`<${DecisionOption} extra="askown" name=${name} multi=${multi} picked=${open} disabled=${disabled}
        label="Answer in your own words" reason=${why || (multi ? "Your own text beside the options picked"
            : stepped ? "An answer to this question, not to the whole round" : "Your own text instead of an option")}
        onPick=${onOpen}>
        ${open && html`<label class="bdecision-notefield askownfield">Your answer
            <${Field} text=${text} secret=${secret} disabled=${disabled} onText=${onText} focus />
        </label>`}
    <//>`;
}

// Words are the answer to a question that has no options to pick: the field
// stands open, and what stops it is said under it.
function Words({ text, secret, disabled, why, onText }) {
    return html`
        <label class="bdecision-notefield">Your answer
            <${Field} text=${text} secret=${secret} disabled=${disabled} onText=${onText} />
        </label>
        ${why && html`<p class="bdecision-hint">${why}</p>`}
    `;
}

// Field is where the person writes an answer. Words the question asks to keep
// out of sight go into a field that shows dots, a line rather than a box: a
// password is not written in paragraphs.
function Field({ text, secret, disabled, onText, focus }) {
    if (secret) {
        return html`
            <input
                class="askinput"
                type="password"
                autocomplete="off"
                autofocus=${focus}
                maxLength=${OWN_MAX}
                placeholder="what to answer the session — it is not shown"
                value=${text}
                disabled=${disabled}
                onInput=${(e) => onText(e.target.value)}
            />
        `;
    }
    return html`
        <textarea
            class="askinput"
            rows="3"
            autofocus=${focus}
            maxLength=${OWN_MAX}
            placeholder="what to answer the session"
            value=${text}
            disabled=${disabled}
            onInput=${(e) => onText(e.target.value)}
        ></textarea>
    `;
}

// The kinds of field a form is drawn with. The host words every field as a
// question: a field with nothing to pick takes words, a list takes several
// picks, and a yes or a no is a switch. A pick of a few is a row of segments,
// and of more a list that opens.
const SEGMENTS_MAX = 4;

function fieldKind(q) {
    const options = q.options || [];
    if (!options.length) return "words";
    if (q.multi) return "many";
    if (options.length === 2 && options[0].label === "Yes" && options[1].label === "No") return "switch";
    return options.length <= SEGMENTS_MAX ? "segments" : "list";
}

// startPicks are what a form shows before a hand touches it: a switch stands
// off, which is an answer of its own — no — and every other field is empty.
function startPicks(fields) {
    return fields.map((q) => (fieldKind(q) === "switch" ? [2] : []));
}

// Form is what an MCP server asks through codex: its name and its words over
// the fields of its form. The answer goes to the server, not into the
// conversation, so there is no note beside a field and no "discuss": the form
// is sent or declined. A field the server requires holds the form back until
// it is given.
function Form({ ask, name, exec, onAnswered }) {
    const run = useAction();
    const id = ask.toolUseId;
    const fields = ask.questions || [];
    const blank = () => ({ picks: startPicks(fields), texts: fields.map(() => "") });
    const { given, latest, change, reset } = useAnswer(blank);
    const { picks, texts } = given;
    const { sending, begin, end } = useSending();
    const [open, setOpen] = useState(true);
    const [fail, setFail] = useState("");

    useEffect(() => {
        reset(blank());
        end();
        setOpen(true);
        setFail("");
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [id]);

    const ready = Boolean(id) && knows(exec, "session.answer");
    const why = !id
        ? "the form came without an id — there is nothing to match it against on the host"
        : whyNot(exec, "session.answer");
    const declineReady = Boolean(id) && knows(exec, "session.dismiss");

    const filled = (a, n) => (a.picks[n] || []).length > 0 || (a.texts[n] || "").trim() !== "";
    const missingIn = (a) => fields.filter((q, n) => q.required && !filled(a, n)).map((q) => q.text);
    const missing = missingIn(given);

    // A pick is a change of the field's picks as they stand, not a list made of
    // the last drawing: two taps on one field before it is drawn again keep
    // both.
    const setPick = (n, pick) => change((a) => ({
        picks: fields.map((_, i) => (i === n ? pick(a.picks[i] || []) : a.picks[i] || [])),
    }));
    const setText = (n, text) => change((a) => ({ texts: fields.map((_, i) => (i === n ? text : a.texts[i] || "")) }));

    const send = async () => {
        const a = latest.current;
        if (missingIn(a).length || !begin()) return;
        setFail("");
        setOpen(false);
        const params = { ask: id, picks: fields.map((_, n) => a.picks[n] || []) };
        if (a.texts.some((text) => text.trim() !== "")) params.texts = fields.map((_, n) => (a.texts[n] || "").trim());
        const result = await run("session.answer", name, params);
        end();
        if (!result.ok) {
            setFail(result.error || "the form did not go out");
            setOpen(true);
            return;
        }
        if (onAnswered) onAnswered(id);
    };

    const decline = async () => {
        if (!declineReady || !begin()) return;
        setFail("");
        const result = await run("session.dismiss", name, { ask: id });
        end();
        if (!result.ok) {
            if (!result.cancelled) setFail(result.error || "the form was not declined");
            return;
        }
        setOpen(false);
        if (onAnswered) onAnswered(id);
    };

    const off = !ready || sending;
    return html`
        ${!open && html`<${WaitBar} sending=${sending} fail=${fail} onOpen=${() => setOpen(true)} />`}

        <div class="askserverform brief-decisions embedded" hidden=${!open}>
            <div class="bdecision-body">
                <${AskHead} ask=${ask} label=${ask.server ? `${ask.server} · MCP server asks` : "An MCP server asks"} why=${!ready ? why : ""}
                    what=${`${ask.server || "An MCP server"} asks · ${counted(fields.length, "field", "fields")}`} />
                <div class="bdecision-q"><${AskText} text=${ask.message || "Fill in the form"} /></div>

                ${fields.map((q, n) => html`
                    <${FormField}
                        key=${n}
                        q=${q}
                        name=${`form-${id || "form"}-${n}`}
                        picks=${picks[n] || []}
                        text=${texts[n] || ""}
                        disabled=${off}
                        onPick=${(pick) => setPick(n, pick)}
                        onText=${(text) => setText(n, text)}
                    />
                `)}
            </div>

            <footer class="bdecision-foot">
                <span class="bdecision-progress askformnote" role="status">
                    ${missing.length
                        ? `Still to fill in: ${missing.join(", ")}.`
                        : "The answer goes to the server, not into the conversation."}
                </span>
                ${fail && html`<p class="bdecision-error" role="alert">${fail}</p>`}
                <button class="btn" type="button" disabled=${!declineReady || sending}
                        title=${declineReady ? "the server hears that the form was declined" : whyNot(exec, "session.dismiss")}
                        onClick=${decline}>Decline</button>
                <button class="btn primary bdecision-send" type="button" disabled=${off || missing.length > 0} onClick=${send}>
                    ${sending ? "Sending…" : "Send"}
                </button>
            </footer>
        </div>
    `;
}

// FormField is one field of a form: its name over it, marked when the server
// requires it, and the control of its kind. A pick goes to onPick as a change
// of the field's picks, to be made over what the field holds when it lands.
// A field of words or of a list is the card's field of a note.
function FormField({ q, name, picks, text, disabled, onPick, onText }) {
    const kind = fieldKind(q);
    const options = q.options || [];
    if (kind === "switch") {
        const on = picks[0] === 1;
        return html`
            <button class="nfrow askswitch" type="button" role="switch" aria-checked=${on ? "true" : "false"}
                    disabled=${disabled} onClick=${() => onPick((was) => [was[0] === 1 ? 2 : 1])}>
                <span class="nfbody"><span class="nftitle">${q.text}</span></span>
                <span class="nfsw" aria-hidden="true"></span>
            </button>
        `;
    }
    const head = html`
        <span class="bdecision-label askfieldname">
            ${q.text}${q.required && html`<span class="askreq">required</span>`}
        </span>
    `;
    if (kind === "words") {
        return html`
            <label class="askfield bdecision-notefield">
                ${head}
                <input class="askinput" type=${q.secret ? "password" : "text"} autocomplete="off"
                       maxLength=${OWN_MAX} value=${text} disabled=${disabled}
                       onInput=${(e) => onText(e.target.value)} />
            </label>
        `;
    }
    if (kind === "list") {
        return html`
            <label class="askfield bdecision-notefield">
                ${head}
                <select class="askinput askselect" disabled=${disabled} value=${String(picks[0] || 0)}
                        onChange=${(e) => { const v = e.target.value; onPick(() => (v === "0" ? [] : [Number(v)])); }}>
                    <option value="0">${q.required ? "Pick one" : "Nothing picked"}</option>
                    ${options.map((o, k) => html`<option key=${k} value=${String(k + 1)}>${o.label}</option>`)}
                </select>
            </label>
        `;
    }
    if (kind === "segments") {
        return html`
            <div class="askfield">
                ${head}
                <div class="pkscope askseg" role="radiogroup">
                    ${options.map((o, k) => html`
                        <button key=${k} type="button" role="radio" aria-checked=${picks[0] === k + 1 ? "true" : "false"}
                                class=${`pkseg${picks[0] === k + 1 ? " on" : ""}`} disabled=${disabled}
                                onClick=${() => onPick((was) => (was[0] === k + 1 && !q.required ? [] : [k + 1]))}>${o.label}</button>
                    `)}
                </div>
            </div>
        `;
    }
    return html`
        <div class="askfield">
            ${head}
            <div class="bdecision-options" role="group" aria-label=${q.text}>
                ${options.map((o, k) => html`
                    <${Option}
                        key=${k}
                        opt=${o}
                        name=${name}
                        multi
                        picked=${picks.includes(k + 1)}
                        disabled=${disabled}
                        onPick=${() => onPick((was) => (was.includes(k + 1) ? was.filter((p) => p !== k + 1) : [...was, k + 1]))}
                    />
                `)}
            </div>
        </div>
    `;
}
