// Connected panel API calls that carry peer keys or probe node health.
// Connecting, replacing a key, and probing run outside the confirmation gate
// so peer keys never enter gate state, history, or toast notifications.
// Renaming, disconnecting, issuing keys, and revoking keys go through the gate.

const NODES_URL = "/api/nodes";

// explainNodeError turns server responses into short English explanations
// without leaking raw Go network errors or echoing peer keys.
export function explainNodeError(status, bodyText) {
    let raw = "";
    let revoked = false;
    try {
        const parsed = JSON.parse(String(bodyText || "").trim());
        if (parsed && typeof parsed === "object") {
            if (typeof parsed.error === "string") raw = parsed.error;
            if (parsed.revoked === true) revoked = true;
        }
    } catch {
        raw = String(bodyText || "").trim();
    }

    if (status === 401) return "Your session has ended. Sign in again.";
    if (status === 404) return "This machine is no longer connected.";
    if ((status === 502 && revoked) || /rejected the peer key/i.test(raw)) {
        return "The remote panel rejected this key. Check that the key is active and copied in full.";
    }
    if (status === 400) {
        if (/protocol/i.test(raw)) {
            return "This machine runs an incompatible protocol version. Update both panels to match.";
        }
        if (/itself/i.test(raw)) return "This address belongs to this panel itself.";
        if (/loopback|use https/i.test(raw)) {
            return "Use an https address (plain http is allowed only for localhost).";
        }
        if (/key is required|key must not be empty/i.test(raw)) return "Enter a peer key.";
        if (/address|origin|host|port|whitespace|control/i.test(raw)) {
            return "Enter a valid panel address, for example https://mini.example.";
        }
        return "Check the address and key, then try again.";
    }
    if (status === 409) {
        if (/different panel/i.test(raw)) return "That address belongs to a different panel.";
        if (/already connected|already exists/i.test(raw)) return "This machine is already connected.";
        return "This machine conflicts with an existing connection.";
    }
    if (status === 502) {
        if (/redirect/i.test(raw)) {
            return "The address redirected instead of answering as a panel. Check the URL.";
        }
        return "That address did not answer as an aacpanel server. Check the URL.";
    }
    if (status === 503) {
        if (/database|registry|identity/i.test(raw)) return "The panel database is unavailable right now.";
        return "Could not reach this address. Check the URL and network connection.";
    }
    return "Could not connect to the machine. Check the address and try again.";
}

// explainNodeStatusError translates stored node.lastError without exposing raw Go errors.
export function explainNodeStatusError(lastError) {
    const raw = String(lastError || "");
    if (!raw) return "";
    if (/rejected the peer key/i.test(raw)) return "The key was revoked. Replace the key to reconnect.";
    if (/protocol/i.test(raw)) return "Incompatible protocol version.";
    if (/different panel|panel id changed/i.test(raw)) return "Address points to a different panel.";
    return "";
}

async function readResult(response, pick) {
    const text = await response.text();
    if (!response.ok) {
        return { ok: false, status: response.status, error: explainNodeError(response.status, text) };
    }
    try {
        const body = text.trim() ? JSON.parse(text) : null;
        return { ok: true, [pick]: body };
    } catch {
        return { ok: false, status: response.status, error: "Could not read the server response." };
    }
}

export async function listNodes() {
    const response = await fetch(NODES_URL, { credentials: "same-origin", headers: { Accept: "application/json" } });
    if (response.status === 404) return [];
    if (!response.ok) throw new Error(explainNodeError(response.status, await response.text()));
    const body = await response.json();
    return body && Array.isArray(body.nodes) ? body.nodes : [];
}

export async function connectNode({ address, key, name = "" }) {
    try {
        const response = await fetch(NODES_URL, {
            method: "POST",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json", Accept: "application/json" },
            body: JSON.stringify({ address, key, name }),
        });
        return await readResult(response, "node");
    } catch {
        return { ok: false, status: 0, error: "Could not reach the panel. Check your connection." };
    }
}

export async function replaceNodeKey(id, key) {
    try {
        const response = await fetch(`${NODES_URL}/${id}`, {
            method: "PATCH",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json", Accept: "application/json" },
            body: JSON.stringify({ key }),
        });
        return await readResult(response, "node");
    } catch {
        return { ok: false, status: 0, error: "Could not reach the panel. Check your connection." };
    }
}

export async function checkNode(id) {
    try {
        const response = await fetch(`${NODES_URL}/${id}/check`, {
            method: "POST",
            credentials: "same-origin",
            headers: { Accept: "application/json" },
        });
        return await readResult(response, "node");
    } catch {
        return { ok: false, status: 0, error: "Could not reach the panel. Check your connection." };
    }
}
