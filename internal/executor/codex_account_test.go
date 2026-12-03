package executor

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	"aacpanel/internal/codex/codextest"
	registry "aacpanel/internal/contours"
)

// codexAccounts is contour work on a root of the panel's own: codex accounts
// one and two the map made, a daemon serving the home of one, and a codex
// home the host lists for work with a daemon of its own.
type codexAccounts struct {
	e                *Executor
	one, contour     *codextest.Server
	root, agent      string
	homeOne, homeTwo string
	project          *action.Project
}

// onCodexAccounts lays out the scene and links an executor to every codex
// home of the host. Setup runs on the daemon of one before the link can
// observe it.
func onCodexAccounts(t *testing.T, setup ...func(*codextest.Server)) codexAccounts {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	sessionFiles(t)
	root, _ := panelRoot(t, "1")
	sc := codexAccounts{e: New(nil, ""), root: root, agent: filepath.Join(root, "contours", "work", "codex")}
	// codex keeps its plugins in shared/: every account links to them.
	putUpdateFile(t, filepath.Join(sc.agent, "shared", "plugins", "store", "known.json"), "{}", 0o600)
	for _, name := range []string{"one", "two"} {
		mustExecute(t, sc.e, accountRequest(action.AccountMake, "work", "codex", name))
	}
	sc.homeOne, sc.homeTwo = filepath.Join(sc.agent, "accounts", "one"), filepath.Join(sc.agent, "accounts", "two")
	sc.one = codextest.New(t)
	serve(t, sc.one, sc.homeOne)

	sc.contour = codextest.New(t)
	listed := filepath.Join(t.TempDir(), "work")
	if err := os.Symlink(sc.contour.Home, listed); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(t.TempDir(), ".claude-work")
	reg := filepath.Join(t.TempDir(), "registry.conf")
	if err := os.WriteFile(reg, []byte("work | /srv/work/ | "+config+" | -\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.RegistryEnv, reg)
	t.Setenv(registry.HomeEnv, "")
	t.Setenv(registry.CodexHomesEnv, listed)

	projects := t.TempDir()
	dir := filepath.Join(projects, "shop")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(projectRootsEnv, projects)
	server := toolServer
	toolServer = func() (string, error) { return panelTools, nil }
	t.Cleanup(func() { toolServer = server })

	for _, prepare := range setup {
		prepare(sc.one)
	}
	ctx, cancel := context.WithCancel(context.Background())
	sc.e.codex = codex.Start(ctx, registry.CodexHomes(), nil, sc.e.reportCodexTurn)
	t.Cleanup(func() {
		cancel()
		sc.e.codex.Wait()
	})
	sc.project = &action.Project{Path: dir, Session: "shop",
		Account: &action.AccountRef{Contour: "work", Agent: "codex", Name: "one"}}
	return sc
}

// serve puts the control socket of a daemon into a home: the daemon's own
// directory of it, where the daemon listens.
func serve(t *testing.T, srv *codextest.Server, home string) {
	t.Helper()
	if err := os.Symlink(filepath.Dir(srv.Socket()), filepath.Join(home, "app-server-control")); err != nil {
		t.Fatal(err)
	}
}

// startOn guards the home of the project's account and opens a codex thread
// of the project there, as the executor's server runs a start.
func (sc codexAccounts) startOn(t *testing.T) (*action.AccountHome, string, string, error) {
	t.Helper()
	p := *sc.project
	home, err := sc.e.StartHome(&p)
	if err != nil {
		return nil, "", "", err
	}
	detail, name, err := open(t, sc.e, &p, `{"agent":"codex"}`)
	return home, detail, name, err
}

// heldUnder says whether the panel holds a thread under the name of a home.
func heldUnder(home, id string) bool {
	_, err := os.Stat(filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "aacpanel-stream", "codex-held", home, id))
	return err == nil
}

// A codex project bound to an account starts its thread in the daemon of the
// account's home, by the account's names: the home is guarded first — the
// plugins/ codex made a directory of its own goes back into shared/ — and
// neither the contour's own home nor another account's hears of the thread.
// The panel holds the thread under the home, apart from the contour's. An
// account made after the executor started is linked when a thread first
// starts on it.
func TestACodexProjectOnAnAccountStartsInTheDaemonOfItsHome(t *testing.T) {
	sc := onCodexAccounts(t)
	plugins := filepath.Join(sc.homeOne, "plugins")
	if err := os.Remove(plugins); err != nil {
		t.Fatal(err)
	}
	putUpdateFile(t, filepath.Join(plugins, "cache", "fresh", "plugin.json"), `{"v":1}`, 0o600)

	home, detail, name, err := sc.startOn(t)
	if err != nil {
		t.Fatal(err)
	}
	if home == nil || home.Dir != sc.homeOne || !slices.Contains(home.Linked, "plugins") {
		t.Errorf("the start guarded %+v", home)
	}
	if info, err := os.Lstat(plugins); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("plugins/ of the account is no link to shared/ again: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sc.agent, "shared", "plugins", "cache", "fresh", "plugin.json")); err != nil {
		t.Errorf("what codex wrote in its plugins/ did not come into shared/: %v", err)
	}
	if n := len(sc.one.Calls("thread/start")); n != 1 {
		t.Fatalf("the daemon of the account started %d threads, want one", n)
	}
	if n := len(sc.contour.Calls("thread/start")); n != 0 {
		t.Errorf("the contour's own daemon started %d threads", n)
	}
	if !strings.Contains(detail, "in the codex daemon of account one of contour work") {
		t.Errorf("New answered %q", detail)
	}
	found := sc.e.codex.Find(name)
	if len(found) != 1 || !heldUnder(filepath.Join("work", "one"), found[0].ID) || heldUnder("work", found[0].ID) {
		t.Errorf("the thread %+v is not held under the home of the account alone", found)
	}

	late := codextest.New(t)
	mustExecute(t, sc.e, accountRequest(action.AccountMake, "work", "codex", "late"))
	serve(t, late, filepath.Join(sc.agent, "accounts", "late"))
	sc.project.Account.Name = "late"
	if _, _, _, err := sc.startOn(t); err != nil {
		t.Fatal(err)
	}
	if n := len(late.Calls("thread/start")); n != 1 {
		t.Errorf("the daemon of an account made after the start started %d threads", n)
	}
}

// A thread of the archive resumes in the daemon of the home of the account
// the resume names — whichever account it began on, as the accounts share
// their rollouts — and a resume naming none goes to the contour's own home.
func TestACodexThreadResumesInTheDaemonOfItsAccount(t *testing.T) {
	sc := onCodexAccounts(t)
	const past = "019a2000-0000-7000-8000-00000000a1b2"
	for _, srv := range []*codextest.Server{sc.one, sc.contour} {
		srv.Add(codextest.Thread{ID: past, CWD: sc.project.Path, Model: "gpt-test", Created: 1791554348,
			Status: "notLoaded"})
	}
	resume := action.Request{Kind: action.SessionResume, Target: "shop", Resume: past, Agent: action.ResumeCodex,
		Contour: "work", Account: &action.AccountRef{Contour: "work", Agent: "codex", Name: "one"}}
	detail, _, err := sc.e.Open(t.Context(), resume)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "resumed in the codex daemon of account one of contour work") ||
		len(sc.one.Calls("thread/resume")) != 1 || len(sc.contour.Calls("thread/resume")) != 0 {
		t.Errorf("the resume on the account answered %q; the account's daemon resumed %d, the contour's %d",
			detail, len(sc.one.Calls("thread/resume")), len(sc.contour.Calls("thread/resume")))
	}

	const other = "019a2000-0000-7000-8000-00000000c3d4"
	sc.contour.Add(codextest.Thread{ID: other, CWD: sc.project.Path, Model: "gpt-test", Created: 1791554348,
		Status: "notLoaded"})
	resume.Resume, resume.Account = other, nil
	if _, _, err := sc.e.Open(t.Context(), resume); err != nil {
		t.Fatal(err)
	}
	if n := len(sc.contour.Calls("thread/resume")); n != 1 {
		t.Errorf("a resume naming no account resumed %d times in the contour's home", n)
	}

	// A contour whose homes are its accounts' alone has none for a resume
	// naming no account: no account's daemon is picked for it, and the
	// refusal says so rather than send the person to the host's list.
	_, started := fakeCodex(t, false)
	fakeSystemdRun(t)
	mustExecute(t, sc.e, accountRequest(action.AccountMake, "lab", "codex", "x"))
	lab := registry.CodexHome{Dir: filepath.Join(sc.root, "contours", "lab", "codex", "accounts", "x"), Contour: "lab", Account: "x"}
	if sc.e.codex.Ensure(lab) == nil {
		t.Fatal("the home of an account of lab is not linked")
	}
	wait := daemonWait
	daemonWait = 200 * time.Millisecond
	t.Cleanup(func() { daemonWait = wait })
	resume.Contour = "lab"
	if _, _, err := sc.e.Open(t.Context(), resume); err == nil ||
		!strings.Contains(err.Error(), "contour lab keeps codex in the homes of its accounts, and the map binds none") ||
		strings.Contains(err.Error(), registry.CodexHomesEnv) {
		t.Errorf("a resume in a contour of accounts alone, naming none, gave %v", err)
	}
	if _, err := os.Stat(started); err == nil {
		t.Error("a resume naming no account started the daemon of an account")
	}
}

