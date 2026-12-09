// A panel that drops from the control that opened it.
// It closes on a press anywhere outside that control and on Escape; the
// control itself toggles it, so the press that opened it does not count as
// one outside. On narrow windows the box shifts inside the viewport rather
// than clipping past the left edge.

import { useEffect, useLayoutEffect, useRef } from "preact/hooks";

import { html } from "../html.js";

export function Popover({ open, onClose, label, className = "dkpop", children }) {
    const box = useRef(null);

    useLayoutEffect(() => {
        const el = box.current;
        if (!open || !el) return undefined;
        const host = el.closest(".dkcenter");
        const fit = () => {
            const pad = 8;
            const winAvail = window.innerWidth - pad * 2;
            const hostAvail = host && host.clientWidth > 260 ? host.clientWidth - pad * 2 : winAvail;
            el.style.maxWidth = `${Math.max(240, Math.floor(Math.min(winAvail, hostAvail)))}px`;
            el.style.transform = "";
            const r = el.getBoundingClientRect();
            let dx = 0;
            if (r.right > window.innerWidth - pad) dx -= r.right - (window.innerWidth - pad);
            if (r.left + dx < pad) dx += pad - (r.left + dx);
            if (dx) el.style.transform = `translateX(${Math.round(dx)}px)`;
        };
        fit();
        window.addEventListener("resize", fit);
        const obs = host && typeof ResizeObserver !== "undefined" ? new ResizeObserver(fit) : null;
        if (obs) obs.observe(host);
        return () => {
            window.removeEventListener("resize", fit);
            if (obs) obs.disconnect();
        };
    }, [open]);

    useEffect(() => {
        if (!open) return undefined;
        const outside = (event) => {
            const anchor = box.current && box.current.parentElement;
            if (anchor && !anchor.contains(event.target)) onClose("outside");
        };
        const key = (event) => {
            if (event.key !== "Escape") return;
            event.preventDefault();
            event.stopPropagation();
            onClose("escape");
        };
        document.addEventListener("pointerdown", outside, true);
        document.addEventListener("keydown", key, true);
        return () => {
            document.removeEventListener("pointerdown", outside, true);
            document.removeEventListener("keydown", key, true);
        };
    }, [open, onClose]);

    if (!open) return null;
    return html`<div class=${className} role="dialog" aria-label=${label} ref=${box}>${children}</div>`;
}
