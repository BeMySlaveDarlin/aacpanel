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
	"aacpanel/internal/hostproc/hostproctest"
	"aacpanel/internal/seen"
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

// The executor runs in a user namespace of its own, where the kernel refuses
// it the environment of every session: the collector reads it instead, and a
// drop of a claude account sees the sessions on it — on the stream and in
// tmux, which no job tells — and not those of the account beside it.
func TestADropOfAClaudeAccountSeesItsSessionsFromItsNamespace(t *testing.T) {
	accountsStand(t)
	claude := filepath.Join(os.Getenv("AACP_ROOT"), "contours", "work", "claude")
	shared := filepath.Join(claude, "shared", "sessions")
	work, work2 := filepath.Join(claude, "accounts", "work"), filepath.Join(claude, "accounts", "work2")
	cwd := filepath.Join(os.Getenv(projectRootsEnv), "proj")
	sessionFilesIn(t, shared,
		fakeSession{pid: 31000, name: "w2cl", start: "1234", cwd: cwd},
		fakeSession{pid: 31100, name: "w2tm", start: "1234", cwd: cwd},
		fakeSession{pid: 31200, name: "w1cl", start: "1234", cwd: cwd})
	procFS(t,
		fakeProc{pid: 31000, comm: "claude", args: []string{"claude", "-p", "--input-format", "stream-json"}, ppid: 1, start: "1234"},
		fakeProc{pid: 31100, comm: "claude", args: []string{"claude"}, ppid: 1, start: "1234"},
		fakeProc{pid: 31200, comm: "claude", args: []string{"claude"}, ppid: 1, start: "1234"})
	hostproctest.Confine(t, os.Getenv(procEnv))
	collector := hostproctest.Start(t)
	collector.Env(31000, "CLAUDE_CONFIG_DIR", work2)
	collector.Env(31100, "CLAUDE_CONFIG_DIR", work2)
	collector.Env(31200, "CLAUDE_CONFIG_DIR", work)

	_, err := (&Executor{}).Execute(t.Context(), accountRequest(action.AccountDrop, "work", "claude", "work2"))
	if !errors.Is(err, action.ErrHomeBusy) || !strings.Contains(err.Error(), "its sessions w2cl, w2tm run on it") {
		t.Fatalf("a drop of an account with sessions on it, read from the executor's namespace, gave %v", err)
	}
}

// A session in the directory the accounts share that nothing places — its
// environment unread, or read with neither CLAUDE_CONFIG_DIR nor a HOME whose
// .claude shares the directory, and no job — may run on any of them: a drop of
// one of them is refused, the sessions named. A session on the default home
// of its HOME is placed there, and a background one by its job.
func TestADropOfAClaudeAccountRefusesASessionItCannotPlace(t *testing.T) {
	accountsStand(t)
	base := filepath.Dir(os.Getenv("AACP_ROOT"))
	claude := filepath.Join(os.Getenv("AACP_ROOT"), "contours", "work", "claude")
	shared := filepath.Join(claude, "shared", "sessions")
	work, work2 := filepath.Join(claude, "accounts", "work"), filepath.Join(claude, "accounts", "work2")
	if err := os.Symlink(work2, filepath.Join(base, ".claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "jobs", "3f7fd894"), 0o700); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(os.Getenv(projectRootsEnv), "proj")
	sessionFilesIn(t, shared,
		fakeSession{pid: 27600, name: "first", start: "1234", cwd: cwd, kind: "bg"},
		fakeSession{pid: 31000, name: "w2cl", start: "1234", cwd: cwd},
		fakeSession{pid: 31200, name: "w1cl", start: "1234", cwd: cwd},
		fakeSession{pid: 31300, name: "home", start: "1234", cwd: cwd})
	file := filepath.Join(shared, "27600.json")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(raw[:len(raw)-1], []byte(`,"jobId":"3f7fd894"}`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	procFS(t,
		fakeProc{pid: 27600, comm: "claude", args: []string{"claude"}, ppid: 1, start: "1234"},
		fakeProc{pid: 31000, comm: "claude", args: []string{"claude", "-p", "--input-format", "stream-json"}, ppid: 1, start: "1234"},
		fakeProc{pid: 31200, comm: "claude", args: []string{"claude"}, ppid: 1, start: "1234"},
		fakeProc{pid: 31300, comm: "claude", args: []string{"claude"}, ppid: 1, start: "1234"})
	hostproctest.Confine(t, os.Getenv(procEnv))
	drop := func(account string) error {
		_, err := (&Executor{}).Execute(t.Context(), accountRequest(action.AccountDrop, "work", "claude", account))
		return err
	}
	const tail = " — close them, then delete the account again"

	t.Run("the collector does not answer", func(t *testing.T) {
		t.Setenv(seen.DirEnv, t.TempDir())
		want := "the account stays: it cannot be told which account the sessions w2cl, w1cl, home run on, " +
			"the executor's journal says why" + tail
		if err := drop("work2"); !errors.Is(err, action.ErrHomeBusy) || !strings.Contains(err.Error(), want) {
			t.Errorf("a drop with sessions nothing places gave %v, want %q", err, want)
		}
	})
	t.Run("the collector answers", func(t *testing.T) {
		hostproctest.Start(t).Env(31300, "HOME", base)
		want := "the account stays: its sessions home run on it, and it cannot be told which account the sessions " +
			"w2cl, w1cl run on, the executor's journal says why" + tail
		if err := drop("work2"); !errors.Is(err, action.ErrHomeBusy) || !strings.Contains(err.Error(), want) {
			t.Errorf("a drop of the account the default home leads to gave %v, want %q", err, want)
		}
		want = "the account stays: its sessions first run on it, and it cannot be told which account the sessions " +
			"w2cl, w1cl run on, the executor's journal says why" + tail
		if err := drop("work"); !errors.Is(err, action.ErrHomeBusy) || !strings.Contains(err.Error(), want) {
			t.Errorf("a drop of the account a job tells gave %v, want %q", err, want)
		}
	})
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
