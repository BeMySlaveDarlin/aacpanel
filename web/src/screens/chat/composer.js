import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { useAction } from "../../actions/gate.js";
import { commandHints, parseCommand, parseSide, sessionHints } from "../../actions/registry.js";
import { knows, whyNot } from "../../exec.js";
import { isRemote, stripKey } from "../../nodes.js";
import { AGY_STOP } from "../../agent.js";
import { mayFocus, regain } from "../../ui/focus.js";
import { Icon } from "../../ui/icons.js";
import { useToast } from "../../ui/toasts.js";
import { WIDE } from "../../ui/wide.js";
import { dictation, HOLD_MS, join, listen, speech } from "./dictate.js";
import { clipName, FILES_MAX, intake, mb, pickedAttachments, PickFile } from "./tools.js";
import { withQuote } from "./quote.js";
import { canRunShell, sendShell, shellOf } from "./shell.js";
import { watchKeyboard } from "../../ui/keyboard.js";
import { mergePlaces, PlaceCard, placeKey, PLACES_MAX, placesText, readPlaces } from "./place.js";
import { completionAt, useCompletions } from "./autocomplete.js";

const MAX_COMPOSER = 112;

const DRAFTS_KEY = "aacpanel.drafts";
const DRAFT_PLACES_KEY = "aacpanel.draft.places";

const DRAFT_TTL = 7 * 24 * 60 * 60 * 1000;

const DRAFT_MAX = 20;

function readJSONMap(storageKey) {
    try {
        const all = JSON.parse(localStorage.getItem(storageKey) || "{}");
        return all && typeof all === "object" ? all : {};
    } catch {
        return {};
    }
}

function drafts() {
    return readJSONMap(DRAFTS_KEY);
}

function keep(all) {
    const edge = Date.now() - DRAFT_TTL;
    const live = Object.entries(all)
        .filter(([, one]) => one && typeof one.text === "string" && (one.at || 0) > edge)
        .sort((a, b) => (b[1].at || 0) - (a[1].at || 0));
    return Object.fromEntries(live.slice(0, DRAFT_MAX));
}

function keepPlaces(all) {
    const edge = Date.now() - DRAFT_TTL;
    const live = Object.entries(all)
        .filter(([, one]) => one && Array.isArray(one.places) && one.places.length > 0 && (one.at || 0) > edge)
        .sort((a, b) => (b[1].at || 0) - (a[1].at || 0));
    return Object.fromEntries(live.slice(0, DRAFT_MAX));
}

function savedPlaces(key) {
    const one = key ? readJSONMap(DRAFT_PLACES_KEY)[key] : null;
    if (!one || !Array.isArray(one.places)) return [];
    return one.places.filter((p) => p && (p.kind === "file" || p.kind === "call")).slice(0, PLACES_MAX);
}

function writeSavedPlaces(key, list) {
    if (!key) return;
    const all = keepPlaces(readJSONMap(DRAFT_PLACES_KEY));
    if (list && list.length > 0) all[key] = { places: list.slice(0, PLACES_MAX), at: Date.now() };
    else delete all[key];
    try {
        localStorage.setItem(DRAFT_PLACES_KEY, JSON.stringify(all));
    } catch {
    }
}

// State keeps its conversation key so switching sessions never draws or saves
// the previous conversation's cards under the new key.
function useDraftPlaces(key) {
    const [state, setState] = useState(() => ({ key, list: savedPlaces(key) }));
    const keyRef = useRef(key);
    keyRef.current = key;
    useEffect(() => {
        setState((was) => (was.key === key ? was : { key, list: savedPlaces(key) }));
    }, [key]);
    const list = state.key === key ? state.list : [];
    const setPlaces = useCallback((next) => {
        setState((was) => {
            const base = was.key === key ? was.list : savedPlaces(key);
            const raw = typeof next === "function" ? next(base) : next;
            const resolved = Array.isArray(raw) ? raw.slice(0, PLACES_MAX) : [];
            if (keyRef.current === key) writeSavedPlaces(key, resolved);
            return { key, list: resolved };
        });
    }, [key]);
    return [list, setPlaces];
}

const DRAFT_FILES = new Map();
const DRAFT_FILES_BYTES = 64 * 1024 * 1024;

