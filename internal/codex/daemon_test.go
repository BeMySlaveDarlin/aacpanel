package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/codex/codextest"
)

// stopProgram is a codex whose `app-server daemon stop` writes down how it
// was called, for the test to stop the fake daemon as codex would.
func stopProgram(t *testing.T) (program, said string) {
	t.Helper()
	dir := t.TempDir()
	program, said = filepath.Join(dir, "codex"), filepath.Join(dir, "said")
	script := "#!/bin/sh\nprintf '%s %s' \"$CODEX_HOME\" \"$*\" > " + said + ".tmp && mv " + said + ".tmp " + said + "\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return program, said
}

func noProcesses(t *testing.T) {
	t.Helper()
	was := procRoot
	procRoot = t.TempDir()
	t.Cleanup(func() { procRoot = was })
}

// An idle daemon is stopped by codex's own command under its CODEX_HOME,
// and the stop returns once the daemon is gone.
func TestStopDaemonStopsAnIdleDaemon(t *testing.T) {
	noProcesses(t)
	s := codextest.New(t)
	program, said := stopProgram(t)
	go func() {
		for range 100 {
			if _, err := os.Stat(said); err == nil {
				time.Sleep(100 * time.Millisecond)
				s.Close()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	if err := StopDaemon(context.Background(), program, s.Home); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(said); string(got) != s.Home+" app-server daemon stop" {
		t.Errorf("codex was called as %q", got)
	}
	if Running(s.Home) {
		t.Error("the daemon still takes connections after the stop returned")
	}
}

// A daemon that holds a thread is left running, and the refusal names the
// thread as the panel calls it.
func TestStopDaemonLeavesADaemonWithThreads(t *testing.T) {
	noProcesses(t)
	s := codextest.New(t)
	id := "019a0000-0000-7000-8000-00000000abcd"
	s.Add(codextest.Thread{ID: id})
	program, said := stopProgram(t)
	err := StopDaemon(context.Background(), program, s.Home)
	var busy *BusyError
	if !errors.As(err, &busy) || len(busy.Threads) != 1 || busy.Threads[0] != SessionName(id) {
		t.Fatalf("the stop gave %v", err)
	}
	if _, err := os.Stat(said); err == nil {
		t.Error("codex was told to stop a daemon that holds a thread")
	}
	if !Running(s.Home) {
		t.Error("the daemon is down")
	}
}

// A daemon whose socket is gone but whose process is still there is not gone:
// the process keeps the files of the home open. A home with no daemon at all
// is nothing to do, and codex is not called.
func TestStopDaemonWaitsForTheProcess(t *testing.T) {
	noProcesses(t)
	was := stopWait
	stopWait = 300 * time.Millisecond
	t.Cleanup(func() { stopWait = was })
	home := t.TempDir()
	program, said := stopProgram(t)
	if err := StopDaemon(context.Background(), program, home); err != nil {
		t.Fatalf("a home with no daemon gave %v", err)
	}
	if _, err := os.Stat(said); err == nil {
		t.Error("codex was told to stop a daemon that is not there")
	}

	proc := filepath.Join(procRoot, "4321")
	if err := os.MkdirAll(proc, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"cmdline": "/opt/codex\x00app-server\x00daemon\x00",
		"environ": "HOME=/home/u\x00CODEX_HOME=" + home + "\x00",
	} {
		if err := os.WriteFile(filepath.Join(proc, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := StopDaemon(context.Background(), program, home); err == nil || !strings.Contains(err.Error(), "4321") {
		t.Errorf("a daemon process left gave %v", err)
	}
}
