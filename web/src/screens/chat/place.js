import { createContext } from "preact";
import { useContext } from "preact/hooks";

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";

export const PlaceContext = createContext(null);

export const PLACES_MAX = 8;
export const EXCERPT_LINES = 20;
export const EXCERPT_CHARS = 2000;
const WORD_MAX = 120;

const CALL = /^> \[(.+?) · (.+?)( · failed)? · use (\S+) · pos (\d+)\.(\d+)\]$/;

function short(text, limit) {
    const chars = Array.from(text);
    return chars.length > limit ? chars.slice(0, limit - 1).join("") + "…" : text;
}

function escapeWord(word) {
    return String(word).replace(/\\/g, "\\\\").replace(/"/g, '\\"');
}

function unescapeWord(raw) {
    return String(raw).replace(/\\([\\"])/g, "$1");
}

// Single place that escapes @path tokens (containing . or /) after line
// start or whitespace so Claude does not attach files from quoted code,
// while leaving bare annotations like @param, @Override and @media alone.
export function escapeExcerptAt(line) {
    return String(line).replace(/(^|\s)@(?=\S*[./])/g, "$1\\@");
}

function unescapeExcerptAt(line) {
    return String(line).replace(/(^|\s)\\@(?=\S*[./])/g, "$1@");
}

function parseFileHead(line) {
    const str = String(line || "");
    if (!str.startsWith("> [file ") || !str.endsWith("]")) return null;
    let rest = str.slice(8, -1);
    let word = "";
    const wordMatch = / · "((?:\\.|[^"\\])*)"$/.exec(rest);
    if (wordMatch) {
        word = unescapeWord(wordMatch[1]);
        rest = rest.slice(0, wordMatch.index);
    }
    let deleted = false;
    if (rest.endsWith(" · deleted")) {
        deleted = true;
        rest = rest.slice(0, -" · deleted".length);
    }
    let lineNo = 0;
    let endLine = 0;
    if (!deleted) {
        const rangeMatch = /:(\d+)(?:-(\d+))?$/.exec(rest);
        if (rangeMatch) {
            lineNo = Number(rangeMatch[1]);
            endLine = rangeMatch[2] ? Number(rangeMatch[2]) : 0;
            if (endLine <= lineNo) endLine = 0;
            rest = rest.slice(0, rangeMatch.index);
        }
    }
    if (!rest.startsWith("/")) return null;
    const place = { kind: "file", path: rest, excerpt: [] };
    if (lineNo > 0) place.line = lineNo;
    if (endLine > lineNo) place.endLine = endLine;
    if (deleted) place.deleted = true;
    if (word) place.word = word;
    return place;
}

function parseHeading(line) {
    const call = CALL.exec(line);
    if (call) {
        return {
            kind: "call", tool: call[1], arg: call[2], failed: Boolean(call[3]),
            use: call[4], pos: Number(call[5]), index: Number(call[6]), excerpt: [],
        };
    }
    return parseFileHead(line);
}

function encodeExcerptLine(raw) {
    let line = escapeExcerptAt(raw);
    if (parseHeading(`> ${line}`) || /^\\> \[/.test(line)) line = `\\${line}`;
    return line;
}

function decodeExcerptLine(raw) {
    let line = String(raw || "");
    if (line.startsWith("\\") && (parseHeading(`> ${line.slice(1)}`) || line.startsWith("\\\\> ["))) {
        line = line.slice(1);
    }
    return unescapeExcerptAt(line);
}

export function clampExcerpt(rawLines) {
    const input = Array.isArray(rawLines) ? rawLines : String(rawLines || "").split(/\r?\n/);
    const out = [];
    let chars = 0;
    let cut = false;
    for (const raw of input) {
        if (out.length >= EXCERPT_LINES) {
            cut = true;
            break;
        }
        const line = String(raw == null ? "" : raw);
        const lineChars = Array.from(line);
        const cost = (out.length ? 1 : 0) + lineChars.length;
        if (chars + cost > EXCERPT_CHARS) {
            const room = EXCERPT_CHARS - chars - (out.length ? 1 : 0);
            if (room > 0) out.push(lineChars.slice(0, room).join(""));
            cut = true;
            break;
        }
        out.push(line);
        chars += cost;
    }
    if (cut) out.push("…");
    return out;
}

export function callPlace(call, result) {
    return {
        kind: "call", tool: call.name,
        arg: short(String(call.arg || "").replace(/\s+/g, " ").trim(), 80) || "—",
        use: call.use, pos: call.pos, index: call.index || 0,
        failed: Boolean(result.failed),
        excerpt: String(result.result || "").split(/\r?\n/).filter((line) => line.trim())
            .slice(-3).map((line) => short(line, 160)),
    };
}

export function filePlace(file) {
    const place = { kind: "file", path: file.path };
    const line = Number(file.line) || 0;
    const endLine = Number(file.endLine) || 0;
    if (file.deleted) {
        place.deleted = true;
    } else if (line > 0) {
        place.line = Math.floor(line);
        if (endLine > place.line) place.endLine = Math.floor(endLine);
    }
    const word = String(file.word || "").replace(/\s+/g, " ").trim();
    if (word) place.word = short(word, WORD_MAX);
    const rawExcerpt = file.excerpt;
    if (Array.isArray(rawExcerpt) ? rawExcerpt.length > 0 : Boolean(rawExcerpt)) {
        place.excerpt = clampExcerpt(rawExcerpt);
    }
    return place;
}

export function placeKey(place) {
    if (!place) return "";
    if (place.kind === "call") return `call|${place.use}|${place.pos}|${place.index || 0}`;
    const tail = place.deleted ? (place.excerpt || []).join("\n") : "";
    return `file|${place.path}|${place.line || 0}|${place.endLine || 0}|${place.deleted ? 1 : 0}|${place.word || ""}|${tail}`;
}

export function mergePlaces(first, second) {
    const out = [];
    const seen = new Set();
    for (const p of [...(first || []), ...(second || [])]) {
        if (!p) continue;
        const k = placeKey(p);
        if (seen.has(k)) continue;
        seen.add(k);
        out.push(p);
        if (out.length >= PLACES_MAX) break;
    }
    return out;
}

export function lineSuffix(place) {
    if (!place || place.kind !== "file") return "";
    if (place.deleted) return " · deleted";
    if (place.line > 0) return place.endLine > place.line ? `:${place.line}-${place.endLine}` : `:${place.line}`;
    return "";
}

function formatFileHead(place) {
    let head = `file ${place.path}${lineSuffix(place)}`;
    if (place.word) head += ` · "${escapeWord(place.word)}"`;
    return head;
}

function placeLines(place) {
    const head = place.kind === "file"
        ? formatFileHead(place)
        : `${place.tool} · ${place.arg}${place.failed ? " · failed" : ""} · use ${place.use} · pos ${place.pos}.${place.index}`;
    const excerpt = place.excerpt || [];
    return [
        `> [${head}]`,
        ...excerpt.map((line) => `> ${encodeExcerptLine(line)}`),
    ];
}

export function placesText(places, text = "") {
    const list = (Array.isArray(places) ? places : [places]).filter(Boolean);
    if (!list.length) return String(text || "");
    const quote = list.flatMap(placeLines).join("\n");
    return text ? `${quote}\n\n${text}` : quote;
}

export function placeText(place, text = "") {
    return placesText(place, text);
}

// Only headings starting at line 0 identify places. A quoted example or a
// heading with trailing words on its line remains ordinary Markdown.
export function readPlaces(text) {
    const lines = String(text || "").split("\n");
    const first = parseHeading(lines[0]);
    if (!first) return null;
    const places = [];
    let next = 0;
    while (next < lines.length) {
        const heading = parseHeading(lines[next]);
        if (!heading) break;
        next += 1;
        while (next < lines.length) {
            const cur = lines[next];
            if (cur === ">" || cur.startsWith("> ")) {
                if (parseHeading(cur)) break;
                const raw = cur === ">" ? "" : cur.slice(2);
                heading.excerpt.push(decodeExcerptLine(raw));
                next += 1;
                continue;
            }
            break;
        }
        places.push(heading);
    }
    if (next < lines.length && lines[next] !== "") return null;
    return {
        places,
        place: places[0],
        text: lines.slice(next + 1).join("\n"),
    };
}

export function readPlace(text) {
    return readPlaces(text);
}

function trimDraftLines(lines, word) {
    const nonEmpty = lines.filter((l) => l.trim().length > 0);
    const pad = nonEmpty.length
        ? Math.min(...nonEmpty.map((l) => (/^[ \t]*/.exec(l) || [""])[0].length))
        : 0;
    return lines.map((raw) => {
        const line = pad > 0 ? raw.slice(pad) : raw;
        if (word) {
            const at = line.indexOf(word);
            if (at >= 0 && at + word.length > 28) {
                const start = Math.max(0, at - Math.max(4, 24 - word.length));
                return (start > 0 ? "…" : "") + line.slice(start);
            }
        }
        return line;
    });
}

function markWord(text, word) {
    const raw = String(text || "");
    const needle = String(word || "");
    if (!needle) return raw;
    const at = raw.indexOf(needle);
    if (at < 0) return raw;
    return [raw.slice(0, at), html`<mark class="placeword">${needle}</mark>`, raw.slice(at + needle.length)];
}

export function PlaceCard({ place, draft = false, onRemove = null }) {
    const actions = useContext(PlaceContext);
    const open = actions && actions.open;
    const arg = place.arg && place.arg !== "—" ? ` · ${place.arg}` : "";
    const label = place.kind === "file"
        ? `${place.path.split("/").pop() || place.path}${lineSuffix(place)}`
        : `${place.tool}${arg}${place.failed ? " · failed" : ""}`;
    const excerpt = place.excerpt || [];
    const shownExcerpt = draft && place.kind === "file"
        ? trimDraftLines(excerpt.slice(0, 2), place.word)
        : excerpt;
    const excerptNode = shownExcerpt.length > 0 && html`<pre class="placeexcerpt">${shownExcerpt.map((line, i) => [
        i > 0 ? "\n" : null,
        place.word ? markWord(line, place.word) : line,
    ])}</pre>`;

    if (draft) {
        return html`<div class=${`placecard draft${place.failed ? " failed" : ""}`}
                         role=${open ? "button" : undefined}
                         tabIndex=${open ? 0 : undefined}
                         onClick=${open ? () => actions.open(place) : undefined}
                         onKeyDown=${open ? (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); actions.open(place); } } : undefined}>
            <span class="placehead">
                <span class="placeico">${place.kind === "file" ? Icon.file() : Icon.terminal()}</span>
                <span class="placelabel" title=${place.path || label}><bdi>${label}</bdi></span>
                ${onRemove && html`<button class="clipoff placex" type="button" aria-label="remove the place"
                    onClick=${(e) => { e.stopPropagation(); onRemove(); }}>${Icon.close()}</button>`}
            </span>
            ${excerptNode}
        </div>`;
    }

    const Tag = open ? "button" : "div";
    return html`<${Tag} class=${`placecard${place.failed ? " failed" : ""}`} type=${open ? "button" : undefined}
                      onClick=${open ? () => actions.open(place) : undefined}>
        <span class="placehead">
            <span class="placeico">${place.kind === "file" ? Icon.file() : Icon.terminal()}</span>
            <span class="placelabel" title=${place.path || label}><bdi>${label}</bdi></span>
        </span>
        ${excerptNode}
    <//>`;
}

export function PlaceCards({ places }) {
    if (!places || !places.length) return null;
    return html`<div class="placecards">${places.map((p, i) => html`<${PlaceCard} key=${`${placeKey(p)}:${i}`} place=${p} />`)}</div>`;
}
