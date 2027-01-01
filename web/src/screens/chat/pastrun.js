// A conversation the session ran before this one, above the start of this one:
// its own feed, and the line under it that says what ended it and when.
//
// It is only read. Nothing in it is answered, edited, taken back or run, and
// everything opened from it — a file, a call, a picture, an agent — is asked of
// its own conversation, whose id every sheet is handed as of.

import { useContext, useEffect, useMemo, useState } from "preact/hooks";

import { list as actList } from "../../data/acts.js";
import { html } from "../../html.js";
import { LinkContext } from "../../links.js";
import { parsePathRef } from "../../md.js";
import { isRemote } from "../../nodes.js";
import { pure, useSteady } from "../../ui/pure.js";
import { withActReplies } from "./actform.js";
import { actOpen } from "./chain.js";
import { callAt, rows, runCalls, turnCalls, weld } from "./feed.js";
import { stampText } from "./labels.js";
import { PlaceContext } from "./place.js";
import { FeedRow, FeedWrites } from "./rows.js";
import { callsOf, FeedGrid } from "./timeline.js";

// What the session did when it went on in another conversation.
const ENDED = {
    restart: "session restarted",
    reset: "context cleared",
    clear: "context cleared",
    convert: "agent switched",
    move: "moved to another directory",
};

// PastRun draws one run of the past of a feed (see useFeedWindow). It is drawn
// again only when its own rows or what they are marked with change: a line that
// arrives in the conversation under it passes every run by, so what it is handed
// to call keeps one identity across the renders of the screen.
export const PastRun = pure(({ run, session, wide, acts, copies, briefs, shelved, secrets, onLook, onCalls, onAgent, onBrief, onStay }) => {
    const of = run.id;
    const remote = isRemote(session);
    // The acts answered before the switch stayed with this conversation, the
    // ones still open went on with the session.
    const [own, setOwn] = useState({});
    useEffect(() => {
        if (remote) return undefined;
        let alive = true;
        actList(of)
            .then((list) => alive && setOwn(Object.fromEntries(list.map((row) => [row.id, row]))))
            .catch(() => {});
        return () => { alive = false; };
    }, [of, remote]);
    const feed = useMemo(() => withActReplies(weld(run.items), own), [run.items, own]);
    const folded = useMemo(() => rows(feed), [feed]);

    const hands = useMemo(() => {
        const openPath = (raw) => onLook({ kind: "file", path: parsePathRef(raw).path, of });
        const openCall = (call) => onCalls({ list: [call], first: call, of });
        return {
            openPath, openCall,
            places: { ask: null, open: (place) => (place.kind === "file" ? openPath(place.path) : openCall({ ...place, name: place.tool })) },
            row: {
                onPage: remote ? null : (card) => onLook({ kind: "artifact", card }),
                onFile: (file, files) => onLook({ kind: "file", ...file, files, of }),
                onCommand: (item) => onLook({ kind: "command", item }),
                onShell: (item) => onLook({ kind: "shell", item }),
                onTask: (task) => (task.agent
                    ? onAgent({ id: task.id, name: task.name, kind: "background" }, of)
                    : onLook({ kind: "task", id: task.id, text: task.name, of })),
                onAgent: (agent) => onAgent(agent, of),
                onAct: remote ? null : (item) => onLook({ kind: "request", id: item.id }),
            },
        };
    }, [of, remote, onLook, onCalls, onAgent]);
    const onCall = useSteady((row) => hands.openCall(callAt(feed, row)));
    const parentLinks = useContext(LinkContext);
    const links = useMemo(() => ({ ...parentLinks, openPath: hands.openPath }), [parentLinks, hands]);
    const lent = useMemo(() => ({ stay: onStay }), [onStay]);

    // A request still open is answered where the session is now: here it is the
    // marker that leads to its sheet, not a card with its steps to press.
    const actOf = (item) => {
        const key = item.claim || item.re || item.actReplyID || item.id;
        const act = own[key] || acts[key];
        return item.role === "request" && act && actOpen(act) ? undefined : act;
    };

    return html`
        <${LinkContext.Provider} value=${links}>
        <${PlaceContext.Provider} value=${hands.places}>
        <${FeedWrites.Provider} value=${lent}>
            <${FeedGrid}
                rows=${folded}
                wide=${wide}
                of=${of}
                scope=${`${session}\0${of}`}
                onOpen=${(g, badge) => onCalls({ ...callsOf(g, feed, runCalls, turnCalls, badge), of })}
                row=${(item, n) => html`<${FeedRow}
                    key=${`${item.pos}-${n}`}
                    item=${item}
                    session=${session}
                    id=${of}
                    act=${actOf(item)}
                    copies=${copies}
                    briefs=${briefs}
                    shelved=${shelved}
                    secrets=${secrets}
                    onBrief=${onBrief}
                    onCall=${onCall}
                    ...${hands.row}
                />`}
                tail=${[{ key: "ended", role: "note", node: html`
                    <div class="mnote">${[ENDED[run.reason] || "earlier conversation", stampText(run.at)].filter(Boolean).join(" · ")}</div>
                ` }]}
            />
        <//>
        <//>
        <//>
    `;
});
