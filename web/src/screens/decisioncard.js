// The parts of the card a choice is made on: a row of an option, the strip of
// the steps over the card, the note behind "Add a note" and the rows of the
// summary. A brief's decisions and a session's questions are answered on one
// card, so both draw these from here and brief.css draws them once.
import { html } from "../html.js";

// DecisionOption is a row of the card: a ring, or a box where several may be
// picked, the mark of a recommendation over the label, the reason under it,
// what stands at the end of the row (aside) and what opens under it
// (children). The pick is heard as a click, not a change: a picked option
// tapped again is an input of its own, and a change never comes for it.
export function DecisionOption({ name, value, multi, picked, disabled, recommended, label, reason, aside, extra, onPick, children }) {
    return html`<div class=${`bchoice${picked ? " picked" : ""}${extra ? ` ${extra}` : ""}`}>
        <label class="bchoice-pick">
            <input type=${multi ? "checkbox" : "radio"} name=${name} value=${value} checked=${Boolean(picked)}
                disabled=${disabled} onClick=${onPick} />
            ${recommended && html`<span class="brecommended">recommended</span>`}
            <span class="bchoice-tick" aria-hidden="true"></span>
            <span class="bchoice-body"><span class="bchoice-label">${label}</span>
                ${reason && html`<span class="bchoice-reason">${reason}</span>`}
            </span>
            ${aside}
        </label>
        ${children}
    </div>`;
}

// OptionMore is what an option keeps behind a line under its row: the line
// says what is there, and the word at its end opens it.
export function OptionMore({ title, action, children }) {
    return html`<details class="bchoice-details"><summary><span class="bchoice-cost">${title}</span><span>${action}</span></summary>
        ${children}
    </details>`;
}

// DecisionSteps is the strip over the card: a segment a step, lit where the
// card stands and filled where it is answered; a tap on a segment goes there.
export function DecisionSteps({ label, steps, current, onStep }) {
    return html`<nav class="bdecision-steps" aria-label=${label}>${steps.map((step, index) => html`<button type="button"
        key=${step.key} data-step=${index}
        class=${`bdecision-segment ${step.answered ? "answered" : "open"}${current === index ? " current" : ""}`}
        aria-label=${`${index + 1} · ${step.title} · ${step.answered ? "answered" : "open"}`}
        aria-current=${current === index ? "step" : null} onClick=${() => onStep(index)}><span aria-hidden="true"></span></button>`)}</nav>`;
}

// DecisionNote is a note beside an answer, kept behind "Add a note" until it
// is written; written, it stands open under the name it goes by.
export function DecisionNote({ note, name, label, placeholder, max, rows, field, disabled, onNote }) {
    return html`<details class="bdecision-addnote" open=${Boolean(note)}><summary>${note ? name : "Add a note"}</summary>
        <label class="bdecision-notefield">${label}
            <textarea class=${field} value=${note || ""} maxLength=${max} rows=${rows} placeholder=${placeholder} disabled=${disabled}
                onInput=${(event) => onNote(event.target.value)}></textarea>
        </label>
    </details>`;
}

// DecisionSummary is the last step of the card: a row an answer.
export function DecisionSummary({ title, children }) {
    return html`<section class="bdecision-summary"><h3>${title}</h3>
        <div class="bsummary-list">${children}</div>
    </section>`;
}

// SummaryRow is a row of the summary and the way back to its step: the step
// and its answer, or what stands for an answer not given, what more there is
// to say of it (children), and the note beside it.
export function SummaryRow({ index, title, answer, open, note, onOpen, children }) {
    return html`<button type="button" class="bsummary-row" onClick=${onOpen}>
        <span class="bsummary-question">${index + 1} · ${title}</span>
        <span class=${answer ? "bsummary-answer" : "bsummary-open"}>${answer || open}</span>
        ${children}
        ${note && html`<span class="bdecision-note">${note}</span>`}
    </button>`;
}
