package check

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	esbuild "github.com/evanw/esbuild/pkg/api"

	"aacpanel/internal/webbuild"
)

func TestWorkerTakesCodeFromNearestPanel(t *testing.T) {
	const (
		origin = "https://panel.example"
		near   = "http://127.0.0.1:8777"
	)
	cases := []struct {
		world  swWorld
		asked  []string
		bodies []string
		cached []string
	}{
		{
			world:  swWorld{Name: "no base — the code comes from our own origin", Requests: []string{"/dist/bundle.js"}},
			asked:  []string{origin + "/dist/bundle.js"},
			bodies: []string{"code from " + origin},
			cached: []string{origin + "/dist/bundle.js"},
		},
		{
			world: swWorld{
				Name: "the base is named — the whole of /dist/ comes from it", Tell: true, Base: near,
				Requests: []string{"/dist/bundle.js", "/dist/bundle.css", "/dist/term.js"},
			},
			asked:  []string{near + "/dist/bundle.js", near + "/dist/bundle.css", near + "/dist/term.js"},
			bodies: []string{"code from " + near, "code from " + near, "code from " + near},
			cached: []string{},
		},
		{
			world:  swWorld{Name: "the worker restarted — the base lives on disk", Keep: true, Requests: []string{"/dist/bundle.js"}},
			asked:  []string{near + "/dist/bundle.js"},
			bodies: []string{"code from " + near},
			cached: []string{},
		},
		{
			world: swWorld{
				Name: "the near address is silent — fall back to the origin, and the second file no longer waits for it",
				Keep: true, Dead: []string{near}, Requests: []string{"/dist/bundle.js", "/dist/bundle.css"},
			},
			asked:  []string{near + "/dist/bundle.js", origin + "/dist/bundle.js", origin + "/dist/bundle.css"},
			bodies: []string{"code from " + origin, "code from " + origin},
			cached: []string{origin + "/dist/bundle.js", origin + "/dist/bundle.css"},
		},
		{
			world:  swWorld{Name: "a dead base is removed from disk too", Keep: true, Requests: []string{"/dist/term.js"}},
			asked:  []string{origin + "/dist/term.js"},
			bodies: []string{"code from " + origin},
			cached: []string{origin + "/dist/bundle.js", origin + "/dist/bundle.css", origin + "/dist/term.js"},
		},
		{
			world:  swWorld{Name: "the worker does not rewrite /api/", Tell: true, Base: near, Requests: []string{"/api/host"}},
			asked:  []string{origin + "/api/host"},
			bodies: []string{"code from " + origin},
			cached: []string{},
		},
		{
			world:  swWorld{Name: "the shell statics are not rewritten", Keep: true, Tell: true, Base: near, Requests: []string{"/static/icons/icon.svg"}},
			asked:  []string{origin + "/static/icons/icon.svg"},
			bodies: []string{"code from " + origin},
			cached: []string{origin + "/static/icons/icon.svg"},
		},
		{
			world:  swWorld{Name: "the router said there is nobody nearer — back to our own origin", Keep: true, Tell: true, Base: "", Requests: []string{"/dist/bundle.js"}},
			asked:  []string{origin + "/dist/bundle.js"},
			bodies: []string{"code from " + origin},
			cached: []string{origin + "/static/icons/icon.svg", origin + "/dist/bundle.js"},
		},
		{
			world:  swWorld{Name: "an empty base lives on disk as well", Keep: true, Requests: []string{"/dist/bundle.js"}},
			asked:  []string{origin + "/dist/bundle.js"},
			bodies: []string{"code from " + origin},
			cached: []string{origin + "/static/icons/icon.svg", origin + "/dist/bundle.js"},
		},
	}

	worlds := make([]swWorld, 0, len(cases))
	for _, c := range cases {
		worlds = append(worlds, c.world)
	}
	got := runWorker(t, worlds)
	for i, c := range cases {
		r := got[i]
		if strings.Join(r.Asked, " ") != strings.Join(c.asked, " ") {
			t.Errorf("%s: requests went to %v, expected %v", c.world.Name, r.Asked, c.asked)
		}
		if strings.Join(r.Bodies, " ") != strings.Join(c.bodies, " ") {
			t.Errorf("%s: the page got %v, expected %v", c.world.Name, r.Bodies, c.bodies)
		}
		if strings.Join(r.Cached, " ") != strings.Join(c.cached, " ") {
			t.Errorf("%s: the shell cache holds %v, expected %v", c.world.Name, r.Cached, c.cached)
		}
	}
}