// A daemon of an account that is not running is started on the account's
// home: CODEX_HOME names the home, in a unit of its own.
func TestTheDaemonOfAnAccountStartsOnItsHome(t *testing.T) {
	sc := onCodexAccounts(t, (*codextest.Server).Close)
	_, started := fakeCodex(t, false)
	unit := fakeSystemdRun(t)
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(started); err == nil {
				sc.one.Start(t)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if _, _, _, err := sc.startOn(t); err != nil {
		t.Fatal(err)
	}
	if got := string(readArgv(t, started)); got != "app-server daemon start\nCODEX_HOME="+sc.homeOne+"\n" {
		t.Errorf("codex started as %q", got)
	}
	if args := string(readArgv(t, unit)); !strings.Contains(args, "--setenv=CODEX_HOME="+sc.homeOne+"\n") {
		t.Errorf("the daemon unit went without the account's home: %q", args)
	}
	if n := len(sc.one.Calls("thread/start")); n != 1 {
		t.Errorf("the started daemon started %d threads", n)
	}
}

// A start or a resume on an account the executor cannot place is refused
// before anything is written or started: an account whose home is not there,
// and a host whose panel has no root of its own.
func TestACodexStartOnAnAccountWithoutItsHomeIsRefused(t *testing.T) {
	sc := onCodexAccounts(t)
	_, started := fakeCodex(t, false)
	before := snapshot(t, sc.root)
	sc.project.Account.Name = "gone"
	if _, _, _, err := sc.startOn(t); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("a start on an account without its home gave %v", err)
	}
	resume := action.Request{Kind: action.SessionResume, Target: "shop", Resume: "019a2000-0000-7000-8000-00000000a1b2",
		Agent: action.ResumeCodex, Contour: "work", Account: &action.AccountRef{Contour: "work", Agent: "codex", Name: "gone"}}
	if _, _, err := sc.e.Open(t.Context(), resume); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("a resume on an account without its home gave %v", err)
	}
	if err := os.Remove(filepath.Join(sc.root, "layout")); err != nil {
		t.Fatal(err)
	}
	sc.project.Account.Name, resume.Account.Name = "one", "one"
	if _, _, _, err := sc.startOn(t); !errors.Is(err, action.ErrNoLayout) {
		t.Errorf("a start on a host without the root gave %v", err)
	}
	if _, _, err := sc.e.Open(t.Context(), resume); !errors.Is(err, action.ErrNoLayout) {
		t.Errorf("a resume on a host without the root gave %v", err)
	}
	if err := os.WriteFile(filepath.Join(sc.root, "layout"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(t, sc.root); !maps.Equal(before, after) {
		t.Errorf("a refused start wrote in the root:\nbefore %v\nafter  %v", before, after)
	}
	if _, err := os.Stat(started); err == nil {
		t.Error("a refused start started a daemon")
	}
	if n := len(sc.one.Calls("thread/start")) + len(sc.one.Calls("thread/resume")); n != 0 {
		t.Errorf("a refused start reached a daemon %d times", n)
	}
}

// The executor coming up links every codex home of the host, the homes of
// the accounts among them, so it takes back the threads a daemon of an
// account holds; it starts no daemon of its own accord, however many
// accounts there are.
func TestTheExecutorStartsNoDaemonOfTheAccounts(t *testing.T) {
	sc := onCodexAccounts(t, (*codextest.Server).Close)
	_, started := fakeCodex(t, false)
	unit := fakeSystemdRun(t)
	panes := listCodexPanes
	listCodexPanes = func(context.Context) (string, error) { return "", nil }
	t.Cleanup(func() { listCodexPanes = panes })

	e := New(nil, "")
	ctx, cancel := context.WithCancel(context.Background())
	e.StartCodex(ctx)
	t.Cleanup(func() {
		cancel()
		e.codex.Wait()
	})
	for _, home := range []string{sc.homeOne, sc.homeTwo} {
		if e.codex.Home(home) == nil {
			t.Errorf("the executor keeps no link to the home %s", home)
		}
	}
	time.Sleep(300 * time.Millisecond)
	for _, path := range []string{started, unit} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("the start of the executor started a daemon: %s", path)
		}
	}
	if codex.Running(sc.homeOne) || codex.Running(sc.homeTwo) {
		t.Error("a daemon of an account runs after the start of the executor")
	}
}
