package install

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
)

// codexOnly is the desktop with codex and its home, and no claude.
func codexOnly() *fake {
	m := desktop()
	noClaude(m)
	delete(m.Files, home+"/.claude/.credentials.json")
	m.Path["codex"] = "/usr/bin/codex"
	m.Stats[home+"/.codex"] = Stat{Mode: fs.ModeDir | 0o700}
	return m
}

// TestAMachineWithCodexAloneRunsCodex: codex is the agent the machine has,
// so it is the one suggested; claude, missing and not chosen, stops nothing
// and is asked nothing, gets no step, and the map takes its contour from the
// home of codex. codex keeps its update timer.
func TestAMachineWithCodexAloneRunsCodex(t *testing.T) {
	m := codexOnly()
	in := Inspect(m, clone)
	if n := Offered(in).Stops(); n != 0 {
		t.Errorf("claude missing stops a run that asks: %d stops", n)
	}
	s := NewSurvey(m, Offered(in), &Run{Yes: true}, now)
	answerAll(t, s)
	if g, _ := s.Value("agents"); g.Value != "codex" {
		t.Fatalf("the agents are %+v", g)
	}
	if err := s.Refused(); err != nil {
		t.Errorf("codex alone stops: %v", err)
	}
	for _, b := range []BlockID{BlockC, BlockL} {
		if qs := s.Questions(b); len(qs) > 0 {
			t.Errorf("block %s asks %v", b, ids(qs))
		}
	}
	if slices.ContainsFunc(s.Questions(BlockP), func(q Question) bool { return q.ID == "pkg:claude" }) {
		t.Error("claude is offered to be installed")
	}
	steps := stepIDs(&Install{S: s, M: m})
	for _, id := range []string{"claude-install", "claude"} {
		if slices.Contains(steps, id) {
			t.Errorf("the steps hold %s: %q", id, steps)
		}
	}
	if !slices.Contains(steps, "codex-timer") || !slices.Contains(steps, "codex") {
		t.Errorf("codex lacks its timer or its wiring: %q", steps)
	}
	plan := planText(s)
	for _, want := range []string{"map: contour personal (~/.codex)", "In codex settings", "agents codex (found on this machine)"} {
		if !strings.Contains(plan, want) {
			t.Errorf("the plan does not say %q:\n%s", want, plan)
		}
	}
	if strings.Contains(plan, "claude settings") || strings.Contains(plan, "claude ") {
		t.Errorf("the plan names claude:\n%s", plan)
	}
	if c := s.mapContours(); len(c) != 1 || c[0].ConfigDir != "" || c[0].Dir != home+"/.codex" {
		t.Errorf("the contours of the map are %+v", c)
	}
}

// TestClaudeOnANodeStopsOnlyWhenChosen: the claude of the machine runs on a
// node the executor's unit does not see — a stop for a run that chooses it,
// nothing for one that does not.
func TestClaudeOnANodeStopsOnlyWhenChosen(t *testing.T) {
	m := codexOnly()
	m.Path["claude"] = home + "/.local/bin/claude"
	m.Files[home+"/.local/bin/claude"] = "#!/usr/bin/env node\nrequire('./cli.js')\n"
	delete(m.Stats, "/usr/bin/node")
	m.Path["node"] = home + "/.nvm/versions/node/v22.9.0/bin/node"
	in := Offered(Inspect(m, clone))
	if in.Stops() != 0 {
		t.Fatal("the check stops before the agents are chosen")
	}
	codex := NewSurvey(m, in, &Run{Yes: true, Answers: map[string]string{"--agents": "codex"}}, now)
	answerAll(t, codex)
	claude := NewSurvey(m, in, &Run{Yes: true, Answers: map[string]string{"--agents": "claude,codex"}}, now)
	if _, err := claude.Settle(BlockG); err == nil || !strings.Contains(err.Error(), "stop: claude runs on node from ~/.nvm/versions/node/v22.9.0/bin") {
		t.Errorf("claude on a node, chosen, does not stop: %v", err)
	}
}

