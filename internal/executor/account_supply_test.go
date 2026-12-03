package executor

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/action"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/install"
)

// wiredHost is a host whose contour the installer wired: its settings carry
// the panel's hooks, run by the executor of the host with the state directory
// it names. The real claude lies where the executor finds it, notes every
// call, and puts into the home what claude mcp add would.
func wiredHost(t *testing.T) (root string, w install.Wiring, calls string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root = filepath.Join(home, ".aacpanel")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "layout"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_ROOT", root)
	state := t.TempDir()
	t.Setenv("AACP_STATE_DIR", state)
	exec := filepath.Join(home, "bin", "aacpanel-exec")
	settings, _, err := install.Wire(nil, install.Wiring{Exec: exec, State: state,
		Kit: []string{"relay", "limits", "tools", "nudge", "stamp", "background"}})
	if err != nil {
		t.Fatal(err)
	}
	contour := filepath.Join(home, ".claude-work")
	if err := os.MkdirAll(contour, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contour, "settings.json"), settings, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.HomeEnv, contour)
	w = install.Wiring{Exec: exec, State: state, Kit: install.WiredKit([][]byte{settings})}
	if !slices.Contains(w.Kit, "stamp") {
		t.Fatalf("the kit of the host reads as %v", w.Kit)
	}

	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	added := filepath.Join(dir, "claude.json")
	raw, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"aacpanel": install.PanelServer(w)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(added, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s|%s\\n' \"$CLAUDE_CONFIG_DIR\" \"$*\" >> '" + calls + "'\n" +
		"[ \"$1 $2\" = 'mcp add' ] && cp '" + added + "' \"$CLAUDE_CONFIG_DIR/.claude.json\"\nexit 0\n"
	if err := os.MkdirAll(filepath.Dir(nativeClaude()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nativeClaude(), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return root, w, calls
}

func callsOf(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// guardIsClean says a guard of the home has nothing to do.
func guardIsClean(t *testing.T, e *Executor, agent, account string) {
	t.Helper()
	if look := homeOf(t, mustExecute(t, e, accountRequest(action.AccountDrop, "work", agent, account))); len(look.Linked)+
		len(look.Unlinked)+len(look.Returned)+len(look.Detached)+len(look.Foreign) > 0 {
		t.Errorf("a guard of %s/%s after the wiring would do %+v", agent, account, look)
	}
}

// The first account of claude in a contour gets the panel wired into
// shared/settings.json exactly as the installer's own function writes it with
// the kit the host's contours carry, and its home the panel's server by
// claude mcp add of the real claude on the home, as the installer runs it;
// every home links the settings, a guard after finds nothing to do, and a
// make again changes nothing and calls nobody. A home holding the server of
// another path has it taken out before it is added again.
func TestTheFirstAccountOfClaudeGetsThePanelWired(t *testing.T) {
	root, w, calls := wiredHost(t)
	e := &Executor{}
	agent := filepath.Join(root, "contours", "work", "claude")
	one := filepath.Join(agent, "accounts", "one")

	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))
	want, _, err := install.Wire(nil, w)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, filepath.Join(agent, "shared", "settings.json")); !bytes.Equal(got, want) {
		t.Errorf("shared/settings.json is\n%s\nwant what the installer writes\n%s", got, want)
	}
	if to, err := os.Readlink(filepath.Join(one, "settings.json")); err != nil || to != filepath.Join(agent, "shared", "settings.json") {
		t.Errorf("the home links its settings to %q, %v", to, err)
	}
	add := one + "|" + strings.Join(install.MCPAdd(nativeClaude(), w)[1:], " ")
	if got := callsOf(t, calls); !slices.Equal(got, []string{add}) {
		t.Errorf("claude was called as %q, want %q", got, add)
	}
	if there, same := install.HasServer(mustRead(t, filepath.Join(one, ".claude.json")), w); !there || !same {
		t.Error("the home holds no server of the panel")
	}
	guardIsClean(t, e, "claude", "one")

	before := snapshot(t, root)
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))
	if after := snapshot(t, root); !maps.Equal(before, after) {
		t.Errorf("a make again changed the root:\nbefore %v\nafter  %v", before, after)
	}
	if got := callsOf(t, calls); len(got) != 1 {
		t.Errorf("a make again called claude: %q", got)
	}

	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "two"))
	two := filepath.Join(agent, "accounts", "two")
	if got := callsOf(t, calls); len(got) != 2 || !strings.HasPrefix(got[1], two+"|mcp add ") {
		t.Errorf("the second account was given the server as %q", got)
	}
	guardIsClean(t, e, "claude", "two")

	stale := `{"mcpServers":{"aacpanel":{"command":"/old/aacpanel-exec","args":["-mcp"],"env":{}}}}`
	if err := os.WriteFile(filepath.Join(one, ".claude.json"), []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))
	if got := callsOf(t, calls); len(got) != 4 || got[2] != one+"|"+strings.Join(install.MCPRemove(nativeClaude())[1:], " ") || got[3] != add {
		t.Errorf("a server of another path was replaced by %q", got)
	}
}

