// Context menus for repository files, folders, tabs, lines and selections.
import { html } from "../../html.js";
import { MenuItem, MenuList } from "../../ui/menu.js";
import { useToast } from "../../ui/toasts.js";
import { copyText } from "../chat/copy.js";
import { baseName } from "./tabs.js";

function lineLabel(line, endLine, deleted) {
    if (deleted) return "deleted";
    if (line > 0) return endLine > line ? `${line}–${endLine}` : `line ${line}`;
    return "this";
}

function lineRefText(path, line, endLine) {
    if (!line || line <= 0) return path;
    return endLine > line ? `${path}:${line}-${endLine}` : `${path}:${line}`;
}

export function RepoFileMenu({ path, abs, saveHref, canAsk, onAsk, onOpen }) {
    const toast = useToast();
    return html`<${MenuList} groups=${[
        [
            canAsk && html`<${MenuItem} key="ask" label="Ask about this" onPick=${onAsk} />`,
            html`<${MenuItem} key="open" label="Open" onPick=${onOpen} />`,
            html`<${MenuItem} key="copy" label="Copy the path" onPick=${() => copyText(abs || path, toast, "Path copied", abs || path)} />`,
        ],
        [
            saveHref && html`<a role="menuitem" class="pkrow" key="download" href=${saveHref} download=${baseName(path)}>
                <span class="pkbody"><span class="pkname">Download</span></span>
                <span class="pknum" aria-hidden="true"></span>
            </a>`,
        ],
    ]} />`;
}

export function RepoFolderMenu({ path, abs, canAsk, onAsk, onSearchInside }) {
    const toast = useToast();
    return html`<${MenuList} groups=${[[
        canAsk && html`<${MenuItem} key="ask" label="Ask about this" onPick=${onAsk} />`,
        html`<${MenuItem} key="search" label="Search inside" onPick=${onSearchInside} />`,
        html`<${MenuItem} key="copy" label="Copy the path" onPick=${() => copyText(abs || path, toast, "Path copied", abs || path)} />`,
    ]]} />`;
}

export function RepoTabMenu({ path, abs, canAsk, canCloseOthers, onAsk, onShowInTree, onClose, onCloseOthers }) {
    const toast = useToast();
    return html`<${MenuList} groups=${[
        [
            canAsk && html`<${MenuItem} key="ask" label="Ask about this" onPick=${onAsk} />`,
            html`<${MenuItem} key="copy" label="Copy the path" onPick=${() => copyText(abs || path, toast, "Path copied", abs || path)} />`,
            html`<${MenuItem} key="tree" label="Show in the tree" onPick=${onShowInTree} />`,
        ],
        [
            html`<${MenuItem} key="close" label="Close" onPick=${onClose} />`,
            html`<${MenuItem} key="others" label="Close the others" off=${canCloseOthers ? "" : "only one tab is open"} onPick=${onCloseOthers} />`,
        ],
    ]} />`;
}

export function RepoLineMenu({ path, line, endLine = 0, deleted = false, canAsk, branch, onAsk, onNote, onCopyRef }) {
    const label = lineLabel(line, endLine, deleted);
    const refText = !deleted && line > 0 ? lineRefText(path, line, endLine) : "";
    return html`<${MenuList} groups=${[[
        canAsk && html`<${MenuItem} key="ask" label=${`Ask about ${label}`} onPick=${onAsk} />`,
        branch && onNote && html`<${MenuItem} key="note" label="Add a note" onPick=${onNote} />`,
        refText && html`<${MenuItem} key="copy" label=${`Copy path:${line}${endLine > line ? `-${endLine}` : ""}`} onPick=${onCopyRef} />`,
    ]]} />`;
}

export function RepoSelectMenu({ sel, canAsk, branch, onAsk, onFindInProject, onCopy, onNote, onCopyRef }) {
    const label = sel.word
        ? `“${sel.word.length > 22 ? sel.word.slice(0, 21) + "…" : sel.word}”`
        : lineLabel(sel.line, sel.endLine, sel.deleted);
    const canFind = Boolean(sel.rawText && !sel.rawText.trim().includes("\n") && sel.rawText.trim());
    const refSuffix = !sel.deleted && sel.line > 0 ? `${sel.line}${sel.endLine > sel.line ? `-${sel.endLine}` : ""}` : "";
    return html`<${MenuList} groups=${[
        [
            canAsk && html`<${MenuItem} key="ask" label=${`Ask about ${label}`} onPick=${onAsk} />`,
            canFind && onFindInProject && html`<${MenuItem} key="find" label="Find in the project" onPick=${onFindInProject} />`,
            html`<${MenuItem} key="copy" label="Copy" onPick=${onCopy} />`,
        ],
        [
            branch && onNote && html`<${MenuItem} key="note" label="Add a note" onPick=${onNote} />`,
            refSuffix && html`<${MenuItem} key="copyref" label=${`Copy path:${refSuffix}`} onPick=${onCopyRef} />`,
        ],
    ]} />`;
}
