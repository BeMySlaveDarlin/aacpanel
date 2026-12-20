package check

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	esbuild "github.com/evanw/esbuild/pkg/api"

	"aacpanel/internal/webbuild"
)

// chromeBinary finds a Chrome to run a fixture in, or "" when the machine has none.
func chromeBinary() string {
	if path := os.Getenv("AACP_CHROME"); path != "" {
		return path
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	for _, path := range []string{"/opt/google/chrome/chrome", "/usr/lib/chromium/chromium"} {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// phoneScreen and deskScreen are the two screens a fixture is run on. The
// width decides which half of the styles applies: the desktop rules live
// behind a media query, and a desktop panel measured on a phone screen is
// measured without a single rule that shapes it.
var (
	phoneScreen = `{"width":393,"height":852,"deviceScaleFactor":2,"mobile":true}`
	deskScreen  = `{"width":1440,"height":900,"deviceScaleFactor":1,"mobile":false}`

	// What kind of pointer the page is told it has. Headless has none of its
	// own, and Emulation.setEmulatedMedia does not answer for hover or pointer:
	// a rule behind (hover: hover) is then switched off, and a fixture that
	// measures one of them measures nothing while reporting a pass. Blink is
	// told at startup instead — 1 is none, 2 is coarse or hover, 4 is fine.
	phonePointer = "primaryHoverType=1,availableHoverTypes=1,primaryPointerType=2,availablePointerTypes=2"
	deskPointer  = "primaryHoverType=2,availableHoverTypes=2,primaryPointerType=4,availablePointerTypes=4"
)

// runFixture serves the frontend tree with the fixture page on top of it,
// opens the page in a headless Chrome and returns what its window.done
// resolved to. Without Chrome the test is skipped: the fixture runs the real
// components in a real engine, and there is no reading them out of the
// source instead.
func runFixture(t *testing.T, fixture string, into any) {
	t.Helper()
	runFixtureOn(t, fixture, phoneScreen, phonePointer, into)
}

// runWideFixture is runFixture on a screen wide enough for the desktop shell.
func runWideFixture(t *testing.T, fixture string, into any) {
	t.Helper()
	runFixtureOn(t, fixture, deskScreen, deskPointer, into)
}

func runFixtureOn(t *testing.T, fixture, screen, pointer string, into any) {
	t.Helper()
	runFixtureServing(t, fixture, screen, pointer, nil, into)
}

// runFixtureServing is runFixtureOn with answers of the service's own next to
// the tree: a fixture that draws from what the service says asks the real
// code for it rather than carrying a copy that would go stale.
//
// A page with nothing of a test's own beside it answers the same to every
// test that reads it, so it runs once a run for each screen it is run on, and
// every test reading a part of its answer gets that answer: the tests of one
// screen are many, and a run of the page is seconds of its own pauses. A page
// served with a test's handlers runs for that test alone — the handlers are
// the test's, and it may read what they were asked.
func runFixtureServing(t *testing.T, fixture, screen, pointer string, serve map[string]http.Handler, into any) {
	t.Helper()
	chrome := chromeBinary()
	if chrome == "" {
		t.Skip("no Chrome on this machine: the fixture runs the components in a real engine")
	}
	page, err := os.ReadFile(filepath.Join("fixtures", fixture))
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	open := func() (json.RawMessage, error) {
		return servePage(chrome, fixture, page, screen, pointer, serve)
	}
	var run *linedPage
	if serve == nil {
		run = sharedRun(t, fixtureKey{fixture, screen, pointer}, open)
	} else {
		run = lineUp(t, false, open)
	}
	parallel(t)
	out, err := run.wait()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, into); err != nil {
		t.Fatalf("the fixture's answer did not parse: %v: %s", err, out)
	}
}

// fixtureKey is what decides a page's answer: the page and the screen and
// pointer it runs on.
type fixtureKey struct{ fixture, screen, pointer string }

// linedPage is one run of a page in the line, and what it answered once done.
// readers are the tests that took the answer of a shared run: a test asking
// again is the run repeated by -count, and it gets a run of its own, so a
// repeated run still looks for a page that answers differently from one time
// to the next.
type linedPage struct {
	open    func() (json.RawMessage, error)
	done    chan struct{}
	out     json.RawMessage
	err     error
	readers map[string]bool
}

// wait gives the answer of the page once it has run, a failure included.
func (r *linedPage) wait() (json.RawMessage, error) {
	<-r.done
	return r.out, r.err
}

var (
	sharedRunsMu sync.Mutex
	sharedRuns   = map[fixtureKey]*linedPage{}
)

func sharedRun(t *testing.T, key fixtureKey, open func() (json.RawMessage, error)) *linedPage {
	sharedRunsMu.Lock()
	defer sharedRunsMu.Unlock()
	run := sharedRuns[key]
	if run == nil || run.readers[t.Name()] {
		run = lineUp(t, false, open)
		run.readers = map[string]bool{}
		sharedRuns[key] = run
	}
	run.readers[t.Name()] = true
	return run
}

// line is where the pages of a run wait for their turn, as many at a time as
// the run lets tests go alongside each other (-parallel). A page goes into it
// as its test asks for it, before the test pauses to run alongside the
// others: the tests go through their opening part one after another and only
// then run side by side, so the pages of the whole run are lined up while the
// first of them are already open. A test that holds one of the run's places
// and waits on its page is not what limits the pages — the line is — and a
// place held by a test that only waits costs nothing while the line goes on.
//
// The pages of a test that already runs go first: it waits on them now. So do
// the pages a caller knows to be long: started last, a page that sits out a
// wait of seconds is the whole tail of the run.
var line struct {
	sync.Mutex
	first, rest []*linedPage
	working     int
}

func lineUp(t *testing.T, long bool, open func() (json.RawMessage, error)) *linedPage {
	run := &linedPage{open: open, done: make(chan struct{})}
	_, running := parallelAsked.Load(t)
	line.Lock()
	defer line.Unlock()
	if running || long {
		line.first = append(line.first, run)
	} else {
		line.rest = append(line.rest, run)
	}
	if line.working < pagesAtOnce() {
		line.working++
		go workTheLine()
	}
	return run
}

func workTheLine() {
	for {
		line.Lock()
		var run *linedPage
		switch {
		case len(line.first) > 0:
			run, line.first = line.first[0], line.first[1:]
		case len(line.rest) > 0:
			run, line.rest = line.rest[0], line.rest[1:]
		default:
			line.working--
			line.Unlock()
			return
		}
		line.Unlock()
		run.out, run.err = run.open()
		close(run.done)
	}
}

// pagesAtOnce is the -parallel of the run: what a run of the tests is allowed
// to do at once is what its pages do at once.
func pagesAtOnce() int {
	if f := flag.Lookup("test.parallel"); f != nil {
		if n, err := strconv.Atoi(f.Value.String()); err == nil && n > 0 {
			return n
		}
	}
	return runtime.GOMAXPROCS(0)
}

type cachedAsset struct {
	body []byte
	mime string
}

type builtFixture struct {
	once sync.Once
	js   []byte
	err  error
}

type preparedFixture struct {
	once sync.Once
	html []byte
	err  error
}

var (
	staticOnce    sync.Once
	staticServer  *httptest.Server
	staticWebAbs  string
	staticAlias   map[string]string
	staticInitErr error

	assetCache    sync.Map // clean URL path -> *cachedAsset (nil-body sentinel avoided via ok/not found)
	builtFixtures sync.Map // fixture name -> *builtFixture
	prepFixtures  sync.Map // fixture name -> *preparedFixture

	bundleModRe = regexp.MustCompile(`(?s)<script type="module">(.*?)</script>`)
	cssLinkRe   = regexp.MustCompile(`<link rel="stylesheet" href="/dist/bundle\.css">`)
	importMapRe = regexp.MustCompile(`(?s)<script type="importmap">(\{.*?\})</script>`)
)

func contentTypeFor(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".png":
		return "image/png"
	}
	if ct := mime.TypeByExtension(filepath.Ext(path)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func readCachedAsset(urlPath string) (*cachedAsset, error) {
	clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(urlPath, "/")))
	if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return nil, os.ErrNotExist
	}
	if v, ok := assetCache.Load(clean); ok {
		return v.(*cachedAsset), nil
	}
	full := filepath.Join(staticWebAbs, clean)
	if !strings.HasPrefix(full, staticWebAbs+string(filepath.Separator)) {
		return nil, os.ErrNotExist
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	entry := &cachedAsset{body: raw, mime: contentTypeFor(clean)}
	actual, _ := assetCache.LoadOrStore(clean, entry)
	return actual.(*cachedAsset), nil
}

func serveCachedAsset(w http.ResponseWriter, r *http.Request, immutable bool) {
	asset, err := readCachedAsset(r.URL.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrInvalid) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", asset.mime)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Timing-Allow-Origin", "*")
	if immutable {
		w.Header().Set("Cache-Control", "public, max-age=3600, immutable")
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(asset.body)
}

func fixtureBuild(fixture string) ([]byte, error) {
	entryAny, _ := builtFixtures.LoadOrStore(fixture, &builtFixture{})
	bf := entryAny.(*builtFixture)
	bf.once.Do(func() {
		raw, err := os.ReadFile(filepath.Join(staticWebAbs, "check", "fixtures", fixture))
		if err != nil {
			bf.err = err
			return
		}
		m := bundleModRe.FindSubmatch(raw)
		if m == nil {
			bf.err = fmt.Errorf("fixture %s has no inline module script to bundle", fixture)
			return
		}
		resolveRoot := esbuild.Plugin{
			Name: "aacp-web-root",
			Setup: func(build esbuild.PluginBuild) {
				build.OnResolve(esbuild.OnResolveOptions{Filter: `^/(dist/|html-storage-shim\.js$)`}, func(args esbuild.OnResolveArgs) (esbuild.OnResolveResult, error) {
					return esbuild.OnResolveResult{Path: args.Path, External: true}, nil
				})
				build.OnResolve(esbuild.OnResolveOptions{Filter: `^/(src|vendor|check)/`}, func(args esbuild.OnResolveArgs) (esbuild.OnResolveResult, error) {
					return esbuild.OnResolveResult{Path: filepath.Join(staticWebAbs, filepath.FromSlash(strings.TrimPrefix(args.Path, "/")))}, nil
				})
			},
		}
		built := esbuild.Build(esbuild.BuildOptions{
			Stdin: &esbuild.StdinOptions{
				Contents:   string(m[1]),
				ResolveDir: filepath.Join(staticWebAbs, "check", "fixtures"),
				Sourcefile: fixture,
				Loader:     esbuild.LoaderJS,
			},
			Bundle:   true,
			Format:   esbuild.FormatESModule,
			Platform: esbuild.PlatformBrowser,
			Target:   esbuild.ES2022,
			Alias:    staticAlias,
			Loader:   map[string]esbuild.Loader{".css": esbuild.LoaderEmpty, ".svg": esbuild.LoaderDataURL},
			Plugins:  []esbuild.Plugin{resolveRoot},
			Write:    false,
		})
		if len(built.Errors) > 0 {
			bf.err = fmt.Errorf("bundling fixture %s: %s", fixture, built.Errors[0].Text)
			return
		}
		bf.js = built.OutputFiles[0].Contents
	})
	return bf.js, bf.err
}

func staticAssets() (string, error) {
	staticOnce.Do(func() {
		abs, err := filepath.Abs(webDir)
		if err != nil {
			staticInitErr = err
			return
		}
		root, err := webbuild.FindRoot(".")
		if err != nil {
			staticInitErr = err
			return
		}
		alias, err := webbuild.Aliases(root)
		if err != nil {
			staticInitErr = err
			return
		}
		staticWebAbs = abs
		staticAlias = alias
		mux := http.NewServeMux()
		mux.HandleFunc("/_fx/", func(w http.ResponseWriter, r *http.Request) {
			name := strings.TrimPrefix(r.URL.Path, "/_fx/")
			if !strings.HasSuffix(name, ".js") || strings.Contains(name, "/") {
				http.NotFound(w, r)
				return
			}
			js, err := fixtureBuild(strings.TrimSuffix(name, ".js"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Timing-Allow-Origin", "*")
			w.Header().Set("Cache-Control", "public, max-age=3600, immutable")
			_, _ = w.Write(js)
		})
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			serveCachedAsset(w, r, true)
		})
		staticServer = httptest.NewServer(mux)
	})
	if staticInitErr != nil {
		return "", staticInitErr
	}
	return staticServer.URL, nil
}

func closeStaticAssets() {
	if staticServer != nil {
		staticServer.Close()
	}
}

func isolatedFixture(fixture string) bool {
	switch fixture {
	case "pwareinstall.html", "htmlfile.html", "pagefile.html", "plugins_sandbox.html":
		return true
	}
	return false
}

func prepareFixture(fixture string, page []byte, staticBase string) ([]byte, error) {
	entryAny, _ := prepFixtures.LoadOrStore(fixture, &preparedFixture{})
	pf := entryAny.(*preparedFixture)
	pf.once.Do(func() {
		src := string(page)
		src = cssLinkRe.ReplaceAllString(src, `<link rel="stylesheet" crossorigin="anonymous" href="`+staticBase+`/dist/bundle.css">`)
		// Rewrite only the document's first import map (before any module script
		// embeds another copy inside a template literal for srcdoc iframes).
		if loc := importMapRe.FindStringSubmatchIndex(src); loc != nil {
			var im struct {
				Imports map[string]string `json:"imports"`
			}
			if err := json.Unmarshal([]byte(src[loc[2]:loc[3]]), &im); err == nil && im.Imports != nil {
				for k, v := range im.Imports {
					if strings.HasPrefix(v, "/") {
						im.Imports[k] = staticBase + v
					}
				}
				im.Imports["/src/"] = staticBase + "/src/"
				im.Imports["/check/fixtures/"] = staticBase + "/check/fixtures/"
				im.Imports["/dist/"] = staticBase + "/dist/"
				if encoded, err := json.Marshal(im); err == nil {
					src = src[:loc[2]] + string(encoded) + src[loc[3]:]
				}
			}
		}
		if matches := bundleModRe.FindAllStringSubmatchIndex(src, -1); len(matches) == 1 {
			m := matches[0]
			body := src[m[2]:m[3]]
			if !strings.Contains(body, "html-storage-shim.js") && !strings.Contains(body, `<\/script>`) {
				// Validate bundling eagerly so esbuild errors fail the test clearly.
				if _, err := fixtureBuild(fixture); err != nil {
					pf.err = err
					return
				}
				src = src[:m[0]] + `<script type="module" crossorigin="anonymous" src="` + staticBase + `/_fx/` + fixture + `.js"></script>` + src[m[1]:]
			}
		}
		pf.html = []byte(src)
	})
	return pf.html, pf.err
}

// servePage serves the tree with the page on top and returns what the page
// answered under Chrome.
func servePage(chrome, fixture string, page []byte, screen, pointer string, serve map[string]http.Handler) (json.RawMessage, error) {
	staticBase, err := staticAssets()
	if err != nil {
		return nil, fmt.Errorf("static asset server: %v", err)
	}
	prepared, err := prepareFixture(fixture, page, staticBase)
	if err != nil {
		return nil, err
	}
	// A server of its own gives each fixture its own origin, and runShared
	// clears that origin's storage before navigating even if the OS reuses a port.
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		serveCachedAsset(w, r, false)
	})
	// The launch schema is service configuration, not fixture data. Screens
	// read its real definition unless a test supplies its own model traits.
	handlers := schemaAnswer(map[string]any{})
	for pattern, h := range serve {
		handlers[pattern] = h
	}
	for pattern, h := range handlers {
		mux.Handle(pattern, h)
	}
	mux.HandleFunc("/fixture.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		_, _ = w.Write(prepared)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	started := time.Now()
	b, err := sharedBrowser(chrome, pointer)
	if err != nil {
		return nil, fmt.Errorf("Chrome did not start: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var out json.RawMessage
	if serve == nil && !isolatedFixture(fixture) {
		out, err = b.runShared(ctx, server.URL+"/fixture.html", screen)
	} else {
		out, err = b.run(ctx, server.URL+"/fixture.html", screen)
	}
	if err != nil {
		return nil, fmt.Errorf("%s under Chrome (%s): %v", fixture, time.Since(started).Round(time.Millisecond), err)
	}
	return out, nil
}
