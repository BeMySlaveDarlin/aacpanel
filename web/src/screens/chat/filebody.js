// The viewer body: the contents of an open file — as a picture, a player, a page,
// a table or code.
import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { render } from "../../md.js";
import { highlight } from "../../code.js";
import { bytes } from "../../format.js";
import { useWide } from "../../ui/wide.js";
import { SideScroll } from "../../ui/sidescroll.js";
import { Photo, PhotoView } from "./photo.js";
import { filePageURL, MAX_ROWS, PAGE_WHOLE, pickView, sheet } from "./kinds.js";

// FileBody renders the contents of an open file. open is the address at which
// the browser shows the file in place: as a document of its own, for the kinds
// the screen does not draw itself, and as the source a view takes a file past
// the ceiling of the viewer from.
export function FileBody({ state, look, open, remote = false, more = {}, onMore, gallery }) {
    const name = state.name || look.path || "";
    const view = pickView(state, name);
    const remoteFile = Boolean(remote) || String(open || "").startsWith("/api/n/");
    if (view === "exec") return html`<${ExecPlate} state=${state} name=${name} />`;
    if (view === "toobig") {
        return html`
            <p class="hint warn">Too large to show in the panel: ${bytes(state.size)}.</p>
        `;
    }
    if (remoteFile && (view === "pdf" || view === "video" || view === "audio" || (view === "image" && !state.data))) {
        return html`<${RemoteDownload} name=${name} href=${downloadHref(open)} />`;
    }
    if (view === "image") {
        return html`<${Picture} state=${state} name=${name} open=${open} gallery=${gallery} />`;
    }
    if (view === "video" || view === "audio") {
        return html`<${Player} state=${state} open=${open} sound=${view === "audio"} />`;
    }
    if (view === "pdf") return html`<${Paper} state=${state} name=${name} open=${open} />`;
    if (view === "binary") {
        return html`<p class="hint warn">The file is binary — there is nothing to show it with.</p>`;
    }
    const text = state.text || "";
    return html`
        ${view === "page" && (state.next > 0
            ? html`<p class="hint">${state.size > PAGE_WHOLE
                ? `Too large to draw here: ${bytes(state.size)}. Save it and open it in the browser.`
                : `Reading the page… ${bytes(state.next)} of ${bytes(state.size)}`}</p>`
            : html`<${Page} text=${text} name=${name} open=${open} />`)}
        ${view === "doc" && html`<div class="mmbody doc">${render(text || "the file is empty")}</div>`}
        ${view === "sheet" && html`<${Sheet} text=${text} name=${name} />`}
        ${view === "code" && html`
            <pre class="callpre code">${text ? highlight(text, name) : "the file is empty"}</pre>
        `}
        ${state.next > 0 && view !== "page" && html`
            <div class="filemore">
                <button class="btn" type="button" onClick=${onMore} disabled=${more.busy}>
                    ${more.busy ? "Reading…" : "Show more"}
                </button>
                <span class="hint">${bytes(state.next)} of ${bytes(state.size)}</span>
            </div>
        `}
        ${more.error && html`<p class="hint crit">${more.error}</p>`}
    `;
}

function ExecPlate({ state, name }) {
    return html`
        <div class="fileexec">
            <p class="hint warn">An executable: the panel neither runs it nor shows it.</p>
            <dl class="fileface">
                <div><dt>name</dt><dd>${name}</dd></div>
                <div><dt>size</dt><dd>${bytes(state.size || 0)}</dd></div>
                ${state.mode && html`<div><dt>mode</dt><dd>${state.mode}</dd></div>`}
            </dl>
        </div>
    `;
}

function useBytes(data, media) {
    const [url, setUrl] = useState("");
    useEffect(() => {
        if (!data) {
            setUrl("");
            return undefined;
        }
        let object = "";
        try {
            const raw = atob(data);
            const buf = new Uint8Array(raw.length);
            for (let i = 0; i < raw.length; i += 1) buf[i] = raw.charCodeAt(i);
            object = URL.createObjectURL(new Blob([buf], { type: media || "application/octet-stream" }));
            setUrl(object);
        } catch {
            setUrl("");
        }
        return () => { if (object) URL.revokeObjectURL(object); };
    }, [data, media]);
    return url;
}

// useSource is where a file is shown from: its bytes when the viewer brought
// the file whole, and its address when the file is past the ceiling of that.
// From the address the browser fetches the file itself, a player and a PDF
// viewer by the ranges they need, so a large file is never held whole by the
// page nor by the service.
function useSource(state, open, media) {
    const held = useBytes(state.data, media);
    return state.data ? held : open;
}

export function Picture({ state, name, open: src, gallery }) {
    const url = useSource(state, src, state.media || "image/png");
    const [open, setOpen] = useState(false);
    if (gallery) return html`<${PhotoView} url=${url} name=${name} ...${gallery} />`;
    return html`
        <button class="filepic" type="button" onClick=${() => setOpen(true)}
                aria-label=${`open ${name} full screen`}>
            ${url && html`<img src=${url} alt=${name} decoding="async" />`}
        </button>
        ${open && html`<${Photo} url=${url} name=${name} head=${name} onClose=${() => setOpen(false)} />`}
    `;
}

