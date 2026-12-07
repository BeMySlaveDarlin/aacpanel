// Which folds of opened sessions the person closed. A fold stands open until
// the person closes it, and stays closed for its parent across a reload: the
// sessions a session opened are the work in view, and a list that folded them
// on its own would hide one that waits. Kept by the name of the parent, the
// way the link itself is kept; the latest few are kept, so a name that comes
// back long after is open again. Other screens keep their own folds the same
// way under keys of their own.

import { useCallback, useState } from "preact/hooks";

const FOLDS_KEY = "aacpanel.folds";

const FOLDS_KEPT = 32;

function readFolds(key) {
    try {
        const list = JSON.parse(localStorage.getItem(key) || "[]");
        return new Set(Array.isArray(list) ? list.filter((name) => typeof name === "string") : []);
    } catch {
        return new Set();
    }
}

function keepFolds(key, folded) {
    try {
        localStorage.setItem(key, JSON.stringify([...folded].slice(-FOLDS_KEPT)));
    } catch {
    }
}

// useFold is one fold of a list that several parts of a screen keep, each
// part with its own hook: a flip reads the list as stored, so two parts never
// write over each other's fold.
export function useFold(key, name) {
    const [folded, setFolded] = useState(() => readFolds(key).has(name));
    const toggle = useCallback(() => {
        const next = readFolds(key);
        if (next.has(name)) next.delete(name);
        else next.add(name);
        keepFolds(key, next);
        setFolded(next.has(name));
    }, [key, name]);
    return [folded, toggle];
}

// Separate kinds of folds keep their closed keys in separate storage lists.
export function useFolds(key = FOLDS_KEY) {
    const [folded, setFolded] = useState(() => readFolds(key));
    const toggle = useCallback((name) => setFolded((prev) => {
        const next = new Set(prev);
        if (next.has(name)) next.delete(name);
        else next.add(name);
        keepFolds(key, next);
        return next;
    }), [key]);
    return [folded, toggle];
}
