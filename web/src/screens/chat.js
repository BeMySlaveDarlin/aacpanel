import { html } from "../html.js";
import { isAgy, isCodex } from "../agent.js";
import { execForSession, nodeAsOf, parseKey } from "../nodes.js";
import { AsOf, useAsOf } from "../ui/asof.js";
import { AgyChat } from "./chat/agy.js";
import { ClaudeChat } from "./chat/claude.js";
import { CodexChat } from "./chat/codex.js";

// Chat opens the conversation of a session with the screen of its agent: all
// are the one conversation of chat/conversation.js, each with the parts its
// agent brings. A conversation with no live session left is read the way
// claude's is: nothing is done to it but reading.
export function Chat(props) {
    const outerAsOf = useAsOf();
    const parsed = parseKey(props.name);
    const next = parsed
        ? { ...props, exec: execForSession(props.name, props.snapshot, props.exec), onTerm: null }
        : props;
    const view = isCodex(next.live)
        ? html`<${CodexChat} ...${next} />`
        : isAgy(next.live)
        ? html`<${AgyChat} ...${next} />`
        : html`<${ClaudeChat} ...${next} />`;
    if (!parsed) return view;
    const asOfValue = outerAsOf !== null ? outerAsOf : nodeAsOf(parsed.nodeId, props.snapshot);
    return html`<${AsOf.Provider} value=${asOfValue}>${view}<//>`;
}
