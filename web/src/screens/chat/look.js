// The details sheet: background command output, the log of an observer,
// subagent letters, a project file.

import { useContext, useEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { BackHead, useBackClose } from "../../ui/back.js";
import { Gallery } from "../../ui/gallery.js";
import { Icon } from "../../ui/icons.js";
import { useToast } from "../../ui/toasts.js";
import * as copy from "./copy.js";
import { render } from "../../md.js";
import { LinkContext } from "../../links.js";
import { filePlace, PlaceContext } from "./place.js";
import { QuoteTip, useSelectionQuote } from "./quotetip.js";
import { FileBody } from "./filebody.js";
import { PhotoView } from "./photo.js";
import { usePicture } from "./shots.js";
import { isPage, PAGE_WHOLE, PAGE_WINDOW, pickView } from "./kinds.js";
import { bytes } from "../../format.js";
import { idParam } from "./api.js";
import { stampText } from "./labels.js";
import { isRemote, nodeURL } from "../../nodes.js";

export const LOOK_NAMES = {
    tasks: "background work",
    agents: "subagents",
    workflows: "workflow runs",
    workflow: "workflow run",
    arts: "published pages",
    briefs: "briefs",
    task: "command output",
    observer: "observer log",
    agent: "agent letters",
    file: "project file",
    artifact: "published page",
    brief: "brief",
    command: "command output",
    shell: "shell command",
    mcp: "MCP servers",
    status: "session info",
    commands: "commands",
    rename: "rename",
    role: "role",
    intent: "session messages",
    parent: "parent of the session",
    secret: "secret notepad",
    tools: "tools of the session",
    card: "session details",
    checklist: "checklist",
    request: "request",
};

export const WORK_LISTS = new Set(["tasks", "agents", "arts", "briefs", "workflows"]);

// pageLook reports whether a look is a page: a page is read as a document, the
// whole screen on a phone and a wide window at a desk, with its own way back.
export function pageLook(look) {
    return Boolean(look) && look.kind === "file" && isPage(look.path);
}

// fileURL asks for a window of a file: a page by the window of a page, since
// it is drawn only once it is read whole, and any other file by the default.
function fileURL(base, path, offset, name) {
    const at = offset > 0 ? `&offset=${offset}` : "";
    const span = isPage(name) ? `&bytes=${PAGE_WINDOW}` : "";
    return nodeURL(`/api/chat/file?${base}&path=${encodeURIComponent(path)}${at}${span}`);
}

function saveURL(base, path) {
    return nodeURL(`/api/chat/file/download?${base}&path=${encodeURIComponent(path)}`);
}

// baseOf is how the routes of the files of a conversation name it.
function baseOf(session, id) {
    return `session=${encodeURIComponent(session)}${idParam(id)}`;
}

// saveAs saves what an address holds under a name, the way a link with a
// download name does when it is pressed: a menu has no link of its own.
export function saveAs(href, name) {
    const link = document.createElement("a");
    link.href = href;
    link.download = name;
    document.body.append(link);
    link.click();
    link.remove();
}

// saverOf is how a file of the conversation is saved where no viewer is open,
// by the route the viewer saves it by; nothing without a session to ask.
export function saverOf(session, id) {
    if (!session) return null;
    return (file) => saveAs(saveURL(baseOf(session, id), file.path), file.name);
}

// openURL is the file as the browser shows it rather than saves it: the same
// route as saving, so the same check of the path against the directory of the
// conversation, and the service worker lets it past the same way.
function openURL(base, path) {
    return `${saveURL(base, path)}&inline=1`;
}

export function Look({ session, id, look, onBack, onClose, onFile, onQuote, back = false }) {
    const toast = useToast();
    const links = useContext(LinkContext);
    const placeActions = useContext(PlaceContext);
    const bodyRef = useRef(null);
    const [state, setState] = useState({ kind: "loading" });
    const [more, setMore] = useState({ busy: false, error: "" });
    // An observer's log is read as a background command's output is: its
    // end, again every few seconds while the sheet is open.
    const observer = look.kind === "observer";
    const task = look.kind === "task" || observer;
    const file = look.kind === "file";
    const gallery = file && Boolean(onClose);
    const quote = useSelectionQuote(bodyRef, gallery);
    const photo = look.shot;
    const imageBox = useRef(null);
    const picture = usePicture(photo?.src, imageBox, Boolean(photo));
    const [image, setImage] = useState({ w: 0, h: 0 });
    const base = baseOf(session, id);

    useBackClose(Boolean(onBack) && !gallery, onBack);

    useEffect(() => {
        let alive = true;
        setState({ kind: "loading" });
        setMore({ busy: false, error: "" });
        if (photo) {
            setState({ kind: picture.error ? "failed" : picture.url ? "ready" : "loading", name: look.name });
            return undefined;
        }
        const ask = async () => {
            const url = observer
                ? `/api/chat/observer?${base}&observer=${encodeURIComponent(look.id)}`
                : task
                ? `/api/chat/task?${base}&task=${encodeURIComponent(look.id)}`
                : file
                    ? fileURL(base, look.path, 0, look.path)
                    : `/api/chat/agent?${base}&name=${encodeURIComponent(look.name)}`;
            try {
                const r = await fetch(url);
                if (!r.ok) throw new Error((await r.text()).trim() || `response ${r.status}`);
                const data = await r.json();
                if (alive) setState({ ...data, kind: "ready", form: data.kind || "" });
            } catch (e) {
                if (alive) setState({ kind: "failed", error: String(e.message || e) });
            }
        };
        ask();
        if (!task) return () => { alive = false; };
        const timer = setInterval(() => {
            if (document.visibilityState === "visible") ask();
        }, 4000);
        return () => { alive = false; clearInterval(timer); };
    }, [session, id, look.kind, look.id, look.name, look.path, photo?.src, picture.url, picture.error]);

    const loadMore = async () => {
        if (!state.next || more.busy) return;
        setMore({ busy: true, error: "" });
        try {
            const r = await fetch(fileURL(base, look.path, state.next, state.name || look.path));
            if (!r.ok) throw new Error((await r.text()).trim() || `response ${r.status}`);
            const data = await r.json();
            setState((was) => ({
                ...was,
                text: (was.text || "") + (data.text || ""),
                next: data.next || 0,
                cut: Boolean(data.next),
            }));
            setMore({ busy: false, error: "" });
        } catch (e) {
            setMore({ busy: false, error: String(e.message || e) });
        }
    };

    // A page is drawn whole or not at all: half a document is a broken page,
    // so the rest of it is read without a press, up to what the panel draws.
    useEffect(() => {
        if (!file || state.kind !== "ready" || !(state.next > 0) || more.busy || more.error) return;
        if (pickView(state, state.name || look.path) !== "page" || state.size > PAGE_WHOLE) return;
        loadMore();
    }, [file, state.kind, state.next, more.busy, more.error]);

    const letters = state.letters || [];
    const who = html`
        <div class="chatwho">
                <h2>${observer ? "Observer" : task ? "Background command" : (file ? (photo ? look.name : state.name || look.path) : look.name)}</h2>
            <div class="chatsub">
                <span>${photo ? (image.w > 0 ? `${image.w} × ${image.h}` : "image")
                    : file ? (look.text || look.path) : (look.text || (observer ? "log" : task ? "output" : "agent letters"))}</span>
                ${file && state.size > 0 && html`<span class="sep">·</span><span>${bytes(state.size)}</span>`}
            </div>
        </div>
    `;
    const pick = state.kind === "ready" && file ? copy.filePick(state) : null;
    // Every kind of file is saved, an executable and a binary included: the one
    // the screen has nothing to show with is the one there is a reason to save.
    const save = state.kind === "ready" && file;
    const tools = (pick || save) && html`
        ${pick && html`
            <button type="button" class="mdcopy filecopy"
                    title="Copy the contents" aria-label="Copy the contents"
                    onClick=${() => copy.fileCopy(state, toast)}>${Icon.copy()}</button>
        `}
        ${save && html`
            <a class=${photo ? "pvget" : "mdcopy filecopy"} href=${photo ? picture.url : saveURL(base, look.path)}
               download=${state.name || look.path}
               title="Save the file" aria-label="Save the file">${photo ? "Save" : Icon.download()}</a>
        `}
    `;
    const group = (look.files || [look]).filter((entry) => (entry.path || entry.shot) && !entry.outside);
    const index = Math.max(0, group.findIndex((entry) => photo ? entry.shot?.src === photo.src : entry.path === look.path));
    const previous = onFile && index > 0 ? () => onFile(group[index - 1], group) : undefined;
    const next = onFile && index + 1 < group.length ? () => onFile(group[index + 1], group) : undefined;
    const takeLookQuote = (text, detail) => {
        const sel = document.getSelection();
        if (file && look.path && placeActions && placeActions.ask) {
            const rawLines = String((detail && detail.raw) || text || "").split(/\r?\n/);
            const targetPath = look.path.startsWith("/") ? look.path : (state.path || look.path);
            if (targetPath && targetPath.startsWith("/")) {
                placeActions.ask(filePlace({ path: targetPath, excerpt: rawLines }));
                if (sel) sel.removeAllRanges();
                if (onClose) onClose();
                return;
            }
        }
        if (onQuote) {
            onQuote(text);
            if (sel) sel.removeAllRanges();
        }
    };
    const showLookQuote = Boolean(gallery && quote && ((look.path && look.path.startsWith("/") && placeActions && placeActions.ask) || onQuote));
    const content = html`
        ${onBack && !gallery
            ? html`<${BackHead} back=${back} onBack=${onBack} label="to the list" tools=${tools}>${who}<//>`
            : html`<div class="sheethead">${who}${tools && html`<span class="sheettools">${tools}</span>`}</div>`}

        <div class="callbody" ref=${bodyRef} data-file=${file ? "" : undefined} onClick=${(event) => copy.fromClick(event, toast)}>
            ${observer && look.command && html`<pre class="lookcmd">${look.command}</pre>`}
            ${state.kind === "loading" && !photo && html`<p class="hint">Reading…</p>`}
            ${state.kind === "failed" && !photo && html`<p class="hint crit">${state.error}</p>`}
            ${state.kind === "ready" && task && html`
                ${state.cut && html`<p class="hint warn">Showing the tail: the ${observer ? "log" : "output"} is longer.</p>`}
                <pre class="callpre">${state.text || (observer ? "the command has printed nothing yet" : "nothing yet")}</pre>
            `}
            ${photo && html`<${PhotoView} url=${picture.url} error=${picture.error} name=${look.name}
                onImage=${setImage} onClose=${onClose} onPrevious=${previous} onNext=${next} />`}
            ${state.kind === "ready" && file && !photo && html`<${FileBody} state=${state} look=${look}
                open=${openURL(base, look.path)} remote=${isRemote(session)} more=${more} onMore=${loadMore}
                gallery=${gallery ? { onClose, onPrevious: previous, onNext: next } : undefined} />`}
            ${state.kind === "ready" && !task && !file && (letters.length === 0
                ? html`<p class="hint">The agent is working and has not reported yet.</p>`
                : letters.map((letter, n) => html`
                    <div class="letter" key=${n}>
                        ${letter.at && html`<div class="lat">${stampText(letter.at)}</div>`}
                        <div class="mmbody">${render(letter.text, { links })}</div>
                    </div>
                `))}
        </div>
    `;
    return gallery ? html`<${Gallery} label=${state.name || look.name || look.path} onClose=${onClose}
        index=${index} total=${group.length} onPrevious=${previous} onNext=${next}>
        ${content}
        ${showLookQuote && html`<${QuoteTip} quote=${quote} container=${bodyRef} onQuote=${takeLookQuote} />`}
    <//>` : content;
}
