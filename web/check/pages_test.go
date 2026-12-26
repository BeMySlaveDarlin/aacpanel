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

func TestProfilePagesFollowContourNumber(t *testing.T) {
	profiles := []any{
		map[string]any{"id": 1, "profile": "mine"},
		map[string]any{"id": 2, "profile": "office"},
	}
	renamed := map[string]any{"contours": []any{
		map[string]any{"profile": "personal", "contour": 1},
		map[string]any{"profile": "work", "contour": 2},
	}}
	outside := map[string]any{"contours": []any{
		map[string]any{"profile": "personal", "contour": 1},
		map[string]any{"profile": "acme"},
	}}
	old := map[string]any{"contours": []any{
		map[string]any{"profile": "mine"},
		map[string]any{"profile": "acme"},
	}}

	got := runSessionsJS(t, "pages.js", "pageNames", [][]any{
		{profiles, renamed},
		{profiles, outside},
		{profiles, old},
		{[]any{}, renamed},
	})
	want := [][]string{
		{"mine", "office"},
		{"mine", "office", "acme"},
		{"mine", "office", "acme"},
		{},
	}
	for i := range want {
		list, _ := got[i].([]any)
		if len(list) != len(want[i]) {
			t.Errorf("pageNames #%d: %v, expected %v", i, got[i], want[i])
			continue
		}
		for j := range want[i] {
			if s, _ := list[j].(string); s != want[i][j] {
				t.Errorf("pageNames #%d: %v, expected %v", i, got[i], want[i])
				break
			}
		}
	}
}

func TestContourLimitsFollowContourNumber(t *testing.T) {
	limits := map[string]any{"contours": []any{
		map[string]any{"profile": "personal", "contour": 1, "fiveHour": map[string]any{"pct": 12}},
		map[string]any{"profile": "work", "contour": 2, "fiveHour": map[string]any{"pct": 3}},
	}}
	old := map[string]any{"contours": []any{
		map[string]any{"profile": "mine", "fiveHour": map[string]any{"pct": 12}},
	}}

	got := runSessionsJS(t, "limits.js", "contourOf", [][]any{
		{limits, "office", 2},
		{limits, "mine", 1},
		{limits, "acme", 9},
		{old, "mine", 1},
	})
	want := []float64{3, 12, -1, 12}
	for i, w := range want {
		row, _ := got[i].(map[string]any)
		if w < 0 {
			if row != nil {
				t.Errorf("contourOf #%d: %v, expected no numbers at all", i, got[i])
			}
			continue
		}
		if row == nil {
			t.Errorf("contourOf #%d: no numbers, expected %v%%", i, w)
			continue
		}
		five, _ := row["fiveHour"].(map[string]any)
		if five == nil || five["pct"] != w {
			t.Errorf("contourOf #%d: %v, expected five hours at %v%%", i, got[i], w)
		}
	}
}

func TestLimitThresholdsMatchWindowUsage(t *testing.T) {
	calls := [][]any{}
	for _, pct := range []float64{59, 60, 84, 85} {
		calls = append(calls, []any{map[string]any{
			"profileMap": []any{map[string]any{"id": 4, "profile": "acme", "groups": []any{}}},
			"limits":     map[string]any{"contours": []any{map[string]any{"profile": "acme", "contour": 4, "ageSec": 30, "fiveHour": map[string]any{"pct": pct}}}},
		}})
	}
	got := runSessionsJS(t, "limits.js", "openLimits", calls)
	for i, want := range []string{"ok", "warn", "warn", "crit"} {
		row, _ := got[i].(map[string]any)
		if row["tone"] != want {
			t.Errorf("threshold %d: %v, want %s", i, got[i], want)
		}
	}
}

