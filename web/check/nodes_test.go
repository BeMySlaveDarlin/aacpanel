package check

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	esbuild "github.com/evanw/esbuild/pkg/api"

	"aacpanel/internal/webbuild"
)

func runNodesScript(t *testing.T, script string, input any) []byte {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	root, err := webbuild.FindRoot(".")
	if err != nil {
		t.Fatalf("repository root: %v", err)
	}
	alias, err := webbuild.Aliases(root)
	if err != nil {
		t.Fatalf("aliases: %v", err)
	}
	nodesEntry, err := filepath.Abs(filepath.Join(webDir, "src", "nodes.js"))
	if err != nil {
		t.Fatal(err)
	}
	kindsEntry, err := filepath.Abs(filepath.Join(webDir, "src", "screens", "chat", "kinds.js"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	seam := filepath.Join(dir, "entry.mjs")
	code := "export * from " + jsString(nodesEntry) + ";\n" +
		"export { filePageURL } from " + jsString(kindsEntry) + ";\n"
	if err := os.WriteFile(seam, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	built := esbuild.Build(esbuild.BuildOptions{
		EntryPoints: []string{seam},
		Bundle:      true,
		Format:      esbuild.FormatESModule,
		Platform:    esbuild.PlatformNeutral,
		Alias:       alias,
		Write:       false,
	})
	if len(built.Errors) > 0 {
		t.Fatalf("nodes bundle failed: %v", built.Errors[0].Text)
	}
	bundle := filepath.Join(dir, "nodes.mjs")
	if err := os.WriteFile(bundle, built.OutputFiles[0].Contents, 0o600); err != nil {
		t.Fatal(err)
	}
	full := "import { readFileSync } from \"node:fs\";\n" +
		"import * as N from " + jsString("file://"+bundle) + ";\n" +
		script
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--input-type=module", "-e", full)
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node: %v\n%s", err, stderr)
	}
	return out
}

func TestNodeKeyParsing(t *testing.T) {
	nodes := []map[string]any{
		{"id": 2, "name": "mini", "address": "https://mini.example"},
		{"id": 12, "name": "lab", "address": "https://lab.example"},
	}
	cases := []struct {
		Key    string `json:"key"`
		OK     bool   `json:"ok"`
		NodeID int    `json:"nodeID"`
		Local  string `json:"local"`
	}{
		{"2~pic", true, 2, "pic"},
		{"12~api~v2", true, 12, "api~v2"},
		{"99~pic", false, 0, "99~pic"},
		{"0~pic", false, 0, "0~pic"},
		{"02~pic", false, 0, "02~pic"},
		{"2~", false, 0, "2~"},
		{"~pic", false, 0, "~pic"},
		{"pic", false, 0, "pic"},
		{"-2~pic", false, 0, "-2~pic"},
	}
	script := `
const { nodes, cases } = JSON.parse(readFileSync(0, "utf8"));
const out = cases.map((c) => {
    const p = N.parseKey(c.key, nodes);
    return { ok: Boolean(p), nodeID: p ? p.nodeId : 0, local: N.stripKey(c.key, nodes) };
});
process.stdout.write(JSON.stringify(out));
`
	raw := runNodesScript(t, script, map[string]any{"nodes": nodes, "cases": cases})
	var got []struct {
		OK     bool   `json:"ok"`
		NodeID int    `json:"nodeID"`
		Local  string `json:"local"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		if got[i].OK != c.OK || got[i].NodeID != c.NodeID || got[i].Local != c.Local {
			t.Errorf("key %q: got %+v, want ok=%v nodeID=%d local=%q", c.Key, got[i], c.OK, c.NodeID, c.Local)
		}
	}
}

func TestNodeURLRewriting(t *testing.T) {
	nodes := []map[string]any{
		{
			"id":      2,
			"name":    "mini",
			"address": "https://mini.example",
			"capabilities": map[string]any{
				"routes": []string{
					"GET /peer/v1/chat",
					"GET /peer/v1/chat/stream",
					"GET /peer/v1/chat/file/download",
					"GET /peer/v1/chat/file/page",
					"GET /peer/v1/sessions/archive",
					"GET /peer/v1/session/models",
					"GET /peer/v1/session/commands",
					"GET /peer/v1/session/intent",
					"GET /peer/v1/session/permission",
				},
			},
		},
		{"id": 3, "name": "box", "address": "https://box.example", "capabilities": map[string]any{"routes": []string{"GET /peer/v1/chat"}}},
	}
	cases := []struct {
		URL     string `json:"url"`
		Want    string `json:"want"`
		WantErr string `json:"wantErr"`
	}{
		{"/api/chat?session=2~pic&limit=40", "/api/n/2/chat?session=pic&limit=40", ""},
		{"/api/chat/stream?session=2~pic&after=5", "/api/n/2/chat/stream?session=pic&after=5", ""},
		{"/api/session/models?name=2~pic", "/api/n/2/session/models?name=pic", ""},
		{"/api/sessions/archive?contour=2~1&profile=2~personal", "/api/n/2/sessions/archive?contour=1&profile=personal", ""},
		{"/api/sessions/archive?project=2~7", "/api/n/2/sessions/archive?project=7", ""},
		{"/api/chat/file/download?session=2~pic&path=a.pdf&inline=1", "/api/n/2/chat/file/download?session=pic&path=a.pdf&inline=1", ""},
		{"/api/chat?session=99~pic&limit=40", "/api/chat?session=99~pic&limit=40", ""},
		{"/api/n/2/chat?session=2~pic", "/api/n/2/chat?session=2~pic", ""},
		{"/api/session/status?name=2~pic", "", "Open mini to do this"},
		{"/api/session/mcp?name=2~pic", "", "Open mini to do this"},
		{"/api/session/window?name=2~pic", "", "Open mini to do this"},
		{"/api/chat/search?session=2~pic&q=hi", "", "Open mini to do this"},
		{"/api/chat?session=2~pic&profile=3~work", "", "Mixed machines"},
	}
	script := `
const { nodes, cases } = JSON.parse(readFileSync(0, "utf8"));
const out = cases.map((c) => {
    try {
        return { url: N.nodeURL(c.url, nodes), err: "" };
    } catch (e) {
        return { url: "", err: String(e.message || e) };
    }
});
const page = N.filePageURL("/api/n/2/chat/file/download?session=pic&path=a.html&inline=1");
const localPage = N.filePageURL("/api/chat/file/download?session=2~pic&path=a.html&inline=1");
N.setNodes(nodes);
const boundPage = N.filePageURL("/api/chat/file/download?session=2~pic&path=a.html&inline=1");
process.stdout.write(JSON.stringify({ out, page, localPage, boundPage }));
`
	raw := runNodesScript(t, script, map[string]any{"nodes": nodes, "cases": cases})
	var got struct {
		Out []struct {
			URL string `json:"url"`
			Err string `json:"err"`
		} `json:"out"`
		Page      string `json:"page"`
		LocalPage string `json:"localPage"`
		BoundPage string `json:"boundPage"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		if c.WantErr != "" {
			if !strings.Contains(got.Out[i].Err, c.WantErr) {
				t.Errorf("%s: got %+v, want error containing %q", c.URL, got.Out[i], c.WantErr)
			}
			continue
		}
		if got.Out[i].Err != "" || got.Out[i].URL != c.Want {
			t.Errorf("%s: got %+v, want %q", c.URL, got.Out[i], c.Want)
		}
	}
	if got.Page != "/api/n/2/chat/file/page?session=pic&path=a.html" {
		t.Errorf("filePageURL remote got %q", got.Page)
	}
	if got.BoundPage != "/api/n/2/chat/file/page?session=pic&path=a.html" {
		t.Errorf("filePageURL local with remote key got %q", got.BoundPage)
	}
}

func TestNodeSnapshotAndArchiveAdaptation(t *testing.T) {
	script := `
const node = { id: 2, name: "mini", address: "https://mini.example", capabilities: { actions: ["session.send"] } };
const raw = {
    at: 1700000000,
    hostName: "mini-host",
    agents: ["claude", "codex"],
    profileMap: [
        { id: 1, profile: "personal", default: true, groups: [{ name: "Core", projects: [{ id: 7, name: "App", session: "app" }] }] },
        { id: 2, profile: "work", groups: [] },
    ],
    sessions: [
        { session: "pic", sessionId: "r-1", cwd: "/opt/local/match", home: "/home/x", path: "/secret", contour: 1, profile: "personal", parent: { session: "lead" }, project: { id: 7, name: "App", session: "app", path: "/secret" } },
        { session: "stray", sessionId: "r-2", cwd: "/tmp/stray" },
    ],
    sessionNotes: ["pic: waiting", "collector hiccup"],
    limits: [
        { contour: 1, profile: "personal", agents: [
            { agent: "claude", fresh: true, fiveHour: { pct: 33 } },
            { agent: "codex", fresh: false, ageSec: 1200, sevenDay: { pct: 55 } },
            { agent: "agy", fresh: true, fiveHour: { pct: 12 } },
        ] },
    ],
};
const adapted = N.adaptSnapshot(node, raw);
const placeholder = N.adaptSnapshot(node, null);
const archive = N.adaptArchive(2, { rows: [{ name: "pic", contour: 1, profile: "personal", cwd: "/opt/local/match", home: "/home/x", project: { id: 7, name: "App", session: "app", path: "/secret" }, parent: { session: "lead" } }] });
const oneNode = { id: 3, name: "box", address: "https://box.example" };
const oneSnap = N.adaptSnapshot(oneNode, { at: 1, profileMap: [{ id: 1, profile: "personal", groups: [] }], sessions: [] });
const merged = N.mergeSnapshots({ profileMap: [{ id: 1, profile: "personal", default: true, groups: [] }], sessions: [{ session: "pic", sessionId: "l-1" }], limits: { contours: [{ contour: 1, profile: "personal" }] } }, new Map([[2, { node, status: "online", snapshot: adapted }], [3, { node: oneNode, status: "offline", snapshot: oneSnap }]]));
const mergedNull = N.mergeSnapshots(null, new Map([[2, { node, status: "online", snapshot: adapted }]]));
const noMapNode = { id: 4, name: "solo", address: "https://solo.example" };
const noMapSnap = N.adaptSnapshot(noMapNode, { at: 1, sessions: [{ session: "s1", profile: "personal" }] });
process.stdout.write(JSON.stringify({
    adapted,
    placeholder,
    archive,
    twoLabel: N.contourLabel("2~personal", adapted.profileMap, [node, oneNode]),
    oneLabel: N.contourLabel("3~personal", oneSnap.profileMap, [node, oneNode]),
    mergedSessions: merged.sessions.map((s) => s.session),
    mergedContours: merged.profileMap.map((p) => p.profile),
    mergedNull,
    noMapContourId: noMapSnap.profileMap[0].id,
    noMapProfile: noMapSnap.profileMap[0].profile,
}));
`
	raw := runNodesScript(t, script, nil)
	var got struct {
		Adapted struct {
			ProfileMap []map[string]any `json:"profileMap"`
			Sessions   []map[string]any `json:"sessions"`
			Notes      []string         `json:"sessionNotes"`
			Common     []string         `json:"commonNotes"`
			Limits     []map[string]any `json:"limits"`
		} `json:"adapted"`
		Placeholder struct {
			Placeholder bool             `json:"placeholder"`
			ProfileMap  []map[string]any `json:"profileMap"`
		} `json:"placeholder"`
		Archive struct {
			Rows []map[string]any `json:"rows"`
		} `json:"archive"`
		TwoLabel       string   `json:"twoLabel"`
		OneLabel       string   `json:"oneLabel"`
		MergedSessions []string `json:"mergedSessions"`
		MergedContours []string `json:"mergedContours"`
		MergedNull     any      `json:"mergedNull"`
		NoMapContourId float64  `json:"noMapContourId"`
		NoMapProfile   string   `json:"noMapProfile"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Adapted.Sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %+v", got.Adapted.Sessions)
	}
	s0, s1 := got.Adapted.Sessions[0], got.Adapted.Sessions[1]
	if s0["session"] != "2~pic" || s0["contour"] != "2~1" || s0["profile"] != "2~personal" {
		t.Errorf("unexpected prefixed session: %+v", s0)
	}
	if _, has := s0["cwd"]; has {
		t.Errorf("remote session kept cwd: %+v", s0)
	}
	if _, has := s0["home"]; has {
		t.Errorf("remote session kept home: %+v", s0)
	}
	if _, has := s0["path"]; has {
		t.Errorf("remote session kept path: %+v", s0)
	}
	if p := s0["parent"].(map[string]any); p["session"] != "2~lead" {
		t.Errorf("parent not prefixed: %+v", p)
	}
	if pr := s0["project"].(map[string]any); pr["id"] != "2~7" || pr["session"] != "2~app" || pr["path"] != nil {
		t.Errorf("project not adapted safely: %+v", pr)
	}
	if s1["profile"] != "2~personal" || s1["contour"] != "2~1" {
		t.Errorf("unmapped remote session fell outside node contour: %+v", s1)
	}
	if len(got.Adapted.Notes) != 1 || got.Adapted.Notes[0] != "2~pic: waiting" {
		t.Errorf("session note not prefixed: %+v", got.Adapted.Notes)
	}
	if len(got.Adapted.Common) != 1 || got.Adapted.Common[0] != "collector hiccup" {
		t.Errorf("common note misplaced: %+v", got.Adapted.Common)
	}
	lim := got.Adapted.Limits[0]
	if lim["contour"] != "2~1" || lim["profile"] != "2~personal" || lim["fiveHour"] == nil || lim["codex"] == nil || lim["gemini"] == nil {
		t.Errorf("limits not translated: %+v", lim)
	}
	if _, has := s0["remote"]; has {
		t.Errorf("remote session should not overwrite Claude remote control field: %+v", s0)
	}
	if s0["nodeId"] != float64(2) {
		t.Errorf("remote session missing nodeId: %+v", s0)
	}
	if got.Placeholder.ProfileMap[0]["placeholder"] != true || !got.Placeholder.Placeholder || got.Placeholder.ProfileMap[0]["id"] != float64(0) {
		t.Errorf("missing placeholder flag or zero id: %+v", got.Placeholder)
	}
	if got.MergedNull != nil {
		t.Errorf("mergeSnapshots(null, states) = %+v, want null", got.MergedNull)
	}
	if got.NoMapContourId != 0 || got.NoMapProfile != "4~personal" {
		t.Errorf("node without profileMap invented contour id: id=%v profile=%q", got.NoMapContourId, got.NoMapProfile)
	}
	ar := got.Archive.Rows[0]
	if ar["name"] != "2~pic" || ar["cwd"] != nil || ar["home"] != nil || ar["project"].(map[string]any)["path"] != nil {
		t.Errorf("archive row not sanitized: %+v", ar)
	}
	if got.TwoLabel != "mini · personal" || got.OneLabel != "box" {
		t.Errorf("labels got %q / %q", got.TwoLabel, got.OneLabel)
	}
	if strings.Join(got.MergedSessions, ",") != "pic,2~pic,2~stray" {
		t.Errorf("mergedSessions got %v", got.MergedSessions)
	}
	if strings.Join(got.MergedContours, ",") != "personal,2~personal,2~work,3~personal" {
		t.Errorf("mergedContours got %v", got.MergedContours)
	}
}

func TestNodeActionPreparationAndErrors(t *testing.T) {
	script := `
const nodes = [{ id: 2, name: "mini", address: "https://mini.example", capabilities: { actions: ["session.send", "session.open"] } }];
const openAct = N.prepareRemoteAction("session.open", "2~app", { project: "2~7", contour: "2~personal" }, nodes);
const deniedAct = N.prepareRemoteAction("session.kill", "2~pic", {}, nodes);
const actReply = N.prepareRemoteAction("session.send", "2~pic", { act: "a1", answer: "yes" }, nodes);
const customSend = N.prepareRemoteAction("session.send", "2~pic", { text: "hi" }, nodes, true);
const mixed = N.prepareRemoteAction("session.send", "2~pic", { parent: "3~lead" }, [...nodes, { id: 3, name: "box", capabilities: { actions: ["session.send"] } }]);
const local = N.prepareRemoteAction("session.send", "pic", { text: "hi" }, nodes);
const errs = {
    running: N.explainRemote(409, JSON.stringify({ state: "running", error: "operation is under way" }), "mini"),
    unknown: N.explainRemote(409, JSON.stringify({ state: "unknown", error: "operation outcome is unknown" }), "mini"),
    revoked: N.explainRemote(502, JSON.stringify({ revoked: true }), "mini"),
    offline: N.explainRemote(503, JSON.stringify({ offline: true, error: "dial tcp 10.0.0.2:443: i/o timeout" }), "mini"),
};
process.stdout.write(JSON.stringify({ openAct, deniedAct, actReply, customSend, mixed, local, errs }));
`
	raw := runNodesScript(t, script, nil)
	var got struct {
		OpenAct struct {
			URL    string         `json:"url"`
			Target string         `json:"target"`
			Params map[string]any `json:"params"`
		} `json:"openAct"`
		DeniedAct  map[string]string `json:"deniedAct"`
		ActReply   map[string]string `json:"actReply"`
		CustomSend map[string]string `json:"customSend"`
		Mixed      map[string]string `json:"mixed"`
		Local      any               `json:"local"`
		Errs       map[string]string `json:"errs"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.OpenAct.URL != "/api/n/2/actions" || got.OpenAct.Target != "app" || got.OpenAct.Params["project"] != float64(7) || got.OpenAct.Params["contour"] != "personal" {
		t.Errorf("unexpected openAct: %+v", got.OpenAct)
	}
	for label, gotErr := range map[string]string{
		"kill":       got.DeniedAct["error"],
		"act reply":  got.ActReply["error"],
		"customSend": got.CustomSend["error"],
	} {
		if gotErr != "Open mini to do this" {
			t.Errorf("%s error = %q, want Open mini to do this", label, gotErr)
		}
	}
	if got.Mixed["error"] != "Mixed machines in one action" || got.Local != nil {
		t.Errorf("mixed=%+v local=%+v", got.Mixed, got.Local)
	}
	if got.Errs["running"] != "mini is still doing it" {
		t.Errorf("running err = %q", got.Errs["running"])
	}
	if got.Errs["unknown"] != "It is not known whether mini did it. Check before pressing again" {
		t.Errorf("unknown err = %q", got.Errs["unknown"])
	}
	if got.Errs["revoked"] != "The key was revoked. Connect mini again in Settings" {
		t.Errorf("revoked err = %q", got.Errs["revoked"])
	}
	if got.Errs["offline"] != "No connection to mini" || strings.Contains(got.Errs["offline"], "dial tcp") {
		t.Errorf("offline err leaked raw error: %q", got.Errs["offline"])
	}
}

func TestRemoteActionRetriesWithSameOperationID(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	root, err := webbuild.FindRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	alias, err := webbuild.Aliases(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Stub preact and UI imports so gate.js can be exercised directly in Node.
	stub := filepath.Join(dir, "preact_stub.mjs")
	if err := os.WriteFile(stub, []byte(`
export function h() { return null; }
export class Component {}
export function createContext(v) { return { _v: v }; }
export function useCallback(fn) { return fn; }
export function useContext() { return null; }
export function useMemo(fn) { return fn(); }
export function useRef(v) { return { current: v }; }
export function useState(v) { return [typeof v === "function" ? v() : v, () => {}]; }
export function useEffect() {}
export function useLayoutEffect() {}
export function useToast() { return () => {}; }
export const html = () => null;
export const Choice = () => null;
export const Sheet = () => null;
`), 0o600); err != nil {
		t.Fatal(err)
	}
	alias["preact"] = stub
	alias["preact/hooks"] = stub

	gatePath, err := filepath.Abs(filepath.Join(webDir, "src", "actions", "gate.js"))
	if err != nil {
		t.Fatal(err)
	}
	gateSrc, err := os.ReadFile(gatePath)
	if err != nil {
		t.Fatal(err)
	}
	// Expose send inside a temp copy so the real gate logic runs without weakening TestGateKeepsSendPrivate.
	gateCopy := filepath.Join(dir, "gate_copy.js")
	replaced := strings.Replace(string(gateSrc), "async function send(", "export async function __sendForTest(", 1)
	replaced = strings.Replace(replaced, `"../ui/choice.js"`, jsString(stub), 1)
	replaced = strings.Replace(replaced, `"../ui/sheet.js"`, jsString(stub), 1)
	replaced = strings.Replace(replaced, `"../ui/toasts.js"`, jsString(stub), 1)
	replaced = strings.Replace(replaced, `"../html.js"`, jsString(stub), 1)
	nodesPath, _ := filepath.Abs(filepath.Join(webDir, "src", "nodes.js"))
	catchupPath, _ := filepath.Abs(filepath.Join(webDir, "src", "catchup.js"))
	registryPath, _ := filepath.Abs(filepath.Join(webDir, "src", "actions", "registry.js"))
	replaced = strings.Replace(replaced, `"./registry.js"`, jsString(registryPath), 1)
	replaced = strings.Replace(replaced, `"../catchup.js"`, jsString(catchupPath), 1)
	replaced = strings.Replace(replaced, `"../nodes.js"`, jsString(nodesPath), 1)
	if err := os.WriteFile(gateCopy, []byte(replaced), 0o600); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(dir, "entry.mjs")
	if err := os.WriteFile(entry, []byte("export { __sendForTest } from "+jsString(gateCopy)+";\nexport { setNodes } from "+jsString(nodesPath)+";\n"), 0o600); err != nil {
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
		t.Fatalf("gate test bundle failed: %v", built.Errors[0].Text)
	}
	bundle := filepath.Join(dir, "gate.mjs")
	if err := os.WriteFile(bundle, built.OutputFiles[0].Contents, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
import { __sendForTest, setNodes } from ` + jsString("file://"+bundle) + `;
setNodes([{ id: 2, name: "mini", address: "https://mini.example", capabilities: { actions: ["session.send"] } }]);
const seen = [];
let mode = "drop-once";
globalThis.fetch = async (url, init) => {
    seen.push({ url: String(url), op: init.headers && init.headers["X-Operation"], body: init.body });
    if (mode === "drop-once" && seen.length === 1) throw new TypeError("connection reset");
    if (mode === "409-running") return new Response(JSON.stringify({ state: "running", error: "operation is under way" }), { status: 409 });
    return new Response(JSON.stringify({ ok: true, session: "pic-2" }), { status: 200 });
};
const okRes = await __sendForTest("session.send", "2~pic", { text: "hello" });
mode = "409-running";
const busyRes = await __sendForTest("session.send", "2~pic", { text: "again" });
const blockedRes = await __sendForTest("session.kill", "2~pic", {});
process.stdout.write(JSON.stringify({ seen, okRes, busyRes, blockedRes }));
`
	out, err := exec.Command(node, "--input-type=module", "-e", script).Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node: %v\n%s", err, stderr)
	}
	var got struct {
		Seen []struct {
			URL  string `json:"url"`
			Op   string `json:"op"`
			Body string `json:"body"`
		} `json:"seen"`
		OkRes      map[string]any `json:"okRes"`
		BusyRes    map[string]any `json:"busyRes"`
		BlockedRes map[string]any `json:"blockedRes"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Seen) != 3 {
		t.Fatalf("expected 3 fetch calls (retry + 409, zero for kill), got %+v", got.Seen)
	}
	if got.Seen[0].URL != "/api/n/2/actions" || got.Seen[0].Op == "" || got.Seen[0].Op != got.Seen[1].Op {
		t.Errorf("retry did not reuse X-Operation: %+v", got.Seen)
	}
	if strings.Contains(got.Seen[0].Body, "2~") {
		t.Errorf("remote action body kept prefix: %s", got.Seen[0].Body)
	}
	if got.OkRes["ok"] != true || got.BusyRes["error"] != "mini is still doing it" || got.BlockedRes["error"] != "Open mini to do this" {
		t.Errorf("unexpected results: ok=%+v busy=%+v blocked=%+v", got.OkRes, got.BusyRes, got.BlockedRes)
	}
}

func TestNoNodesMakesSingleNodesRequest(t *testing.T) {
	var got struct {
		NodesCalls int      `json:"nodesCalls"`
		NodeCalls  int      `json:"nodeCalls"`
		Tabs       []string `json:"tabs"`
		Cards      []string `json:"cards"`
	}
	runFixture(t, "nodes_empty.html", &got)
	if got.NodesCalls != 1 || got.NodeCalls != 0 {
		t.Fatalf("calls: nodes=%d node=%d, want 1/0", got.NodesCalls, got.NodeCalls)
	}
	if strings.Join(got.Tabs, ",") != "personal" || strings.Join(got.Cards, ",") != "pic" {
		t.Fatalf("unexpected list: tabs=%v cards=%v", got.Tabs, got.Cards)
	}
}

func TestRemoteSessionsIsolatedAndRouted(t *testing.T) {
	var got struct {
		Tabs              []string `json:"tabs"`
		OpenLink          string   `json:"openLink"`
		HasFooter         bool     `json:"hasFooter"`
		BlockedErr        string   `json:"blockedErr"`
		LocalAction       string   `json:"localAction"`
		RemoteAction      string   `json:"remoteAction"`
		RemoteOpMatch     bool     `json:"remoteOpMatch"`
		RemoteBody        string   `json:"remoteBody"`
		BlockedCalls      int      `json:"blockedCalls"`
		RemoteActionCount int      `json:"remoteActionCount"`
		BusyError         string   `json:"busyError"`
		DraftsApart       bool     `json:"draftsApart"`
		BookmarksApart    bool     `json:"bookmarksApart"`
		RemoteShelves     int      `json:"remoteShelves"`
		PdfDownload       string   `json:"pdfDownload"`
		MediaDownloadOnly bool     `json:"mediaDownloadOnly"`
		PageSrc           string   `json:"pageSrc"`
		ArchiveCalls      []string `json:"archiveCalls"`
		PrefixLeaks       []string `json:"prefixLeaks"`
	}
	runFixture(t, "nodes_phone.html", &got)
	if strings.Join(got.Tabs, ",") != "personal,mini · personal,mini · work,box" {
		t.Fatalf("tabs = %v", got.Tabs)
	}
	if got.OpenLink != "Open mini" || got.HasFooter {
		t.Fatalf("remote contour header/footer: openLink=%q hasFooter=%v", got.OpenLink, got.HasFooter)
	}
	if got.BlockedErr != "Open mini to do this" || got.BlockedCalls != 0 {
		t.Fatalf("blocked URL check failed: err=%q calls=%d", got.BlockedErr, got.BlockedCalls)
	}
	if got.LocalAction != "/api/actions" || got.RemoteAction != "/api/n/2/actions" || !got.RemoteOpMatch || got.RemoteActionCount != 3 {
		t.Fatalf("action routing failed: %+v", got)
	}
	if strings.Contains(got.RemoteBody, "2~") {
		t.Fatalf("prefix leaked: body=%q", got.RemoteBody)
	}
	if got.BusyError != "mini is still doing it" || !got.DraftsApart || !got.BookmarksApart || got.RemoteShelves != 0 {
		t.Fatalf("isolation failed: %+v", got)
	}
	if got.PdfDownload != "Download" || !got.MediaDownloadOnly || !strings.HasPrefix(got.PageSrc, "/api/n/2/chat/file/page?") {
		t.Fatalf("files failed: pdf=%q mediaOnly=%v page=%q", got.PdfDownload, got.MediaDownloadOnly, got.PageSrc)
	}
	var sawLocalSkip, sawRemoteSkip bool
	for _, call := range got.ArchiveCalls {
		if strings.HasPrefix(call, "/api/sessions/archive") {
			if strings.Contains(call, "r-pic") {
				t.Fatalf("local archive request leaked remote session id: %s", call)
			}
			if strings.Contains(call, "l-pic") {
				sawLocalSkip = true
			}
		}
		if strings.HasPrefix(call, "/api/n/2/sessions/archive") {
			if strings.Contains(call, "l-pic") {
				t.Fatalf("remote archive request leaked local session id: %s", call)
			}
			if strings.Contains(call, "r-pic") {
				sawRemoteSkip = true
			}
		}
	}
	if !sawLocalSkip || !sawRemoteSkip {
		t.Fatalf("expected scoped skip ids for both machines: %v", got.ArchiveCalls)
	}
	if len(got.PrefixLeaks) > 0 {
		t.Fatalf("phone DOM leaked raw node prefix: %v", got.PrefixLeaks)
	}
}

func TestRemoteNodeOfflineAndReconnect(t *testing.T) {
	type snap struct {
		Banner                 string   `json:"banner"`
		Muted                  bool     `json:"muted"`
		OpenNotMuted           bool     `json:"openNotMuted"`
		NeedsYou               int      `json:"needsYou"`
		NeedsYouSection        int      `json:"needsYouSection"`
		Revoked                string   `json:"revoked"`
		Placeholder            string   `json:"placeholder"`
		LocalAlive             bool     `json:"localAlive"`
		Reopened               bool     `json:"reopened"`
		SameFeedOffline        bool     `json:"sameFeedOffline"`
		SameFeedAfterReconnect bool     `json:"sameFeedAfterReconnect"`
		ChatRefetches          int      `json:"chatRefetches"`
		RawErrorLeak           bool     `json:"rawErrorLeak"`
		DeskFeedOnly           bool     `json:"deskFeedOnly"`
		DeskArchive            bool     `json:"deskArchive"`
		DeskFooter             string   `json:"deskFooter"`
		DeskLimitsStale        bool     `json:"deskLimitsStale"`
		ArchiveCalls           []string `json:"archiveCalls"`
		DeskPrefixLeaks        []string `json:"deskPrefixLeaks"`
		Tabs                   []string `json:"tabs"`
	}
	var phone snap
	runFixture(t, "nodes_offline.html", &phone)
	if !strings.HasPrefix(phone.Banner, "No connection since ") || !phone.Muted || !phone.OpenNotMuted || phone.NeedsYou != 0 || phone.NeedsYouSection != 0 || phone.RawErrorLeak {
		t.Fatalf("phone offline state wrong: %+v", phone)
	}
	if !strings.Contains(phone.Revoked, "The key was revoked. Connect box again in Settings") || phone.Placeholder != "box" {
		t.Fatalf("phone revoked/placeholder wrong: %+v", phone)
	}
	if !phone.LocalAlive || !phone.Reopened || !phone.SameFeedOffline || !phone.SameFeedAfterReconnect || phone.ChatRefetches != 0 {
		t.Fatalf("phone isolation/reconnect/remount wrong: %+v", phone)
	}
	var desk snap
	runWideFixture(t, "nodes_offline.html", &desk)
	if !desk.DeskFeedOnly || desk.DeskArchive || !desk.DeskLimitsStale || strings.Contains(desk.DeskFooter, "2~") {
		t.Fatalf("desk remote checks wrong: %+v", desk)
	}
	var sawDeskLocalSkip, sawDeskRemoteSkip bool
	for _, call := range desk.ArchiveCalls {
		if strings.HasPrefix(call, "/api/sessions/archive") {
			if strings.Contains(call, "r-pic") {
				t.Fatalf("desk local archive leaked remote id: %s", call)
			}
			if strings.Contains(call, "l-1") {
				sawDeskLocalSkip = true
			}
		}
		if strings.HasPrefix(call, "/api/n/2/sessions/archive") {
			if strings.Contains(call, "l-1") {
				t.Fatalf("desk remote archive leaked local id: %s", call)
			}
			if strings.Contains(call, "r-pic") {
				sawDeskRemoteSkip = true
			}
		}
	}
	if !sawDeskLocalSkip || !sawDeskRemoteSkip {
		t.Fatalf("desk archive skip missing expected ids: %v", desk.ArchiveCalls)
	}
	if len(desk.DeskPrefixLeaks) > 0 {
		t.Fatalf("desk DOM leaked raw node prefix: %v", desk.DeskPrefixLeaks)
	}
}

func TestLocalContoursAlwaysPrecedeRemote(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	root, err := webbuild.FindRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	alias, err := webbuild.Aliases(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	stub := filepath.Join(dir, "ui_stub.mjs")
	if err := os.WriteFile(stub, []byte(`
export function h() { return null; }
export class Component {}
export function useState(v) { return [v, () => {}]; }
export function useRef(v) { return { current: v }; }
export function useEffect() {}
export function useLayoutEffect() {}
export function useCallback(fn) { return fn; }
export function useMemo(fn) { return fn(); }
export function useContext() { return null; }
export function createContext() { return {}; }
export const html = () => null;
export const BackHead = () => null;
export const useBackClose = () => {};
export const LaunchLine = () => null;
export const drift = () => [];
export const onStream = () => false;
export const ownLabel = () => "";
export const Icon = new Proxy({}, { get: () => () => null });
export const useAction = () => () => {};
export const knows = () => false;
export const whyNot = () => "";
export const LiveLines = () => null;
export const aboutOf = () => "";
export const GhostCard = () => null;
export const PastCard = () => null;
export const namesOf = () => "";
export const useArchiveSearch = () => ({ q: "", query: "", onInput: () => {} });
export const useSessionsArchive = () => ({ kind: "loading" });
export const ProjectDoor = () => null;
`), 0o600); err != nil {
		t.Fatal(err)
	}
	alias["preact"] = stub
	alias["preact/hooks"] = stub

	nodesEntry, _ := filepath.Abs(filepath.Join(webDir, "src", "nodes.js"))
	mapEntry, _ := filepath.Abs(filepath.Join(webDir, "src", "screens", "sessions", "map.js"))
	entry := filepath.Join(dir, "entry.mjs")
	if err := os.WriteFile(entry, []byte("export * from "+jsString(nodesEntry)+";\nexport { personalOf, pagesOf, contourOfLive } from "+jsString(mapEntry)+";\n"), 0o600); err != nil {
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
		t.Fatalf("bundle failed: %v", built.Errors[0].Text)
	}
	bundle := filepath.Join(dir, "order.mjs")
	if err := os.WriteFile(bundle, built.OutputFiles[0].Contents, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
import * as M from ` + jsString("file://"+bundle) + `;
const nodes = [{ id: 2, name: "mini", address: "https://mini.example" }];
M.setNodes(nodes);
const remoteProfiles = [{ id: "2~1", profile: "2~work", name: "work", remote: true, nodeId: 2, groups: [] }];
const localSessions = [{ session: "local-1", profile: "work" }, { session: "local-2" }];
const remoteSessions = [{ session: "2~app", profile: "2~work", contour: "2~1", nodeId: 2 }];
const all = [...localSessions, ...remoteSessions];
process.stdout.write(JSON.stringify({
    withSessions: M.orderContourNames(["2~work"], remoteProfiles, all),
    noLocalSessions: M.orderContourNames(["2~work"], remoteProfiles, remoteSessions),
    withLocalLimit: M.orderContourNames(["2~work", "personal"], remoteProfiles, all),
    personalOfRemoteOnly: M.personalOf(remoteProfiles),
    localOnlyUnchanged: M.orderContourNames(["work", "personal"], [{ id: 1, profile: "work", groups: [] }], localSessions),
    contourOfLocal: M.contourOfLive(remoteProfiles, all)(localSessions[0]),
    pages: Object.fromEntries([...M.pagesOf(remoteProfiles, all, M.orderContourNames(["2~work"], remoteProfiles, all))].map(([k, v]) => [k, v.map((s) => s.session)])),
}));
`
	out, err := exec.Command(node, "--input-type=module", "-e", script).Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node: %v\n%s", err, stderr)
	}
	var got struct {
		WithSessions         []string            `json:"withSessions"`
		NoLocalSessions      []string            `json:"noLocalSessions"`
		WithLocalLimit       []string            `json:"withLocalLimit"`
		PersonalOfRemoteOnly any                 `json:"personalOfRemoteOnly"`
		LocalOnlyUnchanged   []string            `json:"localOnlyUnchanged"`
		ContourOfLocal       string              `json:"contourOfLocal"`
		Pages                map[string][]string `json:"pages"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.WithSessions, ",") != "work,personal,2~work" {
		t.Errorf("withSessions = %v, want [work personal 2~work]", got.WithSessions)
	}
	if strings.Join(got.NoLocalSessions, ",") != "personal,2~work" {
		t.Errorf("noLocalSessions = %v, want [personal 2~work]", got.NoLocalSessions)
	}
	if strings.Join(got.WithLocalLimit, ",") != "personal,work,2~work" {
		t.Errorf("withLocalLimit = %v, want [personal work 2~work]", got.WithLocalLimit)
	}
	if got.PersonalOfRemoteOnly != nil || got.ContourOfLocal != "work" {
		t.Errorf("remote-only personalOf=%v contourOfLocal=%q", got.PersonalOfRemoteOnly, got.ContourOfLocal)
	}
	if strings.Join(got.LocalOnlyUnchanged, ",") != "work,personal" {
		t.Errorf("localOnlyUnchanged = %v", got.LocalOnlyUnchanged)
	}
	if strings.Join(got.Pages["work"], ",") != "local-1" || strings.Join(got.Pages["personal"], ",") != "local-2" || strings.Join(got.Pages["2~work"], ",") != "2~app" {
		t.Errorf("pages distribution wrong: %+v", got.Pages)
	}
}

func TestNodeSilentAgentBanner(t *testing.T) {
	script := `
const node = { id: 2, name: "mini", address: "https://mini.example" };
const make = (status, raw) => N.nodeBanner({ node, status, snapshot: N.adaptSnapshot(node, raw) });
process.stdout.write(JSON.stringify({
    fresh: make("online", { at: 100, ageSec: 30, sessionsAgeSec: 45, sessions: [] }),
    hostSilent: make("online", { at: 100, ageSec: 720, sessionsAgeSec: 10, sessions: [] }),
    sessionsSilent: make("online", { at: 100, ageSec: 10, sessionsAgeSec: 720, sessions: [] }),
    hoursSilent: make("online", { at: 100, ageSec: 7200, sessionsAgeSec: 0, sessions: [] }),
    offlineWins: make("offline", { at: 100, ageSec: 720, sessions: [] }),
}));
`
	var got struct {
		Fresh          string `json:"fresh"`
		HostSilent     string `json:"hostSilent"`
		SessionsSilent string `json:"sessionsSilent"`
		HoursSilent    string `json:"hoursSilent"`
		OfflineWins    string `json:"offlineWins"`
	}
	if err := json.Unmarshal(runNodesScript(t, script, nil), &got); err != nil {
		t.Fatal(err)
	}
	if got.Fresh != "" {
		t.Errorf("fresh snapshot showed silent banner: %q", got.Fresh)
	}
	if got.HostSilent != "The agent on mini has been silent for 12 min" {
		t.Errorf("hostSilent = %q", got.HostSilent)
	}
	if got.SessionsSilent != "The agent on mini has been silent for 12 min" {
		t.Errorf("sessionsSilent = %q", got.SessionsSilent)
	}
	if got.HoursSilent != "The agent on mini has been silent for 2 h" {
		t.Errorf("hoursSilent = %q", got.HoursSilent)
	}
	if !strings.HasPrefix(got.OfflineWins, "No connection") {
		t.Errorf("offline should take precedence over silent: %q", got.OfflineWins)
	}
}

func TestPeerNodeErrorMessages(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	entry, err := filepath.Abs(filepath.Join(webDir, "src", "data", "peers.js"))
	if err != nil {
		t.Fatal(err)
	}
	built := esbuild.Build(esbuild.BuildOptions{
		EntryPoints: []string{entry},
		Bundle:      true,
		Format:      esbuild.FormatESModule,
		Platform:    esbuild.PlatformNeutral,
		Write:       false,
	})
	if len(built.Errors) > 0 {
		t.Fatalf("peers.js bundle failed: %v", built.Errors[0].Text)
	}
	bundle := filepath.Join(t.TempDir(), "peers.mjs")
	if err := os.WriteFile(bundle, built.OutputFiles[0].Contents, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
import { explainNodeError } from ` + jsString("file://"+bundle) + `;
const cases = [
    [400, JSON.stringify({ error: "invalid node address: parse" }), "valid panel address"],
    [400, JSON.stringify({ error: "http:// node addresses are allowed for loopback hosts only" }), "https address"],
    [400, JSON.stringify({ error: "unsupported protocol version 9 (supported 1..1)" }), "protocol version"],
    [400, JSON.stringify({ error: "cannot connect a panel to itself" }), "itself"],
    [409, JSON.stringify({ error: "this panel is already connected as node 2" }), "already connected"],
    [409, JSON.stringify({ error: "the address belongs to a different panel" }), "different panel"],
    [502, JSON.stringify({ error: "the remote panel rejected the peer key", revoked: true }), "rejected this key"],
    [503, JSON.stringify({ error: "dial tcp 10.0.0.2:443: i/o timeout" }), "Could not reach"],
];
process.stdout.write(JSON.stringify(cases.map(([s, b, want]) => ({ got: explainNodeError(s, b), want }))));
`
	out, err := exec.Command(node, "--input-type=module", "-e", script).Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var results []struct {
		Got  string `json:"got"`
		Want string `json:"want"`
	}
	if err := json.Unmarshal(out, &results); err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if !strings.Contains(r.Got, r.Want) {
			t.Errorf("explainNodeError got %q, want substring %q", r.Got, r.Want)
		}
		if strings.Contains(r.Got, "dial tcp") || strings.Contains(r.Got, "i/o timeout") {
			t.Errorf("raw Go error leaked: %q", r.Got)
		}
	}
}

func TestConnectedPanelsSettings(t *testing.T) {
	var got struct {
		EmptyText              string         `json:"emptyText"`
		SecretAttrsOK          bool           `json:"secretAttrsOK"`
		SecretAttrs            map[string]any `json:"secretAttrs"`
		RevokedError           string         `json:"revokedError"`
		StayedOnPage           bool           `json:"stayedOnPage"`
		OfflineError           string         `json:"offlineError"`
		LeakedRawGo            bool           `json:"leakedRawGo"`
		ConnectSecretClean     bool           `json:"connectSecretClean"`
		TabsAfterConnect       []string       `json:"tabsAfterConnect"`
		OlderPushNotice        string         `json:"olderPushNotice"`
		AfterCheckCard         string         `json:"afterCheckCard"`
		RotateSecretClean      bool           `json:"rotateSecretClean"`
		IssuedWarning          string         `json:"issuedWarning"`
		ShownKey               string         `json:"shownKey"`
		IssuedLeakedBeforeDone bool           `json:"issuedLeakedBeforeDone"`
		IssuedGoneAfterDone    bool           `json:"issuedGoneAfterDone"`
		RevokePrompt           string         `json:"revokePrompt"`
		KeyDeletesBeforeCancel int            `json:"keyDeletesBeforeCancel"`
		KeyDeletesAfterCancel  int            `json:"keyDeletesAfterCancel"`
		DisconnectPrompt       string         `json:"disconnectPrompt"`
		NodeDeletesAfterCancel int            `json:"nodeDeletesAfterCancel"`
		TabsAfterDisconnect    []string       `json:"tabsAfterDisconnect"`
	}
	runFixture(t, "nodes_settings.html", &got)
	if !strings.Contains(got.EmptyText, "No machines connected") || !got.SecretAttrsOK {
		t.Fatalf("empty/input attrs wrong: %+v", got)
	}
	if !strings.Contains(got.RevokedError, "rejected this key") || !got.StayedOnPage || got.LeakedRawGo || !strings.Contains(got.OfflineError, "Could not reach") {
		t.Fatalf("connect errors wrong: %+v", got)
	}
	if !got.ConnectSecretClean || !got.RotateSecretClean || got.IssuedLeakedBeforeDone || !got.IssuedGoneAfterDone {
		t.Fatalf("peer key secrecy failed: %+v", got)
	}
	if strings.Join(got.TabsAfterConnect, ",") != "personal,mini" || len(got.TabsAfterDisconnect) != 0 {
		t.Fatalf("session list did not update live: connect=%v disconnect=%v", got.TabsAfterConnect, got.TabsAfterDisconnect)
	}
	if !strings.Contains(got.OlderPushNotice, "Its panel is older and sends no pushes. Update it.") || strings.Contains(got.AfterCheckCard, "older and sends no pushes") {
		t.Fatalf("older node push notice wrong: before=%q after=%q", got.OlderPushNotice, got.AfterCheckCard)
	}
	if !strings.Contains(got.IssuedWarning, "Whoever has this key can run any command as the agents of this machine.") || got.ShownKey != "secret-issued-key-777" {
		t.Fatalf("issued key notice wrong: %+v", got)
	}
	if !strings.Contains(got.RevokePrompt, "office-panel") || got.KeyDeletesBeforeCancel != 0 || got.KeyDeletesAfterCancel != 0 {
		t.Fatalf("revoke confirmation wrong: %+v", got)
	}
	if !strings.Contains(got.DisconnectPrompt, "keeps running") || got.NodeDeletesAfterCancel != 0 {
		t.Fatalf("disconnect confirmation wrong: %+v", got)
	}
}

func runNodesHookScript(t *testing.T, script string) []byte {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	root, err := webbuild.FindRoot(".")
	if err != nil {
		t.Fatalf("repository root: %v", err)
	}
	alias, err := webbuild.Aliases(root)
	if err != nil {
		t.Fatalf("aliases: %v", err)
	}
	dir := t.TempDir()
	shim := `
let slots = [];
let cursor = 0;
let queue = [];
let cleanups = [];
export function __render(fn) {
    cursor = 0;
    queue = [];
    const out = fn();
    const run = queue;
    queue = [];
    for (const eff of run) {
        const clean = eff();
        if (typeof clean === "function") cleanups.push(clean);
    }
    return out;
}
export function __unmount() {
    for (const clean of cleanups) clean();
    cleanups = [];
    slots = [];
}
export function useState(init) {
    const i = cursor++;
    if (!(i in slots)) slots[i] = { value: typeof init === "function" ? init() : init };
    const slot = slots[i];
    return [slot.value, (next) => { slot.value = typeof next === "function" ? next(slot.value) : next; }];
}
export function useRef(init) {
    const i = cursor++;
    if (!(i in slots)) slots[i] = { current: init };
    return slots[i];
}
export function useEffect(fn, deps) {
    const i = cursor++;
    const prev = slots[i];
    const same = prev && prev.deps && deps && deps.length === prev.deps.length
        && deps.every((d, k) => d === prev.deps[k]);
    slots[i] = { deps };
    if (!same) queue.push(fn);
}
`
	shimPath := filepath.Join(dir, "hooks.mjs")
	if err := os.WriteFile(shimPath, []byte(shim), 0o600); err != nil {
		t.Fatal(err)
	}
	alias["preact/hooks"] = shimPath

	nodesEntry, err := filepath.Abs(filepath.Join(webDir, "src", "nodes.js"))
	if err != nil {
		t.Fatal(err)
	}
	catchupEntry, err := filepath.Abs(filepath.Join(webDir, "src", "catchup.js"))
	if err != nil {
		t.Fatal(err)
	}
	seam := filepath.Join(dir, "entry.mjs")
	code := "export * from " + jsString(nodesEntry) + ";\n" +
		"export { settled } from " + jsString(catchupEntry) + ";\n"
	if err := os.WriteFile(seam, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	built := esbuild.Build(esbuild.BuildOptions{
		EntryPoints: []string{seam},
		Bundle:      true,
		Format:      esbuild.FormatESModule,
		Platform:    esbuild.PlatformNeutral,
		Alias:       alias,
		External:    []string{shimPath},
		Write:       false,
	})
	if len(built.Errors) > 0 {
		t.Fatalf("nodes hook bundle failed: %v", built.Errors[0].Text)
	}
	bundle := filepath.Join(dir, "nodes_hook.mjs")
	if err := os.WriteFile(bundle, built.OutputFiles[0].Contents, 0o600); err != nil {
		t.Fatal(err)
	}
	full := "import * as N from " + jsString("file://"+bundle) + ";\n" +
		"import { __render, __unmount } from " + jsString("file://"+shimPath) + ";\n" +
		script
	cmd := exec.Command(node, "--input-type=module", "-e", full)
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("node: %v\n%s", err, stderr)
	}
	return out
}

func TestNodePollConcurrentMergeAndRemoval(t *testing.T) {
	script := `
const listeners = new Map();
globalThis.document = {
    visibilityState: "visible",
    addEventListener: (k, fn) => listeners.set(k, fn),
    removeEventListener: (k) => listeners.delete(k),
};
globalThis.window = {
    addEventListener: () => {},
    removeEventListener: () => {},
};
const defer = () => {
    let resolve;
    const promise = new Promise((r) => { resolve = r; });
    return { promise, resolve };
};
const node2 = { id: 2, name: "mini", address: "https://mini.example", status: "online" };
const node3 = { id: 3, name: "box", address: "https://box.example", status: "online" };
let listResp = [node2, node3];
const gates = new Map();
globalThis.fetch = async (url) => {
    const u = String(url);
    if (u === "/api/nodes") {
        return { ok: true, status: 200, headers: new Headers(), json: async () => ({ nodes: listResp }) };
    }
    const g = defer();
    gates.set(u, g);
    return { ok: true, status: 200, headers: new Headers(), json: () => g.promise };
};
const flush = () => new Promise((r) => setTimeout(r, 15));
let hook = __render(() => N.useNodes());
await flush();
gates.get("/api/n/2/host").resolve({ at: 100, atMs: 100100, sessions: [{ session: "s2" }] });
await flush();
gates.get("/api/n/3/host").resolve({ at: 100, atMs: 100200, sessions: [{ session: "s3" }] });
await flush();
hook = __render(() => N.useNodes());
const merged = {
    s2: (hook.states.get(2)?.snapshot?.sessions || []).map((s) => s.session),
    s3: (hook.states.get(3)?.snapshot?.sessions || []).map((s) => s.session),
};

// Start a poll for node 3, remove node 3 via /api/nodes, then let node 3's response land.
gates.clear();
hook.pollAll();
await flush();
listResp = [node2];
listeners.get("visibilitychange")();
await flush();
gates.get("/api/n/3/host").resolve({ at: 200, atMs: 200300, sessions: [{ session: "ghost" }] });
await flush();
gates.get("/api/n/2/host").resolve({ at: 200, atMs: 200200, sessions: [{ session: "s2b" }] });
await flush();
hook = __render(() => N.useNodes());
const afterRemoval = {
    has3: hook.states.has(3),
    s2: (hook.states.get(2)?.snapshot?.sessions || []).map((s) => s.session),
};
__unmount();
process.stdout.write(JSON.stringify({ merged, afterRemoval }));
`
	var got struct {
		Merged struct {
			S2 []string `json:"s2"`
			S3 []string `json:"s3"`
		} `json:"merged"`
		AfterRemoval struct {
			Has3 bool     `json:"has3"`
			S2   []string `json:"s2"`
		} `json:"afterRemoval"`
	}
	if err := json.Unmarshal(runNodesHookScript(t, script), &got); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Merged.S2, ",") != "2~s2" || strings.Join(got.Merged.S3, ",") != "3~s3" {
		t.Fatalf("concurrent poll responses overwrote each other: %+v", got.Merged)
	}
	if got.AfterRemoval.Has3 || strings.Join(got.AfterRemoval.S2, ",") != "2~s2b" {
		t.Fatalf("removed node resurrected or node 2 lost: %+v", got.AfterRemoval)
	}
}

func TestNodePollTreatsCachedResponseAsOffline(t *testing.T) {
	script := `
globalThis.document = { visibilityState: "visible", addEventListener: () => {}, removeEventListener: () => {} };
globalThis.window = { addEventListener: () => {}, removeEventListener: () => {} };
const node2 = { id: 2, name: "mini", address: "https://mini.example", status: "online" };
const node3 = { id: 3, name: "box", address: "https://box.example", status: "offline" };
const node4 = { id: 4, name: "lab", address: "https://lab.example", status: "offline" };
const cachedISO = "2026-12-26T09:15:00.000Z";
const snapSec = 1798200000;
let onlineEvents = 0;
N.onNodeOnline((id) => { if (id === 2 || id === 3 || id === 4) onlineEvents += 1; });
let mode = "first";
globalThis.fetch = async (url) => {
    const u = String(url);
    if (u === "/api/nodes") {
        return { ok: true, status: 200, headers: new Headers(), json: async () => ({ nodes: [node2, node3, node4] }) };
    }
    if (u === "/api/n/2/host") {
        if (mode === "first") {
            return { ok: true, status: 200, headers: new Headers(), json: async () => ({ at: 1798300000, atMs: 1798300000100, sessions: [{ session: "fresh" }] }) };
        }
        return {
            ok: true,
            status: 200,
            headers: new Headers({ "X-From-Cache": "1", "X-Cached-At": new Date(cachedISO).toUTCString() }),
            json: async () => ({ at: 1798100000, atMs: 1798100000100, sessions: [{ session: "stale" }] }),
        };
    }
    if (u === "/api/n/3/host") {
        return {
            ok: true,
            status: 200,
            headers: new Headers({ "X-From-Cache": "1", "X-Cached-At": new Date(cachedISO).toUTCString() }),
            json: async () => ({ at: 1798100000, sessions: [{ session: "cold3" }] }),
        };
    }
    return {
        ok: true,
        status: 200,
        headers: new Headers({ "X-From-Cache": "1" }),
        json: async () => ({ at: snapSec, sessions: [{ session: "cold4" }] }),
    };
};
const flush = () => new Promise((r) => setTimeout(r, 15));
let hook = __render(() => N.useNodes());
await flush();
hook = __render(() => N.useNodes());
const eventsBefore = onlineEvents;
const n2Before = hook.states.get(2);
mode = "cached";
hook.pollNode(2);
await flush();
hook = __render(() => N.useNodes());
const n2 = hook.states.get(2);
const n3 = hook.states.get(3);
const n4 = hook.states.get(4);
__unmount();
process.stdout.write(JSON.stringify({
    eventsAfter: onlineEvents - eventsBefore,
    n2Status: n2.status,
    n2SameLastSeen: n2.lastSeen === n2Before.lastSeen,
    n2Sessions: (n2.snapshot?.sessions || []).map((s) => s.session),
    n3Status: n3.status,
    n3LastSeen: n3.lastSeen,
    n3Sessions: (n3.snapshot?.sessions || []).map((s) => s.session),
    n4Status: n4.status,
    n4LastSeen: n4.lastSeen,
    n4Sessions: (n4.snapshot?.sessions || []).map((s) => s.session),
    snapSecISO: new Date(snapSec * 1000).toISOString(),
}));
`
	var got struct {
		EventsAfter    int      `json:"eventsAfter"`
		N2Status       string   `json:"n2Status"`
		N2SameLastSeen bool     `json:"n2SameLastSeen"`
		N2Sessions     []string `json:"n2Sessions"`
		N3Status       string   `json:"n3Status"`
		N3LastSeen     string   `json:"n3LastSeen"`
		N3Sessions     []string `json:"n3Sessions"`
		N4Status       string   `json:"n4Status"`
		N4LastSeen     string   `json:"n4LastSeen"`
		N4Sessions     []string `json:"n4Sessions"`
		SnapSecISO     string   `json:"snapSecISO"`
	}
	if err := json.Unmarshal(runNodesHookScript(t, script), &got); err != nil {
		t.Fatal(err)
	}
	if got.EventsAfter != 0 {
		t.Fatalf("cached response emitted online event (%d)", got.EventsAfter)
	}
	if got.N2Status != "offline" || !got.N2SameLastSeen || strings.Join(got.N2Sessions, ",") != "2~fresh" {
		t.Fatalf("node 2 cached update wrong: %+v", got)
	}
	if got.N3Status != "offline" || got.N3LastSeen != "2026-12-26T09:15:00.000Z" || strings.Join(got.N3Sessions, ",") != "3~cold3" {
		t.Fatalf("node 3 cold cached update wrong: %+v", got)
	}
	if got.N4Status != "offline" || got.N4LastSeen != got.SnapSecISO || strings.Join(got.N4Sessions, ",") != "4~cold4" {
		t.Fatalf("node 4 snapshot-at fallback wrong: %+v", got)
	}
}

func TestNodesRetryUntilFirstLoadThenStopWhenEmpty(t *testing.T) {
	script := `
globalThis.document = { visibilityState: "visible", addEventListener: () => {}, removeEventListener: () => {} };
globalThis.window = { addEventListener: () => {}, removeEventListener: () => {} };
const flush = () => new Promise((r) => setTimeout(r, 15));

let nodesCalls = 0;
let node2Calls = 0;
globalThis.fetch = async (url) => {
    const u = String(url);
    if (u === "/api/nodes") {
        nodesCalls += 1;
        if (nodesCalls === 1) return { ok: false, status: 503, headers: new Headers(), json: async () => ({}) };
        if (nodesCalls === 2) throw new TypeError("offline");
        return { ok: true, status: 200, headers: new Headers(), json: async () => ({ nodes: [{ id: 2, name: "mini", status: "online" }] }) };
    }
    if (u === "/api/n/2/host") {
        node2Calls += 1;
        return { ok: true, status: 200, headers: new Headers(), json: async () => ({ at: 10, sessions: [] }) };
    }
    return { ok: false, status: 404, headers: new Headers(), json: async () => ({}) };
};
let hook = __render(() => N.useNodes());
await flush();
const loadingAfter503 = hook.loading;
hook.pollAll();
await flush();
hook = __render(() => N.useNodes());
const loadingAfterThrow = hook.loading;
hook.pollAll();
await flush();
hook = __render(() => N.useNodes());
const retryOutcome = { nodesCalls, node2Calls, loadingAfter503, loadingAfterThrow, loadingAfterOK: hook.loading };
__unmount();

let emptyCalls = 0;
globalThis.fetch = async (url) => {
    if (String(url) === "/api/nodes") {
        emptyCalls += 1;
        return { ok: true, status: 200, headers: new Headers(), json: async () => ({ nodes: [] }) };
    }
    throw new Error("unexpected fetch " + url);
};
hook = __render(() => N.useNodes());
await flush();
hook = __render(() => N.useNodes());
hook.pollAll();
await flush();
const emptyOutcome = { emptyCalls, loading: hook.loading };
__unmount();
process.stdout.write(JSON.stringify({ retryOutcome, emptyOutcome }));
`
	var got struct {
		RetryOutcome struct {
			NodesCalls        int  `json:"nodesCalls"`
			Node2Calls        int  `json:"node2Calls"`
			LoadingAfter503   bool `json:"loadingAfter503"`
			LoadingAfterThrow bool `json:"loadingAfterThrow"`
			LoadingAfterOK    bool `json:"loadingAfterOK"`
		} `json:"retryOutcome"`
		EmptyOutcome struct {
			EmptyCalls int  `json:"emptyCalls"`
			Loading    bool `json:"loading"`
		} `json:"emptyOutcome"`
	}
	if err := json.Unmarshal(runNodesHookScript(t, script), &got); err != nil {
		t.Fatal(err)
	}
	r := got.RetryOutcome
	if !r.LoadingAfter503 || !r.LoadingAfterThrow || r.LoadingAfterOK || r.NodesCalls != 3 || r.Node2Calls != 1 {
		t.Fatalf("retry flow wrong: %+v", r)
	}
	if got.EmptyOutcome.EmptyCalls != 1 || got.EmptyOutcome.Loading {
		t.Fatalf("empty nodes flow wrong: %+v", got.EmptyOutcome)
	}
}

func TestNodeBannerAndAsOfDate(t *testing.T) {
	script := `
const now = new Date(2026, 11, 28, 10, 30, 0);
const today = new Date(2026, 11, 28, 9, 15, 0);
const older = new Date(2026, 11, 26, 21, 5, 0);
const node = { id: 2, name: "mini" };
const states = new Map([
    [2, { node, status: "offline", lastSeen: today.toISOString() }],
    [3, { node: { id: 3, name: "box" }, status: "offline", lastSeen: older.toISOString() }],
]);
process.stdout.write(JSON.stringify({
    todayBanner: N.nodeBanner(states.get(2), now),
    olderBanner: N.nodeBanner(states.get(3), now),
    todayAsOf: N.nodeAsOf(2, { nodeStates: states }, now),
    olderAsOf: N.nodeAsOf(3, { nodeStates: states }, now),
}));
`
	var got struct {
		TodayBanner string `json:"todayBanner"`
		OlderBanner string `json:"olderBanner"`
		TodayAsOf   string `json:"todayAsOf"`
		OlderAsOf   string `json:"olderAsOf"`
	}
	if err := json.Unmarshal(runNodesScript(t, script, nil), &got); err != nil {
		t.Fatal(err)
	}
	if got.TodayBanner != "No connection since 09:15" || got.TodayAsOf != "09:15" {
		t.Fatalf("today formatting wrong: %+v", got)
	}
	if got.OlderBanner != "No connection since 26.12 · 21:05" || got.OlderAsOf != "26.12 · 21:05" {
		t.Fatalf("older formatting wrong: %+v", got)
	}
}

func TestNodePollKeepsRealAtMs(t *testing.T) {
	script := `
globalThis.document = { visibilityState: "visible", addEventListener: () => {}, removeEventListener: () => {} };
globalThis.window = { addEventListener: () => {}, removeEventListener: () => {} };
const node2 = { id: 2, name: "mini", status: "online" };
const node3 = { id: 3, name: "box", status: "online" };
let round = 0;
globalThis.fetch = async (url) => {
    const u = String(url);
    if (u === "/api/nodes") {
        return { ok: true, status: 200, headers: new Headers(), json: async () => ({ nodes: [node2, node3] }) };
    }
    if (u === "/api/n/2/host") {
        const atMs = round < 2 ? 1700000000123 : 1700000000456;
        return { ok: true, status: 200, headers: new Headers(), json: async () => ({ at: 1700000000, atMs, sessions: [{ session: "pic" }] }) };
    }
    return { ok: true, status: 200, headers: new Headers(), json: async () => ({ at: 1700000005, sessions: [{ session: "old" }] }) };
};
const flush = () => new Promise((r) => setTimeout(r, 15));
const hook = __render(() => N.useNodes());
await flush();
const first = N.remoteAt(2);
const noMs = N.remoteAt(3);
round = 1;
hook.pollNode(2);
await flush();
const second = N.remoteAt(2);
const task = { kind: "restart", target: "2~pic", params: { prepare: true }, flying: false, answered: 1, seen: first };
const settledSame = N.settled(task, ["2~pic"], second, {}, {}, [{ session: "2~pic" }]);
round = 2;
hook.pollNode(2);
await flush();
const third = N.remoteAt(2);
const settledNew = N.settled(task, ["2~pic"], third, {}, {}, [{ session: "2~pic" }]);
__unmount();
process.stdout.write(JSON.stringify({ first, second, third, noMs, settledSame, settledNew }));
`
	var got struct {
		First       float64 `json:"first"`
		Second      float64 `json:"second"`
		Third       float64 `json:"third"`
		NoMs        float64 `json:"noMs"`
		SettledSame bool    `json:"settledSame"`
		SettledNew  bool    `json:"settledNew"`
	}
	if err := json.Unmarshal(runNodesHookScript(t, script), &got); err != nil {
		t.Fatal(err)
	}
	if got.First != 1700000000123 || got.Second != 1700000000123 || got.Third != 1700000000456 {
		t.Fatalf("atMs was faked or lost: %+v", got)
	}
	if got.NoMs != 1700000005000 {
		t.Fatalf("fallback at*1000 wrong: %v", got.NoMs)
	}
	if got.SettledSame || !got.SettledNew {
		t.Fatalf("prepare settled check wrong: same=%v new=%v", got.SettledSame, got.SettledNew)
	}
}

func TestRemoteContoursAndViewingClear(t *testing.T) {
	script := `
const node = { id: 2, name: "mini", address: "https://mini.example", status: "online" };
const snap = N.adaptSnapshot(node, {
    at: 100,
    profileMap: [{ id: 1, profile: "personal", default: true, groups: [] }],
    sessions: [{ session: "pic", contour: 1, profile: "personal" }],
});
const contours = N.remoteContours(new Map([[2, { node, status: "online", snapshot: snap }]]), [node]);
process.stdout.write(JSON.stringify(contours));
`
	var contours []map[string]any
	if err := json.Unmarshal(runNodesScript(t, script, nil), &contours); err != nil {
		t.Fatal(err)
	}
	if len(contours) != 1 || contours[0]["key"] != "2~contour:1" || contours[0]["name"] != "mini · personal" {
		t.Fatalf("remoteContours = %+v", contours)
	}

	hookScript := `
globalThis.document = { visibilityState: "visible", addEventListener: () => {}, removeEventListener: () => {} };
globalThis.window = { addEventListener: () => {}, removeEventListener: () => {} };
const hostCalls = [];
globalThis.fetch = async (url) => {
    const u = String(url);
    if (u === "/api/nodes") {
        return { ok: true, status: 200, headers: new Headers(), json: async () => ({ nodes: [{ id: 2, name: "mini", status: "online" }] }) };
    }
    hostCalls.push(u);
    return { ok: true, status: 200, headers: new Headers(), json: async () => ({ at: 10, sessions: [] }) };
};
const flush = () => new Promise((r) => setTimeout(r, 15));
const hook = __render(() => N.useNodes());
await flush();
__render(() => N.useViewing("2~pic"));
hook.pollNode(2);
await flush();
__unmount();
const viewHook = __render(() => N.useNodes());
await flush();
__render(() => N.useViewing("2~pic"));
viewHook.pollNode(2);
await flush();
__render(() => N.useViewing(""));
viewHook.pollNode(2);
await flush();
viewHook.pollNode(2);
await flush();
__unmount();
process.stdout.write(JSON.stringify(hostCalls));
`
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	root, err := webbuild.FindRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	alias, err := webbuild.Aliases(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shim := `
let slots = [];
let cursor = 0;
let queue = [];
let cleanups = [];
export function __render(fn) {
    cursor = 0; queue = [];
    const out = fn();
    const run = queue; queue = [];
    for (const eff of run) { const clean = eff(); if (typeof clean === "function") cleanups.push(clean); }
    return out;
}
export function __unmount() { for (const c of cleanups) c(); cleanups = []; slots = []; }
export function useState(init) {
    const i = cursor++;
    if (!(i in slots)) slots[i] = { value: typeof init === "function" ? init() : init };
    const slot = slots[i];
    return [slot.value, (next) => { slot.value = typeof next === "function" ? next(slot.value) : next; }];
}
export function useRef(init) { const i = cursor++; if (!(i in slots)) slots[i] = { current: init }; return slots[i]; }
export function useEffect(fn, deps) {
    const i = cursor++;
    const prev = slots[i];
    const same = prev && prev.deps && deps && deps.length === prev.deps.length && deps.every((d, k) => d === prev.deps[k]);
    slots[i] = { deps };
    if (!same) queue.push(fn);
}
`
	shimPath := filepath.Join(dir, "hooks.mjs")
	_ = os.WriteFile(shimPath, []byte(shim), 0o600)
	alias["preact/hooks"] = shimPath
	nodesEntry, _ := filepath.Abs(filepath.Join(webDir, "src", "nodes.js"))
	viewingEntry, _ := filepath.Abs(filepath.Join(webDir, "src", "viewing.js"))
	seam := filepath.Join(dir, "entry.mjs")
	_ = os.WriteFile(seam, []byte("export * from "+jsString(nodesEntry)+";\nexport { useViewing } from "+jsString(viewingEntry)+";\n"), 0o600)
	built := esbuild.Build(esbuild.BuildOptions{
		EntryPoints: []string{seam}, Bundle: true, Format: esbuild.FormatESModule,
		Platform: esbuild.PlatformNeutral, Alias: alias, External: []string{shimPath}, Write: false,
	})
	if len(built.Errors) > 0 {
		t.Fatalf("bundle failed: %v", built.Errors[0].Text)
	}
	bundle := filepath.Join(dir, "view.mjs")
	_ = os.WriteFile(bundle, built.OutputFiles[0].Contents, 0o600)
	full := "import * as N from " + jsString("file://"+bundle) + ";\nimport { __render, __unmount } from " + jsString("file://"+shimPath) + ";\n" + hookScript
	out, err := exec.Command(nodeBin, "--input-type=module", "-e", full).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("node: %v\n%s", err, ee.Stderr)
		}
		t.Fatalf("node: %v", err)
	}
	var calls []string
	if err := json.Unmarshal(out, &calls); err != nil {
		t.Fatal(err)
	}
	// First hook polls without viewing; second hook marks viewing, sends ?viewing= once on close, then omits it.
	if len(calls) < 5 {
		t.Fatalf("unexpected host calls: %v", calls)
	}
	tail := calls[len(calls)-4:]
	wantTail := []string{"/api/n/2/host?viewing=pic", "/api/n/2/host?viewing=", "/api/n/2/host"}
	gotTail := tail[len(tail)-3:]
	if strings.Join(gotTail, "|") != strings.Join(wantTail, "|") || calls[0] != "/api/n/2/host" {
		t.Fatalf("viewing query sequence wrong: all=%v want first=/api/n/2/host tail=%v", calls, wantTail)
	}
}
