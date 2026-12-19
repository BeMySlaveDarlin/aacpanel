package plugin

import (
	"strings"
	"testing"
)

func boolPtr(b bool) *bool { return &b }

func TestReconcileTools(t *testing.T) {
	manifest := &Manifest{
		APIVersion: 1,
		ID:         "demo",
		Name:       "Demo",
		Version:    "0.1.0",
		Server:     ServerSpec{Command: []string{"bin/server"}},
		Chip:       &ChipSpec{Tool: "view_chip"},
		Views:      []ViewSpec{{ID: "items", Kind: KindList, Tool: "view_items"}},
		Actions:    []ActionSpec{{Tool: "rerun_ci", Title: "Rerun CI", Changes: true}},
		Poll:       &PollSpec{EveryMin: 5},
	}
	good := []MCPTool{
		{Name: "view_chip", Annotations: &MCPToolAnnotations{ReadOnlyHint: boolPtr(true)}},
		{Name: "view_items", Annotations: &MCPToolAnnotations{ReadOnlyHint: boolPtr(true)}},
		{Name: "poll_events", Annotations: &MCPToolAnnotations{ReadOnlyHint: boolPtr(true)}},
		{Name: "rerun_ci", Annotations: &MCPToolAnnotations{ReadOnlyHint: boolPtr(false)}},
	}
	if err := ReconcileTools(manifest, good); err != nil {
		t.Fatalf("expected matching tools to pass: %v", err)
	}

	cases := []struct {
		name     string
		tools    []MCPTool
		wantTool string
	}{
		{
			name:     "missing view tool",
			tools:    []MCPTool{good[0], good[2], good[3]},
			wantTool: "view_items",
		},
		{
			name:     "missing chip tool",
			tools:    []MCPTool{good[1], good[2], good[3]},
			wantTool: "view_chip",
		},
		{
			name:     "missing action tool",
			tools:    []MCPTool{good[0], good[1], good[2]},
			wantTool: "rerun_ci",
		},
		{
			name: "view missing readOnlyHint",
			tools: []MCPTool{
				good[0],
				{Name: "view_items"},
				good[2],
				good[3],
			},
			wantTool: "view_items",
		},
		{
			name: "chip readOnlyHint false",
			tools: []MCPTool{
				{Name: "view_chip", Annotations: &MCPToolAnnotations{ReadOnlyHint: boolPtr(false)}},
				good[1],
				good[2],
				good[3],
			},
			wantTool: "view_chip",
		},
		{
			name: "mutating action marked readOnly",
			tools: []MCPTool{
				good[0],
				good[1],
				good[2],
				{Name: "rerun_ci", Annotations: &MCPToolAnnotations{ReadOnlyHint: boolPtr(true)}},
			},
			wantTool: "rerun_ci",
		},
		{
			name:     "undeclared server tool",
			tools:    append(append([]MCPTool{}, good...), MCPTool{Name: "secret_debug"}),
			wantTool: "secret_debug",
		},
		{
			name:     "duplicate server tool",
			tools:    append(append([]MCPTool{}, good...), good[1]),
			wantTool: "view_items",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ReconcileTools(manifest, tc.tools)
			if err == nil {
				t.Fatalf("expected error naming %q, got nil", tc.wantTool)
			}
			if !strings.Contains(err.Error(), tc.wantTool) {
				t.Fatalf("error %q does not name tool %q", err.Error(), tc.wantTool)
			}
		})
	}

	optManifest := &Manifest{
		APIVersion: 1,
		ID:         "demo",
		Name:       "Demo",
		Version:    "0.1.0",
		Server:     ServerSpec{Command: []string{"bin/server"}},
		Views:      []ViewSpec{{ID: "items", Kind: KindList, Tool: "view_items"}},
		Settings: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"repo": map[string]any{"type": "string", "x-options": map[string]any{"tool": "list_repos"}},
			},
		},
	}
	baseView := MCPTool{Name: "view_items", Annotations: &MCPToolAnnotations{ReadOnlyHint: boolPtr(true)}}
	if err := ReconcileTools(optManifest, []MCPTool{baseView, {Name: "list_repos", Annotations: &MCPToolAnnotations{ReadOnlyHint: boolPtr(true)}}}); err != nil {
		t.Fatalf("read-only x-options tool should pass reconcile: %v", err)
	}
	if err := ReconcileTools(optManifest, []MCPTool{baseView}); err != nil {
		t.Fatalf("omitted x-options tool should be deferred to call time, got: %v", err)
	}
	if err := ReconcileTools(optManifest, []MCPTool{baseView, {Name: "list_repos"}}); err == nil || !strings.Contains(err.Error(), "list_repos") {
		t.Fatalf("non-readOnly x-options tool should fail reconcile, got: %v", err)
	}
}