func TestGeminiLimitBadgeUsesOwnWindowsAndClearsAfterReset(t *testing.T) {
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
	entry, err := filepath.Abs(filepath.Join(webDir, "src", "screens", "sessions", "state.js"))
	if err != nil {
		t.Fatal(err)
	}
	built := esbuild.Build(esbuild.BuildOptions{
		EntryPoints: []string{entry}, Bundle: true, Format: esbuild.FormatESModule,
		Platform: esbuild.PlatformNeutral, Alias: alias, Write: false,
	})
	if len(built.Errors) > 0 {
		t.Fatalf("state.js did not build: %v", built.Errors[0].Text)
	}
	bundle := filepath.Join(t.TempDir(), "state.mjs")
	if err := os.WriteFile(bundle, built.OutputFiles[0].Contents, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
import { stateOf } from ` + jsString("file://"+bundle) + `;
const now = Math.floor(Date.now() / 1000);
const hitAt = new Date((now - 120) * 1000).toISOString();
const five = now + 3600;
const past = now - 60;
const claudeReset = { pct: 0, resetsAt: null };
const claudeFull = { pct: 100, resetsAt: five };
const base = { session: "g", sessionId: "g1", agent: "agy", profile: "lab", contour: 7, status: "idle", limitHit: { at: hitAt, window: "" } };
const wrap = (gemini, claude = {}, accounts = []) => ({
    contours: [{ profile: "lab", contour: 7, at: now - 180, ageSec: 180, ...claude, gemini }],
    accounts,
});
const cases = [
    ["gem_active_claude_reset", base, wrap({ at: now - 180, fiveHour: { pct: 100, resetsAt: five }, sevenDay: { pct: 25, resetsAt: now + 86400 } }, { fiveHour: claudeReset })],
    ["gem_expired_claude_full", base, wrap({ at: now - 180, fiveHour: { pct: 100, resetsAt: past } }, { fiveHour: claudeFull })],
    ["gem_zero_claude_full", base, wrap({ at: now - 180, fiveHour: { pct: 0, resetsAt: null } }, { fiveHour: claudeFull })],
    ["gem_fresh_below_100", base, wrap({ at: now, fiveHour: { pct: 4, resetsAt: five } }, { fiveHour: claudeFull })],
    ["gem_account_active", { ...base, accountId: 51 }, wrap({ at: now - 180, fiveHour: { pct: 0, resetsAt: null } }, {}, [{ accountId: 51, at: now - 180, fiveHour: { pct: 100, resetsAt: five } }])],
    ["gem_account_reset", { ...base, accountId: 51 }, wrap({ at: now - 180, fiveHour: { pct: 100, resetsAt: five } }, {}, [{ accountId: 51, at: now - 180, fiveHour: { pct: 0, resetsAt: null } }])],
    ["codex_active_claude_reset", { ...base, agent: "codex", limitHit: { at: hitAt, window: "7d" } }, { contours: [{ profile: "lab", contour: 7, fiveHour: claudeReset, sevenDay: claudeReset, codex: { at: now - 180, sevenDay: { pct: 100, resetsAt: five } } }] }],
    ["gem_cleared", { ...base, limitHit: undefined }, wrap({ at: now - 180, fiveHour: { pct: 100, resetsAt: five } })],
];
const out = Object.fromEntries(cases.map(([name, row, limits]) => {
    const st = stateOf(row, limits);
    return [name, { tone: st.tone, word: st.word, until: st.until }];
}));
out.expectedUntil = five * 1000;
process.stdout.write(JSON.stringify(out));
`
	cmd := exec.Command(node, "--input-type=module", "-e", script)
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("parse node output: %v (%s)", err, raw)
	}
	wantUntil := got["expectedUntil"].(float64)
	check := func(name, tone, word string, until float64) {
		t.Helper()
		row, _ := got[name].(map[string]any)
		if row == nil || row["tone"] != tone || row["word"] != word || row["until"] != until {
			t.Errorf("%s = %v, want {tone:%q word:%q until:%v}", name, row, tone, word, until)
		}
	}
	check("gem_active_claude_reset", "limit", "limit", wantUntil)
	check("gem_expired_claude_full", "wait", "stopped by the limit", 0)
	check("gem_zero_claude_full", "wait", "stopped by the limit", 0)
	check("gem_fresh_below_100", "wait", "stopped by the limit", 0)
	check("gem_account_active", "limit", "limit", wantUntil)
	check("gem_account_reset", "wait", "stopped by the limit", 0)
	check("codex_active_claude_reset", "limit", "7d limit", wantUntil)
	check("gem_cleared", "idle", "idle", 0)
}

func TestOpenLimitsReadsCodexGeminiAndAccounts(t *testing.T) {
	snap := func(profiles []any, limits map[string]any, layout int) map[string]any {
		return map[string]any{
			"host":       map[string]any{"layout": layout},
			"profileMap": profiles,
			"limits":     limits,
		}
	}
	codexWeek := snap(
		[]any{map[string]any{"id": 1, "profile": "cx", "groups": []any{}}},
		map[string]any{"contours": []any{map[string]any{
			"profile": "cx", "contour": 1,
			"codex": map[string]any{"ageSec": 30, "sevenDay": map[string]any{"pct": 42}},
		}}}, 0,
	)
	codexCrit := snap(
		[]any{map[string]any{"id": 1, "profile": "cx", "groups": []any{}}},
		map[string]any{"contours": []any{map[string]any{
			"profile": "cx", "contour": 1,
			"codex": map[string]any{"ageSec": 30, "sevenDay": map[string]any{"pct": 85}},
		}}}, 0,
	)
	codexBoth := snap(
		[]any{map[string]any{"id": 1, "profile": "cx", "groups": []any{}}},
		map[string]any{"contours": []any{map[string]any{
			"profile": "cx", "contour": 1,
			"codex": map[string]any{"ageSec": 30, "fiveHour": map[string]any{"pct": 62}, "sevenDay": map[string]any{"pct": 40}},
		}}}, 0,
	)
	gemOnly := snap(
		[]any{map[string]any{"id": 2, "profile": "gm", "groups": []any{}}},
		map[string]any{"contours": []any{map[string]any{
			"profile": "gm", "contour": 2,
			"gemini": map[string]any{"ageSec": 30, "fiveHour": map[string]any{"pct": 70}, "sevenDay": map[string]any{"pct": 25}},
		}}}, 0,
	)
	acctOnly := snap(
		[]any{map[string]any{"id": 3, "profile": "work", "groups": []any{}, "accounts": []any{
			map[string]any{"id": 51, "agent": "agy", "name": "g1", "sort": 0},
		}}},
		map[string]any{"contours": []any{}, "accounts": []any{
			map[string]any{"accountId": 51, "agent": "agy", "ageSec": 30, "fiveHour": map[string]any{"pct": 55}, "sevenDay": map[string]any{"pct": 20}},
		}}, 1,
	)
	mixed := snap(
		[]any{map[string]any{"id": 4, "profile": "mix", "groups": []any{}}},
		map[string]any{"contours": []any{map[string]any{
			"profile": "mix", "contour": 4, "ageSec": 30, "fiveHour": map[string]any{"pct": 5},
			"gemini": map[string]any{"ageSec": 30, "fiveHour": map[string]any{"pct": 90}, "sevenDay": map[string]any{"pct": 20}},
		}}}, 0,
	)
	got := runSessionsJS(t, "limits.js", "openLimits", [][]any{{codexWeek}, {codexCrit}, {codexBoth}, {gemOnly}, {acctOnly}, {mixed}})
	want := []struct {
		agent string
		five  any
		week  any
		tone  string
	}{
		{"codex", nil, float64(42), "ok"},
		{"codex", nil, float64(85), "crit"},
		{"codex", float64(62), float64(40), "warn"},
		{"agy", float64(70), float64(25), "warn"},
		{"agy", float64(55), float64(20), "ok"},
		{"agy", float64(90), float64(20), "crit"},
	}
	for i, w := range want {
		row, _ := got[i].(map[string]any)
		if row == nil || row["agent"] != w.agent || row["five"] != w.five || row["week"] != w.week || row["tone"] != w.tone {
			t.Errorf("openLimits #%d = %v, want {agent:%s five:%v week:%v tone:%s}", i, row, w.agent, w.five, w.week, w.tone)
		}
	}
}

func TestUsageTileShowsVisibleAgentName(t *testing.T) {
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
	headerEntry, err := filepath.Abs(filepath.Join(webDir, "src", "ui", "header.js"))
	if err != nil {
		t.Fatal(err)
	}
	limitsEntry, err := filepath.Abs(filepath.Join(webDir, "src", "screens", "sessions", "limits.js"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	build := func(entry, out string) string {
		res := esbuild.Build(esbuild.BuildOptions{
			EntryPoints: []string{entry}, Bundle: true, Format: esbuild.FormatESModule,
			Platform: esbuild.PlatformNeutral, Alias: alias, Write: false,
		})
		if len(res.Errors) > 0 {
			t.Fatalf("%s did not build: %v", entry, res.Errors[0].Text)
		}
		path := filepath.Join(dir, out)
		if err := os.WriteFile(path, res.OutputFiles[0].Contents, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	headerPath := build(headerEntry, "header.mjs")
	limitsPath := build(limitsEntry, "limits.mjs")
	script := `
import { usageTile } from ` + jsString("file://"+headerPath) + `;
import { openLimits } from ` + jsString("file://"+limitsPath) + `;
const snaps = [
    ["claude_both", { profileMap: [{ id: 1, profile: "personal" }], limits: { contours: [{ profile: "personal", contour: 1, ageSec: 30, fiveHour: { pct: 7.2 }, sevenDay: { pct: 21.4 } }] } }],
    ["claude_five", { profileMap: [{ id: 1, profile: "personal" }], limits: { contours: [{ profile: "personal", contour: 1, ageSec: 30, fiveHour: { pct: 50 } }] } }],
    ["codex_week", { profileMap: [{ id: 2, profile: "cx" }], limits: { contours: [{ profile: "cx", contour: 2, codex: { ageSec: 30, sevenDay: { pct: 42 } } }] } }],
    ["codex_both", { profileMap: [{ id: 2, profile: "cx" }], limits: { contours: [{ profile: "cx", contour: 2, codex: { ageSec: 30, fiveHour: { pct: 62 }, sevenDay: { pct: 40 } } }] } }],
    ["gemini_both", { profileMap: [{ id: 3, profile: "gm" }], limits: { contours: [{ profile: "gm", contour: 3, gemini: { ageSec: 30, fiveHour: { pct: 60 }, sevenDay: { pct: 25 } } }] } }],
    ["empty", { profileMap: [{ id: 4, profile: "empty" }], limits: { contours: [] } }],
];
const out = Object.fromEntries(snaps.map(([k, s]) => [k, usageTile(openLimits(s))]));
process.stdout.write(JSON.stringify(out));
`
	cmd := exec.Command(node, "--input-type=module", "-e", script)
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var got map[string]struct {
		Main *struct {
			Pct   float64 `json:"pct"`
			Label string  `json:"label"`
		} `json:"main"`
		Sub *string `json:"sub"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("parse node output: %v (%s)", err, raw)
	}
	cases := []struct {
		name  string
		pct   float64
		label string
		sub   string
	}{
		{"claude_both", 7.2, "5 h", "Claude · week 21%"},
		{"claude_five", 50, "5 h", "Claude"},
		{"codex_week", 42, "week", "Codex"},
		{"codex_both", 62, "5 h", "Codex · week 40%"},
		{"gemini_both", 60, "5 h", "Gemini · week 25%"},
	}
	for _, tc := range cases {
		row := got[tc.name]
		if row.Main == nil || row.Sub == nil || row.Main.Pct != tc.pct || row.Main.Label != tc.label || *row.Sub != tc.sub {
			t.Errorf("%s = %+v, want {main:{%v %q} sub:%q}", tc.name, row, tc.pct, tc.label, tc.sub)
		}
	}
	if got["empty"].Main != nil {
		t.Errorf("empty = %+v, want null", got["empty"])
	}
}