// TestNoAgentNoRun: a machine with no agent suggests none. A run with
// nobody to ask stops at the question, naming the flags that answer it;
// --agents codex has codex installed by OpenAI's script, as the person,
// before the executor is built.
func TestNoAgentNoRun(t *testing.T) {
	m := desktop()
	noClaude(m)
	in := Offered(Inspect(m, clone))
	s := NewSurvey(m, in, &Run{Yes: true}, now)
	q := find(t, s, BlockG, "agents")
	if !q.Required || q.Default != "" {
		t.Fatalf("a machine without an agent suggests %q", q.Default)
	}
	open, err := s.Settle(BlockG)
	if err != nil || len(open) != 1 || open[0].ID != "agents" {
		t.Fatalf("a run without an agent settles %v, %v", ids(open), err)
	}
	const says = `stop: nothing on this machine answers "Which agents do you use?", and there is no terminal to ask; pass --agents claude, --agents codex, --agents agy or --agents claude,codex,agy`
	if err := Unasked(open[0]); err.Error() != says {
		t.Errorf("a run without an agent says %v", err)
	}
	if _, err := s.fromFlag(q, ""); err == nil {
		t.Error("an empty --agents is taken")
	}

	s = NewSurvey(m, in, &Run{Yes: true, Answers: map[string]string{"--agents": "codex"}}, now)
	answerAll(t, s)
	if g, _ := s.Value("pkg:codex"); g.Value != yes {
		t.Fatalf("codex chosen is not installed: %+v", g)
	}
	steps := stepIDs(&Install{S: s, M: m})
	if !after(steps, "usermgr", "codex-install") || !after(steps, "codex-install", "envfile") {
		t.Errorf("the steps are %q", steps)
	}
	plan := planText(s)
	if !strings.Contains(plan, "codex, with OpenAI's install script") || strings.Contains(plan, "claude") {
		t.Errorf("the plan:\n%s", plan)
	}
	if v, _ := s.Value("codex"); v.Value != NativeCodex(home) {
		t.Errorf("what starts codex is %+v", v)
	}
	if slices.ContainsFunc(s.Mind(), func(l string) bool { return strings.Contains(l, "~/.codex is not there yet") }) {
		t.Errorf("the home the install makes is minded: %q", s.Mind())
	}
}

// TestCodexIsInstalledByItsScript: the install step fetches OpenAI's
// script, records codex as a program uninstall names and leaves, and runs
// the script as the user, asking nothing, in codex's own home.
func TestCodexIsInstalledByItsScript(t *testing.T) {
	g := newRig(t, answer("--agents", "codex"))
	version := []string{NativeCodex(g.home), "--version"}
	g.fails(version, "sh: codex: not found")
	body := "#!/bin/sh\necho installing\n"
	g.m.Pages = map[string]string{CodexInstaller: body}
	script := filepath.Join(g.in.f().InstallDir, "codex-install.sh")
	run := []string{"sh", script}
	g.says(run, "Codex CLI 0.173.0 installed successfully.\n")
	var given Cmd
	g.m.Effects[Command(run[0], run[1:]...)] = func(c Cmd) error {
		given = c
		g.says(version, "codex-cli 0.173.0\n")
		return nil
	}
	lines := g.said()
	if err := g.do(g.step("codex-install")); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(given.Env, "CODEX_NON_INTERACTIVE=1") || !slices.Contains(given.Unset, "CODEX_HOME") {
		t.Errorf("the script ran with %q, unset %q", given.Env, given.Unset)
	}
	if want := []string{"pkg codex by-installer native"}; !slices.Equal(g.lines(), want) {
		t.Errorf("the manifest holds %q", g.lines())
	}
	if _, err := os.Stat(script); !os.IsNotExist(err) {
		t.Error("the script stays")
	}
	if !slices.Contains(*lines, "✓ codex 0.173.0 · ~/.local/bin/codex") {
		t.Errorf("the step said %q", *lines)
	}
	es, err := ReadManifest(g.r.Manifest.Path)
	if err != nil {
		t.Fatal(err)
	}
	const named = "codex, installed with OpenAI's install script"
	left := strings.Join(NewRemoval(g.m, g.in.f(), es, "").Left(), "\n")
	if !strings.Contains(left, named+": rm -f ~/.local/bin/codex ~/.local/bin/codex-code-mode-host && rm -rf ~/.codex/packages/standalone") {
		t.Errorf("uninstall does not name how codex goes:\n%s", left)
	}
}

