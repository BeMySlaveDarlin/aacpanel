package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/plugintools"
)

func TestPluginSettingOptionsPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	acmeCfg := filepath.Join(root, ".claude-acme")
	acmeDir := filepath.Join(root, "acme-repo")
	acme, _ := createContour(t, srv, "acme", acmeCfg, acmeDir)

	src := filepath.Join(root, "plugins", "optplug")
	manifest := map[string]any{
		"apiVersion": 1,
		"id":         "optplug",
		"name":       "OptPlug",
		"version":    "0.1.0",
		"server":     map[string]any{"command": []string{"bin/server"}},
		"secrets": []map[string]any{
			{"id": "token", "title": "API token", "required": true},
		},
		"settings": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"repo": map[string]any{
					"type":      "string",
					"x-options": map[string]any{"tool": "list_repos"},
				},
				"dupRepo": map[string]any{
					"type":      "string",
					"x-options": map[string]any{"tool": "list_dup"},
				},
				"noLabel": map[string]any{
					"type":      "string",
					"x-options": map[string]any{"tool": "list_nolabel"},
				},
				"tooMany": map[string]any{
					"type":      "string",
					"x-options": map[string]any{"tool": "list_toomany"},
				},
				"missingTool": map[string]any{
					"type":      "string",
					"x-options": map[string]any{"tool": "list_missing"},
				},
				"errTool": map[string]any{
					"type":      "string",
					"x-options": map[string]any{"tool": "list_err"},
				},
				"plainText": map[string]any{
					"type": "string",
				},
			},
		},
		"views": []map[string]any{
			{"id": "items", "title": "Items", "kind": "list", "tool": "view_items"},
		},
	}

	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"optplug","version":"0.1.0"}}}\n' "$id" ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"view_items","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"list_repos","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"list_dup","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"list_nolabel","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"list_toomany","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"list_err","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}}\n' "$id" ;;
    *'"list_repos"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":{"note":"Accessible repositories","options":[{"value":"org/one","label":"org/one","group":"org","hint":"private","suggested":true},{"value":"org/two","label":"org/two","group":"org","hint":"archived","unavailable":true}]}}}\n' "$id" ;;
    *'"list_dup"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"dup"}],"structuredContent":{"options":[{"value":"org/a","label":"A"},{"value":"org/a","label":"A2"}]}}}\n' "$id" ;;
    *'"list_nolabel"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"nolabel"}],"structuredContent":{"options":[{"value":"org/a"}]}}}\n' "$id" ;;
    *'"list_toomany"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"many"}],"structuredContent":{"options":[' "$id"
      i=0
      while [ "$i" -le 1000 ]; do
        [ "$i" -gt 0 ] && printf ','
        printf '{"value":"r%d","label":"R%d"}' "$i" "$i"
        i=$((i + 1))
      done
      printf ']}}}\n' ;;
    *'"list_err"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"isError":true,"content":[{"type":"text","text":"upstream denied"}]}}\n' "$id" ;;
  esac
