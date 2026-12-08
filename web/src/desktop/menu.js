// The menu shared by both shells. Each shell mounts the
// host once around everything it draws; an object asks for its menu through
// useMenu (ui/menu.js), and the host decides, in one place for every object,
// whether the right click is the panel's or stays the browser's, opens the
// menu at the click, keeps it inside the window, moves through it by the
// keys and takes it down.
//
// The browser keeps its menu where the panel has nothing better to offer:
// with Shift held, in a field, in a terminal, over a selection made inside
// the object — copy is what a right click on selected text is for — and on a
// screen too narrow for the shell.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";

import { html } from "../html.js";
import { Sheet } from "../ui/sheet.js";
import { WIDE } from "../ui/wide.js";
import { MenuContext } from "../ui/menu.js";
import { placeMenu } from "./tip.js";
import { useBackClose } from "../ui/back.js";

// NATIVE is what a right click inside keeps the browser's menu for: a field,
// where it pastes and spells, and a terminal, which reads the click itself.
const NATIVE = "input, textarea, select, [contenteditable], .termwrap, .xterm";

// KEYBOARD is the button of a menu the keyboard asks for — the menu key,
// Shift+F10. Chrome sends it as a contextmenu like the mouse does, at the
// middle of the focused element, with no Shift whatever was held, and tells
// it apart by this button alone: the right button is 2.
const KEYBOARD = -1;

// native says whether a right click on the object el stays the browser's.
function native(event, el) {
    if (event.shiftKey) return true;
    if (!window.matchMedia(WIDE).matches) return true;
    const target = event.target instanceof Element ? event.target : null;
    if (target && target.closest(NATIVE)) return true;
    const sel = document.getSelection();
    return Boolean(sel && !sel.isCollapsed && sel.rangeCount > 0 && sel.getRangeAt(0).intersectsNode(el));
}

// anchorOf says where the menu opens from: the point of a click, or the
// object the keyboard stands on — the middle of it, where the browser puts
// the point, would lay the menu over the very thing it is about.
function anchorOf(event, from) {
    if (event.button === KEYBOARD) return from.getBoundingClientRect();
    const x = event.clientX;
    const y = event.clientY;
    return { left: x, right: x, top: y, bottom: y };
}

function items(node) {
    return Array.from(node.querySelectorAll('[role="menuitem"]'));
}

function controls(node) {
    return Array.from(node.querySelectorAll('button:not(:disabled), a[href], input:not(:disabled)'));
}

function available(item) {
    return item.getAttribute("aria-disabled") !== "true";
}

