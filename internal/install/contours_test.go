package install

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/contourhome"
)

// The settings of the person's own in the shared/ of a contour, and in the
// home of agy's account, which shares nothing.
const (
	sharedSettings = `{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"my-own-stop"}]}]},"permissions":{"allow":["Bash(ls)"]}}`
	sharedConfig   = "model = \"gpt-own\"\n"
	sharedServer   = `"mine":{"command":"/opt/mine","args":[]}`
	agyOwnRules    = `{"permissions":{"allow":["mcp(mine/*)"]}}`
)

// workingContour lays out contour work in the panel's root of the rig: claude
// with accounts a and b, codex with c, agy with g, the person's own settings
// in shared/ and in agy's home, and the panel wired into them with w by the
// executor's own call, the homes of claude given the server of w beside one
// of the person's.
func (g *rig) workingContour(root string, w Wiring) (claude, codex contourAgent) {
	g.t.Helper()
	for _, rel := range []string{"claude/accounts/a", "claude/accounts/b", "codex/accounts/c", "agy/accounts/g"} {
		if err := os.MkdirAll(filepath.Join(root, contourhome.Dir, "work", rel), 0o700); err != nil {
			g.t.Fatal(err)
		}
	}
	g.write(filepath.Join(root, contourhome.Dir, "work", "claude", "shared", "settings.json"), sharedSettings, 0o600)
	g.write(filepath.Join(root, contourhome.Dir, "work", "codex", "shared", "config.toml"), sharedConfig, 0o600)
	agyHome := filepath.Join(root, contourhome.Dir, "work", "agy", "accounts", "g")
	g.write(agyMCPFile(agyHome), `{"mcpServers":{`+sharedServer+`}}`, 0o600)
	g.write(agySettingsFile(agyHome), agyOwnRules, 0o600)
	agents := contourAgents(root, nil)
	if len(agents) != 3 || agents[0].Name != "claude" || agents[1].Name != "codex" || agents[2].Name != "agy" ||
		len(agents[0].Homes) != 2 || !slices.Equal(agents[2].Homes, []string{agyHome}) {
		g.t.Fatalf("the contour reads as %+v", agents)
	}
	for _, a := range agents {
		if _, err := WireShared(a.Agent, a.Homes, w); err != nil {
			g.t.Fatal(err)
		}
	}
	for _, home := range agents[0].Homes {
		server := `"aacpanel":{"command":"` + w.Exec + `","args":["-mcp"],"env":{}}`
		g.write(filepath.Join(home, ".claude.json"), `{"mcpServers":{`+sharedServer+`,`+server+`}}`, 0o600)
	}
	return agents[0], agents[1]
}

// nativeClaude puts claude's own program on the machine, and turns the
// claude the install runs into a wrapper that drops CLAUDE_CONFIG_DIR for a
// home of a working contour: given that home, it writes into the personal
// ~/.claude.json instead, and does what it did before for any other account.
func (g *rig) nativeClaude() string {
	g.t.Helper()
	native := NativeClaude(g.home)
	g.write(native, "#!/bin/sh\n", 0o755)
	contours := filepath.Join(g.in.paths().Root(), contourhome.Dir)
	for _, argv := range [][]string{MCPAdd(g.in.claude(), g.in.wiring()), MCPRemove(g.in.claude())} {
		key := Command(argv[0], argv[1:]...)
		if _, ok := g.m.Cmds[key]; !ok {
			g.says(argv, "")
		}
		was := g.m.Effects[key]
		g.m.Effects[key] = func(c Cmd) error {
			for _, kv := range c.Env {
				if dir, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok && withinRoot(contours, dir) {
					return os.WriteFile(filepath.Join(g.home, ".claude.json"), []byte(`{"strayed":true}`), 0o600)
				}
			}
			if was != nil {
				return was(c)
			}
			return nil
		}
	}
	return native
}

// strayed says the claude of the install gave or took no server of a home of
// a working contour: the personal ~/.claude.json holds nothing of its.
func (g *rig) strayed() {
	g.t.Helper()
	if raw, err := os.ReadFile(filepath.Join(g.home, ".claude.json")); err == nil && strings.Contains(string(raw), "strayed") {
		g.t.Error("the claude of the install ran on a home of a working contour, and the server went into the personal ~/.claude.json")
	}
}

