// Stand-up summary voiced marks live in the panel database and run nothing on
// the host; toggling an item or marking all voiced is reversible in place.

export async function setSummaryItemVoiced(itemId, voiced) {
    const response = await fetch(`/api/tasks/summary/items/${itemId}`, {
        method: "PATCH",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ voiced: Boolean(voiced) }),
    });
    if (!response.ok) throw new Error(`Could not update voiced mark (${response.status}).`);
    return response.json();
}

export async function markSummaryAllVoiced(summaryId, voiced = true) {
    const response = await fetch(`/api/tasks/summary/${summaryId}/voiced`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ voiced: Boolean(voiced) }),
    });
    if (!response.ok) throw new Error(`Could not mark all items voiced (${response.status}).`);
    return response.json();
}
