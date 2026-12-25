package executor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func putNativeClaudeStub(t *testing.T, root, version string) {
	t.Helper()
	target := filepath.Join(root, "claude", "versions", version)
	putUpdateFile(t, target, fmt.Sprintf("#!/bin/sh\necho '%s (Claude Code)'\n", version), 0o700)
	if err := os.MkdirAll(filepath.Dir(nativeClaude()), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(nativeClaude())
	if err := os.Symlink(target, nativeClaude()); err != nil {
		t.Fatal(err)
	}
}

func setupClaudeReleaseEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(probeClaudeEnv, "")
	t.Setenv("PATH", t.TempDir())
	putNativeClaudeStub(t, filepath.Join(home, ".local", "share"), "2.1.335")
	return home
}

func useFakeClaudeSource(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	was := claudeSource
	claudeSource.releases = srv.URL
	t.Cleanup(func() { claudeSource = was })
}

func TestClaudeReleaseChannelHeadersCacheAndSwitching(t *testing.T) {
	home := setupClaudeReleaseEnv(t)
	var mu sync.Mutex
	var paths []string
	var latestBody, stableBody = "2.1.358\n", "2.1.352\n"
	var status = http.StatusOK
	var sawAuth bool

	useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		st, body := status, latestBody
		if r.URL.Path == "/stable" {
			body = stableBody
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Api-Key") != "" {
			sawAuth = true
		}
		mu.Unlock()
		if st != http.StatusOK {
			http.Error(w, "down", st)
			return
		}
		fmt.Fprint(w, body)
	})

	e := New(nil, "")
	t0 := time.Unix(1_800_000_000, 0)
	e.refreshPrograms(context.Background(), t0)
	state := readProgram("claude")
	if state.Version != "2.1.335" || state.Latest != "2.1.358" || state.Channel != "latest" || state.LatestError != "" || state.NonNative || sawAuth {
		t.Fatalf("initial state=%+v sawAuth=%v", state, sawAuth)
	}

	// Within TTL, no second request goes out; past TTL, it refreshes.
	state.LatestAt = t0.Unix()
	_ = saveProgram("claude", state)
	e.refreshPrograms(context.Background(), t0.Add(claudeReleaseTTL-time.Second))
	if len(paths) != 1 || paths[0] != "/latest" {
		t.Fatalf("expected cached /latest hit, got %v", paths)
	}
	mu.Lock()
	latestBody = "2.1.359"
	mu.Unlock()
	e.refreshPrograms(context.Background(), t0.Add(claudeReleaseTTL))
	if state = readProgram("claude"); state.Latest != "2.1.359" {
		t.Fatalf("after TTL refresh: %+v", state)
	}

	// Unsafe channel falls back to latest.
	putUpdateFile(t, filepath.Join(home, ".claude", "settings.json"), `{"autoUpdatesChannel":"../../secret"}`, 0o600)
	state.LatestAt = t0.Unix()
	_ = saveProgram("claude", state)
	e.refreshPrograms(context.Background(), t0.Add(10*time.Second))
	if len(paths) != 2 || paths[1] != "/latest" {
		t.Fatalf("unsafe channel changed request path: %v", paths)
	}

	// Switching to stable bypasses cache; failing switch clears stale Latest.
	putUpdateFile(t, filepath.Join(home, ".claude", "settings.json"), `{"autoUpdatesChannel":"stable"}`, 0o600)
	e.refreshPrograms(context.Background(), t0.Add(10*time.Second))
	if state = readProgram("claude"); state.Channel != "stable" || state.Latest != "2.1.352" {
		t.Fatalf("after switching to stable: %+v", state)
	}
	putUpdateFile(t, filepath.Join(home, ".claude", "settings.json"), `{"autoUpdatesChannel":"latest"}`, 0o600)
	mu.Lock()
	status = http.StatusServiceUnavailable
	mu.Unlock()
	e.refreshPrograms(context.Background(), t0.Add(20*time.Second))
	if state = readProgram("claude"); state.Channel != "latest" || state.Latest != "" || !strings.Contains(state.LatestError, "503") {
		t.Fatalf("failed channel switch kept stale Latest: %+v", state)
	}
}

