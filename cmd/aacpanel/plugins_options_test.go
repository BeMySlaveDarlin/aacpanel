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

func TestPluginNetworkSettingsAndOptionsWithoutSecretsPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	acmeCfg := filepath.Join(root, ".claude-acme")
	acmeDir := filepath.Join(root, "acme-repo")
	acme, _ := createContour(t, srv, "acme", acmeCfg, acmeDir)

	src := filepath.Join(root, "plugins", "glplug")
	manifest := map[string]any{
		"apiVersion": 1,
		"id":         "glplug",
		"name":       "GitLab",
		"version":    "0.1.0",
		"server":     map[string]any{"command": []string{"bin/server"}},
		"secrets": []map[string]any{
			{"id": "token", "title": "GitLab token", "required": true},
		},
		"settings": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"baseUrl": map[string]any{
					"type":      "string",
					"format":    "uri",
					"title":     "GitLab URL",
					"x-network": true,
					"x-options": map[string]any{"tool": "list_hosts", "secrets": false},
				},
				"repo": map[string]any{
					"type":      "string",
					"x-options": map[string]any{"tool": "list_repos"},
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
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"glplug","version":"0.1.0"}}}\n' "$id" ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"view_items","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"list_hosts","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"list_repos","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}}\n' "$id" ;;
    *'"list_hosts"'*)
      if [ ! -d "$AACP_PLUGIN_SECRETS_DIR" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{"isError":true,"content":[{"type":"text","text":"missing secrets dir"}]}}\n' "$id"
      elif [ -n "$(ls -A "$AACP_PLUGIN_SECRETS_DIR" 2>/dev/null)" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{"isError":true,"content":[{"type":"text","text":"secrets dir was not empty"}]}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":{"options":[{"value":"https://gitlab.example.local","label":"gitlab.example.local"}]}}}\n' "$id"
      fi ;;
    *'"list_repos"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":{"options":[{"value":"team/app","label":"team/app"}]}}}\n' "$id" ;;
    *'"view_items"'*)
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
	if len(rev.Review.NetworkFromSettings) != 1 || rev.Review.NetworkFromSettings[0].Field != "baseUrl" || rev.Review.NetworkFromSettings[0].Title != "GitLab URL" {
		t.Fatalf("review.networkFromSettings = %+v", rev.Review.NetworkFromSettings)
	}

	verRec := doPluginJSON(t, mux, http.MethodGet, fmt.Sprintf("/api/plugins/versions/%d", rev.Version.ID), nil)
	if verRec.Code != http.StatusOK {
		t.Fatalf("get version = %d: %s", verRec.Code, verRec.Body.String())
	}
	var verRev PluginReviewResponse
	if err := json.Unmarshal(verRec.Body.Bytes(), &verRev); err != nil {
		t.Fatal(err)
	}
	if len(verRev.Review.NetworkFromSettings) != 1 || verRev.Review.NetworkFromSettings[0].Field != "baseUrl" {
		t.Fatalf("version review.networkFromSettings = %+v", verRev.Review.NetworkFromSettings)
	}

	rec = doPluginJSON(t, mux, http.MethodPost, fmt.Sprintf("/api/plugins/versions/%d/approve", rev.Version.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances", PluginCreateInstanceRequest{
		PluginID: "glplug", ProfileID: acme.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &instResp); err != nil {
		t.Fatal(err)
	}
	instID := instResp.Instance.ID
	if len(instResp.Instance.NetworkFromSettings) != 1 || instResp.Instance.NetworkFromSettings[0].Field != "baseUrl" {
		t.Fatalf("instance.networkFromSettings = %+v", instResp.Instance.NetworkFromSettings)
	}
	if len(instResp.Instance.NetworkHosts) != 0 {
		t.Fatalf("expected empty networkHosts before URL set, got %+v", instResp.Instance.NetworkHosts)
	}

	// Options with secrets: false starts the plugin with an empty secrets dir and returns 200.
	hostsRec := doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/settings/baseUrl/options", nil)
	if hostsRec.Code != http.StatusOK {
		t.Fatalf("options baseUrl (secrets:false) = %d, want 200: %s", hostsRec.Code, hostsRec.Body.String())
	}
	var hostsResp PluginSettingOptionsResponse
	if err := json.Unmarshal(hostsRec.Body.Bytes(), &hostsResp); err != nil {
		t.Fatal(err)
	}
	if len(hostsResp.Options) != 1 || hostsResp.Options[0].Value != "https://gitlab.example.local" {
		t.Fatalf("unexpected hosts options: %+v", hostsResp)
	}

	// Other calls on the same instance (default secrets: true and views) must still return 422 needs_secret.
	for _, path := range []string{
		"/api/plugins/instances/" + instID + "/settings/repo/options",
		"/api/plugins/instances/" + instID + "/views/items",
	} {
		r := doPluginJSON(t, mux, http.MethodGet, path, nil)
		if r.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s without secret = %d, want 422: %s", path, r.Code, r.Body.String())
		}
		var errBody PluginErrorResponse
		_ = json.Unmarshal(r.Body.Bytes(), &errBody)
		if errBody.Code != pluginErrNeedsSecret {
			t.Fatalf("%s code = %q, want %q", path, errBody.Code, pluginErrNeedsSecret)
		}
	}

	// PATCH with invalid x-network URL -> 400 invalid_settings naming baseUrl.
	for _, bad := range []string{"not-a-url", "ftp://gitlab.local", "https://"} {
		r := doPluginJSON(t, mux, http.MethodPatch, "/api/plugins/instances/"+instID, map[string]any{
			"settings": map[string]any{"baseUrl": bad},
		})
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "baseUrl") {
			t.Fatalf("PATCH bad baseUrl %q = %d: %s", bad, r.Code, r.Body.String())
		}
	}

	// PATCH with valid http(s) URL populates networkHosts on response and GET.
	patchRec := doPluginJSON(t, mux, http.MethodPatch, "/api/plugins/instances/"+instID, map[string]any{
		"settings": map[string]any{"baseUrl": "https://gitlab.example.local:8443/api"},
	})
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH valid baseUrl = %d: %s", patchRec.Code, patchRec.Body.String())
	}
	var patched PluginInstanceResponse
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if len(patched.Instance.NetworkHosts) != 1 || patched.Instance.NetworkHosts[0].Field != "baseUrl" || patched.Instance.NetworkHosts[0].Host != "gitlab.example.local:8443" {
		t.Fatalf("patched networkHosts = %+v", patched.Instance.NetworkHosts)
	}
	getRec := doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET instance = %d: %s", getRec.Code, getRec.Body.String())
	}
	var gotInst PluginInstanceResponse
	if err := json.Unmarshal(getRec.Body.Bytes(), &gotInst); err != nil {
		t.Fatal(err)
	}
	if len(gotInst.Instance.NetworkHosts) != 1 || gotInst.Instance.NetworkHosts[0].Host != "gitlab.example.local:8443" {
		t.Fatalf("GET networkHosts = %+v", gotInst.Instance.NetworkHosts)
	}
}
