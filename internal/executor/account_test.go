package executor

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/checklist"
	"aacpanel/internal/codex"
	"aacpanel/internal/codex/codextest"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostproc/hostproctest"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/seen"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/sessionpin"
	"aacpanel/internal/stream"
)

// panelRoot is a root of the panel for the executor, with the layout marker
// when it has one, and a file beside it no action may touch.
func panelRoot(t *testing.T, layout string) (root string, beside string) {
	t.Helper()
	base := t.TempDir()
	root, beside = filepath.Join(base, "root"), filepath.Join(base, "beside")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if layout != "" {
		if err := os.WriteFile(filepath.Join(root, "layout"), []byte(layout+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(beside, []byte("not the panel's"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_ROOT", root)
	// The make of an account wires shared/ with the kit the contours the host
	// lists carry, and with no list the host's is the personal ~/.claude: a
	// home of the machine the tests run on would wire it.
	t.Setenv("HOME", base)
	t.Setenv(registry.HomeEnv, "")
	t.Setenv(registry.RegistryEnv, "")
	return root, beside
}

func accountRequest(kind action.Kind, contour, agent, name string) action.Request {
	return action.Request{ID: "a1", Kind: kind, Target: name, Account: &action.AccountRef{Contour: contour, Agent: agent}}
}

func homeOf(t *testing.T, detail string) action.AccountHome {
	t.Helper()
	var home action.AccountHome
	if err := json.Unmarshal([]byte(detail), &home); err != nil {
		t.Fatalf("the detail %q is no home: %v", detail, err)
	}
	return home
}

// snapshot is every path under dir with its mode.
func snapshot(t *testing.T, dir string) map[string]fs.FileMode {
	t.Helper()
	out := map[string]fs.FileMode{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[path] = info.Mode()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The executor makes the home of an account under the panel's root it reads
// itself, for the user alone; making it again changes nothing, and a look
// at it changes nothing either and names the same directory.
func TestAnAccountHomeIsMadeUnderThePanelRoot(t *testing.T) {
	root, beside := panelRoot(t, "1")
	e := &Executor{}

	detail, err := e.Execute(t.Context(), accountRequest(action.AccountMake, "work", "claude", "one"))
	if err != nil {
		t.Fatal(err)
	}
	home := homeOf(t, detail)
	want := filepath.Join(root, "contours", "work", "claude", "accounts", "one")
	if home.Dir != want || home.Missing {
		t.Errorf("the home is %+v, want %s", home, want)
	}
	if st, err := os.Stat(want); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the home on disk is %v, %v", st, err)
	}
	if err := os.WriteFile(filepath.Join(root, "contours", "work", "claude", "shared", "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if home := homeOf(t, mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))); len(home.Linked) != 1 {
		t.Errorf("made again the home links %q, want the new entry of shared/", home.Linked)
	}
	before := snapshot(t, root)
	if home := homeOf(t, mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))); len(home.Linked)+len(home.Returned)+len(home.Detached) > 0 {
		t.Errorf("made a third time the home did %+v", home)
	}
	look := homeOf(t, mustExecute(t, e, accountRequest(action.AccountDrop, "work", "claude", "one")))
	if look.Dir != want || look.Missing {
		t.Errorf("a look names %+v", look)
	}
	if after := snapshot(t, root); !maps.Equal(before, after) {
		t.Errorf("making the home again or looking at it changed the root:\nbefore %v\nafter  %v", before, after)
	}
	if none := homeOf(t, mustExecute(t, e, accountRequest(action.AccountDrop, "work", "claude", "two"))); !none.Missing ||
		none.Dir != filepath.Join(root, "contours", "work", "claude", "accounts", "two") {
		t.Errorf("a look at an account with no home says %+v", none)
	}
	if raw, err := os.ReadFile(beside); err != nil || string(raw) != "not the panel's" {
		t.Errorf("the file beside the root is %q, %v", raw, err)
	}
}

// A host whose panel has no root of its own yet makes no homes of accounts,
// and says why: the request is refused before anything is written.
func TestAnAccountHomeNeedsThePanelRoot(t *testing.T) {
	root, _ := panelRoot(t, "")
	e := &Executor{}
	for _, kind := range []action.Kind{action.AccountMake, action.AccountDrop} {
		_, err := e.Execute(t.Context(), accountRequest(kind, "work", "claude", "one"))
		if !errors.Is(err, action.ErrNoLayout) {
			t.Errorf("%s on a host without the root gave %v", kind, err)
		}
	}
	if resp := action.Failed("a1", action.ErrNoLayout, 0); resp.Code != action.NoLayout || !strings.Contains(resp.Error, "migrate") {
		t.Errorf("the refusal travels as %+v", resp)
	}
	if got := snapshot(t, root); len(got) != 1 {
		t.Errorf("the root without a layout gained %v", got)
	}
}

// No name takes a home out of the root: what is not one plain entry of a
// directory is refused, and nothing is written anywhere.
func TestAnAccountHomeStaysInTheRoot(t *testing.T) {
	root, _ := panelRoot(t, "1")
	base := filepath.Dir(root)
	before := snapshot(t, base)
	e := &Executor{}
	for _, c := range [][3]string{
		{"..", "claude", "one"}, {"work", "claude", ".."}, {"work/../..", "claude", "one"},
		{"work", "claude", "../../../beside"}, {"work", "../codex", "one"}, {"work", "gemini", "one"},
	} {
		if _, err := e.Execute(t.Context(), accountRequest(action.AccountMake, c[0], c[1], c[2])); err == nil {
			t.Errorf("a home of %q went in", c)
		}
	}
	if after := snapshot(t, base); !maps.Equal(before, after) {
		t.Errorf("a refused home wrote:\nbefore %v\nafter  %v", before, after)
	}
}

// Letting the home of a codex account go stops the daemon on it, with
// codex's own command under its CODEX_HOME, and waits for it to go: the
// daemon lives in a unit of its own, and left running it writes into a home
// no account stands for. One that holds a thread stays, and the drop is
// refused with the thread named.
func TestADropStopsTheCodexDaemonOfTheHome(t *testing.T) {
	root, _ := panelRoot(t, "1")
	e := &Executor{}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "codex", "one"))
	home := filepath.Join(root, "contours", "work", "codex", "accounts", "one")
	srv := codextest.New(t)
	if err := os.MkdirAll(filepath.Dir(codex.SocketPath(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(srv.Socket(), codex.SocketPath(home)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	said, program := filepath.Join(dir, "said"), filepath.Join(dir, "codex")
	script := "#!/bin/sh\nprintf '%s %s' \"$CODEX_HOME\" \"$*\" > " + said + ".tmp && mv " + said + ".tmp " + said + "\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(codexEnv, program)

	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	thread := "019a0000-0000-7000-8000-00000000abcd"
	srv.Add(codextest.Thread{ID: thread})
	_, err := e.Execute(t.Context(), accountRequest(action.AccountDrop, "work", "codex", "one"))
	want := "the account stays for now: codex still holds " + codex.SessionName(thread) + ", closed a moment ago"
	if !errors.Is(err, action.ErrHomeBusy) || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("a drop on a daemon with a closed thread gave %v", err)
	}
	if resp := action.Failed("a1", err, 0); resp.Code != action.HomeBusy {
		t.Errorf("the refusal travels as %+v", resp)
	}
	if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stream.StatePath(thread), []byte(`{"agent":"codex"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = e.Execute(t.Context(), accountRequest(action.AccountDrop, "work", "codex", "one"))
	want = "the account stays: its codex sessions " + codex.SessionName(thread) + " run on it — close them"
	if !errors.Is(err, action.ErrHomeBusy) || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("a drop on a daemon with a live session gave %v", err)
	}
	if _, err := os.Stat(said); err == nil {
		t.Error("a daemon with a thread was told to stop")
	}

	srv.Unload(thread)
	go func() {
		for range 250 {
			if _, err := os.Stat(said); err == nil {
				srv.Close()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	if got := homeOf(t, mustExecute(t, e, accountRequest(action.AccountDrop, "work", "codex", "one"))); got.Dir != home || got.Missing {
		t.Errorf("the drop names %+v", got)
	}
	if raw, _ := os.ReadFile(said); string(raw) != home+" app-server daemon stop" {
		t.Errorf("codex was told to stop as %q", raw)
	}
	if codex.Running(home) {
		t.Error("the daemon still takes connections after the drop")
	}
}

// From the executor's namespace an app-server of codex whose environment
// nobody read may be the daemon or the updater of any home of its user: a
// drop of a codex account leaves the home as it is, tells nothing to stop, and
// says what is not known — not that a stop failed.
func TestADropOfACodexAccountRefusesAProcessItCannotRead(t *testing.T) {
	panelRoot(t, "1")
	e := &Executor{}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "codex", "one"))
	dir := t.TempDir()
	said, program := filepath.Join(dir, "said"), filepath.Join(dir, "codex")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho \"$*\" > "+said+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(codexEnv, program)
	procFS(t,
		fakeProc{pid: 19345, comm: "codex", args: []string{"codex", "app-server"}, ppid: 1, start: "1234"},
		fakeProc{pid: 19435, comm: "codex", args: []string{"codex", "app-server", "daemon", "pid-update-loop"}, ppid: 1, start: "1234"})
	hostproctest.Confine(t, os.Getenv(procEnv))
	const want = "the account stays: it cannot be told whether the codex processes 19345, 19435 run on it, " +
		"the executor's journal says why"
	drop := func(t *testing.T) {
		t.Helper()
		_, err := e.Execute(t.Context(), accountRequest(action.AccountDrop, "work", "codex", "one"))
		if !errors.Is(err, action.ErrHomeBusy) || err.Error() != want {
			t.Errorf("a drop beside app-servers nobody read gave %v, want %q", err, want)
		}
		if _, err := os.Stat(said); err == nil {
			t.Error("codex was told to stop a home it cannot be told runs on it")
		}
	}

	t.Run("the collector does not answer", func(t *testing.T) {
		t.Setenv(seen.DirEnv, t.TempDir())
		drop(t)
	})
	t.Run("the collector will not read", func(t *testing.T) {
		hostproctest.Start(t).Refuse("CODEX_HOME")
		drop(t)
	})
}

// A drop of an agy account leaves the home as it is while an agy runs on it:
// one handed the home as its data directory, by --gemini_dir of agy or
// --gemini-dir of agy acp, whole or as the next argument, or by a link that
// leads to it. An agy on another home, or handed a relative directory — the
// directory of agy's, which the executor cannot read, not the executor's
// own, is what it is relative to — is not the home's, and once the agy of
// the home is gone the drop goes on.
func TestADropOfAnAgyAccountWaitsForItsAgy(t *testing.T) {
	root, _ := panelRoot(t, "1")
	e := &Executor{}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "agy", "one"))
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "agy", "two"))
	home := filepath.Join(root, "contours", "work", "agy", "accounts", "one")
	other := filepath.Join(root, "contours", "work", "agy", "accounts", "two")
	old := filepath.Join(t.TempDir(), ".gemini-work")
	if err := os.Symlink(home, old); err != nil {
		t.Fatal(err)
	}
	beside := []fakeProc{
		{pid: 501, comm: "agy", args: []string{"/home/u/.local/bin/agy", "--gemini_dir=" + other}, ppid: 1},
		{pid: 502, comm: "agy", args: []string{"agy", "--gemini_dir", "accounts/one"}, ppid: 1},
		{pid: 503, comm: "claude", args: []string{"claude", "--gemini_dir=" + home}, ppid: 1},
		{pid: 504, comm: "agy", args: []string{"agy", "chat"}, ppid: 1},
	}
	for _, c := range []struct {
		name string
		args []string
	}{
		{"by the flag of agy", []string{"/home/u/.local/bin/agy", "--gemini_dir=" + home}},
		{"by the flag of agy acp", []string{"agy", "acp", "--gemini-dir", home}},
		{"by a link to the home", []string{"agy", "--gemini_dir=" + old, "usage"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			procFS(t, append(beside, fakeProc{pid: 4242, comm: "agy", args: c.args, ppid: 1})...)
			_, err := e.Execute(t.Context(), accountRequest(action.AccountDrop, "work", "agy", "one"))
			want := "the account stays: agy runs on its home, processes 4242 — close them, then delete the account again"
			if !errors.Is(err, action.ErrHomeBusy) || err.Error() != want {
				t.Errorf("a drop under a live agy gave %v, want %q", err, want)
			}
		})
	}
	procFS(t, beside...)
	t.Chdir(filepath.Join(root, "contours", "work", "agy"))
	if got := homeOf(t, mustExecute(t, e, accountRequest(action.AccountDrop, "work", "agy", "one"))); got.Dir != home || got.Missing {
		t.Errorf("with no agy on the home the drop names %+v", got)
	}
}

func mustExecute(t *testing.T, e *Executor, req action.Request) string {
	t.Helper()
	detail, err := e.Execute(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return detail
}

// onAccount is a project of a temporary project root that starts on account
// name of contour work.
func onAccount(t *testing.T, name string) *action.Project {
	t.Helper()
	projects := t.TempDir()
	t.Setenv(projectRootsEnv, projects)
	return &action.Project{Path: projects, Session: "site",
		Account: &action.AccountRef{Contour: "work", Agent: "claude", Name: name}}
}

// A session starts on an account by its names alone: the executor guards the
// home first — a file the agent wrote over a link goes back into shared/,
// and the shared copy it replaced is kept in detached/ — names the home and
// what the guard did, and starts claude with the home as its config
// directory, picked by the directory, on the binary the account's sign-in
// runs and not through a wrapper of the contour.
func TestASessionStartsOnTheGuardedHomeOfItsAccount(t *testing.T) {
	root, _ := panelRoot(t, "1")
	e := &Executor{}
	agent := filepath.Join(root, "contours", "work", "claude")
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))
	shared, home := filepath.Join(agent, "shared", "settings.json"), filepath.Join(agent, "accounts", "one", "settings.json")
	if err := os.WriteFile(shared, []byte(`{"was":"shared"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(shared, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home, []byte(`{"wrote":"one"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	p := onAccount(t, "one")
	got, err := e.StartHome(p)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(agent, "accounts", "one")
	if got == nil || got.Dir != want || p.ConfigDir != want {
		t.Fatalf("the session starts on %+v, the project on %q; want %s", got, p.ConfigDir, want)
	}
	if !slices.Equal(got.Returned, []string{"settings.json"}) || !slices.Equal(got.Detached, []string{"settings.json"}) {
		t.Errorf("the guard said %+v", got)
	}
	if raw, err := os.ReadFile(shared); err != nil || string(raw) != `{"wrote":"one"}` {
		t.Errorf("shared/ holds %q, %v — the account's newer write did not come back", raw, err)
	}
	if to, err := os.Readlink(home); err != nil || to != shared {
		t.Errorf("the account's entry is %q, %v — not a link to shared/ again", to, err)
	}
	kept, _ := filepath.Glob(filepath.Join(agent, "detached", "one", "settings.json.*"))
	if len(kept) != 1 {
		t.Fatalf("detached/ keeps %v", kept)
	}
	if raw, _ := os.ReadFile(kept[0]); string(raw) != `{"was":"shared"}` {
		t.Errorf("the copy kept aside is %q", raw)
	}

	// The contour's wrapper may route by a rule of its own: the account starts
	// on the binary its sign-in runs, and without one it does not start.
	t.Setenv("HOME", t.TempDir())
	p.ClaudeBin = filepath.Join(t.TempDir(), "claude-work")
	if _, err := chooseProject("site", p); err == nil || !strings.Contains(err.Error(), nativeClaude()) {
		t.Errorf("a start on an account with no binary of its sign-in gave %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(nativeClaude()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeClaude(), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	chosen, err := chooseProject("site", p)
	if err != nil {
		t.Fatal(err)
	}
	if chosen.ConfigDir != want || !chosen.ConfigOverride || chosen.ClaudeBin != nativeClaude() {
		t.Errorf("claude starts on %q through %s, picked by the directory: %v; want %s", chosen.ConfigDir, chosen.ClaudeBin,
			chosen.ConfigOverride, nativeClaude())
	}
	p.Account, p.ConfigDir = nil, ""
	if chosen, err := chooseProject("site", p); err != nil || chosen.ClaudeBin != p.ClaudeBin {
		t.Errorf("a start without an account goes through %q, %v; want the contour's %s", chosen.ClaudeBin, err, p.ClaudeBin)
	}
}

// A start on an account the executor cannot place is refused before
// anything is written: a host without the panel's root, a home that is not
// there — the executor makes none — and the path of a home named as a config
// directory; a request naming an account and a config directory at once is
// refused by its form.
func TestASessionOnAnAccountWithoutItsHomeIsRefused(t *testing.T) {
	root, _ := panelRoot(t, "")
	e := &Executor{}
	if _, err := e.StartHome(onAccount(t, "one")); !errors.Is(err, action.ErrNoLayout) {
		t.Errorf("a host without the root gave %v", err)
	}

	if err := os.WriteFile(filepath.Join(root, "layout"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, root)
	p := onAccount(t, "one")
	if home, err := e.StartHome(p); err == nil || !strings.Contains(err.Error(), "not found") || home != nil || p.ConfigDir != "" {
		t.Errorf("an account without its home gave %+v, %v", home, err)
	}
	if after := snapshot(t, root); !maps.Equal(before, after) {
		t.Errorf("a refused start wrote in the root:\nbefore %v\nafter  %v", before, after)
	}

	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))
	named := onAccount(t, "one")
	named.Account, named.ConfigDir = nil, filepath.Join(root, "contours", "work", "claude", "accounts", "one")
	if _, err := e.StartHome(named); err == nil || !strings.Contains(err.Error(), "by its name") {
		t.Errorf("the path of a home as a config directory gave %v", err)
	}

	both := onAccount(t, "one")
	both.ConfigDir = "/home/u/.claude-work"
	req := action.Request{ID: "a1", Kind: action.SessionOpen, Target: "site", Project: both}
	if err := req.Validate(); err == nil || !strings.Contains(err.Error(), "not on both") {
		t.Errorf("an account and a config directory at once gave %v", err)
	}
}

// The guard of the service brings a home back in line, and says a home that
// is not there is missing without making it.
func TestAGuardOfAnAccountMakesNoHome(t *testing.T) {
	root, _ := panelRoot(t, "1")
	e := &Executor{}
	before := snapshot(t, root)
	none := homeOf(t, mustExecute(t, e, accountRequest(action.AccountGuard, "work", "claude", "one")))
	if !none.Missing || none.Dir != filepath.Join(root, "contours", "work", "claude", "accounts", "one") {
		t.Errorf("a guard of an account with no home says %+v", none)
	}
	if after := snapshot(t, root); !maps.Equal(before, after) {
		t.Errorf("a guard of a missing home wrote:\nbefore %v\nafter  %v", before, after)
	}

	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))
	agent := filepath.Join(root, "contours", "work", "claude")
	if err := os.WriteFile(filepath.Join(agent, "accounts", "one", "keybindings.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := homeOf(t, mustExecute(t, e, accountRequest(action.AccountGuard, "work", "claude", "one")))
	if got.Missing || !slices.Equal(got.Returned, []string{"keybindings.json"}) {
		t.Errorf("the guard said %+v", got)
	}
	if _, err := os.Stat(filepath.Join(agent, "shared", "keybindings.json")); err != nil {
		t.Errorf("the entry did not come back into shared/: %v", err)
	}
}

// The accounts of a working contour share their live sessions through a
// link: read through every account, a session is still one, and its name
// finds it without a word of ambiguity.
func TestALiveSessionOfAccountsIsOneSession(t *testing.T) {
	root, _ := panelRoot(t, "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv(registry.HomeEnv, "")
	t.Setenv(registry.RegistryEnv, "")
	t.Setenv(sessionsEnv, "")
	shared := filepath.Join(root, "contours", "work", "claude", "shared", "sessions")
	if err := os.MkdirAll(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	e := &Executor{}
	for _, name := range []string{"one", "two"} {
		mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", name))
	}
	procFS(t, fakeProc{pid: 4242, comm: "claude", start: "77"})
	sessionFilesIn(t, shared, fakeSession{pid: 4242, name: "site", start: "77"})

	if found, _, err := liveSessionsByName("site"); err != nil || len(found) != 1 {
		t.Fatalf("the session is found %d times (%v)", len(found), err)
	}
	if s, err := findOneLiveSession("site"); err != nil || s.PID != 4242 {
		t.Errorf("the session by its name is %+v, %v", s, err)
	}
}

// What is kept of a session by its place is its contour's: a role, a
// checklist, the messages and a pin a session on one account keeps, a
// session of the same name and directory on another account of the contour
// reads — the same session after its binding moved to another account keeps
// them. An account of another contour reads none of them.
func TestTheAccountsOfAContourShareWhatIsKeptOfASession(t *testing.T) {
	agent := filepath.Join(t.TempDir(), "root", "contours", "work", "claude")
	project := t.TempDir()
	on := func(contour, account string) mcp.Place {
		return mcp.Place{ConfigDir: filepath.Join(filepath.Dir(filepath.Dir(agent)), contour, "claude", "accounts", account), Dir: project}
	}
	one, two, other := on("work", "one"), on("work", "two"), on("acme", "one")
	dirs := t.TempDir()
	roles, lists, intents, pins := filepath.Join(dirs, "roles"), filepath.Join(dirs, "checklists"),
		filepath.Join(dirs, "intents"), filepath.Join(dirs, "pins")
	now := time.Now()

	if _, err := role.Keep(roles, one, "site", "the lead of the site", role.ByPerson, now); err != nil {
		t.Fatal(err)
	}
	if _, err := checklist.Keep(lists, mcp.Binding{Place: one, Name: "site", SessionID: "s-1", PID: 42},
		[]checklist.Item{{Text: "ship", Status: "active"}}, "", now); err != nil {
		t.Fatal(err)
	}
	if err := sessionintent.Keep(intents, one, "site", sessionintent.Values{sessionintent.Restart: "go on"}); err != nil {
		t.Fatal(err)
	}
	if err := sessionpin.Keep(pins, one, "site", true, now); err != nil {
		t.Fatal(err)
	}

	if r := role.Read(roles, two, "site"); r == nil || r.Role != "the lead of the site" {
		t.Errorf("the other account reads the role %+v", r)
	}
	if c := checklist.Read(lists, two, "site"); c == nil || len(c.Items) != 1 || c.Items[0].Text != "ship" {
		t.Errorf("the other account reads the checklist %+v", c)
	}
	if v, err := sessionintent.Read(intents, two, "site"); err != nil || v[sessionintent.Restart] != "go on" {
		t.Errorf("the other account reads the messages %v, %v", v, err)
	}
	if p, err := sessionpin.Read(pins, two, "site"); err != nil || p == nil {
		t.Errorf("the other account reads the pin %+v, %v", p, err)
	}

	if r := role.Read(roles, other, "site"); r != nil {
		t.Errorf("an account of another contour reads the role %+v", r)
	}
	if c := checklist.Read(lists, other, "site"); c != nil {
		t.Errorf("an account of another contour reads the checklist %+v", c)
	}
}

// claude -p the executor runs for a session — the review of its checklist,
// the reading of its question — runs on the account the session spends. A
// session on the home of an account, found through the directory of live
// sessions the accounts of its contour share, runs it on the home its own
// environment names, as its config directory: no route of the registry
// knows that home, and a wrapper picking the account by the directory is not
// asked.
func TestClaudePOfASessionOnAnAccountRunsOnItsHome(t *testing.T) {
	root, _ := panelRoot(t, "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(registry.HomeEnv, "")
	t.Setenv(registry.RegistryEnv, "")
	t.Setenv(sessionsEnv, "")
	agent := filepath.Join(root, "contours", "work", "claude")
	if err := os.MkdirAll(filepath.Join(agent, "shared", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := &Executor{}
	for _, name := range []string{"one", "two"} {
		mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", name))
	}
	two := filepath.Join(agent, "accounts", "two")
	procFS(t, fakeProc{pid: 4242, comm: "claude", start: "77", env: []string{"HOME=/home/u", "CLAUDE_CONFIG_DIR=" + two}})
	sessionFilesIn(t, filepath.Join(agent, "shared", "sessions"), fakeSession{pid: 4242, name: "site", start: "77", sid: senderSID})
	ran := filepath.Join(t.TempDir(), "ran")
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat > /dev/null\nprintf '%s\\n%s\\n' \"$CLAUDE_CONFIG_DIR\" \"$PWD\" > "+ran+
		"\nprintf '%s' \"$VERDICT\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(probeClaudeEnv, bin)
	away, err := probeDir("")
	if err != nil {
		t.Fatal(err)
	}
	ranOn := func(what string) {
		t.Helper()
		raw, err := os.ReadFile(ran)
		if want := two + "\n" + away + "\n"; err != nil || string(raw) != want {
			t.Errorf("claude -p of %s ran as %q, want on %s in %s (%v)", what, raw, two, away, err)
		}
		_ = os.Remove(ran)
	}

	t.Setenv("VERDICT", `{"result":"{\"current\":true,\"confidence\":0.9}"}`)
	input := action.ChecklistInput{Checklist: action.ChecklistState{Items: []checklist.Item{{Text: "Fix the hook", Status: checklist.Active}}}, Log: "CALL Edit: main.go"}
	if verdict, err := e.ChecklistCurrent(t.Context(), "site", senderSID, input); err != nil || !verdict.Current {
		t.Fatalf("the review of the checklist gave %+v, %v", verdict, err)
	}
	ranOn("the checklist")

	t.Setenv("VERDICT", `{"result":"{\"questions\":[],\"what\":\"\",\"action\":\"\"}"}`)
	if _, err := e.Question(t.Context(), "site", senderSID, "Publish?", "", nil); err != nil {
		t.Fatalf("the reading of the question gave %v", err)
	}
	ranOn("the question")
}

// A codex home whose daemon is gone and whose updater is left lets the
// updater go with the account: it waits for a daemon that never comes back.
// That of another home stays.
func TestADropTakesALeftUpdaterAlong(t *testing.T) {
	root, _ := panelRoot(t, "1")
	e := &Executor{}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "codex", "one"))
	home := filepath.Join(root, "contours", "work", "codex", "accounts", "one")
	_, alive := codextest.Updater(t, home)
	_, theirs := codextest.Updater(t, t.TempDir())
	mustExecute(t, e, accountRequest(action.AccountDrop, "work", "codex", "one"))
	for i := 0; alive() && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if alive() {
		t.Error("the updater of the home outlived the drop")
	}
	if !theirs() {
		t.Error("the updater of another home went too")
	}
}
