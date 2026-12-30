// Renders markdown from model answers into preact nodes.
//
// A block of code or a table carries its copy button over its corner rather
// than on a bar of its own, and a quote — often words to pass on, a comment
// to post — carries one in its corner; a list is prose and carries none. Code in a line
// is copied by a tap, and a block of code in a language the highlighter knows
// is coloured when it comes near the screen.
import { createContext } from "preact";
import { useContext, useEffect, useRef, useState } from "preact/hooks";

import { html } from "./html.js";
import { Icon } from "./ui/icons.js";
import { SideScroll } from "./ui/sidescroll.js";
import { highlight, kept, langOf } from "./hl.js";
import { MermaidBlock } from "./mermaid.js";
import { CodeRef, PathRef, TaskRef, looksLikeSession } from "./links.js";

// PathRoot carries the session's working directory to markdown rendered inside
// a conversation, so file:// references are labelled relative to it while
// keeping their decoded absolute path for the file preview.
export const PathRoot = createContext("");

// The address of a link may stand apart from its brackets, as in
// "[the report]( /srv/plans/README.md)": markdown allows the spaces, a model
// writes them, and a link that misses them is shown as its raw markup. The
// name of a link may hold brackets of its own, one pair deep, as in
// "[#12 [The title]](https://…)".
const INLINE = /(`[^`]+`)|(\*\*[^*]+\*\*)|(\*[^*\n]+\*)|!\[(?<alt>[^\]\n]*)\]\(\s*(?<src>[^)\s]+)\s*\)|\[(?<label>(?:[^[\]]|\[[^[\]]*\])+)\]\(\s*(?<href>[^)\s]+)\s*\)/g;

// SAFE_LINK is an address the panel makes a link of: the web's own schemes.
// The address comes from a model or a server, and any other scheme, pressed,
// would run in the panel's own page.
export const SAFE_LINK = /^https?:\/\//i;

const FILE_URI = /^file:\/\/([^/?#]*)(\/[^?#]*)(?:[?#].*)?$/i;

// parsePathRef splits a trailing :line or :line-endLine reference off a path.
export function parsePathRef(raw) {
    const str = String(raw || "");
    const m = /^(.+?):(\d+)(?:-(\d+))?$/.exec(str);
    if (!m) return { path: str, line: 0, endLine: 0 };
    const line = Number(m[2]);
    const endLine = m[3] ? Number(m[3]) : 0;
    return {
        path: m[1],
        line: line > 0 ? line : 0,
        endLine: endLine > line ? endLine : 0,
    };
}

// safeDecode decodes a URI component without throwing on stray percent signs.
export function safeDecode(raw) {
    const str = String(raw || "");
    if (!str.includes("%")) return str;
    try {
        return decodeURIComponent(str);
    } catch {
        return str;
    }
}

// headingSlug turns heading text (Latin or Cyrillic) into a GitHub-style fragment anchor.
export function headingSlug(text) {
    return String(text || "")
        .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
        .replace(/[`*~]/g, "")
        .toLowerCase()
        .trim()
        .replace(/[^\p{L}\p{N}_\s-]+/gu, "")
        .replace(/\s/g, "-") || "section";
}

// fileURIPath returns the decoded absolute path of a local file:// URI, or
// null for another scheme, a remote host, malformed encoding or a path with
// traversal or control characters.
export function fileURIPath(raw) {
    const match = FILE_URI.exec(String(raw || ""));
    if (!match) return null;
    const host = match[1];
    if (host && host.toLowerCase() !== "localhost") return null;
    // Reject encoded path separators before decoding so %2f cannot smuggle a
    // traversal segment past the raw path.
    if (/%2f/i.test(match[2])) return null;
    let decoded;
    try {
        decoded = decodeURIComponent(match[2]);
    } catch {
        return null;
    }
    if (!decoded.startsWith("/") || decoded.includes("\\") || /[\x00-\x1f\x7f]/.test(decoded)) return null;
    const parts = decoded.slice(1).split("/");
    if (parts.some((p) => !p || p === "." || p === "..")) return null;
    return decoded;
}

