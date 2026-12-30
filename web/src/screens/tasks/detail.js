import { html } from "../../html.js";
import { PathRoot, render } from "../../md.js";
import { useEndpoint } from "../../history.js";
import { Sheet } from "../../ui/sheet.js";
import { Trouble } from "../../ui/trouble.js";
import { Heading, Issue, Person, Priority } from "./parts.js";
import { age, eventDate, eventWords } from "./state.js";
import { LinkContext, SessionRef } from "../../links.js";
import { useDocPaths } from "../repo/docfile.js";

function HandoffBody({ handoff, fallbackRoot }) {
    const root = handoff.cwd || fallbackRoot || "";
    const docs = useDocPaths(root);
    return html`<${PathRoot.Provider} value=${root}>
        <${LinkContext.Provider} value=${docs.links}>
            <div class="msg">${render(typeof handoff.body === "string" ? handoff.body : "", { links: docs.links })}</div>
        <//>
        ${docs.sheet}
    <//>`;
}

export function TaskSheet({ task, onClose }) {
    const state = useEndpoint(`/api/projects/${task.projectId}/tasks/${task.number}`, "the task");
    const detail = state.kind === "ready" ? state.data : null;
    const row = detail ? detail.task : task;
    const docs = useDocPaths(row.projectPath || "");
    return html`<${Sheet} open onClose=${onClose} label="Task" tall>
        <div class="shead"><span class="stitle"><span class="tqpageproj">${row.project}</span> #${row.number}</span></div>
        <div class="tqtask">
            <h2 class="tqtasktitle">${row.title}</h2>
            <div class="tqtaskmarks">
                <span class="tqstatus">${row.status}</span><${Priority} value=${row.priority} /><span class="hint">${row.priority}</span>
                ${(row.externalRefs || []).map((ref) => html`<${Issue} key=${ref} value=${ref} url=${row.externalUrl && (row.externalRefs.length === 1 || row.externalUrl.toUpperCase().includes(ref)) ? row.externalUrl : ""} />`)}
            </div>
            ${state.kind === "loading" && html`<p class="empty">Loading task…</p>`}
            ${state.error && html`<${Trouble} what="Task" error=${state.error} />`}
            ${detail && html`
                <div class="tqnow"><span class="tqnowlabel">Last activity</span>
                    <p>${age(row.lastEventAt)} · ${(row.lastActorName || row.lastActor)
                        ? html`<${SessionRef} name=${row.lastActorName || ""} id=${row.lastActor || ""} label=${row.lastActorName || String(row.lastActor || "").slice(0, 8)} onAfterOpen=${onClose} />`
                        : "session unknown"}</p>
                </div>
                <div class="tqpeople" aria-label="Who touched this task">
                    ${(row.people || []).map((person) => html`<${Person} key=${person.name} person=${person} count onAfterOpen=${onClose} />`)}
                </div>
                <${PathRoot.Provider} value=${row.projectPath || ""}>
                    <${LinkContext.Provider} value=${docs.links}>
                        <div class="msg tqbody">${render(row.markdown || "No description.", { links: docs.links })}</div>
                    <//>
                <//>
                ${docs.sheet}
                <${Heading} count=${detail.events.length}>Events<//>
                <ol class="tqevents">${detail.events.map((event) => html`
                    <li key=${event.id}>
                        <time datetime=${event.at}>${eventDate(event)}</time>
                        <span>${eventWords(event)}</span><span class="tqwho">${(event.actorName || event.actor)
                            ? html`<${SessionRef} name=${event.actorName || ""} id=${event.actor || ""} label=${event.actorName || String(event.actor || "").slice(0, 8)} onAfterOpen=${onClose} />`
                            : "session unknown"}</span>
                    </li>
                `)}</ol>
                ${detail.handoffs.length > 0 && html`
                    <${Heading} count=${detail.handoffs.length}>Handoffs<//>
                    ${detail.handoffs.map((handoff) => html`<details class="tqhandoff" key=${handoff.file}>
                        <summary>${handoff.title || handoff.key}</summary>
                        ${(handoff.sessionName || handoff.session) && html`<div class="tqmeta"><span class="tqwho"><${SessionRef} name=${handoff.sessionName || ""} id=${handoff.session || ""} label=${handoff.sessionName || String(handoff.session || "").slice(0, 8)} onAfterOpen=${onClose} /></span></div>`}
                        <${HandoffBody} handoff=${handoff} fallbackRoot=${row.projectPath || ""} />
                    </details>`)}
                `}
            `}
        </div>
    <//>`;
}
