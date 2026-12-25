package sdk

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestForEachBoundedAndFetchIsolated(t *testing.T) {
	var inFlight, peak atomic.Int64
	items := []string{"a", "b", "c", "d", "e", "f"}
	out := ForEachBounded(items, 3, func(s string) string {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		return s + "!"
	})
	if len(out) != 6 || out[0] != "a!" || out[5] != "f!" {
		t.Fatalf("unexpected ForEachBounded output: %v", out)
	}
	if p := peak.Load(); p < 1 || p > 3 {
		t.Fatalf("peak concurrency = %d, want 1..3", p)
	}

	outcomes, err := FetchIsolated(items, 4, func(s string) (string, error) {
		if s == "b" {
			return "", errors.New("404 not found")
		}
		return s, nil
	}, func(s string) string { return s })
	if err != nil {
		t.Fatalf("FetchIsolated should isolate single failure, got err: %v", err)
	}
	if outcomes[1].Err == nil || outcomes[0].Err != nil || outcomes[0].Value != "a" {
		t.Fatalf("unexpected FetchIsolated outcomes: %+v", outcomes)
	}

	_, err = FetchIsolated([]string{"x", "y"}, 2, func(s string) (string, error) {
		return "", errors.New("boom-" + s)
	}, func(s string) string { return s })
	if err == nil || !strings.Contains(err.Error(), "x") || !strings.Contains(err.Error(), "boom-x") {
		t.Fatalf("expected all-failed error referencing first item, got: %v", err)
	}
}

func TestCountCurrentCIAndBuildChip(t *testing.T) {
	runs := []CIRun{
		{WorkflowKey: "ci", Branch: "main", Status: "ok", CreatedAt: "2026-12-19T12:00:00Z", ID: 2, Mine: true},
		{WorkflowKey: "ci", Branch: "main", Status: "bad", CreatedAt: "2026-12-19T11:00:00Z", ID: 1, Mine: true},
		{WorkflowKey: "deploy", Branch: "main", Status: "bad", CreatedAt: "2026-12-19T12:05:00Z", ID: 3, Mine: true},
		{WorkflowKey: "lint", Branch: "feat/a", Status: "running", CreatedAt: "2026-12-19T12:06:00Z", ID: 4, Mine: true},
		{WorkflowKey: "lint", Branch: "feat/a", Status: "bad", CreatedAt: "2026-12-19T10:00:00Z", ID: 0, Mine: true},
		{WorkflowKey: "other", Branch: "main", Status: "bad", CreatedAt: "2026-12-19T12:07:00Z", ID: 5, Mine: false},
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	failed, active := CountCurrentCI(runs, now)
	if failed != 1 || active != 1 {
		t.Fatalf("CountCurrentCI = (%d, %d), want (1, 1)", failed, active)
	}

	_, chipIdle := BuildChip("mr", 0, false, 0, 2, "mrs", "pipelines")
	segs := chipIdle["segments"].([]map[string]any)
	if segs[1]["value"] != "2" || segs[1]["tone"] != "idle" || chipIdle["tone"] != "idle" {
		t.Fatalf("expected active-only CI segment to stay idle, got %+v", chipIdle)
	}

	_, chipBad := BuildChip("pr", 1, true, 1, 1, "prs", "runs")
	segs = chipBad["segments"].([]map[string]any)
	if segs[0]["tone"] != "warn" || segs[1]["value"] != "2" || segs[1]["tone"] != "bad" || chipBad["tone"] != "bad" {
		t.Fatalf("unexpected chip with review and failing CI: %+v", chipBad)
	}
}

func TestCountCurrentCIFailureMaxAge(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	ts := func(ago time.Duration) string {
		return now.Add(-ago).Format(time.RFC3339)
	}

	cases := []struct {
		name       string
		runs       []CIRun
		wantFailed int
		wantActive int
	}{
		{
			name: "fresh failed 1d ago",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", UpdatedAt: ts(24 * time.Hour), ID: 1, Mine: true},
			},
			wantFailed: 1,
		},
		{
			name: "stale failed 8d ago",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", UpdatedAt: ts(8 * 24 * time.Hour), ID: 1, Mine: true},
			},
			wantFailed: 0,
		},
		{
			name: "stale failed with fractional seconds 8d ago",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", UpdatedAt: "2026-12-12T12:00:00.604Z", ID: 1, Mine: true},
			},
			wantFailed: 0,
		},
		{
			name: "exact 7d boundary excluded",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", UpdatedAt: ts(CIFailureMaxAge), ID: 1, Mine: true},
			},
			wantFailed: 0,
		},
		{
			name: "just under 7d boundary included",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", UpdatedAt: ts(CIFailureMaxAge - time.Second), ID: 1, Mine: true},
			},
			wantFailed: 1,
		},
		{
			name: "stale failed plus fresh active",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", UpdatedAt: ts(8 * 24 * time.Hour), ID: 1, Mine: true},
				{WorkflowKey: "deploy", Branch: "feat/a", Status: "running", UpdatedAt: ts(time.Minute), ID: 2, Mine: true},
			},
			wantFailed: 0,
			wantActive: 1,
		},
		{
			name: "old queued run still counts as active",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "queued", UpdatedAt: ts(10 * 24 * time.Hour), ID: 1, Mine: true},
			},
			wantFailed: 0,
			wantActive: 1,
		},
		{
			name: "empty UpdatedAt falls back to fresh CreatedAt",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", CreatedAt: ts(2 * 24 * time.Hour), ID: 1, Mine: true},
			},
			wantFailed: 1,
		},
		{
			name: "empty UpdatedAt falls back to stale CreatedAt",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", CreatedAt: ts(8 * 24 * time.Hour), ID: 1, Mine: true},
			},
			wantFailed: 0,
		},
		{
			name: "UpdatedAt takes precedence over older CreatedAt",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", CreatedAt: ts(10 * 24 * time.Hour), UpdatedAt: ts(24 * time.Hour), ID: 1, Mine: true},
			},
			wantFailed: 1,
		},
		{
			name: "UpdatedAt takes precedence over fresher CreatedAt",
			runs: []CIRun{
				{WorkflowKey: "ci", Branch: "main", Status: "bad", CreatedAt: ts(24 * time.Hour), UpdatedAt: ts(8 * 24 * time.Hour), ID: 1, Mine: true},
			},
			wantFailed: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			failed, active := CountCurrentCI(tc.runs, now)
			if failed != tc.wantFailed || active != tc.wantActive {
				t.Fatalf("CountCurrentCI() = (%d, %d), want (%d, %d)", failed, active, tc.wantFailed, tc.wantActive)
			}
		})
	}
}

