package executor

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/action"
	registry "aacpanel/internal/contours"
)

// accountsStand is a working contour of claude with the accounts work and
// work2, sharing their directory of live sessions, and the old place of the
// first home, a link to it, listed as the contour's configuration. Each
// background session given runs under its configuration directory, beside
// its service, which keeps its job in the jobs/ of that home; a hidden one
// has an environment nobody reads. claude is a script that writes down the
// directory it runs under and its arguments.
type bgSession struct {
	pid, daemon int
	name, job   string
	config      string
	hidden      bool
}

func accountsStand(t *testing.T, sessions ...func(work, work2, old string) bgSession) (calls string) {
	t.Helper()
	root, _ := panelRoot(t, "1")
	base := filepath.Dir(root)
	t.Setenv(sessionsEnv, "")
	shared := filepath.Join(root, "contours", "work", "claude", "shared", "sessions")
	if err := os.MkdirAll(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	e := &Executor{}
	for _, name := range []string{"work", "work2"} {
		mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", name))
	}
	accounts := filepath.Join(root, "contours", "work", "claude", "accounts")
	work, work2, old := filepath.Join(accounts, "work"), filepath.Join(accounts, "work2"), filepath.Join(base, ".claude-work")
	if err := os.Symlink(work, old); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.HomeEnv, old)

	_, cwd := launchDir(t, "proj")
	var procs []fakeProc
	for _, given := range sessions {
		s := given(work, work2, old)
		env := []string{"HOME=" + base, "CLAUDE_CONFIG_DIR=" + s.config}
		if s.hidden {
			env = nil
		}
		if err := os.MkdirAll(filepath.Join(s.config, "jobs", s.job), 0o700); err != nil {
			t.Fatal(err)
		}
		procs = append(procs,
			fakeProc{pid: s.pid, comm: "claude", args: []string{"claude"}, ppid: s.daemon, cwd: cwd, start: "1234", env: env},
			fakeProc{pid: s.daemon, comm: "claude", args: []string{"claude", "daemon"}, ppid: 1, start: "999", env: env})
		sessionFilesIn(t, shared, fakeSession{pid: s.pid, name: s.name, start: "1234", cwd: cwd, kind: "bg"})
		file := filepath.Join(shared, strconv.Itoa(s.pid)+".json")
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw[:len(raw)-1], []byte(`,"jobId":"`+s.job+`"}`)...)
		if err := os.WriteFile(file, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	procFS(t, procs...)

	bin := t.TempDir()
	binary := filepath.Join(bin, "claude")
	calls = filepath.Join(bin, "calls")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s %s\\n' \"$CLAUDE_CONFIG_DIR\" \"$*\" >> '"+calls+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(nativeClaude()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(binary, nativeClaude()); err != nil {
		t.Fatal(err)
	}
	return calls
}

// A background session of the second account is stopped under its own
// configuration directory, and one started at the old place of the first
// home under that place, where its service runs.
func TestABackgroundSessionOfAnAccountIsStoppedUnderIt(t *testing.T) {
	var want []string
	calls := accountsStand(t,
		func(_, work2, _ string) bgSession {
			want = append(want, work2+" stop 2cd94cf6")
			return bgSession{pid: 27566, daemon: 27184, name: "second", job: "2cd94cf6", config: work2}
		},
		func(_, _, old string) bgSession {
			want = append(want, old+" stop 3f7fd894")
			return bgSession{pid: 27600, daemon: 27100, name: "first", job: "3f7fd894", config: old}
		})
	e, _ := newTest(t, "")
	for _, name := range []string{"second", "first"} {
		if _, err := e.Execute(t.Context(), req(action.SessionBGStop, name)); err != nil {
			t.Fatalf("stopping %s: %v", name, err)
		}
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(strings.TrimSpace(string(raw)), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("claude ran as\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A background session whose environment cannot be read is told by its job:
// the home whose own jobs/ has it is the account it runs on.
func TestABackgroundSessionIsToldByItsJob(t *testing.T) {
	var want string
	calls := accountsStand(t, func(_, work2, _ string) bgSession {
		want = work2 + " stop 2cd94cf6"
		return bgSession{pid: 27566, daemon: 27184, name: "second", job: "2cd94cf6", config: work2, hidden: true}
	})
	e, _ := newTest(t, "")
	if _, err := e.Execute(t.Context(), req(action.SessionBGStop, "second")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(raw)); got != want {
		t.Errorf("claude ran as %q, want %q", got, want)
	}
}

// A claude account a session runs on stays, the session named, and a session
// of another account does not hold it.
func TestADropOfAClaudeAccountWaitsForItsSessions(t *testing.T) {
	calls := accountsStand(t,
		func(_, work2, _ string) bgSession {
			return bgSession{pid: 27566, daemon: 27184, name: "second", job: "2cd94cf6", config: work2}
		},
		func(work, _, _ string) bgSession {
			return bgSession{pid: 27600, daemon: 27100, name: "first", job: "3f7fd894", config: work}
		})
	_, err := (&Executor{}).Execute(t.Context(), accountRequest(action.AccountDrop, "work", "claude", "work2"))
	if !errors.Is(err, action.ErrHomeBusy) || !strings.Contains(err.Error(), "its sessions second run on it") {
		t.Fatalf("a drop of an account with a session on it gave %v", err)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("claude was called for an account that stays")
	}
}

// With no session on it, a drop of a claude account stops the background
// service of its home the way claude stops one, under the home, and waits for
// it to go; a home with no service has nothing to stop.
func TestADropOfAClaudeAccountStopsItsService(t *testing.T) {
	calls := accountsStand(t)
	root := os.Getenv("AACP_ROOT")
	work2 := filepath.Join(root, "contours", "work", "claude", "accounts", "work2")
	mustExecute(t, &Executor{}, accountRequest(action.AccountDrop, "work", "claude", "work"))
	if _, err := os.Stat(calls); err == nil {
		t.Fatal("claude was called for a home with no service")
	}

	procFS(t, fakeProc{pid: 27184, comm: "2.1.335", args: []string{"claude", "daemon"}, ppid: 1})
	if err := os.MkdirAll(filepath.Join(work2, "daemon"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work2, "daemon", "roster.json"), []byte(`{"proto":1,"supervisorPid":27184,"workers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	gone := "rm -rf '" + filepath.Join(os.Getenv(procEnv), "27184") + "'\n"
	script := "#!/bin/sh\nprintf '%s %s\\n' \"$CLAUDE_CONFIG_DIR\" \"$*\" >> '" + calls + "'\n" + gone
	if err := os.WriteFile(filepath.Join(filepath.Dir(calls), "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	mustExecute(t, &Executor{}, accountRequest(action.AccountDrop, "work", "claude", "work2"))
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(raw)), work2+" daemon stop --any"; got != want {
		t.Errorf("claude ran as %q, want %q", got, want)
	}
}
