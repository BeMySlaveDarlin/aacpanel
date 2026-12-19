package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/executor"
)

func TestPluginDevOverlayReloadAndAPIRefusesDevPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	acme, _ := createContour(t, srv, "acme", filepath.Join(root, ".claude-acme"), filepath.Join(root, "repo"))

	src := filepath.Join(root, "dev-src")
	manifest := map[string]any{
		"apiVersion": 1,
		"id":         "devapi",
		"name":       "DevAPI",
		"version":    "0.1.0",
		"server":     map[string]any{"command": []string{"bin/server"}},
		"views": []map[string]any{
			{"id": "items", "title": "Items", "kind": "list", "tool": "view_items", "tab": true},
		},
	}
	makeScript := func(label string) string {
		return `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"devapi","version":"0.1.0"}}}\n' "$id" ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"view_items","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}}\n' "$id" ;;
    *'"view_items"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":{"items":[{"id":"1","title":"` + label + `"}]}}}\n' "$id" ;;
  esac
done
`
	}
	writeShellPlugin(t, src, manifest, makeScript("first-build"))

	readyCh := make(chan string, 1)
	reloadCh := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- executor.RunPluginDev(ctx, executor.PluginDevOptions{
			Dir:          src,
			Contour:      "acme",
			PollInterval: 50 * time.Millisecond,
			OnReady:      func(id, hash string) { readyCh <- id },
			OnReload:     func(id, hash string) { reloadCh <- hash },
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	instID := <-readyCh

	// Panel lists the dev plugin immediately without install or approve.
	rec := doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("instances = %d: %s", rec.Code, rec.Body.String())
	}
	var listResp PluginInstancesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Instances) != 1 || listResp.Instances[0].ID != instID || !listResp.Instances[0].Dev || listResp.Instances[0].ProfileID != acme.ID {
		t.Fatalf("unexpected dev instances list: %+v", listResp.Instances)
	}

	// View serves first-build.
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/views/items", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "first-build") {
		t.Fatalf("first dev view = %d: %s", rec.Code, rec.Body.String())
	}

	// Editing source reloads plugin and view serves second-build.
	if err := os.WriteFile(filepath.Join(src, "bin", "server"), []byte(makeScript("second-build")), 0o755); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reloadCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dev reload")
	}
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/views/items", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "second-build") {
		t.Fatalf("reloaded dev view = %d: %s", rec.Code, rec.Body.String())
	}

	// Dev mode cannot be enabled, patched or deleted through the service API or executor action protocol.
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/dev", map[string]any{"path": src, "contour": "acme"})
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/plugins/dev = %d, want 404/405", rec.Code)
	}
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/install", map[string]any{"path": src, "dev": true})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("install with dev=true = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances", map[string]any{"pluginId": "devapi", "profileId": acme.ID, "dev": true})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("create instance with dev=true = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodDelete, "/api/plugins/instances/"+instID, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete dev instance = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	badReq := action.Request{
		ID:       "dev-bad",
		Ask:      action.AskPlugin,
		PluginOp: &action.PluginOpRequest{Op: "dev_register", SourcePath: src},
	}
	if err := badReq.Validate(); err == nil {
		t.Fatal("expected unknown dev_register op rejected by action.Request.Validate")
	}
}
