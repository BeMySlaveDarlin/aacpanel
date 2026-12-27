package check

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	esbuild "github.com/evanw/esbuild/pkg/api"

	"aacpanel/internal/webbuild"
)

// heldWorker stands for a worker a phone may still run: it streams every
// answer it takes and knows nothing of letting go. With knows it says what
// it has out when asked — a worker held by something it cannot cut.
const heldWorker = `
const KNOWS = %t;
const live = new Map();
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));
self.addEventListener("message", (event) => {
    const type = event.data && event.data.type;
    if (type === "SKIP_WAITING") self.skipWaiting();
    if (type === "INFLIGHT" && KNOWS && event.ports[0]) {
        const now = Date.now();
        event.ports[0].postMessage({ live: [...live].map(([path, since]) => ({ path, secs: Math.round((now - since) / 1000) })) });
    }
});
self.addEventListener("fetch", (event) => {
    const url = new URL(event.request.url);
    if (!url.pathname.startsWith("/api/") && !url.pathname.startsWith("/dist/")) return;
    live.set(url.pathname, Date.now());
    event.respondWith(fetch(event.request));
});
`

// openedFromPush stands before the panel's own worker for a phone that opened
// the installed panel from a notification: the browser starts the app and
// never tells the worker that the window is open. The press reaches the
// worker's own handler inside a real event, so the browser waits for it as it
// does for a press in the shade, which no test can make.
const openedFromPush = `
const listen = self.addEventListener.bind(self);
let pressed = null;
self.addEventListener = (type, fn, ...rest) => {
    if (type === "notificationclick") pressed = fn;
    listen(type, fn, ...rest);
};
self.clients.matchAll = async () => [];
self.clients.openWindow = () => new Promise(() => {});
listen("message", (event) => {
    if (!event.data || event.data.type !== "PRESS") return;
    pressed({ type: "notificationclick", action: "", notification: { close() {}, data: {} }, waitUntil: (work) => event.waitUntil(work) });
});
`

// heldByAnEvent stands before the panel's own worker for one held by an event
// it can neither name nor cut: LEAN keeps the event under way for as long as
// the page says. Whatever holds a worker on a phone looks like this from the
// page.
const heldByAnEvent = `
self.addEventListener("message", (event) => {
    if (event.data && event.data.type === "LEAN") event.waitUntil(new Promise((done) => setTimeout(done, event.data.ms)));
});
`

// startedAnew stands before the panel's own worker for one that is slow to
// stop once it has let go, as on a busy phone: it is busy from the moment it
// goes idle, the requests of the page and of another window land while the
// browser stops it, and the browser starts it anew for them. The one started
// anew finds the new version waiting and is quick again.
const startedAnew = `
if (!self.registration.waiting) self.addEventListener("message", (event) => {
    if (!event.data || event.data.type !== "RELEASE") return;
    event.waitUntil(new Promise((done) => setTimeout(() => {
        done();
        setTimeout(() => { for (const end = Date.now() + 300; Date.now() < end;); }, 0);
    }, 200)));
});
`

// pageBuild stands in the bundled fixture for the version of the page, and the
// server of the test puts the version it hands out in its place, as a deploy
// does. The scenes of a page that does not know its version get an empty one.
const pageBuild = "@@fixture-build@@"

// The grace the page gives the old worker before it reloads anyway, as the
// panel has it, and the grace the scenes of an old worker that never lets go
// are built with. Those scenes wait the grace out by design — waiting it out
// is what they check — so the page is built with a shorter one in place of
// the panel's: the order of what happens is the same, and the run does not
// sit out the panel's seconds twice over.
const (
	panelGrace = "const takeoverGrace = 15000;"
	heldGrace  = 1000
)

type takeoverBuild struct {
	once   sync.Once
	page   string
	failed string
}

// takeoverBuilds are the fixture bundled with the panel's grace and with the
// held one.
var takeoverBuilds = map[bool]*takeoverBuild{false: {}, true: {}}

