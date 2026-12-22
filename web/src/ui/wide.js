// Screen width as the layout signal, and the pointer as the signal of what
// a hand can hold.
import { useEffect, useState } from "preact/hooks";

export const WIDE = "(min-width: 1100px)";

// FINE is a pointer that aims: a mouse or a trackpad, which can hold a
// scrollbar where a finger swipes the box instead.
export const FINE = "(hover: hover) and (pointer: fine)";

export function useMedia(query) {
    const [on, setOn] = useState(() => window.matchMedia(query).matches);

    useEffect(() => {
        const mq = window.matchMedia(query);
        const change = (e) => setOn(e.matches);
        mq.addEventListener("change", change);
        setOn(mq.matches);
        return () => mq.removeEventListener("change", change);
    }, [query]);

    return on;
}

export function useWide() {
    return useMedia(WIDE);
}
