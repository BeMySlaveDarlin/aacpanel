// Panel-wide preferences for closed conversations in session lists:
// Show closed sessions (switch) and Cards in the list (integer 1..100).

import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { LIST_CARDS_MAX, LIST_CARDS_MIN, saveSessionPrefs, useSessionPrefs } from "../../data/sessionprefs.js";

export function SessionListPrefs() {
    const { prefs, kind, error: loadError, reload } = useSessionPrefs({ fresh: true });
    const [draftCount, setDraftCount] = useState(() => String(prefs.listCards));
    const [dirtyCount, setDirtyCount] = useState(false);
    const [busy, setBusy] = useState(false);
    const [done, setDone] = useState(false);
    const [saveError, setSaveError] = useState("");

    useEffect(() => {
        if (!dirtyCount) setDraftCount(String(prefs.listCards));
    }, [prefs.listCards, dirtyCount]);

    const parsedCount = Number(draftCount.trim());
    const validCount = draftCount.trim() !== "" &&
        Number.isInteger(parsedCount) &&
        parsedCount >= LIST_CARDS_MIN &&
        parsedCount <= LIST_CARDS_MAX;
    const error = saveError || (kind === "error" ? loadError : "");

    const flipShowClosed = async () => {
        if (busy) return;
        setBusy(true);
        setSaveError("");
        setDone(false);
        try {
            await saveSessionPrefs({
                showClosed: !prefs.showClosed,
                listCards: prefs.listCards,
            });
            setDone(true);
        } catch (err) {
            setSaveError(err.message || "could not save session settings");
        } finally {
            setBusy(false);
        }
    };

    const saveCount = async (e) => {
        e.preventDefault();
        if (busy || !validCount || parsedCount === prefs.listCards) return;
        setBusy(true);
        setSaveError("");
        setDone(false);
        try {
            const saved = await saveSessionPrefs({
                showClosed: prefs.showClosed,
                listCards: parsedCount,
            });
            setDraftCount(String(saved.listCards));
            setDirtyCount(false);
            setDone(true);
        } catch (err) {
            setSaveError(err.message || "could not save session settings");
        } finally {
            setBusy(false);
        }
    };

    const onCountInput = (e) => {
        setDraftCount(e.target.value);
        setDirtyCount(e.target.value.trim() !== String(prefs.listCards));
        setDone(false);
        setSaveError("");
    };

    return html`
        <div class="grouphead">Sessions list</div>
        <section class="card nfcard setsesscard">
            <button
                class="nfrow"
                type="button"
                role="switch"
                aria-checked=${prefs.showClosed ? "true" : "false"}
                disabled=${busy}
                onClick=${flipShowClosed}>
                <span class="nfbody">
                    <span class="nftitle">Show closed sessions</span>
                    <span class="nfsub">keeps closed conversations visible under their project and parent</span>
                </span>
                <span class="nfsw" aria-hidden="true"></span>
            </button>
            <form class="setsessnum" onSubmit=${saveCount}>
                <div class="setline">
                    <label class="setkey" for="sessions-list-cards">Cards in the list</label>
                    <span class="setcost now">up to N + 5m</span>
                </div>
                <p class="hint" id="sessions-list-cards-help">
                    Live sessions never hide. Closed conversations fill the list up to this count, newest first; conversations closed within 5 minutes stay visible either way.
                </p>
                <div class="setsessctl">
                    <input
                        id="sessions-list-cards"
                        class="setsessinput"
                        type="number"
                        min=${String(LIST_CARDS_MIN)}
                        max=${String(LIST_CARDS_MAX)}
                        step="1"
                        aria-describedby="sessions-list-cards-help"
                        value=${draftCount}
                        disabled=${busy}
                        onInput=${onCountInput} />
                    <button
                        class="btn primary"
                        type="submit"
                        disabled=${busy || !validCount || parsedCount === prefs.listCards}>
                        ${busy ? "Saving…" : "Save"}
                    </button>
                    <span class="hint" role="status">
                        ${!validCount
                            ? `Enter a whole number between ${LIST_CARDS_MIN} and ${LIST_CARDS_MAX}`
                            : done ? "Saved" : parsedCount !== prefs.listCards ? "Not saved" : ""}
                    </span>
                </div>
            </form>
            ${error && html`<p class="hint warn setsesserr" role="alert">${error}</p>`}
            ${kind === "error" && html`
                <div class="setsesserr">
                    <button class="btn" type="button" onClick=${reload}>Try again</button>
                </div>
            `}
        </section>
    `;
}