func TestNewSessionPickerUsesOneMappedListAndOmitsTheLiveHome(t *testing.T) {
	entry := map[string]any{"groups": []any{
		map[string]any{"name": "Services", "projects": []any{map[string]any{"id": 7, "name": "shop", "path": "/srv/shop"}}},
		map[string]any{"name": "Personal", "projects": []any{map[string]any{"id": 6, "name": "home", "path": "/home/u"}}},
	}}
	snapshot := map[string]any{"host": map[string]any{"home": "/home/u"}, "profileMap": []any{entry}, "sessions": []any{map[string]any{"home": true}}}
	got := runSessionsJS(t, "new.js", "newSessionGroups", [][]any{{entry, snapshot}, {entry, map[string]any{}}})
	live, _ := got[0].([]any)
	idle, _ := got[1].([]any)
	if len(live) != 1 || len(idle) != 2 {
		t.Fatalf("home project filtering: live %v, idle %v", got[0], got[1])
	}
	group, _ := live[0].(map[string]any)
	if group["name"] != "Services" {
		t.Fatalf("the remaining mapped group: %v", group)
	}
}

func TestSessionsStayOnTheirContourPage(t *testing.T) {
	profiles := []any{
		map[string]any{"id": 1, "profile": "mine", "groups": []any{}},
		map[string]any{"id": 2, "profile": "acme", "groups": []any{}},
	}
	sessions := []any{
		map[string]any{"session": "shop", "profile": "work", "contour": 2, "cwd": "/srv/proj/shop"},
		map[string]any{"session": "home", "profile": "personal", "contour": 1, "cwd": "/home/u"},
	}
	names := []any{"mine", "acme"}

	got := runSessionsJS(t, "map.js", "pagesOf", [][]any{{profiles, sessions, names}})
	pages, _ := got[0].(map[string]any)
	own, _ := pages["acme"].([]any)
	if len(own) != 1 {
		t.Fatalf("the page of the renamed contour holds %d sessions, expected one: %v", len(own), got[0])
	}
	row, _ := own[0].(map[string]any)
	if row["session"] != "shop" {
		t.Errorf("the contour page holds someone else's session: %v", row["session"])
	}
	mine, _ := pages["mine"].([]any)
	if len(mine) != 1 {
		t.Errorf("the sessions of the personal contour drifted apart: %v", pages["mine"])
	}
}

