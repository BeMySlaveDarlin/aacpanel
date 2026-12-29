// The conversation header on the wide screen: who the session is on the left,
// in two lines — the dot and the name, and under them who runs it on which
// model, how it stands, how full it is and where it works — and on the right, in one line, what it is looked
// at with and the one control for the session itself. The left gives way from
// its end of least use: the path loses its head first, the name its middle
// next; the tools never shrink.

import { html } from "../../html.js";
import { Icon } from "../../ui/icons.js";
import { ContextBar } from "../../ui/bar.js";
import { Popover } from "../../ui/popover.js";
import { fill, share } from "../../format.js";
import { useAsOf } from "../../ui/asof.js";
import { modelTitle, shortPath, stateOf, whereOf } from "./head.js";
import { HeadName } from "./headname.js";
import { SessionMark } from "./sessiondetails.js";
import { AGY_NOTE, CODEX_NOTE, agentKey, agentName, isAgy, isCodex } from "../../agent.js";
import { isRemote, nodeOf } from "../../nodes.js";
import { outsideNote } from "../sessions/kin.js";

// DeskHead renders the conversation header on the wide screen; the tools come
// ready from the conversation. A thread of codex in the archive says what it
// spent (spent) where a conversation says how full its context grew (pct).
export function DeskHead({
    name, live, archive, pct, spent, move, tools, exec, taken, limits, yours = false,
    cardOpen = false, onCard = null, onCardClose = null, cardBody = null, cardButtonRef = null,
}) {
    const state = stateOf(live, useAsOf(), move, limits);
    const cwd = ((live || archive || {}).cwd) || "";
    const where = whereOf(live, cwd);
    return html`
        <div class="dkhead">
            <div class="dkheadtop">
                <span class="sesmark-anchor">
                    <${SessionMark} tone=${state.tone} word=${state.word} say=${state.say}
                                    open=${cardOpen} onOpen=${onCard} buttonRef=${cardButtonRef} />
                    ${cardBody && html`
                        <${Popover} open=${cardOpen} onClose=${onCardClose} label="session details" className="dkpop sespop">
                            ${cardBody}
                        <//>`}
                </span>
                <div class="dkwho">
                    <div class="dkwhoname">
                        <span class="dkheadname dkchatname"><${HeadName} key=${name} name=${name} live=${live} exec=${exec} taken=${taken} /></span>
                    </div>
                    <div class="dkwhosub">
                        ${live && html`
                            <span class="agentword" data-agent=${agentKey(live)}
                                  data-tip=${isCodex(live) ? (live.outside ? outsideNote(live) : CODEX_NOTE) : isAgy(live) ? (live.outside ? outsideNote(live) : AGY_NOTE) : undefined}>${agentName(live)}</span>
                            ${live.model && html`<span class="dkheadsep">·</span><span class="dkword">${modelTitle(live.model, { withWindow: false })}</span>`}
                            <span class="dkheadsep">·</span>
                        `}
                        ${(state.word || yours) && html`
                            <span class="dkword" data-tone=${yours ? "waiting" : state.tone}>${yours ? "your move" : state.word}</span>
                            <span class="dkheadsep">·</span>
                        `}
                        ${pct != null && html`
                            <span class="dkpct" data-fill=${live ? fill(pct) : "peak"}>${share(pct)}${live ? "" : " peak"}</span>
                            <span class="dkheadsep">·</span>
                        `}
                        ${spent && html`
                            <span class="dkword dkspent">${spent}</span>
                            <span class="dkheadsep">·</span>
                        `}
                        ${where.worktree && html`
                            <span class="wtchip">
                                <span class="wtmark" title=${`Worktree of ${shortPath(where.checkout)}`}>worktree</span>
                                <span class="wtname" title=${where.cwd}>${where.worktreeName}</span>
                            </span>
                            <span class="dkheadsep">·</span>
                        `}
                        ${where.branch && html`
                            <span class="gitbranch" title=${where.branch}>
                                <span class="gitbranchico" aria-hidden="true">${Icon.branch()}</span>
                                <span class="gitbranchname">${where.branch}</span>
                            </span>
                            <span class="dkheadsep">·</span>
                        `}
                        <span class="dkheadpath" title=${cwd || undefined}>
                            <bdi>${cwd ? shortPath(cwd) : (live && isRemote(live.session) ? (nodeOf(live.session) && nodeOf(live.session).name) || "remote machine" : "the conversation directory is unknown")}</bdi>
                        </span>
                    </div>
                </div>
                ${tools}
            </div>
            <${ContextBar} pct=${pct} peak=${!live} cap=${live && live.cap} autoRestart=${live && live.autoRestart} />
        </div>
    `;
}
