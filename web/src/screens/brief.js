// A brief: the task and decisions published by a session.
import { useContext, useEffect, useState } from "preact/hooks";

import { html } from "../html.js";
import { PathRoot } from "../md.js";
import { BackHead, useBackClose } from "../ui/back.js";
import { UNTOLD, one } from "../data/briefs.js";
import { useToast } from "../ui/toasts.js";
import { BriefDecisions } from "./briefdecisions.js";
import { LinkContext, SessionRef } from "../links.js";
import { useDocPaths } from "./repo/docfile.js";

// onGone hears that the brief is off the shelf; the way back stands in for it.
export function Brief({ id, snapshot, onBack, onSession, onGone = onBack, embedded }) {
    useBackClose(Boolean(onBack), onBack);
    const links = useContext(LinkContext);
    const [doc, setDoc] = useState(null);
    const [draft, setDraft] = useState(null);
    const [error, setError] = useState("");
    const toast = useToast();
    const docPaths = useDocPaths((doc && doc.cwd) || "");

    useEffect(() => {
        let gone = false;
        setDoc(null);
        setError("");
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

    const gone = (reply) => {
        if (reply.told === false) toast(UNTOLD);
        onGone();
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
    const liveAuthor = doc.sessionId ? sessions.find((s) => s.sessionId === doc.sessionId) : null;
    const knownAuthor = !liveAuthor && doc.sessionId && links ? links.byId(doc.sessionId) : null;
    const authorName = (liveAuthor && liveAuthor.session) || (knownAuthor && knownAuthor.name) || "";
    const tail = (doc.cwd || "").split("/").filter(Boolean).pop() || "";
    const author = !embedded && doc.sessionId
        ? html`<${SessionRef} name=${authorName} id=${doc.sessionId} live=${Boolean(liveAuthor)} label=${authorName || tail || String(doc.sessionId).slice(0, 8)} onAfterOpen=${onBack} />`
        : null;
    return html`<${PathRoot.Provider} value=${(doc && doc.cwd) || ""}>
        <${LinkContext.Provider} value=${docPaths.links}>
            <${BriefDecisions} key=${id} doc=${doc} draft=${draft} author=${author}
                embedded=${embedded} header=${!embedded ? head(doc.title) : null}
                onSent=${() => onSession && onSession(target?.session || "")}
                onGone=${onGone ? gone : null} />
        <//>
        ${docPaths.sheet}
    <//>`;
}
