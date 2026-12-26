package executor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	"aacpanel/internal/codex/codextest"
	"aacpanel/internal/contourhome"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/install"
)

// The accounts of a working contour share the directory of the daemon's
// packages through shared/: an update installs the release there once a run,
// through one of them, and restarts the daemon of each — the idle one at
// once, the busy one when its turn is over. A restart pending is said by the
// home, its contour and its account, apart from the other account's, and the
// old releases go once no daemon of the directory may still need them.
//
// The panel's hooks the accounts read through shared/ are asked of the
// daemon of each home it restarts, by the path of the home, as those of a
// home the host lists: a hook the daemon of one account does not trust turns
// the update red for that home and keeps the releases of shared/.
func TestACodexUpdateInstallsOnceForTheAccountsOfAContour(t *testing.T) {
	e := New(nil, "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	// The host's own contours must not wire shared/ from the machine's
	// settings as the accounts are made: the test wires it below.
	t.Setenv(registry.HomeEnv, filepath.Join(os.Getenv("HOME"), ".claude"))
	root, _ := panelRoot(t, "1")
	release := func(dir string, versions ...string) {
		t.Helper()
		for _, version := range versions {
			putUpdateFile(t, filepath.Join(dir, "releases", version, "bin", "codex"), "#!/bin/sh\necho 'codex-cli "+version+"'\n", 0o700)
		}
		if err := os.Symlink("releases/1.0.0", filepath.Join(dir, "current")); err != nil {
			t.Fatal(err)
		}
	}
	// listing is what codex's hooks/list says of the hooks a home reads,
	// keyed by the path the home reads hooks.json at.
	listing := func(home, cmdHome, trust string) map[string]any {
		return map[string]any{"cwd": home, "hooks": []any{
			map[string]any{
				"key": filepath.Join(home, "hooks.json") + ":pre_tool_use:0:0", "command": panelTools + " hook ask-hook",
				"handlerType": "command", "enabled": true, "trustStatus": trust},
			map[string]any{
				"key": filepath.Join(home, "hooks.json") + ":stop:0:0", "command": "AACP_HOOK_CODEX_HOME=" + cmdHome + " " + panelTools + " hook turn",
				"handlerType": "command", "enabled": true, "trustStatus": trust},
		}}
	}
	checked := func(name string) string {
		return "hooks/list " + name + " — the installed panel hooks are present, trusted and enabled"
	}
	shared := filepath.Join(root, "contours", "work", "codex", "shared", "packages", "app-server-daemon")
	release(shared, "0.9.0", "1.0.0")
	one := filepath.Join(root, "contours", "work", "codex", "accounts", "one")
	two := filepath.Join(root, "contours", "work", "codex", "accounts", "two")
	agent, err := contourhome.Of(root, "work", "codex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := install.WireShared(agent, []string{one, two}, install.Wiring{Exec: panelTools, Kit: []string{"relay"}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two"} {
		mustExecute(t, e, accountRequest(action.AccountMake, "work", "codex", name))
	}
	idle, busy := codextest.New(t), codextest.New(t)
	for home, daemon := range map[string]*codextest.Server{one: idle, two: busy} {
		daemon.Agent("codex/1.0.0")
		daemon.Hooks(listing(home, agent.Shared(), "trusted"))
		serve(t, daemon, home)
		putUpdateFile(t, filepath.Join(home, "running-version"), "1.0.0", 0o600)
	}
	busy.Add(codextest.Thread{ID: codexThread, CWD: "/srv/work", Status: "active", Flags: []string{"waitingOnApproval"}})
	busy.Running(codexThread, "working-turn")

	// The home the host lists is stopped, with the panel's hooks wired.
	personal := filepath.Join(os.Getenv("HOME"), ".codex")
	t.Setenv(registry.CodexHomesEnv, personal)
	release(filepath.Join(personal, "packages", "app-server-daemon"), "1.0.0")
	hooksPath := filepath.Join(personal, "hooks.json")
	hooks, _, _, err := install.WireCodex(nil, nil, hooksPath, install.Wiring{Exec: panelTools, Kit: []string{"relay"}})
	if err != nil {
		t.Fatal(err)
	}
	putUpdateFile(t, hooksPath, string(hooks), 0o600)
	hooksProgram := codextest.HooksProgram(t, listing(personal, personal, "trusted"))

	ctx, cancel := context.WithCancel(t.Context())
	e.codex = codex.Start(ctx, registry.CodexHomes(), nil)
	t.Cleanup(func() { cancel(); e.codex.Wait() })
	waitFor(t, "the idle daemon to be observed", func() bool {
		n, err := e.codex.Home(one).RestartIdle(func() error { return nil })
		return err == nil && n == 0
	})
	waitFor(t, "the busy thread to be observed", func() bool {
		n, err := e.codex.Home(two).RestartIdle(func() error { return nil })
		return err == nil && n == 1 && busy.Subscribed(codexThread)
	})
	if _, err := e.codex.Home(two).Resume(ctx, codexThread); err != nil {
		t.Fatal(err)
	}

	cli := standaloneCodex()
	release(cli, "1.0.0")
	program := filepath.Join(cli, "current", "bin", "codex")
	t.Setenv(codexEnv, program)
	fakeSystemdRun(t)
	schema, err := os.ReadFile("../codex/contract/reference.json")
	if err != nil {
		t.Fatal(err)
	}
	schemaPath := filepath.Join(t.TempDir(), "schema.json")
	putUpdateFile(t, schemaPath, string(schema), 0o600)
	channel := serveFakeChannel(t, cli, filepath.Join(t.TempDir(), "calls"), hooksProgram, schemaPath,
		map[string]*codextest.Server{one: idle, two: busy})

	installedIn := func() []string {
		t.Helper()
		raw, err := os.ReadFile(channel.homes)
		if err != nil {
			t.Fatal(err)
		}
		var accounts []string
		for _, home := range strings.Fields(string(raw)) {
			if home == one || home == two {
				accounts = append(accounts, home)
			}
		}
		return accounts
	}
	running := func(home string) string {
		t.Helper()
		raw, _ := os.ReadFile(filepath.Join(home, "running-version"))
		return strings.TrimSpace(string(raw))
	}
	kept := func() []string {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(shared, "releases"))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, entry := range entries {
			out = append(out, entry.Name())
		}
		return out
	}

	detail, err := e.Execute(t.Context(), req(action.CodexUpdate, "host"))
	if err != nil {
		t.Fatal(err)
	}
	if got := installedIn(); len(got) != 1 {
		t.Errorf("the package of the accounts was installed through %v, want once", got)
	}
	if version, err := programVersion(t.Context(), daemonProgram(two)); err != nil || version != "9.9.9" {
		t.Errorf("the package the accounts share is %q, %v", version, err)
	}
	if running(one) != "9.9.9" || running(two) != "1.0.0" {
		t.Errorf("the daemons run %s and %s: the idle one is not restarted, or the busy one is",
			running(one), running(two))
	}
	state := readProgram("codex")
	if len(state.RestartPending) != 1 || state.RestartPending["work/two"] != "restart pending: 1 turns running" {
		t.Errorf("the restart pending is %v, want the busy account's alone", state.RestartPending)
	}
	if !strings.Contains(detail, "work/two: restart pending") || !strings.Contains(detail, "personal: daemon not running") {
		t.Errorf("the update said %q", detail)
	}
	if got := kept(); len(got) != 3 {
		t.Errorf("the releases a busy daemon may still need went: %v", got)
	}
	if !strings.Contains(state.Detail, checked("work/one")) || len(idle.Calls("hooks/list")) != 1 {
		t.Errorf("the hooks of the restarted account were not asked of its daemon (%d calls):\n%s",
			len(idle.Calls("hooks/list")), state.Detail)
	}

	busy.Set(codexThread, "idle")
	waitFor(t, "the idle status to reach the link", func() bool {
		n, err := e.codex.Home(two).RestartIdle(func() error { return nil })
		return err == nil && n == 0
	})
	if _, err := e.Execute(t.Context(), req(action.CodexUpdate, "host")); err != nil {
		t.Fatal(err)
	}
	if got := installedIn(); len(got) != 2 {
		t.Errorf("two runs installed the package of the accounts %d times, want once a run", len(got))
	}
	if state := readProgram("codex"); len(state.RestartPending) != 0 || running(two) != "9.9.9" {
		t.Errorf("the busy daemon stayed pending: %v, runs %s", state.RestartPending, running(two))
	}
	if got := kept(); len(got) != 2 || got[0] != "1.0.0" || got[1] != "9.9.9" {
		t.Errorf("the releases kept in shared/ are %v", got)
	}
	state = readProgram("codex")
	if !strings.Contains(state.Detail, checked("work/one")) || !strings.Contains(state.Detail, checked("work/two")) ||
		len(busy.Calls("hooks/list")) != 1 {
		t.Errorf("the hooks of both accounts were not checked once the busy one restarted (%d calls of its daemon):\n%s",
			len(busy.Calls("hooks/list")), state.Detail)
	}

	idle.Hooks(listing(one, agent.Shared(), "untrusted"))
	channel.latest.Store("9.9.10")
	_, err = e.Execute(t.Context(), req(action.CodexUpdate, "host"))
	if err == nil || !strings.Contains(err.Error(), "codex hooks of work/one") || !strings.Contains(err.Error(), "does not trust hook") {
		t.Errorf("a hook the daemon of an account does not trust left the update green: %v", err)
	}
	state = readProgram("codex")
	if state.Verdict != "failed" || !strings.Contains(state.Detail, "!! hooks/list work/one") ||
		!strings.Contains(state.Detail, checked("work/two")) {
		t.Errorf("the update with one account's hook untrusted said %s:\n%s", state.Verdict, state.Detail)
	}
	if got := kept(); len(got) != 3 {
		t.Errorf("the releases of shared/ went past a red hook check of an account: %v", got)
	}
}
