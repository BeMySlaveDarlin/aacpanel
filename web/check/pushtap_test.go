package check

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func TestTapOnAPushOpensItsScreen(t *testing.T) {
	const screen = "/app?session=warden"
	const remoteScreen = "/app?session=2~pic"
	cases := []struct {
		world     tapWorld
		focused   bool
		navigated string
		posted    string
		opened    string
		why       string
	}{
		{
			world:     tapWorld{Name: "a push about a session, the panel is open", URL: screen, Window: true, Navigate: true},
			focused:   true,
			navigated: screen,
			why:       "the open window is brought up and taken to the session — the home screen is not where the question waits",
		},
		{
			world:  tapWorld{Name: "a push about a session, the panel is closed", URL: screen},
			opened: screen,
			why:    "with no window to drive, the panel opens straight on the session",
		},
		{
			world:     tapWorld{Name: "a push about a remote session, the panel is open", URL: remoteScreen, Window: true, Navigate: true},
			focused:   true,
			navigated: remoteScreen,
			why:       "the remote key stays intact when driving the open window",
		},
		{
			world:   tapWorld{Name: "a push about a remote session, worker cannot navigate", URL: remoteScreen, Window: true},
			focused: true,
			posted:  remoteScreen,
			why:     "the page receives the remote key when navigation is unavailable",
		},
		{
			world:  tapWorld{Name: "a push about a remote session, cold start", URL: remoteScreen},
			opened: remoteScreen,
			why:    "cold start opens straight on the remote session key",
		},
		{
			world:   tapWorld{Name: "a push with no address, the panel is open", Window: true, Navigate: true},
			focused: true,
			why:     "a push about the machine only brings the panel up, wherever it was",
		},
		{
			world:  tapWorld{Name: "a push with no address, the panel is closed"},
			opened: "/app",
			why:    "the panel opens on its home screen",
		},
		{
			world:   tapWorld{Name: "the browser does not let the worker drive the window", URL: screen, Window: true},
			focused: true,
			posted:  screen,
			why:     "the page is told the address and goes there itself",
		},
		{
			world:   tapWorld{Name: "the window is not controlled by the worker", URL: screen, Window: true, Navigate: true, Refuse: true},
			focused: true,
			posted:  screen,
			why:     "a refused navigation is not the end: the page is told the address",
		},
		{
			world:  tapWorld{Name: "the address is not a screen of the panel", URL: "https://evil.example/app"},
			opened: "/app",
			why:    "only a path of the panel is followed",
		},
		{
			world:  tapWorld{Name: "an https link with the panel open", Link: "https://status.example/jobs/1", Window: true, Navigate: true},
			opened: "https://status.example/jobs/1",
			why:    "an external https link opens separately without focusing or navigating the panel window",
		},
		{
			world:  tapWorld{Name: "an https link with the panel closed", Link: "https://status.example/jobs/2"},
			opened: "https://status.example/jobs/2",
			why:    "an external https link opens directly",
		},
		{
			world:   tapWorld{Name: "an http link is refused", Link: "http://status.example/jobs/3", Window: true, Navigate: true},
			focused: true,
			why:     "only https links may open outside the panel",
		},
		{
			world:  tapWorld{Name: "a javascript link is refused", Link: "javascript:alert(1)"},
			opened: "/app",
			why:    "script links must never open",
		},
		{
			world:  tapWorld{Name: "a non-string link is refused", Link: 123},
			opened: "/app",
			why:    "non-string links must be ignored",
		},
	}

	worlds := make([]tapWorld, 0, len(cases))
	for _, c := range cases {
		worlds = append(worlds, c.world)
	}
	got := runTap(t, worlds)
	for i, c := range cases {
		r := got[i]
		if r.Focused != c.focused {
			t.Errorf("%s: focused %v, expected %v — %s", c.world.Name, r.Focused, c.focused, c.why)
		}
		if r.Navigated != c.navigated {
			t.Errorf("%s: the window was taken to %q, expected %q — %s", c.world.Name, r.Navigated, c.navigated, c.why)
		}
		if r.Posted != c.posted {
			t.Errorf("%s: the page was told %q, expected %q — %s", c.world.Name, r.Posted, c.posted, c.why)
		}
		if r.Opened != c.opened {
			t.Errorf("%s: a window was opened on %q, expected %q — %s", c.world.Name, r.Opened, c.opened, c.why)
		}
	}
}

func TestPageOpensTheSessionTheAddressNames(t *testing.T) {
	files := srcFiles(t)
	app := withoutComments(files["src/app.js"])
	if !strings.Contains(app, `.get("session")`) || !strings.Contains(app, "location.search") {
		t.Error("src/app.js: the session named in the address is never read — a tap on a push about it lands on the home screen")
	}
	if !strings.Contains(app, "watchOpen(") {
		t.Error("src/app.js: the page does not listen to the worker — when the browser refuses the navigation the tap does nothing")
	}
	if regexp.MustCompile(`\b(?:const|let|var)\s*\[?\s*history\b`).MatchString(app) {
		t.Error("src/app.js: a name of its own called history hides window.history — the page a push opens on a " +
			"session throws as it clears the address, and the effects after it never run")
	}
	if pwa := withoutComments(files["src/pwa.js"]); !strings.Contains(pwa, `type === "OPEN"`) {
		t.Error("src/pwa.js: the address sent by the worker is not handed to the page")
	}
	for path, want := range map[string]string{
		"src/mobile/shell.js":  "goHome(jump.name, jump.id, jump.toAct)",
		"src/desktop/shell.js": "openChat({ name: jump.name, id: jump.id, toAct: jump.toAct })",
	} {
		if !strings.Contains(withoutComments(files[path]), want) {
			t.Errorf("%s: the session the address names is not opened — no %s", path, want)
		}
	}
}