// codexWired is the rig with codex wired by the installer in ~/.codex — its
// hooks, its server and its update timer, each on record — and claude in
// ~/.claude, as an earlier install that chose both left the machine.
func (g *rig) codexWired() string {
	g.t.Helper()
	codex := filepath.Join(g.home, ".codex")
	hooks, config, _, err := WireCodex(nil, nil, codexHooksFile(codex), g.in.wiring())
	if err != nil {
		g.t.Fatal(err)
	}
	config, _, err = WireCodexServer(config, g.in.codexServerWant())
	if err != nil {
		g.t.Fatal(err)
	}
	g.write(codexHooksFile(codex), string(hooks), 0o600)
	g.write(codexConfigFile(codex), string(config), 0o600)
	for _, e := range []Entry{{"codex", "codex", codex, "hooks=created config=created"}, {"codex", "codexmcp", codex, "config=created"}} {
		if err := g.r.Manifest.Append(e); err != nil {
			g.t.Fatal(err)
		}
	}
	g.timerInstalled("codex-timer", codexTimer)
	wired, _, err := Wire([]byte("{}"), g.in.wiring())
	if err != nil {
		g.t.Fatal(err)
	}
	g.write(filepath.Join(g.home, ".claude", "settings.json"), string(wired), 0o600)
	g.in.S.Facts.Mode = Upgrade
	g.in.S.was.host = map[string]string{contours.CodexHomesEnv: codex}
	return codex
}

