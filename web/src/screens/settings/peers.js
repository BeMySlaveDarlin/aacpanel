// Settings sections for connected panels and keys issued to other panels.
// Peer keys stay strictly in component state while open and never pass through
// the confirmation gate, localStorage, document title, history, or toast text.

import { useEffect, useRef, useState } from "preact/hooks";

import { html } from "../../html.js";
import { ago } from "../../format.js";
import { useAction } from "../../actions/gate.js";
import { useToast } from "../../ui/toasts.js";
import { copyText } from "../chat/copy.js";
import { checkNode, connectNode, explainNodeStatusError, listNodes, replaceNodeKey } from "../../data/peers.js";
import { reloadNodes } from "../../nodes.js";

const KEYS_URL = "/api/peer-keys";

const SECRET_INPUT = {
    type: "password",
    autocomplete: "off",
    autocapitalize: "off",
    spellcheck: false,
};

// Preact coerces the autocorrect property as a boolean ("off" becomes true -> "on"),
// so set the HTML attribute directly via ref.
function noAutoCorrect(el) {
    if (el) el.setAttribute("autocorrect", "off");
}

async function listPeerKeys() {
    const response = await fetch(KEYS_URL, { credentials: "same-origin", headers: { Accept: "application/json" } });
    if (response.status === 404) return [];
    if (!response.ok) {
        throw new Error(response.status === 401
            ? "Your session has ended. Sign in again."
            : "Could not load keys right now.");
    }
    const body = await response.json();
    return body && Array.isArray(body.keys) ? body.keys : [];
}

function nodeStatus(node) {
    if (node.status === "online") return { text: "online", tone: "now" };
    if (node.status === "revoked") return { text: "key revoked", tone: "heavy" };
    return { text: "offline", tone: "restart" };
}

function versionText(node) {
    return [node.build, node.protocol ? `protocol v${node.protocol}` : ""].filter(Boolean).join(" · ") || "—";
}

