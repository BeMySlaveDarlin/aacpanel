package executor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/hostpaths"
)

func TestPluginDevLifecycleReloadAndStaleCleanup(t *testing.T) {
	isolatePluginEnv(t)
	installFakeSystemdRun(t)

	// Write a stale unlocked dev registration and confirm it is ignored and cleaned up.
	devDir := hostpaths.PluginDev()
	if err := os.MkdirAll(devDir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleRec := filepath.Join(devDir, "stale_acme.json")
	staleLock := filepath.Join(devDir, "stale_acme.lock")
	_ = os.WriteFile(staleRec, []byte(`{"instanceId":"stale_acme","pluginId":"stale","contour":"acme","sourcePath":"/nope"}`), 0o600)
	_ = os.WriteFile(staleLock, nil, 0o600)
	list, err := listActiveDevPlugins()
	if err != nil || len(list) != 0 {
		t.Fatalf("expected stale dev entry ignored, got list=%+v err=%v", list, err)
	}
	if _, err := os.Stat(staleRec); !os.IsNotExist(err) {
		t.Fatalf("expected stale record deleted, got %v", err)
	}

	// Cyrillic contour produces a valid ASCII instance id.
	cyrID := DevInstanceID("gh", "\u0410\u043b\u0433\u043e")
	if !action.PluginInstanceIDValid(cyrID) || !strings.HasPrefix(cyrID, "gh_dev_") {
		t.Fatalf("unexpected dev id for Cyrillic contour: %q", cyrID)
	}

	src := filepath.Join(t.TempDir(), "devplug")
	if err := os.MkdirAll(filepath.Join(src, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"apiVersion":1,"id":"devplug","name":"DevPlug","version":"0.1.0","server":{"command":["bin/server"]},"views":[{"id":"items","title":"Items","kind":"list","tool":"view_items"}]}`
	if err := os.WriteFile(filepath.Join(src, "aacpanel-plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	writeVer := func(label string) {
		t.Helper()
		script := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"devplug","version":"0.1.0"}}}\n' "$id" ;;
    *'"tools/list"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"view_items","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}}\n' "$id" ;;
    *'"view_items"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ok"}],"structuredContent":{"items":[{"id":"1","title":"` + label + `"}]}}}\n' "$id" ;;
  esac
done
`
		if err := os.WriteFile(filepath.Join(src, "bin", "server"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeVer("v1-live")

	readyCh := make(chan string, 1)
	reloadCh := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = RunPluginDev(ctx, PluginDevOptions{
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
	if instID != "devplug_acme" {
		t.Fatalf("instID = %q, want devplug_acme", instID)
	}

	ex := New(nil, "")
	defer ex.ClosePlugins()
	devs, err := ex.PluginOp(context.Background(), action.PluginOpRequest{Op: action.PluginOpDevList})
	if err != nil || len(devs.DevPlugins) != 1 || devs.DevPlugins[0].InstanceID != instID {
		t.Fatalf("PluginOpDevList = (%+v, %v)", devs, err)
	}
	callView := func() string {
		t.Helper()
		resp, err := ex.PluginOp(context.Background(), action.PluginOpRequest{
			Op: action.PluginOpView, InstanceID: instID, PluginID: "devplug", Hash: devs.DevPlugins[0].Hash, Tool: "view_items",
		})
		if err != nil {
			t.Fatal(err)
		}
		var out json.RawMessage = resp.ToolResult
		return string(out)
	}
	if got := callView(); !strings.Contains(got, "v1-live") {
		t.Fatalf("expected v1-live, got %s", got)
	}

	// Second RunPluginDev for the same instance must fail due to exclusive flock.
	if err := RunPluginDev(context.Background(), PluginDevOptions{Dir: src, Contour: "acme"}); err == nil {
		t.Fatal("expected flock conflict for duplicate dev session")
	}

	// Edit plugin source and confirm reload serves v2-live without approval.
	writeVer("v2-live")
	select {
	case <-reloadCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for plugin dev reload")
	}
	if got := callView(); !strings.Contains(got, "v2-live") {
		t.Fatalf("expected v2-live after reload, got %s", got)
	}

	cancel()
	<-done
	if runErr != nil {
		t.Fatalf("RunPluginDev exit err: %v", runErr)
	}
	devs, err = ex.PluginOp(context.Background(), action.PluginOpRequest{Op: action.PluginOpDevList})
	if err != nil || len(devs.DevPlugins) != 0 {
		t.Fatalf("expected dev plugins cleared on exit, got %+v err=%v", devs, err)
	}
}
