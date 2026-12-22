// The messages the page keeps before they leave. One written to a busy
// session waits here WAIT_MS: in the queue of a session on the stream a
// message can reach the turn under way the moment it arrives, and only while
// it is still on the page is taking it back or editing it sure. One written
// while the session still shows the question just answered waits until the
// session has moved past it.

import { useEffect, useRef, useState } from "preact/hooks";

import { useAction } from "../../actions/gate.js";
import { deliver, outcome } from "./composer.js";

export const WAIT_MS = 2000;

// due is when a waiting row leaves: WAIT_MS after it was written.
const due = (row) => Date.parse(row.at) + WAIT_MS;

// useHeld sends the rows the page holds — "waiting" when their time comes,
// "held" once holding is over — in the order they were written, one after
// another, so the session reads them in that order. A page that goes hidden,
// a page that is left and a conversation that is left let the waiting ones go
// at once: a message written is never lost because its wait was cut short.
// drop takes a waiting row off the page before it leaves and returns it, or
// null when it has already gone.
export function useHeld({ name, id, local, setLocal, holding }) {
    const run = useAction();
    const rows = useRef(local);
    rows.current = local;
    // The rows that left or were dropped: a row goes once, whichever of the
    // timer, the hidden page and the press reaches it first.
    const left = useRef(new Set());
    const line = useRef(Promise.resolve());
    const [clock, wake] = useState(0);

    const release = (list) => {
        const out = list.filter((row) => !left.current.has(row.key));
        if (!out.length) return;
        const keys = new Set(out.map((row) => row.key));
        out.forEach((row) => left.current.add(row.key));
        setLocal((was) => was.map((row) => (keys.has(row.key) ? { ...row, state: "sending" } : row)));
        for (const row of out) {
            line.current = line.current.then(async () => {
                const result = await deliver(run, name, row.hold);
                row.done({ hold: undefined, ...outcome(result) });
            });
        }
    };

    useEffect(() => {
        if (holding) return undefined;
        const now = Date.now();
        // A row whose time has not come keeps every row after it waiting too.
        const ready = [];
        for (const row of local) {
            if (row.state === "waiting" && due(row) > now) break;
            if (row.state === "waiting" || row.state === "held") ready.push(row);
        }
        release(ready);
        const next = local.find((row) => row.state === "waiting" && !left.current.has(row.key) && due(row) > now);
        if (!next) return undefined;
        const timer = setTimeout(() => wake((n) => n + 1), due(next) - now);
        return () => clearTimeout(timer);
    }, [holding, local, clock]);

    useEffect(() => {
        const flush = () => release(rows.current.filter((row) => row.state === "waiting"));
        const hidden = () => { if (document.visibilityState === "hidden") flush(); };
        document.addEventListener("visibilitychange", hidden);
        window.addEventListener("pagehide", flush);
        return () => {
            document.removeEventListener("visibilitychange", hidden);
            window.removeEventListener("pagehide", flush);
            flush();
        };
    }, [name, id]);

    const drop = (key) => {
        const row = rows.current.find((one) => one.key === key);
        if (!row || row.state !== "waiting" || left.current.has(key)) return null;
        left.current.add(key);
        setLocal((was) => was.filter((one) => one.key !== key));
        return row;
    };

    return { drop };
}
