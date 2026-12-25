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

	"aacpanel/internal/action"
	"aacpanel/internal/stream"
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

func setupClaudeUpdateRig(t *testing.T, prev, next string) (versionsDir, updateLog, checkLog, reportPath, checkExit string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(probeClaudeEnv, "")
	t.Setenv(claudeAutoUpdateEnv, "1")
	versionsDir = filepath.Join(home, ".local", "share", "claude", "versions")
	dir := t.TempDir()
	updateLog = filepath.Join(dir, "updates")
	checkLog = filepath.Join(dir, "checks")
	reportPath = filepath.Join(dir, "report.json")
	checkExit = filepath.Join(dir, "exit")
	putUpdateFile(t, reportPath, `[{"check":"turn","status":"ok","detail":"ready","required":true}]`, 0o600)
	putUpdateFile(t, checkExit, "0", 0o600)
	targetFile := filepath.Join(dir, "target")
	putUpdateFile(t, targetFile, next, 0o600)
	dropPrev := filepath.Join(dir, "drop-prev")

	stub := func(version string) {
		body := fmt.Sprintf(`#!/bin/sh
if [ "$1" = --version ]; then echo '%s (Claude Code)'; exit 0; fi
[ "$1" = update ] || exit 7
next=$(cat %q)
echo "$next" >> %q
if [ -f %q ]; then rm -f %q; fi
ln -sfn %q/"$next" %q
`, version, targetFile, updateLog, dropPrev, filepath.Join(versionsDir, version), versionsDir, nativeClaude())
		putUpdateFile(t, filepath.Join(versionsDir, version), body, 0o700)
	}
	stub(prev)
	stub(next)
	if err := os.MkdirAll(filepath.Dir(nativeClaude()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(versionsDir, prev), nativeClaude()); err != nil {
		t.Fatal(err)
	}
	fakeSystemdRun(t)
	launcher := filepath.Join(dir, "check-claude")
	putUpdateFile(t, launcher, fmt.Sprintf("#!/bin/sh\necho check >> %q\ncode=$(cat %q)\n[ \"$code\" = 0 ] || exit \"$code\"\ncat %q\n", checkLog, checkExit, reportPath), 0o700)
	t.Setenv(launcherEnv, launcher)
	return versionsDir, updateLog, checkLog, reportPath, checkExit
}

func TestClaudeScheduledUpdate(t *testing.T) {
	readLines := func(path string) int {
		raw, err := os.ReadFile(path)
		if err != nil {
			return 0
		}
		return len(strings.Fields(string(raw)))
	}
	linkTarget := func(t *testing.T) string {
		t.Helper()
		to, err := os.Readlink(nativeClaude())
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Base(to)
	}

	t.Run("disabled exits quietly with zero calls", func(t *testing.T) {
		_, updateLog, checkLog, _, _ := setupClaudeUpdateRig(t, "2.1.335", "2.1.358")
		t.Setenv(claudeAutoUpdateEnv, "")
		var hits atomic.Int32
		useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			fmt.Fprint(w, "2.1.358")
		})
		detail, err := New(nil, "").Execute(context.Background(), action.Request{
			ID: "sched-off", Kind: action.ClaudeUpdate, Target: "host", Scheduled: true,
		})
		if err != nil || detail != "" || hits.Load() != 0 || readLines(updateLog) != 0 || readLines(checkLog) != 0 {
			t.Fatalf("disabled run: detail=%q err=%v hits=%d updates=%d checks=%d", detail, err, hits.Load(), readLines(updateLog), readLines(checkLog))
		}
		if _, err := os.Stat(stream.ProgramPath("claude")); !os.IsNotExist(err) {
			t.Fatalf("disabled run wrote program state: %v", err)
		}
	})

	t.Run("current skips update and feed check", func(t *testing.T) {
		_, updateLog, checkLog, _, _ := setupClaudeUpdateRig(t, "2.1.358", "2.1.359")
		useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "2.1.358") })
		detail, err := New(nil, "").Execute(context.Background(), action.Request{
			ID: "sched-cur", Kind: action.ClaudeUpdate, Target: "host", Scheduled: true,
		})
		if err != nil || !strings.Contains(detail, "is current") || readLines(updateLog) != 0 || readLines(checkLog) != 0 {
			t.Fatalf("current run: detail=%q err=%v updates=%d checks=%d", detail, err, readLines(updateLog), readLines(checkLog))
		}
	})

	t.Run("green update switches and clears rejected", func(t *testing.T) {
		_, updateLog, checkLog, _, _ := setupClaudeUpdateRig(t, "2.1.335", "2.1.358")
		_ = saveProgram("claude", programState{Version: "2.1.335", Rejected: "2.1.357"})
		useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "2.1.358") })
		if _, err := New(nil, "").Execute(context.Background(), action.Request{
			ID: "sched-ok", Kind: action.ClaudeUpdate, Target: "host", Scheduled: true,
		}); err != nil {
			t.Fatal(err)
		}
		state := readProgram("claude")
		if linkTarget(t) != "2.1.358" || state.Version != "2.1.358" || state.Verdict != "passed" || state.Rejected != "" || !state.AutoUpdate {
			t.Fatalf("green state=%+v link=%s", state, linkTarget(t))
		}
		if readLines(updateLog) != 1 || readLines(checkLog) != 1 {
			t.Fatalf("updates=%d checks=%d", readLines(updateLog), readLines(checkLog))
		}
	})

	t.Run("red check rolls back rejects skips scheduled retries button and accepts newer", func(t *testing.T) {
		versionsDir, updateLog, checkLog, reportPath, _ := setupClaudeUpdateRig(t, "2.1.335", "2.1.358")
		var latest atomic.Value
		latest.Store("2.1.358")
		useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, latest.Load().(string)) })
		putUpdateFile(t, reportPath, `[{"check":"turn","status":"FAIL","detail":"protocol broke","required":true}]`, 0o600)
		e := New(nil, "")

		// First scheduled run fails, rolls back to 2.1.335, rejects 2.1.358.
		_, err := e.Execute(context.Background(), action.Request{ID: "sched-red", Kind: action.ClaudeUpdate, Target: "host", Scheduled: true})
		if err == nil || !strings.Contains(err.Error(), "restored 2.1.335") {
			t.Fatalf("red err = %v", err)
		}
		state := readProgram("claude")
		if linkTarget(t) != "2.1.335" || state.Version != "2.1.335" || state.Rejected != "2.1.358" || state.CheckedVersion != "2.1.358" || state.Verdict != "failed" {
			t.Fatalf("after rollback: state=%+v link=%s", state, linkTarget(t))
		}

		// Second scheduled run skips rejected 2.1.358 without running update or feed check.
		detail, err := e.Execute(context.Background(), action.Request{ID: "sched-skip", Kind: action.ClaudeUpdate, Target: "host", Scheduled: true})
		if err != nil || !strings.Contains(detail, "was rejected") || readLines(updateLog) != 1 || readLines(checkLog) != 1 {
			t.Fatalf("skip rejected: detail=%q err=%v updates=%d checks=%d", detail, err, readLines(updateLog), readLines(checkLog))
		}

		// Manual button retries rejected 2.1.358 and rolls back again when still red.
		if _, err := e.Execute(context.Background(), req(action.ClaudeUpdate, "host")); err == nil || linkTarget(t) != "2.1.335" {
			t.Fatalf("manual retry err=%v link=%s", err, linkTarget(t))
		}
		if readLines(updateLog) != 2 || readLines(checkLog) != 2 {
			t.Fatalf("manual retry did not run: updates=%d checks=%d", readLines(updateLog), readLines(checkLog))
		}

		// Newer release 2.1.359 after rejected 2.1.358 is installed and clears Rejected.
		dir := filepath.Dir(reportPath)
		putUpdateFile(t, filepath.Join(versionsDir, "2.1.359"), fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = --version ]; then echo '2.1.359 (Claude Code)'; exit 0; fi\nexit 0\n"), 0o700)
		putUpdateFile(t, filepath.Join(dir, "target"), "2.1.359", 0o600)
		putUpdateFile(t, reportPath, `[{"check":"turn","status":"ok","detail":"ready","required":true}]`, 0o600)
		latest.Store("2.1.359")
		if _, err := e.Execute(context.Background(), action.Request{ID: "sched-newer", Kind: action.ClaudeUpdate, Target: "host", Scheduled: true}); err != nil {
			t.Fatalf("newer release failed: %v", err)
		}
		if state = readProgram("claude"); linkTarget(t) != "2.1.359" || state.Version != "2.1.359" || state.Rejected != "" || state.Verdict != "passed" {
			t.Fatalf("after newer release: state=%+v link=%s", state, linkTarget(t))
		}
	})

	t.Run("check launch and blocked failures roll back without rejecting", func(t *testing.T) {
		for _, tc := range []struct {
			name, exitCode, report string
		}{
			{"launcher exit error", "2", `[]`},
			{"blocked rate limit report", "0", `[{"check":"turn","status":"FAIL","detail":"You've hit your limit","required":true,"blocked":true}]`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, updateLog, checkLog, reportPath, checkExit := setupClaudeUpdateRig(t, "2.1.335", "2.1.358")
				useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "2.1.358") })
				putUpdateFile(t, checkExit, tc.exitCode, 0o600)
				putUpdateFile(t, reportPath, tc.report, 0o600)
				e := New(nil, "")

				_, err := e.Execute(context.Background(), action.Request{ID: "sched-nr1", Kind: action.ClaudeUpdate, Target: "host", Scheduled: true})
				if err == nil || !strings.Contains(err.Error(), "could not run") || !strings.Contains(err.Error(), "restored 2.1.335") {
					t.Fatalf("err = %v", err)
				}
				if state := readProgram("claude"); linkTarget(t) != "2.1.335" || state.Version != "2.1.335" || state.Rejected != "" {
					t.Fatalf("blocked failure rejected version: state=%+v link=%s", state, linkTarget(t))
				}
				// Next scheduled run retries because version was not rejected.
				putUpdateFile(t, checkExit, "0", 0o600)
				putUpdateFile(t, reportPath, `[{"check":"turn","status":"ok","detail":"ready","required":true}]`, 0o600)
				if _, err := e.Execute(context.Background(), action.Request{ID: "sched-nr2", Kind: action.ClaudeUpdate, Target: "host", Scheduled: true}); err != nil {
					t.Fatalf("retry failed: %v", err)
				}
				if readLines(updateLog) != 2 || readLines(checkLog) != 2 || linkTarget(t) != "2.1.358" {
					t.Fatalf("updates=%d checks=%d link=%s", readLines(updateLog), readLines(checkLog), linkTarget(t))
				}
			})
		}
	})

	t.Run("missing previous binary skips rollback and reports it", func(t *testing.T) {
		_, _, _, reportPath, _ := setupClaudeUpdateRig(t, "2.1.335", "2.1.358")
		useFakeClaudeSource(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "2.1.358") })
		putUpdateFile(t, filepath.Join(filepath.Dir(reportPath), "drop-prev"), "1", 0o600)
		putUpdateFile(t, reportPath, `[{"check":"turn","status":"FAIL","detail":"protocol broke","required":true}]`, 0o600)

		_, err := New(nil, "").Execute(context.Background(), action.Request{ID: "sched-noprev", Kind: action.ClaudeUpdate, Target: "host", Scheduled: true})
		if err == nil || !strings.Contains(err.Error(), "could not roll back to 2.1.335") || !strings.Contains(err.Error(), "missing") {
			t.Fatalf("err = %v", err)
		}
		if linkTarget(t) != "2.1.358" {
			t.Fatalf("symlink moved to missing target: %s", linkTarget(t))
		}
		if state := readProgram("claude"); state.Version != "2.1.358" || !strings.Contains(state.Detail, "previous binary") {
			t.Fatalf("state = %+v", state)
		}
	})
}