function packBytes(list) {
    let total = 0;
    for (const f of Array.isArray(list) ? list : []) {
        if (!f) continue;
        const encoded = (typeof f.data === "string" ? f.data.length : 0)
            + (typeof f.preview === "string" ? f.preview.length : 0);
        total += encoded || Number(f.size) || 0;
    }
    return total;
}

function writeDraftFiles(k, value, currentKey) {
    DRAFT_FILES.delete(k);
    if (value && value.length) DRAFT_FILES.set(k, value);
    let total = 0;
    for (const list of DRAFT_FILES.values()) total += packBytes(list);
    for (const oldest of Array.from(DRAFT_FILES.keys())) {
        if (DRAFT_FILES.size <= DRAFT_MAX && total <= DRAFT_FILES_BYTES) break;
        if (oldest === currentKey) continue;
        total -= packBytes(DRAFT_FILES.get(oldest));
        DRAFT_FILES.delete(oldest);
    }
}

export function readDraftFiles(key) {
    return key && DRAFT_FILES.has(key) ? DRAFT_FILES.get(key) : [];
}

export function useDraftFiles(key) {
    const read = readDraftFiles;
    const [files, setState] = useState(() => read(key));
    const keyRef = useRef(key);
    keyRef.current = key;
    useEffect(() => {
        setState(read(key));
    }, [key]);
    const setFiles = useCallback((next) => {
        const k = key;
        if (!k) {
            if (keyRef.current === k) setState(next);
            return;
        }
        const prev = read(k);
        const value = typeof next === "function" ? next(prev) : next;
        const list = Array.isArray(value) ? value : [];
        writeDraftFiles(k, list, keyRef.current);
        if (keyRef.current === k) setState(list);
    }, [key]);
    return [files, setFiles];
}

function useDraft(id) {
    const [text, setText] = useState(() => saved(id));
    const idRef = useRef(id);
    const textRef = useRef(text);
    if (idRef.current !== id) {
        idRef.current = id;
        textRef.current = saved(id);
    }
    useEffect(() => {
        const fresh = saved(id);
        textRef.current = fresh;
        setText(fresh);
    }, [id]);

    const write = (value) => {
        const next = typeof value === "function" ? value(textRef.current) : value;
        textRef.current = next;
        setText(next);
        if (!id) return;
        const all = keep(drafts());
        if (next.trim()) all[id] = { text: next, at: Date.now() };
        else delete all[id];
        try {
            localStorage.setItem(DRAFTS_KEY, JSON.stringify(all));
        } catch {
        }
    };

    return [text, write];
}

// useDictate hangs dictation off the send button, and no second button appears.
// An empty field has nothing to send, so the button is a switch there: one press
// starts listening, the next stops it, and what was heard stays in the field. A
// field with words in it is the send button it has always been — a press sends,
// and only a press held past HOLD_MS talks, until the finger comes off. Either
// way the dictation lands after what is already written.
function useDictate(text, setText, toast) {
    const [live, setLive] = useState(false);
    const on = dictation() && Boolean(speech());
    const timer = useRef(null);
    const ear = useRef(null);
    const how = useRef("");
    const spoke = useRef(false);
    const latest = useRef(text);
    latest.current = text;

    useEffect(() => () => {
        clearTimeout(timer.current);
        if (ear.current) ear.current.stop();
    }, []);

    // start opens the microphone either way it was asked for. What stood in the
    // field at that moment is kept: the dictation reports the whole of what it
    // has heard each time, so the field is written anew from that rather than
    // added to, and the same words arriving twice change nothing. Words already
    // written stay where they are and the dictation lands after them.
    const start = (mode) => {
        timer.current = null;
        how.current = mode;
        // Only a held press leaves a click behind to be swallowed: the press
        // that ends a switched-on dictation is that click.
        spoke.current = mode === "hold";
        const base = latest.current;
        ear.current = listen({
            onSaid: (heard) => {
                latest.current = join(base, heard);
                setText(latest.current);
            },
            onEnd: (why) => {
                ear.current = null;
                how.current = "";
                setLive(false);
                if (why) toast("Dictation", why, true);
            },
        });
        if (ear.current) setLive(true);
        else spoke.current = false;
    };

    const stop = () => { if (ear.current) ear.current.stop(); };

    return {
        on,
        live,
        // tap reports whether a press should be answered by the microphone
        // rather than by sending, and does it. An empty field is a switch: one
        // press starts, the next stops, and what was heard stays in the field.
        // A field with words in it is the send button, and only a held press
        // talks.
        tap: (empty) => {
            if (!on) return false;
            if (ear.current) {
                // A press held to talk is ended by the release, not by the
                // click that comes after it.
                if (how.current === "tap") stop();
                return true;
            }
            if (spoke.current) {
                spoke.current = false;
                return true;
            }
            if (!empty) return false;
            start("tap");
            return true;
        },
        down: (e, empty) => {
            if (!on || ear.current || empty || (e.button !== undefined && e.button > 0)) return;
            if (e.currentTarget.setPointerCapture) e.currentTarget.setPointerCapture(e.pointerId);
            clearTimeout(timer.current);
            timer.current = setTimeout(() => start("hold"), HOLD_MS);
        },
        up: () => {
            clearTimeout(timer.current);
            timer.current = null;
            if (!ear.current || how.current !== "hold") return;
            stop();
            // The click that follows a release is swallowed by the mark, but a
            // release does not always bring one — a touch cancelled, a finger
            // dragged off. Dropping the mark in the next task lets the click
            // through if it comes and forgets it if it does not, so a dictation
            // can never swallow the send after it.
            setTimeout(() => { spoke.current = false; }, 0);
        },
    };
}

