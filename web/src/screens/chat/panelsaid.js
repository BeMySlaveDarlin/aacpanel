// What the panel said to a session on the person's behalf. These messages are
// written by the panel rather than typed: a secret saved, the answers to a
// brief, a reading of the branch waiting, and the answer to a question codex
// asked without waiting or to a request for the person's hands. The transcript
// keeps them as prompts of the person, and their text carries no mark of the
// panel — a mark would be read by the model as well. So a message of the panel
// is told by the shape of its whole text, and a text that only resembles one
// stays a message of the person.
//
// The writers are secretMessage in internal/executor/secret.go, briefReply
// and briefDismissal in cmd/aacpanel/briefs_decisions.go, signal in
// screens/repo/notes.js, Reply in internal/request/request.go, and
// asyncAnswer and asyncPutAway here, beside their reader. The samples in
// web/check/testdata/panel-said.json hold the writers' words and the shapes
// below together, the answer to codex by the fixture of its question: a
// writer that changes a word turns a test red instead of leaving the feed to
// draw a bubble.

const KEY = "[A-Za-z_][A-Za-z0-9_]*";
const KEYS = `${KEY}(?:, ${KEY})*`;

const SECRET = new RegExp(
    '^The secret "([a-z0-9][a-z0-9._-]{0,63})" is saved: (/.+?) \\(0600, (\\d+) (lines?)\\)\\.'
    + '(?: \\(act ([a-f0-9]{32})\\)\\.)?'
    + `(?: Keys: (${KEYS})(?:; left empty: (${KEYS}))?\\.)?`
    + " Use it by its path and never read or print it: whatever you read goes into the transcript\\.$",
);

const READING = new RegExp(
    "^A reading of this branch is waiting for you: (/.+?) — (\\d+) (notes?), "
    + "each with the line it stands on\\. Read the file and answer here\\.$",
);

// The head of the answers to a brief: its title as Go quotes it, its name and
// the count. What follows is a block a question.
const BRIEF = /^Brief ("(?:[^"\\\n]|\\.)*") · ([a-z0-9][a-z0-9-]{0,63})\nAnswered (\d+) of (\d+)(?:\n|$)/;
const QUESTION = /^(\S*) (.+)$/;
const PICK = /^ {3}(\S+) · (.*)$/;
const NOTE = "   note: ";

const REQUEST = /^The person answered your request “([\s\S]+?)” \(([a-f0-9]{32})\): (Done|Can't)\.(?:\n\nTheir (?:note|reason):\n([\s\S]+))?$/;
const DECLINE = /^The person won't give the secret "([a-z0-9][a-z0-9._-]{0,63})" \(act ([a-f0-9]{32})\)\.(?:\n\nTheir reason:\n([\s\S]+))?\n\nDo not ask for it again; go on without it or say what it blocks\.$/;

// A reading is fetched back by the name of its file.
const READING_ID = /^([A-Za-z0-9_-]{1,120})\.json$/;

// one says whether a count agrees with the word after it: "1 line", "2 lines".
const one = (n, word) => (n === 1) === !word.endsWith("s");

function secret(text) {
    const m = SECRET.exec(text);
    if (!m) return null;
    const [, name, path, count, unit, act, keyList, emptyList] = m;
    const lines = Number(count);
    const keys = keyList ? keyList.split(", ") : [];
    const empty = emptyList ? emptyList.split(", ") : [];
    if (!one(lines, unit) || !path.endsWith(`/${name}`)) return null;
    if (empty.some((key) => !keys.includes(key))) return null;
    return { kind: "secret", name, path, dir: path.slice(0, -name.length), lines, keys, empty, ...(act ? { act } : {}) };
}

function reading(text) {
    const m = READING.exec(text);
    if (!m) return null;
    const notes = Number(m[2]);
    if (!one(notes, m[3])) return null;
    const file = READING_ID.exec(m[1].slice(m[1].lastIndexOf("/") + 1));
    return { kind: "reading", path: m[1], id: file ? file[1] : "", notes };
}

function request(text) {
    const m = REQUEST.exec(text);
    if (!m || !m[1].trim() || (m[4] !== undefined && m[4] !== m[4].trim())) return null;
    return { kind: "request", title: m[1], act: m[2], answer: m[3], note: m[4] || "" };
}

// unquote reads the title the way Go wrote it with %q. JSON reads the same
// escapes for any title a person types; one it does not is shown as written.
function unquote(quoted) {
    try {
        return JSON.parse(quoted);
    } catch {
        return quoted.slice(1, -1);
    }
}

const answered = (row) => row.skipped || row.picks.length > 0 || row.note !== "";

// A question is said whole once something stands under it.
const settled = (row) => row.none || answered(row);

// Sent question replies live in transcripts after their documents leave the shelf.
// This reader keeps those letters folded in the feed.
// brief reads the answers back question by question: a blank line, the number
// and the question, then what it got — skipped, no answer, or the picks — and
// the note last. A note may run over several lines with no indent; they are
// the note's until the blank line before the next question. Whatever does not
// fall into that order, or does not add up to the count of the head, is not
// the panel's text.
function brief(text) {
    const m = BRIEF.exec(text);
    if (!m) return null;
    const rows = [];
    let row = null;
    let head = false;
    let inNote = false;
    const rest = text.slice(m[0].length);
    for (const line of rest ? rest.split("\n") : []) {
        if (head) {
            const q = QUESTION.exec(line);
            if (!q) return null;
            row = { n: q[1], title: q[2], picks: [], skipped: false, none: false, note: "" };
            rows.push(row);
            head = false;
            inNote = false;
            continue;
        }
        if (line === "") {
            if (row && !settled(row)) return null;
            head = true;
            continue;
        }
        if (!row) return null;
        if (inNote) {
            row.note += `\n${line}`;
            continue;
        }
        if (line.startsWith(NOTE)) {
            if (row.none) return null;
            row.note = line.slice(NOTE.length);
            inNote = true;
            continue;
        }
        if (row.skipped || row.none) return null;
        if (line === "   skipped" && !row.picks.length) {
            row.skipped = true;
            continue;
        }
        if (line === "   no answer" && !row.picks.length) {
            row.none = true;
            continue;
        }
        const pick = PICK.exec(line);
        if (!pick) return null;
        row.picks.push({ key: pick[1], label: pick[2] });
    }
    if (head || (row && !settled(row))) return null;
    const done = Number(m[3]);
    const total = Number(m[4]);
    if (rows.filter(answered).length !== done || rows.length > total) return null;
    return {
        kind: "brief",
        title: unquote(m[1]),
        id: m[2],
        answered: done,
        total,
        skipped: rows.filter((r) => r.skipped).length,
        none: rows.filter((r) => r.none).length,
        rows,
    };
}

const DECIDED = /^The person decided brief ("(?:[^"\\\n]|\\.)*") \(([a-z0-9][a-z0-9-]{0,63})\): (\d+) of (\d+) decided\.(?:\n|$)/;
const DECISION = /^(\d+)\. (.+)$/;
const DECISION_PICK = /^ {3}picked: (.+) \((recommended|changed; recommended: (.+))\)$/;