export function ConnectedPanels() {
    const run = useAction();
    const toast = useToast();
    const alive = useRef(true);

    const [nodes, setNodes] = useState(null);
    const [nodesError, setNodesError] = useState("");
    const [keys, setKeys] = useState(null);
    const [keysError, setKeysError] = useState("");

    const [showAdd, setShowAdd] = useState(false);
    const [address, setAddress] = useState("");
    const [keyDraft, setKeyDraft] = useState("");
    const [nameDraft, setNameDraft] = useState("");
    const [addBusy, setAddBusy] = useState(false);
    const [addError, setAddError] = useState("");

    const [renaming, setRenaming] = useState(0);
    const [renameDraft, setRenameDraft] = useState("");

    const [replacing, setReplacing] = useState(0);
    const [replaceDraft, setReplaceDraft] = useState("");
    const [replaceBusy, setReplaceBusy] = useState(false);
    const [replaceError, setReplaceError] = useState("");

    const [checking, setChecking] = useState(0);

    const [keyName, setKeyName] = useState("");
    const [keyBusy, setKeyBusy] = useState(false);
    const [keyError, setKeyError] = useState("");
    const [issued, setIssued] = useState(null);

    const loadNodes = async () => {
        try {
            const list = await listNodes();
            if (!alive.current) return;
            setNodes(list);
            setNodesError("");
        } catch (err) {
            if (alive.current) setNodesError(String((err && err.message) || "Could not load connected machines."));
        }
    };

    const loadKeys = async () => {
        try {
            const list = await listPeerKeys();
            if (!alive.current) return;
            setKeys(list);
            setKeysError("");
        } catch (err) {
            if (alive.current) setKeysError(String((err && err.message) || "Could not load keys."));
        }
    };

    useEffect(() => {
        alive.current = true;
        loadNodes();
        loadKeys();
        return () => {
            alive.current = false;
            setKeyDraft("");
            setReplaceDraft("");
            setIssued(null);
        };
    }, []);

    const closeAdd = () => {
        setShowAdd(false);
        setAddress("");
        setKeyDraft("");
        setNameDraft("");
        setAddError("");
    };

    const submitAdd = async (event) => {
        event.preventDefault();
        if (addBusy) return;
        const addr = address.trim();
        const key = keyDraft.trim();
        const name = nameDraft.trim();
        if (!addr) {
            setAddError("Enter the panel address.");
            return;
        }
        if (!key) {
            setAddError("Enter a peer key.");
            return;
        }
        setAddBusy(true);
        setAddError("");
        const result = await connectNode({ address: addr, key, name });
        if (!alive.current) return;
        setAddBusy(false);
        if (!result.ok) {
            setAddError(result.error);
            return;
        }
        closeAdd();
        await Promise.all([loadNodes(), reloadNodes()]);
        toast("Machine connected", result.node && result.node.name ? result.node.name : undefined);
    };

    const saveRename = async (node) => {
        const next = renameDraft.trim();
        setRenaming(0);
        if (!next || next === node.name) return;
        const result = await run("node.rename", next, { id: node.id });
        if (result && result.ok) await Promise.all([loadNodes(), reloadNodes()]);
    };

    const closeReplace = () => {
        setReplacing(0);
        setReplaceDraft("");
        setReplaceError("");
    };

    const submitReplace = async (event, node) => {
        event.preventDefault();
        if (replaceBusy) return;
        const key = replaceDraft.trim();
        if (!key) {
            setReplaceError("Enter the new peer key.");
            return;
        }
        setReplaceBusy(true);
        setReplaceError("");
        const result = await replaceNodeKey(node.id, key);
        if (!alive.current) return;
        setReplaceBusy(false);
        if (!result.ok) {
            setReplaceError(result.error);
            return;
        }
        closeReplace();
        await Promise.all([loadNodes(), reloadNodes()]);
        toast("Key updated", node.name);
    };

    const runCheck = async (node) => {
        if (checking) return;
        setChecking(node.id);
        const result = await checkNode(node.id);
        if (!alive.current) return;
        setChecking(0);
        if (!result.ok) {
            toast("Check failed", result.error, true);
            return;
        }
        await Promise.all([loadNodes(), reloadNodes()]);
    };

    const disconnect = async (node) => {
        const result = await run("node.remove", node.name, { id: node.id });
        if (result && result.ok) await Promise.all([loadNodes(), reloadNodes()]);
    };

    const submitKey = async (event) => {
        event.preventDefault();
        if (keyBusy) return;
        const name = keyName.trim();
        if (!name) {
            setKeyError("Enter a name for the key.");
            return;
        }
        setKeyBusy(true);
        setKeyError("");
        const result = await run("peerkey.create", name, {});
        if (!alive.current) return;
        setKeyBusy(false);
        if (!result || result.cancelled) return;
        if (!result.ok) {
            setKeyError(result.error || "Could not issue key.");
            return;
        }
        setKeyName("");
        if (result.data && result.data.key) {
            setIssued({ name: result.data.name || name, key: result.data.key });
        }
        loadKeys();
    };

    const revokeKey = async (item) => {
        const result = await run("peerkey.revoke", item.name, { id: item.id });
        if (result && result.ok) loadKeys();
    };

    const activeKeys = (keys || []).filter((k) => !k.revokedAt);
    const revokedKeys = (keys || []).filter((k) => Boolean(k.revokedAt));

    return html`
        <div class="grouphead">Connected machines</div>
        <p class="hint sethead">Show contours and sessions from other aacpanel machines in this list.</p>

        ${nodesError && html`<p class="hint warn" role="alert">${nodesError}</p>`}
        ${nodes === null && !nodesError && html`<p class="hint">Loading…</p>`}

        ${nodes && nodes.length === 0 && !showAdd && html`
            <section class="card setrow peer-empty">
                <p class="hint">No machines connected yet. Connect another machine to see and answer its sessions here.</p>
                <div class="btnrow">
                    <button class="btn primary" type="button" onClick=${() => setShowAdd(true)}>Connect machine</button>
                </div>
            </section>
        `}

        ${(nodes || []).map((node) => {
            const st = nodeStatus(node);
            const note = explainNodeStatusError(node.lastError);
            const sendsPushes = Array.isArray(node.capabilities && node.capabilities.routes)
                && node.capabilities.routes.includes("GET /peer/v1/events");
            return html`
                <section class="card device peer-card" key=${node.id}>
                    ${renaming === node.id
                        ? html`
                            <div class="rename">
                                <input
                                    class="search"
                                    type="text"
                                    aria-label="Machine name"
                                    value=${renameDraft}
                                    onInput=${(e) => setRenameDraft(e.currentTarget.value)}
                                    onKeyDown=${(e) => {
                                        if (e.key === "Enter") saveRename(node);
                                        if (e.key === "Escape") setRenaming(0);
                                    }}
                                />
                                <button class="btn" type="button" onClick=${() => setRenaming(0)}>Cancel</button>
                                <button class="btn primary" type="button" onClick=${() => saveRename(node)}>Save</button>
                            </div>
                        `
                        : html`
                            <div class="setline">
                                <button class="device-name peer-name" type="button"
                                        onClick=${() => { setRenameDraft(node.name); setRenaming(node.id); }}>
                                    ${node.name}
                                    <small>rename</small>
                                </button>
                                <span class=${`setcost ${st.tone}`}>${st.text}</span>
                            </div>
                        `}
                    <div class="kv"><span class="k">address</span><span class="v">${node.address}</span></div>
                    <div class="kv"><span class="k">last contact</span><span class="v">${node.lastSeen ? ago(node.lastSeen) : "never"}</span></div>
                    <div class="kv"><span class="k">version</span><span class="v">${versionText(node)}</span></div>
                    ${!sendsPushes && html`<p class="hint">Its panel is older and sends no pushes. Update it.</p>`}
                    ${note && html`<p class="hint warn">${note}</p>`}

                    ${replacing === node.id
                        ? html`
                            <form class="peer-form" onSubmit=${(e) => submitReplace(e, node)}>
                                <label class="peer-field">
                                    <span class="hint">New peer key</span>
                                    <input class="search" ...${SECRET_INPUT} ref=${noAutoCorrect} aria-label="New peer key"
                                           value=${replaceDraft} disabled=${replaceBusy}
                                           onInput=${(e) => { setReplaceDraft(e.currentTarget.value); setReplaceError(""); }} />
                                </label>
                                ${replaceError && html`<p class="hint warn" role="alert">${replaceError}</p>`}
                                <div class="btnrow">
                                    <button class="btn" type="button" disabled=${replaceBusy} onClick=${closeReplace}>Cancel</button>
                                    <button class="btn primary" type="submit" disabled=${replaceBusy}>
                                        ${replaceBusy ? "Saving…" : "Save key"}
                                    </button>
                                </div>
                            </form>
                        `
                        : html`
                            <div class="btnrow peer-actions">
                                <button class="btn" type="button" disabled=${checking === node.id} onClick=${() => runCheck(node)}>
                                    ${checking === node.id ? "Checking…" : "Check"}
                                </button>
                                <button class="btn" type="button" onClick=${() => { setReplacing(node.id); setReplaceDraft(""); setReplaceError(""); }}>
                                    Replace key
                                </button>
                                <button class="btn danger" type="button" onClick=${() => disconnect(node)}>Disconnect</button>
                            </div>
                        `}
                </section>
            `;
        })}

        ${showAdd && html`
            <section class="card setrow peer-add">
                <form class="peer-form" onSubmit=${submitAdd}>
                    <label class="peer-field">
                        <span class="hint">Address</span>
                        <input class="search" type="url" placeholder="https://mini.example" aria-label="Machine address"
                               autocomplete="off" value=${address} disabled=${addBusy}
                               onInput=${(e) => { setAddress(e.currentTarget.value); setAddError(""); }} />
                    </label>
                    <label class="peer-field">
                        <span class="hint">Key</span>
                        <input class="search" ...${SECRET_INPUT} ref=${noAutoCorrect} aria-label="Peer key"
                               value=${keyDraft} disabled=${addBusy}
                               onInput=${(e) => { setKeyDraft(e.currentTarget.value); setAddError(""); }} />
                    </label>
                    <label class="peer-field">
                        <span class="hint">Name (optional)</span>
                        <input class="search" type="text" placeholder="mini" aria-label="Machine name"
                               autocomplete="off" value=${nameDraft} disabled=${addBusy}
                               onInput=${(e) => setNameDraft(e.currentTarget.value)} />
                    </label>
                    ${addError && html`<p class="hint warn" role="alert">${addError}</p>`}
                    <div class="btnrow">
                        <button class="btn" type="button" disabled=${addBusy} onClick=${closeAdd}>Cancel</button>
                        <button class="btn primary" type="submit" disabled=${addBusy}>
                            ${addBusy ? "Connecting…" : "Connect"}
                        </button>
                    </div>
                </form>
            </section>
        `}

        ${nodes && nodes.length > 0 && !showAdd && html`
            <div class="btnrow peer-add-btn">
                <button class="btn" type="button" onClick=${() => setShowAdd(true)}>Connect machine</button>
            </div>
        `}

        <div class="grouphead">Keys for other panels</div>
        <p class="hint sethead">Let another aacpanel machine connect here and work with this machine's sessions.</p>

        ${keysError && html`<p class="hint warn" role="alert">${keysError}</p>`}
        ${keys === null && !keysError && html`<p class="hint">Loading…</p>`}

        ${issued && html`
            <section class="card setrow peer-issued" role="region" aria-label="Issued peer key">
                <div class="setline">
                    <span class="setkey">${issued.name}</span>
                    <span class="setcost restart">shown once</span>
                </div>
                <p class="hint warn">Whoever has this key can run any command as the agents of this machine.</p>
                <code class="peer-key-once">${issued.key}</code>
                <div class="btnrow">
                    <button class="btn primary" type="button"
                            onClick=${() => copyText(issued.key, toast, "Key copied", "Shown once — it cannot be viewed again")}>
                        Copy key
                    </button>
                    <button class="btn" type="button" onClick=${() => setIssued(null)}>Done</button>
                </div>
            </section>
        `}

        <section class="card setrow">
            <form class="peer-key-form" onSubmit=${submitKey}>
                <input class="search" type="text" placeholder="Which panel gets it, e.g. main" aria-label="Key name"
                       autocomplete="off" value=${keyName} disabled=${keyBusy}
                       onInput=${(e) => { setKeyName(e.currentTarget.value); setKeyError(""); }} />
                <button class="btn primary" type="submit" disabled=${keyBusy}>
                    ${keyBusy ? "Issuing…" : "Issue key"}
                </button>
            </form>
            ${keyError && html`<p class="hint warn" role="alert">${keyError}</p>`}
        </section>

        ${activeKeys.map((item) => html`
            <section class="card device peer-key-card" key=${item.id}>
                <div class="device-name plain">${item.name}</div>
                <div class="kv"><span class="k">created</span><span class="v">${ago(item.createdAt)}</span></div>
                <div class="kv"><span class="k">last access</span><span class="v">${item.lastSeen ? ago(item.lastSeen) : "never"}</span></div>
                <button class="btn danger" type="button" onClick=${() => revokeKey(item)}>Revoke key</button>
            </section>
        `)}

        ${revokedKeys.length > 0 && html`
            <p class="hint peer-revoked-head">Revoked</p>
            ${revokedKeys.map((item) => html`
                <section class="card device gone" key=${item.id}>
                    <div class="device-name plain">${item.name}</div>
                    <div class="kv"><span class="k">last access</span><span class="v">${item.lastSeen ? ago(item.lastSeen) : "never"}</span></div>
                    <div class="kv"><span class="k">revoked</span><span class="v">${ago(item.revokedAt)}</span></div>
                </section>
            `)}
        `}
    `;
}
