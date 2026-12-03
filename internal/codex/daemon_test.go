package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/codex/codextest"
	"aacpanel/internal/hostproc/hostproctest"
	"aacpanel/internal/seen"
	"aacpanel/internal/stream"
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
// thread as the panel calls it: a thread of a live session of the panel to
// close, and one no session holds — closed a moment ago — apart, for the
// daemon lets it go by itself.
func TestStopDaemonLeavesADaemonWithThreads(t *testing.T) {
	noProcesses(t)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	s := codextest.New(t)
	live, closed := "019a0000-0000-7000-8000-00000000abcd", "019a0000-0000-7000-8000-00000000ef01"
	s.Add(codextest.Thread{ID: live})
	s.Add(codextest.Thread{ID: closed})
	if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stream.StatePath(live), []byte(`{"agent":"codex"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	program, said := stopProgram(t)
	err := StopDaemon(context.Background(), program, s.Home)
	var busy *BusyError
	if !errors.As(err, &busy) || !slices.Equal(busy.Threads, []string{SessionName(live)}) ||
		!slices.Equal(busy.Closed, []string{SessionName(closed)}) {
		t.Fatalf("the stop gave %v", err)
	}
	if text := err.Error(); !strings.Contains(text, "the sessions "+SessionName(live)+": close them first") ||
		!strings.Contains(text, SessionName(closed)+", held by no session of the panel, which it lets go within a few minutes") {
		t.Errorf("the refusal reads %q", text)
	}
	alone := (&BusyError{Home: s.Home, Closed: busy.Closed}).Error()
	if strings.Contains(alone, "close") || !strings.HasSuffix(alone, "try again then") {
		t.Errorf("a refusal for threads no session holds reads %q", alone)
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

// The executor runs in a user namespace of its own, where the kernel refuses
// it the environment of every process: the collector reads CODEX_HOME for
// it, and the daemon of a home is there while it runs.
func TestADaemonIsFoundFromTheExecutorsNamespace(t *testing.T) {
	noProcesses(t)
	hostproctest.Confine(t, procRoot)
	home := t.TempDir()
	proc := filepath.Join(procRoot, "4321")
	if err := os.MkdirAll(proc, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"cmdline": "/opt/codex\x00app-server\x00daemon\x00",
		"stat":    "4321 (codex) S 1 " + strings.Repeat("0 ", 17) + "555 0 0\n",
	} {
		if err := os.WriteFile(filepath.Join(proc, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hostproctest.Start(t).Env(4321, "CODEX_HOME", home)
	if Stopped(home) {
		t.Fatal("the daemon of a home, read from the executor's namespace, is not there")
	}
	if daemons, updaters, _ := homeProcs(home); !slices.Equal(daemons, []int{4321}) || len(updaters) != 0 {
		t.Errorf("the processes of the home are daemons %v, updaters %v", daemons, updaters)
	}
}

// An app-server of this user whose environment nobody reads — the executor in
// its namespace with the collector down — may be the daemon of any home or its
// updater: a home is not stopped while one runs, and a stop leaves everything
// as it is, the processes named. Another user's runs for none of this user's
// homes.
func TestAnAppServerNobodyReadsHoldsTheHome(t *testing.T) {
	appServer := func(t *testing.T) {
		t.Helper()
		proc := filepath.Join(procRoot, "4321")
		if err := os.MkdirAll(proc, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{
			"cmdline": "/opt/codex\x00app-server\x00daemon\x00pid-update-loop\x00",
			"stat":    "4321 (codex) S 1 " + strings.Repeat("0 ", 17) + "555 0 0\n",
		} {
			if err := os.WriteFile(filepath.Join(proc, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Run("this user's", func(t *testing.T) {
		noProcesses(t)
		hostproctest.Confine(t, procRoot)
		t.Setenv(seen.DirEnv, t.TempDir())
		appServer(t)
		home := t.TempDir()
		program, said := stopProgram(t)
		if Stopped(home) {
			t.Error("a home is stopped while an app-server nobody reads runs")
		}
		err := StopDaemon(context.Background(), program, home)
		var unread *UnreadError
		if !errors.As(err, &unread) || !slices.Equal(unread.PIDs, []int{4321}) {
			t.Errorf("a stop beside an app-server nobody reads gave %v", err)
		}
		if _, err := os.Stat(said); err == nil {
			t.Error("codex was called with a process of the home unseen")
		}
	})
	t.Run("another user's", func(t *testing.T) {
		noProcesses(t)
		// The reader is the owner of /proc/1, root, and the app-server is not
		// root's.
		if err := os.Symlink("/proc/1", filepath.Join(procRoot, "self")); err != nil {
			t.Fatal(err)
		}
		if os.Getuid() == 0 {
			t.Skip("the test runs as root, who owns the app-server too")
		}
		appServer(t)
		if home := t.TempDir(); !Stopped(home) {
			t.Error("another user's app-server holds a home of this user's")
		}
	})
}

// The updater codex sets beside a daemon outlives the daemon's stop: the stop
// takes the updater of the home along, and leaves that of another home. A
// home whose daemon is gone already has its updater stopped all the same,
// and codex is not called.
func TestStopDaemonTakesTheUpdaterAlong(t *testing.T) {
	home, other := t.TempDir(), t.TempDir()
	codextest.Updater(t, home)
	_, theirs := codextest.Updater(t, other)
	program, said := stopProgram(t)
	if Stopped(home) {
		t.Fatal("a home with an updater left says nothing of codex runs on it")
	}
	if err := StopDaemon(context.Background(), program, home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(said); err == nil {
		t.Error("codex was told to stop a daemon that is not there")
	}
	if !Stopped(home) {
		t.Error("the updater of the home is still there after the stop")
	}
	if _, ups, _ := homeProcs(other); len(ups) != 1 || !theirs() {
		t.Errorf("the updater of another home went too: %v", ups)
	}
}

// The processes of codex are told apart by their arguments: a shell whose
// command names the app-server is none of them.
func TestAppServerReadsTheArguments(t *testing.T) {
	for _, c := range []struct {
		args        []string
		updater, ok bool
	}{
		{[]string{"/opt/codex/bin/codex", "app-server", "--listen", "unix://"}, false, true},
		{[]string{"/opt/codex/bin/codex", "app-server", "daemon", "pid-update-loop"}, true, true},
		{[]string{"grep", "app-server"}, false, false},
		{[]string{"/bin/bash", "-c", "codex app-server daemon stop"}, false, false},
		{[]string{"/opt/codex/bin/codex", "exec", "app-server"}, false, false},
	} {
		if updater, ok := appServer(c.args); updater != c.updater || ok != c.ok {
			t.Errorf("%q reads as updater %v, app-server %v", c.args, updater, ok)
		}
	}
}