// The commands a session on the stream takes, asked for once per session the
// first time the list is opened: a skill installed since is picked up by the
// next session, as it is by claude.
const sessionLists = new Map();

function useSessionCommands(name, id, want) {
    const key = `${name}|${id || ""}`;
    const [, redraw] = useState(0);
    useEffect(() => {
        if (!want || !name || sessionLists.has(key)) return;
        sessionLists.set(key, { state: "loading" });
        (async () => {
            let got = { state: "unknown" };
            try {
                const r = await fetch(`/api/session/commands?name=${encodeURIComponent(name)}`, { credentials: "same-origin" });
                const body = r.ok ? await r.json() : null;
                if (body && body.state === "ok" && body.transport === "stream" && Array.isArray(body.list)) {
                    got = { state: "ok", list: body.list };
                }
            } catch {
            }
            sessionLists.set(key, got);
            redraw((n) => n + 1);
        })();
    }, [want, key]);
    const held = sessionLists.get(key);
    return held && held.state === "ok" ? held.list : null;
}

function saved(id) {
    const one = id ? drafts()[id] : null;
    return (one && one.text) || "";
}

// deliver sends a message into a session, with files or without them;
// options go with the message to the gate (see useAction).
export function deliver(run, name, { text, files, messageId, act, step, answer, note, dismiss, exec }, options = {}) {
    if (dismiss) {
        if (!knows(exec, "session.dismiss")) return { ok: false, error: whyNot(exec, "session.dismiss") };
        return run("session.dismiss", name, { ask: dismiss });
    }
    // The service builds the reply to an act from its stored title, so the
    // browser sends the answer instead of another copy of that message template.
    if (act) return run("session.send", name, { act, answer, note, ...(step ? { step } : {}) });
    const pack = files || [];
    return pack.length
        ? run("session.file", name, {
            text,
            files: pack.map((f) => (f.preview
                ? { name: f.name, data: f.data, preview: f.preview }
                : { name: f.name, data: f.data })),
        }, options)
        : run("session.send", name, messageId ? { text, messageId } : { text }, options);
}

// messageID names a message to a session whose queue the panel can take it
// back from while it waits there. A message with files goes as files, and the
// queue knows no name for it.
export function messageID(named, pack) {
    if (!named || pack.length || typeof crypto === "undefined" || !crypto.randomUUID) return undefined;
    return crypto.randomUUID();
}

// outcome turns a send result into the state of the local message row.
export function outcome(result) {
    return result.ok
        ? { state: "queued" }
        : { state: "failed", error: result.error || "did not go out" };
}

// asksSend reports whether this key press asks to send what is typed.
export function asksSend(e, wide) {
    if (e.key !== "Enter" || e.repeat || e.isComposing) return false;
    if (e.shiftKey || e.altKey) return false;
    return Boolean(wide || e.ctrlKey || e.metaKey);
}