func TestWorkerLetsAFileOnItsWayToADevicePastIt(t *testing.T) {
	const origin = "https://panel.example"
	cases := []struct {
		world  swWorld
		asked  []string
		bodies []string
	}{
		{
			world: swWorld{
				Name:     "a file being saved is not taken by the worker",
				Requests: []string{"/api/chat/file/download?session=warden&path=notes/log.txt"},
			},
			asked:  []string{},
			bodies: []string{"past the worker"},
		},
		{
			world: swWorld{
				Name:     "an HTML file is not taken by the data cache",
				Requests: []string{"/api/chat/file/page?session=warden&path=review.html"},
			},
			asked:  []string{},
			bodies: []string{"past the worker"},
		},
		{
			world: swWorld{
				Name:     "the rest of the api is taken as before",
				Requests: []string{"/api/host", "/api/chat/file?session=warden&path=notes/log.txt"},
			},
			asked:  []string{origin + "/api/host", origin + "/api/chat/file?session=warden&path=notes/log.txt"},
			bodies: []string{"code from " + origin, "code from " + origin},
		},
	}

	worlds := make([]swWorld, 0, len(cases))
	for _, c := range cases {
		worlds = append(worlds, c.world)
	}
	got := runWorker(t, worlds)
	for i, c := range cases {
		if strings.Join(got[i].Asked, " ") != strings.Join(c.asked, " ") {
			t.Errorf("%s: requests went to %v, expected %v — a download the worker takes over "+
				"is cut off after five seconds and kept in the data cache, so the phone saves "+
				"the file through a copy of it stored on the same phone",
				c.world.Name, got[i].Asked, c.asked)
		}
		if strings.Join(got[i].Bodies, " ") != strings.Join(c.bodies, " ") {
			t.Errorf("%s: the page got %v, expected %v", c.world.Name, got[i].Bodies, c.bodies)
		}
	}
}

// A search of a conversation goes around the worker: kept in the data cache,
// its answer would come back with no connection as the matches of a
// transcript that has moved on, and the host reading a long transcript is a
// slow answer the worker's five seconds would cut off.
func TestWorkerLetsTheSearchOfAConversationPastIt(t *testing.T) {
	const origin = "https://panel.example"
	got := runWorker(t, []swWorld{
		{Name: "the search", Requests: []string{"/api/chat/search?session=warden&q=kestrel"}},
		{Name: "the repo search", Requests: []string{"/api/repo/search?cwd=/srv/proj&q=retry"}},
		{Name: "the feed beside it", Requests: []string{"/api/chat?session=warden&limit=40"}},
	})
	if strings.Join(got[0].Asked, " ") != "" || strings.Join(got[0].Bodies, " ") != "past the worker" {
		t.Errorf("the worker took the search: it asked %v and answered %v", got[0].Asked, got[0].Bodies)
	}
	if strings.Join(got[1].Asked, " ") != "" || strings.Join(got[1].Bodies, " ") != "past the worker" {
		t.Errorf("the worker took the repo search: it asked %v and answered %v", got[1].Asked, got[1].Bodies)
	}
	if strings.Join(got[2].Asked, " ") != origin+"/api/chat?session=warden&limit=40" {
		t.Errorf("the feed went to %v — the search let more than itself past the worker", got[2].Asked)
	}
}

func TestChatImagesTravelAsBytes(t *testing.T) {
	src := screenSrc(t, "src/screens/chat.js")
	made := strings.Count(src, "createObjectURL")
	freed := strings.Count(src, "revokeObjectURL")
	if made == 0 {
		t.Error("the chat screen has no blob addresses: attachments are asked for by the browser through `img src` again, that is from the domain and past the nearest address")
	}
	if made != freed {
		t.Errorf("createObjectURL %d times against revokeObjectURL %d: an unreleased address holds the image bytes until the page reloads", made, freed)
	}
}

