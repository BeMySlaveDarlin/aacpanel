// A brief: the task and decisions published by a session.
import { useEffect, useState } from "preact/hooks";

import { html } from "../html.js";
import { BackHead, useBackClose } from "../ui/back.js";
import { drop, one } from "../data/briefs.js";
import { useToast } from "../ui/toasts.js";
import { BriefDecisions } from "./briefdecisions.js";

export function Brief({ id, snapshot, onBack, onSession, embedded }) {
    useBackClose(Boolean(onBack), onBack);
    const [doc, setDoc] = useState(null);
    const [draft, setDraft] = useState(null);
    const [error, setError] = useState("");
    const [dropping, setDropping] = useState("");
    const toast = useToast();

    useEffect(() => {
        let gone = false;
        setDoc(null);
        setError("");
        setDropping("");
        one(id)
            .then((body) => {
                if (gone) return;
                if (!Array.isArray(body.brief?.decisions)) {
                    setError("This brief's format is not supported. Ask the session to publish a task with decisions.");
                    return;
                }
                setDoc(body.brief);
                setDraft(body.draft);
            })
            .catch((e) => { if (!gone) setError(String(e.message || e)); });
        return () => { gone = true; };
    }, [id]);

    // The document goes off the shelf of the host, and the answers to it with
    // it: what is left otherwise is a record with nothing to open behind it.
    const remove = async () => {
        if (dropping === "going") return;
        if (dropping !== "asking") {
            setDropping("asking");
            return;
        }
        setDropping("going");
        try {
            await drop(id);
        } catch (e) {
            setDropping("");
            toast(String((e && e.message) || e));
            return;
        }
        onBack();
    };

    // The screen is one layer in every state it has, so its way out is drawn
    // once and put at the top of whichever of them is showing.
    const head = (title) => html`
        <${BackHead} onBack=${onBack} label="back to the briefs">
            ${title ? html`<div class="bway">${title}</div>` : null}
        <//>
    `;

    if (error || !doc) {
        const message = error || "Opening brief…";
        if (embedded) return html`<p class=${error ? "bdecision-error" : "hint"} role=${error ? "alert" : null}>${message}</p>`;
        return html`<div class="brief-decisions">${head("")}
            <div class="bdecision-body"><p class=${error ? "bdecision-error" : "hint"} role=${error ? "alert" : null}>${message}</p></div>
        </div>`;
    }

    const sessions = snapshot?.sessions || [];
    const target = sessions.find((s) => s.sessionId === doc.sessionId)
        || sessions.find((s) => doc.cwd && s.cwd === doc.cwd);
    return html`<${BriefDecisions} key=${id} doc=${doc} draft=${draft}
        embedded=${embedded} header=${!embedded ? head(doc.title) : null}
        onSent=${() => onSession && onSession(target?.session || "")}
        onRemove=${!embedded && onBack ? remove : null} dropping=${dropping} />`;
}
