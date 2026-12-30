// Files belong beside the conversation. At a desk the open file fills the
// middle over the composer with a row of tabs; the tree and search slide over
// from the right or pin into a resizable column. On a phone the file takes
// the screen with one back step to the conversation, while the tree and search
// open in a sheet above it.

import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { headingSlug, PathRoot, render, safeDecode } from "../../md.js";
import { bytes } from "../../format.js";
import { isRemote } from "../../nodes.js";
import { LinkContext, resolveProjectPath } from "../../links.js";
import { useBackClose } from "../../ui/back.js";
import { Icon } from "../../ui/icons.js";
import { useHoldMenu, useMenu, useOpenMenu } from "../../ui/menu.js";
import { Popover } from "../../ui/popover.js";
import { useColumnWidth } from "../../ui/resize.js";
import { Sheet } from "../../ui/sheet.js";
import { useToast } from "../../ui/toasts.js";
import { useWide } from "../../ui/wide.js";
import { copyText } from "../chat/copy.js";
import { Page, Paper, Picture, Player, Sheet as CsvSheet } from "../chat/filebody.js";
import { pickView } from "../chat/kinds.js";
import { filePlace, PlaceContext } from "../chat/place.js";
import { blameOf, changesOf, diffOf, fileOf, treeOf, useAsk } from "./data.js";
import { BlameLines } from "./blame.js";
import { FileLines, Hunk, SplitHunk } from "./lines.js";
import { RepoFileMenu, RepoLineMenu, RepoSelectMenu, RepoTabMenu } from "./menus.js";
import { NoteBox, NotesPane, noteAt, place, useReview } from "./notes.js";
import { FileFinder } from "./search.js";
import { readFileSelection, SelectionBar } from "./select.js";
import {
    absPath, baseName, BIG_LOG, chatBase, chatFileURL, convKey, defaultMode,
    dirOfPath, fileKind, hasBlameMenu, isLogPath, loadConvTabs, modesFor,
    openFileURL, patchTab, saveConvTabs, saveFileURL, touchTab, usePinned,
} from "./tabs.js";
import { FileMarks, TreePane } from "./tree.js";

const WINDOW = 200;
const MD_LINES = 4000;
const CSV_LINES = 401;

function windowFor(line) {
    if (!line || line < 1) return 1;
    return Math.floor((line - 1) / WINDOW) * WINDOW + 1;
}

const NO_NOTES = { notes: [], picked: null, onPick: null, composer: null };

function isMissingError(err) {
    const msg = String((err && err.message) || err || "");
    return (err && err.status === 404) || /no such file|not opened|does not exist/i.test(msg);
}

export function useRepo({ cwd, name, id = "", onFile }) {
    const wide = useWide();
    const key = convKey(id, name, cwd);
    const [open, setOpen] = useState(false);
    const [tabState, setTabState] = useState(() => ({ key, file: "", ...loadConvTabs(key) }));
    const [searchState, setSearchState] = useState(() => ({ key, q: "", scope: "", expanded: {} }));
    const [side, setSide] = useState("files");
    const [listTabId, setListTabId] = useState("files");
    const [base, setBase] = useState("");
    const [wrap, setWrap] = useState(true);
    const [focus, setFocus] = useState(0);
    const [picked, setPicked] = useState(null);
    const [jump, setJump] = useState(null);
    const [pinned, setPinned] = usePinned();
    const [dirs, setDirs] = useState({});
    const [expanded, setExpanded] = useState(() => new Set());
    const dirsRef = useRef({});
    const cwdRef = useRef(cwd);
    const mainRef = useRef(null);

    const sameKey = tabState.key === key;
    const tabs = sameKey ? tabState.tabs : [];
    const last = sameKey ? tabState.last : "";
    const file = sameKey ? tabState.file : "";
    const sameSearch = searchState.key === key;
    const searchQ = sameSearch ? searchState.q : "";
    const searchScope = sameSearch ? searchState.scope : "";
    const searchExpanded = sameSearch ? searchState.expanded : {};

    useEffect(() => {
        setTabState((was) => (was.key === key ? was : { key, file: "", ...loadConvTabs(key) }));
        setSearchState((was) => (was.key === key ? was : { key, q: "", scope: "", expanded: {} }));
        setPicked(null);
        setJump(null);
    }, [key]);

    useEffect(() => {
        if (tabState.key !== key) return;
        saveConvTabs(key, tabState.tabs, tabState.last);
    }, [key, tabState]);

    const setFile = useCallback((nextFile) => {
        setTabState((was) => {
            if (was.key !== key) return was;
            const resolved = typeof nextFile === "function" ? nextFile(was.file) : nextFile;
            return resolved === was.file ? was : { ...was, file: resolved };
        });
    }, [key]);

    const setSearchQ = useCallback((q) => {
        setSearchState((was) => {
            if (was.key !== key) return { key, q, scope: "", expanded: {} };
            const changed = was.q.trim() !== q.trim();
            return { ...was, key, q, expanded: changed ? {} : was.expanded };
        });
    }, [key]);

    const setSearchScope = useCallback((scope) => {
        setSearchState((was) => {
            if (was.key !== key) return { key, q: "", scope, expanded: {} };
            return { ...was, key, scope, expanded: {} };
        });
    }, [key]);

    const setSearchExpanded = useCallback((next) => {
        setSearchState((was) => {
            const baseExp = was.key === key ? was.expanded : {};
            const resolved = typeof next === "function" ? next(baseExp) : next;
            return { key, q: was.key === key ? was.q : "", scope: was.key === key ? was.scope : "", expanded: resolved };
        });
    }, [key]);

    useEffect(() => {
        if (cwdRef.current === cwd) return;
        cwdRef.current = cwd;
        dirsRef.current = {};
        setDirs({});
        setExpanded(new Set());
    }, [cwd]);

    const loadDir = useCallback((dirPath) => {
        if (!cwd || dirsRef.current[dirPath]) return;
        dirsRef.current[dirPath] = true;
        setDirs((was) => ({ ...was, [dirPath]: { kind: "loading" } }));
        const target = cwd;
        treeOf(target, dirPath)
            .then((data) => {
                if (cwdRef.current !== target) return;
                setDirs((was) => ({ ...was, [dirPath]: { kind: "ready", data } }));
            })
            .catch((e) => {
                if (cwdRef.current !== target) return;
                setDirs((was) => ({ ...was, [dirPath]: { kind: "failed", error: String(e.message || e) } }));
            });
    }, [cwd]);

    const [changes, reloadChanges] = useAsk(() => changesOf(cwd, base), [cwd, base], Boolean(cwd));
    const changesKind = useRef(changes.kind);
    changesKind.current = changes.kind;
    const wasOpen = useRef(open);
    useEffect(() => {
        const opened = open && !wasOpen.current;
        wasOpen.current = open;
        if (opened && cwd && changesKind.current !== "loading") reloadChanges();
    }, [open, cwd, reloadChanges]);

    const data = changes.kind === "ready" ? changes.data : null;
    const plain = Boolean(data && data.noRepo);
    const rev = data && !plain ? data.rev || "" : "";
    const revReady = changes.kind === "ready" || changes.kind === "failed";
    const review = useReview(cwd, data && !plain ? name : "", base);
    const [adrift, setAdrift] = useState({});
    const onStale = useCallback((path, ids) => {
        setAdrift((was) => {
            const now = [...ids].sort();
            if ((was[path] || []).join(" ") === now.join(" ")) return was;
            return { ...was, [path]: now };
        });
    }, []);
    const stale = useMemo(() => new Set(Object.values(adrift).flat()), [adrift]);

    const openFile = useCallback((path, opts = null) => {
        if (!path) return;
        const patch = {};
        if (opts) {
            if (opts.mode) patch.mode = opts.mode;
            if (opts.first != null) patch.first = opts.first;
            if (opts.tail != null) patch.tail = opts.tail;
            if (opts.line) {
                patch.first = windowFor(opts.line);
                patch.tail = false;
                patch.scroll = 0;
            }
        }
        setTabState((was) => {
            const cur = was.key === key ? was : { key, file: "", ...loadConvTabs(key) };
            return {
                key,
                file: path,
                tabs: touchTab(cur.tabs, path, Object.keys(patch).length ? patch : null),
                last: path,
            };
        });
        setPicked(null);
        setJump(opts && (opts.line || opts.anchor)
            ? { path, line: opts.line || 0, endLine: opts.endLine || 0, quote: opts.quote, anchor: opts.anchor || "", on: Date.now() }
            : null);
        setSide("files");
        if (!wide || !pinned) setOpen(false);
        if (onFile) onFile();
    }, [key, wide, pinned, onFile]);

    const openAt = useCallback((path, line, quote, endLine = 0) => {
        openFile(path, { line, endLine, quote, mode: "file" });
        setPicked({ path, line, endLine: endLine > line ? endLine : 0, quote });
    }, [openFile]);

    const closeTab = useCallback((path) => {
        setTabState((was) => {
            if (was.key !== key) return was;
            const idx = was.tabs.findIndex((t) => t.path === path);
            if (idx < 0) return was;
            const nextTabs = was.tabs.filter((t) => t.path !== path);
            const fallback = nextTabs[Math.min(idx, nextTabs.length - 1)];
            const nextLast = was.last === path ? (fallback ? fallback.path : "") : was.last;
            const nextFile = was.file === path ? (fallback ? fallback.path : "") : was.file;
            return { key, file: nextFile, tabs: nextTabs, last: nextLast };
        });
        setPicked((was) => (was && was.path === path ? null : was));
    }, [key]);

    const closeOtherTabs = useCallback((keepPath) => {
        setTabState((was) => {
            if (was.key !== key) return was;
            const kept = was.tabs.filter((t) => t.path === keepPath);
            if (!kept.length) return was;
            return { key, file: keepPath, tabs: kept, last: keepPath };
        });
        setPicked((was) => (was && was.path !== keepPath ? null : was));
    }, [key]);

    const searchInFolder = useCallback((dirPath) => {
        setSearchState({ key, q: "", scope: dirPath, expanded: {} });
        setSide("files");
        setOpen(true);
        setFocus((n) => n + 1);
    }, [key]);

    const findInProject = useCallback((text) => {
        setSearchState({ key, q: String(text || "").trim(), scope: "", expanded: {} });
        setSide("files");
        setOpen(true);
        setFocus((n) => n + 1);
    }, [key]);

    const showInTree = useCallback((path) => {
        setSearchState({ key, q: "", scope: "", expanded: {} });
        setSide("files");
        setListTabId("files");
        setOpen(true);
        if (path && path.includes("/")) {
            const parts = path.split("/").slice(0, -1);
            const ancestors = parts.map((_, i) => parts.slice(0, i + 1).join("/"));
            ancestors.forEach((p) => loadDir(p));
            setExpanded((was) => {
                const next = new Set(was);
                ancestors.forEach((p) => next.add(p));
                return next;
            });
        }
    }, [key, loadDir]);

    const updateTab = useCallback((path, patch) => {
        setTabState((was) => {
            if (was.key !== key) return was;
            const next = patchTab(was.tabs, path, patch);
            return next === was.tabs ? was : { ...was, tabs: next };
        });
    }, [key]);

    const held = picked && !review.sentAt ? noteAt(review.notes, picked.path, picked.line, picked.quote, picked.endLine || 0) : null;
    const composer = picked && html`
        <${NoteBox} key=${`${picked.path}:${picked.line}:${picked.endLine || 0}`} note=${held} quote=${picked.quote}
            line=${picked.line} endLine=${picked.endLine || 0}
            onSave=${(text) => { review.add(picked.path, picked.line, picked.quote, text, picked.endLine || 0); setPicked(null); }}
            onRemove=${() => { if (held) review.remove(held.id); setPicked(null); }}
            onClose=${() => setPicked(null)} />
    `;
    const noting = plain ? NO_NOTES : {
        notes: review.notes, picked, composer,
        onPick: (path, line, quote, kind = "ctx", endLine = 0) => setPicked((was) => was && was.path === path && was.line === line && (was.endLine || 0) === (endLine || 0) && String(was.quote || "").split("\n")[0] === String(quote || "").split("\n")[0]
            ? null : { path, line, endLine: endLine > line ? endLine : 0, quote, kind }),
    };

    // Browser back on desktop leaves the file for the feed while keeping tabs.
    // On a phone one back step returns straight from the file to the conversation.
    useBackClose(Boolean(file), () => setFile(""));

    useEffect(() => {
        if (!wide || !cwd) return undefined;
        const keyHandler = (e) => {
            if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
                e.preventDefault();
                setOpen(true);
                setSide("files");
                setFocus((n) => n + 1);
            } else if (e.key === "Escape" && open && !pinned && !document.querySelector(".dkpop, .fvb-pop")) {
                const target = e.target;
                const finder = target && target.classList && target.classList.contains("cdfindin") && target.value;
                if (!finder) {
                    e.preventDefault();
                    setOpen(false);
                }
            }
        };
        window.addEventListener("keydown", keyHandler);
        return () => window.removeEventListener("keydown", keyHandler);
    }, [wide, cwd, open, pinned]);

    const toggleFiles = useCallback(() => {
        if (!wide && !file && tabs.length > 0) {
            const target = last && tabs.some((t) => t.path === last) ? last : tabs[0].path;
            openFile(target);
            return;
        }
        setOpen((v) => !v);
    }, [wide, file, tabs, last, openFile]);

    return {
        key, cwd, name, id, wide, open, setOpen, toggleFiles,
        tabs, last, file, setFile, side, setSide, listTabId, setListTabId, base, setBase,
        wrap, setWrap, focus, pinned, setPinned, dirs, loadDir, expanded, setExpanded,
        searchQ, setSearchQ, searchScope, setSearchScope, searchExpanded, setSearchExpanded,
        mainRef, changes, reloadChanges, data, plain, rev, revReady,
        review, noting, jump, stale, onStale, openFile, openAt, closeTab, closeOtherTabs,
        searchInFolder, findInProject, showInTree, updateTab,
    };
}

