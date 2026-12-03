package codex

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// How long a daemon told to stop has to go, and how often it is looked at.
var (
	stopWait = 30 * time.Second
	stopPoll = 200 * time.Millisecond
)

// procRoot is where the processes of the machine are read; a test lays out
// processes of its own there.
var procRoot = "/proc"

// BusyError is a daemon left running because it holds threads: a stop would
// cut their turns and the terminals that resume them.
type BusyError struct {
	Home    string
	Threads []string
}

func (e *BusyError) Error() string {
	return fmt.Sprintf("the codex daemon of %s holds the threads %s: close them first", e.Home, strings.Join(e.Threads, ", "))
}

// StopDaemon stops the daemon of a codex home the way codex stops it —
// `program app-server daemon stop` with CODEX_HOME naming the home — and
// waits until it is gone: its socket takes no connection and no process of
// it is left. The daemon runs in a unit of its own, so nothing else stops it:
// not the executor's stop, not the end of the session that started it. A
// daemon that holds a thread loaded is left running, as a *BusyError naming
// the threads. A home with no daemon is nothing to do.
func StopDaemon(ctx context.Context, program, home string) error {
	if !Running(home) {
		return waitGone(ctx, home)
	}
	threads, err := LoadedThreads(ctx, home)
	if err != nil {
		return fmt.Errorf("the codex daemon of %s does not say what it holds: %w", home, err)
	}
	if len(threads) > 0 {
		names := make([]string, len(threads))
		for i, id := range threads {
			names[i] = SessionName(id)
		}
		return &BusyError{Home: home, Threads: names}
	}
	cmd := exec.CommandContext(ctx, program, "app-server", "daemon", "stop")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("CODEX_HOME=%s %s app-server daemon stop: %w: %s", home, program, err, strings.TrimSpace(string(out)))
	}
	return waitGone(ctx, home)
}

// LoadedThreads are the ids of the threads the daemon of the home holds
// loaded.
func LoadedThreads(ctx context.Context, home string) ([]string, error) {
	socket, err := filepath.EvalSymlinks(SocketPath(home))
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, callWait)
	c, err := dial(dctx, socket, func(message) {})
	cancel()
	if err != nil {
		return nil, err
	}
	defer c.close()
	if _, err := initialize(ctx, c); err != nil {
		return nil, err
	}
	return loaded(ctx, c)
}

// waitGone waits for the daemon of the home to go: its socket refused and
// no process of it left. A daemon lets go of its socket before its process
// ends, and a process still there keeps the files of the home open.
func waitGone(ctx context.Context, home string) error {
	deadline := time.Now().Add(stopWait)
	for {
		pids := daemonPids(home)
		if !Running(home) && len(pids) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the codex daemon of %s is still there %s after the stop (pids %v)", home, stopWait, pids)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(stopPoll):
		}
	}
}

// daemonPids are the processes of the daemon of the home: an app-server
// whose CODEX_HOME is the home, by the path or by where it really lies. A
// process whose environment cannot be read is another user's.
func daemonPids(home string) []string {
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		real = filepath.Clean(home)
	}
	entries, _ := os.ReadDir(procRoot)
	var out []string
	for _, e := range entries {
		if strings.Trim(e.Name(), "0123456789") != "" || e.Name() == fmt.Sprint(os.Getpid()) {
			continue
		}
		dir := filepath.Join(procRoot, e.Name())
		cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil || !strings.Contains(string(cmdline), "app-server") {
			continue
		}
		env, err := os.ReadFile(filepath.Join(dir, "environ"))
		if err != nil {
			continue
		}
		for _, kv := range strings.Split(string(env), "\x00") {
			v, ok := strings.CutPrefix(kv, "CODEX_HOME=")
			if !ok {
				continue
			}
			to, err := filepath.EvalSymlinks(v)
			if filepath.Clean(v) == filepath.Clean(home) || (err == nil && to == real) {
				out = append(out, e.Name())
			}
			break
		}
	}
	return out
}
