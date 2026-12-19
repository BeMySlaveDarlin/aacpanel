// Contour plugin chip source. The backend API is not wired yet, so the default
// source returns an empty list; callers subscribe via useContourChips so a test
// or future API client can swap the source through setChipSource.
import { useEffect, useState } from "preact/hooks";

const TONES = new Set(["ok", "warn", "bad", "idle"]);
const TONE_RANK = { idle: 0, ok: 1, warn: 2, bad: 3 };
const MAX_SEGMENTS = 3;

const emptySource = () => [];
let chipSource = emptySource;
let revision = 0;
const listeners = new Set();

function normalizeTone(value) {
    return typeof value === "string" && TONES.has(value) ? value : "idle";
}

function worstTone(segments) {
    let best = "idle";
    for (const seg of segments) {
        if (TONE_RANK[seg.tone] > TONE_RANK[best]) best = seg.tone;
    }
    return best;
}

function normalizeSegment(raw) {
    if (!raw || typeof raw !== "object") return null;
    const value = raw.value === null || raw.value === undefined ? "" : String(raw.value);
    return {
        icon: typeof raw.icon === "string" ? raw.icon : "",
        value,
        tone: normalizeTone(raw.tone),
        view: typeof raw.view === "string" ? raw.view : "",
        label: typeof raw.label === "string" ? raw.label : "",
    };
}

function normalizeChip(raw) {
    if (!raw || typeof raw !== "object") return null;
    const id = typeof raw.id === "string" ? raw.id : "";
    if (!id) return null;
    const segments = Array.isArray(raw.segments)
        ? raw.segments.slice(0, MAX_SEGMENTS).map(normalizeSegment).filter(Boolean)
        : [];
    if (segments.length === 0) return null;
    const tone = typeof raw.tone === "string" && TONES.has(raw.tone)
        ? raw.tone
        : worstTone(segments);
    return {
        id,
        name: typeof raw.name === "string" && raw.name ? raw.name : id,
        icon: typeof raw.icon === "string" ? raw.icon : "",
        tone,
        label: typeof raw.label === "string" ? raw.label : "",
        segments,
    };
}

export function contourChips(contour, name = "") {
    const raw = chipSource(contour, name);
    if (!Array.isArray(raw) || raw.length === 0) return [];
    return raw.map(normalizeChip).filter(Boolean);
}

export function setChipSource(fn) {
    chipSource = typeof fn === "function" ? fn : emptySource;
    revision += 1;
    for (const notify of listeners) notify(revision);
}

export function useContourChips(contour, name = "") {
    const [, setRev] = useState(revision);
    useEffect(() => {
        const listener = (next) => setRev(next);
        listeners.add(listener);
        setRev(revision);
        return () => listeners.delete(listener);
    }, []);
    return contourChips(contour, name);
}