type tapWorld struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Link     any    `json:"link,omitempty"`
	Window   bool   `json:"window"`
	Navigate bool   `json:"navigate"`
	Refuse   bool   `json:"refuse"`
}

type tapRun struct {
	Focused   bool   `json:"focused"`
	Navigated string `json:"navigated"`
	Posted    string `json:"posted"`
	Opened    string `json:"opened"`
}

func runTap(t *testing.T, worlds []tapWorld) []tapRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: the tap on a notification is run by the engine, not by reading the source")
	}
	script := `
import { readFileSync } from "node:fs";

const ORIGIN = "https://panel.example";
const boot = new Function("self", "caches", "fetch", ` + jsString(builtWorker(t)) + `);

const worlds = JSON.parse(readFileSync(0, "utf8"));
const out = [];
for (const w of worlds) {
    const waits = [];
    const handlers = {};
    let shown = null;
    const closed = [];
    let notifications = 0;
    let focused = false;
    let navigated = "";
    let posted = "";
    let opened = "";
    const client = {
        url: ORIGIN + "/app",
        focus: async () => { focused = true; return client; },
        postMessage: (msg) => { if (msg && msg.type === "OPEN") posted = msg.url; },
    };
    if (w.navigate) {
        client.navigate = async (url) => {
            if (w.refuse) throw new TypeError("the client is not controlled by this worker");
            navigated = url;
            return client;
        };
    }
    const self = {
        location: { origin: ORIGIN },
        addEventListener: (type, fn) => { (handlers[type] ||= []).push(fn); },
        clients: {
            claim: async () => {},
            matchAll: async () => (w.window ? [client] : []),
            openWindow: async (url) => { opened = url; return null; },
        },
        registration: {
            showNotification: async (title, options) => { notifications++; shown = { title, options }; },
            getNotifications: async ({ tag }) => [{ close: () => closed.push(tag) }, { close: () => closed.push(tag) }],
        },
        skipWaiting: () => {},
    };
    const caches = { open: async () => ({ match: async () => undefined, put: async () => {}, addAll: async () => {} }), keys: async () => [], delete: async () => true };
    const fetch = async () => new Response("", { status: 404 });

    boot(self, caches, fetch);
    const close = { close: "question:old" };
    for (const fn of handlers.push || []) {
        fn({ data: { json: () => close }, waitUntil: (p) => waits.push(p) });
    }
    await Promise.all(waits);
    if (notifications !== 0 || closed.join() !== "question:old,question:old") throw new Error("a close displayed news or failed to close every matching notification");
    const payload = { title: "Question · warden", body: "Which way?", tag: "ask:u-1:1", severity: "critical", closes: ["question:older", "question:oldest"] };
    if (w.url) payload.url = w.url;
    if (Object.hasOwn(w, "link")) payload.link = w.link;
    for (const fn of handlers.push || []) {
        fn({ data: { json: () => payload, text: () => JSON.stringify(payload) }, waitUntil: (p) => waits.push(p) });
    }
    await Promise.all(waits);
    if (!shown || notifications !== 1 || closed.join() !== "question:old,question:old,question:older,question:older,question:oldest,question:oldest") throw new Error("ordinary news lost its closures or showed extra notifications");
    for (const fn of handlers.notificationclick || []) {
        fn({ notification: { close() {}, data: shown.options.data }, waitUntil: (p) => waits.push(p) });
    }
    await Promise.all(waits);
    out.push({ focused, navigated, posted, opened });
}
process.stdout.write(JSON.stringify(out));
`
	raw, err := json.Marshal(worlds)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--input-type=module", "-e", script)
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node: %v\n%s", err, stderr)
	}
	var got []tapRun
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the node output did not parse: %v: %s", err, out)
	}
	if len(got) != len(worlds) {
		t.Fatalf("%d answers to %d worlds", len(got), len(worlds))
	}
	return got
}

func TestRemotePushTapInApp(t *testing.T) {
	parallel(t)
	for _, screen := range []struct {
		name    string
		size    string
		pointer string
	}{
		{"phone", phoneScreen, phonePointer},
		{"desk", deskScreen, deskPointer},
	} {
		t.Run(screen.name, func(t *testing.T) {
			var got struct {
				ConnectingShown   bool     `json:"connectingShown"`
				CallsWhileLoading []string `json:"callsWhileLoading"`
				ColdOpenedRemote  bool     `json:"coldOpenedRemote"`
				ColdHitLocal      bool     `json:"coldHitLocal"`
				WarmOpenedRemote  bool     `json:"warmOpenedRemote"`
				MissingHitLocal   bool     `json:"missingHitLocal"`
				MissingChatClosed bool     `json:"missingChatClosed"`
				ListVisible       bool     `json:"listVisible"`
				ChatCalls         []string `json:"chatCalls"`
			}
			runFixtureServing(t, "nodes_tap.html", screen.size, screen.pointer, map[string]http.Handler{}, &got)
			if !got.ConnectingShown || len(got.CallsWhileLoading) != 0 {
				t.Fatalf("cold start loading wrong: %+v", got)
			}
			if !got.ColdOpenedRemote || got.ColdHitLocal {
				t.Fatalf("cold start routing wrong: %+v", got)
			}
			if !got.WarmOpenedRemote {
				t.Fatalf("warm start OPEN did not open remote chat: %+v", got)
			}
			if got.MissingHitLocal || !got.MissingChatClosed || !got.ListVisible {
				t.Fatalf("deleted node tap did not fall back safely: %+v", got)
			}
		})
	}
}
