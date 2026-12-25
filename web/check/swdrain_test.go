package check

import (
	"encoding/json"
	"os/exec"
	"testing"
)

// A different window can replace every request RELEASE cuts. Fetches must
// bypass the old worker while it hands over, including events that were
// waiting for a cache. A failed takeover must eventually regain caching.
func TestAReleasedWorkerPassesNewRequestsThroughAndRecovers(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: the worker's handover runs in an engine")
	}
	script := `
const boot = new Function("self", "caches", "fetch", ` + jsString(builtWorker(t)) + `);
const handlers = {};
const self = {
    location: { origin: "https://panel.example" },
    registration: { waiting: { state: "installed" } },
    addEventListener: (type, fn) => { (handlers[type] ||= []).push(fn); },
};
let now = 1000;
Date.now = () => now;
let hold = true, unlock;
const cache = { match: async () => undefined, put: async () => {} };
const caches = { open: async () => {
    if (!hold) return cache;
    hold = false;
    return new Promise(r => { unlock = () => r(cache); });
} };
const asked = [];
const fetch = async request => {
    asked.push(request.url);
    return new Response("done");
};
const start = () => {
    for (const key of Object.keys(handlers)) delete handlers[key];
    boot(self, caches, fetch);
};
start();
const ask = path => {
    let answer = null;
    const request = new Request(new URL(path, self.location.origin));
    for (const fn of handlers.fetch) fn({ request, respondWith: p => { answer = p; } });
    return answer;
};
const delayed = ask("/api/plugins/instances?profileId=4");
let kept = 0;
const waits = [];
for (const fn of handlers.message) fn({ data: { type: "RELEASE" }, waitUntil(p) {
    kept++;
    waits.push(p.finally(() => { kept--; }));
} });
const probes = ["/api/plugins/icons/probe", "/dist/probe.js", "/static/probe.svg"].map(ask);
const bypassed = probes.every(answer => answer === null);
unlock();
let delayedFailed = false;
try { await (await delayed).text(); } catch (err) { delayedFailed = err.name === "AbortError"; }
await Promise.allSettled(probes.filter(Boolean).map(async answer => (await answer).text()));
// Once the aborted fetch event ends, Chrome can stop an idle worker before
// dispatching the next fetch. A live message event must bridge that gap.
await new Promise(setImmediate);
if (!kept) start();
const queued = ask("/api/plugins/icons/queued");
const queuedBypassed = queued === null;
if (queued) await (await queued).text();
const during = asked.length;
await Promise.all(waits);
now += 21000;
const recovered = ask("/api/plugins/instances?profileId=4");
const body = recovered ? await (await recovered).text() : "bypassed";
process.stdout.write(JSON.stringify({ bypassed, queuedBypassed, delayedFailed, during, body, after: asked.length }));
`
	out, err := exec.Command(node, "--input-type=module", "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var got struct {
		Bypassed, QueuedBypassed, DelayedFailed bool
		During, After                           int
		Body                                    string
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the worker's answer did not parse: %v: %s", err, out)
	}
	if !got.Bypassed || !got.QueuedBypassed || !got.DelayedFailed || got.During != 0 {
		t.Errorf("new work entered the worker after RELEASE: %s", out)
	}
	if got.Body != "done" || got.After != 1 {
		t.Errorf("the failed takeover did not regain ordinary fetching: %s", out)
	}
}
