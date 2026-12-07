package executor

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/hostproc/hostproctest"
)

const (
	outsideConvA = "aaaa1111-1111-4111-8111-111111111111"
	outsideConvB = "bbbb2222-2222-4222-8222-222222222222"
	outsideConvC = "cccc3333-3333-4333-8333-333333333333"
)

func attachProcFD(t *testing.T, pid int, fd string, target string) {
	t.Helper()
	dir := filepath.Join(procDir(), strconv.Itoa(pid), "fd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, fd)); err != nil {
		t.Fatal(err)
	}
}

func makeAgyPresenceLock(t *testing.T, home, conv string) string {
	t.Helper()
	dir := filepath.Join(home, "antigravity-cli", "presence")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, conv+".lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAgyOutsideCloseSignalsOnlyMatchingConversationProcess(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	homeA := t.TempDir()
	homeB := t.TempDir()
	lockA := makeAgyPresenceLock(t, homeA, outsideConvA)
	lockB := makeAgyPresenceLock(t, homeB, outsideConvB)

	procFS(t,
		fakeProc{pid: 3101, comm: "agy", args: []string{"agy", "--gemini_dir=" + homeA}, ppid: 1},
		fakeProc{pid: 3102, comm: "agy", args: []string{"agy", "--gemini_dir=" + homeB}, ppid: 1},
		fakeProc{pid: 3103, comm: "agy", args: []string{"agy", "--gemini_dir=" + homeA, "usage"}, ppid: 1},
		fakeProc{pid: 3104, comm: "bash", args: []string{"bash"}, ppid: 1},
	)
	attachProcFD(t, 3101, "7", lockA)
	attachProcFD(t, 3102, "7", lockB)
	attachProcFD(t, 3103, "7", lockA) // helper subcommand must be ignored
	attachProcFD(t, 3104, "7", lockA) // non-agy process must be ignored

	dead := map[int]bool{}
	var sent []struct {
		pid int
		sig syscall.Signal
	}
	e := &Executor{
		poll: time.Millisecond,
		soft: 50 * time.Millisecond,
		sendSignal: func(pid int, sig syscall.Signal) error {
			if sig == 0 {
				if dead[pid] {
					return syscall.ESRCH
				}
				return nil
			}
			sent = append(sent, struct {
				pid int
				sig syscall.Signal
			}{pid, sig})
			if sig == syscall.SIGTERM {
				dead[pid] = true
			}
			return nil
		},
	}

	detail, err := e.Execute(t.Context(), action.Request{
		ID:           "close-outside-1",
		Kind:         action.SessionClose,
		Target:       "agy-11111111",
		Conversation: outsideConvA,
		Agent:        action.ResumeAgy,
	})
	if err != nil {
		t.Fatalf("outside agy close failed: %v", err)
	}
	if !strings.Contains(detail, "3101") || !strings.Contains(detail, "closed") {
		t.Errorf("detail = %q, want closed with pid 3101", detail)
	}
	if len(sent) != 1 || sent[0].pid != 3101 || sent[0].sig != syscall.SIGTERM {
		t.Fatalf("signals sent = %+v, want only SIGTERM to 3101", sent)
	}
	if dead[3102] || dead[3103] || dead[3104] {
		t.Errorf("untouched processes marked dead: %+v", dead)
	}
}

func TestAgyOutsideCloseRefusesZeroAndMultipleCandidatesWithoutSignaling(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	home := t.TempDir()
	lockA := makeAgyPresenceLock(t, home, outsideConvA)
	lockB := makeAgyPresenceLock(t, home, outsideConvB)

	procFS(t,
		fakeProc{pid: 3201, comm: "agy", args: []string{"agy", "--gemini_dir=" + home}, ppid: 1},
		fakeProc{pid: 3202, comm: "agy", args: []string{"agy", "--gemini_dir=" + home}, ppid: 1},
		fakeProc{pid: 3203, comm: "agy", args: []string{"agy", "--gemini_dir=" + home}, ppid: 1},
	)
	attachProcFD(t, 3201, "7", lockA)
	attachProcFD(t, 3202, "7", lockA) // second candidate for outsideConvA
	attachProcFD(t, 3203, "7", lockB) // different conversation

	signaled := false
	e := &Executor{
		poll: time.Millisecond,
		soft: 20 * time.Millisecond,
		sendSignal: func(pid int, sig syscall.Signal) error {
			if sig != 0 {
				signaled = true
			}
			return nil
		},
	}

	// Two candidates holding outsideConvA -> refuse, signal nothing.
	if _, err := e.Execute(t.Context(), action.Request{
		ID: "two", Kind: action.SessionClose, Target: "agy-11111111",
		Conversation: outsideConvA, Agent: action.ResumeAgy,
	}); err == nil || !strings.Contains(err.Error(), "2 outside Gemini processes") {
		t.Errorf("two candidates err = %v, want refusal naming 2 candidates", err)
	}
	// Zero candidates holding outsideConvC -> refuse, signal nothing.
	if _, err := e.Execute(t.Context(), action.Request{
		ID: "none", Kind: action.SessionClose, Target: "agy-33333333",
		Conversation: outsideConvC, Agent: action.ResumeAgy,
	}); err == nil || !strings.Contains(err.Error(), "no outside Gemini process") {
		t.Errorf("zero candidates err = %v, want refusal naming no process", err)
	}
	if signaled {
		t.Fatal("signaled a process despite ambiguous or missing candidate")
	}
}