// agyHomes are the homes of agy's accounts in the contour of claude's.
func (g *rig) agyHomes(claude contourAgent) []string {
	g.t.Helper()
	a, err := contourhome.Of(filepath.Dir(filepath.Dir(filepath.Dir(claude.Dir))), filepath.Base(filepath.Dir(claude.Dir)), "agy")
	if err != nil {
		g.t.Fatal(err)
	}
	homes, err := AccountHomes(a, "")
	if err != nil {
		g.t.Fatal(err)
	}
	return homes
}

// unwired says the contour holds nothing of the panel's and all of the
// person's: no hook, status line, rule, trust or server in what its accounts
// share or in a home of agy, and claude mcp remove of claude's own program
// run on every home of claude, the claude of PATH nowhere.
func (g *rig) unwired(claude, codex contourAgent) {
	g.t.Helper()
	settings := g.read(filepath.Join(claude.Shared(), "settings.json"))
	hooks, config := g.read(codexHooksFile(codex.Shared())), g.read(codexConfigFile(codex.Shared()))
	files := map[string]string{"settings.json": settings, "hooks.json": hooks, "config.toml": config}
	for _, home := range g.agyHomes(claude) {
		for _, f := range agyFiles(home, Wiring{}) {
			files[f.path] = g.read(f.path)
		}
		if mcp := g.read(agyMCPFile(home)); !strings.Contains(mcp, `"mine"`) {
			g.t.Errorf("the person's server left %s:\n%s", agyMCPFile(home), mcp)
		}
		if rules := g.read(agySettingsFile(home)); !strings.Contains(rules, "mcp(mine/*)") {
			g.t.Errorf("the person's rule left %s:\n%s", agySettingsFile(home), rules)
		}
	}
	for name, body := range files {
		for _, trace := range []string{"aacpanel-exec", "mcp__aacpanel", "trusted_hash", "mcp_servers.aacpanel", `"aacpanel"`, "mcp(aacpanel/"} {
			if strings.Contains(body, trace) {
				g.t.Errorf("%s of a contour kept holds %q of the panel:\n%s", name, trace, body)
			}
		}
	}
	for _, own := range []string{"my-own-stop", "Bash(ls)", `"opus"`} {
		if !strings.Contains(settings, own) {
			g.t.Errorf("the person's %s left settings.json:\n%s", own, settings)
		}
	}
	if !strings.Contains(config, sharedConfig) {
		g.t.Errorf("the person's model left config.toml:\n%s", config)
	}
	var removed []string
	for i, c := range g.m.Ran {
		if c == strings.Join(MCPRemove(NativeClaude(g.home)), " ") {
			removed = append(removed, strings.Join(g.m.Envs[i], " "))
		}
	}
	g.strayed()
	for _, home := range claude.Homes {
		if !slices.Contains(removed, "CLAUDE_CONFIG_DIR="+home) {
			g.t.Errorf("the server was not taken out of %s: claude mcp remove ran with %q", home, removed)
		}
	}
}