// Player plays a sound or a clip. From the address it asks the panel for the
// ranges it plays as it plays them, so a film streams rather than loads.
export function Player({ state, open, sound }) {
    const url = useSource(state, open, state.media);
    if (!url) return html`<p class="hint">Reading…</p>`;
    return html`
        <div class=${sound ? "fileaudio" : "filevideo"}>
            ${sound
                ? html`<audio src=${url} controls preload="metadata"></audio>`
                : html`<video src=${url} controls playsinline preload="metadata"></video>`}
        </div>
        <p class="hint">If it does not play, the phone has no codec for it — save the file.</p>
    `;
}

// Paper shows a PDF. The wide screen draws it inside the page; the phone is
// sent to the viewer it has for the file, the same way the shells are told
// apart — by width. A phone browser has no viewer for a document embedded in
// a page: it draws a plate of its own whose "open" leads nowhere from inside
// the installed app, since the bytes live in a blob the app alone can see. A
// navigation of the browser's own to the file's address gives the phone a
// document it can hand over.
export function Paper({ state, name, open }) {
    const wide = useWide();
    if (wide) return html`<${PaperFrame} state=${state} name=${name} open=${open} />`;
    return html`<${PaperOpen} open=${open} />`;
}

function PaperFrame({ state, name, open }) {
    const url = useSource(state, open, state.media || "application/pdf");
    if (!url) return html`<p class="hint">Reading…</p>`;
    return html`
        <iframe class="filepdf" src=${url} title=${name}></iframe>
    `;
}

function PaperOpen({ open }) {
    return html`
        <div class="fileopen">
            <p class="hint">A PDF opens outside the panel, in the viewer the phone has for it.</p>
            <a class="btn primary" href=${open} target="_blank" rel="noopener">open</a>
        </div>
    `;
}

function downloadHref(open) {
    const raw = String(open || "");
    const qAt = raw.indexOf("?");
    if (qAt < 0) return raw;
    const query = new URLSearchParams(raw.slice(qAt + 1));
    query.delete("inline");
    const qs = query.toString();
    return `${raw.slice(0, qAt)}${qs ? `?${qs}` : ""}`;
}

function RemoteDownload({ name, href }) {
    return html`
        <div class="fileopen">
            <p class="hint">This file from a connected machine is available as a download.</p>
            <a class="btn primary" href=${href}>Download</a>
        </div>
    `;
}

export function Page({ text, name, open, bare = false }) {
    const [source, setSource] = useState(false);
    const frame = html`<iframe class="filehtml" sandbox="allow-scripts allow-downloads" allow="clipboard-write" referrerpolicy="no-referrer"
                               title=${name} src=${filePageURL(open)}></iframe>`;
    if (bare) return frame;
    return html`
        <div class="filetabs">
            <button type="button" class="chip" aria-pressed=${source ? "false" : "true"}
                    onClick=${() => setSource(false)}>page</button>
            <button type="button" class="chip" aria-pressed=${source ? "true" : "false"}
                    onClick=${() => setSource(true)}>source</button>
        </div>
        ${source
            ? html`<pre class="callpre code">${highlight(text, name)}</pre>`
            : frame}
    `;
}

export function Sheet({ text, name, numbered = false, totalRows = 0 }) {
    const rows = sheet(text, name);
    if (!rows.length) return html`<p class="hint">the file is empty</p>`;
    const [head, ...body] = rows;
    const numeric = numbered ? head.map((_, k) => body.length > 0 && body.every((r) => !r[k] || /^-?[\d\s.,%]+$/.test(String(r[k]).trim()))) : [];
    const clipped = (totalRows > rows.length) || rows.length >= MAX_ROWS;
    return html`
        <div class=${`filesheet${numbered ? " fv-sheet" : ""}`}>
            <table>
                <thead><tr data-line=${numbered ? 1 : undefined}>
                    ${numbered && html`<th class="fv-n"></th>`}
                    ${head.map((cell, n) => html`<th key=${n} class=${numeric[n] ? "num" : undefined}>${cell}</th>`)}
                </tr></thead>
                <tbody>
                    ${body.map((line, n) => html`
                        <tr key=${n} data-line=${numbered ? n + 2 : undefined}>
                            ${numbered && html`<td class="fv-n">${n + 2}</td>`}
                            ${line.map((cell, k) => html`<td key=${k} class=${numeric[k] ? "num" : undefined}>${cell}</td>`)}
                        </tr>
                    `)}
                </tbody>
            </table>
        </div>
        ${numbered && clipped && html`<p class="fv-cap">${totalRows > rows.length
            ? `rows 2–${rows.length} of ${totalRows}`
            : `first ${rows.length} rows`}</p>`}
        <${SideScroll} />
    `;
}
