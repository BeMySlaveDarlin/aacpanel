package launcher

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"aacpanel/internal/codex"
	"aacpanel/internal/stream"
)

func TestFreeNameReservesLiveCodexTitlesAndTmuxNames(t *testing.T) {
	fakeProc(t, fproc{pid: 200, comm: "claude", args: []string{"claude", "-n", "shop"}})
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	tmux := filepath.Join(t.TempDir(), "tmux")
	if err := os.WriteFile(tmux, []byte("#!/bin/sh\n[ \"$1\" = list-sessions ] && printf 'shop-3\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tmuxEnv, tmux)
	const thread = "019a2000-0000-7000-8000-000000000001"
	state := codex.State{Summary: stream.Summary{Name: codex.SessionName(thread), SessionID: thread, Holder: os.Getpid()},
		Agent: codex.Agent, Title: "shop-2"}
	put := func() {
		t.Helper()
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stream.StatePath(thread), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put()
	if name, err := FreeName("shop"); err != nil || name != "shop-4" {
		t.Fatalf("name = %q, %v; live names must be reserved across agents", name, err)
	}
	if takenNames(thread)["shop-2"] {
		t.Fatal("a Codex terminal reserves its own thread's title")
	}
	state.Holder = 0
	put()
	if name, err := FreeName("shop"); err != nil || name != "shop-2" {
		t.Fatalf("a stale Codex summary reserved its title: %q, %v", name, err)
	}
}

func TestFreeNameExceptSkipsOutgoingSession(t *testing.T) {
	const claudeConv = "11111111-1111-4111-8111-111111111111"
	const otherConv = "22222222-2222-4222-8222-222222222222"
	fakeProc(t,
		fproc{pid: 201, comm: "claude", args: []string{"claude", "-n", "shop", "--session-id", claudeConv}},
		fproc{pid: 202, comm: "claude", args: []string{"claude", "-n", "other", "--session-id", otherConv}},
	)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	tmux := filepath.Join(t.TempDir(), "tmux")
	if err := os.WriteFile(tmux, []byte("#!/bin/sh\n[ \"$1\" = list-sessions ] && printf 'shop\\nother\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tmuxEnv, tmux)

	// Without exclusion, "shop" is taken.
	if name, err := FreeName("shop"); err != nil || name != "shop-2" {
		t.Fatalf("FreeName(shop) = %q, %v; want shop-2", name, err)
	}
	// Excluding the outgoing Claude conversation and its tmux name frees "shop"
	// so open-before-close keeps the session name.
	if name, err := FreeNameExcept("shop", claudeConv, "shop"); err != nil || name != "shop" {
		t.Fatalf("FreeNameExcept(shop) = %q, %v; want shop", name, err)
	}
	// Unrelated sessions stay reserved.
	if name, err := FreeNameExcept("other", claudeConv, "shop"); err != nil || name != "other-2" {
		t.Fatalf("FreeNameExcept(other) = %q, %v; want other-2", name, err)
	}
}
