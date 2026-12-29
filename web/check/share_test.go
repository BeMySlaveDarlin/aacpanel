package check

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	esbuild "github.com/evanw/esbuild/pkg/api"

	"aacpanel/internal/webbuild"
)

func bundleESM(t *testing.T, rel string) string {
	t.Helper()
	root, err := webbuild.FindRoot(".")
	if err != nil {
		t.Fatalf("repository root: %v", err)
	}
	alias, err := webbuild.Aliases(root)
	if err != nil {
		t.Fatalf("vendor aliases: %v", err)
	}
	entry, err := filepath.Abs(filepath.Join(webDir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	built := esbuild.Build(esbuild.BuildOptions{
		EntryPoints: []string{entry},
		Bundle:      true,
		Format:      esbuild.FormatESModule,
		Platform:    esbuild.PlatformNeutral,
		Alias:       alias,
		Write:       false,
	})
	if len(built.Errors) > 0 {
		t.Fatalf("%s did not build: %v", rel, built.Errors[0].Text)
	}
	path := filepath.Join(t.TempDir(), filepath.Base(rel)+".mjs")
	if err := os.WriteFile(path, built.OutputFiles[0].Contents, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runNodeJSON(t *testing.T, script string, into any) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	out, err := exec.Command(node, "--input-type=module", "-e", script).Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node: %v\n%s", err, stderr)
	}
	if err := json.Unmarshal(out, into); err != nil {
		t.Fatalf("parse node output: %v: %s", err, out)
	}
}

const fakeIDBShim = `
function makeFakeIDB() {
    const dbs = new Map();
    const fire = (req, val) => queueMicrotask(() => { req.result = val; if (req.onsuccess) req.onsuccess(); });
    return {
        open(name) {
            const req = { result: null, onupgradeneeded: null, onsuccess: null, onerror: null };
            queueMicrotask(() => {
                let meta = dbs.get(name);
                const fresh = !meta;
                if (fresh) {
                    meta = { stores: new Map(), seq: 0 };
                    dbs.set(name, meta);
                }
                const db = {
                    objectStoreNames: { contains: (s) => meta.stores.has(s) },
                    createObjectStore: (s) => { meta.stores.set(s, new Map()); },
                    close: () => {},
                    transaction: (storeName) => {
                        const tx = { oncomplete: null, onerror: null, onabort: null };
                        let ops = 0;
                        let finished = false;
                        const done = () => {
                            if (!finished && ops === 0) {
                                finished = true;
                                queueMicrotask(() => { if (tx.oncomplete) tx.oncomplete(); });
                            }
                        };
                        const run = (fn) => {
                            ops += 1;
                            const r = { result: undefined, onsuccess: null, onerror: null };
                            queueMicrotask(() => {
                                r.result = fn();
                                if (r.onsuccess) r.onsuccess();
                                ops -= 1;
                                done();
                            });
                            return r;
                        };
                        tx.objectStore = () => {
                            const map = meta.stores.get(storeName);
                            return {
                                getAll: () => run(() => [...map.values()].map((v) => ({ ...v }))),
                                add: (val) => run(() => { const id = ++meta.seq; map.set(id, { ...val, id }); return id; }),
                                delete: (id) => run(() => { map.delete(id); }),
                                clear: () => run(() => { map.clear(); }),
                            };
                        };
                        return tx;
                    },
                };
                req.result = db;
                if (fresh && req.onupgradeneeded) req.onupgradeneeded();
                if (req.onsuccess) req.onsuccess();
            });
            return req;
        },
    };
}
`

func TestWorkerReceivesSharePost(t *testing.T) {
	storeMod := bundleESM(t, "src/share/store.js")
	worker := builtWorker(t)
	script := fakeIDBShim + `
import { readShare, formatShareForComposer, summarizeShare } from ` + jsString("file://"+storeMod) + `;

const ORIGIN = "https://panel.example";
const idb = makeFakeIDB();
Object.defineProperty(globalThis, "indexedDB", { value: idb, configurable: true });

const handlers = {};
const self = {
    location: { origin: ORIGIN },
    addEventListener: (type, fn) => { (handlers[type] ||= []).push(fn); },
    clients: { claim: async () => {}, matchAll: async () => [] },
    skipWaiting: () => {},
};
const caches = {
    open: async () => ({ match: async () => undefined, put: async () => {}, addAll: async () => {} }),
    keys: async () => [],
    delete: async () => true,
};
const fetch = async () => new Response("net");
new Function("self", "caches", "fetch", ` + jsString(worker) + `)(self, caches, fetch);

const dispatch = (req) => {
    let answer = null;
    for (const fn of handlers.fetch || []) {
        fn({ request: req, respondWith: (p) => { answer = p; }, waitUntil: () => {} });
    }
    return answer;
};

// 1. Ordinary multipart POST /share with duplicate link inside text and two pictures.
const form1 = new FormData();
form1.set("title", "Report");
form1.set("text", "See https://example.com/a for details");
form1.set("url", "https://example.com/a");
form1.append("files", new File([new Uint8Array([1, 2, 3])], "one.png", { type: "image/png" }));
form1.append("files", new File([new Uint8Array([4, 5])], "two.jpg", { type: "image/jpeg" }));
const res1Promise = dispatch(new Request(ORIGIN + "/share", { method: "POST", body: form1 }));
const res1 = res1Promise ? await res1Promise : null;

// 2. Put worker into RELEASE handover window and verify POST /share is still intercepted while GET passes through.
for (const fn of handlers.message || []) {
    fn({ data: { type: "RELEASE" }, ports: [{ postMessage: () => {} }], waitUntil: () => {} });
}
const getDuringRelease = dispatch(new Request(ORIGIN + "/api/host", { method: "GET" }));
const form2 = new FormData();
form2.set("text", "https://example.com/during-release");
const res2Promise = dispatch(new Request(ORIGIN + "/share", { method: "POST", body: form2 }));
const res2 = res2Promise ? await res2Promise : null;

// 3. Cross-origin POST /share and POST /api/actions must pass through untouched.
const crossOrigin = dispatch(new Request("https://evil.example/share", { method: "POST", body: new FormData() }));
const otherPost = dispatch(new Request(ORIGIN + "/api/actions", { method: "POST", body: "{}" }));

// 4. Failing POST /share (bad formData or failing IndexedDB) redirects with ?share=failed.
const badFormReq = new Request(ORIGIN + "/share", { method: "POST", headers: { "Content-Type": "text/plain" }, body: "not-multipart" });
const resFailForm = await dispatch(badFormReq);
const savedIDB = globalThis.indexedDB;
Object.defineProperty(globalThis, "indexedDB", { value: { open() { const req = { error: new Error("quota"), onerror: null }; queueMicrotask(() => req.onerror && req.onerror()); return req; } }, configurable: true });
const formFail = new FormData();
formFail.set("text", "will fail");
const resFailIDB = await dispatch(new Request(ORIGIN + "/share", { method: "POST", body: formFail }));
Object.defineProperty(globalThis, "indexedDB", { value: savedIDB, configurable: true });

const bundle = await readShare({ idb });
const formatted = formatShareForComposer(bundle);

process.stdout.write(JSON.stringify({
    status1: res1 ? res1.status : 0,
    loc1: res1 ? res1.headers.get("Location") : "",
    getDuringRelease: Boolean(getDuringRelease),
    status2: res2 ? res2.status : 0,
    loc2: res2 ? res2.headers.get("Location") : "",
    crossOrigin: Boolean(crossOrigin),
    otherPost: Boolean(otherPost),
    failFormStatus: resFailForm ? resFailForm.status : 0,
    failFormLoc: resFailForm ? resFailForm.headers.get("Location") : "",
    failIDBStatus: resFailIDB ? resFailIDB.status : 0,
    failIDBLoc: resFailIDB ? resFailIDB.headers.get("Location") : "",
    summary: summarizeShare(bundle),
    text: formatted.text,
    urlMatches: (formatted.text.match(/https:\/\/example\.com\/a/g) || []).length,
    fileNames: formatted.files.map((f) => f.name),
    entriesCount: bundle.entries.length,
}));
`
	var got struct {
		Status1          int      `json:"status1"`
		Loc1             string   `json:"loc1"`
		GetDuringRelease bool     `json:"getDuringRelease"`
		Status2          int      `json:"status2"`
		Loc2             string   `json:"loc2"`
		CrossOrigin      bool     `json:"crossOrigin"`
		OtherPost        bool     `json:"otherPost"`
		FailFormStatus   int      `json:"failFormStatus"`
		FailFormLoc      string   `json:"failFormLoc"`
		FailIDBStatus    int      `json:"failIDBStatus"`
		FailIDBLoc       string   `json:"failIDBLoc"`
		Summary          string   `json:"summary"`
		Text             string   `json:"text"`
		URLMatches       int      `json:"urlMatches"`
		FileNames        []string `json:"fileNames"`
		EntriesCount     int      `json:"entriesCount"`
	}
	runNodeJSON(t, script, &got)
	if got.Status1 != 303 || got.Loc1 != "/app" {
		t.Errorf("share POST = %d %q, want 303 /app", got.Status1, got.Loc1)
	}
	if got.GetDuringRelease {
		t.Error("GET /api/host was intercepted during RELEASE window")
	}
	if got.Status2 != 303 || got.Loc2 != "/app" {
		t.Errorf("share POST during RELEASE = %d %q, want 303 /app", got.Status2, got.Loc2)
	}
	if got.CrossOrigin || got.OtherPost {
		t.Errorf("unexpected interception: crossOrigin=%v otherPost=%v", got.CrossOrigin, got.OtherPost)
	}
	if got.FailFormStatus != 303 || got.FailFormLoc != "/app?share=failed" {
		t.Errorf("share POST form error = %d %q, want 303 /app?share=failed", got.FailFormStatus, got.FailFormLoc)
	}
	if got.FailIDBStatus != 303 || got.FailIDBLoc != "/app?share=failed" {
		t.Errorf("share POST IDB error = %d %q, want 303 /app?share=failed", got.FailIDBStatus, got.FailIDBLoc)
	}
	if got.URLMatches != 1 {
		t.Errorf("URL appeared %d times in formatted text %q, want 1", got.URLMatches, got.Text)
	}
	if got.EntriesCount != 2 || got.Summary != "2 links, text, 2 pictures" {
		t.Errorf("entries=%d summary=%q, want 2 and '2 links, text, 2 pictures'", got.EntriesCount, got.Summary)
	}
	if strings.Join(got.FileNames, ",") != "one.png,two.jpg" {
		t.Errorf("files = %v, want [one.png two.jpg]", got.FileNames)
	}
}

func TestShareStoreAndHashParsing(t *testing.T) {
	storeMod := bundleESM(t, "src/share/store.js")
	pageMod := bundleESM(t, "src/sharepage.js")
	script := fakeIDBShim + `
import {
    SHARE_TEXT_MAX, SHARE_TTL_MS, addShare, readShare, removeShare,
    parseShareHash, formatShareForComposer, summarizeShare, bookmarkletURL,
} from ` + jsString("file://"+storeMod) + `;
import { runSharePage } from ` + jsString("file://"+pageMod) + `;

const idb = makeFakeIDB();
const t0 = 1_000_000_000;

// Add first item, append second item, verify both survive reload (fresh readShare call).
await addShare({ url: "https://example.com/1", title: "One" }, { now: t0, idb });
await addShare({ files: [new File([new Uint8Array([9])], "a.png", { type: "image/png" }), new File([new Uint8Array([8])], "b.webp", { type: "image/webp" })] }, { now: t0 + 1000, idb });
const merged = await readShare({ now: t0 + 2000, idb });
const summary = summarizeShare(merged);

// Remove only consumed IDs after a newer concurrent share arrives.
await addShare({ text: "late arrival" }, { now: t0 + 3000, idb });
await removeShare(merged.ids, { idb });
const afterPartialConsume = await readShare({ now: t0 + 4000, idb });

// TTL expiry drops items older than 24 hours.
const expired = await readShare({ now: t0 + 3000 + SHARE_TTL_MS, idb });

// Hash parsing: XSS stays plain text, >64KB clipped cleanly, bad URL dropped, file:// decoded.
const huge = "x".repeat(SHARE_TEXT_MAX + 500);
const xss = '<img src=x onerror="window.__xss=1">';
const parsedXSS = parseShareHash("#" + new URLSearchParams({ text: xss, url: "javascript:alert(1)" }).toString());
const parsedHuge = parseShareHash("#" + new URLSearchParams({ text: huge }).toString());
const parsedPaths = parseShareHash("#" + new URLSearchParams([
    ["path", "file:///tmp/my%20file.txt"],
    ["path", "file:///tmp/second.log"],
    ["path", "file://evil.example/etc/passwd"],
    ["path", "relative/path.txt"],
    ["path", "file:///tmp/my%20file.txt"],
]).toString());
const localFmt = formatShareForComposer({ entries: [], files: [], paths: parsedPaths.paths }, { allowPaths: true });
const remoteFmt = formatShareForComposer({ entries: [], files: [], paths: parsedPaths.paths }, { allowPaths: false });

// runSharePage stores fragment and navigates to /app; storage error writes textContent (no innerHTML).
let went = "";
let htmlWrites = 0;
const pageOK = await runSharePage({
    hash: "#" + new URLSearchParams({ text: xss }).toString(),
    save: (item) => addShare(item, { now: t0 + 5000, idb }),
    go: (u) => { went = u; },
    statusEl: null,
});
const appended = [];
const fakeStatus = {
    textContent: "",
    set innerHTML(_v) { htmlWrites += 1; },
    ownerDocument: { createElement: (tag) => ({ tag, href: "", textContent: "" }) },
    parentNode: { appendChild: (el) => appended.push(el) },
};
let wentErr = "";
const pageErr = await runSharePage({
    hash: "#text=" + encodeURIComponent(xss),
    save: async () => { throw new Error("quota"); },
    go: (u) => { wentErr = u; },
    statusEl: fakeStatus,
});

let defaultReplaced = "";
let defaultHref = "";
globalThis.location = {
    hash: "",
    get href() { return defaultHref; },
    set href(v) { defaultHref = v; },
    replace(v) { defaultReplaced = v; },
};
await runSharePage({ hash: "", save: async () => {}, statusEl: null });

const bm = decodeURIComponent(bookmarkletURL("https://panel.example").slice("javascript:".length));

process.stdout.write(JSON.stringify({
    summary,
    mergedCount: merged.entries.length,
    afterPartialText: afterPartialConsume ? afterPartialConsume.entries.map((e) => e.text) : [],
    expiredIsNull: expired === null,
    parsedXSS,
    hugeBytes: new TextEncoder().encode(parsedHuge.text).byteLength,
    hugeLimit: SHARE_TEXT_MAX,
    decodedPaths: parsedPaths.paths,
    localPlace: localFmt.place,
    localText: localFmt.text,
    remotePlace: remoteFmt.place,
    remoteRejected: remoteFmt.rejectedPaths,
    pageOKRedirect: went,
    pageOKSaved: pageOK.saved,
    pageErrRedirect: wentErr,
    pageErrText: fakeStatus.textContent,
    htmlWrites,
    appendedHref: appended[0] ? appended[0].href : "",
    defaultReplaced,
    defaultHref,
    bm,
}));
`
	var got struct {
		Summary          string   `json:"summary"`
		MergedCount      int      `json:"mergedCount"`
		AfterPartialText []string `json:"afterPartialText"`
		ExpiredIsNull    bool     `json:"expiredIsNull"`
		ParsedXSS        struct {
			Text string `json:"text"`
			URL  string `json:"url"`
		} `json:"parsedXSS"`
		HugeBytes    int      `json:"hugeBytes"`
		HugeLimit    int      `json:"hugeLimit"`
		DecodedPaths []string `json:"decodedPaths"`
		LocalPlace   *struct {
			Kind string `json:"kind"`
			Path string `json:"path"`
		} `json:"localPlace"`
		LocalText       string   `json:"localText"`
		RemotePlace     any      `json:"remotePlace"`
		RemoteRejected  []string `json:"remoteRejected"`
		PageOKRedirect  string   `json:"pageOKRedirect"`
		PageOKSaved     bool     `json:"pageOKSaved"`
		PageErrRedirect string   `json:"pageErrRedirect"`
		PageErrText     string   `json:"pageErrText"`
		HTMLWrites      int      `json:"htmlWrites"`
		AppendedHref    string   `json:"appendedHref"`
		DefaultReplaced string   `json:"defaultReplaced"`
		DefaultHref     string   `json:"defaultHref"`
		BM              string   `json:"bm"`
	}
	runNodeJSON(t, script, &got)

	if got.Summary != "link, 2 pictures" {
		t.Errorf("summary = %q, want 'link, 2 pictures'", got.Summary)
	}
	if strings.Join(got.AfterPartialText, ",") != "late arrival" {
		t.Errorf("consume removed concurrent share: %v", got.AfterPartialText)
	}
	if !got.ExpiredIsNull {
		t.Error("share did not expire after 24h TTL")
	}
	if got.ParsedXSS.URL != "" || got.ParsedXSS.Text != `<img src=x onerror="window.__xss=1">` {
		t.Errorf("unexpected XSS parse result: %+v", got.ParsedXSS)
	}
	if got.HugeBytes != got.HugeLimit {
		t.Errorf("huge text bytes = %d, want %d", got.HugeBytes, got.HugeLimit)
	}
	if strings.Join(got.DecodedPaths, "|") != "/tmp/my file.txt|/tmp/second.log" {
		t.Errorf("decoded paths = %v", got.DecodedPaths)
	}
	if got.LocalPlace == nil || got.LocalPlace.Kind != "file" || got.LocalPlace.Path != "/tmp/my file.txt" || got.LocalText != "/tmp/second.log" {
		t.Errorf("local path format wrong: place=%+v text=%q", got.LocalPlace, got.LocalText)
	}
	if got.RemotePlace != nil || strings.Join(got.RemoteRejected, "|") != "/tmp/my file.txt|/tmp/second.log" {
		t.Errorf("remote path format wrong: place=%v rejected=%v", got.RemotePlace, got.RemoteRejected)
	}
	if !got.PageOKSaved || got.PageOKRedirect != "/app" {
		t.Errorf("runSharePage OK: saved=%v went=%q", got.PageOKSaved, got.PageOKRedirect)
	}
	if got.PageErrRedirect != "" || got.HTMLWrites != 0 || got.AppendedHref != "/app" || !strings.Contains(got.PageErrText, "quota") {
		t.Errorf("runSharePage error handling wrong: went=%q htmlWrites=%d href=%q text=%q", got.PageErrRedirect, got.HTMLWrites, got.AppendedHref, got.PageErrText)
	}
	if got.DefaultReplaced != "/app" || got.DefaultHref != "" {
		t.Errorf("runSharePage must redirect with location.replace('/app') so Back never re-shares: replace=%q href=%q", got.DefaultReplaced, got.DefaultHref)
	}
	if !strings.Contains(got.BM, "https://panel.example/share#") || strings.Contains(got.BM, "/share?") {
		t.Errorf("bookmarklet must use /share# fragment, got: %s", got.BM)
	}
}

func TestManifestShareTargetAndFileHandlers(t *testing.T) {
	raw, err := os.ReadFile(webPath("manifest.webmanifest"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		LaunchHandler struct {
			ClientMode []string `json:"client_mode"`
		} `json:"launch_handler"`
		ShareTarget struct {
			Action  string `json:"action"`
			Method  string `json:"method"`
			Enctype string `json:"enctype"`
			Params  struct {
				Title string `json:"title"`
				Text  string `json:"text"`
				URL   string `json:"url"`
				Files []struct {
					Name   string   `json:"name"`
					Accept []string `json:"accept"`
				} `json:"files"`
			} `json:"params"`
		} `json:"share_target"`
		FileHandlers []struct {
			Action string              `json:"action"`
			Name   string              `json:"name"`
			Accept map[string][]string `json:"accept"`
		} `json:"file_handlers"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("manifest.webmanifest failed to parse: %v", err)
	}
	if m.ShareTarget.Action != "/share" || m.ShareTarget.Method != "POST" || m.ShareTarget.Enctype != "multipart/form-data" {
		t.Errorf("invalid share_target: %+v", m.ShareTarget)
	}
	if m.ShareTarget.Params.Title == "" || m.ShareTarget.Params.Text == "" || m.ShareTarget.Params.URL == "" {
		t.Errorf("share_target missing text params: %+v", m.ShareTarget.Params)
	}
	if len(m.ShareTarget.Params.Files) != 1 || m.ShareTarget.Params.Files[0].Name != "files" {
		t.Errorf("share_target files wrong: %+v", m.ShareTarget.Params.Files)
	}
	if len(m.FileHandlers) != 1 || m.FileHandlers[0].Action != "/app" {
		t.Fatalf("file_handlers wrong: %+v", m.FileHandlers)
	}
	extCount := 0
	for mime, exts := range m.FileHandlers[0].Accept {
		if !strings.Contains(mime, "/") || mime == "*/*" {
			t.Errorf("invalid file_handlers mime %q", mime)
		}
		for _, ext := range exts {
			if !strings.HasPrefix(ext, ".") || ext == ".*" {
				t.Errorf("invalid file_handlers extension %q for %s", ext, mime)
			}
			extCount++
		}
	}
	if extCount == 0 || extCount > 300 {
		t.Errorf("file_handlers extension count = %d, want 1..300", extCount)
	}
	if len(m.LaunchHandler.ClientMode) == 0 || m.LaunchHandler.ClientMode[0] != "navigate-existing" {
		t.Errorf("launch_handler client_mode = %v, want navigate-existing first", m.LaunchHandler.ClientMode)
	}
	for _, mode := range m.LaunchHandler.ClientMode {
		// Chromium drops share_target POST bodies when focus-existing skips navigation.
		if mode == "focus-existing" {
			t.Errorf("launch_handler must not include focus-existing: %v", m.LaunchHandler.ClientMode)
		}
	}
}

func TestDolphinDesktopEntryExecutesSafely(t *testing.T) {
	desktopPath, err := filepath.Abs(filepath.Join("..", "..", "deploy", "share-to-aacpanel.desktop"))
	if err != nil {
		t.Fatal(err)
	}
	if validator, err := exec.LookPath("desktop-file-validate"); err == nil {
		out, err := exec.Command(validator, desktopPath).CombinedOutput()
		if err != nil {
			// desktop-file-validate enforces Type=Application schema even on valid KDE6
			// Type=Service menus (missing Name / Actions on Service); fail on any other issue.
			for _, line := range strings.Split(string(out), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				if strings.Contains(line, `required key "Name" in group "Desktop Entry"`) ||
					strings.Contains(line, `only valid for type "Application"`) {
					continue
				}
				t.Errorf("desktop-file-validate: %s", line)
			}
		}
	} else {
		t.Log("desktop-file-validate not installed; skipping syntax validation")
	}
	kread, err := exec.LookPath("kreadconfig6")
	if err != nil {
		t.Skip("kreadconfig6 not installed: cannot verify KDE KConfig parsing")
	}
	rawExec, err := exec.Command(kread, "--file", desktopPath, "--group", "Desktop Action ShareToAacpanel", "--key", "Exec").Output()
	if err != nil {
		t.Fatalf("kreadconfig6 failed: %v", err)
	}
	execLine := strings.TrimSpace(string(rawExec))
	if execLine == "" {
		t.Fatal("kreadconfig6 returned empty Exec")
	}
	tokens := splitDesktopExec(t, execLine)
	file1 := "/tmp/dir with space/\u043e\u0442\u0447\u0451\u0442 'q' \"dq\" #1 %20.txt"
	file2 := "/tmp/second#file%.log"
	uri1 := "file://" + escapeFileURIPath(file1)
	uri2 := "file://" + escapeFileURIPath(file2)
	var argv []string
	for _, tok := range tokens {
		if tok == "%U" {
			argv = append(argv, uri1, uri2)
		} else {
			argv = append(argv, tok)
		}
	}
	binDir := t.TempDir()
	outFile := filepath.Join(binDir, "opened.txt")
	fakeOpen := filepath.Join(binDir, "xdg-open")
	script := "#!/bin/sh\nprintf '%s' \"$1\" > '" + outFile + "'\n"
	if err := os.WriteFile(fakeOpen, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "PATH="+binDir+":"+os.Getenv("PATH"), "AACPANEL_URL=https://panel.test")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Exec from kreadconfig6 failed: %v\nexec=%s\nout=%s", err, execLine, out)
	}
	gotRaw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("fake xdg-open was not called: %v", err)
	}
	gotURL := string(gotRaw)
	if !strings.HasPrefix(gotURL, "https://panel.test/share#") {
		t.Fatalf("xdg-open got %q, want prefix https://panel.test/share#", gotURL)
	}
	storeMod := bundleESM(t, "src/share/store.js")
	var parsed struct {
		Paths []string `json:"paths"`
	}
	runNodeJSON(t, `import { parseShareHash } from `+jsString("file://"+storeMod)+`;
process.stdout.write(JSON.stringify(parseShareHash(`+jsString("#"+strings.TrimPrefix(gotURL, "https://panel.test/share#"))+`) || { paths: [] }));`, &parsed)
	if len(parsed.Paths) != 2 || parsed.Paths[0] != file1 || parsed.Paths[1] != file2 {
		t.Errorf("decoded paths = %q, want [%q %q] (raw URL: %q)", parsed.Paths, file1, file2, gotURL)
	}
}

func splitDesktopExec(t *testing.T, line string) []string {
	t.Helper()
	var args []string
	var cur strings.Builder
	inToken := false
	inQuote := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inQuote {
			if c == '"' {
				inQuote = false
			} else if c == '\\' && i+1 < len(line) {
				i++
				cur.WriteByte(line[i])
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		switch c {
		case ' ', '\t':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case '"':
			inToken = true
			inQuote = true
		default:
			inToken = true
			cur.WriteByte(c)
		}
	}
	if inQuote {
		t.Fatalf("unterminated quote in Exec: %s", line)
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

func escapeFileURIPath(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '/' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			const hex = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

func TestIntakePartialAndDefault(t *testing.T) {
	toolsMod := bundleESM(t, "src/screens/chat/tools.js")
	script := `
globalThis.FileReader = class {
    readAsDataURL(blob) {
        blob.arrayBuffer().then((buf) => {
            this.result = "data:application/octet-stream;base64," + Buffer.from(buf).toString("base64");
            if (this.onload) this.onload();
        }).catch((err) => { if (this.onerror) this.onerror(err); });
    }
};
import { intake } from ` + jsString("file://"+toolsMod) + `;

const big = new File([new Uint8Array(1)], "huge.bin", { type: "application/octet-stream" });
Object.defineProperty(big, "size", { value: 33 * 1024 * 1024 });
const small = new File(["hello"], "small.txt", { type: "text/plain" });

const partialToasts = [];
const partialGot = await intake([big, small], [], (title, sub) => partialToasts.push(title + " | " + sub), undefined, { partial: true });

const defaultToasts = [];
const defaultGot = await intake([big, small], [], (title, sub) => defaultToasts.push(title + " | " + sub));

process.stdout.write(JSON.stringify({
    partialNames: partialGot ? partialGot.map((f) => f.name) : null,
    partialToasts,
    defaultIsNull: defaultGot === null,
    defaultToasts,
}));
`
	var got struct {
		PartialNames  []string `json:"partialNames"`
		PartialToasts []string `json:"partialToasts"`
		DefaultIsNull bool     `json:"defaultIsNull"`
		DefaultToasts []string `json:"defaultToasts"`
	}
	runNodeJSON(t, script, &got)
	if strings.Join(got.PartialNames, ",") != "small.txt" {
		t.Errorf("partial intake returned %v, want [small.txt]", got.PartialNames)
	}
	if len(got.PartialToasts) != 1 || !strings.Contains(got.PartialToasts[0], "huge.bin") || !strings.Contains(got.PartialToasts[0], "33.0 MB") || !strings.Contains(got.PartialToasts[0], "32.0 MB") {
		t.Errorf("partial toast missing file name/size/ceiling: %v", got.PartialToasts)
	}
	if !got.DefaultIsNull {
		t.Error("default intake must still reject the whole pack on an oversized file")
	}
}

func TestShareInBrowser(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		wide bool
		run  func(*testing.T, string, any)
	}{
		{"phone", false, runFixture},
		{"desktop", true, runWideFixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got struct {
				Error                   string `json:"error"`
				XSSExecuted             bool   `json:"xssExecuted"`
				HugeClipped             bool   `json:"hugeClipped"`
				PathDecoded             bool   `json:"pathDecoded"`
				ExpiredDropped          bool   `json:"expiredDropped"`
				MergedTwoPictures       bool   `json:"mergedTwoPictures"`
				BannerOverList          bool   `json:"bannerOverList"`
				SessionsListShown       bool   `json:"sessionsListShown"`
				DraftAppended           bool   `json:"draftAppended"`
				AttachmentsMerged       bool   `json:"attachmentsMerged"`
				NoAutoSend              bool   `json:"noAutoSend"`
				BannerGoneAfterAccept   bool   `json:"bannerGoneAfterAccept"`
				DismissCleared          bool   `json:"dismissCleared"`
				OpenChatProtected       bool   `json:"openChatProtected"`
				LaunchErrorToast        bool   `json:"launchErrorToast"`
				FailedQueryToast        bool   `json:"failedQueryToast"`
				ClosedWaits             bool   `json:"closedWaits"`
				ClosedLandedAfterResume bool   `json:"closedLandedAfterResume"`
				AskWaits                bool   `json:"askWaits"`
				TerminalUnlocked        bool   `json:"terminalUnlocked"`
				AskLandedAfterAnswer    bool   `json:"askLandedAfterAnswer"`
				AskDiag                 any    `json:"askDiag"`
				RemoteRefusedPath       bool   `json:"remoteRefusedPath"`
				RefusedAgain            bool   `json:"refusedAgain"`
				LeftIsNotPicked         bool   `json:"leftIsNotPicked"`
				RemoteDeskListBanner    bool   `json:"remoteDeskListBanner"`
				RemoteRecoveryAttached  bool   `json:"remoteRecoveryAttached"`
				NoFileExecRefused       bool   `json:"noFileExecRefused"`
				LaunchQueueShown        bool   `json:"launchQueueShown"`
				PartialIntakeOK         bool   `json:"partialIntakeOK"`
				FileOpenAccepts         bool   `json:"fileOpenAccepts"`
				FileOpenDropAttached    bool   `json:"fileOpenDropAttached"`
				DragOverlayShown        bool   `json:"dragOverlayShown"`
				DropAttached            bool   `json:"dropAttached"`
				TextareaTextNative      bool   `json:"textareaTextNative"`
				TextareaFileAttached    bool   `json:"textareaFileAttached"`
				OutsideTextAppended     bool   `json:"outsideTextAppended"`
				MissDropPrevented       bool   `json:"missDropPrevented"`
				SettingsHasCard         bool   `json:"settingsHasCard"`
				SettingsBookmarkletOK   bool   `json:"settingsBookmarkletOK"`
				SettingsInstallBtn      bool   `json:"settingsInstallBtn"`
			}
			tc.run(t, "share.html", &got)
			if got.Error != "" {
				t.Fatalf("fixture error: %s", got.Error)
			}
			if got.XSSExecuted || !got.HugeClipped || !got.PathDecoded {
				t.Errorf("/share page checks failed: xss=%v huge=%v path=%v", got.XSSExecuted, got.HugeClipped, got.PathDecoded)
			}
			if !got.ExpiredDropped || !got.MergedTwoPictures {
				t.Errorf("store checks failed: expired=%v merged=%v", got.ExpiredDropped, got.MergedTwoPictures)
			}
			if !got.BannerOverList || !got.SessionsListShown {
				t.Errorf("banner/list checks failed: banner=%v list=%v", got.BannerOverList, got.SessionsListShown)
			}
			if !got.DraftAppended || !got.AttachmentsMerged || !got.NoAutoSend || !got.BannerGoneAfterAccept {
				t.Errorf("accept checks failed: draft=%v atts=%v noSend=%v cleared=%v",
					got.DraftAppended, got.AttachmentsMerged, got.NoAutoSend, got.BannerGoneAfterAccept)
			}
			if !got.DismissCleared {
				t.Error("dismiss button did not clear inbox and banner")
			}
			if !got.OpenChatProtected {
				t.Error("new share arriving while a conversation was open was silently swallowed instead of showing the sessions list with banner")
			}
			if !got.LaunchErrorToast || !got.FailedQueryToast {
				t.Errorf("share error feedback failed: launchError=%v failedQuery=%v", got.LaunchErrorToast, got.FailedQueryToast)
			}
			if !got.ClosedWaits || !got.ClosedLandedAfterResume {
				t.Errorf("closed session flow failed: waits=%v landed=%v", got.ClosedWaits, got.ClosedLandedAfterResume)
			}
			if !got.AskWaits || !got.TerminalUnlocked || !got.AskLandedAfterAnswer {
				t.Errorf("ask/terminal session flow failed: waits=%v term=%v landed=%v diag=%+v", got.AskWaits, got.TerminalUnlocked, got.AskLandedAfterAnswer, got.AskDiag)
			}
			if !got.RefusedAgain {
				t.Error("a session that refused the share, pressed again, hides it without taking it")
			}
			if !got.LeftIsNotPicked {
				t.Error("a session left without taking the share stayed picked: a conversation opened by a notification took it")
			}
			if !got.RemoteRefusedPath || (tc.wide && !got.RemoteDeskListBanner) || !got.RemoteRecoveryAttached {
				t.Errorf("remote path refusal failed: refused=%v deskList=%v recovery=%v",
					got.RemoteRefusedPath, got.RemoteDeskListBanner, got.RemoteRecoveryAttached)
			}
			if !got.NoFileExecRefused {
				t.Error("missing session.file refusal did not keep banner visible with Pick another session")
			}
			if !got.LaunchQueueShown || !got.PartialIntakeOK {
				t.Errorf("launchQueue/partial failed: launch=%v partial=%v", got.LaunchQueueShown, got.PartialIntakeOK)
			}
			if tc.wide && (!got.FileOpenAccepts || !got.FileOpenDropAttached) {
				t.Errorf("desktop file-open viewer checks failed: accept=%v drop=%v", got.FileOpenAccepts, got.FileOpenDropAttached)
			}
			if tc.wide && (!got.DragOverlayShown || !got.DropAttached || !got.TextareaTextNative || !got.TextareaFileAttached || !got.OutsideTextAppended || !got.MissDropPrevented) {
				t.Errorf("desktop drag-and-drop failed: overlay=%v attached=%v taText=%v taFile=%v outText=%v miss=%v",
					got.DragOverlayShown, got.DropAttached, got.TextareaTextNative, got.TextareaFileAttached, got.OutsideTextAppended, got.MissDropPrevented)
			}
			if !got.SettingsHasCard || !got.SettingsBookmarkletOK || !got.SettingsInstallBtn {
				t.Errorf("settings share card failed: card=%v bm=%v install=%v",
					got.SettingsHasCard, got.SettingsBookmarkletOK, got.SettingsInstallBtn)
			}
		})
	}
}