// A shared/ of claude that is there without the panel gets it at the next
// account the way the installer wires a file of the person's: their own
// hooks, rules and settings stay where they are.
func TestASharedSettingsOfThePersonKeepTheirOwn(t *testing.T) {
	root, w, _ := wiredHost(t)
	shared := filepath.Join(root, "contours", "work", "claude", "shared")
	if err := os.MkdirAll(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	theirs := []byte(`{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"my-own-stop"}]}]},"permissions":{"allow":["Bash(ls)"]}}`)
	if err := os.WriteFile(filepath.Join(shared, "settings.json"), theirs, 0o600); err != nil {
		t.Fatal(err)
	}
	mustExecute(t, &Executor{}, accountRequest(action.AccountMake, "work", "claude", "one"))
	want, _, err := install.Wire(theirs, w)
	if err != nil {
		t.Fatal(err)
	}
	got := mustRead(t, filepath.Join(shared, "settings.json"))
	if !bytes.Equal(got, want) {
		t.Errorf("the person's settings became\n%s\nwant\n%s", got, want)
	}
	for _, own := range []string{"my-own-stop", "Bash(ls)", `"opus"`} {
		if !bytes.Contains(got, []byte(own)) {
			t.Errorf("the person's %s is gone: %s", own, got)
		}
	}
}

// The accounts of codex share hooks.json and config.toml: the hooks and the
// panel's server go in as the installer's functions put them, and the trust
// of the hooks at the path of every home, since codex keys it by the path it
// reads the hooks at, links and all. The person's own settings stay, a guard
// after finds nothing to do, and a make again changes nothing.
func TestTheAccountsOfCodexGetThePanelWired(t *testing.T) {
	root, w, calls := wiredHost(t)
	e := &Executor{}
	shared := filepath.Join(root, "contours", "work", "codex", "shared")
	if err := os.MkdirAll(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	theirs := []byte("model = \"gpt-own\"\n")
	if err := os.WriteFile(filepath.Join(shared, "config.toml"), theirs, 0o600); err != nil {
		t.Fatal(err)
	}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "codex", "b"))
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "codex", "a"))

	hooksPath := filepath.Join(shared, "hooks.json")
	hooks, config, _, err := install.WireCodex(nil, theirs, hooksPath, w)
	if err != nil {
		t.Fatal(err)
	}
	if config, _, err = install.WireCodexServer(config, install.CodexServer(w)); err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"b", "a", "b"} {
		home := filepath.Join(root, "contours", "work", "codex", "accounts", account)
		if config, _, err = install.TrustCodexHooks(hooks, config, filepath.Join(home, "hooks.json")); err != nil {
			t.Fatal(err)
		}
	}
	if got := mustRead(t, hooksPath); !bytes.Equal(got, hooks) {
		t.Errorf("shared/hooks.json is\n%s\nwant\n%s", got, hooks)
	}
	got := mustRead(t, filepath.Join(shared, "config.toml"))
	if !bytes.Equal(got, config) {
		t.Errorf("shared/config.toml is\n%s\nwant\n%s", got, config)
	}
	for _, account := range []string{"a", "b"} {
		key := filepath.Join(root, "contours", "work", "codex", "accounts", account, "hooks.json") + ":"
		if !bytes.Contains(got, []byte(key)) {
			t.Errorf("config.toml trusts no hook at the path of %s", account)
		}
		guardIsClean(t, e, "codex", account)
	}
	if !bytes.Contains(got, theirs) {
		t.Errorf("the person's model is gone: %s", got)
	}
	before := snapshot(t, root)
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "codex", "a"))
	if after := snapshot(t, root); !maps.Equal(before, after) || !bytes.Equal(mustRead(t, filepath.Join(shared, "config.toml")), got) {
		t.Error("a make again changed the root")
	}
	if c := callsOf(t, calls); len(c) > 0 {
		t.Errorf("an account of codex called claude: %q", c)
	}
}

