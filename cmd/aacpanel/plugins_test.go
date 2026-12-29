package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/executor"
	"aacpanel/internal/host"
	"aacpanel/internal/plugin"
	"aacpanel/internal/store"
)

func setupPluginTestEnv(t *testing.T) (*Server, *http.ServeMux, string, string) {
	t.Helper()
	srv, root := profilesServer(t)
	home := t.TempDir()
	t.Cleanup(func() {
		// Restore write permissions on frozen read-only approved copies before TempDir cleanup.
		pluginsRoot := filepath.Join(home, ".aacpanel", "plugins")
		_ = filepath.Walk(pluginsRoot, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if info.IsDir() {
				_ = os.Chmod(path, 0o700)
			} else {
				_ = os.Chmod(path, 0o600)
			}
			return nil
		})
	})
	t.Setenv("HOME", home)
	t.Setenv("AACP_ROOT", filepath.Join(home, ".aacpanel"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))

	binDir := t.TempDir()
	systemdRun := filepath.Join(binDir, "systemd-run")
	script := `#!/bin/sh
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--" ]; then
    shift
    break
  fi
  shift
done
exec "$@"
`
	if err := os.WriteFile(systemdRun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	systemctl := filepath.Join(binDir, "systemctl")
	if err := os.WriteFile(systemctl, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_SYSTEMD_RUN", systemdRun)
	t.Setenv("AACP_SYSTEMCTL", systemctl)

	sock := filepath.Join(binDir, "exec.sock")
	ex := executor.New(nil, "")
	t.Cleanup(ex.ClosePlugins)
	asrv := action.NewServer(sock, ex, 10*time.Second)
	ln, err := asrv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = asrv.Run(ctx, ln)
	}()
	t.Cleanup(func() {
		cancel()
		ln.Close()
		<-done
	})

	srv.exec = action.NewClient(sock, 10*time.Second)
	srv.plugins = newPluginRuntime()
	mux := srv.routes(srv.localGate())
	return srv, mux, root, home
}

func doPluginJSON(t *testing.T, mux *http.ServeMux, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func createContour(t *testing.T, srv *Server, name, configDir, projectPath string) (store.Profile, store.ProfileProject) {
	t.Helper()
	strp := func(v string) *string { return &v }
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatal(err)
	}
	pr, err := srv.db.CreateProfile(context.Background(), store.ProfileEdit{Name: strp(name), ConfigDir: strp(configDir)})
	if err != nil {
		t.Fatal(err)
	}
	grp, err := srv.db.CreateGroup(context.Background(), pr.ID, store.GroupEdit{Name: strp("core")})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := srv.db.CreateProject(context.Background(), grp.ID, store.ProjectEdit{Name: strp("repo"), Path: strp(projectPath)})
	if err != nil {
		t.Fatal(err)
	}
	return pr, proj
}

