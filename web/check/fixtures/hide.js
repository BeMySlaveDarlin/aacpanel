// hide tells the page it has been put away, the way a phone does when another
// app comes up, and gives it back at once: what the screen does on the way
// out runs, and the page stands as it was for the next step of the fixture.
// A message written to a busy session waits on the page for a moment before
// it leaves, and a page put away lets it go at once: a fixture that is about
// what comes after the send hides the page rather than waiting it out. The
// press that wrote the message is drawn first — the screen reads what it has
// drawn — so hide waits a task before the page goes.
export async function hide() {
    await new Promise((resolve) => setTimeout(resolve, 0));
    Object.defineProperty(document, "visibilityState", { configurable: true, value: "hidden" });
    try {
        document.dispatchEvent(new Event("visibilitychange"));
    } finally {
        delete document.visibilityState;
    }
}
