package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/agy/contract"
)

func TestMain(m *testing.M) {
	if os.Getenv("AGY_CMD_FAKE") == "1" {
		os.Exit(fakeCLIACP())
	}
	os.Exit(m.Run())
}

func fakeCLIACP() int {
	send := func(obj any) {
		b, _ := json.Marshal(obj)
		fmt.Println(string(b))
	}
	raw, err := os.ReadFile(os.Getenv("AGY_CMD_FAKE_SNAP"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	snap, err := contract.Load(raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	const sid = "11111111-2222-4333-8444-555555555555"
	r := bufio.NewReaderSize(os.Stdin, 1<<16)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(line, &msg) == nil && msg.Method != "" {
				switch msg.Method {
				case "initialize":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": snap.Initialize})
				case "session/new":
					res := map[string]any{
						"sessionId":     sid,
						"models":        snap.SessionNew["models"],
						"modes":         snap.SessionNew["modes"],
						"configOptions": snap.SessionNew["configOptions"],
					}
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": res})
				case "session/set_config_option":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"configOptions": snap.SessionNew["configOptions"]}})
				case "session/prompt":
					send(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "OK"}},
						},
					})
					send(map[string]any{
						"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update":    map[string]any{"sessionUpdate": "usage_update", "used": 64, "size": 1048576},
						},
					})
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				case "session/resume":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": sid}})
				case "session/close":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				}
			}
		}
		if err != nil {
			return 0
		}
	}
}

func referenceBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "agy", "contract", "reference.json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func fakeBin(t *testing.T, snap []byte) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	snapPath := filepath.Join(dir, "snap.json")
	if err := os.WriteFile(snapPath, snap, 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "agy")
	script := fmt.Sprintf("#!/bin/sh\nAGY_CMD_FAKE=1 AGY_CMD_FAKE_SNAP=%q exec %q \"$@\"\n", snapPath, self)
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestFastLiveAndBrokenReleaseExitCodes(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ref := referenceBytes(t)
	bin := fakeBin(t, ref)

	// Fast mode exits 0.
	if code := run(bin, "", "", contract.DefaultLiveModel, false, true, false); code != 0 {
		t.Fatalf("fast check exited %d, want 0", code)
	}
	// Live mode on fake server exits 0.
	if code := run(bin, "", "", contract.DefaultLiveModel, true, true, false); code != 0 {
		t.Fatalf("live check exited %d, want 0", code)
	}

	// Missing required mode exits 1 and refuses -write.
	broken := strings.Replace(string(ref), `"accept-edits"`, `"edits-v2"`, -1)
	badBin := fakeBin(t, []byte(broken))
	if code := run(badBin, "", "", contract.DefaultLiveModel, false, true, false); code != 1 {
		t.Fatalf("broken release exited %d, want 1", code)
	}
	if code := run(badBin, "", "", contract.DefaultLiveModel, false, true, true); code != 1 {
		t.Fatalf("broken release with -write exited %d, want 1", code)
	}
}

func TestNoAgyOrMissingSnapshotExitsTwo(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	if code := run(filepath.Join(t.TempDir(), "missing-agy"), "", "", contract.DefaultLiveModel, false, true, false); code != 2 {
		t.Fatalf("missing agy exited %d, want 2", code)
	}
	if code := run("", filepath.Join(t.TempDir(), "missing.json"), "", contract.DefaultLiveModel, false, true, false); code != 2 {
		t.Fatalf("missing snapshot exited %d, want 2", code)
	}
}

func TestSnapshotFileIsNotWrittenAsReference(t *testing.T) {
	snapPath := filepath.Join(t.TempDir(), "snap.json")
	if err := os.WriteFile(snapPath, referenceBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	refPath := filepath.Join(root, "internal", "agy", "contract", "reference.json")
	if err := os.MkdirAll(filepath.Dir(refPath), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{filepath.Join(root, "go.mod"): "module probe\n", refPath: "kept\n"} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)

	if code := run("", snapPath, "", contract.DefaultLiveModel, false, true, true); code != 2 {
		t.Errorf("-write with -snapshot exited %d, want 2", code)
	}
	if body, err := os.ReadFile(refPath); err != nil || string(body) != "kept\n" {
		t.Errorf("reference changed to %q (%v)", body, err)
	}
	if code := run("", snapPath, "", contract.DefaultLiveModel, false, true, false); code != 0 {
		t.Errorf("check of snapshot exited %d, want 0", code)
	}
}