func TestClaudeReleaseFailuresRetryAndTimeout(t *testing.T) {
	setupClaudeReleaseEnv(t)
	var hits atomic.Int32
	var mode atomic.Value
	mode.Store("503")
	wasTimeout := claudeReleaseTimeout
	claudeReleaseTimeout = 100 * time.Millisecond
	t.Cleanup(func() { claudeReleaseTimeout = wasTimeout })

	useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch mode.Load().(string) {
		case "503":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "invalid":
			fmt.Fprint(w, "not-a-version")
		case "oversize":
			fmt.Fprint(w, strings.Repeat("1", claudeReleaseLimit+10))
		case "slow":
			select {
			case <-time.After(time.Second):
			case <-r.Context().Done():
			}
		case "ok":
			fmt.Fprint(w, "2.1.360")
		}
	})

	e := New(nil, "")
	t0 := time.Unix(1_800_000_000, 0)
	e.refreshPrograms(context.Background(), t0)
	state := readProgram("claude")
	if state.Latest != "" || !strings.Contains(state.LatestError, "503") {
		t.Fatalf("503 state: %+v", state)
	}
	state.LatestAt = t0.Unix()
	_ = saveProgram("claude", state)
	e.refreshPrograms(context.Background(), t0.Add(claudeReleaseRetry-time.Second))
	if hits.Load() != 1 {
		t.Fatalf("error retry ran too early: hits=%d", hits.Load())
	}

	for _, tc := range []struct {
		mode, wantErr string
		wantLatest    string
	}{
		{"invalid", "did not name a release", ""},
		{"oversize", "size limit", ""},
		{"slow", "release check timed out", ""},
		{"ok", "", "2.1.360"},
	} {
		mode.Store(tc.mode)
		state = readProgram("claude")
		state.LatestAt = t0.Unix()
		_ = saveProgram("claude", state)
		e.refreshPrograms(context.Background(), t0.Add(claudeReleaseRetry))
		state = readProgram("claude")
		if state.Latest != tc.wantLatest || (tc.wantErr == "" && state.LatestError != "") || (tc.wantErr != "" && !strings.Contains(state.LatestError, tc.wantErr)) {
			t.Fatalf("%s state: %+v", tc.mode, state)
		}
	}
}

func TestClaudeReleaseFetchDoesNotHoldUpdateLockOrRecordCancel(t *testing.T) {
	setupClaudeReleaseEnv(t)
	started, release := make(chan struct{}), make(chan struct{})
	useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
			fmt.Fprint(w, "2.1.361")
		case <-r.Context().Done():
		}
	})

	e := New(nil, "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.refreshPrograms(ctx, time.Now())
		close(done)
	}()

	select {
	case <-started:
	case <-done:
		cancel()
		t.Fatal("refreshPrograms exited before starting HTTP release check")
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("timed out waiting for HTTP release check to start")
	}
	if !e.updates.TryLock() {
		close(release)
		cancel()
		<-done
		t.Fatal("e.updates lock stayed held during HTTP release check")
	}
	e.updates.Unlock()
	cancel()
	<-done
	if state := readProgram("claude"); state.LatestError != "" {
		t.Fatalf("cancelled fetch recorded error: %+v", state)
	}
}

func TestNonNativeClaudeSkipsChannel(t *testing.T) {
	var hits atomic.Int32
	useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, "2.1.360")
	})

	cases := []struct {
		name  string
		setup func(t *testing.T)
	}{
		{"plain file at native path", func(t *testing.T) {
			putUpdateFile(t, nativeClaude(), "#!/bin/sh\necho '2.1.332 (Claude Code)'\n", 0o700)
		}},
		{"path binary without native install", func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "bin")
			putUpdateFile(t, filepath.Join(bin, "claude"), "#!/bin/sh\necho '2.1.330 (Claude Code)'\n", 0o700)
			t.Setenv("PATH", bin)
		}},
		{"AACP_CLAUDE without native install", func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "custom-claude")
			putUpdateFile(t, p, "#!/bin/sh\necho '2.1.331 (Claude Code)'\n", 0o700)
			t.Setenv(probeClaudeEnv, p)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_DATA_HOME", "")
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			t.Setenv(probeClaudeEnv, "")
			t.Setenv("PATH", t.TempDir())
			tc.setup(t)
			_ = saveProgram("claude", programState{Version: "2.1.300", Latest: "2.1.358", Channel: "latest", LatestAt: 100, LatestError: "old error"})
			before := hits.Load()
			New(nil, "").refreshPrograms(context.Background(), time.Now())
			if hits.Load() != before {
				t.Fatalf("non-native install polled channel: %d requests", hits.Load()-before)
			}
			if state := readProgram("claude"); !state.NonNative || state.Latest != "" || state.Channel != "" || state.LatestAt != 0 || state.LatestError != "" {
				t.Fatalf("non-native state not cleared: %+v", state)
			}
		})
	}

	for _, tc := range []struct {
		name string
		xdg  bool
	}{
		{"default data dir wins over PATH wrapper", false},
		{"XDG_DATA_HOME wins over PATH wrapper", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			root := filepath.Join(home, ".local", "share")
			if tc.xdg {
				root = filepath.Join(t.TempDir(), "data")
				t.Setenv("XDG_DATA_HOME", root)
			} else {
				t.Setenv("XDG_DATA_HOME", "")
			}
			putNativeClaudeStub(t, root, "2.1.357")
			wrap := filepath.Join(t.TempDir(), "claude")
			putUpdateFile(t, wrap, "#!/bin/sh\nexit 19\n", 0o700)
			t.Setenv("PATH", filepath.Dir(wrap))
			t.Setenv(probeClaudeEnv, wrap)
			if path, native := claudeProgram(); path != nativeClaude() || !native {
				t.Fatalf("got (%q, %v), want (%q, true)", path, native, nativeClaude())
			}
		})
	}
}
