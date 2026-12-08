package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/hostproc"
	"aacpanel/internal/stream"
)

// How long a daemon told to stop has to go, and how often it is looked at.
var (
	stopWait = 30 * time.Second
	stopPoll = 200 * time.Millisecond
)

// procRoot is where the processes of the machine are read. AACP_PROC moves
// it for a test that lays out processes of its own, as it moves it for the
// executor and the launcher this package runs in: one process reads one /proc.
func procRoot() string {
	if p := os.Getenv("AACP_PROC"); p != "" {
		return p
	}
	return "/proc"
}

// BusyError is a daemon left running because it holds threads: a stop would
// cut their turns and the terminals that resume them. Threads are those of
// live sessions of the panel, by the names it gives them; Closed are those no
// session of the panel holds — closed a moment ago, as a rule — which the
// daemon unloads by itself a few minutes after their last client leaves.
type BusyError struct {
	Home            string
	Threads, Closed []string
}

func (e *BusyError) Error() string {
	closed := ""
	if len(e.Closed) > 0 {
		closed = strings.Join(e.Closed, ", ") + ", held by no session of the panel, which it lets go within a few minutes"
	}
	if len(e.Threads) == 0 {
		return fmt.Sprintf("the codex daemon of %s still holds %s: try again then", e.Home, closed)
	}
	if closed != "" {
		closed = "; and " + closed
	}
	return fmt.Sprintf("the codex daemon of %s holds the sessions %s: close them first%s", e.Home, strings.Join(e.Threads, ", "), closed)
}

// LeftError is a stop after which processes of codex stay on the home: a
// daemon that did not go, or an updater that did not take its signal.
type LeftError struct {
	Home              string
	Daemons, Updaters []int
	Wait              time.Duration
}

func (e *LeftError) Error() string {
	var what []string
	for _, pid := range e.Daemons {
		what = append(what, strconv.Itoa(pid)+" (the daemon)")
	}
	for _, pid := range e.Updaters {
		what = append(what, strconv.Itoa(pid)+" (its updater)")
	}
	return fmt.Sprintf("processes of the codex daemon of %s are still there %s after the stop: %s", e.Home, e.Wait, strings.Join(what, ", "))
}

// UnreadError is a home some processes of codex may run for unseen: app-servers
// of this user whose environment is not read, any of which may be its daemon
// or its updater. Neither a stop nor the wait for it can tell them gone.
type UnreadError struct {
	Home string
	PIDs []int
}

func (e *UnreadError) Error() string {
	return fmt.Sprintf("it cannot be told whether the codex processes %s run on %s: their environment is not read",
		e.Processes(), e.Home)
}

// Processes are the pids of the processes left unread, as a list to read.
func (e *UnreadError) Processes() string {
	var pids []string
	for _, pid := range e.PIDs {
		pids = append(pids, strconv.Itoa(pid))
	}
	return strings.Join(pids, ", ")
}