// takeoverScript bundles the fixture with the panel's own modules, the way
// the release bundles the panel: the note under test is drawn by main.js,
// which imports styles a browser cannot take as a module. held builds it with
// heldGrace in place of the panel's grace.
func takeoverScript(t *testing.T, held bool) string {
	t.Helper()
	build := takeoverBuilds[held]
	build.once.Do(func() {
		root, err := webbuild.FindRoot(".")
		if err != nil {
			build.failed = err.Error()
			return
		}
		alias, err := webbuild.Aliases(root)
		if err != nil {
			build.failed = err.Error()
			return
		}
		entry, err := filepath.Abs(filepath.Join("fixtures", "swtakeover.js"))
		if err != nil {
			build.failed = err.Error()
			return
		}
		var plugins []esbuild.Plugin
		if held {
			plugins = append(plugins, shortGrace)
		}
		built := esbuild.Build(esbuild.BuildOptions{
			EntryPoints: []string{entry},
			Bundle:      true,
			Format:      esbuild.FormatESModule,
			Platform:    esbuild.PlatformBrowser,
			Target:      esbuild.ES2022,
			Alias:       alias,
			Loader:      map[string]esbuild.Loader{".css": esbuild.LoaderEmpty, ".svg": esbuild.LoaderDataURL},
			External:    []string{"/static/*", "/dist/*"},
			Plugins:     plugins,
			Define:      map[string]string{"__BUILD__": jsString(pageBuild)},
			Write:       false,
		})
		if len(built.Errors) > 0 {
			build.failed = built.Errors[0].Text
			return
		}
		build.page = string(built.OutputFiles[0].Contents)
	})
	if build.failed != "" {
		t.Fatalf("the fixture did not build: %s", build.failed)
	}
	return build.page
}

// shortGrace puts heldGrace in place of the panel's grace as pwa.js is
// bundled. A pwa.js without the line it replaces fails the build: the scenes
// would wait the panel's grace out against a threshold of the short one.
var shortGrace = esbuild.Plugin{
	Name: "short-grace",
	Setup: func(build esbuild.PluginBuild) {
		build.OnLoad(esbuild.OnLoadOptions{Filter: `[/\\]src[/\\]pwa\.js$`}, func(args esbuild.OnLoadArgs) (esbuild.OnLoadResult, error) {
			src, err := os.ReadFile(args.Path)
			if err != nil {
				return esbuild.OnLoadResult{}, err
			}
			if !strings.Contains(string(src), panelGrace) {
				return esbuild.OnLoadResult{}, fmt.Errorf("pwa.js has no %q to shorten", panelGrace)
			}
			code := strings.Replace(string(src), panelGrace, fmt.Sprintf("const takeoverGrace = %d;", heldGrace), 1)
			return esbuild.OnLoadResult{Contents: &code, ResolveDir: filepath.Dir(args.Path), Loader: esbuild.LoaderJS}, nil
		})
	},
}

// takeoverRun is what the fixture page saw: on the load after a reload the
// version it came up under and why the page reloaded, on a page that stayed
// the note it showed.
type takeoverRun struct {
	Error    string `json:"error"`
	Reloaded bool   `json:"reloaded"`
	Reloads  int    `json:"reloads"`
	AfterTap int    `json:"afterTap"`
	Version  string `json:"version"`
	Why      string `json:"why"`
	Stuck    bool   `json:"stuck"`
	Asks     bool   `json:"asks"`
	Toast    string `json:"toast"`
	Sub      string `json:"sub"`
	// Named is what the old worker said it had out just before the tap.
	Named []string `json:"named"`
	// What a page that knows its version saw: the version it was built as,
	// whether the update was offered on it and the worker it ended under.
	Build   string `json:"build"`
	Offered bool   `json:"offered"`
	Under   string `json:"under"`
}