function decisions(text) {
    const head = DECIDED.exec(text);
    if (!head) return null;
    const rows = [];
    let note = "";
    let general = false;
    for (const line of text.slice(head[0].length).split("\n")) {
        if (general) {
            note += `\n${line}`;
            continue;
        }
        if (line.startsWith("Note: ")) {
            if (!rows.length || rows.at(-1).none === null) return null;
            note = line.slice(6);
            general = true;
            continue;
        }
        const row = DECISION.exec(line);
        if (row) {
            if ((rows.length && rows.at(-1).none === null) || Number(row[1]) !== rows.length + 1) return null;
            rows.push({ n: row[1], title: row[2], picks: [], none: null, note: "" });
            continue;
        }
        const last = rows.at(-1);
        if (!last) return null;
        if (last.none === null) {
            const pick = DECISION_PICK.exec(line);
            if (pick) {
                last.picks = [{ label: pick[1] }];
                last.none = false;
                last.recommended = pick[2] === "recommended";
                last.recommendation = pick[3] || pick[1];
            } else if (line === "   no answer") last.none = true;
            else return null;
            continue;
        }
        if (line.startsWith(NOTE) && !last.note) last.note = line.slice(NOTE.length);
        else if (last.note) last.note += `\n${line}`;
        else return null;
    }
    const done = Number(head[3]);
    const total = Number(head[4]);
    if (!done || rows.length !== total || rows.some((row) => row.none === null) || rows.filter((row) => !row.none).length !== done) return null;
    return { kind: "brief", decisions: true, title: unquote(head[1]), id: head[2], answered: done, total,
        skipped: 0, none: total - done, rows, note };
}

const DISMISSED = /^The person dismissed the brief ("(?:[^"\\\n]|\\.)*") \(([a-z0-9][a-z0-9-]{0,63})\): no decisions were made\. They will answer in the conversation\.(?:\n\nTheir note:\n([\s\S]+))?$/;

function dismissal(text) {
    const m = DISMISSED.exec(text);
    return m ? { kind: "brief", dismissed: true, title: unquote(m[1]), id: m[2], note: m[3] || "" } : null;
}