// StopDaemon stops the daemon of a codex home the way codex stops it —
// `program app-server daemon stop` with CODEX_HOME naming the home — and
// waits until it is gone: its socket takes no connection and no process of
// it is left, its updater among them. The daemon runs in a unit of its own,
// so nothing else stops it: not the executor's stop, not the end of the
// session that started it. A daemon that holds a thread loaded is left
// running, as a *BusyError naming the threads; processes left after the
// wait are a *LeftError. A home with no daemon has only an updater left over
// to stop, if any; the program is not called for it. Processes of codex whose
// home cannot be read leave everything as it is, as an *UnreadError.
func StopDaemon(ctx context.Context, program, home string) error {
	if _, _, unread := homeProcs(home); len(unread) > 0 {
		return &UnreadError{Home: home, PIDs: unread}
	}
	if !Running(home) {
		return waitGone(ctx, home)
	}
	threads, err := LoadedThreads(ctx, home)
	if err != nil {
		return fmt.Errorf("the codex daemon of %s does not say what it holds: %w", home, err)
	}
	if len(threads) > 0 {
		busy := &BusyError{Home: home}
		for _, id := range threads {
			if heldByPanel(id) {
				busy.Threads = append(busy.Threads, SessionName(id))
			} else {
				busy.Closed = append(busy.Closed, SessionName(id))
			}
		}
		return busy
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
	dctx, cancel := context.WithTimeout(ctx, CallWait)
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

// heldByPanel tells whether a live session of the panel holds the thread:
// the link writes a state file for each, and takes it out at a close.
func heldByPanel(threadID string) bool {
	_, err := os.Stat(stream.StatePath(threadID))
	return err == nil
}

// Stopped tells whether nothing of codex runs for the home: no daemon takes a
// connection, and no process of a daemon or of its updater is left, nor one
// that may be either.
func Stopped(home string) bool {
	if Running(home) {
		return false
	}
	daemons, updaters, unread := homeProcs(home)
	return len(daemons)+len(updaters)+len(unread) == 0
}

// waitGone waits for the daemon of the home to go: its socket refused and
// no process of it left. A daemon lets go of its socket before its process
// ends, and a process still there keeps the files of the home open. The
// updater `daemon start` sets beside the daemon outlives its stop, waiting
// for a daemon to come back; with the home stopped none comes, and it is
// told to go once the daemon is gone. The next start sets a new one.
func waitGone(ctx context.Context, home string) error {
	deadline := time.Now().Add(stopWait)
	told := map[int]bool{}
	for {
		running := Running(home)
		daemons, updaters, _ := homeProcs(home)
		if !running && len(daemons) == 0 {
			if len(updaters) == 0 {
				return nil
			}
			for _, pid := range updaters {
				if !told[pid] {
					told[pid] = true
					if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
						return fmt.Errorf("the updater %d of the codex daemon of %s: %w", pid, home, err)
					}
				}
			}
		}
		if time.Now().After(deadline) {
			return &LeftError{Home: home, Daemons: daemons, Updaters: updaters, Wait: stopWait}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(stopPoll):
		}
	}
}

// homeProcs are the processes codex runs for the home: its daemons and their
// updaters, each an app-server whose CODEX_HOME is the home, by the path or
// by where it really lies. unread are the app-servers of this user whose
// environment cannot be read, any of which may run for the home; another
// user's runs for none of this user's homes.
func homeProcs(home string) (daemons, updaters, unread []int) {
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		real = filepath.Clean(home)
	}
	root := procRoot()
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil {
			continue
		}
		updater, ok := appServer(strings.Split(strings.TrimRight(string(cmdline), "\x00"), "\x00"))
		if !ok {
			continue
		}
		v, read := hostproc.LookupEnv(root, pid, "CODEX_HOME")
		if !read {
			if mine(root, dir) {
				unread = append(unread, pid)
			}
			continue
		}
		if v == "" {
			continue
		}
		to, err := filepath.EvalSymlinks(v)
		if filepath.Clean(v) == filepath.Clean(home) || (err == nil && to == real) {
			if updater {
				updaters = append(updaters, pid)
			} else {
				daemons = append(daemons, pid)
			}
		}
	}
	return daemons, updaters, unread
}

// mine tells whether a process under /proc is this user's: it has the owner
// of the reader's own, /proc/self.
func mine(root, dir string) bool {
	owner := func(p string) (uint32, bool) {
		info, err := os.Stat(p)
		if err != nil {
			return 0, false
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return 0, false
		}
		return st.Uid, true
	}
	of, ok := owner(dir)
	self, okSelf := owner(filepath.Join(root, "self"))
	return ok && okSelf && of == self
}

// appServer reads the arguments of a process as codex's app-server: the
// updater runs `codex app-server daemon pid-update-loop`, a daemon any other
// `codex app-server`. A process of anything else — a shell whose command
// names the app-server — is neither.
func appServer(args []string) (updater, ok bool) {
	if len(args) < 2 || !strings.HasPrefix(filepath.Base(args[0]), "codex") || args[1] != "app-server" {
		return false, false
	}
	return slices.Contains(args[2:], "pid-update-loop"), true
}
