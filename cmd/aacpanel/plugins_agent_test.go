package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/executor"
	"aacpanel/internal/plugintools"
)

func TestPluginAgentToolsPoliciesExposureDevAndCallsPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	acmeCfg := filepath.Join(root, ".claude-acme")
	acmeDir := filepath.Join(root, "acme-repo")
	otherCfg := filepath.Join(root, ".claude-other")
	otherDir := filepath.Join(root, "other-repo")
	acme, _ := createContour(t, srv, "acme", acmeCfg, acmeDir)
	createContour(t, srv, "other", otherCfg, otherDir)

	localMux := mux
	pubMux := srv.routes(srv.publicGate())

	src := filepath.Join(root, "plugins", "agplug")
	manifest := map[string]any{
		"apiVersion": 1,
		"id":         "agplug",
		"name":       "AgPlug",
		"version":    "0.1.0",
		"server":     map[string]any{"command": []string{"bin/server"}},
		"views": []map[string]any{
			{"id": "items", "title": "Items", "kind": "list", "tool": "view_items", "tab": true},
		},
		"actions": []map[string]any{
			{"tool": "rerun_ci", "title": "Rerun CI", "changes": true},
			{"tool": "merge_pr", "title": "Merge PR", "changes": true, "danger": true},
		},
	}
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"agplug","version":"0.1.0"}}}\n' "$id" ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"view_items","description":"List items","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"rerun_ci","description":"Rerun workflow","inputSchema":{"type":"object","properties":{"runId":{"type":"string"}}}},{"name":"merge_pr","description":"Merge PR","inputSchema":{"type":"object"}}]}}\n' "$id" ;;
    *'"view_items"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":{"items":[{"id":"1","title":"Item 1"}]}}}\n' "$id" ;;
    *'"rerun_ci"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"rerun queued"}]}}\n' "$id" ;;
    *'"merge_pr"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"merged"}]}}\n' "$id" ;;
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
		PluginID: "agplug", ProfileID: acme.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &instResp)
	instID := instResp.Instance.ID

	lookup := func(cfg, cwd, conv string) plugintools.LookupResponse {
		t.Helper()
		rec := doPluginJSON(t, localMux, http.MethodPost, "/api/plugins/agent/tools", plugintools.LookupRequest{
			Agent: "claude", ConfigDir: cfg, CWD: cwd, Conversation: conv, IncludeSchema: true,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("agent tools = %d: %s", rec.Code, rec.Body.String())
		}
		var out plugintools.LookupResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. Default policies: view=allow, changes=ask, danger=off (omitted).
	got := lookup(acmeCfg, acmeDir, "conv-1")
	byName := map[string]string{}
	for _, tl := range got.Tools {
		byName[tl.Name] = tl.Policy
	}
	if byName[instID+"__view_items"] != plugintools.PolicyAllow ||
		byName[instID+"__rerun_ci"] != plugintools.PolicyAsk {
		t.Fatalf("unexpected default policies: %+v", byName)
	}
	if _, exists := byName[instID+"__merge_pr"]; exists {
		t.Fatalf("danger tool must be omitted by default: %+v", byName)
	}

	// 2. Public listener does not expose agent endpoints.
	pubRec := doPluginJSON(t, pubMux, http.MethodPost, "/api/plugins/agent/tools", plugintools.LookupRequest{Agent: "claude", ConfigDir: acmeCfg, CWD: acmeDir})
	if pubRec.Code != http.StatusNotFound && pubRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("public gate must not expose /api/plugins/agent/tools, got %d", pubRec.Code)
	}

	// 3. Peer conversation refused.
	peerRec := doPluginJSON(t, localMux, http.MethodPost, "/api/plugins/agent/tools", plugintools.LookupRequest{Conversation: "peer:chibi", ConfigDir: acmeCfg})
	if peerRec.Code != http.StatusForbidden {
		t.Fatalf("peer lookup = %d, want 403", peerRec.Code)
	}

	// 4. Other contour sees nothing from acme.
	if other := lookup(otherCfg, otherDir, "conv-2"); len(other.Tools) != 0 {
		t.Fatalf("other contour saw acme tools: %+v", other.Tools)
	}
	crossCall := doPluginJSON(t, localMux, http.MethodPost, "/api/plugins/agent/call", plugintools.CallRequest{
		Agent: "claude", ConfigDir: otherCfg, CWD: otherDir, Name: instID + "__view_items",
	})
	if crossCall.Code != http.StatusForbidden {
		t.Fatalf("cross-contour call = %d, want 403: %s", crossCall.Code, crossCall.Body.String())
	}

	// 5. Disabled (off) tool call refused.
	offCall := doPluginJSON(t, localMux, http.MethodPost, "/api/plugins/agent/call", plugintools.CallRequest{
		Agent: "claude", ConfigDir: acmeCfg, CWD: acmeDir, Name: instID + "__merge_pr",
	})
	if offCall.Code != http.StatusForbidden {
		t.Fatalf("off tool call = %d, want 403: %s", offCall.Code, offCall.Body.String())
	}

	// 6. Calling view tool works; calling action tool works and journals argKeys only.
	viewCall := doPluginJSON(t, localMux, http.MethodPost, "/api/plugins/agent/call", plugintools.CallRequest{
		Agent: "claude", ConfigDir: acmeCfg, CWD: acmeDir, Session: "lead", Name: instID + "__view_items",
	})
	if viewCall.Code != http.StatusOK || !strings.Contains(viewCall.Body.String(), "Item 1") {
		t.Fatalf("view call = %d: %s", viewCall.Code, viewCall.Body.String())
	}
	actCall := doPluginJSON(t, localMux, http.MethodPost, "/api/plugins/agent/call", plugintools.CallRequest{
		Agent: "claude", ConfigDir: acmeCfg, CWD: acmeDir, Session: "lead", Name: instID + "__rerun_ci",
		Args: map[string]any{"runId": "super-secret-value-42"},
	})
	if actCall.Code != http.StatusOK || !strings.Contains(actCall.Body.String(), "rerun queued") {
		t.Fatalf("action call = %d: %s", actCall.Code, actCall.Body.String())
	}
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var journalRaw string
	if err := pool.QueryRow(t.Context(), `SELECT params::text FROM actions WHERE target = $1 ORDER BY id DESC LIMIT 1`, instID).Scan(&journalRaw); err != nil {
		t.Fatalf("read journal row: %v", err)
	}
	var journalParams struct {
		ArgKeys []string `json:"argKeys"`
	}
	if err := json.Unmarshal([]byte(journalRaw), &journalParams); err != nil {
		t.Fatalf("parse journal params %q: %v", journalRaw, err)
	}
	if len(journalParams.ArgKeys) != 1 || journalParams.ArgKeys[0] != "runId" || strings.Contains(journalRaw, "super-secret-value-42") {
		t.Fatalf("journal must keep argKeys only, got: %s", journalRaw)
	}

	// 7. Changing toolPolicy updates exposed list immediately.
	rec = doPluginJSON(t, mux, http.MethodPatch, "/api/plugins/instances/"+instID, map[string]any{
		"toolPolicy": map[string]string{"rerun_ci": "off", "merge_pr": "ask"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch policy = %d: %s", rec.Code, rec.Body.String())
	}
	got = lookup(acmeCfg, acmeDir, "conv-1")
	byName = map[string]string{}
	for _, tl := range got.Tools {
		byName[tl.Name] = tl.Policy
	}
	if _, exists := byName[instID+"__rerun_ci"]; exists {
		t.Fatalf("rerun_ci must be removed after policy=off: %+v", byName)
	}
	if byName[instID+"__merge_pr"] != plugintools.PolicyAsk {
		t.Fatalf("merge_pr policy = %q, want ask", byName[instID+"__merge_pr"])
	}

	// 8. exposeToAgents=false removes all tools of the instance.
	rec = doPluginJSON(t, mux, http.MethodPatch, "/api/plugins/instances/"+instID, map[string]any{
		"exposeToAgents": false,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch expose = %d: %s", rec.Code, rec.Body.String())
	}
	if got = lookup(acmeCfg, acmeDir, "conv-1"); len(got.Tools) != 0 {
		t.Fatalf("exposeToAgents=false must remove all tools: %+v", got.Tools)
	}

	// 9. Dev plugin overlay is exposed to agents on its contour.
	devSrc := filepath.Join(root, "dev-agent-src")
	devManifest := map[string]any{
		"apiVersion": 1,
		"id":         "devag",
		"name":       "DevAg",
		"version":    "0.1.0",
		"server":     map[string]any{"command": []string{"bin/server"}},
		"views":      []map[string]any{{"id": "items", "title": "Items", "kind": "list", "tool": "view_items"}},
	}
	writeShellPlugin(t, devSrc, devManifest, script)
	if err := os.Chmod(filepath.Join(devSrc, "bin", "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	readyCh := make(chan string, 1)
	dctx, dcancel := context.WithCancel(context.Background())
	ddone := make(chan error, 1)
	go func() {
		ddone <- executor.RunPluginDev(dctx, executor.PluginDevOptions{
			Dir: devSrc, Contour: "acme", PollInterval: 50 * time.Millisecond,
			OnReady: func(id, _ string) { readyCh <- id },
		})
	}()
	t.Cleanup(func() { dcancel(); <-ddone })
	devID := <-readyCh
	got = lookup(acmeCfg, acmeDir, "conv-1")
	if len(got.Tools) != 1 || got.Tools[0].Name != devID+"__view_items" {
		t.Fatalf("expected dev plugin tool %s__view_items, got %+v", devID, got.Tools)
	}
}