func TestParseGitRemoteAndContourRemotesByHost(t *testing.T) {
	cases := []struct {
		raw  string
		host string
		path string
		ok   bool
	}{
		{"git@gitlab.example.test:group/sub/service.git", "gitlab.example.test", "group/sub/service", true},
		{"ssh://git@gitlab.example.test:2222/group/sub/api.git", "gitlab.example.test", "group/sub/api", true},
		{"https://gitlab.example.test/team/app/", "gitlab.example.test", "team/app", true},
		{"https://gitlab.example.test/only-one", "", "", false},
		{"https://gitlab.example.test/../bad", "", "", false},
	}
	for _, tc := range cases {
		h, p, ok := ParseGitRemote(tc.raw)
		if ok != tc.ok || h != tc.host || p != tc.path {
			t.Errorf("ParseGitRemote(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.raw, h, p, ok, tc.host, tc.path, tc.ok)
		}
	}

	ctx := &ContourContext{
		Projects: []ProjectContext{
			{Name: "svc", Remotes: map[string]string{"origin": "git@gitlab.example.test:group/sub/svc.git"}},
			{Name: "web", Remotes: map[string]string{"origin": "https://gitlab.example.test/group/web.git"}},
		},
	}
	all := ContourRemotesByHost(ctx, "gitlab.example.test", 0)
	if len(all) != 2 || all["group/sub/svc"] == nil || all["group/sub/svc"].Path != "group/sub/svc" {
		t.Fatalf("unexpected ContourRemotesByHost(0): %+v", all)
	}
	twoSeg := ContourRemotesByHost(ctx, "gitlab.example.test", 2)
	if len(twoSeg) != 1 || twoSeg["group/web"] == nil {
		t.Fatalf("unexpected ContourRemotesByHost(2): %+v", twoSeg)
	}
}

func TestListRelationsDiffAndOptionsHelpers(t *testing.T) {
	rel := MakeRelations("team/app", "feat/LMS-42", "Work on it", "LMS-42: title")
	if rel["externalKey"] != "LMS-42" || rel["branch"] != "feat/LMS-42" || rel["repo"] != "team/app" {
		t.Fatalf("unexpected relations: %+v", rel)
	}
	items := []ListItem{
		{ID: "1", Title: "old", UpdatedAt: "2026-12-19T10:00:00Z", Badges: []map[string]any{MakeBadge("ok", "ok", "")}},
		{ID: "2", Title: "new", UpdatedAt: "2026-12-19T11:00:00Z"},
	}
	SortListItemsDesc(items)
	view := BuildListView("Items", "Empty", items)
	rows := view["items"].([]map[string]any)
	if rows[0]["id"] != "2" {
		t.Fatalf("expected newest item first, got %+v", rows)
	}

	snippet := ParseDiffHunk("@@ -10,2 +20,3 @@\n ctx\n-old\n+new")
	if len(snippet) != 3 || snippet[0]["line"] != 20 || snippet[1]["kind"] != "del" || snippet[2]["line"] != 21 {
		t.Fatalf("unexpected diff snippet: %+v", snippet)
	}

	res := BuildOptionsResult(
		[]Option{{Value: "a/b", Group: "a", Suggested: true}},
		[]Option{{Value: "a/b", Group: "a", Unavailable: true}, {Value: "c/d", Group: "c", Unavailable: true}},
		[]Option{{Value: "e/f", Group: "e", Hint: strings.Repeat("x", 400)}},
		"note",
	)
	body := res.Structured.(map[string]any)
	opts := body["options"].([]map[string]any)
	if len(opts) != 3 {
		t.Fatalf("expected 3 deduplicated options, got %d", len(opts))
	}
	if len([]rune(opts[2]["hint"].(string))) != 300 {
		t.Fatalf("expected hint clamped to 300 runes, got %d", len([]rune(opts[2]["hint"].(string))))
	}

	sum, chip := BuildTaskChip("task", 3, 1, "board", true)
	if !strings.Contains(sum, "1 overdue") || !strings.Contains(sum, "stale") {
		t.Fatalf("BuildTaskChip summary = %q", sum)
	}
	segs := chip["segments"].([]map[string]any)
	if chip["tone"] != "bad" || segs[0]["icon"] != "task" || segs[0]["value"] != "3" || segs[0]["view"] != "board" {
		t.Fatalf("unexpected BuildTaskChip payload: %+v", chip)
	}

	needsRes := NeedsResult("need resolution", "Close Issue", "Select resolution", map[string]any{
		"type":       "object",
		"properties": map[string]any{"resolution": map[string]any{"type": "string"}},
	})
	needsObj := needsRes.Structured.(map[string]any)["needs"].(map[string]any)
	if needsObj["title"] != "Close Issue" || needsObj["description"] != "Select resolution" {
		t.Fatalf("unexpected NeedsResult payload: %+v", needsRes.Structured)
	}
}

func TestBuildEventsResultOrder(t *testing.T) {
	res := BuildEventsResult([]EventRow{
		{At: "2026-12-20T10:00:00Z", Key: "b", Item: map[string]any{"key": "b"}},
		{At: "2026-12-20T11:00:00Z", Key: "z", Item: map[string]any{"key": "z"}},
		{At: "2026-12-20T11:00:00Z", Key: "a", Item: map[string]any{"key": "a"}},
	})
	if res.Summary != "3 events" {
		t.Fatalf("Summary = %q, want %q", res.Summary, "3 events")
	}
	events := res.Structured.(map[string]any)["events"].([]map[string]any)
	want := []string{"a", "z", "b"}
	if len(events) != len(want) {
		t.Fatalf("got %d events, want %d", len(events), len(want))
	}
	for i, w := range want {
		if events[i]["key"] != w {
			t.Fatalf("event[%d] key = %v, want %q", i, events[i]["key"], w)
		}
	}
}
