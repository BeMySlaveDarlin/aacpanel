// What a list of sessions keeps of every contour while another is shown: the
// place it was left at and the conversations its archive gave.

import { useLayoutEffect, useRef } from "preact/hooks";

import { useSessionsArchive } from "../../history.js";

// Where the list of each contour was left, by the name of the contour. A
// conversation, a project, the archive, the settings of a contour or another
// contour opens in place of the list, and the way back finds the list where
// it was left rather than at its top.
const kept = new Map();

// useKeptScroll keeps the place of the list a contour stands in; box selects
// what scrolls, from the element the ref goes on, which is always drawn. A
// list that goes on to another contour in the same box starts that one at its
// top the first time, not where the one before it stood.
export function useKeptScroll(name, box) {
    const ref = useRef(null);
    const stood = useRef(name);
    useLayoutEffect(() => {
        const list = ref.current && ref.current.closest(box);
        if (!list) return undefined;
        if (kept.has(name)) list.scrollTop = kept.get(name);
        else if (stood.current !== name) list.scrollTop = 0;
        stood.current = name;
        const onScroll = () => kept.set(name, list.scrollTop);
        list.addEventListener("scroll", onScroll, { passive: true });
        return () => list.removeEventListener("scroll", onScroll);
    }, [name, box]);
    return ref;
}

// The conversations the archive last gave of each contour, by its id on the
// map or by its name where the map has none.
const read = new Map();
const NONE = [];

// useRecentTalks reads the latest conversations of the contour shown and says
// what is known of any: of the one shown while it is read again, and of the
// others as they were last read. A list that lost its closed rows whenever
// its contour was left would grow shorter and lose its place with them.
export function useRecentTalks({ contour, profile, ...ask }) {
    const state = useSessionsArchive({ ...ask, contour, profile });
    if (state.kind === "ready") read.set(contour || profile, (state.archive && state.archive.rows) || NONE);
    return { state, rowsOf: (id, name) => read.get(id || name) || NONE };
}