// runTakeover serves the page, two panels and two versions of the worker, and
// follows the page across its reloads. old is the first version: "takeover",
// "asking", "pictures" and "plugins" for the panel's own worker, "plugins-peer"
// for the same one behind startedAnew, "pressed" behind openedFromPush,
// "opened", "left" and "another" behind heldByAnEvent under a page that knows
// its version, "silent" and "answers" for heldWorker.
func runTakeover(t *testing.T, old string) takeoverRun {
	t.Helper()
	chrome := chromeBinary()
	if chrome == "" {
		t.Skip("no Chrome on this machine: a worker steps aside in a real engine, not in its source")
	}
	knows := old == "opened" || old == "left" || old == "another"
	script := takeoverScript(t, old == "silent" || old == "answers" || knows)
	workers := map[int64]string{2: builtWorkerAs(t, "v2")}
	switch old {
	case "takeover", "asking", "pictures", "plugins":
		workers[1] = builtWorkerAs(t, "v1")
	case "plugins-peer":
		workers[1] = startedAnew + builtWorkerAs(t, "v1")
	case "pressed":
		workers[1] = openedFromPush + builtWorkerAs(t, "v1")
	case "opened", "left", "another":
		workers[1] = heldByAnEvent + builtWorkerAs(t, "v1")
	default:
		workers[1] = fmt.Sprintf(heldWorker, old == "answers")
	}
	var version, held atomic.Int64
	version.Store(1)

	// An answer that begins and never ends — until the request goes away.
	quit := make(chan struct{})
	stall := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprint(w, "// the rest never comes\n")
		w.(http.Flusher).Flush()
		held.Add(1)
		defer held.Add(-1)
		select {
		case <-r.Context().Done():
		case <-quit:
		}
	}
	// The panel of the local network the way a phone asks it: across
	// origins, with a bearer, so every request but a stream asks first.
	var streams, slow, polls atomic.Int64
	cors := func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization")
		return r.Method == http.MethodOptions
	}
	stream := func(w http.ResponseWriter, r *http.Request) {
		cors(w, r)
		w.Header().Set("Content-Type", "text/event-stream")
		streams.Add(1)
		for {
			fmt.Fprint(w, "data: {}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-quit:
				return
			case <-time.After(time.Second):
			}
		}
	}
	nearMux := http.NewServeMux()
	nearMux.HandleFunc("/api/stall", stall)
	nearMux.HandleFunc("/dist/stall.js", stall)
	nearMux.HandleFunc("/api/stream", stream)
	nearMux.HandleFunc("/api/chat/stream", stream)
	// An answer that takes seconds, asked again as soon as it comes: one is
	// always out.
	nearMux.HandleFunc("/api/slow", func(w http.ResponseWriter, r *http.Request) {
		if cors(w, r) {
			return
		}
		slow.Add(1)
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
			return
		case <-quit:
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	})
	nearMux.HandleFunc("/api/poll", func(w http.ResponseWriter, r *http.Request) {
		if cors(w, r) {
			return
		}
		polls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	})
	// A picture of the feed takes seconds to come. Both panels answer it, as
	// every listener answers the same routes: a page reaches the near one
	// through its api and the one it was loaded from by the address alone.
	var drawing atomic.Int64
	tile := tilePNG(t)
	picture := func(w http.ResponseWriter, r *http.Request) {
		if cors(w, r) {
			return
		}
		drawing.Add(1)
		defer drawing.Add(-1)
		select {
		case <-time.After(600 * time.Millisecond):
		case <-r.Context().Done():
			return
		case <-quit:
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(tile)
	}
	nearMux.HandleFunc("/api/chat/image", picture)
	var icons, pages, views, peers atomic.Int64
	nearMux.HandleFunc("/api/plugins/instances", func(w http.ResponseWriter, r *http.Request) {
		if cors(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"instances":[{"id":"probe","pluginId":"probe","pluginName":"Probe","iconUrl":"/api/plugins/icons/probe","hasChip":true,"chip":{"updatedAt":%q,"segments":[{"value":"1","view":"summary"}]}}]}`, time.Now().UTC().Format(time.RFC3339Nano))
	})
	view := func(w http.ResponseWriter, r *http.Request) {
		if cors(w, r) {
			return
		}
		views.Add(1)
		if r.URL.Query().Get("client") == "other" {
			peers.Add(1)
		}
		select {
		case <-time.After(600 * time.Millisecond):
		case <-r.Context().Done():
			return
		case <-quit:
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"data":{"value":1}}`)
	}
	nearMux.HandleFunc("/api/plugins/instances/probe/views/summary", view)
	near := httptest.NewServer(nearMux)

	homeMux := http.NewServeMux()
	homeMux.HandleFunc("/app", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><div id="root"></div><script type="module" src="/fixture.js"></script>`)
	})
	homeMux.HandleFunc("/fixture.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		build := ""
		if knows {
			build = fmt.Sprintf("v%d", version.Load())
		}
		fmt.Fprint(w, strings.ReplaceAll(script, pageBuild, build))
	})
	homeMux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"version":"v%d"}`, version.Load())
	})
	homeMux.HandleFunc("/sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Header().Set("Cache-Control", "no-cache")
		fmt.Fprint(w, workers[version.Load()])
	})
	homeMux.HandleFunc("/bump", func(w http.ResponseWriter, r *http.Request) {
		version.Store(2)
		fmt.Fprint(w, "ok")
	})
	homeMux.HandleFunc("/held", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"count":%d}`, held.Load())
	})
	homeMux.HandleFunc("/seen", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"streams":%d,"slow":%d,"polls":%d,"drawing":%d,"icons":%d,"pages":%d,"views":%d,"peers":%d}`,
			streams.Load(), slow.Load(), polls.Load(), drawing.Load(), icons.Load(), pages.Load(), views.Load(), peers.Load())
	})
	homeMux.HandleFunc("/dist/stall.js", stall)
	homeMux.HandleFunc("/api/chat/image", picture)
	homeMux.HandleFunc("/api/plugins/icons/probe", func(w http.ResponseWriter, r *http.Request) {
		icons.Add(1)
		picture(w, r)
	})
	homeMux.HandleFunc("/api/plugins/instances/probe/pages/summary", func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline'; connect-src 'none'")
		fmt.Fprint(w, `<!doctype html><script>
setInterval(() => parent.postMessage({jsonrpc:"2.0",id:Date.now(),method:"tools/call",params:{name:"summary",arguments:{}}}, "*"), 200);
</script>`)
	})
	homeMux.HandleFunc("/api/plugins/instances/probe/views/summary", view)
	homeMux.HandleFunc("/companion", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><script type="module">
addEventListener("load", () => {
(async () => {
await navigator.serviceWorker.ready;
while (!navigator.serviceWorker.controller) await new Promise(r => setTimeout(r, 25));
for (;;) await fetch("/api/plugins/instances/probe/views/summary?client=other").then(r => r.text()).catch(() => {});
})();
}, { once: true });
</script>`)
	})
	home := httptest.NewServer(homeMux)
	defer func() {
		close(quit)
		near.CloseClientConnections()
		home.CloseClientConnections()
		near.Close()
		home.Close()
	}()

	// The page of the old workers sits out the grace of the update, and the
	// line takes it first.
	run := lineUp(t, true, func() (json.RawMessage, error) {
		return followTakeover(chrome, home.URL+"/app?old="+old+"&near="+near.URL)
	})
	parallel(t)
	raw, err := run.wait()
	if err != nil {
		t.Fatal(err)
	}
	var got takeoverRun
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("the fixture's answer did not parse: %v: %s", err, raw)
	}
	if got.Error != "" {
		t.Fatalf("the fixture could not set the scene: %s", got.Error)
	}
	return got
}

// followTakeover opens the page and asks it over and over, and a question
// that lands while it reloads goes unanswered: the answer is whatever the
// last load leaves.
func followTakeover(chrome, url string) (json.RawMessage, error) {
	b, err := sharedBrowser(chrome, phonePointer)
	if err != nil {
		return nil, fmt.Errorf("Chrome did not start: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	session, closeTab, err := b.open(ctx, url, phoneScreen)
	if err != nil {
		return nil, err
	}
	defer closeTab()
	if strings.Contains(url, "old=plugins-peer&") {
		raw, err := b.call(ctx, session, "Target.getTargetInfo", map[string]any{})
		if err != nil {
			return nil, err
		}
		var target struct {
			TargetInfo struct {
				BrowserContextID string `json:"browserContextId"`
			} `json:"targetInfo"`
		}
		if err := json.Unmarshal(raw, &target); err != nil {
			return nil, err
		}
		// The shared-context helper clears storage for an HTTP URL. Open a
		// blank tab first so the second client keeps the first one's worker.
		peer, closePeer, err := b.openInContext(ctx, target.TargetInfo.BrowserContextID, "about:blank", phoneScreen, false)
		if err != nil {
			return nil, err
		}
		defer closePeer()
		if _, err := b.call(ctx, peer, "Page.navigate", map[string]any{"url": strings.Split(url, "/app?")[0] + "/companion"}); err != nil {
			return nil, err
		}
	}
	for {
		raw, err := b.call(ctx, session, "Runtime.evaluate", map[string]any{"expression": "window.result", "returnByValue": true})
		if err == nil {
			var r struct {
				Result struct {
					Value json.RawMessage `json:"value"`
				} `json:"result"`
			}
			if json.Unmarshal(raw, &r) == nil && len(r.Result.Value) > 0 {
				if thrown := b.thrownIn(session); len(thrown) > 0 {
					return nil, fmt.Errorf("the page threw: %v", thrown)
				}
				return r.Result.Value, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the page left no answer in time: %v", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// The browser keeps the new worker waiting for as long as the old one streams
// an answer to a page, and an answer that stalls never ends — the update the
// banner offered would wait minutes for a connection nobody closes. One tap
// brings the new version up: no reload under the old worker, no grace waited out.
func TestAnUpdateTakesOverPastAnAnswerThatNeverEnds(t *testing.T) {
	got := runTakeover(t, "takeover")
	if !got.Reloaded {
		t.Fatal("the page did not reload after the tap")
	}
	if got.Version != "v2" || got.Why != "takeover" {
		t.Errorf("the page came back under %q, reloaded for %q; expected v2 after a takeover — the old "+
			"worker kept streaming, and the page reloaded under it once the grace ran out", got.Version, got.Why)
	}
	if got.Reloads != 1 {
		t.Errorf("%d reloads after one tap, expected one", got.Reloads)
	}
	if got.AfterTap > 10000 {
		t.Errorf("the new version came up %d ms after the tap: the takeover waited on the old worker", got.AfterTap)
	}
}

// A phone keeps asking: its api on the panel of the local network, the
// snapshot and the feed as streams, a screen that asks again as soon as an
// answer comes. The browser hands the page to the new worker only at a moment
// the old one has nothing out, and a page that keeps one request out at any
// time never gives it one: the update waits, the page reloads under the old
// worker and offers it again. One tap brings the new version up all the same.
func TestAnUpdateTakesOverAPageThatKeepsAsking(t *testing.T) {
	got := runTakeover(t, "asking")
	if !got.Reloaded {
		t.Fatal("the page did not reload after the tap")
	}
	if got.Version != "v2" || got.Why != "takeover" {
		t.Errorf("the page came back under %q, reloaded for %q; expected v2 after a takeover — the page went "+
			"on asking through the old worker, and the new one waited the grace out", got.Version, got.Why)
	}
	if got.Reloads != 1 {
		t.Errorf("%d reloads after one tap, expected one", got.Reloads)
	}
	if got.AfterTap > 10000 {
		t.Errorf("the new version came up %d ms after the tap: the takeover waited on the old worker", got.AfterTap)
	}
}

// The feed of a session that works with pictures asks for the next one before
// the last has arrived, and a picture the old worker carries holds the new one
// back like any other answer. One tap brings the new version up while the
// feed's own tiles are loading: what the old worker carries is cut as the new
// one is told to take over, and a tile asks for its picture only as it comes
// near the screen, so the feed gives the browser its moment with nothing out.
func TestAnUpdateTakesOverAFeedLoadingPictures(t *testing.T) {
	got := runTakeover(t, "pictures")
	if !got.Reloaded {
		t.Fatal("the page did not reload after the tap")
	}
	if got.Version != "v2" || got.Why != "takeover" {
		t.Errorf("the page came back under %q, reloaded for %q; expected v2 after a takeover — the feed went "+
			"on loading pictures through the old worker, and the new one waited the grace out", got.Version, got.Why)
	}
	if got.Reloads != 1 {
		t.Errorf("%d reloads after one tap, expected one", got.Reloads)
	}
	if got.AfterTap > 10000 {
		t.Errorf("the new version came up %d ms after the tap: the takeover waited on the old worker", got.AfterTap)
	}
}

// Another window asks through the same worker without a pause, and a request
// of it that lands while the old worker stops starts that worker anew: the
// browser no longer hurries it, and the new one waits for good. The page
// brings up another worker of the same version, and one tap still installs it.
func TestAnUpdateTakesOverPluginsAndAnotherClient(t *testing.T) {
	for _, scene := range []string{"plugins", "plugins-peer"} {
		t.Run(scene, func(t *testing.T) {
			got := runTakeover(t, scene)
			if !got.Reloaded || got.Version != "v2" || got.Why != "takeover" || got.Reloads != 1 {
				t.Errorf("one tap with the feed, chips, icons and sandbox came back as %+v; expected one reload under v2 after takeover", got)
			}
			if got.AfterTap > 10000 {
				t.Errorf("the new version came up %d ms after the tap: the takeover waited on the old worker", got.AfterTap)
			}
		})
	}
}

// A phone opens the installed panel from a notification, and the browser never
// answers the worker that asked for the window: the press stays an event under
// way for minutes, with no request to show for it, and holds the new version
// back. One tap brings it up all the same, and until then the worker names the
// press among what it has out.
func TestAnUpdateTakesOverAPanelOpenedFromAPush(t *testing.T) {
	got := runTakeover(t, "pressed")
	if len(got.Named) != 1 || got.Named[0] != "notificationclick" {
		t.Errorf("before the tap the old worker named %q as what it has out, expected the press of the notification", got.Named)
	}
	if !got.Reloaded || got.Version != "v2" || got.Why != "takeover" || got.Reloads != 1 {
		t.Errorf("one tap on a panel opened from a push came back as %+v; expected one reload under v2 after a takeover — "+
			"the press waits for a window the browser never reports, and the old worker stays with it", got)
	}
	if got.AfterTap > 10000 {
		t.Errorf("the new version came up %d ms after the tap: the takeover waited on the old worker", got.AfterTap)
	}
}

// The page comes from the server even through an old worker, so a panel opened
// after a deploy runs the new version already, and only its worker is behind.
// Nothing is offered then and nothing reloads: the worker changes behind the
// page once the browser lets it, whatever held the old one.
func TestAPanelOpenedAfterADeployIsNotOfferedTheVersionItRuns(t *testing.T) {
	got := runTakeover(t, "opened")
	if got.Build != "v2" {
		t.Fatalf("the panel opened after the deploy runs %q, expected v2: the scene is not the one under test", got.Build)
	}
	if got.Offered {
		t.Error("the panel offers the version it already runs: the tap waits for a worker an event holds, and the offer comes back")
	}
	if got.Reloads != 1 {
		t.Errorf("%d loads after the deploy, expected the one the person made: the worker that took over reloaded the page", got.Reloads)
	}
	if got.Under != "v2" {
		t.Errorf("the panel stays under the worker %q, expected v2 once the event that held the old one ended", got.Under)
	}
}

// A panel left open through a deploy is behind, and the update is offered. An
// old worker that will not leave costs the grace and nothing more: the reload
// brings the new version up, and neither the offer nor the note about a stuck
// update comes back with it.
func TestATapUpdatesAnOpenPanelPastAWorkerThatStays(t *testing.T) {
	got := runTakeover(t, "left")
	if got.Build != "v2" || got.Reloads != 1 {
		t.Errorf("one tap brought up %q after %d reloads, expected v2 after one", got.Build, got.Reloads)
	}
	if got.Offered || got.Stuck {
		t.Errorf("the panel came back on the new version with the offer %v and the note of a stuck update %v, expected neither", got.Offered, got.Stuck)
	}
}

// A window opened after a deploy lets the new worker in, and the worker takes
// every window over. One still open from before the deploy is offered the
// update and stays as it is: nobody tapped anything in it.
func TestAWindowFromBeforeTheDeployIsNotReloadedByAnother(t *testing.T) {
	got := runTakeover(t, "another")
	if got.Reloads != 0 || got.Build != "v1" {
		t.Errorf("the window went through %d reloads and runs %q, expected it left alone on v1", got.Reloads, got.Build)
	}
	if !got.Offered || got.Under != "v2" {
		t.Errorf("the update is offered: %v, under the worker %q; expected the offer under v2", got.Offered, got.Under)
	}
}

// tilePNG is the picture the panels of the takeover answer for the feed: a
// square the tile can be seen by.
func tilePNG(t *testing.T) []byte {
	t.Helper()
	square := image.NewRGBA(image.Rect(0, 0, 48, 48))
	draw.Draw(square, square.Bounds(), &image.Uniform{C: color.RGBA{R: 0x4f, G: 0x8c, B: 0xff, A: 0xff}}, image.Point{}, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, square); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A phone may still run a worker that knows nothing of letting go. The page
// asks it anyway, comes to no harm, and goes the way it went before: it waits
// the grace out, and on a page that has been round once already it says the
// update is not installing — without inventing a reason the worker never gave.
func TestAnUpdateHeldByAnOldWorkerSaysSoWithoutGuessing(t *testing.T) {
	got := runTakeover(t, "silent")
	if got.Reloaded {
		t.Fatalf("the page reloaded (%q) where it should have stopped and said the update is not installing", got.Why)
	}
	if !got.Stuck || got.Toast != "The update is not installing" {
		t.Fatalf("the page showed %q (stuck: %v), expected the note that the update is not installing", got.Toast, got.Stuck)
	}
	if got.AfterTap < heldGrace {
		t.Errorf("the note came %d ms after the tap: the page did not wait the grace of %d ms out", got.AfterTap, heldGrace)
	}
	if !got.Asks {
		t.Error("after the note the page's requests of the api stay held: the update did not install, and " +
			"the page no longer asks anything")
	}
	if got.Sub != "a reload brought the page back to the same version" {
		t.Errorf("the note says %q: a worker that does not answer has named nothing, and the note "+
			"must not say what holds the update", got.Sub)
	}
}

// A worker that cannot let go may still say what it has out, and that is the
// one clue a phone has to what holds an update: the note names it.
func TestAnUpdateHeldByAnOldWorkerNamesWhatHoldsIt(t *testing.T) {
	got := runTakeover(t, "answers")
	if got.Reloaded {
		t.Fatalf("the page reloaded (%q) where it should have stopped and said the update is not installing", got.Why)
	}
	if !got.Stuck || got.Toast != "The update is not installing" {
		t.Fatalf("the page showed %q (stuck: %v), expected the note that the update is not installing", got.Toast, got.Stuck)
	}
	m := regexp.MustCompile(`^held by (/\S+) (\d+)s, (/\S+) (\d+)s$`).FindStringSubmatch(got.Sub)
	if m == nil {
		t.Fatalf("the note says %q, expected the two requests the old worker has out, with their seconds", got.Sub)
	}
	named := map[string]bool{m[1]: true, m[3]: true}
	if !named["/api/stall"] || !named["/dist/stall.js"] {
		t.Errorf("the note names %s and %s, expected /api/stall and /dist/stall.js", m[1], m[3])
	}
	for _, secs := range []string{m[2], m[4]} {
		if n, _ := strconv.Atoi(secs); n < heldGrace/1000 {
			t.Errorf("the note says a request hangs %ss: it has been out since before the tap and the grace after it", secs)
		}
	}
}