// shortFilePath strips root from path when path lies inside it, and returns
// path unchanged when it lies outside or no root is given.
export function shortFilePath(path, root) {
    const base = String(root || "").replace(/\/+$/, "");
    if (base && path.startsWith(`${base}/`)) return path.slice(base.length + 1);
    return path;
}

// FilePath renders a file:// reference as the path chip inline code paths use:
// labelled relative to the session's root, with the decoded absolute path in
// data-path so a tap opens the file preview through the existing handler.
function FilePath({ path, links = null }) {
    const root = useContext(PathRoot);
    const label = shortFilePath(path, root);
    if (links) return html`<${PathRef} path=${path} label=${label} />`;
    return html`<code class="path" data-path=${path}>${label}</code>`;
}

// imageNode never loads remote network URLs or unsafe schemes: only local
// paths passed through resolveImage become an <img>. Remote addresses stay
// clickable links and local paths without resolveImage open as file links.
function imageNode(alt, src, opts) {
    const raw = String(src || "").trim();
    const text = String(alt || raw || "");
    const links = opts && opts.links;
    if (!raw) return html`<span class="mdimg-off">${text}</span>`;
    if (SAFE_LINK.test(raw)) {
        return html`<a class="mdimg-off" href=${raw} target="_blank" rel="noopener noreferrer">${text}</a>`;
    }
    if (/^(?:data:|javascript:|vbscript:|\/\/)/i.test(raw)) {
        return html`<span class="mdimg-off">${text}</span>`;
    }
    if (opts && opts.resolveImage) {
        const url = opts.resolveImage(raw);
        if (!url) return html`<span class="mdimg-off">${text}</span>`;
        return html`<img class="mdimg" src=${url} alt=${alt || ""} loading="lazy" decoding="async" />`;
    }
    const canOpen = (p) => Boolean(links && links.openPath && (!links.canOpenPath || links.canOpenPath(p)));
    const file = fileURIPath(raw);
    if (file) {
        if (links) return canOpen(file) ? html`<${PathRef} path=${file} label=${text} />` : html`<span class="mdimg-off">${text}</span>`;
        return html`<code class="path" data-path=${file}>${text}</code>`;
    }
    const decoded = /%2f/i.test(raw) ? "" : safeDecode(raw);
    if (decoded && (isPath(decoded) || PATHLIKE.test(raw.replace(/%20/gi, "_")))) {
        if (links) return canOpen(decoded) ? html`<${PathRef} path=${decoded} label=${text} />` : html`<span class="mdimg-off">${text}</span>`;
        return html`<code class="path" data-path=${decoded}>${text}</code>`;
    }
    return html`<span class="mdimg-off">${text}</span>`;
}

// link is what a markdown link becomes. A web address opens in a tab of its
// own; a file:// URI or a path to a file becomes the path in code a tap opens
// the file by; any other address is shown as words, not followed.
function link(label, href, opts) {
    const links = opts && opts.links;
    const canOpen = (p) => Boolean(links && links.openPath && (!links.canOpenPath || links.canOpenPath(p)));
    if (SAFE_LINK.test(href)) return html`<a href=${href} target="_blank" rel="noopener noreferrer">${label}</a>`;
    if (opts && opts.doc && href.startsWith("#") && href.length > 1) {
        return html`<a class="mdanchor" href=${href} data-anchor=${safeDecode(href.slice(1))}>${label}</a>`;
    }
    const file = fileURIPath(href);
    if (file) {
        if (links && !canOpen(file)) return `${label} (${href})`;
        return html`<${FilePath} path=${file} links=${links} />`;
    }
    if (opts && opts.resolveFile) {
        const resolved = opts.resolveFile(href);
        if (resolved && resolved.path) {
            const ref = resolved.line > 0
                ? `${resolved.path}:${resolved.line}${resolved.endLine > resolved.line ? `-${resolved.endLine}` : ""}`
                : resolved.path;
            return html`<button type="button" class="mdrelpath" data-path=${ref}
                data-anchor=${resolved.anchor || undefined}>${label}</button>`;
        }
    }
    if (isPath(href)) {
        if (links) {
            return canOpen(href) ? html`<${PathRef} path=${href} label=${label} />` : `${label} (${href})`;
        }
        return html`<code class="path" data-path=${href}>${label}</code>`;
    }
    return `${label} (${href})`;
}

