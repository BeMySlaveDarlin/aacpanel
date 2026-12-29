package plugin

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckScaffoldPasses(t *testing.T) {
	// The starter is built wherever it stands, under a .git that is not one too.
	top := t.TempDir()
	if err := os.Mkdir(filepath.Join(top, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(top, "starter")
	if err := Scaffold(ScaffoldOptions{Name: "starter", Dir: dir, Build: true}); err != nil {
		t.Fatalf("Scaffold: %v", err)
	}
	report := Check(context.Background(), dir, CheckOptions{Timeout: 5 * time.Second})
	var buf bytes.Buffer
	report.WriteText(&buf)
	if !report.Passed {
		t.Fatalf("expected starter plugin to pass check:\n%s", buf.String())
	}
	for _, want := range []string{"manifest", "hash", "server", "tools", "chip", "view:items", "PASS"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("check output missing %q:\n%s", want, buf.String())
		}
	}
}

func TestCheckSkipsRequiredArgViewAndFailsInvalidView(t *testing.T) {
	probeDir := buildProbePlugin(t)

	// Valid view with required arg is skipped, not failed.
	manifestSkip := `{
		"apiVersion": 1,
		"id": "probe",
		"name": "Probe",
		"version": "0.1.0",
		"server": { "command": ["bin/server"] },
		"views": [
			{ "id": "env", "title": "Env", "kind": "list", "tool": "env_view", "tab": true },
			{ "id": "detail", "kind": "card", "tool": "needs_arg" }
		]
	}`
	if err := os.WriteFile(filepath.Join(probeDir, ManifestFile), []byte(manifestSkip), 0o644); err != nil {
		t.Fatal(err)
	}
	report := Check(context.Background(), probeDir, CheckOptions{Timeout: 5 * time.Second})
	var buf bytes.Buffer
	report.WriteText(&buf)
	if !report.Passed {
		t.Fatalf("expected check to pass with skipped arg view:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "SKIP  view:detail") {
		t.Fatalf("expected view:detail to be skipped:\n%s", buf.String())
	}

	// Bad view payload fails with field path.
	manifestBad := `{
		"apiVersion": 1,
		"id": "probe",
		"name": "Probe",
		"version": "0.1.0",
		"server": { "command": ["bin/server", "bad-view"] },
		"views": [
			{ "id": "env", "title": "Env", "kind": "list", "tool": "env_view", "tab": true },
			{ "id": "detail", "kind": "card", "tool": "needs_arg" }
		]
	}`
	if err := os.WriteFile(filepath.Join(probeDir, ManifestFile), []byte(manifestBad), 0o644); err != nil {
		t.Fatal(err)
	}
	badReport := Check(context.Background(), probeDir, CheckOptions{Timeout: 5 * time.Second})
	buf.Reset()
	badReport.WriteText(&buf)
	if badReport.Passed {
		t.Fatalf("expected bad view to fail check:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "items[0].title") {
		t.Fatalf("expected missing field path items[0].title in report:\n%s", buf.String())
	}
}

func TestCheckViewCrossRefsToggleItems(t *testing.T) {
	m := &Manifest{
		Actions: []ActionSpec{
			{Tool: "vpn_up", Title: "VPN up", Changes: true},
			{Tool: "vpn_down", Title: "VPN down", Changes: true},
			{Tool: "tp_login", Title: "Teleport login", Changes: true},
		},
	}
	valid := `{"items":[
		{"id":"vpn","label":"VPN","state":"on","on":{"tool":"vpn_up"},"off":{"tool":"vpn_down"}},
		{"id":"tp","label":"Teleport","state":"off","on":{"tool":"tp_login"},"off":{"tool":"vpn_down"}}
	]}`
	if err := checkViewCrossRefs(m, KindToggle, []byte(valid)); err != nil {
		t.Fatalf("expected valid toggle cross-refs, got %v", err)
	}
	invalid := `{"items":[
		{"id":"vpn","label":"VPN","state":"on","on":{"tool":"vpn_up"},"off":{"tool":"vpn_down"}},
		{"id":"tp","label":"Teleport","state":"off","on":{"tool":"tp_login"},"off":{"tool":"tp_logout"}}
	]}`
	err := checkViewCrossRefs(m, KindToggle, []byte(invalid))
	if err == nil {
		t.Fatal("expected undeclared toggle action error")
	}
	if !strings.Contains(err.Error(), "items[1].off.tool") {
		t.Fatalf("expected error naming items[1].off.tool, got %v", err)
	}
}

func TestCheckViewCrossRefsFilterBlock(t *testing.T) {
	m := &Manifest{
		Actions: []ActionSpec{
			{Tool: FilterSaveTool, Title: "Save filter", Changes: true},
			{Tool: FilterDeleteTool, Title: "Delete filter", Changes: true, Danger: true},
		},
	}
	const filter = `"filter": {"fields": [], "tokens": [], "text": "", "saved": [], "recent": []}`
	for _, tc := range []struct{ kind, raw string }{
		{KindBoard, `{"columns": [], ` + filter + `}`},
		{KindList, `{"items": [], ` + filter + `}`},
	} {
		if err := checkViewCrossRefs(m, tc.kind, []byte(tc.raw)); err != nil {
			t.Fatalf("%s filter block with both actions declared: %v", tc.kind, err)
		}
		err := checkViewCrossRefs(&Manifest{Actions: m.Actions[:1]}, tc.kind, []byte(tc.raw))
		if err == nil || !strings.Contains(err.Error(), `filter: a filter block needs action "delete_filter" declared`) {
			t.Fatalf("%s filter block without delete_filter: %v", tc.kind, err)
		}
		if err := checkViewCrossRefs(&Manifest{}, tc.kind, []byte(strings.Replace(tc.raw, filter, `"title": "x"`, 1))); err != nil {
			t.Fatalf("%s without a filter block needs no filter actions: %v", tc.kind, err)
		}
	}
}
