package check

import (
	"reflect"
	"testing"
)

func TestClaudeReleaseComparison(t *testing.T) {
	cases := []struct {
		a, b string
		want any
	}{
		{"2.1.358", "2.1.335", float64(1)},
		{"2.1.335", "2.1.335", float64(0)},
		{"2.1.352", "2.1.357", float64(-1)},
		{"2.1.10", "2.1.9", float64(1)},
		{"2.1.9", "2.1.10", float64(-1)},
		{"2.1.358", "2.1.358-rc.1", float64(0)},
		{"", "2.1.335", nil},
		{"v2.1.358", "2.1.335", nil},
		{"bad", "2.1.335", nil},
	}
	calls := make([][]any, len(cases))
	for i, c := range cases {
		calls[i] = []any{c.a, c.b}
	}
	got := runModuleJS(t, "src/screens/programs.js", "compareRelease", calls)
	for i, c := range cases {
		if !reflect.DeepEqual(got[i], c.want) {
			t.Errorf("compareRelease(%q, %q) = %#v, want %#v", c.a, c.b, got[i], c.want)
		}
	}
}

func TestClaudeProgramsView(t *testing.T) {
	execOK := map[string]any{"available": true, "kinds": []string{"claude.update"}}
	execOff := map[string]any{"available": false, "reason": "executor offline"}

	cases := []struct {
		name   string
		claude any
		exec   any
		want   map[string]any
	}{
		{
			"outdated on latest with schedule off",
			map[string]any{"version": "2.1.335", "latest": "2.1.357", "channel": "latest"},
			execOK,
			map[string]any{"version": "2.1.335", "channel": "latest", "schedule": "Auto-update off", "hint": "", "newer": "2.1.357", "checkTitle": "", "canUpdate": true, "updateTitle": ""},
		},
		{
			"outdated on stable with refresh error and schedule on",
			map[string]any{"version": "2.1.335", "latest": "2.1.352", "channel": "stable", "latestError": "release channel answered 503", "autoUpdate": true},
			execOK,
			map[string]any{"version": "2.1.335", "channel": "stable", "schedule": "Auto-update daily", "hint": "", "newer": "2.1.352", "checkTitle": "release channel answered 503", "canUpdate": true, "updateTitle": ""},
		},
		{
			"rejected release matching latest does not prompt update",
			map[string]any{"version": "2.1.335", "latest": "2.1.357", "channel": "latest", "rejected": "2.1.357", "autoUpdate": true},
			execOK,
			map[string]any{"version": "2.1.335", "channel": "latest", "schedule": "Auto-update daily", "hint": "2.1.357 did not pass the feed check, stayed on 2.1.335", "newer": "", "checkTitle": "", "canUpdate": true, "updateTitle": ""},
		},
		{
			"newer release supersedes rejected release",
			map[string]any{"version": "2.1.335", "latest": "2.1.358", "channel": "latest", "rejected": "2.1.357", "autoUpdate": true},
			execOK,
			map[string]any{"version": "2.1.335", "channel": "latest", "schedule": "Auto-update daily", "hint": "", "newer": "2.1.358", "checkTitle": "", "canUpdate": true, "updateTitle": ""},
		},
		{
			"installed equals rejected when rollback skipped",
			map[string]any{"version": "2.1.357", "latest": "2.1.357", "channel": "latest", "rejected": "2.1.357"},
			execOK,
			map[string]any{"version": "2.1.357", "channel": "latest", "schedule": "Auto-update off", "hint": "Up to date · latest channel", "newer": "", "checkTitle": "", "canUpdate": true, "updateTitle": ""},
		},
		{
			"up to date",
			map[string]any{"version": "2.1.358", "latest": "2.1.358", "channel": "latest"},
			execOK,
			map[string]any{"version": "2.1.358", "channel": "latest", "schedule": "Auto-update off", "hint": "Up to date · latest channel", "newer": "", "checkTitle": "", "canUpdate": true, "updateTitle": ""},
		},
		{
			"ahead of stable",
			map[string]any{"version": "2.1.357", "latest": "2.1.352", "channel": "stable"},
			execOK,
			map[string]any{"version": "2.1.357", "channel": "stable", "schedule": "Auto-update off", "hint": "Up to date · stable channel", "newer": "", "checkTitle": "", "canUpdate": true, "updateTitle": ""},
		},
		{
			"channel unavailable",
			map[string]any{"version": "2.1.335", "channel": "latest", "latestError": "release check timed out"},
			execOK,
			map[string]any{"version": "2.1.335", "channel": "latest", "schedule": "Auto-update off", "hint": "Could not check the latest channel", "newer": "", "checkTitle": "release check timed out", "canUpdate": true, "updateTitle": ""},
		},
		{
			"non-native install",
			map[string]any{"version": "2.1.335", "nonNative": true},
			execOK,
			map[string]any{"version": "2.1.335", "channel": "latest", "schedule": "", "hint": "Not from the native installer · updates are not checked here", "newer": "", "checkTitle": "", "canUpdate": false, "updateTitle": "Only native Claude installations can be updated here"},
		},
		{
			"missing state",
			nil,
			execOK,
			map[string]any{"version": "unknown", "channel": "latest", "schedule": "", "hint": "Not installed natively", "newer": "", "checkTitle": "", "canUpdate": true, "updateTitle": ""},
		},
		{
			"old or unavailable executor",
			map[string]any{"version": "2.1.335", "latest": "2.1.357", "channel": "latest"},
			execOff,
			map[string]any{"version": "2.1.335", "channel": "latest", "schedule": "Auto-update off", "hint": "", "newer": "2.1.357", "checkTitle": "", "canUpdate": false, "updateTitle": "executor offline"},
		},
	}

	calls := make([][]any, len(cases))
	for i, c := range cases {
		calls[i] = []any{c.claude, c.exec}
	}
	got := runModuleJS(t, "src/screens/programs.js", "claudeView", calls)
	for i, c := range cases {
		if !reflect.DeepEqual(got[i], c.want) {
			t.Errorf("%s:\n got  %#v\n want %#v", c.name, got[i], c.want)
		}
	}
}

func TestVisibleAgents(t *testing.T) {
	cases := []struct {
		in   any
		want []any
	}{
		{nil, []any{"codex", "claude", "agy"}},
		{[]any{}, []any{"codex", "claude", "agy"}},
		{[]any{"agy"}, []any{"agy"}},
		{[]any{"claude", "agy"}, []any{"claude", "agy"}},
		{[]any{"codex"}, []any{"codex"}},
		{[]any{"other"}, []any{}},
	}
	calls := make([][]any, len(cases))
	for i, c := range cases {
		calls[i] = []any{c.in}
	}
	got := runModuleJS(t, "src/screens/programs.js", "visibleAgents", calls)
	for i, c := range cases {
		if !reflect.DeepEqual(got[i], c.want) {
			t.Errorf("visibleAgents(%#v) = %#v, want %#v", c.in, got[i], c.want)
		}
	}
}