type swWorld struct {
	Name     string   `json:"name"`
	Keep     bool     `json:"keep"`
	Tell     bool     `json:"tell"`
	Base     string   `json:"base"`
	Dead     []string `json:"dead"`
	Requests []string `json:"requests"`
}

type swRun struct {
	Asked  []string `json:"asked"`
	Bodies []string `json:"bodies"`
	Cached []string `json:"cached"`
}

// builtWorker bundles the service worker the way the release does: the worker
// imports a module of its own, so its source is not a script until esbuild has
// been over it.
func builtWorker(t *testing.T) string {
	t.Helper()
	return builtWorkerAs(t, "test")
}

// builtWorkerAs is builtWorker released as version: a test that updates the
// worker serves two builds the browser can tell apart.
func builtWorkerAs(t *testing.T, version string, assets ...string) string {
	t.Helper()
	root, err := webbuild.FindRoot(".")
	if err != nil {
		t.Fatalf("repository root: %v", err)
	}
	alias, err := webbuild.Aliases(root)
	if err != nil {
		t.Fatalf("map of vendored libraries: %v", err)
	}
	entry, err := filepath.Abs(filepath.Join(webDir, "src", "sw.js"))
	if err != nil {
		t.Fatal(err)
	}
	list, err := json.Marshal(append([]string{}, assets...))
	if err != nil {
		t.Fatal(err)
	}
	built := esbuild.Build(esbuild.BuildOptions{
		EntryPoints: []string{entry},
		Bundle:      true,
		Format:      esbuild.FormatIIFE,
		Platform:    esbuild.PlatformBrowser,
		Alias:       alias,
		Define:      map[string]string{"__VERSION__": jsString(version), "__ASSETS__": string(list)},
		Write:       false,
	})
	if len(built.Errors) > 0 {
		t.Fatalf("sw.js did not build: %v", built.Errors[0].Text)
	}
	return string(built.OutputFiles[0].Contents)
}

func runWorker(t *testing.T, worlds []swWorld) []swRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: the route of the statics is run by the engine, not by reading the source")
	}
	script := `
import { readFileSync } from "node:fs";

const ORIGIN = "https://panel.example";
const boot = new Function("self", "caches", "fetch", ` + jsString(builtWorker(t)) + `);

const worlds = JSON.parse(readFileSync(0, "utf8"));
const at = (req) => {
    if (typeof req === "string") return new URL(req, ORIGIN).href;
    return req instanceof URL ? req.href : req.url;
};
const out = [];
let store = null;

for (const w of worlds) {
    if (!w.keep || !store) store = new Map();
    const asked = [];
    const waits = [];
    const handlers = {};
    const self = {
        location: { origin: ORIGIN },
        addEventListener: (type, fn) => { (handlers[type] ||= []).push(fn); },
        clients: { claim: async () => {}, matchAll: async () => [] },
        skipWaiting: () => {},
    };
    const caches = {
        open: async (name) => {
            if (!store.has(name)) store.set(name, new Map());
            const box = store.get(name);
            return {
                match: async (req) => { const hit = box.get(at(req)); return hit ? hit.clone() : undefined; },
                put: async (req, res) => { box.set(at(req), res); },
                addAll: async (list) => { for (const u of list) box.set(at(u), new Response("shell")); },
            };
        },
        keys: async () => [...store.keys()],
        delete: async (name) => store.delete(name),
    };
    const dead = new Set(w.dead || []);
    const fetch = (input, init) => {
        const url = at(input);
        asked.push(url);
        const from = new URL(url).origin;
        if (dead.has(from)) {
            return new Promise((_, reject) => {
                const signal = init && init.signal;
                if (signal) signal.addEventListener("abort", () => reject(new Error("aborted on deadline")));
            });
        }
        return Promise.resolve(new Response("code from " + from, {
            status: 200, headers: { "Content-Type": "text/javascript" },
        }));
    };

    boot(self, caches, fetch);
    if (w.tell) {
        for (const fn of handlers.message || []) {
            fn({ data: { type: "BASE", base: w.base }, waitUntil: (p) => waits.push(p) });
        }
    }
    const bodies = [];
    for (const path of w.requests) {
        let answer = null;
        const event = {
            request: new Request(new URL(path, ORIGIN).href),
            respondWith: (p) => { answer = p; },
            waitUntil: (p) => waits.push(p),
        };
        for (const fn of handlers.fetch || []) fn(event);
        bodies.push(answer ? await (await answer).text() : "past the worker");
    }
    await Promise.all(waits);
    out.push({ asked, bodies, cached: [...(store.get("aacpanel-shell-test") || new Map()).keys()] });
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
	var got []swRun
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the node output did not parse: %v: %s", err, out)
	}
	if len(got) != len(worlds) {
		t.Fatalf("%d answers to %d worlds", len(got), len(worlds))
	}
	return got
}

// The page installs the waiting version once more for every takeover it loses,
// several times within its grace. Only the first worker of a version fetches
// the shell; one whose shell came apart in the cache fetches it again.
func TestAWorkerInstalledAgainTakesTheShellFromTheCache(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: the worker installs in an engine, not in its source")
	}
	script := `
