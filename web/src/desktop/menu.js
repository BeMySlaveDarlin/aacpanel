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
function native(event, el, opts = null) {
    if (event.shiftKey) return true;
    if (!window.matchMedia(WIDE).matches) return true;
    const target = event.target instanceof Element ? event.target : null;
    if (target && target.closest(NATIVE)) return true;
    if (opts && opts.allowSelection) return false;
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

const f1 = (n) => n.toFixed(1);

// visibleRect returns the on-screen portion of el clipped by every overflow
// ancestor, any top-sticky heading inside a scroll container, and the
// viewport, or null when nothing of el is visible.
function visibleRect(el) {
    if (!el || !el.isConnected) return null;
    const r = el.getBoundingClientRect();
    let left = r.left;
    let top = r.top;
    let right = r.right;
    let bottom = r.bottom;
    if (right <= left || bottom <= top) return null;

    left = Math.max(left, 0);
    top = Math.max(top, 0);
    right = Math.min(right, window.innerWidth);
    bottom = Math.min(bottom, window.innerHeight);

    for (let p = el.parentElement; p && p !== document.documentElement; p = p.parentElement) {
        const cs = getComputedStyle(p);
        const ox = cs.overflowX;
        const oy = cs.overflowY;
        const clipX = ox === "hidden" || ox === "clip" || ox === "scroll" || ox === "auto";
        const clipY = oy === "hidden" || oy === "clip" || oy === "scroll" || oy === "auto";
        if (!clipX && !clipY) continue;
        const pr = p.getBoundingClientRect();
        if (clipX) {
            left = Math.max(left, pr.left + p.clientLeft);
            right = Math.min(right, pr.left + p.clientLeft + p.clientWidth);
        }
        if (clipY) {
            top = Math.max(top, pr.top + p.clientTop);
            bottom = Math.min(bottom, pr.top + p.clientTop + p.clientHeight);
            // A top-sticky heading inside the scroll box (such as the contour
            // bar) paints over cards scrolling under it; keep it dimmed too.
            for (let cur = el; cur && cur !== p; cur = cur.parentElement) {
                const first = cur.parentElement && cur.parentElement.firstElementChild;
                if (!first || first === cur || first.contains(el)) continue;
                const fcs = getComputedStyle(first);
                if (fcs.position !== "sticky" || fcs.top === "auto") continue;
                const fr = first.getBoundingClientRect();
                if (fr.width > 0 && fr.height > 0 && fr.right > left && fr.left < right && fr.top <= top + 1 && fr.bottom > top) {
                    top = Math.max(top, fr.bottom);
                }
            }
        }
    }

    if (right <= left || bottom <= top) return null;
    return { left, top, right, bottom };
}

// holePath builds an even-odd clip path covering the viewport except rect,
// using two disjoint subpaths so Skia draws no anti-aliased bridge seam.
function holePath(rect) {
    if (!rect) return "";
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    return `path(evenodd, "M0 0 H${f1(vw)} V${f1(vh)} H0 Z M${f1(rect.left)} ${f1(rect.top)} H${f1(rect.right)} V${f1(rect.bottom)} H${f1(rect.left)} Z")`;
}

// swallowDismiss consumes the tail of a pointer press that dismissed a modal
// menu (mousedown, pointerup, mouseup, click, auxclick) so the press cannot
// activate whatever sits under the scrim once the menu unmounts.
function swallowDismiss(downEvent, onDone) {
    const downTarget = downEvent.target;
    const downTrusted = downEvent.isTrusted;
    let released = false;
    let timer = 0;
    const sameTarget = (target) => (downTarget instanceof Node && target instanceof Node
        && (downTarget.contains(target) || target.contains(downTarget)));
    const stop = () => {
        clearTimeout(timer);
        window.removeEventListener("pointerdown", onNext, true);
        window.removeEventListener("keydown", onNext, true);
        window.removeEventListener("pointercancel", stop, true);
        window.removeEventListener("blur", stop);
        window.removeEventListener("mousedown", onSwallow, true);
        window.removeEventListener("pointerup", onUp, true);
        window.removeEventListener("mouseup", onUp, true);
        window.removeEventListener("click", onClick, true);
        window.removeEventListener("auxclick", onClick, true);
        onDone();
    };
    const onNext = () => stop();
    const onSwallow = (event) => {
        event.preventDefault();
        event.stopPropagation();
    };
    const onUp = (event) => {
        released = true;
        onSwallow(event);
        clearTimeout(timer);
        timer = setTimeout(stop, 0);
    };
    const onClick = (event) => {
        if (released || event.isTrusted || sameTarget(event.target)) {
            onSwallow(event);
        }
        stop();
    };
    window.addEventListener("pointerdown", onNext, true);
    window.addEventListener("keydown", onNext, true);
    window.addEventListener("pointercancel", stop, true);
    window.addEventListener("blur", stop);
    window.addEventListener("mousedown", onSwallow, true);
    window.addEventListener("pointerup", onUp, true);
    window.addEventListener("mouseup", onUp, true);
    window.addEventListener("click", onClick, true);
    window.addEventListener("auxclick", onClick, true);
    // A synthetic pointerdown without a release (as in a test that fires
    // pointerdown alone) does not leave listeners waiting past the current turn.
    if (!downTrusted) timer = setTimeout(stop, 0);
    return stop;
}

export function MenuHost({ children }) {
    const [menu, setMenu] = useState(null);
    const [sheet, setSheet] = useState(null);
    const [layer, setLayer] = useState(null);
    const [spot, setSpot] = useState(null);
    const node = useRef(null);
    const scrimNode = useRef(null);
    const placeRef = useRef(null);
    const openRef = useRef(false);
    const disarm = useRef(null);
    // What the menu was opened from, the focus goes back to as it closes: a
    // menu the keyboard opened leaves the keyboard where it was.
    const from = useRef(null);
    const seq = useRef(0);

    useEffect(() => () => { if (disarm.current) disarm.current(); }, []);

    const back = useCallback(() => {
        const el = from.current;
        if (el && el.isConnected) el.focus({ preventScroll: true });
    }, []);

    const close = useCallback(() => {
        // Mark closed synchronously: Preact runs effect cleanups asynchronously,
        // so a click on a confirmation sheet opened right after onDone() must
        // not hit a stale modal capture guard.
        openRef.current = false;
        setMenu(null);
        setSpot(null);
        back();
    }, [back]);

    useBackClose(Boolean(menu) && !window.matchMedia(WIDE).matches, close);

    // The object is the element whose handler took the click, or the one a
    // handler names: a feed finds the path under the click among the words
    // of a message it draws.
    const open = useCallback((event, Body, props, label, el = event.currentTarget, opts = null, cutout = el) => {
        if (event.defaultPrevented || native(event, el, opts)) return;
        event.preventDefault();
        if (disarm.current) disarm.current();
        from.current = el;
        openRef.current = true;
        seq.current += 1;
        setSpot(null);
        const target = cutout instanceof Element ? cutout : el;
        const box = el.getBoundingClientRect();
        const modal = Boolean(opts && opts.modal);
        setMenu({ Body, props, label, modal, target, at: anchorOf(event, el), was: { left: box.left, top: box.top }, key: seq.current });
    }, []);

    const openAt = useCallback((Body, props, label, el, event, opts = null) => {
        if (!el) return;
        if (disarm.current) disarm.current();
        from.current = el;
        openRef.current = true;
        seq.current += 1;
        setSpot(null);
        const box = el.getBoundingClientRect();
        const modal = Boolean(opts && opts.modal);
        const at = opts && opts.at
            ? opts.at
            : event && (event.clientX || event.clientY)
            ? anchorOf(event, el)
            : { left: box.left, right: box.right, top: box.top, bottom: box.bottom };
        setMenu({ Body, props, label, modal, target: el, at, was: { left: box.left, top: box.top }, key: seq.current });
    }, []);

    const menuOf = useCallback((Body, props, label, opts = null) => (Body
        ? (event, el, cutout) => open(event, Body, props, label, el, opts, cutout)
        : undefined), [open]);

    const holdOf = useCallback((Body, props, label, el, press, event, opts = null, cutout = el) => {
        if (!el) return;
        if (disarm.current) disarm.current();
        from.current = el;
        openRef.current = true;
        seq.current += 1;
        setSpot(null);
        const target = cutout instanceof Element ? cutout : el;
        const box = el.getBoundingClientRect();
        const modal = Boolean(opts && opts.modal);
        const at = press ? { left: press.x, right: press.x, top: press.y, bottom: press.y } : anchorOf(event, el);
        setMenu({ Body, props, label, modal, target, at, was: { left: box.left, top: box.top }, key: seq.current });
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
    const host = useMemo(() => ({ menuOf, holdOf, openAt, done: close, sheet: showSheet, layer: showLayer }), [menuOf, holdOf, openAt, close, showSheet, showLayer]);

    // The menu is measured and placed before it is first painted, and again
    // when what it holds changes size — an item that waited on the host goes
    // or changes its words.
    useLayoutEffect(() => {
        const el = node.current;
        if (!menu || !el) return undefined;
        const place = () => setSpot(placeMenu(menu.at, el.getBoundingClientRect(), window.innerWidth, window.innerHeight));
        placeRef.current = place;
        place();
        const first = items(el).find(available) || controls(el)[0];
        (first || el).focus({ preventScroll: true });
        const sized = new ResizeObserver(place);
        sized.observe(el);
        return () => {
            placeRef.current = null;
            sized.disconnect();
        };
    }, [menu]);

    // A modal menu dims everything outside its card cutout before first paint
    // and keeps that cutout aligned as the list scrolls, rebuilds or resizes.
    // Removing the card from the DOM (the session closed) takes the menu down.
    useLayoutEffect(() => {
        if (!menu || !menu.modal) return undefined;
        const target = menu.target;
        let lastPath = null;
        const sync = () => {
            if (!target || !target.isConnected) {
                close();
                return;
            }
            const scrim = scrimNode.current;
            if (!scrim) return;
            const next = holePath(visibleRect(target));
            if (next !== lastPath) {
                lastPath = next;
                scrim.style.clipPath = next;
            }
        };
        sync();
        const onResize = () => {
            if (placeRef.current) placeRef.current();
            sync();
        };
        const onMutate = (records) => {
            const scrim = scrimNode.current;
            const popup = node.current;
            if (records.every((r) => r.target === scrim || (popup && popup.contains(r.target)))) return;
            sync();
        };
        const observed = new ResizeObserver(sync);
        if (target && target.isConnected) {
            observed.observe(target);
            if (target.parentElement) observed.observe(target.parentElement);
            for (let p = target.parentElement; p && p !== document.documentElement; p = p.parentElement) {
                const oy = getComputedStyle(p).overflowY;
                if (oy === "auto" || oy === "scroll" || oy === "hidden") {
                    observed.observe(p);
                    if (p.firstElementChild) observed.observe(p.firstElementChild);
                    break;
                }
            }
        }
        const mut = new MutationObserver(onMutate);
        mut.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["hidden", "class", "style"] });
        window.addEventListener("scroll", sync, true);
        window.addEventListener("resize", onResize);
        return () => {
            observed.disconnect();
            mut.disconnect();
            window.removeEventListener("scroll", sync, true);
            window.removeEventListener("resize", onResize);
        };
    }, [menu, close]);

    useLayoutEffect(() => {
        if (!menu) return undefined;
        const modal = Boolean(menu.modal);
        const inMenu = (target) => Boolean(node.current && target instanceof Node && node.current.contains(target));
        const inCard = (event) => {
            if (!modal) return false;
            const target = menu.target;
            if (!target || !target.isConnected) return false;
            if (!(event.target instanceof Node) || !target.contains(event.target)) return false;
            const rect = visibleRect(target);
            if (!rect) return false;
            if (typeof event.clientX === "number" && (event.clientX !== 0 || event.clientY !== 0)) {
                return event.clientX >= rect.left && event.clientX <= rect.right
                    && event.clientY >= rect.top && event.clientY <= rect.bottom;
            }
            return true;
        };
        const away = (event) => {
            if (!openRef.current || !node.current) return;
            if (inMenu(event.target) || inCard(event)) return;
            if (modal && event.type === "pointerdown" && event.button !== 2) {
                event.preventDefault();
                event.stopPropagation();
                if (disarm.current) disarm.current();
                disarm.current = swallowDismiss(event, () => { disarm.current = null; });
            }
            close();
        };
        const blockClick = (event) => {
            if (!openRef.current || !node.current) return;
            if (inMenu(event.target) || inCard(event)) return;
            event.preventDefault();
            event.stopPropagation();
            close();
        };
        const quietTip = (event) => {
            if (!openRef.current || !node.current) return;
            if (inMenu(event.target)) return;
            event.stopPropagation();
        };
        // A scroll takes a non-modal menu down once it has moved the object from
        // under it. A feed follows what the model writes by scrolling itself,
        // and a menu on a message that went down with every line written
        // could not be read.
        const moved = (event) => {
            const el = from.current;
            if (inMenu(event.target)) return;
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
        window.addEventListener("pointerdown", away, true);
        window.addEventListener("keydown", keys, true);
        if (modal) {
            window.addEventListener("click", blockClick, true);
            window.addEventListener("auxclick", blockClick, true);
            document.addEventListener("pointerover", quietTip, true);
        } else {
            window.addEventListener("wheel", away, { capture: true, passive: true });
            window.addEventListener("scroll", moved, true);
            window.addEventListener("blur", close);
            window.addEventListener("resize", close);
        }
        return () => {
            window.removeEventListener("pointerdown", away, true);
            window.removeEventListener("keydown", keys, true);
            if (modal) {
                window.removeEventListener("click", blockClick, true);
                window.removeEventListener("auxclick", blockClick, true);
                document.removeEventListener("pointerover", quietTip, true);
            } else {
                window.removeEventListener("wheel", away, { capture: true, passive: true });
                window.removeEventListener("scroll", moved, true);
                window.removeEventListener("blur", close);
                window.removeEventListener("resize", close);
            }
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
            ${menu && menu.modal && html`
                <div key=${`scrim-${menu.key}`} class="ctxscrim" aria-hidden="true" ref=${scrimNode}></div>
            `}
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