func writeShellPlugin(t *testing.T, dir string, manifest map[string]any, serverScript string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "icons"), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugin.ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "icon.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "icons", "ok.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M2 8l4 4 8-8"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "server"), []byte(serverScript), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPluginInstallApproveUpdateAndSourceIsolationPG(t *testing.T) {
	srv, mux, root, home := setupPluginTestEnv(t)
	acme, _ := createContour(t, srv, "acme", filepath.Join(root, ".claude-acme"), filepath.Join(root, "repo"))

	src := filepath.Join(root, "plugins", "starter")
	if err := plugin.Scaffold(plugin.ScaffoldOptions{Name: "starter", Dir: src, Build: true}); err != nil {
		t.Fatal(err)
	}

	// Install -> pending review.
	rec := doPluginJSON(t, mux, http.MethodPost, "/api/plugins/install", PluginInstallRequest{Path: src})
	if rec.Code != http.StatusCreated {
		t.Fatalf("install = %d: %s", rec.Code, rec.Body.String())
	}
	var rev PluginReviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rev); err != nil {
		t.Fatal(err)
	}
	if rev.Version.Status != "pending" || len(rev.Review.Views) != 1 || len(rev.Review.Actions) != 1 {
		t.Fatalf("unexpected review: %+v", rev)
	}
	if rev.Review.Actions[0].DefaultAgentPolicy != "ask" {
		t.Fatalf("expected changes action default policy ask, got %q", rev.Review.Actions[0].DefaultAgentPolicy)
	}

	// Approve -> immutable read-only copy at ~/.aacpanel/plugins/<id>/<hash>.
	rec = doPluginJSON(t, mux, http.MethodPost, fmt.Sprintf("/api/plugins/versions/%d/approve", rev.Version.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d: %s", rec.Code, rec.Body.String())
	}
	copyDir := filepath.Join(home, ".aacpanel", "plugins", "starter", rev.Version.Hash)
	if info, err := os.Stat(filepath.Join(copyDir, "aacpanel-plugin.json")); err != nil || info.Mode().Perm()&0o222 != 0 {
		t.Fatalf("approved copy missing or writable: info=%v err=%v", info, err)
	}

	// Serve icon with sandbox CSP.
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/icons/starter", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("icon = %d csp=%q body=%s", rec.Code, rec.Header().Get("Content-Security-Policy"), rec.Body.String())
	}

	// Attach instance to acme contour.
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances", PluginCreateInstanceRequest{
		PluginID: "starter", ProfileID: acme.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create instance = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &instResp); err != nil {
		t.Fatal(err)
	}
	instID := instResp.Instance.ID

	// Call chip, view and action on scaffolded plugin binary.
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances/"+instID+"/chip", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("chip = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances/"+instID+"/views/items", PluginViewRequest{Args: map[string]any{}})
	if rec.Code != http.StatusOK {
		t.Fatalf("view = %d: %s", rec.Code, rec.Body.String())
	}
	var viewResp PluginViewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &viewResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(viewResp.Data), "Sample item") || viewResp.ActionSchemas["ack_item"] == nil {
		t.Fatalf("unexpected view response: %+v", viewResp)
	}

	// Action passes through /api/actions and lands in journal.
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/actions", map[string]any{
		"kind": "plugin.action", "target": instID,
		"params": map[string]any{"tool": "ack_item", "args": map[string]any{"id": "item-1"}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("action = %d: %s", rec.Code, rec.Body.String())
	}
	actions, err := srv.db.Actions(context.Background(), store.ActionsReq{Limit: 10})
	if err != nil || len(actions) == 0 || actions[0].Kind != "plugin.action" || actions[0].Target != instID {
		t.Fatalf("expected plugin.action journal entry, got %+v err=%v", actions, err)
	}

	// Edit source WITHOUT approving: running instance still returns original copy's output.
	mainPath := filepath.Join(src, "main.go")
	mainSrc, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(mainSrc), "Sample item", "Unapproved item", 1)
	if err := os.WriteFile(mainPath, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	buildCmd := exec.Command("go", "build", "-buildvcs=false", "-o", "bin/server", ".")
	buildCmd.Dir = src
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("rebuild failed: %v\n%s", err, out)
	}

	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/views/items", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "Unapproved item") || !strings.Contains(rec.Body.String(), "Sample item") {
		t.Fatalf("unapproved edit leaked into live instance: %d %s", rec.Code, rec.Body.String())
	}

	// Reinstall updated manifest with new action (danger), host, secret and event -> inspect diff.
	manPath := filepath.Join(src, plugin.ManifestFile)
	var man plugin.Manifest
	rawMan, _ := os.ReadFile(manPath)
	_ = json.Unmarshal(rawMan, &man)
	man.Version = "0.2.0"
	man.Network = []string{"api.example.com"}
	man.Secrets = []plugin.SecretSpec{{ID: "token", Title: "Token", Required: false}}
	man.Events = []plugin.EventSpec{{ID: "item_changed", Title: "Item changed", Push: true}}
	man.Actions = append(man.Actions, plugin.ActionSpec{Tool: "purge_items", Title: "Purge items", Changes: true, Danger: true})
	updRaw, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(manPath, updRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/install", PluginInstallRequest{PluginID: "starter"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("reinstall = %d: %s", rec.Code, rec.Body.String())
	}
	var updRev PluginReviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &updRev); err != nil {
		t.Fatal(err)
	}
	if !updRev.Review.IsUpdate || updRev.Review.Diff == nil ||
		len(updRev.Review.Diff.Actions.Added) != 1 ||
		len(updRev.Review.Diff.Network.Added) != 1 ||
		len(updRev.Review.Diff.Secrets.Added) != 1 ||
		len(updRev.Review.Diff.Events.Added) != 1 {
		t.Fatalf("expected full manifest diff, got %+v", updRev.Review.Diff)
	}

	// Source tampered after inspection causes hash_mismatch on approve.
	if err := os.WriteFile(filepath.Join(src, "drift.txt"), []byte("drift"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = doPluginJSON(t, mux, http.MethodPost, fmt.Sprintf("/api/plugins/versions/%d/approve", updRev.Version.ID), nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), pluginErrHashMismatch) {
		t.Fatalf("expected 409 hash_mismatch after drift, got %d: %s", rec.Code, rec.Body.String())
	}

	// Reject leaves original approved version running.
	rec = doPluginJSON(t, mux, http.MethodPost, fmt.Sprintf("/api/plugins/versions/%d/reject", updRev.Version.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reject = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/views/items", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Sample item") {
		t.Fatalf("expected old version still serving after reject, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPluginSettingsSecretContextDangerPageAndFaultsPG(t *testing.T) {
	srv, mux, root, home := setupPluginTestEnv(t)
	projDir := filepath.Join(root, "git-proj")
	acme, _ := createContour(t, srv, "acme", filepath.Join(root, ".claude-acme"), projDir)
	_ = os.MkdirAll(filepath.Join(projDir, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(projDir, ".git", "HEAD"), []byte("ref: refs/heads/feat/plugin\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, ".git", "config"), []byte("[remote \"origin\"]\n\turl = git@example.com:org/git-proj.git\n"), 0o644)

	snapPath := filepath.Join(t.TempDir(), "state.json")
	snap := fmt.Sprintf(`{"at":%d,"sessions":[{"session":"lab","sessionId":"11111111-1111-4111-8111-111111111111","cwd":%q,"branch":"feat/plugin","profile":"acme","agent":"claude"}]}`, time.Now().Unix(), projDir)
	if err := os.WriteFile(snapPath, []byte(snap), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.host = host.NewReader(snapPath)

	// Plugin with settings schema, required secret, ui:// page, danger action, bad view, and crash view.
	src := filepath.Join(root, "plugins", "full")
	manifest := map[string]any{
		"apiVersion": 1,
		"id":         "full",
		"name":       "Full",
		"version":    "0.1.0",
		"icon":       "icon.svg",
		"icons":      map[string]string{"ok": "icons/ok.svg"},
		"server":     map[string]any{"command": []string{"bin/server"}},
		"network":    []string{"api.example.com"},
		"secrets":    []map[string]any{{"id": "token", "title": "API Token", "required": true}},
		"settings": map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"limit"},
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer", "minimum": 1},
			},
		},
		"views": []map[string]any{
			{"id": "info", "title": "Info", "kind": "list", "tool": "view_info", "tab": true},
			{"id": "bad", "title": "Bad", "kind": "list", "tool": "view_bad"},
			{"id": "crash", "title": "Crash", "kind": "list", "tool": "view_crash"},
		},
		"pages": []map[string]any{
			{"id": "dash", "title": "Dashboard", "resource": "ui://full/dash"},
		},
		"actions": []map[string]any{
			{"tool": "drop_all", "title": "Drop all", "changes": true, "danger": true},
			{"tool": "needs_ok", "title": "Needs ok", "changes": true},
			{"tool": "needs_bad", "title": "Needs bad", "changes": true},
		},
	}
	script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{},"resources":{}},"serverInfo":{"name":"full","version":"0.1.0"}}}\n' "$id" ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"view_info","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"view_bad","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"view_crash","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"drop_all","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}},{"name":"needs_ok","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}},{"name":"needs_bad","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":false}}]}}\n' "$id" ;;
    *'"resources/read"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"contents":[{"uri":"ui://full/dash","mimeType":"text/html","text":"<!doctype html><p>hi</p>","_meta":{"ui":{"csp":{"connectDomains":["https://api.example.com","https://evil.example.net"]}}}}]}}\n' "$id" ;;
    *'"view_info"'*)
      sec_len=$(wc -c < "$AACP_PLUGIN_SECRETS_DIR/token" | tr -d ' ')
      ctx_has=$(grep -c 'git-proj.git' "$AACP_PLUGIN_CONTEXT_FILE" || true)
      br_has=$(grep -c 'feat/plugin' "$AACP_PLUGIN_CONTEXT_FILE" || true)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":{"items":[{"id":"1","title":"sec=%s ctx=%s br=%s"}]}}}\n' "$id" "$sec_len" "$ctx_has" "$br_has" ;;
    *'"view_bad"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"bad"}],"structuredContent":{"items":[{"id":"1"}]}}}\n' "$id" ;;
    *'"view_crash"'*)
      echo "boom" >&2
      exit 1 ;;
    *'"drop_all"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"dropped"}]}}\n' "$id" ;;
    *'"needs_ok"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"need resolution"}],"structuredContent":{"needs":{"title":"Resolve","inputSchema":{"type":"object","required":["resolution"],"properties":{"resolution":{"type":"string","title":"Resolution","oneOf":[{"const":"10000","title":"Done"}]}}}}}}}\n' "$id" ;;
    *'"needs_bad"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"bad needs"}],"structuredContent":{"needs":{"inputSchema":{"type":"object","required":["missing"],"properties":{"comment":{"type":"string"}}}}}}}\n' "$id" ;;
  esac