// TestCodexLeftOutIsTakenOff: over an install of both agents both are
// suggested; a run that leaves codex out takes its wiring and its timer off
// by the undo uninstall uses, and their lines leave the manifest. The run
// after it has nothing of codex to do, and no longer suggests it.
func TestCodexLeftOutIsTakenOff(t *testing.T) {
	g := newRig(t, answer("--agents", "claude,codex"))
	codex := g.codexWired()
	if q := g.in.S.agentsQuestion(); q.Default != "claude,codex" {
		t.Fatalf("over an install of both the agents suggested are %q", q.Default)
	}
	g.in.S.Set(find(t, g.in.S, BlockG, "agents"), "claude", "you")
	steps := stepIDs(g.in)
	if slices.Contains(steps, "codex-timer") || slices.Contains(steps, "codex") || !after(steps, "claude", "codex-off") {
		t.Fatalf("the steps are %q", steps)
	}
	if plan := planText(g.in.S); !strings.Contains(plan, "codex: the panel taken out of its homes, as uninstall takes it — not among the agents now") {
		t.Errorf("the plan does not name codex taken off:\n%s", plan)
	}
	g.says([]string{"systemctl", "--user", "disable", "--now", codexTimer}, "")
	lines := g.said()
	if err := g.do(g.step("codex-off")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(codexHooksFile(codex)); !os.IsNotExist(err) {
		t.Errorf("the hooks.json the installer made stays:\n%s", g.read(codexHooksFile(codex)))
	}
	if _, err := os.Stat(codexConfigFile(codex)); !os.IsNotExist(err) {
		t.Errorf("the config.toml the installer made stays:\n%s", g.read(codexConfigFile(codex)))
	}
	for _, name := range []string{codexService, codexTimer} {
		if _, err := os.Stat(filepath.Join(g.in.userUnitDir(), name)); !os.IsNotExist(err) {
			t.Errorf("%s stays", name)
		}
	}
	for _, l := range g.lines() {
		if strings.HasPrefix(l, "codex ") || strings.HasPrefix(l, "codexmcp ") || strings.Contains(l, "codex-update") {
			t.Errorf("the manifest still holds %q", l)
		}
	}
	if !slices.Contains(*lines, "✓ codex is not among the agents: the panel is out of its homes") {
		t.Errorf("the step said %q", *lines)
	}
	if slices.Contains(stepIDs(g.in), "codex-off") {
		t.Error("codex is taken off again")
	}
	if q := g.in.S.agentsQuestion(); q.Default != "claude" {
		t.Errorf("after codex was taken off the agents suggested are %q", q.Default)
	}
}

// TestTheAgentsHostEnvNamesAreSuggested: over an install that named its
// agents, those are suggested, whatever of them is wired now — codex chosen
// with nothing of it in its homes stays in, and codex wired but left out of
// the list stays out. An install made before the choice is read by what it
// wired.
func TestTheAgentsHostEnvNamesAreSuggested(t *testing.T) {
	g := newRig(t, answer("--agents", "claude,codex"))
	wired, _, err := Wire([]byte("{}"), g.in.wiring())
	if err != nil {
		t.Fatal(err)
	}
	g.write(filepath.Join(g.home, ".claude", "settings.json"), string(wired), 0o600)
	g.in.S.Facts.Mode = Upgrade
	suggests := func(host map[string]string, want string) {
		t.Helper()
		g.in.S.was.host = host
		if q := g.in.S.agentsQuestion(); q.Default != want || q.source != "the earlier install" {
			t.Errorf("over host.env of %v the agents suggested are %q from %q, meant %q", host, q.Default, q.source, want)
		}
	}
	suggests(map[string]string{contours.AgentsEnv: "claude,codex"}, "claude,codex")
	suggests(map[string]string{contours.AgentsEnv: " "}, "claude")
	codex := g.codexWired()
	suggests(map[string]string{contours.CodexHomesEnv: codex, contours.AgentsEnv: "claude"}, "claude")
	suggests(map[string]string{contours.CodexHomesEnv: codex}, "claude,codex")
}

// TestAnUpdateWithoutClaudeKeepsTheKitOfItsCodexHomes: a host that serves
// codex alone has no claude settings to read the kit an earlier install put
// in from: it is read from the hooks of the codex homes host.env lists, so
// an update suggests that kit, a part asked for among them, and not the one
// a fresh install would.
func TestAnUpdateWithoutClaudeKeepsTheKitOfItsCodexHomes(t *testing.T) {
	g := newRig(t, answer("--agents", "codex"))
	codex := filepath.Join(g.home, ".codex-profiles", "work")
	w := g.in.wiring()
	w.Kit = []string{"relay", "limits", "tools", "background"}
	hooks, _, _, err := WireCodex(nil, nil, codexHooksFile(codex), w)
	if err != nil {
		t.Fatal(err)
	}
	g.write(codexHooksFile(codex), string(hooks), 0o600)
	kit := wiredKit(g.m, g.in.S.Facts, earlier{host: map[string]string{contours.AgentsEnv: "codex", contours.CodexHomesEnv: codex}})
	if !slices.Contains(kit, "background") || !slices.Contains(kit, "relay") {
		t.Errorf("the kit of an install whose codex homes carry the background reminder reads %v", kit)
	}
}

// TestHostEnvNamesTheAgentsOfTheRun: host.env names the agents a run serves,
// for the host to offer those alone, and a run that takes codex off takes it
// out of the list. The key of codex's homes stays for a run that chooses it
// again: the host asks the list before it reads the homes.
func TestHostEnvNamesTheAgentsOfTheRun(t *testing.T) {
	g := newRig(t, answer("--agents", "claude,codex"))
	codex := g.codexWired()
	path := filepath.Join(g.state, "host.env")
	g.write(path, contours.CodexHomesEnv+"="+codex+"\n", 0o644)
	read := func() map[string]string { return hostcfg.Parse([]byte(g.read(path))) }
	if err := g.do(g.step("hostenv")); err != nil {
		t.Fatal(err)
	}
	before := read()
	if got, ok := before[contours.AgentsEnv]; got != "claude,codex" {
		t.Errorf("over an install of both host.env has %s=%q (there: %v)", contours.AgentsEnv, got, ok)
	}
	homes, ok := before[contours.CodexHomesEnv]
	if !ok || homes == "" {
		t.Fatalf("host.env lost the homes of codex while codex is chosen:\n%s", g.read(path))
	}

	g.in.S.Set(find(t, g.in.S, BlockG, "agents"), "claude", "you")
	if g.already(g.step("hostenv")) {
		t.Error("a run that takes codex off found host.env holding it already")
	}
	after := read()
	if got, ok := after[contours.AgentsEnv]; got != "claude" {
		t.Errorf("after codex was taken off host.env has %s=%q (there: %v)", contours.AgentsEnv, got, ok)
	}
	if after[contours.CodexHomesEnv] != homes {
		t.Errorf("the homes of codex went from %q to %q when codex was taken off", homes, after[contours.CodexHomesEnv])
	}
}

// TestCodexOnTheMachineNotChosenIsLeftAlone: codex there, and only claude
// chosen — nothing of codex is wired, no timer is set, nothing is asked.
func TestCodexOnTheMachineNotChosenIsLeftAlone(t *testing.T) {
	g := newRig(t, answer("--agents", "claude"), homeFile(".codex/config.toml", "model = \"gpt-6\"\n"))
	g.m.Path = map[string]string{"codex": "/usr/bin/codex"}
	if qs := g.in.S.Questions(BlockX); len(qs) > 0 {
		t.Errorf("codex not chosen asks %v", ids(qs))
	}
	for _, id := range stepIDs(g.in) {
		if strings.HasPrefix(id, "codex") {
			t.Errorf("codex not chosen has the step %s", id)
		}
	}
	if plan := planText(g.in.S); strings.Contains(plan, "codex") {
		t.Errorf("codex not chosen is in the plan:\n%s", plan)
	}
}

// TestCurlComesOnceForBothInstallers: claude and codex chosen on a machine
// without either, and without curl or wget for their installers — the root
// step installs curl once.
func TestCurlComesOnceForBothInstallers(t *testing.T) {
	m := desktop()
	noClaude(m)
	delete(m.Path, "curl")
	s := survey(m, &Run{Yes: true, Answers: map[string]string{"--agents": "claude,codex"}})
	answerAll(t, s)
	if got := s.Packages(); !slices.Equal(got, []string{"curl"}) {
		t.Errorf("the root step installs %q", got)
	}
}

// TestTheTestSessionNeedsClaude: the test session is a claude session; a
// run without claude says so and opens nothing.
func TestTheTestSessionNeedsClaude(t *testing.T) {
	g := newRig(t, answer("--agents", "codex"), answer("--check-session", yes))
	g.r.Answers = map[string]string{"--check-session": yes}
	lines := g.said()
	if err := g.do(g.in.SessionStep()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"· skipped: the test session is a claude session, and claude is not among the agents of this install"}; !slices.Equal(*lines, want) {
		t.Errorf("the test session said %q", *lines)
	}
	if len(g.m.Ran) > 0 {
		t.Errorf("the test session ran %q", g.m.Ran)
	}
}

// TestCodexOnRecordStaysChosen: the manifest holds the wiring and the timer
// of codex, and its home no longer shows the panel's — taken out by hand, or
// the home gone from host.env. codex is suggested all the same and nothing
// takes it off: only the person leaves an agent out.
func TestCodexOnRecordStaysChosen(t *testing.T) {
	g := newRig(t, homeFile(".codex/config.toml", "model = \"gpt-6\"\n"))
	codex := filepath.Join(g.home, ".codex")
	for _, e := range []Entry{{"codex", "codex", codex, "hooks=created config=created"}, {"codex", "codexmcp", codex, "config=created"},
		{"codex-timer", "enabled", "user " + codexTimer, "by-installer"}} {
		if err := g.r.Manifest.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	g.in.S.Facts.Mode = Upgrade
	g.in.S.was.host = map[string]string{"AACP_HOST": "lab"}
	if codexAgent.wired(codexAgent{}, g.in.S) {
		t.Fatal("the home shows the panel's wiring")
	}
	if _, err := g.in.S.Settle(BlockG); err != nil {
		t.Fatal(err)
	}
	if g, _ := g.in.S.Value("agents"); !slices.Contains(split(g.Value), "codex") {
		t.Fatalf("codex on record is not chosen: %+v", g)
	}
	if steps := stepIDs(g.in); slices.Contains(steps, "codex-off") || !slices.Contains(steps, "codex-timer") {
		t.Errorf("codex on record is taken off: %q", steps)
	}
}