const boxes = new Map();
const fetched = [];
const caches = {
    open: async (name) => {
        if (!boxes.has(name)) boxes.set(name, new Map());
        const box = boxes.get(name);
        return {
            match: async (path) => box.get(path),
            addAll: async (list) => { fetched.push(list.length); for (const path of list) box.set(path, new Response("shell")); },
        };
    },
};
const install = async (source) => {
    const handlers = {};
    const self = { location: { origin: "https://panel.example" }, addEventListener: (type, fn) => { handlers[type] = fn; } };
    new Function("self", "caches", "fetch", source)(self, caches, async () => new Response(""));
    let work = null;
    handlers.install({ waitUntil: (p) => { work = p; } });
    await work;
    return fetched.length;
};
const said = [await install(ONE), await install(ONE), await install(TWO)];
boxes.get("aacpanel-shell-two").delete("/dist/bundle.js");
said.push(await install(TWO));
process.stdout.write(JSON.stringify(said));
`
	shell := []string{"/dist/bundle.js", "/dist/bundle.css"}
	script = "const ONE = " + jsString(builtWorkerAs(t, "one", shell...)) + ";\nconst TWO = " + jsString(builtWorkerAs(t, "two", shell...)) + ";\n" + script
	out, err := exec.Command(node, "--input-type=module", "-e", script).Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	if got := string(out); got != "[1,1,2,3]" {
		t.Errorf("fetches of the shell after each install came to %s, expected [1,1,2,3]: once for a version, "+
			"none for the same version again, once for the next, once more where a file is missing", got)
	}
}

func TestWorkerLetsRemoteNodeFilesAndSearchPastIt(t *testing.T) {
	const origin = "https://panel.example"
	cases := []struct {
		name  string
		path  string
		asked []string
		body  string
	}{
		{"remote download", "/api/n/2/chat/file/download?session=pic&path=a.pdf", []string{}, "past the worker"},
		{"remote inline download", "/api/n/2/chat/file/download?session=pic&path=a.pdf&inline=1", []string{}, "past the worker"},
		{"remote file page", "/api/n/2/chat/file/page?session=pic&path=index.html", []string{}, "past the worker"},
		{"remote search", "/api/n/2/chat/search?session=pic&q=needle", []string{}, "past the worker"},
		{"remote host cached", "/api/n/2/host", []string{origin + "/api/n/2/host"}, "code from " + origin},
		{"remote chat cached", "/api/n/2/chat?session=pic&limit=40", []string{origin + "/api/n/2/chat?session=pic&limit=40"}, "code from " + origin},
	}
	worlds := make([]swWorld, 0, len(cases))
	for _, c := range cases {
		worlds = append(worlds, swWorld{Name: c.name, Requests: []string{c.path}})
	}
	got := runWorker(t, worlds)
	for i, c := range cases {
		if strings.Join(got[i].Asked, " ") != strings.Join(c.asked, " ") {
			t.Errorf("%s: asked %v, want %v", c.name, got[i].Asked, c.asked)
		}
		if strings.Join(got[i].Bodies, " ") != c.body {
			t.Errorf("%s: body %v, want %q", c.name, got[i].Bodies, c.body)
		}
	}
}
