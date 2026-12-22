// A second sideways bar for a box wider than its place, at a desk.
//
// A wide table scrolls sideways by the bar along the bottom of its box, and a
// box taller than the screen keeps that bar out of sight until it is read to
// its end; a mouse with one wheel has no other way across. SideScroll is put
// right after such a box and stands in for its bar while the bar is out of
// sight: it rides the bottom edge of what is in sight of the box's scroller,
// as wide as the box and under it, and the two move together. Where the box's
// own bar is in sight, where the box is narrow and where it is off the screen,
// there is no second bar. A finger swipes the box across, so a phone gets
// nothing of this, not even the element.
//
// The bar is held in place by position: sticky, so scrolling moves it with no
// script in the way. What script does is say how far above the scroller's
// edge it stands — what lies over that edge (the dock of a brief, whose height
// follows its text) is found where the bar would be, and the bar stands on top
// of it — and whether the bar is wanted at all. That is worked out when the
// box comes on or off the screen, when a size changes, and on a scroll while
// the box is wide and on the screen; a box that is not is left alone.
import { useEffect, useRef } from "preact/hooks";

import { html } from "../html.js";
import { FINE, useMedia } from "./wide.js";

export function SideScroll() {
    const fine = useMedia(FINE);
    const anchor = useRef(null);
    const bar = useRef(null);
    const span = useRef(null);
    useEffect(() => (fine ? follow(anchor.current, bar.current, span.current) : undefined), [fine]);
    if (!fine) return null;
    return html`
        <div class="sidescroll" ref=${anchor} hidden>
            <div ref=${bar} tabindex="-1" aria-hidden="true"><div ref=${span}></div></div>
        </div>
    `;
}

// scrollerOf is the box a sticky element is held in: its nearest ancestor that
// scrolls or clips, or null for the window.
function scrollerOf(el) {
    for (let at = el.parentElement; at && at !== document.body && at !== document.documentElement; at = at.parentElement) {
        const style = getComputedStyle(at);
        if (/auto|scroll|hidden/.test(`${style.overflowX} ${style.overflowY}`)) return at;
    }
    return null;
}

// portOf is the part of the page a scroller shows, in the window's terms.
function portOf(scroller) {
    if (!scroller) return { top: 0, bottom: window.innerHeight, left: 0, right: window.innerWidth };
    const rect = scroller.getBoundingClientRect();
    const top = rect.top + scroller.clientTop;
    const left = rect.left + scroller.clientLeft;
    return { top, bottom: top + scroller.clientHeight, left, right: left + scroller.clientWidth };
}

// coverAt is what lies over the box at a point: the outermost element there
// that is neither in the box nor holding it — a dock, a button riding over the
// feed, a layer. Null when the box itself is what shows there.
function coverAt(x, y, box, own) {
    if (y < 0 || y >= window.innerHeight) return null;
    const hit = document.elementsFromPoint(x, y).find((el) => !own.contains(el));
    if (!hit || box.contains(hit) || hit.contains(box)) return null;
    let cover = hit;
    while (cover.parentElement && !cover.parentElement.contains(box)) cover = cover.parentElement;
    return cover;
}

function follow(anchor, bar, span) {
    const box = anchor.previousElementSibling;
    if (!box) return undefined;
    const scroller = scrollerOf(anchor);
    let seen = false;
    let wide = false;
    let on = false;
    let frame = 0;
    const covers = new Set();

    const hide = () => { anchor.hidden = true; };
    const place = () => {
        frame = 0;
        if (!seen || !wide) return hide();
        const rect = box.getBoundingClientRect();
        const port = portOf(scroller);
        const top = Math.max(port.top, 0);
        const x = Math.min(Math.max((rect.left + rect.right) / 2, port.left), port.right - 1);
        // The edge the bar stands on: the bottom of what is in sight, lifted
        // over whatever lies on it, and never under the box's own end.
        let floor = Math.min(port.bottom, window.innerHeight, rect.bottom);
        for (let i = 0; i < 3 && floor > top; i++) {
            const cover = coverAt(x, floor - 1, box, anchor);
            if (!cover) break;
            if (!covers.has(cover)) {
                covers.add(cover);
                sizes.observe(cover);
            }
            floor = Math.min(floor - 1, cover.getBoundingClientRect().top);
        }
        // The box ends above the edge: its own bar is in sight.
        if (rect.bottom <= floor + 1) return hide();
        const was = anchor.hidden;
        anchor.hidden = false;
        if (floor - bar.offsetHeight < Math.max(top, rect.top)) return hide();
        // A sticky offset counts from inside the scroller's padding.
        const pad = scroller ? parseFloat(getComputedStyle(scroller).paddingBottom) || 0 : 0;
        anchor.style.bottom = `${port.bottom - pad - floor}px`;
        const at = anchor.getBoundingClientRect();
        bar.style.left = `${rect.left + box.clientLeft - at.left}px`;
        bar.style.width = `${box.clientWidth}px`;
        span.style.width = `${box.scrollWidth}px`;
        // A hidden bar holds no place of its own: shown, it takes the box's.
        if (was) bar.scrollLeft = box.scrollLeft;
        return undefined;
    };
    const schedule = () => {
        if (!frame) frame = requestAnimationFrame(place);
    };
    // The box and the bar going sideways move nothing up or down.
    const moved = (event) => {
        if (event.target !== box && event.target !== bar) schedule();
    };

    const fromBox = () => {
        if (!anchor.hidden && Math.abs(bar.scrollLeft - box.scrollLeft) >= 1) bar.scrollLeft = box.scrollLeft;
    };
    const fromBar = () => {
        if (Math.abs(box.scrollLeft - bar.scrollLeft) >= 1) box.scrollLeft = bar.scrollLeft;
    };
    // A wheel that turns one way only moves the box across while the pointer
    // is on the bar, and lets the page scroll once the box is at its end.
    const wheel = (event) => {
        if (event.shiftKey || event.ctrlKey || Math.abs(event.deltaX) >= Math.abs(event.deltaY)) return;
        const step = event.deltaY * (event.deltaMode === 1 ? 40 : event.deltaMode === 2 ? box.clientWidth : 1);
        const next = Math.min(box.scrollWidth - box.clientWidth, Math.max(0, box.scrollLeft + step));
        if (Math.abs(next - box.scrollLeft) < 1) return;
        event.preventDefault();
        box.scrollLeft = next;
    };

    // Scrolls are heard only while the box is wide and on the screen; any
    // scroller counts, since an outer one moves the scroller the bar is held
    // in.
    const listen = () => {
        const next = seen && wide;
        if (next !== on) {
            on = next;
            const how = on ? "addEventListener" : "removeEventListener";
            document[how]("scroll", moved, { capture: true, passive: true });
            window[how]("resize", schedule);
            box[how]("scroll", fromBox, { passive: true });
            bar[how]("scroll", fromBar, { passive: true });
            bar[how]("wheel", wheel, { passive: false });
        }
        schedule();
    };

    const sizes = new ResizeObserver(() => {
        wide = box.scrollWidth - box.clientWidth > 1;
        listen();
    });
    sizes.observe(box);
    if (box.firstElementChild) sizes.observe(box.firstElementChild);
    if (scroller) sizes.observe(scroller);
    const sight = new IntersectionObserver((entries) => {
        seen = entries[entries.length - 1].isIntersecting;
        listen();
    });
    sight.observe(box);

    return () => {
        sight.disconnect();
        sizes.disconnect();
        seen = false;
        listen();
        if (frame) cancelAnimationFrame(frame);
        frame = 0;
        hide();
    };
}