func TestFeedStreamWakesOnlyWhenNeeded(t *testing.T) {
	cases := []struct {
		name       string
		visibility string
		state      any
		want       bool
	}{
		{"the tab is back and the stream is dead — bring it up", "visible", 2, true},
		{"there is no stream at all — bring it up", "visible", nil, true},
		{"the stream is alive — leave it alone", "visible", 1, false},
		{"the stream is opening — leave it alone", "visible", 0, false},
		{"the tab went to the background — open nothing", "hidden", 2, false},
	}

	calls := make([][]any, 0, len(cases))
	for _, c := range cases {
		calls = append(calls, []any{c.visibility, c.state})
	}
	got := runSessionsJS(t, "chat/feedwindow.js", "wakeNeeded", calls)
	for i, c := range cases {
		if b, _ := got[i].(bool); b != c.want {
			t.Errorf("%s: %v, expected %v", c.name, got[i], c.want)
		}
	}
}

func runSessionsJS(t *testing.T, file, fn string, calls [][]any) []any {
	t.Helper()

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found: matching pages against limits is run by the engine, not by reading the source")
	}
	root, err := webbuild.FindRoot(".")
	if err != nil {
		t.Fatalf("repository root: %v", err)
	}
	alias, err := webbuild.Aliases(root)
	if err != nil {
		t.Fatalf("map of vendored libraries: %v", err)
	}
	rel := filepath.Join(webDir, "src", "screens", "sessions", file)
	if strings.Contains(file, "/") {
		rel = filepath.Join(webDir, "src", "screens", filepath.FromSlash(file))
	}
	entry, err := filepath.Abs(rel)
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
		t.Fatalf("%s did not build: %v", file, built.Errors[0].Text)
	}

	dir := t.TempDir()
	bundle := filepath.Join(dir, "screen.mjs")
	if err := os.WriteFile(bundle, built.OutputFiles[0].Contents, 0o600); err != nil {
		t.Fatal(err)
	}

	script := `
import { readFileSync } from "node:fs";
import * as screen from ` + jsString("file://"+bundle) + `;
const calls = JSON.parse(readFileSync(0, "utf8"));
const fn = screen[` + jsString(fn) + `];
if (!fn) throw new Error("no such function: " + ` + jsString(fn) + `);
const plain = (v) => (v instanceof Map ? Object.fromEntries(v) : v);
process.stdout.write(JSON.stringify(calls.map((args) => plain(fn(...args)))));
`
	raw, err := json.Marshal(calls)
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
	var got []any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the node output did not parse: %v: %s", err, out)
	}
	if len(got) != len(calls) {
		t.Fatalf("%d answers to %d calls", len(got), len(calls))
	}
	return got
}