export function MenuHost({ children }) {
    const [menu, setMenu] = useState(null);
    const [sheet, setSheet] = useState(null);
    const [layer, setLayer] = useState(null);
    const [spot, setSpot] = useState(null);
    const node = useRef(null);
    // What the menu was opened from, the focus goes back to as it closes: a
    // menu the keyboard opened leaves the keyboard where it was.
    const from = useRef(null);
    const seq = useRef(0);

    const back = useCallback(() => {
        const el = from.current;
        if (el && el.isConnected) el.focus({ preventScroll: true });
    }, []);

    const close = useCallback(() => {
        setMenu(null);
        setSpot(null);
        back();
    }, [back]);

    useBackClose(Boolean(menu) && !window.matchMedia(WIDE).matches, close);

    // The object is the element whose handler took the click, or the one a
    // handler names: a feed finds the path under the click among the words
    // of a message it draws.
    const open = useCallback((event, Body, props, label, el = event.currentTarget) => {
        if (event.defaultPrevented || native(event, el)) return;
        event.preventDefault();
        from.current = el;
        seq.current += 1;
        setSpot(null);
        const box = el.getBoundingClientRect();
        setMenu({ Body, props, label, at: anchorOf(event, el), was: { left: box.left, top: box.top }, key: seq.current });
    }, []);

    const menuOf = useCallback((Body, props, label) => (Body
        ? (event, el) => open(event, Body, props, label, el)
        : undefined), [open]);

    const holdOf = useCallback((Body, props, label, el, press, event) => {
        if (!el) return;
        from.current = el;
        seq.current += 1;
        setSpot(null);
        const box = el.getBoundingClientRect();
        const at = press ? { left: press.x, right: press.x, top: press.y, bottom: press.y } : anchorOf(event, el);
        setMenu({ Body, props, label, at, was: { left: box.left, top: box.top }, key: seq.current });
    }, []);

    const showSheet = useCallback((label, draw) => setSheet({ label, draw }), []);
    const closeSheet = useCallback(() => {
        setSheet(null);
        back();
    }, [back]);

    const showLayer = useCallback((draw, event) => {
        const box = event && event.currentTarget
            ? event.currentTarget.getBoundingClientRect()
            : { right: 0, top: 0, height: 0 };
        setLayer({ draw, spot: { x: box.right, y: box.top + box.height / 2 } });
    }, []);
    const closeLayer = useCallback(() => { setLayer(null); back(); }, [back]);
    const host = useMemo(() => ({ menuOf, holdOf, done: close, sheet: showSheet, layer: showLayer }), [menuOf, holdOf, close, showSheet, showLayer]);

    // The menu is measured and placed before it is first painted, and again
    // when what it holds changes size — an item that waited on the host goes
    // or changes its words.
    useLayoutEffect(() => {
        const el = node.current;
        if (!menu || !el) return undefined;
        const place = () => setSpot(placeMenu(menu.at, el.getBoundingClientRect(), window.innerWidth, window.innerHeight));
        place();
        const first = items(el).find(available) || controls(el)[0];
        (first || el).focus({ preventScroll: true });
        const sized = new ResizeObserver(place);
        sized.observe(el);
        return () => sized.disconnect();
    }, [menu]);

    useEffect(() => {
        if (!menu) return undefined;
        const away = (event) => {
            if (!node.current || !node.current.contains(event.target)) close();
        };
        // A scroll takes the menu down once it has moved the object from
        // under it. A feed follows what the model writes by scrolling itself,
        // and a menu on a message that went down with every line written
        // could not be read.
        const moved = (event) => {
            const el = from.current;
            if (node.current && event.target instanceof Node && node.current.contains(event.target)) return;
            const box = el && el.isConnected ? el.getBoundingClientRect() : null;
            if (!box || Math.abs(box.left - menu.was.left) > 1 || Math.abs(box.top - menu.was.top) > 1) close();
        };
        const keys = (event) => {
            const el = node.current;
            if (!el) return;
            const list = items(el);
            if (!list.length) {
                if (event.key === "Escape") {
                    close();
                    event.preventDefault();
                    event.stopPropagation();
                    return;
                }
                const nav = controls(el);
                const at = nav.indexOf(document.activeElement);
                const go = (i) => {
                    const item = nav[(i + nav.length) % nav.length];
                    if (item) item.focus({ preventScroll: true });
                };
                if (event.key === "ArrowDown") go(at + 1);
                else if (event.key === "ArrowUp") go(at < 0 ? -1 : at - 1);
                else if (event.key === "Home") go(0);
                else if (event.key === "End") go(-1);
                else if (event.key === "Enter" && at >= 0 && nav[at].tagName !== "INPUT") nav[at].click();
                else return;
                event.preventDefault();
                event.stopPropagation();
                return;
            }
            const at = list.indexOf(document.activeElement);
            const go = (i) => {
                const item = list[(i + list.length) % list.length];
                if (item) item.focus({ preventScroll: true });
            };
            const fire = (item) => {
                if (item && available(item)) item.click();
            };
            const digit = /^[1-9]$/.test(event.key) && !event.altKey && !event.ctrlKey && !event.metaKey;
            if (event.key === "Escape" || event.key === "Tab") close();
            else if (event.key === "ArrowDown") go(at + 1);
            else if (event.key === "ArrowUp") go(at < 0 ? -1 : at - 1);
            else if (event.key === "Home") go(0);
            else if (event.key === "End") go(-1);
            else if (event.key === "Enter" || event.key === " ") fire(list[at]);
            else if (digit) fire(list[Number(event.key) - 1]);
            else return;
            // The menu has the keys while it is open: an arrow is not the
            // next session, Escape is not the panel at the right.
            event.preventDefault();
            event.stopPropagation();
        };
        document.addEventListener("pointerdown", away, true);
        window.addEventListener("wheel", away, { capture: true, passive: true });
        window.addEventListener("scroll", moved, true);
        window.addEventListener("keydown", keys, true);
        window.addEventListener("blur", close);
        window.addEventListener("resize", close);
        return () => {
            document.removeEventListener("pointerdown", away, true);
            window.removeEventListener("wheel", away, { capture: true, passive: true });
            window.removeEventListener("scroll", moved, true);
            window.removeEventListener("keydown", keys, true);
            window.removeEventListener("blur", close);
            window.removeEventListener("resize", close);
        };
    }, [menu, close]);

    // A press follows the pointer, as in the browser's own menu: the item
    // under it is the one the keys go on from.
    const follow = (event) => {
        const item = event.target instanceof Element ? event.target.closest('[role="menuitem"]') : null;
        if (item && item !== document.activeElement) item.focus({ preventScroll: true });
    };

    const Body = menu && menu.Body;
    return html`
        <${MenuContext.Provider} value=${host}>
            ${children}
            ${menu && html`
                <div key=${menu.key} class="pkmenu ctxmenu" role="menu" aria-label=${menu.label}
                     tabindex="-1" ref=${node}
                     style=${spot ? `transform: translate(${spot.x}px, ${spot.y}px)` : ""}
                     onPointerMove=${follow}
                     onContextMenu=${(event) => event.preventDefault()}>
                    <${Body} ...${menu.props} />
                </div>
            `}
            <${Sheet} open=${Boolean(sheet)} onClose=${closeSheet} label=${sheet ? sheet.label : ""}>
                ${sheet && sheet.draw(closeSheet)}
            <//>
            ${layer && layer.draw(closeLayer, layer.spot)}
        <//>
    `;
}