done
`
	writeShellPlugin(t, src, manifest, script)

	rec := doPluginJSON(t, mux, http.MethodPost, "/api/plugins/install", PluginInstallRequest{Path: src})
	if rec.Code != http.StatusCreated {
		t.Fatalf("install full = %d: %s", rec.Code, rec.Body.String())
	}
	var rev PluginReviewResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &rev)
	rec = doPluginJSON(t, mux, http.MethodPost, fmt.Sprintf("/api/plugins/versions/%d/approve", rev.Version.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve full = %d: %s", rec.Code, rec.Body.String())
	}

	// Invalid settings rejected with field path.
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances", PluginCreateInstanceRequest{
		PluginID: "full", ProfileID: acme.ID, Settings: map[string]any{"limit": 0},
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "limit") {
		t.Fatalf("expected invalid_settings with limit path, got %d: %s", rec.Code, rec.Body.String())
	}

	// Valid settings -> status is needs_secret.
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/plugins/instances", PluginCreateInstanceRequest{
		PluginID: "full", ProfileID: acme.ID, Settings: map[string]any{"limit": 3},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create full instance = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &instResp)
	instID := instResp.Instance.ID
	if instResp.Instance.Status.State != pluginStateNeedsSecret {
		t.Fatalf("expected needs_secret status, got %+v", instResp.Instance.Status)
	}

	// Save secret and verify it never appears in API response or Postgres.
	const secretVal = "ultra-secret-token-xyz-999"
	rec = doPluginJSON(t, mux, http.MethodPut, "/api/plugins/instances/"+instID+"/secrets/token", PluginSecretPutRequest{Value: secretVal})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("secret put = %d body=%s", rec.Code, rec.Body.String())
	}
	secFile := filepath.Join(home, ".local", "state", "aacpanel", "secrets", "plugins", instID, "token")
	if fi, err := os.Stat(secFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("secret file missing or wrong mode: %v err=%v", fi, err)
	}

	// View sees secret file length, git remote, and live session branch.
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/views/info", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("view info = %d: %s", rec.Code, rec.Body.String())
	}
	wantSub := fmt.Sprintf("sec=%d ctx=1 br=1", len(secretVal))
	if !strings.Contains(rec.Body.String(), wantSub) || strings.Contains(rec.Body.String(), secretVal) {
		t.Fatalf("unexpected info view output (want %q): %s", wantSub, rec.Body.String())
	}

	// Invalid view response returns 502 invalid_response with field path.
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/views/bad", nil)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), pluginErrInvalidResponse) || !strings.Contains(rec.Body.String(), "items[0].title") {
		t.Fatalf("expected 502 invalid_response with items[0].title, got %d: %s", rec.Code, rec.Body.String())
	}

	// Sandboxed HTML page intersects _meta.ui.csp with manifest.network and omits allow-same-origin.
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/pages/dash", nil)
	csp := rec.Header().Get("Content-Security-Policy")
	if rec.Code != http.StatusOK || !strings.Contains(csp, "sandbox allow-scripts allow-forms") ||
		strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "https://api.example.com") || strings.Contains(csp, "evil.example.net") {
		t.Fatalf("unexpected page response: %d csp=%q body=%s", rec.Code, csp, rec.Body.String())
	}

	// Danger action requires exact confirm title/tool.
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/actions", map[string]any{
		"kind": "plugin.action", "target": instID, "params": map[string]any{"tool": "drop_all"},
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), pluginErrConfirmRequired) {
		t.Fatalf("expected confirm_required, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/actions", map[string]any{
		"kind": "plugin.action", "target": instID, "params": map[string]any{"tool": "drop_all", "confirm": "Drop all"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirmed danger action failed: %d %s", rec.Code, rec.Body.String())
	}

	// Valid needs response passes through intact; malformed needs returns 502 invalid_response.
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/actions", map[string]any{
		"kind": "plugin.action", "target": instID, "params": map[string]any{"tool": "needs_ok"},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"needs"`) || !strings.Contains(rec.Body.String(), `"resolution"`) {
		t.Fatalf("expected valid needs passthrough, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodPost, "/api/actions", map[string]any{
		"kind": "plugin.action", "target": instID, "params": map[string]any{"tool": "needs_bad"},
	})
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), pluginErrInvalidResponse) || !strings.Contains(rec.Body.String(), "needs.title") {
		t.Fatalf("expected 502 invalid_response for malformed needs, got %d: %s", rec.Code, rec.Body.String())
	}

	// Crash sets error status without taking down the panel.
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/views/crash", nil)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), pluginErrCrashed) {
		t.Fatalf("expected crashed status, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"error"`) {
		t.Fatalf("instance should expose error status after crash: %d %s", rec.Code, rec.Body.String())
	}

	// Verify secret never entered Postgres tables.
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{"plugins", "plugin_versions", "plugin_instances", "actions"} {
		var count int
		if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM "+tbl+" WHERE row_to_json("+tbl+")::text LIKE $1", "%"+secretVal+"%").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count > 0 {
			t.Fatalf("secret leaked into table %s", tbl)
		}
	}

	// Deleting instance removes its state, context and secrets directories.
	rec = doPluginJSON(t, mux, http.MethodDelete, "/api/plugins/instances/"+instID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete instance = %d: %s", rec.Code, rec.Body.String())
	}
	for _, dir := range []string{
		filepath.Join(home, ".local", "state", "aacpanel", "plugins", instID),
		filepath.Join(home, ".local", "state", "aacpanel", "plugins-ctx", instID),
		filepath.Join(home, ".local", "state", "aacpanel", "secrets", "plugins", instID),
	} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted, got %v", dir, err)
		}
	}
}

func TestPluginNeedsUpdateStatusPG(t *testing.T) {
	srv, mux, root, _ := setupPluginTestEnv(t)
	acme, _ := createContour(t, srv, "acme", filepath.Join(root, ".claude-acme"), filepath.Join(root, "repo"))
	src := filepath.Join(root, "plugins", "oldapi")
	if err := plugin.Scaffold(plugin.ScaffoldOptions{Name: "oldapi", Dir: src, Build: true}); err != nil {
		t.Fatal(err)
	}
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
		PluginID: "oldapi", ProfileID: acme.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var instResp PluginInstanceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &instResp)
	instID := instResp.Instance.ID

	// Simulate an incompatible future apiVersion in the DB.
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE plugin_versions SET api_version = 99 WHERE id = $1`, rev.Version.ID); err != nil {
		t.Fatal(err)
	}

	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"needs_update"`) {
		t.Fatalf("expected needs_update status on instance, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginJSON(t, mux, http.MethodGet, "/api/plugins/instances/"+instID+"/views/items", nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), pluginErrNeedsUpdate) {
		t.Fatalf("expected 422 needs_update on view, got %d: %s", rec.Code, rec.Body.String())
	}
}