// A question codex asked without waiting is answered in the sheet a question
// of claude's is answered in, and nothing in codex's protocol takes the
// answer: it goes as a message of the person, in words codex reads as the
// answer and the feed reads back into the card of an answered question. The
// head says it answers codex's question, or that the person put it away and
// will answer in the conversation; each question is a line, the questions a
// blank line apart; under a question answered stands what it got, indented —
// the option picked or the words written, skipped for none — and the note
// beside a pick after "note: ", every line of them indented, so words of
// several lines stay under their question. A question put away has nothing
// under it.
const ASYNC_INDENT = "   ";
const ASYNC_NOTE = "note: ";
const ASYNC_SKIPPED = "skipped";
const ASYNC_ONE = "The answer to your question:";
const ASYNC_MANY = /^The answers to your (\d+) questions:$/;
const AWAY_ONE = "I put your question away and will answer in the conversation:";
const AWAY_MANY = /^I put your (\d+) questions away and will answer in the conversation:$/;

// asyncLine is a question on one line: codex's words with their breaks and
// runs of spaces made one space.
const asyncLine = (text) => String(text || "").split(/\s+/).filter(Boolean).join(" ");

// asyncUnder is what stands under a question, a line each and indented.
const asyncUnder = (text) => text.split("\n").map((line) => ASYNC_INDENT + line.trimEnd());

// asyncAnswer writes the answer to a question codex asked without waiting, of
// the questions as the sheet holds them and, for each, the numbers of the
// options picked, the words written and the note beside a pick.
export function asyncAnswer(questions, picks, texts, notes) {
    const head = questions.length === 1 ? ASYNC_ONE : `The answers to your ${questions.length} questions:`;
    return [head, ...questions.map((q, n) => {
        const labels = (picks[n] || []).map((k) => ((q.options || [])[k - 1] || {}).label).filter(Boolean);
        const said = String(texts[n] || "").trim() || labels.join(", ");
        const note = labels.length ? String(notes[n] || "").trim() : "";
        return [asyncLine(q.text), ...asyncUnder(said || ASYNC_SKIPPED), ...(note ? asyncUnder(ASYNC_NOTE + note) : [])]
            .join("\n");
    })].join("\n\n");
}

// asyncPutAway writes that the person put the questions away and will answer
// in the conversation.
export function asyncPutAway(questions) {
    const head = questions.length === 1
        ? AWAY_ONE
        : `I put your ${questions.length} questions away and will answer in the conversation:`;
    return [head, ...questions.map((q) => asyncLine(q.text))].join("\n\n");
}

// asked reads the answer to codex back question by question, in the rows of
// the card of an answered question of claude's: the question, what it got and
// the note. One put away is a round rejected. Whatever does not fall into
// that order, or does not add up to the count of the head, is not the
// panel's text.
function asked(text) {
    const [head, ...blocks] = text.split("\n\n");
    const many = ASYNC_MANY.exec(head) || AWAY_MANY.exec(head);
    const away = head === AWAY_ONE || AWAY_MANY.test(head);
    const count = head === ASYNC_ONE || head === AWAY_ONE ? 1 : many && Number(many[1]) > 1 ? Number(many[1]) : 0;
    if (!count || blocks.length !== count) return null;
    const rows = [];
    for (const block of blocks) {
        const [title, ...lines] = block.split("\n");
        if (!title || title !== title.trim()) return null;
        if (away) {
            if (lines.length) return null;
            rows.push({ text: title });
            continue;
        }
        if (!lines.length || lines.some((line) => !line.startsWith(ASYNC_INDENT))) return null;
        const body = lines.map((line) => line.slice(ASYNC_INDENT.length));
        const at = body.findIndex((line) => line.startsWith(ASYNC_NOTE));
        const said = (at < 0 ? body : body.slice(0, at)).join("\n");
        if (said === "") return null;
        const row = { text: title, answer: said === ASYNC_SKIPPED ? [] : [said] };
        if (at >= 0) row.note = [body[at].slice(ASYNC_NOTE.length), ...body.slice(at + 1)].join("\n");
        rows.push(row);
    }
    return away ? { kind: "asked", rows, status: "rejected" } : { kind: "asked", rows };
}

// panelSaid returns what a message of the person says when the panel wrote
// it, or null when it is the person's own.
export function panelSaid(text) {
    const said = String(text || "").trim();
    if (said.startsWith("The person won't give the secret ")) {
        const m = DECLINE.exec(said);
        return m ? { kind: "secret", name: m[1], act: m[2], declined: true, note: m[3] || "" } : null;
    }
    if (said.startsWith('The secret "')) return secret(said);
    if (said.startsWith('Brief "')) return brief(said);
    if (said.startsWith('The person decided brief "')) return decisions(said);
    if (said.startsWith('The person dismissed the brief "')) return dismissal(said);
    if (said.startsWith("A reading of this branch ")) return reading(said);
    if (said.startsWith("The person answered your request “")) return request(said);
    if (said.startsWith("The answer") || said.startsWith("I put your ")) return asked(said);
    return null;
}