export function FilesButton({ repo }) {
    if (!repo.cwd) return null;
    const count = !repo.plain && repo.data ? repo.data.total : 0;
    return html`
        <button class=${`cdfilesbutton ${repo.wide ? "dktab" : "pfiles"}${repo.open ? " on" : ""}`}
                type="button" aria-label="Files" aria-expanded=${repo.open}
                onClick=${repo.toggleFiles}>
            ${Icon.files()}${repo.wide ? html`<span>Files${count ? ` · ${count} changed` : ""}</span>`
                : count ? html`<span class="cdfilescount">${count}</span>` : null}
        </button>
    `;
}

export function RepoView({ repo, label = "", feed, children, onSend, onConversation }) {
    const { key, cwd, wide, open, file, side, data, plain, review, noting, pinned, tabs } = repo;
    const column = useColumnWidth({ key: "aacpanel.desktop.files", min: 14, max: 36, side: "left", half: true, label: "Resize files column" });
    const changed = data && !plain && (data.files || []).find((f) => f.path === file);
    const activeTab = tabs.find((t) => t.path === file) || null;
    const fileShown = Boolean(file);
    const notesShown = open && side === "notes" && !plain;
    const root = (data && data.root) || cwd;

    // Close the unpinned desktop overlay when clicking outside it and outside its button.
    useEffect(() => {
        if (!wide || !open || pinned) return undefined;
        const onDown = (e) => {
            const el = e.target;
            if (!(el instanceof Element)) return;
            if (el.closest(".cdside") || el.closest(".cdfilesbutton") || el.closest(".dkpop")) return;
            repo.setOpen(false);
        };
        document.addEventListener("pointerdown", onDown, true);
        return () => document.removeEventListener("pointerdown", onDown, true);
    }, [wide, open, pinned, repo.setOpen]);

    const onSay = useCallback(() => {
        repo.setFile("");
        const focusComposer = () => {
            const scope = repo.mainRef.current ? repo.mainRef.current.closest(".cdmain") : null;
            const el = scope
                ? scope.querySelector(".composerbox textarea")
                : document.querySelector(".composerbox textarea");
            if (el) el.focus();
        };
        focusComposer();
        requestAnimationFrame(focusComposer);
    }, [repo.setFile, repo.mainRef]);

    const panelBody = html`
        <div class="cdsidebody" hidden=${notesShown}>
            <${FilesPane} repo=${repo} />
        </div>
        ${notesShown && html`
            <div class="cdsidebody">
                <button class="cdcontrol cdbackfiles" type="button" onClick=${() => repo.setSide("files")}>‹ Files</button>
                <${NotesPane} review=${review} wide=${wide} stale=${repo.stale}
                             onOpen=${repo.openAt} onSend=${onSend} />
            </div>
        `}
    `;

    const drawerBranch = data && !plain && html`
        <div class="cdbranch">
            <b>${data.branch}</b>
            <span>${(data && data.total) || 0} changed</span>
            ${(data.base || repo.base) && html`
                <button class="cdcontrol cdbasepick" type="button" onClick=${() => repo.setBase(repo.base ? "" : data.base)}
                        title=${`comparison base from ${data.baseFrom || "project"}: ${data.base || repo.base}`}>
                    vs ${shortBase(data.base || repo.base)}
                </button>
            `}
        </div>
    `;

    return html`
        <div class=${`cdsession vb${wide && pinned ? " pinned" : ""}${wide && open && pinned ? " sideopen" : ""}`}>
            <div class="cdmain">
                <div class="cdstage">
                    <div class="cdviewslot" ref=${repo.mainRef}>
                        <div class="cdfeedslot" hidden=${fileShown}>${feed}</div>
                        ${fileShown && activeTab && html`
                            <div class=${`cdfileview fv${repo.wrap ? " wrap" : ""}`}>
                                ${wide && tabs.length > 0 && html`
                                    <${TabBar} tabs=${tabs} active=${file} root=${root} session=${repo.name} id=${repo.id}
                                        onPick=${repo.openFile} onClose=${repo.closeTab} onCloseOthers=${repo.closeOtherTabs}
                                        onShowInTree=${repo.showInTree} />
                                `}
                                <${FileBody} key=${`${key}:${file}`} cwd=${cwd} root=${root} session=${repo.name} id=${repo.id} label=${label || repo.name}
                                    path=${file} tab=${activeTab} onTabPatch=${(patch) => repo.updateTab(file, patch)}
                                    onMissing=${repo.closeTab} onOpenFile=${repo.openFile} onFindInProject=${repo.findInProject}
                                    base=${repo.base} rev=${repo.rev} revReady=${repo.revReady} changesGen=${repo.changes.gen}
                                    wide=${wide} branch=${Boolean(data) && !plain} changed=${changed} totalChanged=${!plain && data ? data.total : 0}
                                    noting=${noting} notes=${noting.notes} onStale=${repo.onStale} onStaleRev=${repo.reloadChanges}
                                    jump=${repo.jump} onConversation=${onConversation}
                                    onFeed=${() => repo.setFile("")}
                                    onOpenFiles=${() => { repo.setSide("files"); repo.setOpen(true); }}
                                    onSay=${onSay}
                                    onNotes=${() => { repo.setOpen(true); repo.setSide("notes"); }}
                                    wrap=${repo.wrap} onWrap=${() => repo.setWrap((w) => !w)} />
                            </div>
                        `}
                    </div>
                    ${cwd && wide && html`
                        <aside class="cdside" aria-label="Files" ref=${column.ref}
                               style=${pinned && column.width !== null ? `--files-width:${column.width}rem` : undefined}
                               hidden=${!open}>
                            ${pinned && column.edge}
                            <div class="fvb-drawhead">
                                ${drawerBranch}
                                <button class="cdcontrol cdpin" type="button" aria-pressed=${pinned ? "true" : "false"}
                                        onClick=${() => repo.setPinned((p) => !p)}>${pinned ? "Pinned" : "Pin"}</button>
                                <button class="iconbtn" type="button" aria-label="close Files" onClick=${() => repo.setOpen(false)}>${Icon.close()}</button>
                            </div>
                            ${panelBody}
                        </aside>
                    `}
                </div>
                ${children}
            </div>
            ${cwd && !wide && html`
                <${Sheet} open=${open} onClose=${() => repo.setOpen(false)} label="Files" tall>
                    ${panelBody}
                    ${!notesShown && !repo.searchQ.trim() && drawerBranch}
                <//>
            `}
        </div>
    `;
}

