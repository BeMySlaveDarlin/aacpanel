import { html } from "../html.js";
import { isAgy, isCodex } from "../agent.js";
import { AgyChat } from "./chat/agy.js";
import { ClaudeChat } from "./chat/claude.js";
import { CodexChat } from "./chat/codex.js";

// Chat opens the conversation of a session with the screen of its agent: all
// are the one conversation of chat/conversation.js, each with the parts its
// agent brings. A conversation with no live session left is read the way
// claude's is: nothing is done to it but reading.
export function Chat(props) {
    if (isCodex(props.live)) return html`<${CodexChat} ...${props} />`;
    if (isAgy(props.live)) return html`<${AgyChat} ...${props} />`;
    return html`<${ClaudeChat} ...${props} />`;
}
