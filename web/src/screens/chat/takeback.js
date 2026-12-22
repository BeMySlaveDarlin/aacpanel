// Taking back a message that waits in the queue of a session on the stream,
// or on the page before it leaves for the queue.

import { useEffect, useState } from "preact/hooks";

import { html } from "../../html.js";
import { useAction } from "../../actions/gate.js";
import { knows } from "../../exec.js";

// takesBack says whether a message on its way can be taken back: one the
// page still holds always can, one in the queue when the queue knows it by
// its id and the host knows the action.
export function takesBack(row, exec) {
    return row.state === "waiting" || (Boolean(row.messageId) && knows(exec, "session.unqueue"));
}

// useTakeBack takes a message out of the queue: take(true) puts its words
// back into the composer as well, take(false) only withdraws it. A message
// the session read before the press cannot be taken back, and fail says so.
// A message the page still holds has not left it: drop(edit) takes it off the
// page, and nothing is asked of the host.
export function useTakeBack({ row, name, onGone, onEdit, drop }) {
    const run = useAction();
    const [busy, setBusy] = useState(false);
    const [fail, setFail] = useState("");

    const take = async (edit) => {
        if (drop) {
            drop(edit);
            return;
        }
        setBusy(true);
        setFail("");
        const result = await run("session.unqueue", name, { messageId: row.messageId });
        setBusy(false);
        if (!result.ok) {
            if (!result.cancelled) setFail(result.error || "the message was not taken back");
            return;
        }
        onGone(row.key);
        if (edit) onEdit(row.sent || row.text || "");
    };

    return { busy, fail, take };
}

// The words of an edit that cannot be made: the queue holds the whole
// message, the screen only its head.
export const CUT_EDIT = "The full message is not loaded; take it back to withdraw it.";

// TakeBack stands under a message the session has not read yet. Editing is
// taking it back and putting its words into the composer: the queue has no
// editing of its own. Its Edit is what ArrowUp in an empty composer presses
// for the newest message in the queue, kept in edits by the message's id, so
// the wait and a refusal show here, under the message, either way.
export function TakeBack({ row, name, exec, onGone, onEdit, drop, edits }) {
    const { busy, fail, take } = useTakeBack({ row, name, onGone, onEdit, drop });
    const can = takesBack(row, exec);
    useEffect(() => {
        if (!edits || !can || row.cut || !row.messageId) return undefined;
        const edit = () => { if (!busy) take(true); };
        edits.set(row.messageId, edit);
        return () => { if (edits.get(row.messageId) === edit) edits.delete(row.messageId); };
    });
    if (!can) return null;

    return html`
        <div class="mqueue">
            <button class="btn" type="button" disabled=${busy || row.cut}
                    title=${row.cut ? CUT_EDIT : undefined}
                    onClick=${() => take(true)}>edit</button>
            <button class="btn" type="button" disabled=${busy} onClick=${() => take(false)}>take back</button>
        </div>
        ${fail && html`<p class="mwait crit mqueuefail">${fail}</p>`}
    `;
}
