// The head of a detail opened inside a plugin page. The detail is a step of
// the page, so its head goes back to the list it came from instead of closing
// the page; the page's own head keeps the close cross.
//
// The back gesture of the detail is claimed here, by the head that draws the
// crumb. A detail only opens over a page already on screen, so the page's own
// claim is always below this one and a swipe takes off the detail first.
import { html } from "../../html.js";
import { BackHead, useBackClose } from "../../ui/back.js";

export function PluginDetailHead({ title, sub, fromTitle, onBack, tools }) {
    useBackClose(true, onBack);
    return html`
        <${BackHead}
            back
            onBack=${onBack}
            label=${`back to ${fromTitle}`}
            backAttrs=${{ "data-plugin-back": "true" }}
            tools=${tools}
        >
            <h2 class="plg-head-title">
                <span>${title}</span>
            </h2>
            ${sub && html`<span class="where">${sub}</span>`}
        <//>
    `;
}