// The accounts of agy share nothing: the panel's server, the allow rules of
// its tools and its hooks go into each home's own files, as the installer's
// functions put them into ~/.gemini, the person's own server staying beside
// them; shared/ holds nothing, a guard after finds nothing to do, a make
// again changes nothing, and nobody calls claude.
func TestTheAccountsOfAgyGetThePanelInTheirHomes(t *testing.T) {
	root, w, calls := wiredHost(t)
	e := &Executor{}
	agent := filepath.Join(root, "contours", "work", "agy")
	theirs := []byte(`{"mcpServers":{"mine":{"command":"/opt/mine","args":[]}}}`)
	one := filepath.Join(agent, "accounts", "one")
	if err := os.MkdirAll(filepath.Join(one, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(one, "config", "mcp_config.json"), theirs, 0o600); err != nil {
		t.Fatal(err)
	}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "agy", "one"))
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "agy", "two"))

	for _, account := range []string{"one", "two"} {
		home := filepath.Join(agent, "accounts", account)
		server := mustRead(t, filepath.Join(home, "config", "mcp_config.json"))
		if _, changed, err := install.WireAgyServer(server, install.PanelServer(w)); err != nil || changed {
			t.Errorf("the home of %s holds no server of the panel: %s (%v)", account, server, err)
		}
		hooks := mustRead(t, filepath.Join(home, "config", "hooks.json"))
		if _, changed, err := install.WireAgyHooks(hooks, w); err != nil || changed || len(hooks) == 0 {
			t.Errorf("the home of %s holds no hooks of the kit: %s (%v)", account, hooks, err)
		}
		if rules := mustRead(t, filepath.Join(home, "antigravity-cli", "settings.json")); !bytes.Contains(rules, []byte("mcp(aacpanel/")) {
			t.Errorf("the home of %s allows no tool of the panel: %s", account, rules)
		}
		guardIsClean(t, e, "agy", account)
	}
	if got := mustRead(t, filepath.Join(one, "config", "mcp_config.json")); !bytes.Contains(got, []byte(`"mine"`)) {
		t.Errorf("the person's server is gone: %s", got)
	}
	if held, _ := os.ReadDir(filepath.Join(agent, "shared")); len(held) > 0 {
		t.Errorf("agy's accounts share nothing, yet shared/ holds %v", held)
	}
	before := snapshot(t, root)
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "agy", "one"))
	if after := snapshot(t, root); !maps.Equal(before, after) {
		t.Errorf("a make again changed the root:\nbefore %v\nafter  %v", before, after)
	}
	if c := callsOf(t, calls); len(c) > 0 {
		t.Errorf("an account of agy called claude: %q", c)
	}
}

// A host that does not serve claude has no claude settings to read the kit
// from: the accounts of codex get the kit the hooks of the codex homes it
// lists carry, so the hooks every home reads through shared/ are there for an
// update of codex to find.
func TestAHostWithoutClaudeWiresCodexByItsHooks(t *testing.T) {
	root, w, calls := wiredHost(t)
	t.Setenv(registry.AgentsEnv, "codex")
	listed := filepath.Join(t.TempDir(), ".codex")
	if err := os.MkdirAll(listed, 0o700); err != nil {
		t.Fatal(err)
	}
	hooks, _, _, err := install.WireCodex(nil, nil, filepath.Join(listed, "hooks.json"), w)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(listed, "hooks.json"), hooks, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.CodexHomesEnv, listed)
	mustExecute(t, &Executor{}, accountRequest(action.AccountMake, "work", "codex", "a"))

	shared := filepath.Join(root, "contours", "work", "codex", "shared", "hooks.json")
	want, _, _, err := install.WireCodex(nil, nil, shared, w)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(shared); err != nil || !bytes.Equal(got, want) {
		t.Errorf("shared/hooks.json of a host without claude is\n%s (%v)\nwant\n%s", got, err, want)
	}
	if _, err := os.ReadFile(filepath.Join(root, "contours", "work", "codex", "accounts", "a", "hooks.json")); err != nil {
		t.Errorf("the home of the account reads no hooks for an update of codex to check: %v", err)
	}
	if c := callsOf(t, calls); len(c) > 0 {
		t.Errorf("an account of codex called claude: %q", c)
	}
}

// A host whose contours carry nothing of the panel gets nothing of it in a
// working contour either.
func TestAHostWithNothingWiredSuppliesNothing(t *testing.T) {
	root, _, calls := wiredHost(t)
	t.Setenv(registry.HomeEnv, t.TempDir())
	e := &Executor{}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "codex", "one"))
	for _, path := range []string{"claude/shared/settings.json", "claude/accounts/one/.claude.json", "codex/shared/hooks.json",
		"codex/shared/config.toml"} {
		if _, err := os.Lstat(filepath.Join(root, "contours", "work", path)); !os.IsNotExist(err) {
			t.Errorf("%s is there on a host with nothing wired: %v", path, err)
		}
	}
	if c := callsOf(t, calls); len(c) > 0 {
		t.Errorf("claude was called: %q", c)
	}
}