// Composer writes into a live session. What it reads in the words beyond the
// words is the agent's to plug in: commands after a leading "/" and their
// list, a command for the shell after a leading "!", a name on each message
// it can be taken back from the queue by, and what the field says while a
// busy session would only queue it. Without them the words go as they are.
// A message a busy session would queue, or one written behind another still
// on its way, is handed to the screen to wait on the page first (see
// hold.js); the field stays open meanwhile. onRecall takes the newest message
// on its way back into an empty field and reports whether it did.
export function Composer({ name, id, exec, busy, stream, commands = false, shell = false, ids = false, agy = false, stopOptions = null, waits = "", hold, behind = false, onRecall, files, onFiles, onDropFile, onDropFiles, onLocal, onLocalDone, insert, focus, onAsk, onPicker, onScreen, onSide, strip, beforeSend, hint: askedHint = "" }) {
    watchKeyboard();
    const run = useAction();
    const toast = useToast();
    const area = useRef(null);
    const [text, setText] = useDraft(id);
    const [selection, setSelection] = useState(null);
    const caret = useRef(null);
    const select = (e) => setSelection({ text: e.currentTarget.value, start: e.currentTarget.selectionStart, end: e.currentTarget.selectionEnd });
    useLayoutEffect(() => {
        if (caret.current === null || !area.current) return;
        area.current.setSelectionRange(caret.current, caret.current);
        caret.current = null;
    }, [text]);
    const placeKeyId = id || name;
    const [places, setPlaces] = useDraftPlaces(placeKeyId);
    const placesRef = useRef({ key: placeKeyId, list: places });
    placesRef.current = { key: placeKeyId, list: places };
    const [sending, setSending] = useState(false);
    const addPlace = useCallback((incoming) => {
        if (!incoming) return false;
        const k = placeKey(incoming);
        const cur = placesRef.current.key === placeKeyId ? placesRef.current.list : savedPlaces(placeKeyId);
        if (cur.some((p) => placeKey(p) === k)) return true;
        if (cur.length >= PLACES_MAX) {
            toast(`At most ${PLACES_MAX} references per message`, "", true);
            return false;
        }
        const next = [...cur, incoming];
        placesRef.current = { key: placeKeyId, list: next };
        setPlaces(next);
        return true;
    }, [placeKeyId, setPlaces, toast]);
    useEffect(() => {
        if (!insert || (!insert.text && !insert.place && !(insert.places && insert.places.length))) return;
        // A message taken back comes as it was written, ahead of whatever the
        // composer already holds; a command goes in front of it, so what is
        // typed becomes what the command is about; a quote comes as a quote;
        // a shared payload appends without overwriting an existing draft or cards.
        if (insert.append) {
            let appended = insert.text || "";
            if (insert.place) {
                if (!addPlace(insert.place)) {
                    appended = appended ? `${insert.place.path}\n\n${appended}` : insert.place.path;
                }
            }
            if (appended) {
                setText((cur) => (cur.trim() ? `${cur.trimEnd()}\n\n${appended}` : appended));
            }
            if (mayFocus()) {
                requestAnimationFrame(() => {
                    const el = area.current;
                    if (!el) return;
                    el.focus();
                    el.setSelectionRange(el.value.length, el.value.length);
                });
            }
            return;
        }
        if (insert.place) {
            addPlace(insert.place);
        } else if (insert.places && insert.places.length) {
            for (const p of insert.places) addPlace(p);
        } else if (insert.message) {
            const quoted = readPlaces(insert.text);
            if (quoted && quoted.places.length) {
                const cur = placesRef.current.key === placeKeyId ? placesRef.current.list : savedPlaces(placeKeyId);
                const merged = mergePlaces(quoted.places, cur);
                placesRef.current = { key: placeKeyId, list: merged };
                setPlaces(merged);
            }
            const words = quoted ? quoted.text : insert.text;
            setText((cur) => (cur.trim() && words ? `${words}\n\n${cur}` : words || cur));
        } else if (insert.command) setText(`${insert.text}${text.trimStart()}`);
        else setText(withQuote(insert.text, text));
        if (insert.focus !== false) {
            requestAnimationFrame(() => {
                const el = area.current;
                if (!el) return;
                el.focus();
                el.setSelectionRange(el.value.length, el.value.length);
            });
        }
    }, [insert && insert.key]);
    useEffect(() => {
        if (!mayFocus()) return;
        const el = area.current;
        if (!el) return;
        el.focus();
        el.setSelectionRange(el.value.length, el.value.length);
    }, [focus]);
    const wasSending = useRef(false);
    useEffect(() => {
        const back = wasSending.current && !sending;
        wasSending.current = sending;
        if (back) regain(area.current);
    }, [sending]);
    // Two presses can land in the same frame — a phone answers one touch with a
    // click of its own — and both run the closure of the draw they were made in,
    // where the flag that disables the button is still off and the draft is
    // still whole. The latch is taken before anything leaves and dropped only
    // once the screen has been drawn without that draft.
    const taken = useRef(false);
    const hear = useDictate(text, setText, toast);
    const ready = knows(exec, "session.send");
    const why = whyNot(exec, "session.send");
    const canStop = knows(exec, "session.stop");
    const stopWhy = whyNot(exec, "session.stop");
    const canFile = knows(exec, "session.file");
    const fileWhy = whyNot(exec, "session.file");
    const canCmd = commands && knows(exec, "session.command");
    const canShell = canRunShell(exec, stream, shell);
    const pack = files || [];
    const hasPlaces = places.length > 0;
    useEffect(() => { taken.current = false; }, [text, places, pack.length, sending]);
    const cmd = canCmd && !pack.length && !hasPlaces ? parseCommand(text, stream, agy) : null;
    // /model and /effort with nothing after them are a request for the list,
    // as they are in a terminal: sending them opens it instead.
    const lists = cmd && !cmd.arg && onPicker && (cmd.command === "model" || cmd.command === "effort")
        ? cmd.command : "";
    // A command the panel answers with a screen of its own opens it.
    const remote = isRemote(name);
    const opens = cmd && cmd.screen && onScreen && (!remote || cmd.command === "rename") ? cmd.command : "";
    // A question aside on the stream is the panel's to ask: it goes to the side
    // chat and never into the conversation.
    const side = !remote && stream && onSide && !pack.length && !hasPlaces ? parseSide(text) : null;
    // A leading "!" on the stream is a command for the shell of the session,
    // as it is in the composer of a terminal; a session in tmux takes it as
    // typed.
    const bang = !remote && stream && canShell && !pack.length && !hasPlaces ? shellOf(text) : null;
    const listing = canCmd && !pack.length && !hasPlaces && !(cmd && cmd.ready) && !lists && !opens && !(side && side.question);
    // On the stream the list is the session's own, every command and skill it
    // takes; until it has come, and in tmux, the panel's own list stands.
    const theirs = useSessionCommands(name, id, stream && listing && text.startsWith("/"));
    const at = completionAt(text, selection?.text === text ? selection.start : text.length,
        selection?.text === text ? selection.end : text.length);
    const completions = useCompletions(name, at);
    const rawHints = at ? completions : listing ? (stream && theirs ? sessionHints(text, theirs, agy) : commandHints(text, stream, agy)) : [];
    const hints = remote && !at
        ? rawHints.filter((h) => h.label !== "/btw" && (!h.screen || h.label === "/rename"))
        : rawHints;
    const [hot, setHot] = useState(0);
    useEffect(() => { setHot(0); }, [text, at?.from, at?.query]);
    const wideNow = typeof window !== "undefined" && window.matchMedia(WIDE).matches;
    // With dictation on, an empty field shows the microphone rather than the
    // arrow: there is nothing to send yet, and a disabled button takes no press
    // to hold. The moment there are words it is the send button again. The
    // emptiness is folded into cantSend rather than kept beside it, so the
    // button and the key that sends keep asking one question.
    const canTalk = hear.on && !cmd && !pack.length;
    const asMic = canTalk && !text.trim() && !hasPlaces;
    const cantSend = !ready || sending
        || (side ? false : bang ? !bang.command : cmd ? !(cmd.ready || lists || opens) : (pack.length ? !canFile : (!text.trim() && !hasPlaces && !canTalk)));
    const stopping = busy && !text.trim() && !pack.length && !hasPlaces;
    const shown = stripKey(name);
    const hint = askedHint || placeholder(ready, why, shown, pack, busy ? waits : "");

    // The field fits its words whichever way they changed — typed, cleared by
    // a send, dictated, put back from the queue, picked from the list, the
    // draft of another conversation — and the hint an empty field shows.
    // Fitting reads the layout of the whole page, so it runs when these change
    // and when the field changes its width, not on every render of the screen.
    useLayoutEffect(() => grow(area.current), [text, hint]);
    useEffect(() => {
        const el = area.current;
        if (!el || typeof ResizeObserver === "undefined") return undefined;
        let width = el.clientWidth;
        const refit = () => {
            if (el.clientWidth === width) return;
            width = el.clientWidth;
            grow(el);
        };
        const eye = new ResizeObserver(refit);
        eye.observe(el);
        return () => eye.disconnect();
    }, []);

    const stop = async () => {
        if (sending || taken.current) return;
        taken.current = true;
        setSending(true);
        await run("session.stop", name, {}, stopOptions || {});
        setSending(false);
    };

    const pick = (item) => {
        if (!item || item.off) return;
        const value = at ? text.slice(0, at.from) + item.value + text.slice(at.to) : item.value;
        if (at) {
            caret.current = at.from + item.value.length;
            setSelection({ text: value, start: caret.current, end: caret.current });
        }
        setText(value);
        const el = area.current;
        if (el) el.focus();
    };

    const sendCommand = async () => {
        if (!cmd.ready || sending) return;
        setSending(true);
        const result = await run("session.command", name, { command: cmd.command, arg: cmd.arg });
        setSending(false);
        if (result.ok) setText("");
    };

    const sendBang = async (body) => {
        setText("");
        setSending(true);
        await sendShell(run, name, { command: bang.command, sent: body, messageId: messageID(ids, pack), onLocal, onLocalDone });
        setSending(false);
    };

    const paste = async (event) => {
        const data = event.clipboardData;
        if (!data) return;
        const picked = Array.from(data.files || []);
        if (!picked.length || data.getData("text/plain")) return;
        event.preventDefault();
        if (!canFile) {
            toast("The file cannot be attached", fileWhy, true);
            return;
        }
        const got = await intake(picked, pack, toast, clipName);
        if (got && onFiles) onFiles(got);
    };

    const send = async () => {
        const body = hasPlaces ? placesText(places, text.trim()) : text.trim();
        if (!body && !pack.length) return;
        if (sending || taken.current) return;
        if (lists) {
            setText("");
            onPicker(lists);
            return;
        }
        if (opens) {
            setText("");
            onScreen(opens);
            return;
        }
        if (side) {
            setText("");
            onSide(side.question);
            return;
        }
        taken.current = true;
        if (beforeSend) {
            setSending(true);
            const allowed = await beforeSend();
            setSending(false);
            if (!allowed) { taken.current = false; return; }
        }
        if (cmd) return sendCommand();
        if (bang) return sendBang(body);
        const key = `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
        const named = pack.map((f) => f.name).join(", ");
        const messageId = messageID(ids, pack);
        // A row that did not go out is drawn among the rows of the feed, and
        // those are written from the transcript — nothing is handed to them.
        // So the row carries what a second attempt takes: where the message
        // goes, what it says, whether it had files, and where to report how the
        // attempt went. Without that report a message that did arrive the
        // second time would stand in the feed twice — once as the failed
        // bubble, once as its echo.
        const row = {
            role: "me", key, at: new Date().toISOString(),
            text: body,
            ...pickedAttachments(pack),
            sent: body,
            file: named || undefined,
            from: { name, text: body, files: pack.length },
            messageId,
            done: (patch) => { if (onLocalDone) onLocalDone(key, patch); },
        };
        setText("");
        setPlaces([]);
        if (pack.length && onDropFiles) onDropFiles();
        if (hold || busy || behind) {
            if (onLocal) onLocal({ ...row, state: hold ? "held" : "waiting", hold: { text: body, files: pack, messageId } });
            return;
        }
        setSending(true);
        if (onLocal) onLocal({ ...row, state: "sending" });
        const result = await deliver(run, name, { text: body, files: pack, messageId });
        setSending(false);
        if (onLocalDone) onLocalDone(key, outcome(result));
    };

    const keys = (e) => {
        // The list under the line is walked with the arrows and taken with Tab,
        // the way a terminal's is; Enter keeps sending what is typed.
        if (hints.length > 0 && (e.key === "ArrowDown" || e.key === "ArrowUp") && !e.shiftKey && !e.altKey) {
            e.preventDefault();
            const step = e.key === "ArrowDown" ? 1 : -1;
            setHot((at) => (at + step + hints.length) % hints.length);
            return;
        }
        if (hints.length > 0 && e.key === "Tab" && !e.shiftKey) {
            e.preventDefault();
            pick(hints[Math.min(hot, hints.length - 1)]);
            return;
        }
        // Up in an empty field brings back the last message still on its
        // way, to be edited; with words in the field it moves the caret.
        if (e.key === "ArrowUp" && !e.shiftKey && !e.altKey && !e.ctrlKey && !e.metaKey
            && text === "" && !hasPlaces && onRecall && onRecall()) {
            e.preventDefault();
            return;
        }
        if (!asksSend(e, window.matchMedia(WIDE).matches)) return;
        e.preventDefault();
        if (cantSend) return;
        send();
    };

    return html`
        <div class="composer">
            ${hints.length > 0 && html`<${SlashList} hints=${hints} hot=${Math.min(hot, hints.length - 1)}
                                                   theirs=${Boolean(!at && stream && theirs)} references=${Boolean(at)} wide=${wideNow}
                                                   onHot=${setHot} onPick=${pick} />`}
            ${hasPlaces && html`<div class="placedrafts" role="list" aria-label="Attached references">
                ${places.map((one, idx) => html`<div class="placedraft" key=${`${placeKey(one)}:${idx}`} role="listitem">
                    <${PlaceCard} place=${one} draft onRemove=${sending ? null : () => setPlaces((was) => was.filter((_, n) => n !== idx))} />
                </div>`)}
            </div>`}
            ${pack.length > 0 && html`
                <div class="clippack">
                    ${pack.map((one, i) => html`
                        <div class="clipped" key=${`${one.name}-${i}`}>
                            ${Icon.clip()}
                            <span class="clipname">${one.name}</span>
                            <span class="clipsize">${mb(one.size)}</span>
                            <button class="clipoff" type="button" aria-label=${`remove file ${one.name}`}
                                    disabled=${sending} onClick=${() => onDropFile && onDropFile(i)}>
                                ${Icon.close()}
                            </button>
                        </div>
                    `)}
                </div>
            `}
            ${strip && pack.length < FILES_MAX && html`<span class="composeclip"><${PickFile} exec=${exec} onAsk=${onAsk} /></span>`}
            <textarea
                rows="1"
                ref=${area}
                placeholder=${hint}
                disabled=${!ready || sending}
                value=${text}
                onInput=${(e) => { setText(e.currentTarget.value); select(e); }}
                onSelect=${select}
                onSelectionChange=${select}
                onClick=${select}
                onPaste=${paste}
                onKeyDown=${keys}
            ></textarea>
            ${!strip && pack.length < FILES_MAX && html`<${PickFile} exec=${exec} onAsk=${onAsk} />`}
            ${stopping
                ? html`
                    <button
                        class="iconbtn danger"
                        type="button"
                        aria-label=${`stop the work of session ${shown}`}
                        title=${canStop ? (agy ? AGY_STOP : "interrupt the answer and drop the queue") : stopWhy}
                        disabled=${!canStop || sending}
                        onClick=${stop}
                    >${Icon.stopsquare()}</button>
                `
                : html`
                    <button
                        class=${`iconbtn accent sendbtn${hear.live ? " hearing" : ""}`}
                        type="button"
                        aria-label=${micLabel(asMic, hear.live, cmd, shown, side, bang)}
                        title=${micTitle(hear, asMic, hold && !bang, ready, why, canFile, fileWhy, pack, cmd, bang, busy ? waits : "")}
                        disabled=${cantSend}
                        onClick=${() => { if (!hear.tap(asMic)) send(); }}
                        onPointerDown=${(e) => {
                            // The field keeps the focus: taking it would close the
                            // phone's keyboard, the composer would drop under the
                            // finger, and the tap would land beside the button.
                            e.preventDefault();
                            hear.down(e, asMic);
                        }}
                        onPointerUp=${hear.up}
                        onPointerCancel=${hear.up}
                        onContextMenu=${(e) => hear.on && e.preventDefault()}
                    >${asMic || hear.live ? Icon.mic() : Icon.arrowup()}</button>
                `}
            ${strip && html`<div class="cstrip">
                ${pack.length < FILES_MAX && html`<${PickFile} exec=${exec} onAsk=${onAsk} />`}
                ${strip}
            </div>`}
        </div>
    `;
}

// SlashList is the list of commands under the line being typed. The session's
// own list is long and its descriptions are long: on a phone each row carries
// its description on a second line, cut; on a wide screen the rows carry the
// names alone, and the description of the row under the pointer stands beside
// the list, whole, the way the native client shows it.
function SlashList({ hints, hot, theirs, references, wide, onHot, onPick }) {
    const box = useRef(null);
    const [tip, setTip] = useState(null);
    const item = hints[hot];
    const beside = theirs && wide;
    // place puts the description beside the row it belongs to, where the row
    // is now: the list scrolls under a pointer that stays where it is.
    const place = () => {
        const list = box.current;
        const row = list && list.children[hot];
        if (!beside || !row) {
            setTip(null);
            return;
        }
        setTip({ top: row.offsetTop - list.scrollTop, left: list.offsetWidth + 8 });
    };
    useEffect(() => {
        const list = box.current;
        const row = list && list.children[hot];
        if (row && (row.offsetTop < list.scrollTop
            || row.offsetTop + row.offsetHeight > list.scrollTop + list.clientHeight)) {
            list.scrollTop = row.offsetTop < list.scrollTop
                ? row.offsetTop
                : row.offsetTop + row.offsetHeight - list.clientHeight;
        }
        place();
    }, [hot, beside, hints.length]);
    return html`
        <div class=${`slashbox${theirs ? " theirs" : ""}${references ? " references" : ""}`}>
            <div class="slashlist" ref=${box} onScroll=${place}>
                ${hints.map((one, n) => html`
                    <button class=${`slashitem${n === hot ? " hot" : ""}${one.off ? " off" : ""}`} type="button"
                            key=${one.label + one.value + n}
                            aria-disabled=${one.off ? "true" : "false"}
                            title=${one.off ? one.hint : ""}
                            onPointerEnter=${() => onHot(n)}
                            onClick=${() => onPick(one)}>
                        <span class="slashname">${one.label}</span>
                        ${(one.screen || one.tag) && html`<span class="slashtag">${one.tag || "screen"}</span>`}
                        ${one.hint && !beside && html`<span class="slashhint">${one.hint}</span>`}
                    </button>
                `)}
            </div>
            ${beside && tip && item && item.hint && html`
                <div class=${`slashtip${item.off ? " off" : ""}`} role="tooltip"
                     style=${`top:${tip.top}px;left:${tip.left}px`}>${item.hint}</div>
            `}
        </div>
    `;
}

function grow(el) {
    if (!el) return;
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, MAX_COMPOSER) + "px";
}

// placeholder says what the field takes. While a busy session would only
// queue a message, the words of its agent for that stand in the field: what is
// written now does not reach the turn under way.
function placeholder(ready, why, name, pack, waits) {
    if (!ready) return why;
    if (!pack.length) return waits ? waits[0].toUpperCase() + waits.slice(1) : `Write to ${name}`;
    return pack.length > 1 ? "A caption for the files — optional" : "A caption for the file — optional";
}

function micLabel(asMic, live, cmd, name, side, bang) {
    if (live) return `listening to what goes to session ${name} — press again to stop`;
    if (asMic) return `talk to session ${name}`;
    if (side) return `ask session ${name} aside`;
    if (bang) return `run the command in session ${name}`;
    return cmd ? `send a command to session ${name}` : `send to session ${name}`;
}

function micTitle(hear, asMic, hold, ready, why, canFile, fileWhy, pack, cmd, bang, waits) {
    if (hear.live) return "listening — press again to stop, and the words stay in the field";
    if (asMic) return "press to talk";
    const plain = hold ? "will go out when the session is free"
        : waits && ready && !pack.length && !cmd && !bang ? waits
        : sendTitle(ready, why, canFile, fileWhy, pack, cmd, bang);
    return hear.on ? `${plain} · hold to talk` : plain;
}

function sendTitle(ready, why, canFile, fileWhy, pack, cmd, bang) {
    if (cmd) return cmd.ready ? "send the command" : "pick a command option";
    if (bang) {
        return bang.command
            ? "run it in the session's directory — the output goes into the conversation"
            : "type the command after the !";
    }
    if (pack.length) {
        if (!canFile) return fileWhy;
        return pack.length > 1 ? `send ${pack.length} files — as one message` : "send the file";
    }
    return ready ? "send" : why;
}