// An update wires the working contours again with the kit of the run, as the
// executor wires a contour when it makes an account: shared/ of claude as
// the installer's Wire writes it, codex's as WireShared does, and the server
// of the run in every home of claude that lacks it, one of another path taken
// out first. shared/ of another kit is a reason for the step of its own, a
// contour wired already asks nothing, and a root without contours has no
// such step.
func TestAnUpdateWiresTheWorkingContoursAgain(t *testing.T) {
	g := newLayoutRig(t)
	root := g.in.paths().Root()
	if slices.ContainsFunc(g.in.Steps(), func(s *Step) bool { return s.ID == "contours" }) {
		t.Fatal("a root without contours has a step for them")
	}
	old := g.in.wiring()
	old.Kit = []string{"relay", "limits", "tools"}
	old.Exec = "/old/bin/aacpanel-exec"
	claude, codex := g.workingContour(root, old)
	wasSettings := []byte(g.read(filepath.Join(claude.Shared(), "settings.json")))
	stale := claude.Homes[0]
	w := g.in.wiring()
	native := g.nativeClaude()
	g.says(MCPRemove(native), "")
	add := MCPAdd(native, w)
	g.says(add, "")
	added, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"aacpanel": PanelServer(w)}})
	if err != nil {
		t.Fatal(err)
	}
	g.m.Effects[Command(add[0], add[1:]...)] = func(c Cmd) error {
		for _, kv := range c.Env {
			if home, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
				return os.WriteFile(filepath.Join(home, ".claude.json"), added, 0o600)
			}
		}
		return nil
	}

	step := g.step("contours")
	current := filepath.Join(claude.Homes[1], ".claude.json")
	if err := os.WriteFile(current, added, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, ".claude.json"), added, 0o600); err != nil {
		t.Fatal(err)
	}
	if done, err := step.Done(g.r); err != nil || done {
		t.Fatalf("contours shared with another kit, every home holding the server of the run, read as done: %v", err)
	}
	// One home lacks the server, the other has one of another path.
	g.write(filepath.Join(stale, ".claude.json"), `{"mcpServers":{`+sharedServer+`}}`, 0o600)
	g.write(current, `{"mcpServers":{"aacpanel":{"command":"`+old.Exec+`","args":["-mcp"],"env":{}}}}`, 0o600)
	if err := g.do(step); err != nil {
		t.Fatal(err)
	}
	want, _, err := Wire(wasSettings, w)
	if err != nil {
		t.Fatal(err)
	}
	if got := g.read(filepath.Join(claude.Shared(), "settings.json")); got != string(want) {
		t.Errorf("shared/settings.json is\n%s\nwant\n%s", got, want)
	}
	if wired, err := sharedWired(codex.Agent, codex.Homes, w); err != nil || !wired {
		t.Errorf("codex's shared/ is not wired with the kit of the run: %v", err)
	}
	for _, home := range g.agyHomes(claude) {
		for _, f := range agyFiles(home, w) {
			raw, _ := os.ReadFile(f.path)
			if _, changed, err := f.wire(raw); err != nil || changed {
				t.Errorf("%s of agy's home lacks %s of the kit of the run: %v", f.path, f.what, err)
			}
		}
		if mcp := g.read(agyMCPFile(home)); !strings.Contains(mcp, `"mine"`) {
			t.Errorf("the person's server left %s:\n%s", agyMCPFile(home), mcp)
		}
	}
	if held, _ := os.ReadDir(filepath.Join(filepath.Dir(claude.Dir), "agy", "shared")); len(held) > 0 {
		t.Errorf("agy's accounts share nothing, yet its shared/ holds %v", held)
	}
	var given []string
	for i, c := range g.m.Ran {
		if c == Command(add[0], add[1:]...) {
			given = append(given, strings.Join(g.m.Envs[i], " "))
		}
	}
	for _, home := range claude.Homes {
		if !slices.Contains(given, "CLAUDE_CONFIG_DIR="+home) {
			t.Errorf("the server of the run was not given to %s: claude mcp add ran with %q", home, given)
		}
	}
	g.strayed()
	if remove := Command(MCPRemove(native)[0], MCPRemove(native)[1:]...); !slices.ContainsFunc(g.m.Given, func(c Cmd) bool {
		return Command(c.Argv[0], c.Argv[1:]...) == remove && slices.Contains(c.Env, "CLAUDE_CONFIG_DIR="+claude.Homes[1])
	}) {
		t.Error("the server of another path was not taken out before the server of the run")
	}
	if done, err := step.Done(g.r); err != nil || !done {
		t.Errorf("contours wired by the step read as not done: %v", err)
	}
	if !bytes.Contains([]byte(g.read(filepath.Join(claude.Shared(), "settings.json"))), []byte("my-own-stop")) {
		t.Error("the person's hook left shared/settings.json")
	}
}

// Without claude's own program the homes of the accounts get no server, and
// the step says why: a claude of PATH is not run in its place.
func TestAHomeOfAnAccountGetsNoServerThroughPATH(t *testing.T) {
	g := newLayoutRig(t)
	root := g.in.paths().Root()
	claude, _ := g.workingContour(root, g.in.wiring())
	native := g.nativeClaude()
	if err := os.Remove(native); err != nil {
		t.Fatal(err)
	}
	for _, home := range claude.Homes {
		g.write(filepath.Join(home, ".claude.json"), `{"mcpServers":{`+sharedServer+`}}`, 0o600)
	}
	lines := g.said()
	if err := g.do(g.step("contours")); err != nil {
		t.Fatal(err)
	}
	g.strayed()
	text := strings.Join(*lines, "\n")
	for _, home := range claude.Homes {
		if want := "⚠ the panel's server is not given to " + g.in.f().Short(home) + ": claude's own program is not at " +
			g.in.f().Short(native); !strings.Contains(text, want) {
			t.Errorf("the step does not say %q:\n%s", want, text)
		}
	}
	if !slices.ContainsFunc(g.r.Reminders(), func(l string) bool { return strings.Contains(l, "no panel server") }) {
		t.Errorf("the run reminds of %v", g.r.Reminders())
	}
}
