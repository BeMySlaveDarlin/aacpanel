package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/plugintools"
)

func TestPluginFilterValuesPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	acmeCfg := filepath.Join(root, ".claude-acme")
	acmeDir := filepath.Join(root, "acme-repo")
	acme, _ := createContour(t, srv, "acme", acmeCfg, acmeDir)

	src := filepath.Join(root, "plugins", "fvplug")
	manifest := map[string]any{
		"apiVersion": 1,
		"id":         "fvplug",
		"name":       "FilterPlug",
		"version":    "0.1.0",
		"server":     map[string]any{"command": []string{"bin/server"}},
		"views": []map[string]any{
			{"id": "prs", "title": "PRs", "kind": "list", "tool": "view_prs", "tab": true, "filterValues": "suggest_values"},
			{"id": "runs", "title": "Runs", "kind": "list", "tool": "view_runs", "tab": true},
		},
	}
	// The suggestions tool answers only for the arguments the host must pass;
	// the view tools answer a list, which is not an options payload.
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"fvplug","version":"0.1.0"}}}\n' "$id" ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"view_prs","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"view_runs","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"suggest_values","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}}\n' "$id" ;;
    *'"arguments":{"field":"author","query":"al","view":"prs"},"name":"suggest_values"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"2 values"}],"structuredContent":{"options":[{"value":"@me","label":"me"},{"value":"u-alex","label":"Alex Kim","hint":"alex@example.org"}]}}}\n' "$id" ;;
    *'"field":"milestone"'*'"name":"suggest_values"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"isError":true,"content":[{"type":"text","text":"bad_filter: unknown field \\"milestone\\""}]}}\n' "$id" ;;
    *'"suggest_values"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"isError":true,"content":[{"type":"text","text":"unexpected arguments"}]}}\n' "$id" ;;
    *'"view_prs"'*|*'"view_runs"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":{"items":[]}}}\n' "$id" ;;
  esac
done
`
	writeShellPlugin(t, src, manifest, script)

	rec := doPluginJSON(t, mux, http.MethodPost, "/api/plugins/install", PluginInstallRequest{Path: src})
	if rec.Code != http.StatusCreated {
		t.Fatalf("install = %d: %s", rec.Code, rec.Body.String())
	}
	var rev PluginReviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rev); err != nil {
		t.Fatal(err)
	}
	if rev.Review.Views[0].FilterValues != "suggest_values" {
		t.Fatalf("review does not show the view's filterValues tool: %+v", rev.Review.Views)
	}
	rec = doPluginJSON(t, mux, http.MethodPost, fmt.Sprintf("/api/plugins/versions/%d/approve", rev.Version.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances", PluginCreateInstanceRequest{PluginID: "fvplug", ProfileID: acme.ID})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &instResp); err != nil {
		t.Fatal(err)
	}
	instID := instResp.Instance.ID
	base := "/api/plugins/instances/" + instID + "/views/"

	r := doPluginJSON(t, mux, http.MethodGet, base+"prs/filter-values?field=author&q=al", nil)
	if r.Code != http.StatusOK {
		t.Fatalf("filter values = %d: %s", r.Code, r.Body.String())
	}
	var out PluginSettingOptionsResponse
	if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Options) != 2 || out.Options[0].Value != "@me" || out.Options[1].Label != "Alex Kim" || out.Options[1].Hint != "alex@example.org" {
		t.Fatalf("filter values answer = %+v", out)
	}

	for _, tc := range []struct {
		path string
		code int
		want string
	}{
		{base + "runs/filter-values?field=author", http.StatusNotFound, "declares no filterValues tool"},
		{base + "gone/filter-values?field=author", http.StatusNotFound, `view \"gone\" not found`},
		{base + "prs/filter-values", http.StatusBadRequest, "field"},
		{base + "prs/filter-values?field=" + strings.Repeat("f", 129), http.StatusBadRequest, "field"},
		{base + "prs/filter-values?field=milestone", http.StatusBadGateway, "bad_filter"},
	} {
		r := doPluginJSON(t, mux, http.MethodGet, tc.path, nil)
		if r.Code != tc.code || !strings.Contains(r.Body.String(), tc.want) {
			t.Fatalf("GET %s = %d %s, want %d naming %q", tc.path, r.Code, r.Body.String(), tc.code, tc.want)
		}
	}

	// The executor itself runs only tools the manifest declares read-only:
	// a view, a filter values tool, the chip, the poll, or a settings option.
	row, err := srv.db.PluginInstanceByID(context.Background(), instID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"suggest_values", "not_declared"} {
		_, err := srv.exec.PluginOp(context.Background(), action.PluginOpRequest{
			Op: action.PluginOpView, InstanceID: row.ID, PluginID: row.PluginID, Hash: row.Hash, Tool: tool,
			Args: map[string]any{"view": "prs", "field": "author", "query": "al"}, Settings: row.Settings,
		})
		if declared := tool == "suggest_values"; (err == nil) != declared {
			t.Fatalf("executor call of %s: err = %v, declared = %v", tool, err, declared)
		}
		if err != nil && !strings.Contains(err.Error(), "not a declared read-only") {
			t.Fatalf("executor refused %s for another reason: %v", tool, err)
		}
	}

	// Suggestions are for the screen: agents get neither the tool nor a policy for it.
	if _, exists := instResp.Instance.ToolPolicy["suggest_values"]; exists {
		t.Fatalf("filter values tool leaked into toolPolicy: %+v", instResp.Instance.ToolPolicy)
	}
	agentCall := doPluginJSON(t, mux, http.MethodPost, "/api/plugins/agent/call", plugintools.CallRequest{
		Agent: "claude", ConfigDir: acmeCfg, CWD: acmeDir, Name: instID + "__suggest_values",
	})
	if agentCall.Code != http.StatusForbidden {
		t.Fatalf("agent call to the filter values tool = %d, want 403: %s", agentCall.Code, agentCall.Body.String())
	}
}