function shortBase(comparison) {
    return /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/i.test(comparison)
        ? comparison.slice(0, 7) : comparison.replace(/^refs\/(?:heads|remotes|tags)\//, "");
}

function TabItem({ tab, active, canCloseOthers, root, onPick, onClose, onCloseOthers, onShowInTree, onKeyDown }) {
    const placeActions = useContext(PlaceContext);
    const ref = useRef(null);
    const nm = baseName(tab.path);
    const abs = absPath(root, tab.path);
    const canAsk = Boolean(placeActions && placeActions.ask);
    const menu = useHoldMenu(ref, RepoTabMenu, {
        path: tab.path, abs, canAsk, canCloseOthers,
        onAsk: () => canAsk && placeActions.ask(filePlace({ path: abs })),
        onShowInTree: () => onShowInTree(tab.path),
        onClose: () => onClose(tab.path),
        onCloseOthers: () => onCloseOthers(tab.path),
    }, `tab ${nm}`);
    return html`<div class=${`fvb-tab${active ? " on" : ""}`} ref=${ref} ...${menu} role="presentation"
                     onMouseDown=${(e) => { if (e.button === 1) e.preventDefault(); }}
                     onAuxClick=${(e) => { if (e.button === 1) { e.preventDefault(); onClose(tab.path); } }}>
        <button class="fvb-tabbtn" type="button" role="tab"
                aria-selected=${active ? "true" : "false"}
                tabIndex=${active ? 0 : -1}
                title=${tab.path}
                onKeyDown=${onKeyDown}
                onClick=${() => onPick(tab.path)}>${nm}</button>
        <button class="fvb-tabx" type="button" aria-label=${`close ${nm}`}
                onClick=${(e) => { e.stopPropagation(); onClose(tab.path); }}>${Icon.close()}</button>
    </div>`;
}

function TabBar({ tabs, active, root, onPick, onClose, onCloseOthers, onShowInTree }) {
    const move = (e, idx) => {
        let next = -1;
        if (e.key === "ArrowRight") next = (idx + 1) % tabs.length;
        else if (e.key === "ArrowLeft") next = (idx - 1 + tabs.length) % tabs.length;
        else if (e.key === "Home") next = 0;
        else if (e.key === "End") next = tabs.length - 1;
        if (next < 0) return;
        e.preventDefault();
        onPick(tabs[next].path);
        const list = e.currentTarget.closest('[role="tablist"]');
        const btns = list ? list.querySelectorAll('[role="tab"]') : null;
        if (btns && btns[next]) btns[next].focus();
    };
    return html`
        <div class="fvb-tabs" role="tablist" aria-label="open files">
            ${tabs.map((t, i) => html`<${TabItem} key=${t.path} tab=${t} active=${t.path === active}
                canCloseOthers=${tabs.length > 1} root=${root} onPick=${onPick} onClose=${onClose}
                onCloseOthers=${onCloseOthers} onShowInTree=${onShowInTree} onKeyDown=${(e) => move(e, i)} />`)}
        </div>
    `;
}

function ChangedFileRow({ file, active, menuProps, onPick }) {
    const ref = useRef(null);
    const menu = useHoldMenu(ref, RepoFileMenu, menuProps, `file ${baseName(file.path)}`);
    return html`<button ref=${ref} ...${menu} class=${`cdchangedfile${active ? " on" : ""}`} type="button"
            data-path=${file.path} aria-current=${active ? "true" : undefined} onClick=${() => onPick(file.path)}>
        <span class="cdchangedname"><b>${baseName(file.path)}</b><small>${dirOfPath(file.path) || "/"}</small></span>
        <${FileMarks} file=${file} />
    </button>`;
}

function OpenTabRow({ tab, active, canCloseOthers, root, onPick, onClose, onCloseOthers, onShowInTree }) {
    const placeActions = useContext(PlaceContext);
    const ref = useRef(null);
    const abs = absPath(root, tab.path);
    const canAsk = Boolean(placeActions && placeActions.ask);
    const menu = useHoldMenu(ref, RepoTabMenu, {
        path: tab.path, abs, canAsk, canCloseOthers,
        onAsk: () => canAsk && placeActions.ask(filePlace({ path: abs })),
        onShowInTree: () => onShowInTree(tab.path),
        onClose: () => onClose(tab.path),
        onCloseOthers: () => onCloseOthers(tab.path),
    }, `tab ${baseName(tab.path)}`);
    return html`<div ref=${ref} ...${menu} class=${`fvb-openrow${active ? " on" : ""}`}>
        <button type="button" class="fv-name" onClick=${() => onPick(tab.path)}>
            <b>${baseName(tab.path)}</b>
            <span class="fv-dir"><bdi>${dirOfPath(tab.path) || "/"}</bdi></span>
        </button>
        <button class="clipoff" type="button" aria-label=${`close ${baseName(tab.path)}`}
                onClick=${() => onClose(tab.path)}>${Icon.close()}</button>
    </div>`;
}

function FilesPane({ repo }) {
    const placeActions = useContext(PlaceContext);
    const canAsk = Boolean(placeActions && placeActions.ask);
    const { data, plain, changes, tabs, file, wide, listTabId, setListTabId } = repo;
    const files = data && !plain ? data.files || [] : [];
    const total = (data && data.total) || 0;
    const root = (data && data.root) || repo.cwd;
    const cbase = chatBase(repo.name, repo.id);
    const fileMenuProps = (p) => {
        const abs = absPath(root, p);
        return {
            path: p, abs, saveHref: saveFileURL(cbase, abs), canAsk,
            onAsk: () => canAsk && placeActions.ask(filePlace({ path: abs })),
            onOpen: () => repo.openFile(p),
        };
    };
    const folderMenuProps = (p) => {
        const abs = absPath(root, p);
        return {
            path: p, abs, canAsk,
            onAsk: () => canAsk && placeActions.ask(filePlace({ path: abs })),
            onSearchInside: () => repo.searchInFolder(p),
        };
    };
    const listTab = (id, label) => html`
        <button class="cdcontrol cdlisttab" type="button" role="tab" data-tab=${id}
                aria-selected=${listTabId === id ? "true" : "false"} onClick=${() => setListTabId(id)}>${label}</button>
    `;
    const searching = Boolean(repo.searchQ.trim());
    const showOpen = !searching && tabs.length > 0 && (!wide || !file);
    return html`
        <${FileFinder} cwd=${repo.cwd} plain=${plain} focus=${repo.focus} active=${repo.open && repo.side === "files"} wide=${wide}
                       q=${repo.searchQ} setQ=${repo.setSearchQ}
                       scope=${repo.searchScope} onClearScope=${() => repo.setSearchScope("")}
                       expanded=${repo.searchExpanded} setExpanded=${repo.setSearchExpanded}
                       onPick=${(p) => repo.openFile(p)}
                       onPickLine=${(p, line) => repo.openFile(p, { line, mode: "file" })} />
        ${showOpen && html`
            <div class="fvb-open">
                <h4 class="fv-foundh">Open <span>${tabs.length}</span></h4>
                ${tabs.map((t) => html`<${OpenTabRow} key=${t.path} tab=${t} active=${t.path === file}
                    canCloseOthers=${tabs.length > 1} root=${root} onPick=${repo.openFile}
                    onClose=${repo.closeTab} onCloseOthers=${repo.closeOtherTabs} onShowInTree=${repo.showInTree} />`)}
            </div>
        `}
        ${!searching && changes.kind === "loading" && html`<p class="hint fv-hint">Reading the project…</p>`}
        ${!searching && changes.kind === "failed" && html`<p class="hint crit fv-hint">${changes.error}</p>`}
        ${!searching && data && !plain && html`
            <div class="cdlisttabs" role="tablist" aria-label="what the list shows">
                ${listTab("files", "All files")}
                ${listTab("changed", html`Changed <span class="cdtabcount">${total}</span>`)}
            </div>
        `}
        ${!searching && data && !plain && listTabId === "changed" && html`
            <div class="cdchanged" role="tabpanel">
                ${files.map((f) => html`<${ChangedFileRow} key=${f.path} file=${f} active=${repo.file === f.path}
                    menuProps=${fileMenuProps(f.path)} onPick=${repo.openFile} />`)}
                ${!files.length && html`<p class="hint fv-hint">Nothing has changed against <b>${data.base || "the base"}</b>.</p>`}
                ${data.cut && html`<p class="cdcut">Showing <b>${files.length}</b> of <b>${data.total}</b> changed files. Other files remain in All files.</p>`}
            </div>
        `}
        ${data && html`
            <div role="tabpanel" hidden=${searching || (!plain && listTabId !== "files")}>
                <${TreePane} repo=${repo} dirs=${repo.dirs} loadDir=${repo.loadDir}
                             expanded=${repo.expanded} setExpanded=${repo.setExpanded}
                             fileMenuProps=${fileMenuProps} folderMenuProps=${folderMenuProps}
                             onPick=${(p) => repo.openFile(p)} />
            </div>
        `}
    `;
}

function BinPlate({ name, size, mode, saveHref, canAsk, onAsk }) {
    return html`
        <div class="fv-pad">
            <dl class="fileface">
                <div><dt>name</dt><dd>${name}</dd></div>
                <div><dt>size</dt><dd>${bytes(size || 0)}</dd></div>
                ${mode && html`<div><dt>mode</dt><dd>${mode}</dd></div>`}
            </dl>
            <div class="fv-two">
                <a class="btn primary" href=${saveHref} download=${name}>Download</a>
                ${canAsk && html`<button class="btn" type="button" onClick=${onAsk}>Ask about this file</button>`}
            </div>
        </div>
    `;
}

function FileBody({
    cwd, root, session, id, label, path, tab, onTabPatch, onMissing, onOpenFile, onFindInProject,
    base, rev, revReady, changesGen, wide, branch, changed, totalChanged,
    noting, jump, notes, onStale, onStaleRev, onConversation,
    onFeed, onOpenFiles, onSay, onNotes, wrap, onWrap,
}) {
    const toast = useToast();
    const placeActions = useContext(PlaceContext);
    const links = useContext(LinkContext);
    const menuOf = useMenu();
    const openMenu = useOpenMenu();
    const canAsk = Boolean(placeActions && placeActions.ask);
    const name = baseName(path);
    const dir = dirOfPath(path);
    const abs = absPath(root, path);
    const cbase = chatBase(session, id);
    const saveHref = saveFileURL(cbase, abs);
    const openHref = openFileURL(cbase, abs);
    const remote = isRemote(session);

    const [knownSize, setKnownSize] = useState(0);
    const kind = fileKind(path, knownSize);
    const modes = modesFor(kind, branch);

    const initialMode = () => {
        if (jump && jump.anchor && kind === "md") return "preview";
        if (jump) return kind === "md" || kind === "svg" || kind === "html" || kind === "csv" || kind === "code" ? "file" : "start";
        if (tab.mode) {
            if (tab.mode === "diff" && !branch) return defaultMode(kind);
            if (tab.mode === "blame" && !branch) return defaultMode(kind);
            return tab.mode;
        }
        return defaultMode(kind);
    };

    const [mode, setMode] = useState(initialMode);
    const [first, setFirst] = useState(() => (jump && jump.line ? windowFor(jump.line) : tab.first || 1));
    const [tail, setTail] = useState(() => (!jump && (tab.tail || tab.mode === "end")));
    const [split, setSplit] = useState(false);
    const [moreOpen, setMoreOpen] = useState(false);
    const [goOpen, setGoOpen] = useState(false);
    const [goVal, setGoVal] = useState("");
    const [focusLines, setFocusLines] = useState(() => (jump && jump.line > 0 ? { start: jump.line, end: jump.endLine || jump.line } : null));
    const [lineSel, setLineSel] = useState(null);
    const [domSel, setDomSel] = useState(null);
    const [retryTick, setRetryTick] = useState(0);
    const retries = useRef(0);
    const waiting = useRef(null);
    const handledStale = useRef(null);
    const autoLogDone = useRef(false);
    const missingRef = useRef(false);
    const bodyRef = useRef(null);
    const goRef = useRef(null);
    const scrollRef = useRef(tab.scroll || 0);
    const pendingScroll = useRef(jump ? (jump.anchor ? { kind: "anchor", anchor: jump.anchor } : (jump.line ? { kind: "line", line: jump.line } : null)) : null);
    const restoredScroll = useRef(false);
    const [staleExhausted, setStaleExhausted] = useState(false);

    const activeMode = kind === "log" && mode === "file" ? (tail ? "end" : "start") : mode;
    const isMediaPreview = activeMode === "preview" && (kind === "svg" || kind === "image" || kind === "video" || kind === "audio" || kind === "pdf");
    const isHtmlPreview = activeMode === "preview" && kind === "html";
    const isTextPreview = activeMode === "preview" && (kind === "md" || kind === "csv");
    const readCount = activeMode === "preview" ? (kind === "md" ? MD_LINES : kind === "csv" ? CSV_LINES : WINDOW) : WINDOW;
    const wantsRepoFile = !isMediaPreview && !isHtmlPreview && activeMode !== "diff";
    const wantsTail = wantsRepoFile && activeMode === "end";
    const wantsFirst = isTextPreview ? 1 : first;

    const [file] = useAsk(
        () => fileOf(cwd, path, rev, wantsFirst, readCount, wantsTail),
        [cwd, path, rev, wantsFirst, readCount, wantsTail, retryTick],
        revReady && wantsRepoFile,
    );
    const [who] = useAsk(
        () => blameOf(cwd, path, rev, first, WINDOW),
        [cwd, path, rev, first, retryTick],
        revReady && activeMode === "blame",
    );
    const [diff] = useAsk(
        () => diffOf(cwd, path, base, rev),
        [cwd, path, base, rev, retryTick],
        revReady && activeMode === "diff",
    );
    const [chatFile] = useAsk(async () => {
        const r = await fetch(chatFileURL(cbase, abs));
        if (!r.ok) {
            const msg = (await r.text()).trim() || `response ${r.status}`;
            const err = new Error(msg);
            err.status = r.status;
            throw err;
        }
        const json = await r.json();
        return { ...json, form: json.kind || "" };
    }, [cbase, abs], isMediaPreview);

    const data = file.kind === "ready" ? file.data : null;
    const cut = diff.kind === "ready" ? diff.data : null;
    const chatData = chatFile.kind === "ready" ? chatFile.data : null;
    const fileStale = Boolean(data && data.stale);
    const whoStale = Boolean(who.kind === "ready" && who.data && who.data.stale);
    const diffStale = Boolean(cut && cut.stale);
    const staleResp = (wantsRepoFile && fileStale && data)
        || (activeMode === "blame" && whoStale && who.data)
        || (activeMode === "diff" && diffStale && cut)
        || null;
    const freshReady = (wantsRepoFile && file.kind === "ready" && !fileStale)
        || (activeMode === "diff" && diff.kind === "ready" && !diffStale)
        || (activeMode === "blame" && file.kind === "ready" && !fileStale && who.kind === "ready" && !whoStale);
    const marks = noting || {};

    // Track size so large logs auto-switch to End mode on first open.
    useEffect(() => {
        if (!data || fileStale || !data.size) return;
        if (data.size !== knownSize) setKnownSize(data.size);
        if (isLogPath(path) && data.size > BIG_LOG && !tab.mode && !jump && !autoLogDone.current && activeMode === "file") {
            autoLogDone.current = true;
            pendingScroll.current = { kind: "bottom" };
            setTail(true);
            setMode("end");
            onTabPatch({ mode: "end", tail: true });
        }
    }, [data, fileStale, knownSize, path, tab.mode, jump, activeMode]);

    // A file removed on disk shows a notice and closes its tab rather than crashing.
    useEffect(() => {
        if (missingRef.current) return;
        const err = (wantsRepoFile && file.kind === "failed" && { message: file.error })
            || (isMediaPreview && chatFile.kind === "failed" && { message: chatFile.error });
        if (!err || !isMissingError(err)) return;
        missingRef.current = true;
        toast("File no longer exists", path, true);
        onMissing(path);
    }, [file.kind, file.error, chatFile.kind, chatFile.error, wantsRepoFile, isMediaPreview, path, onMissing, toast]);

    useEffect(() => {
        retries.current = 0;
        waiting.current = null;
        handledStale.current = null;
        setStaleExhausted(false);
    }, [cwd, path, base, first, activeMode, tail]);

    useEffect(() => {
        if (!jump || jump.path !== path) return;
        if (jump.anchor && kind === "md") {
            setMode("preview");
            pendingScroll.current = { kind: "anchor", anchor: jump.anchor };
            setFocusLines(null);
            return;
        }
        if (jump.line > 0) {
            setFirst(windowFor(jump.line));
            setTail(false);
            setMode(kind === "log" ? "start" : "file");
            setFocusLines({ start: jump.line, end: jump.endLine || jump.line });
            pendingScroll.current = { kind: "line", line: jump.line };
            onTabPatch({ first: windowFor(jump.line), tail: false, mode: kind === "log" ? "start" : "file" });
        }
    }, [jump]);

    // Track browser text selection inside the open file body.
    useEffect(() => {
        const update = () => {
            if (!bodyRef.current) return;
            setDomSel(readFileSelection(bodyRef.current, {
                path, abs,
                lines: data && data.lines ? data.lines : null,
                first: data ? (data.first || 1) : first,
                mode: activeMode,
            }));
        };
        document.addEventListener("selectionchange", update);
        window.addEventListener("scroll", update, true);
        window.addEventListener("resize", update);
        return () => {
            document.removeEventListener("selectionchange", update);
            window.removeEventListener("scroll", update, true);
            window.removeEventListener("resize", update);
        };
    }, [path, abs, data, first, activeMode]);

    // Clear selection when the displayed file, mode or line window changes.
    useEffect(() => {
        setLineSel(null);
        setDomSel(null);
    }, [first, tail, activeMode, path]);

    // Escape clears an active line/range selection when no menu or dialog is open.
    useEffect(() => {
        if (!lineSel) return undefined;
        const onKey = (e) => {
            if (e.key !== "Escape") return;
            if (document.querySelector(".ctxmenu, .fvb-pop, dialog[open]")) return;
            e.preventDefault();
            setLineSel(null);
        };
        window.addEventListener("keydown", onKey);
        return () => window.removeEventListener("keydown", onKey);
    }, [lineSel]);

    // Save scroll position on unmount / tab switch.
    useEffect(() => () => {
        onTabPatch({ scroll: scrollRef.current });
    }, []);

    // Apply requested window jump / scroll reset / saved tab scroll once DOM updates.
    useLayoutEffect(() => {
        const el = bodyRef.current;
        if (!el) return;
        if (pendingScroll.current && wantsRepoFile && data && !fileStale) {
            const req = pendingScroll.current;
            if (req.kind === "top") {
                el.scrollTop = 0;
                scrollRef.current = 0;
                pendingScroll.current = null;
            } else if (req.kind === "bottom") {
                // The mode turns before the end is read: the window from the start is still here.
                if (data.lines && data.first + data.lines.length - 1 < data.total) return;
                el.scrollTop = el.scrollHeight;
                scrollRef.current = el.scrollTop;
                pendingScroll.current = null;
            } else if (req.kind === "line") {
                const row = el.querySelector(`.cdln[data-line="${req.line}"]`);
                if (row) {
                    const box = el.getBoundingClientRect();
                    const rr = row.getBoundingClientRect();
                    el.scrollTop += rr.top - box.top - el.clientHeight / 3;
                    scrollRef.current = el.scrollTop;
                    pendingScroll.current = null;
                }
            } else if (req.kind === "anchor") {
                const slug = safeDecode(req.anchor);
                const target = el.querySelector(`[id="${CSS.escape(slug)}"]`)
                    || el.querySelector(`[id="${CSS.escape(slug.toLowerCase())}"]`);
                if (target) {
                    const box = el.getBoundingClientRect();
                    const rr = target.getBoundingClientRect();
                    el.scrollTop += rr.top - box.top - 12;
                    scrollRef.current = el.scrollTop;
                    pendingScroll.current = null;
                }
            }
            return;
        }
        if (!restoredScroll.current && tab.scroll > 0 && ((wantsRepoFile && data) || isMediaPreview && chatData || isHtmlPreview || (activeMode === "diff" && cut))) {
            el.scrollTop = tab.scroll;
            scrollRef.current = tab.scroll;
            restoredScroll.current = true;
        }
    }, [data, fileStale, chatData, cut, wantsRepoFile, isMediaPreview, isHtmlPreview, activeMode]);

    useEffect(() => {
        if (goOpen && goRef.current) goRef.current.focus();
    }, [goOpen]);

    useEffect(() => {
        if (!waiting.current || changesGen === waiting.current.gen) return;
        const wasRev = waiting.current.rev;
        waiting.current = null;
        if (rev === wasRev) setRetryTick((n) => n + 1);
    }, [changesGen, rev]);

    useEffect(() => {
        if (!staleResp || !rev || !onStaleRev) return;
        if (waiting.current || handledStale.current === staleResp) return;
        handledStale.current = staleResp;
        if (retries.current >= 1) {
            setStaleExhausted(true);
            return;
        }
        retries.current += 1;
        waiting.current = { gen: changesGen, rev };
        onStaleRev();
    }, [staleResp, rev, changesGen, onStaleRev]);

    useEffect(() => {
        if (freshReady && !waiting.current) {
            retries.current = 0;
            setStaleExhausted(false);
        }
    }, [freshReady, file.gen, who.gen, diff.gen]);

    useEffect(() => {
        if (!onStale || !data || fileStale || !data.lines) return;
        const rows = data.lines.map((text, i) => ({ kind: "ctx", new: data.first + i, text }));
        const here = (notes || []).filter((n) => n.path === path
            && n.line >= data.first && n.line < data.first + data.lines.length);
        onStale(path, place(here, path, rows).stale);
    }, [onStale, notes, path, data, fileStale]);

    const retryStale = () => {
        retries.current = 0;
        handledStale.current = null;
        setStaleExhausted(false);
        waiting.current = { gen: changesGen, rev };
        if (onStaleRev) onStaleRev();
    };
    const staleNotice = staleExhausted && html`
        <div class="fv-pad">
            <p class="hint">This file changed while it was being read.</p>
            <button class="cdopen" type="button" onClick=${retryStale}>Reload</button>
        </div>
    `;

    const switchMode = (next) => {
        setMoreOpen(false);
        setFocusLines(null);
        setLineSel(null);
        setDomSel(null);
        if (next === "end") {
            pendingScroll.current = { kind: "bottom" };
            setTail(true);
            setMode("end");
            onTabPatch({ mode: "end", tail: true });
            return;
        }
        if (next === "start") {
            pendingScroll.current = { kind: "top" };
            setTail(false);
            setFirst(1);
            setMode("start");
            onTabPatch({ mode: "start", tail: false, first: 1 });
            return;
        }
        setTail(false);
        setMode(next);
        onTabPatch({ mode: next, tail: false });
    };

    const askFile = () => {
        setMoreOpen(false);
        if (!canAsk) return;
        placeActions.ask(filePlace({ path: abs }));
        if (!wide) onFeed();
    };

    const clearSel = () => {
        const s = document.getSelection();
        if (s) s.removeAllRanges();
        setDomSel(null);
        setLineSel(null);
    };

    const resolveRefText = (line, endLine) => `${abs}:${line}${endLine > line ? `-${endLine}` : ""}`;

    const askFromSel = (sel) => {
        if (!sel || !canAsk) return;
        placeActions.ask(filePlace({
            path: abs,
            line: sel.deleted ? 0 : sel.line,
            endLine: sel.deleted ? 0 : sel.endLine,
            deleted: Boolean(sel.deleted),
            word: sel.word || "",
            excerpt: sel.excerpt || [],
        }));
        clearSel();
        if (!wide) onFeed();
    };

    const noteFromSel = (sel) => {
        if (!sel || !marks.onPick) return;
        const line = sel.deleted ? sel.oldLine : sel.line;
        if (!(line > 0)) return;
        const endLine = sel.deleted ? 0 : (sel.endLine > line ? sel.endLine : 0);
        const quote = (sel.excerpt || []).join("\n");
        marks.onPick(path, line, quote, sel.deleted ? "del" : "ctx", endLine);
        clearSel();
    };

    const copyFromSel = (sel) => {
        if (!sel) return;
        const text = sel.rawText || (sel.excerpt || []).join("\n");
        copyText(text, toast, "Copied", name);
        clearSel();
    };

    const excerptForRange = (start, end, deleted) => {
        if (!deleted && data && data.lines && activeMode !== "diff") {
            const out = [];
            for (let ln = start; ln <= end; ln += 1) {
                const idx = ln - (data.first || 1);
                if (idx >= 0 && idx < data.lines.length) out.push(data.lines[idx]);
            }
            if (out.length) return out;
        }
        const el = bodyRef.current;
        if (!el) return [];
        const rows = [...el.querySelectorAll(".cdln:not(.void)")];
        const out = [];
        for (const row of rows) {
            const ln = Number(row.dataset.line || 0);
            if (Boolean(row.classList.contains("del")) !== Boolean(deleted)) continue;
            if (ln >= start && ln <= end) {
                const src = row.querySelector(".cdsrc");
                if (src) {
                    const clone = src.cloneNode(true);
                    for (const b of clone.querySelectorAll(".cdtrunc")) b.remove();
                    out.push(clone.textContent.replace(/\s+$/, ""));
                }
            }
        }
        return out;
    };

    const buildLineSelObj = (range) => {
        const excerpt = excerptForRange(range.start, range.end, range.deleted);
        if (!excerpt.length && range.text != null) excerpt.push(range.text);
        return {
            path, abs,
            line: range.deleted ? 0 : range.start,
            endLine: range.deleted ? 0 : (range.end > range.start ? range.end : 0),
            deleted: Boolean(range.deleted),
            oldLine: range.deleted ? range.start : 0,
            word: "",
            excerpt,
            rawText: excerpt.join("\n"),
        };
    };

    const lineMenuProps = (range) => {
        const selObj = buildLineSelObj(range);
        const hasNote = Boolean(marks && marks.onPick);
        return {
            path: abs, line: range.start, endLine: range.end > range.start ? range.end : 0, deleted: Boolean(range.deleted),
            canAsk, branch: hasNote,
            onAsk: () => askFromSel(selObj),
            onNote: hasNote ? () => noteFromSel(selObj) : null,
            onCopyRef: () => {
                copyText(resolveRefText(range.start, range.end), toast, "Copied", name);
                setLineSel(null);
            },
        };
    };

    const onGutterClick = (targetPath, line, text, kindName, e) => {
        if (!(line > 0)) return;
        setFocusLines(null);
        const deleted = kindName === "del";
        // A phone has no Escape: the same number pressed again lets its line go.
        if (!wide && lineSel && lineSel.path === targetPath && lineSel.deleted === deleted
            && lineSel.start === line && lineSel.end === line) {
            setLineSel(null);
            return;
        }
        let nextRange;
        if (lineSel && lineSel.path === targetPath && lineSel.deleted === deleted) {
            const anchor = lineSel.anchor;
            nextRange = { path: targetPath, anchor, start: Math.min(anchor, line), end: Math.max(anchor, line), deleted, text };
        } else {
            nextRange = { path: targetPath, anchor: line, start: line, end: line, deleted, text };
        }
        setLineSel(nextRange);
        // Desktop places the line menu right of the gutter so numbers remain clickable;
        // phone already shows Ask/Note/Copy in the bottom bar without a popup menu.
        if (wide && openMenu && e && e.currentTarget) {
            const box = e.currentTarget.getBoundingClientRect();
            openMenu(
                RepoLineMenu,
                lineMenuProps(nextRange),
                `line ${nextRange.start}`,
                e.currentTarget,
                null,
                { at: { left: box.right + 8, right: box.right + 8, top: box.top, bottom: box.bottom } },
            );
        }
    };

    const onCodeContextMenu = (e, targetPath, line, text, kindName) => {
        if (!menuOf || !bodyRef.current) return;
        const curSel = readFileSelection(bodyRef.current, {
            path, abs,
            lines: data && data.lines ? data.lines : null,
            first: data ? (data.first || 1) : first,
            mode: activeMode,
        });
        if (curSel) {
            menuOf(RepoSelectMenu, {
                sel: curSel, canAsk, branch,
                onAsk: () => askFromSel(curSel),
                onFindInProject: onFindInProject ? () => { const q = curSel.rawText.trim(); clearSel(); onFindInProject(q); } : null,
                onCopy: () => copyFromSel(curSel),
                onNote: branch ? () => noteFromSel(curSel) : null,
                onCopyRef: () => {
                    copyText(resolveRefText(curSel.line, curSel.endLine), toast, "Copied", name);
                    clearSel();
                },
            }, "selection", { allowSelection: true })(e, e.currentTarget);
            return;
        }
        if (!(line > 0)) return;
        const deleted = kindName === "del";
        const inside = lineSel && lineSel.path === targetPath && lineSel.deleted === deleted && line >= lineSel.start && line <= lineSel.end;
        const range = inside ? lineSel : { path: targetPath, anchor: line, start: line, end: line, deleted, text };
        setLineSel(range);
        menuOf(RepoLineMenu, lineMenuProps(range), `line ${range.start}`, { allowSelection: true })(e, e.currentTarget);
    };

    const resolveDocPath = (href) => {
        const raw = String(href || "").trim();
        if (!raw || /^(?:https?:|mailto:|data:|javascript:|#)/i.test(raw)) return null;
        const hashAt = raw.indexOf("#");
        const rawPathPart = hashAt >= 0 ? raw.slice(0, hashAt) : raw;
        const rawHashPart = hashAt >= 0 ? raw.slice(hashAt + 1) : "";
        if (/%2f/i.test(rawPathPart)) return null;
        const pathPart = safeDecode(rawPathPart);
        const baseDir = dirOfPath(path);
        const combined = pathPart.startsWith("/") ? pathPart : (baseDir ? `${baseDir}/${pathPart}` : pathPart);
        const resolved = resolveProjectPath(combined, root);
        if (!resolved.inside) return null;
        let line = resolved.line;
        let endLine = resolved.endLine;
        let anchor = "";
        if (rawHashPart) {
            const lm = /^L(\d+)(?:-L?(\d+))?$/i.exec(rawHashPart);
            if (lm) {
                line = Number(lm[1]);
                endLine = lm[2] ? Number(lm[2]) : 0;
            } else {
                anchor = safeDecode(rawHashPart);
            }
        }
        return { path: resolved.rel, line, endLine, anchor };
    };

    const resolveDocImage = (src) => {
        const resolved = resolveDocPath(src);
        if (!resolved || !resolved.path) return "";
        return openFileURL(cbase, absPath(root, resolved.path));
    };

    const onDocClick = (e) => {
        const anchorEl = e.target.closest && e.target.closest("a.mdanchor");
        if (anchorEl) {
            e.preventDefault();
            const slug = safeDecode(anchorEl.dataset.anchor || headingSlug(anchorEl.textContent));
            const target = bodyRef.current && (
                bodyRef.current.querySelector(`[id="${CSS.escape(slug)}"]`)
                || bodyRef.current.querySelector(`[id="${CSS.escape(slug.toLowerCase())}"]`)
            );
            if (target && bodyRef.current) {
                const box = bodyRef.current.getBoundingClientRect();
                const rr = target.getBoundingClientRect();
                bodyRef.current.scrollTop += rr.top - box.top - 12;
            }
            return;
        }
        const relEl = e.target.closest && e.target.closest("button.mdrelpath");
        if (relEl && onOpenFile) {
            e.preventDefault();
            const resolved = resolveProjectPath(relEl.dataset.path, root);
            const anchor = relEl.dataset.anchor || "";
            if (resolved.inside) {
                onOpenFile(resolved.rel, resolved.line > 0
                    ? { line: resolved.line, endLine: resolved.endLine, mode: "file" }
                    : anchor ? { anchor, mode: "preview" } : null);
            }
        }
    };

    const submitGo = (e) => {
        e.preventDefault();
        const num = parseInt(goVal || (goRef.current && goRef.current.value) || "", 10);
        if (!Number.isFinite(num) || num < 1) return;
        const winStart = windowFor(num);
        setGoOpen(false);
        setGoVal("");
        setLineSel(null);
        setDomSel(null);
        setFocusLines({ start: num, end: num });
        pendingScroll.current = { kind: "line", line: num };
        setTail(false);
        setFirst(winStart);
        const nextMode = kind === "log" ? "start" : "file";
        setMode(nextMode);
        onTabPatch({ first: winStart, tail: false, mode: nextMode });
    };

    const canCopyFile = kind !== "image" && kind !== "video" && kind !== "audio" && kind !== "pdf"
        && !(data && (data.binary || data.tooBig));

    const copyContents = async () => {
        setMoreOpen(false);
        if (data && data.cutLines && data.cutLines.length) {
            toast("A line was truncated at 64 KB — use Download", name, true);
            return;
        }
        const curSize = (data && data.size) || knownSize;
        if (curSize > BIG_LOG) {
            toast("File is over 2 MB — use Download", name, true);
            return;
        }
        if (data && data.lines && data.first === 1 && !data.more) {
            copyText(data.lines.join("\n"), toast, "Copied", name);
            return;
        }
        try {
            const all = [];
            const enc = new TextEncoder();
            let nextFirst = 1;
            let totalBytes = 0;
            for (let step = 0; step < 32; step += 1) {
                const chunk = await fileOf(cwd, path, rev, nextFirst, 20000, false);
                if (!chunk || chunk.stale) {
                    toast("File changed while copying — try again", name, true);
                    return;
                }
                if (chunk.cutLines && chunk.cutLines.length) {
                    toast("A line was truncated at 64 KB — use Download", name, true);
                    return;
                }
                if (chunk.binary || chunk.tooBig || (chunk.size && chunk.size > BIG_LOG)) {
                    toast("File is over 2 MB — use Download", name, true);
                    return;
                }
                const lines = chunk.lines || [];
                for (const line of lines) totalBytes += enc.encode(line).length + 1;
                if (totalBytes > BIG_LOG) {
                    toast("File is over 2 MB — use Download", name, true);
                    return;
                }
                all.push(...lines);
                if (!chunk.more || !lines.length) break;
                nextFirst = (chunk.first || nextFirst) + lines.length;
            }
            copyText(all.join("\n"), toast, "Copied", name);
        } catch (e) {
            toast("Could not copy", String((e && e.message) || e), true);
        }
    };

    const showGoBtn = Boolean(wantsRepoFile && data && !fileStale && data.lines && !data.binary && !data.tooBig && !isTextPreview);
    const lineIndicator = showGoBtn ? `${data.first} / ${data.total}` : "";
    const goBtn = showGoBtn && html`
        <button class="fv-go" type="button" onClick=${() => setGoOpen((v) => !v)}>Go to line</button>
    `;

    const modeButtons = modes.length > 0 && html`
        <span class="cdmodes" role="group" aria-label="file mode">
            ${modes.map((m) => html`
                <button key=${m.id} class="cdcontrol" type="button"
                        aria-pressed=${activeMode === m.id ? "true" : "false"}
                        onClick=${() => switchMode(m.id)}>${m.label}</button>
            `)}
        </span>
    `;

    const moreMenu = html`
        <div class="fvb-morewrap">
            <button class="cdcontrol fvb-more" type="button" aria-label="More of this file"
                    aria-expanded=${moreOpen ? "true" : "false"}
                    onClick=${() => setMoreOpen((v) => !v)}>${Icon.more()}</button>
            <${Popover} open=${moreOpen} onClose=${() => setMoreOpen(false)} label="File actions" className="pkmenu ctxmenu fv-menu fvb-pop">
                <div role="menu">
                    <button type="button" role="menuitem" class="pkrow" disabled=${!canAsk} onClick=${askFile}>
                        <span class="pkbody"><span class="pkname">Ask about this</span></span>
                    </button>
                    <button type="button" role="menuitem" class="pkrow" onClick=${() => { setMoreOpen(false); copyText(abs, toast, "Path copied", abs); }}>
                        <span class="pkbody"><span class="pkname">Copy the path</span></span>
                    </button>
                    ${canCopyFile && html`
                        <button type="button" role="menuitem" class="pkrow" onClick=${copyContents}>
                            <span class="pkbody"><span class="pkname">Copy the contents</span></span>
                        </button>
                    `}
                    <a role="menuitem" class="pkrow" href=${saveHref} download=${name} onClick=${() => setMoreOpen(false)}>
                        <span class="pkbody"><span class="pkname">Download</span></span>
                    </a>
                    <div class="pkmenusep" role="separator"></div>
                    ${kind !== "image" && kind !== "video" && kind !== "audio" && kind !== "pdf" && html`
                        <button type="button" role="menuitem" class="pkrow" onClick=${() => { setMoreOpen(false); setGoOpen(true); }}>
                            <span class="pkbody"><span class="pkname">Go to line</span></span>
                        </button>
                    `}
                    ${hasBlameMenu(kind, branch) && html`
                        <button type="button" role="menuitem" class="pkrow" onClick=${() => switchMode("blame")}>
                            <span class="pkbody"><span class="pkname">Who wrote</span></span>
                        </button>
                    `}
                    ${branch && html`
                        <button type="button" role="menuitem" class="pkrow cdnotetab" onClick=${() => { setMoreOpen(false); onNotes(); }}>
                            <span class="pkbody"><span class="pkname">Notes <b>${notes.length}</b></span></span>
                        </button>
                    `}
                    <button type="button" role="menuitem" class="pkrow cdwrap" aria-pressed=${wrap ? "true" : "false"}
                            onClick=${() => { onWrap(); setMoreOpen(false); }}>
                        <span class="pkbody"><span class="pkname">Wrap long lines</span></span>
                        ${wrap && html`<span class="pkcheck">${Icon.check()}</span>`}
                    </button>
                </div>
            <//>
        </div>
    `;

    const nextWindow = () => {
        if (!data || !data.lines) return;
        const target = data.first + data.lines.length;
        pendingScroll.current = { kind: "top" };
        setLineSel(null);
        setDomSel(null);
        setTail(false);
        setFirst(target);
        if (kind === "log") setMode("start");
        onTabPatch({ first: target, tail: false, ...(kind === "log" ? { mode: "start" } : {}) });
    };
    const prevWindow = () => {
        if (!data) return;
        const target = Math.max(1, data.first - WINDOW);
        pendingScroll.current = { kind: "top" };
        setLineSel(null);
        setDomSel(null);
        setTail(false);
        setFirst(target);
        if (kind === "log") setMode("start");
        onTabPatch({ first: target, tail: false, ...(kind === "log" ? { mode: "start" } : {}) });
    };

    const prevBtn = data && !fileStale && data.lines && data.first > 1 && html`
        <button class="cdopen fv-prev" type="button" onClick=${prevWindow}>The ${WINDOW} before</button>
    `;
    const nextBtn = data && !fileStale && data.lines && data.more && html`
        <button class="cdopen fv-next" type="button" onClick=${nextWindow}>The next ${WINDOW} lines</button>
    `;

    const textLinesHead = data && !fileStale && data.lines
        ? (kind === "log" && activeMode === "end"
            ? `last ${data.lines.length} lines of ${data.total} (${bytes(data.size)})`
            : `lines ${data.first}–${data.first + data.lines.length - 1} of ${data.total}`)
        : path;

    return html`
        ${wide ? html`
            <div class="cdstrip fvb-bar">
                <span class="cdfilepath fv-path" title=${path}><bdi>${dir ? `${dir}/` : ""}<b>${name}</b></bdi></span>
                ${changed && html`<${FileMarks} file=${changed} />`}
                ${modeButtons}
                ${activeMode === "diff" && html`
                    <button class="cdcontrol cdsplitpick" type="button" aria-pressed=${split}
                            onClick=${() => setSplit((s) => !s)} title="before and after, side by side">
                        ${split ? "Side by side" : "In one column"}
                    </button>
                `}
                <button class="cdcontrol fv-ask" type="button" disabled=${!canAsk} aria-label="Ask about this file"
                        onClick=${askFile}>${Icon.ask()}Ask</button>
                ${moreMenu}
            </div>
        ` : html`
            <div class="fvb-phead">
                <div class="fva-top">
                    <button class="iconbtn fvb-back cdtofeed" type="button" aria-label="back to the conversation" onClick=${onFeed}>
                        <span class="fvb-chev">${Icon.chevron()}</span>
                    </button>
                    <div class="fv-title">
                        <b>${name}</b>
                        <span class="fv-dir"><bdi>${dir || "/"}</bdi></span>
                    </div>
                    ${moreMenu}
                </div>
                ${(modes.length > 0 || changed || lineIndicator) && html`
                    <div class="fvb-pmodes">
                        ${modeButtons}
                        ${changed && html`<${FileMarks} file=${changed} />`}
                        ${lineIndicator && html`<button class="cdcontrol fvb-line" type="button" onClick=${() => setGoOpen((v) => !v)}>${lineIndicator}</button>`}
                    </div>
                `}
            </div>
        `}

        ${goOpen && html`
            <form class="fv-gobar" onSubmit=${submitGo}>
                <input ref=${goRef} class="fv-goin" type="number" min="1" inputMode="numeric"
                       placeholder="Line number" aria-label="Line number"
                       value=${goVal} onInput=${(e) => setGoVal(e.currentTarget.value)}
                       onKeyDown=${(e) => { if (e.key === "Escape") setGoOpen(false); }} />
                <button class="cdcontrol" type="submit">Go</button>
                <button class="iconbtn fv-goclose" type="button" aria-label="close go to line" onClick=${() => setGoOpen(false)}>${Icon.close()}</button>
            </form>
        `}

        <div class="fv-body" ref=${bodyRef}
             onScroll=${(e) => { scrollRef.current = e.currentTarget.scrollTop; }}
             onClick=${(e) => {
                 // On a phone a tap beside the numbers lets the picked lines go and
                 // gives the footer with the files and the composer back.
                 if (!wide && lineSel && e.target.closest && !e.target.closest(".cdgut, .cdnote")) setLineSel(null);
                 if (!focusLines) return;
                 const row = e.target.closest && e.target.closest(".cdln");
                 if (!row) return;
                 const ln = Number(row.dataset.line || 0);
                 if (ln > 0 && (ln < focusLines.start || ln > focusLines.end)) setFocusLines(null);
             }}>
            ${isHtmlPreview && html`
                <div class="fv-pad fv-fill">
                    <${Page} bare name=${name} open=${openHref} />
                </div>
            `}

            ${isMediaPreview && html`
                <div class="fv-pad fv-fill">
                    ${chatFile.kind === "loading" && html`<p class="hint">Reading the file…</p>`}
                    ${chatFile.kind === "failed" && html`<p class="hint crit">${chatFile.error}</p>`}
                    ${chatData && (() => {
                        const view = pickView(chatData, name);
                        if (view === "image") return html`<${Picture} state=${chatData} name=${name} open=${openHref} />`;
                        if (view === "video" || view === "audio") return html`<${Player} state=${chatData} open=${openHref} sound=${view === "audio"} />`;
                        if (view === "pdf") {
                            if (remote) {
                                return html`<div class="fileopen"><p class="hint">This file from a connected machine is available as a download.</p><a class="btn primary" href=${saveHref}>Download</a></div>`;
                            }
                            return html`<${Paper} state=${chatData} name=${name} open=${openHref} />`;
                        }
                        return html`<${BinPlate} name=${name} size=${chatData.size} mode=${chatData.mode} saveHref=${saveHref} canAsk=${canAsk} onAsk=${askFile} />`;
                    })()}
                </div>
            `}

            ${isTextPreview && html`
                ${(!revReady || file.kind === "loading" || (fileStale && !staleExhausted)) && html`<p class="hint fv-pad">Reading the file…</p>`}
                ${fileStale && staleExhausted && staleNotice}
                ${file.kind === "failed" && html`<p class="hint crit fv-pad">${file.error}</p>`}
                ${data && !fileStale && (data.binary || data.tooBig) && html`
                    <${BinPlate} name=${name} size=${data.size} mode=${data.mode} saveHref=${saveHref} canAsk=${canAsk} onAsk=${askFile} />
                `}
                ${data && !fileStale && data.lines && kind === "md" && html`
                    <div class="fv-pad" onClick=${onDocClick}>
                        <div class="mmbody doc">${render(data.lines.join("\n") || "the file is empty", {
                            lines: true, doc: true, links,
                            resolveImage: resolveDocImage,
                            resolveFile: resolveDocPath,
                        })}</div>
                        ${data.more && html`<p class="fv-cap">Showing the first ${data.lines.length} of ${data.total} lines — open Source for the rest.</p>`}
                    </div>
                `}
                ${data && !fileStale && data.lines && kind === "csv" && html`
                    <div class="fv-pad">
                        <${CsvSheet} text=${data.lines.join("\n")} name=${path} numbered totalRows=${data.total} />
                    </div>
                `}
            `}

            ${wantsRepoFile && !isTextPreview && activeMode !== "blame" && html`
                ${(!revReady || file.kind === "loading" || (fileStale && !staleExhausted)) && html`<p class="hint fv-pad">Reading the file…</p>`}
                ${fileStale && staleExhausted && staleNotice}
                ${file.kind === "failed" && html`<p class="hint crit fv-pad">${file.error}</p>`}
                ${data && !fileStale && (data.binary || data.tooBig) && html`
                    <${BinPlate} name=${name} size=${data.size} mode=${data.mode} saveHref=${saveHref} canAsk=${canAsk} onAsk=${askFile} />
                `}
                ${data && !fileStale && data.lines && html`
                    ${prevBtn}
                    <div class=${data.total >= 10000 ? "fv-log" : undefined}>
                        <${FileLines} path=${path} first=${data.first} lines=${data.lines} spans=${data.spans}
                                      cutLines=${data.cutLines} highlight=${focusLines} lineRange=${lineSel}
                                      notes=${marks.notes} picked=${marks.picked}
                                      onPick=${onGutterClick} onMenu=${onCodeContextMenu} composer=${marks.composer}
                                      head=${textLinesHead} headAction=${goBtn} />
                    </div>
                    ${nextBtn}
                `}
            `}

            ${activeMode === "blame" && html`
                ${(!revReady || file.kind === "loading" || who.kind === "loading" || ((fileStale || whoStale) && !staleExhausted)) && html`<p class="hint fv-pad">Reading who wrote the file…</p>`}
                ${(fileStale || whoStale) && staleExhausted && staleNotice}
                ${file.kind === "failed" && html`<p class="hint crit fv-pad">${file.error}</p>`}
                ${who.kind === "failed" && html`<p class="hint crit fv-pad">${who.error}</p>`}
                ${data && !fileStale && (data.binary || data.tooBig) && html`<p class="hint fv-pad">There are no lines to name the writers of.</p>`}
                ${data && !fileStale && !whoStale && data.lines && who.kind === "ready" && html`
                    ${prevBtn}
                    <${BlameLines} cwd=${cwd} first=${data.first} lines=${data.lines} spans=${data.spans}
                                   blame=${who.data.blame || []} commits=${who.data.commits || {}}
                                   onConversation=${onConversation}
                                   head=${`lines ${data.first}–${data.first + data.lines.length - 1} of ${data.total}`}
                                   headAction=${goBtn} />
                    ${nextBtn}
                `}
            `}

            ${activeMode === "diff" && html`
                ${(!revReady || diff.kind === "loading" || (diffStale && !staleExhausted)) && html`<p class="hint fv-pad">Reading the diff…</p>`}
                ${diffStale && staleExhausted && staleNotice}
                ${diff.kind === "failed" && html`<p class="hint crit fv-pad">${diff.error}</p>`}
                ${cut && !diffStale && !(cut.files || []).length && html`<p class="hint fv-pad">This file has not changed against <b>${cut.base}</b>.</p>`}
                ${cut && !diffStale && (cut.files || []).map((f) =>
                    f.hunks.map((h, i) => (wide && split
                        ? html`
                            <${SplitHunk} key=${`${f.path}-${i}`} hunk=${h} path=${f.path}
                                          notes=${marks.notes} picked=${marks.picked} lineRange=${lineSel}
                                          onPick=${onGutterClick} onMenu=${onCodeContextMenu} composer=${marks.composer} />
                        `
                        : html`
                            <${Hunk} key=${`${f.path}-${i}`} hunk=${h} path=${f.path}
                                     notes=${marks.notes} picked=${marks.picked} lineRange=${lineSel}
                                     onPick=${onGutterClick} onMenu=${onCodeContextMenu} composer=${marks.composer} />
                        `)))}
            `}
        </div>

        ${(() => {
            const activeSel = domSel || (lineSel ? buildLineSelObj(lineSel) : null);
            if (wide) {
                return activeSel && domSel ? html`<${SelectionBar} sel=${domSel} wide branch=${branch} canAsk=${canAsk}
                    onAsk=${() => askFromSel(domSel)} onNote=${branch ? () => noteFromSel(domSel) : null} onCopy=${() => copyFromSel(domSel)} />` : null;
            }
            if (activeSel) {
                return html`<${SelectionBar} sel=${activeSel} wide=${false} branch=${branch} canAsk=${canAsk}
                    onAsk=${() => askFromSel(activeSel)} onNote=${branch ? () => noteFromSel(activeSel) : null} onCopy=${() => copyFromSel(activeSel)} />`;
            }
            return html`<div class="fvb-foot">
                <button class="iconbtn fvb-files" type="button" aria-label="open files" onClick=${onOpenFiles}>
                    ${Icon.files()}${totalChanged > 0 && html`<span class="cdfilescount">${totalChanged}</span>`}
                </button>
                <button class="fvb-say" type="button" onClick=${onSay}>
                    <span>Write to ${label}</span>
                </button>
            </div>`;
        })()}
    `;
}