done
`
	writeShellPlugin(t, src, manifest, script)

	rec := doPluginJSON(t, mux, http.MethodPost, "/api/plugins/install", PluginInstallRequest{Path: src})
	if rec.Code != http.StatusCreated {
		t.Fatalf("install = %d: %s", rec.Code, rec.Body.String())
	}
	var rev PluginReviewResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &rev)
	rec = doPluginJSON(t, mux, http.MethodPost, fmt.Sprintf("/api/plugins/versions/%d/approve", rev.Version.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances", PluginCreateInstanceRequest{
		PluginID: "optplug", ProfileID: acme.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &instResp)
	instID := instResp.Instance.ID

	// x-options tools must not appear in default toolPolicy or agent tool lookup.
	if _, exists := instResp.Instance.ToolPolicy["list_repos"]; exists {
		t.Fatalf("x-options tool leaked into toolPolicy: %+v", instResp.Instance.ToolPolicy)
	}
	agentToolsRec := doPluginJSON(t, mux, http.MethodPost, "/api/plugins/agent/tools", plugintools.LookupRequest{
		Agent: "claude", ConfigDir: acmeCfg, CWD: acmeDir, IncludeSchema: true,
	})
	if agentToolsRec.Code != http.StatusOK {
		t.Fatalf("agent tools = %d: %s", agentToolsRec.Code, agentToolsRec.Body.String())
	}
	var agentTools plugintools.LookupResponse
	if err := json.Unmarshal(agentToolsRec.Body.Bytes(), &agentTools); err != nil {
		t.Fatal(err)
	}
	if len(agentTools.Tools) != 1 || agentTools.Tools[0].Tool != "view_items" {
		t.Fatalf("expected only view_items exposed to agents, got %+v", agentTools.Tools)
	}
	agentCallRec := doPluginJSON(t, mux, http.MethodPost, "/api/plugins/agent/call", plugintools.CallRequest{
		Agent: "claude", ConfigDir: acmeCfg, CWD: acmeDir, Name: instID + "__list_repos",
	})
	if agentCallRec.Code != http.StatusForbidden {
		t.Fatalf("agent call to x-options tool = %d, want 403: %s", agentCallRec.Code, agentCallRec.Body.String())
	}

	// Field without x-options and unknown field -> 404.
	for _, field := range []string{"plainText", "unknownField"} {
		r := doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/settings/"+field+"/options", nil)
		if r.Code != http.StatusNotFound {
			t.Fatalf("options for %s = %d, want 404: %s", field, r.Code, r.Body.String())
		}
	}

	// Missing required secret -> 422 needs_secret.
	r := doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/settings/repo/options", nil)
	if r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("options without secret = %d, want 422: %s", r.Code, r.Body.String())
	}
	var errBody PluginErrorResponse
	_ = json.Unmarshal(r.Body.Bytes(), &errBody)
	if errBody.Code != pluginErrNeedsSecret {
		t.Fatalf("options without secret code = %q, want %q", errBody.Code, pluginErrNeedsSecret)
	}

	// Set the required secret.
	secRec := doPluginJSON(t, mux, http.MethodPut, "/api/plugins/instances/"+instID+"/secrets/token", PluginSecretPutRequest{Value: "secret-opt-token"})
	if secRec.Code != http.StatusOK {
		t.Fatalf("put secret = %d: %s", secRec.Code, secRec.Body.String())
	}

	// Success.
	r = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/settings/repo/options", nil)
	if r.Code != http.StatusOK {
		t.Fatalf("options repo = %d: %s", r.Code, r.Body.String())
	}
	var optResp PluginSettingOptionsResponse
	if err := json.Unmarshal(r.Body.Bytes(), &optResp); err != nil {
		t.Fatal(err)
	}
	if optResp.Note != "Accessible repositories" || len(optResp.Options) != 2 {
		t.Fatalf("unexpected options response: %+v", optResp)
	}
	if optResp.Options[0].Value != "org/one" || !optResp.Options[0].Suggested || optResp.Options[0].Group != "org" || optResp.Options[0].Hint != "private" {
		t.Fatalf("unexpected first option: %+v", optResp.Options[0])
	}
	if !optResp.Options[1].Unavailable || optResp.Options[1].Hint != "archived" {
		t.Fatalf("unexpected second option: %+v", optResp.Options[1])
	}

	// Missing tool in tools/list -> 502 with clear message.
	r = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/settings/missingTool/options", nil)
	if r.Code != http.StatusBadGateway || !strings.Contains(r.Body.String(), "list_missing") {
		t.Fatalf("missing tool = %d: %s", r.Code, r.Body.String())
	}

	// Invalid responses (duplicate value, missing label, >1000 options) and tool isError -> 502.
	for _, tc := range []struct {
		field string
		want  string
	}{
		{"dupRepo", "options[1].value"},
		{"noLabel", "options[0].label"},
		{"tooMany", "options"},
		{"errTool", "upstream denied"},
	} {
		r := doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/settings/"+tc.field+"/options", nil)
		if r.Code != http.StatusBadGateway || !strings.Contains(r.Body.String(), tc.want) {
			t.Fatalf("%s = %d (want 502 containing %q): %s", tc.field, r.Code, tc.want, r.Body.String())
		}
	}

	// PATCH validates against JSON Schema only, not against dynamic options.
	patchRec := doPluginJSON(t, mux, http.MethodPatch, "/api/plugins/instances/"+instID, map[string]any{
		"settings": map[string]any{"repo": "org/not-in-list"},
	})
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH with unlisted x-options value = %d: %s", patchRec.Code, patchRec.Body.String())
	}
}