const BARE_URL = /(?:https?|file):\/\/[^\s<>"'`]+[^\s<>"'`.,;:!?)\]]/gi;

const PATHLIKE = /^(?:~\/|\.{0,2}\/)?(?:[\w.@+-]+\/)*[\w.@+-]+\.[A-Za-z][\w]{0,9}(?::\d+(?:-\d+)?)?$/;

// isPath reports whether the token looks like a path to a project file.
export function isPath(token) {
    if (!PATHLIKE.test(token)) return false;
    if (!token.includes("/")) return CODE_EXT.test(token);
    return true;
}

const CODE_EXT = /\.(js|css|go|py|sh|md|json|ya?ml|html|sql|txt|toml|ini|conf|mod|sum|env|jsonl|tsx?|jsx?)(:\d+(?:-\d+)?)?$/i;

const TASK_REF = /#([1-9]\d*)/g;
const TASK_LEAD = /^[\s(\[{«"'—–,]$/;
const TASK_TAIL = /^[\p{L}\p{N}_/#]$/u;

function linkTasks(text, links) {
    if (!links || !links.openTask) return text;
    const out = [];
    let last = 0;
    for (const m of text.matchAll(TASK_REF)) {
        const at = m.index;
        const digits = m[1];
        if (at > 0 && !TASK_LEAD.test(text[at - 1])) continue;
        const end = at + m[0].length;
        if (end < text.length && TASK_TAIL.test(text[end])) continue;
        if (digits.length === 6 || digits.length === 8) continue;
        const number = Number(digits);
        if (!links.task(number)) continue;
        if (at > last) out.push(text.slice(last, at));
        out.push(html`<${TaskRef} number=${number} />`);
        last = end;
    }
    if (!out.length) return text;
    if (last < text.length) out.push(text.slice(last));
    return out;
}

export function inline(text, opts = null) {
    const src = String(text);
    const out = [];
    const noTasks = Boolean(opts && opts.noTasks);
    const links = opts && opts.links;
    const pushText = (chunk) => {
        const linked = autolink(chunk, links);
        const parts = Array.isArray(linked) ? linked : [linked];
        for (const part of parts) {
            if (!noTasks && links && typeof part === "string") {
                const tasks = linkTasks(part, links);
                if (Array.isArray(tasks)) out.push(...tasks);
                else out.push(tasks);
            } else {
                out.push(part);
            }
        }
    };
    let last = 0;
    for (const m of src.matchAll(INLINE)) {
        if (m.index > last) pushText(src.slice(last, m.index));
        const token = m[0];
        if (token.startsWith("`")) {
            const body = token.slice(1, -1);
            out.push(isPath(body)
                ? (links ? html`<${PathRef} path=${body} label=${body} />` : html`<code class="path" data-path=${body}>${body}</code>`)
                : links && links.openSession && looksLikeSession(body) && links.session(body)
                ? html`<${CodeRef} text=${body} />`
                : html`<code class="copyable">${body}</code>`);
        } else if (token.startsWith("**")) {
            // What is set in bold or italics is text like any other: an address
            // or a link in it is followed, not shown as dead words.
            out.push(html`<b>${inline(token.slice(2, -2), opts)}</b>`);
        } else if (token.startsWith("*")) {
            out.push(html`<i>${inline(token.slice(1, -1), opts)}</i>`);
        } else if (token.startsWith("![")) {
            out.push(imageNode(m.groups.alt, m.groups.src, opts));
        } else {
            out.push(link(m.groups.label, m.groups.href, opts));
        }
        last = m.index + token.length;
    }
    if (last < src.length) pushText(src.slice(last));
    return out;
}

export function autolink(text, links = null) {
    const out = [];
    let last = 0;
    for (const m of text.matchAll(BARE_URL)) {
        // A scheme glued to a word or another scheme — such as
        // "javascript:file:///etc/hosts" — stays plain text.
        if (m.index > 0 && /[\w:/]/.test(text[m.index - 1])) continue;
        const raw = m[0];
        let node = null;
        if (SAFE_LINK.test(raw)) {
            node = html`<a href=${raw} target="_blank" rel="noopener noreferrer">${raw}</a>`;
        } else {
            const file = fileURIPath(raw);
            if (file && (!links || (links.openPath && (!links.canOpenPath || links.canOpenPath(file))))) {
                node = html`<${FilePath} path=${file} links=${links} />`;
            }
        }
        if (!node) continue;
        if (m.index > last) out.push(text.slice(last, m.index));
        out.push(node);
        last = m.index + raw.length;
    }
    if (!out.length) return text;
    if (last < text.length) out.push(text.slice(last));
    return out;
}

const TABLE_SPLIT = /^\|[\s:|-]+\|$/;

function cells(line) {
    return line.trim().replace(/^\||\|$/g, "").split("|").map((c) => c.trim());
}

// A cell is a number when, markup aside, it starts with one and holds only
// digits, what numbers are written with and short units in any script —
// "3261", "+37 / -3308", "28m 1s", "12 KB". A word that stands apart between
// two numbers joins them into a phrase, "3 of 5", and is no unit. A column is
// numeric when every cell that says something is.
const NUMBER_LEAD = /^[~≈<>≤≥±+\-−–]?\s*\d/;
const NUMBER_CHARS = /^[\p{L}\d\s.,:_/+\-−–→·×%()~≈<>≤≥±]*$/u;
const EMPTY = /^(?:|—|–|-|·|n\/a)$/i;

function isNumber(cell) {
    if (!NUMBER_LEAD.test(cell) || !NUMBER_CHARS.test(cell)) return false;
    for (const m of cell.matchAll(/\p{L}+/gu)) {
        if (m[0].length > 4) return false;
        const glued = /\d/.test(cell[m.index - 1] || "");
        const between = /^\s*\d/.test(cell.slice(m.index + m[0].length));
        if (!glued && between) return false;
    }
    return true;
}

function numeric(column) {
    let seen = 0;
    for (const raw of column) {
        const cell = String(raw || "").replace(/\*\*|`/g, "").trim();
        if (EMPTY.test(cell)) continue;
        if (!isNumber(cell)) return false;
        seen += 1;
    }
    return seen > 0;
}

// Code is the text of a block, coloured once it has come near the screen.
// Until then, and in a language the highlighter does not know, it is the
// plain text; what was coloured once is taken from what the highlighter kept.
function Code({ lang, children }) {
    const text = String(children == null ? "" : children);
    const box = useRef(null);
    const name = langOf(lang, text);
    const [pieces, setPieces] = useState(() => (name ? kept(name, text) : null));
    useEffect(() => {
        if (!name) {
            setPieces(null);
            return undefined;
        }
        const was = kept(name, text);
        if (was) {
            setPieces(was);
            return undefined;
        }
        setPieces(null);
        const el = box.current;
        if (!el || typeof IntersectionObserver === "undefined") {
            setPieces(highlight(name, text));
            return undefined;
        }
        const eye = new IntersectionObserver((seen) => {
            if (!seen.some((e) => e.isIntersecting)) return;
            eye.disconnect();
            setPieces(highlight(name, text));
        }, { rootMargin: "240px 0px" });
        eye.observe(el);
        return () => eye.disconnect();
    }, [name, text]);
    if (!pieces) return html`<code ref=${box}>${text}</code>`;
    return html`
        <code ref=${box} class=${`hl l-${name}`}>${pieces.map((p) => (typeof p === "string"
            ? p
            : html`<span class=${`hl-${p[0]}`}>${p[1]}</span>`))}</code>
    `;
}

export function render(text, opts) {
    const breaks = Boolean(opts && opts.breaks);
    const links = opts && opts.links;
    const withLines = Boolean(opts && opts.lines);
    const withDoc = Boolean(opts && (opts.doc || opts.lines));
    const shared = {
        ...(links ? { links } : {}),
        ...(opts && opts.doc ? { doc: true } : {}),
        ...(opts && opts.resolveImage ? { resolveImage: opts.resolveImage } : {}),
        ...(opts && opts.resolveFile ? { resolveFile: opts.resolveFile } : {}),
    };
    const inlineOpts = Object.keys(shared).length ? shared : null;
    const headingOpts = { ...shared, noTasks: true };
    const lineAttrs = (start, end) => (withLines ? { "data-line": start, "data-end-line": Math.max(start, end) } : {});
    const usedSlugs = new Set();
    const nextSlug = (raw) => {
        const base = headingSlug(raw);
        let slug = base;
        let n = 1;
        while (usedSlugs.has(slug)) {
            slug = `${base}-${n}`;
            n += 1;
        }
        usedSlugs.add(slug);
        return slug;
    };
    const lines = String(text || "").split("\n");
    const out = [];
    let i = 0;

    while (i < lines.length) {
        const line = lines[i];
        const block = line.trimStart();
        const startLine = i + 1;

        if (block.startsWith("```")) {
            const lang = block.slice(3).trim();
            const indent = line.length - block.length;
            const body = [];
            i += 1;
            while (i < lines.length && !lines[i].trimStart().startsWith("```")) {
                const row = lines[i++];
                // The fence's indent belongs to the list; any more is code.
                const pad = /^[ \t]*/.exec(row)[0].length;
                body.push(row.slice(Math.min(indent, pad)));
            }
            const endLine = Math.min(i + 1, lines.length);
            i += 1;
            const code = body.join("\n");
            if (lang.toLowerCase() === "mermaid") {
                out.push(html`<${MermaidBlock} text=${code} />`);
                continue;
            }
            const runnable = opts && opts.onRun && /^(sh|bash|shell|zsh|python|py|python3|)$/i.test(lang);
            out.push(html`
                <div class=${`mdcode${body.length === 1 ? " oneline" : ""}${runnable ? " runnable" : ""}`} ...${lineAttrs(startLine, endLine)}>
                    <pre><${Code} lang=${lang}>${code}<//></pre>
                    ${runnable && html`<button type="button" class="mdrun" onClick=${() => opts.onRun(code, lang)}
                        title="Run in the session" aria-label="Run in the session">${Icon.play()}</button>`}
                    <button type="button" class="mdcopy"
                        title="Copy the code" aria-label="Copy the code">${Icon.copy()}</button>
                </div>
            `);
            continue;
        }

        if (block.startsWith("|") && TABLE_SPLIT.test((lines[i + 1] || "").trim())) {
            const head = cells(line);
            const raw = [line, lines[i + 1]];
            i += 2;
            const rows = [];
            while (i < lines.length && lines[i].trimStart().startsWith("|")) {
                raw.push(lines[i]);
                rows.push(cells(lines[i++]));
            }
            const endLine = i;
            const right = cells(raw[1]).map((c) => /^:?-+:$/.test(c) && !/^:-+:$/.test(c));
            const cls = head.map((_, col) => (right[col] || numeric(rows.map((r) => r[col])) ? "mdnum" : undefined));
            out.push(html`
                <div class=${`mdtab${head.length <= 3 ? " mdfit" : ""}`} ...${lineAttrs(startLine, endLine)}>
                    <div class="mdtable">
                        <table>
                            <thead><tr>${head.map((c, col) => html`<th class=${cls[col]}>${hard(cellLines(c), inlineOpts)}</th>`)}</tr></thead>
                            <tbody>
                                ${rows.map((r, n) => html`<tr key=${n}>${r.map((c, col) => html`<td class=${cls[col]}>${hard(cellLines(c), inlineOpts)}</td>`)}</tr>`)}
                            </tbody>
                        </table>
                    </div>
                    <${SideScroll} />
                    <button type="button" class="mdcopy" data-md=${raw.join("\n")}
                        title="Copy the table" aria-label="Copy the table">${Icon.copy()}</button>
                </div>
            `);
            continue;
        }

        const heading = /^(#{1,4})\s+(.*)$/.exec(line);
        if (heading) {
            const level = Math.min(heading[1].length, 3);
            const id = withDoc ? nextSlug(heading[2]) : undefined;
            out.push(html`<div class=${`mdh mdh${level}`} id=${id} ...${lineAttrs(startLine, startLine)}>${inline(heading[2], headingOpts)}</div>`);
            i += 1;
            continue;
        }

        if (/^\s*(---|\*\*\*|___)\s*$/.test(line)) {
            out.push(html`<div class="mdrule" ...${lineAttrs(startLine, startLine)}></div>`);
            i += 1;
            continue;
        }

        if (/^\s*>\s?/.test(line)) {
            const quote = [];
            while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
                quote.push(lines[i].replace(/^\s*>\s?/, ""));
                i += 1;
            }
            const endLine = i;
            out.push(html`
                <blockquote class="mdquote" ...${lineAttrs(startLine, endLine)}>
                    <button type="button" class="mdcopy" data-md=${quote.join("\n")}
                        title="Copy the quote" aria-label="Copy the quote">${Icon.copy()}</button>
                    ${inline(quote.join(" "), inlineOpts)}
                </blockquote>
            `);
            continue;
        }

        const bullet = /^\s*([-*+])\s+/;
        const numbered = /^\s*(\d+)[.)]\s+/;
        const checkbox = /^\[([ xX])\]\s+(.*)$/;
        if (bullet.test(line) || numbered.test(line)) {
            const words = (it) => (breaks ? hard(it, inlineOpts) : inline(it.join(" "), inlineOpts));
            const depthOf = (row) => row.length - row.trimStart().length;
            const isItem = (row) => bullet.test(row) || numbered.test(row);
            // list reads the items that stand at the indent of its first line.
            // An item goes on with the lines after it, indented or not, until
            // a blank line or a line that starts something of its own; an item
            // indented past it is a list of its own inside it.
            const list = (from) => {
                const head = lines[from];
                const ordered = numbered.test(head);
                const mark = ordered ? numbered : bullet;
                const depth = depthOf(head);
                const items = [];
                let at = from;
                while (at < lines.length && mark.test(lines[at]) && depthOf(lines[at]) === depth) {
                    const first = lines[at].replace(mark, "");
                    const taskMatch = !ordered ? checkbox.exec(first) : null;
                    const item = {
                        words: [taskMatch ? taskMatch[2] : first],
                        task: taskMatch ? taskMatch[1].toLowerCase() === "x" : null,
                        kids: [],
                        start: at + 1,
                        end: at + 1,
                    };
                    at += 1;
                    while (at < lines.length) {
                        let next = at;
                        while (next < lines.length && !lines[next].trim()) next += 1;
                        if (next < lines.length && isItem(lines[next]) && depthOf(lines[next]) > depth) {
                            const inner = list(next);
                            item.kids.push(inner.node);
                            item.end = inner.next;
                            at = inner.next;
                            continue;
                        }
                        if (next > at || at >= lines.length || isItem(lines[at]) || starts(lines[at])) break;
                        item.words.push(lines[at].trim());
                        item.end = at + 1;
                        at += 1;
                    }
                    items.push(item);
                    let next = at;
                    while (next < lines.length && !lines[next].trim()) next += 1;
                    if (next > at && next < lines.length && mark.test(lines[next]) && depthOf(lines[next]) === depth) at = next;
                }
                const listEnd = items.length ? items[items.length - 1].end : from + 1;
                const li = (it, n) => (it.task !== null
                    ? html`<li key=${n} class="mdtask" ...${lineAttrs(it.start, it.end)}><span class=${`mdcheck${it.task ? " on" : ""}`} aria-hidden="true">${it.task ? Icon.check() : ""}</span><span class="mdtasktext">${words(it.words)}</span>${it.kids}</li>`
                    : html`<li key=${n} ...${lineAttrs(it.start, it.end)}>${words(it.words)}${it.kids}</li>`);
                const node = ordered
                    ? html`<ol class="mdlist" start=${Number(numbered.exec(head)[1])} ...${lineAttrs(from + 1, listEnd)}>${items.map(li)}</ol>`
                    : html`<ul class="mdlist" ...${lineAttrs(from + 1, listEnd)}>${items.map(li)}</ul>`;
                return { node, next: at };
            };
            const read = list(i);
            out.push(read.node);
            i = read.next;
            continue;
        }

        if (!line.trim()) {
            i += 1;
            continue;
        }

        const para = [line];
        i += 1;
        while (i < lines.length && lines[i].trim() && !starts(lines[i])
               && !bullet.test(lines[i]) && !numbered.test(lines[i])) {
            para.push(lines[i]);
            i += 1;
        }
        const endLine = i;
        out.push(html`<p ...${lineAttrs(startLine, endLine)}>${breaks ? hard(para, inlineOpts) : inline(para.join(" "), inlineOpts)}</p>`);
    }

    return out;
}

// starts says whether a line begins a block of its own — a fence, a table, a
// heading, a quote or a rule — and so ends the words before it.
function starts(line) {
    const block = line.trimStart();
    return block.startsWith("```") || block.startsWith("|") || /^(#{1,4})\s/.test(line) || /^\s*>/.test(line)
        || /^\s*(---|\*\*\*|___)\s*$/.test(line);
}

// dedent takes off the indent a letter came with as a whole: a report that
// arrives two spaces in has tables and fences that do not start a line.
export function dedent(text) {
    const raw = String(text || "");
    const lines = raw.split("\n");
    const pads = lines.filter((l) => l.trim()).map((l) => /^[ \t]*/.exec(l)[0].length);
    const cut = pads.length ? Math.min(...pads) : 0;
    return cut ? lines.map((l) => l.slice(cut)).join("\n") : raw;
}

// leadOf is the first thing a letter says: its first paragraph after the
// headings, which is what a reader decides by whether to open the rest.
export function leadOf(text) {
    const lines = String(text || "").split("\n");
    let i = 0;
    while (i < lines.length && (!lines[i].trim() || /^#{1,4}\s/.test(lines[i]))) i += 1;
    const para = [];
    while (i < lines.length && lines[i].trim() && !/^(```|\||#{1,4}\s|\s*[-*+]\s|\s*\d+[.)]\s|>)/.test(lines[i])) {
        para.push(lines[i]);
        i += 1;
    }
    return para.join("\n") || lines.find((l) => l.trim()) || "";
}

// cellLines splits a table cell at its <br> tags: a row stands on one line, so
// a break in a cell is written as the tag, as GitHub draws it. Only a tag
// outside code breaks the line; in code it is shown as written.
function cellLines(cell) {
    return String(cell).split(/(`[^`]+`)/)
        .map((part, n) => (n % 2 ? part : part.replace(/<br\s*\/?>/gi, "\n")))
        .join("")
        .split("\n");
}

function hard(lines, opts = null) {
    const out = [];
    for (let n = 0; n < lines.length; n++) {
        if (n) out.push(html`<br />`);
        out.push(inline(lines[n], opts));
    }
    return out;
}