func TestAgyOutsideCloseRefusesWithoutSIGKILLWhenProcessStaysAlive(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	home := t.TempDir()
	lockA := makeAgyPresenceLock(t, home, outsideConvA)

	procFS(t,
		fakeProc{pid: 3301, comm: "agy", args: []string{"agy", "--gemini_dir=" + home}, ppid: 1},
	)
	attachProcFD(t, 3301, "7", lockA)

	var sigs []syscall.Signal
	e := &Executor{
		poll: time.Millisecond,
		soft: 15 * time.Millisecond,
		sendSignal: func(pid int, sig syscall.Signal) error {
			if sig != 0 {
				sigs = append(sigs, sig)
			}
			return nil // process stays alive after SIGTERM
		},
	}

	_, err := e.Execute(t.Context(), action.Request{
		ID: "stuck", Kind: action.SessionClose, Target: "agy-11111111",
		Conversation: outsideConvA, Agent: action.ResumeAgy,
	})
	if err == nil || !strings.Contains(err.Error(), "still alive") {
		t.Fatalf("alive process err = %v, want still alive refusal", err)
	}
	if !slices.Equal(sigs, []syscall.Signal{syscall.SIGTERM}) {
		t.Fatalf("signals = %v, want only [SIGTERM] with no SIGKILL escalation", sigs)
	}
}

func TestAgyOutsideCloseGuardsAncestorCallerAndConfinedCollector(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	home := t.TempDir()
	lockA := makeAgyPresenceLock(t, home, outsideConvA)

	// Ancestor protection through e.signal: if the matched agy is our ancestor,
	// e.signal refuses without invoking sendSignal.
	procFS(t,
		fakeProc{pid: 3401, comm: "agy", args: []string{"agy", "--gemini_dir=" + home}, ppid: 1},
		fakeProc{pid: fakeSelf, comm: "aacpanel-exec", args: []string{"aacpanel-exec"}, ppid: 3401},
	)
	attachProcFD(t, 3401, "7", lockA)

	called := false
	e := &Executor{
		poll: time.Millisecond,
		soft: 20 * time.Millisecond,
		sendSignal: func(pid int, sig syscall.Signal) error {
			if sig != 0 {
				called = true
			}
			return nil
		},
	}
	if _, err := e.Execute(t.Context(), action.Request{
		ID: "anc", Kind: action.SessionClose, Target: "agy-11111111",
		Conversation: outsideConvA, Agent: action.ResumeAgy,
	}); err == nil || !strings.Contains(err.Error(), "ancestor") {
		t.Errorf("ancestor err = %v, want ancestor refusal", err)
	}
	if called {
		t.Fatal("sendSignal was called on an ancestor process")
	}

	// MCP caller cannot close an outside agy session.
	if _, err := e.Execute(t.Context(), action.Request{
		ID: "caller", Kind: action.SessionClose, Target: "agy-11111111",
		Conversation: outsideConvA, Agent: action.ResumeAgy, Caller: outsideConvB,
	}); err == nil {
		t.Error("caller close on outside agy succeeded, want refusal")
	}
	if called {
		t.Fatal("sendSignal was called on a caller-initiated outside close")
	}

	// Confined executor (systemd user namespace) verifies conversation via
	// collector seen.sock rather than direct /proc/<pid>/fd.
	procFS(t,
		fakeProc{pid: 3501, comm: "agy", args: []string{"agy", "--gemini_dir=" + home}, ppid: 1, start: "901"},
		fakeProc{pid: 3502, comm: "agy", args: []string{"agy", "--gemini_dir=" + home}, ppid: 1, start: "902"},
	)
	hostproctest.Confine(t, procDir())
	col := hostproctest.Start(t)
	col.AgyConversations(3501, outsideConvA)
	col.AgyConversations(3502, outsideConvB)

	dead := map[int]bool{}
	var gotPID int
	e2 := &Executor{
		poll: time.Millisecond,
		soft: 50 * time.Millisecond,
		sendSignal: func(pid int, sig syscall.Signal) error {
			if sig == 0 {
				if dead[pid] {
					return syscall.ESRCH
				}
				return nil
			}
			gotPID = pid
			dead[pid] = true
			return nil
		},
	}
	if _, err := e2.Execute(t.Context(), action.Request{
		ID: "confined", Kind: action.SessionClose, Target: "agy-11111111",
		Conversation: outsideConvA, Agent: action.ResumeAgy,
	}); err != nil {
		t.Fatalf("confined outside agy close failed: %v", err)
	}
	if gotPID != 3501 || dead[3502] {
		t.Fatalf("confined close signaled pid %d (dead=%v), want only 3501", gotPID, dead)
	}

	// A conversation actively held by a panel agy holder is refused by the
	// outside close path without signaling its process.
	held := startFakeAgyHolder(t, outsideConvC, "held-gem")
	heldSignaled := false
	e3 := &Executor{
		poll: time.Millisecond,
		soft: 20 * time.Millisecond,
		sendSignal: func(pid int, sig syscall.Signal) error {
			if sig != 0 {
				heldSignaled = true
			}
			return nil
		},
	}
	if _, err := e3.Execute(t.Context(), action.Request{
		ID: "held", Kind: action.SessionClose, Target: "agy-33333333",
		Conversation: held.sid, Agent: action.ResumeAgy,
	}); err == nil || !strings.Contains(err.Error(), "held by panel session") {
		t.Errorf("panel-held agy through outside close err = %v, want refusal", err)
	}
	if heldSignaled {
		t.Fatal("outside close signaled a panel-held agy session")
	}
}
