// Generic renderer for plugin "card" views including PR detail Variant B
// (Overview | Threads | read-only Diff, sticky inline verdict, desktop split).
import { useMemo, useState } from "preact/hooks";

import { html } from "../../html.js";
import { render as renderMarkdown } from "../../md.js";
import { Icon } from "../../ui/icons.js";
import { useWide } from "../../ui/wide.js";
import { ActionConfirmBox, findActionSpec, matchSessionByBranch } from "./actionform.js";
import { PluginTime } from "./time.js";

function parseDiffBlock(blockText, fallbackIndex) {
    const rawLines = String(blockText || "").split("\n");
    let path = `patch-${fallbackIndex + 1}`;
    let hunk = "";
    let add = 0;
    let del = 0;
    let oldLine = 0;
    let newLine = 0;
    const lines = [];

    for (const line of rawLines) {
        if (line.startsWith("--- ")) continue;
        if (line.startsWith("+++ ")) {
            const p = line.slice(4).trim().replace(/^b\//, "");
            if (p && p !== "/dev/null") path = p;
            continue;
        }
        const h = /^@@\s+-(\d+)(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s+@@/.exec(line);
        if (h) {
            hunk = line;
            oldLine = Number(h[1]);
            newLine = Number(h[2]);
            continue;
        }
        if (line.startsWith("+")) {
            add += 1;
            lines.push({ kind: "add", num: newLine, text: line.slice(1) });
            newLine += 1;
        } else if (line.startsWith("-")) {
            del += 1;
            lines.push({ kind: "del", num: oldLine, text: line.slice(1) });
            oldLine += 1;
        } else if (line.startsWith(" ")) {
            lines.push({ kind: "ctx", num: newLine, text: line.slice(1) });
            oldLine += 1;
            newLine += 1;
        } else if (line.trim() !== "") {
            lines.push({ kind: "ctx", num: newLine || "", text: line });
            if (newLine) newLine += 1;
        }
    }

    return { path, stat: `+${add} −${del}`, hunk, lines };
}

export function parseCardDiffs(markdown, threads) {
    const src = String(markdown || "");
    const fence = /```diff[ \t]*\n([\s\S]*?)```/g;
    const diffFiles = [];
    const proseParts = [];
    let last = 0;

    for (const m of src.matchAll(fence)) {
        proseParts.push(src.slice(last, m.index));
        diffFiles.push(parseDiffBlock(m[1], diffFiles.length));
        last = m.index + m[0].length;
    }
    proseParts.push(src.slice(last));
    const prose = proseParts.join("\n").replace(/\n{3,}/g, "\n\n").trim();

    if (diffFiles.length === 0 && Array.isArray(threads)) {
        for (const t of threads) {
            if (!t || !t.file || !t.snippet) continue;
            const snippetLines = Array.isArray(t.snippet)
                ? t.snippet.map((s) => ({
                    kind: s.kind || "ctx",
                    num: s.line || t.line || "",
                    text: s.text || "",
                }))
                : String(t.snippet).split("\n").map((text, idx) => ({
                    kind: "ctx",
                    num: t.line ? t.line + idx : "",
                    text,
                }));
            const add = snippetLines.filter((l) => l.kind === "add").length;
            const del = snippetLines.filter((l) => l.kind === "del").length;
            diffFiles.push({
                path: t.file,
                stat: add || del ? `+${add} −${del}` : `${snippetLines.length} lines`,
                hunk: t.line ? `@@ line ${t.line} @@` : "",
                lines: snippetLines,
            });
        }
    }

    return { prose, diffFiles };
}

function CodeSnippet({ snippet, line }) {
    if (!snippet) return null;
    const rows = Array.isArray(snippet)
        ? snippet.map((s, idx) => ({
            num: s.line || (line ? line + idx : ""),
            kind: s.kind || "ctx",
            text: s.text || "",
        }))
        : String(snippet).split("\n").map((text, idx) => ({
            num: line ? line + idx : "",
            kind: "ctx",
            text,
        }));
    return html`
        <div class="plg2-snippet">
            ${rows.map((l, idx) => html`
                <div key=${`${l.num}:${idx}`} class=${`plg2-sline${l.kind !== "ctx" ? ` ${l.kind}` : ""}`}>
                    <span class="plg2-snum">${l.num}</span>
                    <span>${l.kind === "add" ? "+" : l.kind === "del" ? "−" : " "} ${l.text}</span>
                </div>
            `)}
        </div>
    `;
}

function ThreadCard({ thread, instance, manifestActions, actionSchemas, runAction, onRefresh }) {
    const [expanded, setExpanded] = useState(!thread.resolved);
    const [activeAction, setActiveAction] = useState(null);
    const replies = Array.isArray(thread.replies) ? thread.replies : [];
    const where = thread.file ? `${thread.file}${thread.line ? `:${thread.line}` : ""}` : "General thread";

    if (thread.resolved && !expanded) {
        return html`
            <div class="plg2-thread-resolved" data-thread-id=${thread.id} data-resolved="true">
                <span class="plg-ok">
                    ✓ Resolved · @${thread.author} · ${where}${replies.length > 0 ? ` · ${replies.length} ${replies.length === 1 ? "reply" : "replies"}` : ""}
                </span>
                <button
                    class="plg-btn-sm ghost"
                    type="button"
                    data-thread-toggle=${thread.id}
                    onClick=${() => setExpanded(true)}
                >Show</button>
            </div>
        `;
    }

    return html`
        <div class="plg2-thread" data-thread-id=${thread.id} data-resolved=${thread.resolved ? "true" : "false"}>
            <div class="plg2-thread-head">
                <span class=${thread.file ? "plg2-thread-file" : ""}>${where}</span>
                <div class="plg2-btnrow">
                    ${thread.resolved && html`
                        <button
                            class="plg-btn-sm ghost"
                            type="button"
                            data-thread-toggle=${thread.id}
                            onClick=${() => setExpanded(false)}
                        >Hide</button>
                    `}
                    ${!thread.resolved && thread.resolveAction && html`
                        <button
                            class="plg-btn-sm ghost"
                            type="button"
                            data-thread-action="resolve"
                            onClick=${() => setActiveAction(
                                activeAction && activeAction.tool === thread.resolveAction.tool
                                    ? null
                                    : thread.resolveAction,
                            )}
                        >${thread.resolveAction.title || "Resolve"}</button>
                    `}
                </div>
            </div>
            ${thread.snippet && html`<${CodeSnippet} snippet=${thread.snippet} line=${thread.line} />`}
            <div class="plg2-msg" data-comment-kind="root">
                <div class="plg2-msg-meta">
                    <b>@${thread.author}</b>
                    <${PluginTime} value=${thread.at} />
                </div>
                <div class="plg2-msg-body">${thread.body}</div>
            </div>
            ${replies.map((r, idx) => html`
                <div key=${r.id || idx} class="plg2-msg plg2-reply" data-comment-kind="reply">
                    <div class="plg2-msg-meta">
                        <b>@${r.author}</b>
                        <${PluginTime} value=${r.at} />
                    </div>
                    <div class="plg2-msg-body">${r.body}</div>
                </div>
            `)}
            ${!thread.resolved && thread.replyAction && html`
                <div class="plg2-btnrow">
                    <button
                        class="plg-btn-sm ghost"
                        type="button"
                        data-thread-action="reply"
                        onClick=${() => setActiveAction(
                            activeAction && activeAction.tool === thread.replyAction.tool
                                ? null
                                : thread.replyAction,
                        )}
                    >Reply in thread</button>
                </div>
            `}
            ${activeAction && html`
                <${ActionConfirmBox}
                    key=${`${thread.id}:${activeAction.tool}`}
                    instance=${instance}
                    actionRef=${activeAction}
                    actionSpec=${findActionSpec(manifestActions, activeAction.tool)}
                    toolSchema=${actionSchemas && actionSchemas[activeAction.tool]}
                    runAction=${runAction}
                    onClose=${() => setActiveAction(null)}
                    onDone=${() => { if (onRefresh) onRefresh(); }}
                />
            `}
        </div>
    `;
}

function ThreadSection({
    threads,
    commentAction,
    instance,
    manifestActions,
    actionSchemas,
    runAction,
    onRefresh,
}) {
    const [filter, setFilter] = useState("all");
    const openCount = threads.filter((t) => !t.resolved).length;
    const resolvedCount = threads.filter((t) => t.resolved).length;
    const visible = threads.filter((t) => {
        if (filter === "open") return !t.resolved;
        if (filter === "resolved") return Boolean(t.resolved);
        return true;
    });
    const [commentText, setCommentText] = useState("");
    const [commentState, setCommentState] = useState({ busy: false, error: "", done: "" });

    const submitComment = async (e) => {
        e.preventDefault();
        if (!commentAction || commentState.busy) return;
        const body = commentText.trim();
        if (!body) {
            setCommentState({ busy: false, error: "Enter a comment before posting.", done: "" });
            return;
        }
        setCommentState({ busy: true, error: "", done: "" });
        const res = await runAction(instance, commentAction.tool, {
            ...(commentAction.args || {}),
            body,
        });
        if (!res || !res.ok) {
            setCommentState({ busy: false, error: (res && res.error) || "Comment failed.", done: "" });
            return;
        }
        setCommentText("");
        setCommentState({ busy: false, error: "", done: res.message || "Comment posted." });
        if (onRefresh) onRefresh();
    };

    return html`
        <div class="plg2-threads" data-section="threads">
            ${threads.length > 0 && html`
                <div class="plg2-pill-row">
                    <button
                        type="button"
                        class=${`plg-btn-sm${filter === "all" ? " primary" : " ghost"}`}
                        onClick=${() => setFilter("all")}
                    >All ${threads.length}</button>
                    <button
                        type="button"
                        class=${`plg-btn-sm${filter === "open" ? " primary" : " ghost"}`}
                        onClick=${() => setFilter("open")}
                    >Open ${openCount}</button>
                    <button
                        type="button"
                        class=${`plg-btn-sm${filter === "resolved" ? " primary" : " ghost"}`}
                        onClick=${() => setFilter("resolved")}
                    >Resolved ${resolvedCount}</button>
                </div>
            `}
            ${visible.length === 0
                ? html`<p class="empty">No threads in this filter.</p>`
                : visible.map((t) => html`
                    <${ThreadCard}
                        key=${t.id}
                        thread=${t}
                        instance=${instance}
                        manifestActions=${manifestActions}
                        actionSchemas=${actionSchemas}
                        runAction=${runAction}
                        onRefresh=${onRefresh}
                    />
                `)}
            ${commentAction && html`
                <form class="plg2-thread" data-comment-form="true" onSubmit=${submitComment}>
                    <div class="plg2-thread-head">
                        <span>New comment (${commentAction.tool})</span>
                    </div>
                    <textarea
                        class="plg2-input"
                        rows="2"
                        aria-label="New comment"
                        placeholder="Leave a general comment…"
                        value=${commentText}
                        onInput=${(e) => {
                            setCommentText(e.currentTarget.value);
                            if (commentState.error || commentState.done) setCommentState({ busy: false, error: "", done: "" });
                        }}
                    ></textarea>
                    ${commentState.error && html`<div class="plg2-err-line" role="alert">${commentState.error}</div>`}
                    ${commentState.done && html`<div class="plg-ok plg2-done-line" role="status">${commentState.done}</div>`}
                    <div class="plg2-btnrow end">
                        <button class="plg-btn-sm primary" type="submit" disabled=${commentState.busy}>
                            ${commentState.busy ? "Posting…" : (commentAction.title || "Comment")}
                        </button>
                    </div>
                </form>
            `}
        </div>
    `;
}

function DiffSection({ diffFiles }) {
    const [openMap, setOpenMap] = useState(() => ({ 0: true }));
    if (diffFiles.length === 0) {
        return html`<p class="empty">No diff snippets available.</p>`;
    }
    return html`
        <div class="plg2-diff-list" data-section="diff">
            ${diffFiles.map((f, idx) => {
                const isOpen = Boolean(openMap[idx]);
                return html`
                    <div key=${`${f.path}:${idx}`} class="plg2-diff-file">
                        <button
                            type="button"
                            class=${`plg2-diff-head${isOpen ? "" : " closed"}`}
                            aria-expanded=${isOpen ? "true" : "false"}
                            onClick=${() => setOpenMap((prev) => ({ ...prev, [idx]: !prev[idx] }))}
                        >
                            <span>${isOpen ? "▾" : "▸"} ${f.path}</span>
                            <span class="plg-dim">${f.stat}</span>
                        </button>
                        ${isOpen && html`
                            ${f.hunk && html`<div class="plg2-diff-hunk">${f.hunk}</div>`}
                            <div>
                                ${f.lines.map((ln, li) => html`
                                    <div key=${li} class=${`plg2-dline${ln.kind !== "ctx" ? ` ${ln.kind}` : ""}`}>
                                        <span class="plg2-dnum">${ln.num}</span>
                                        <span class="plg2-dcode">${ln.kind === "add" ? "+" : ln.kind === "del" ? "−" : " "} ${ln.text}</span>
                                    </div>
                                `)}
                            </div>
                        `}
                    </div>
                `;
            })}
        </div>
    `;
}

function LinksBlock({ links, liveSession, compactExternal = false, onNavigate, onSession }) {
    const rawItems = Array.isArray(links) ? links : [];
    const items = compactExternal ? rawItems.filter((l) => l && l.view) : rawItems;
    if (items.length === 0 && !liveSession) return null;

    const internal = items.filter((l) => l && l.view);
    const primaryIdx = compactExternal && internal.length > 0
        ? Math.max(0, internal.findIndex((l) => l.tone === "bad"))
        : -1;
    const primaryLink = primaryIdx >= 0 ? internal[primaryIdx] : null;
    const extraLinks = compactExternal && primaryLink
        ? internal.filter((_, i) => i !== primaryIdx)
        : [];

    return html`
        <div class="plg2-links-col">
            ${compactExternal && primaryLink
                ? html`
                    <button
                        type="button"
                        class=${primaryLink.tone === "bad" ? "plg2-link-banner" : primaryLink.tone === "warn" ? "plg2-link-banner sess" : "plg2-link-banner ok"}
                        data-link-view=${primaryLink.view}
                        onClick=${() => onNavigate && onNavigate(primaryLink.view, primaryLink.args || {}, primaryLink.title)}
                    >
                        <div class="plg2-link-main">
                            <b>${primaryLink.title}</b>
                        </div>
                        <span class="plg2-link-go">Open ${Icon.chevron()}</span>
                    </button>
                    ${extraLinks.length > 0 && html`
                        <div class="plg2-pill-row">
                            ${extraLinks.map((link, idx) => html`
                                <button
                                    key=${idx}
                                    type="button"
                                    class="plg-btn-sm ghost"
                                    data-link-view=${link.view}
                                    onClick=${() => onNavigate && onNavigate(link.view, link.args || {}, link.title)}
                                >${link.title} ›</button>
                            `)}
                        </div>
                    `}
                `
                : items.map((link, idx) => {
                    if (link.view) {
                        const cls = link.tone === "bad"
                            ? "plg2-link-banner"
                            : link.tone === "warn"
                                ? "plg2-link-banner sess"
                                : "plg2-link-banner ok";
                        return html`
                            <button
                                key=${idx}
                                type="button"
                                class=${cls}
                                data-link-view=${link.view}
                                onClick=${() => onNavigate && onNavigate(link.view, link.args || {}, link.title)}
                            >
                                <div class="plg2-link-main">
                                    <b>${link.title}</b>
                                </div>
                                <span class="plg2-link-go">Open ${Icon.chevron()}</span>
                            </button>
                        `;
                    }
                    return html`
                        <a
                            key=${idx}
                            class="plg2-link-banner ok"
                            href=${link.url}
                            target="_blank"
                            rel="noopener noreferrer"
                        >
                            <div class="plg2-link-main"><b>${link.title}</b></div>
                            <span class="plg2-link-go">↗</span>
                        </a>
                    `;
                })}
            ${liveSession && html`
                <button
                    type="button"
                    class="plg2-link-banner sess"
                    onClick=${() => onSession && onSession({ name: liveSession.session, id: liveSession.sessionId || null })}
                >
                    <div class="plg2-link-main">
                        <b>Session ${liveSession.session}</b>
                        ${liveSession.ask && html`<span class="plg-warn">Waiting: ${liveSession.ask.header}</span>`}
                    </div>
                    <span class="plg2-link-go">Open chat ${Icon.chevron()}</span>
                </button>
            `}
        </div>
    `;
}

function FieldsCard({ fields }) {
    if (!Array.isArray(fields) || fields.length === 0) return null;
    return html`
        <div class="plg2-rowcard">
            <span class="plg2-sec-title">Details</span>
            <dl class="plg2-fields">
                ${fields.map((f, idx) => html`
                    <div key=${idx} class="plg2-field-row">
                        <dt>${f.label}</dt>
                        <dd class=${f.tone === "bad" ? "plg-bad" : f.tone === "warn" ? "plg-warn" : f.tone === "ok" ? "plg-ok" : ""}>
                            ${f.url
                                ? html`<a href=${f.url} target="_blank" rel="noopener noreferrer">${f.value} ↗</a>`
                                : f.value}
                        </dd>
                    </div>
                `)}
            </dl>
        </div>
    `;
}

function VerdictBar({
    actions,
    sticky,
    instance,
    manifestActions,
    actionSchemas,
    runAction,
    onRefresh,
}) {
    const [activeIdx, setActiveIdx] = useState(-1);
    if (!Array.isArray(actions) || actions.length === 0) return null;
    const active = activeIdx >= 0 ? actions[activeIdx] : null;
    const noteKey = active && active.tool === "review_pr" ? "body" : "";

    return html`
        <div class=${`plg2-verdict${sticky ? " sticky" : ""}`} data-verdict-bar="true">
            ${active && html`
                <${ActionConfirmBox}
                    key=${`${active.tool}:${activeIdx}`}
                    instance=${instance}
                    actionRef=${active}
                    actionSpec=${findActionSpec(manifestActions, active.tool)}
                    toolSchema=${actionSchemas && actionSchemas[active.tool]}
                    optionalNoteKey=${noteKey}
                    runAction=${runAction}
                    onClose=${() => setActiveIdx(-1)}
                    onDone=${() => { if (onRefresh) onRefresh(); }}
                />
            `}
            <div class="plg2-btnrow">
                ${actions.map((act, idx) => {
                    const cls = act.tone === "ok"
                        ? "plg2-btn ok"
                        : act.tone === "warn"
                            ? "plg2-btn warn"
                            : act.tone === "bad"
                                ? "plg2-btn danger"
                                : act.primary
                                    ? "plg2-btn primary"
                                    : "plg2-btn ghost";
                    return html`
                        <button
                            key=${`${act.tool}:${idx}`}
                            type="button"
                            class=${cls}
                            data-card-action=${act.tool}
                            data-event=${(act.args && act.args.event) || ""}
                            onClick=${() => setActiveIdx((cur) => (cur === idx ? -1 : idx))}
                        >${act.tone === "ok" ? Icon.check() : null}${act.title || act.tool}</button>
                    `;
                })}
            </div>
        </div>
    `;
}

export function PluginCardView({
    data,
    instance,
    manifestActions,
    actionSchemas,
    snapshot,
    runAction,
    onNavigate,
    onSession,
    onRefresh,
}) {
    const wide = useWide();
    const threads = Array.isArray(data && data.threads) ? data.threads : [];
    const { prose, diffFiles } = useMemo(
        () => parseCardDiffs(data && data.markdown, threads),
        [data && data.markdown, threads],
    );
    const hasReviewUI = threads.length > 0 || diffFiles.length > 0;
    const [phoneSubtab, setPhoneSubtab] = useState("overview");
    const [deskSubtab, setDeskSubtab] = useState("threads");

    const allActions = Array.isArray(data && data.actions) ? data.actions : [];
    const commentAction = hasReviewUI
        ? allActions.find((a) => a && a.tool === "comment_pr")
            || allActions.find((a) => a && /comment/i.test(a.tool) && !(a.args && a.args.body))
        : null;
    const barActions = commentAction
        ? allActions.filter((a) => a !== commentAction)
        : allActions;

    const openThreadCount = threads.filter((t) => !t.resolved).length;
    const branch = data && data.relations && data.relations.branch ? data.relations.branch : "";
    const liveSession = matchSessionByBranch(snapshot, branch);

    const showInlineSessionPill = hasReviewUI && !wide && liveSession;

    const headBlock = html`
        <div class="plg2-pr-head">
            ${data.subtitle && html`<div class="plg2-mono-sub"><span>${data.subtitle}</span></div>`}
            <h1 class="plg2-pr-h1">${data.title}</h1>
            ${((Array.isArray(data.badges) && data.badges.length > 0) || showInlineSessionPill) && html`
                <div class="plg2-pill-row">
                    ${Array.isArray(data.badges) && data.badges.map((b, idx) => html`
                        <span key=${idx} class=${`plg2-reviewer${b.tone === "ok" ? " ok" : b.tone === "warn" ? " warn" : b.tone === "bad" ? " bad" : ""}`}>
                            ${b.label}
                        </span>
                    `)}
                    ${showInlineSessionPill && html`
                        <button
                            type="button"
                            class="plg-sess-link"
                            onClick=${() => onSession && onSession({ name: liveSession.session, id: liveSession.sessionId || null })}
                        >
                            <span class="plg-sess-dot" data-tone=${liveSession.ask ? "wait" : "busy"}></span>
                            <span class="plg-sess-name">${liveSession.session} ›</span>
                        </button>
                    `}
                </div>
            `}
        </div>
    `;

    const summaryBlock = prose && html`
        <div class="plg2-rowcard">
            <span class="plg2-sec-title">Summary</span>
            <div class="plg2-md">${renderMarkdown(prose)}</div>
        </div>
    `;

    if (!hasReviewUI) {
        return html`
            <div class="plg2-page" data-view-kind="card">
                ${headBlock}
                <${LinksBlock} links=${data.links} liveSession=${liveSession} onNavigate=${onNavigate} onSession=${onSession} />
                <${FieldsCard} fields=${data.fields} />
                ${summaryBlock}
                <${VerdictBar}
                    actions=${barActions}
                    sticky=${false}
                    instance=${instance}
                    manifestActions=${manifestActions}
                    actionSchemas=${actionSchemas}
                    runAction=${runAction}
                    onRefresh=${onRefresh}
                />
            </div>
        `;
    }

    if (wide) {
        return html`
            <div class="plg2-page" data-view-kind="card" data-layout="desktop-split">
                <div class="plg2-pr-desk-grid">
                    <div class="plg2-desk-left">
                        ${headBlock}
                        <${LinksBlock} links=${data.links} liveSession=${liveSession} compactExternal=${true} onNavigate=${onNavigate} onSession=${onSession} />
                        <${FieldsCard} fields=${data.fields} />
                        ${summaryBlock}
                        <${VerdictBar}
                            actions=${barActions}
                            sticky=${false}
                            instance=${instance}
                            manifestActions=${manifestActions}
                            actionSchemas=${actionSchemas}
                            runAction=${runAction}
                            onRefresh=${onRefresh}
                        />
                    </div>
                    <div class="plg2-desk-right">
                        <div class="pztabs tqtabs" role="tablist" aria-label="Review sections">
                            <button
                                class="pztab"
                                type="button"
                                role="tab"
                                data-subtab="threads"
                                aria-selected=${deskSubtab === "threads" ? "true" : "false"}
                                onClick=${() => setDeskSubtab("threads")}
                            >Threads ${openThreadCount}</button>
                            <button
                                class="pztab"
                                type="button"
                                role="tab"
                                data-subtab="diff"
                                aria-selected=${deskSubtab === "diff" ? "true" : "false"}
                                onClick=${() => setDeskSubtab("diff")}
                            >Diff ${diffFiles.length}</button>
                        </div>
                        ${deskSubtab === "threads"
                            ? html`<${ThreadSection}
                                threads=${threads}
                                commentAction=${commentAction}
                                instance=${instance}
                                manifestActions=${manifestActions}
                                actionSchemas=${actionSchemas}
                                runAction=${runAction}
                                onRefresh=${onRefresh}
                            />`
                            : html`<${DiffSection} diffFiles=${diffFiles} />`}
                    </div>
                </div>
            </div>
        `;
    }

    return html`
        <div class="plg2-page" data-view-kind="card" data-layout="phone-b">
            ${headBlock}
            <${LinksBlock} links=${data.links} liveSession=${null} compactExternal=${true} onNavigate=${onNavigate} onSession=${onSession} />
            <div class="pztabs tqtabs" role="tablist" aria-label="PR sections">
                <button
                    class="pztab"
                    type="button"
                    role="tab"
                    data-subtab="overview"
                    aria-selected=${phoneSubtab === "overview" ? "true" : "false"}
                    onClick=${() => setPhoneSubtab("overview")}
                >Overview</button>
                <button
                    class="pztab"
                    type="button"
                    role="tab"
                    data-subtab="threads"
                    aria-selected=${phoneSubtab === "threads" ? "true" : "false"}
                    onClick=${() => setPhoneSubtab("threads")}
                >Threads ${openThreadCount}</button>
                <button
                    class="pztab"
                    type="button"
                    role="tab"
                    data-subtab="diff"
                    aria-selected=${phoneSubtab === "diff" ? "true" : "false"}
                    onClick=${() => setPhoneSubtab("diff")}
                >Diff ${diffFiles.length}</button>
            </div>
            ${phoneSubtab === "overview" && html`
                <div class="plg2-subpanel" data-section="overview">
                    <${FieldsCard} fields=${data.fields} />
                    ${summaryBlock}
                </div>
            `}
            ${phoneSubtab === "threads" && html`<${ThreadSection}
                threads=${threads}
                commentAction=${commentAction}
                instance=${instance}
                manifestActions=${manifestActions}
                actionSchemas=${actionSchemas}
                runAction=${runAction}
                onRefresh=${onRefresh}
            />`}
            ${phoneSubtab === "diff" && html`<${DiffSection} diffFiles=${diffFiles} />`}
            <${VerdictBar}
                actions=${barActions}
                sticky=${true}
                instance=${instance}
                manifestActions=${manifestActions}
                actionSchemas=${actionSchemas}
                runAction=${runAction}
                onRefresh=${onRefresh}
            />
        </div>
    `;
}
