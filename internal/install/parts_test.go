package install

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stubPart is a part of the kit only the tests know, a way in: a line of
// the kit, a question, a step at both stages, a line of the plan and of its
// values, a key of .env, a package, a service and a container, the
// passkeys, a link of the check, traces and a part of uninstall. No code
// outside parts names it.
type stubPart struct{}

func (stubPart) kit() Part { return Part{"stub", "Stub", "a part only the tests know", GroupLegs, ""} }

func (stubPart) wired(_ Machine, _ Facts, e earlier) bool { return e.env["STUB"] == "1" }
func (stubPart) asks() []string                           { return []string{"stubword"} }

func (stubPart) questions(s *Survey) []Question {
	if !s.Has("stub") {
		return nil
	}
	return []Question{{ID: "stubword", Prompt: "Which word does stub take?", Form: One, Flag: "--stub-word",
		Options: []Option{{Value: "word"}}, Default: "word"}}
}

func (stubPart) steps(in *Install, at stage) []*Step {
	if !in.S.Has("stub") {
		return nil
	}
	return []*Step{{ID: map[stage]string{stageUnits: "stub-units", stageStack: "stub-stack"}[at], Title: "Stub"}}
}

func (stubPart) plan(s *Survey) []PlanRow    { return inStub(s, []PlanRow{planLine("stub plan", TagNew)}) }
func (stubPart) values(s *Survey) [][]string { return inStub(s, [][]string{{"stub value"}}) }
func (stubPart) mind(s *Survey) []string     { return inStub(s, []string{"stub mind"}) }
func (stubPart) warnings(s *Survey) []string { return inStub(s, []string{"stub warning"}) }
func (stubPart) packages(s *Survey) []string { return inStub(s, []string{"stub-pkg"}) }
func (stubPart) services(s *Survey) []string { return inStub(s, []string{"stub-service"}) }

func (stubPart) dotEnv(s *Survey) ([]Var, []string) {
	if !s.Has("stub") {
		return nil, nil
	}
	return []Var{{Key: "STUB", Value: "1"}}, nil
}

func (stubPart) envKeys(*Survey) []string { return []string{"STUB"} }

func (stubPart) containers(env map[string]string) []string {
	if env["STUB"] != "1" {
		return nil
	}
	return []string{"stub-box"}
}

func (stubPart) passkeys(s *Survey) (string, string, bool) {
	return "stub.example.org", "the stub holds them", s.Has("stub")
}

func (stubPart) links(in *Install, _ *Run, _ map[string]string) []chainLink {
	if !in.S.Has("stub") {
		return nil
	}
	return []chainLink{pass("stub holds")}
}

func (stubPart) traces(_ *Install, _ *Run, at stage) []trace {
	return []trace{{File, map[stage]string{stageUnits: "/stub-units", stageStack: "/stub-stack"}[at], ""}}
}

func (stubPart) undos() map[Kind]func(*Run, Entry) error { return nil }
func (stubPart) removal(*Removal) []string               { return []string{"stub removed with the stack"} }
func (stubPart) left(*Removal) []string                  { return []string{"stub left: rm /stub"} }
func (stubPart) beyond(*Removal) []string                { return []string{"stub beyond the machine"} }

func (stubPart) remove(_ *Removal, r *Run) error {
	r.Say(Pass, "stub removed")
	return nil
}

// inStub is v while the kit holds the stub, and nothing once it does not.
func inStub[T any](s *Survey, v []T) []T {
	if !s.Has("stub") {
		return nil
	}
	return v
}

// withStubPart puts the stub after the parts of the kit, for one test; the
// kit is made again from the parts, as it is at the start.
func withStubPart(t *testing.T) {
	was, wasKit := parts, Kit
	parts = append(slices.Clone(parts), stubPart{})
	Kit = kitLines()
	t.Cleanup(func() { parts, Kit = was, wasKit })
}

// TestAPartJoinsTheQuestionsStepsAndPlan: a part added to the list alone is
// offered in the kit, and once chosen asks its question among the ways in,
// has its steps beside the executor's units and beside the stack, its line
// of the plan after the stack's with its service in it, its values, its
// mind, its package, its key of .env and the passkeys. An earlier install
// that had it is told by what it left, and leaving it out takes its key
// back. Left out, it has none of them.
func TestAPartJoinsTheQuestionsStepsAndPlan(t *testing.T) {
	withStubPart(t)

	g := newRig(t, answer("--kit", "+stub"))
	s := g.in.S
	if q := find(t, s, BlockK, "kit"); !slices.ContainsFunc(q.Options, func(o Option) bool { return o.Value == "stub" && o.Group == GroupLegs }) {
		t.Errorf("the part is not offered in the kit: %v", q.Options)
	}
	if q := find(t, s, BlockD, "stubword"); q.Block != BlockD || blockOf("stubword") != BlockD {
		t.Errorf("the question of the part is of block %q, and blockOf says %q", q.Block, blockOf("stubword"))
	}
	if !slices.Contains(ids(s.Questions(BlockD)), "term") {
		t.Errorf("a way in of the part does not ask about the terminal from other devices: %v", ids(s.Questions(BlockD)))
	}

	steps := stepIDs(g.in)
	for prev, next := range map[string]string{"exec-unit": "stub-units", "stub-units": "compose", "approle": "stub-stack", "stub-stack": "claude"} {
		if !after(steps, prev, next) {
			t.Errorf("the steps are %q: %s does not come right after %s", steps, next, prev)
		}
	}

	plan := planTexts(s.Plan())
	for prev, next := range map[string]string{"  · compose: aacpanel, aacpanel-db, socket-proxy, stub-service": "  · stub plan"} {
		if !after(plan, prev, next) {
			t.Errorf("the plan does not say %q right after %q:\n%s", next, prev, strings.Join(plan, "\n"))
		}
	}
	if !slices.Contains(plan, "  stub value") || !slices.Contains(plan, "  passkeys stub.example.org (the stub holds them)") {
		t.Errorf("the values of the plan:\n%s", strings.Join(plan, "\n"))
	}
	if !slices.Contains(s.Mind(), "stub mind") || !slices.Contains(s.Packages(), "stub-pkg") {
		t.Errorf("the plan minds %q and installs %q", s.Mind(), s.Packages())
	}
	set, _ := s.DotEnv()
	for _, k := range []string{"STUB", "AACP_TERM_PUBLIC"} {
		if !slices.ContainsFunc(set, func(v Var) bool { return v.Key == k }) {
			t.Errorf(".env gets no %s: %v", k, set)
		}
	}
	if !slices.ContainsFunc(set, func(v Var) bool { return v.Key == "AACP_RP_ID" && v.Value == "stub.example.org" }) {
		t.Errorf("the passkeys are not the part's: %v", set)
	}
	if rep := NewReport(s, g.r, 0); !slices.Contains(rep.Warnings, "stub warning") {
		t.Errorf("the report warns %q", rep.Warnings)
	}
	if err := g.do(g.in.updateStep()); err == nil || len(g.m.Ran) == 0 || g.m.Ran[0] != "docker compose config --images socket-proxy aacpanel-db stub-service" {
		t.Errorf("an update pulls by %q", g.m.Ran)
	}

	// Beside the home network, the part holds the passkeys: a phone signs
	// in there, and no token is asked.
	lan := newRig(t, answer("--kit", "+lan,+stub"), answer("--lan-addr", "192.168.1.2"), answer("--lan-cert", "plain"))
	if lan.in.S.LANOnly() || slices.Contains(ids(lan.in.S.Questions(BlockD)), "token") {
		t.Errorf("beside a way in holding the passkeys the home network asks %v", ids(lan.in.S.Questions(BlockD)))
	}

	m := desktop()
	m.Files[clone+"/.env"] = "AACP_DB_PASSWORD=x\nSTUB=1\n"
	if was := survey(m, &Run{Yes: true}).was.kit; !slices.Contains(was, "stub") {
		t.Errorf("an install with the part is told to have the kit %q", was)
	}

	left := newRig(t)
	left.in.S.was.kit = []string{"relay", "limits", "tools", "stub"}
	if _, drop := left.in.S.DotEnv(); !slices.Contains(drop, "STUB") {
		t.Errorf("a part left out keeps its key: %q", drop)
	}
	if slices.ContainsFunc(stepIDs(left.in), func(id string) bool { return strings.HasPrefix(id, "stub") }) {
		t.Errorf("a part left out has steps: %q", stepIDs(left.in))
	}
	if text := strings.Join(planTexts(left.in.S.Plan()), "\n"); strings.Contains(text, "stub") {
		t.Errorf("a part left out is in the plan:\n%s", text)
	}
	if slices.Contains(ids(left.in.S.Questions(BlockD)), "stubword") || slices.Contains(left.in.S.Mind(), "stub mind") {
		t.Error("a part left out asks or is minded")
	}
}

// TestAPartJoinsTheCheckAdoptionAndUninstall: the part's link stands in the
// check's chain after the links of the parts before it, its container among
// the stack's, its traces after the executor's unit and beside the stack's
// volume, and uninstall takes it away with the stack, naming what stays on
// the machine and beyond it.
func TestAPartJoinsTheCheckAdoptionAndUninstall(t *testing.T) {
	withStubPart(t)
	g := newRig(t, answer("--kit", "+stub"))
	g.chainUp()
	lines := g.said()
	if err := g.do(g.in.CheckStep()); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(*lines, "\n"))
	}
	if !after(*lines, "· Home-network TLS: not configured", "✓ stub holds") {
		t.Errorf("the check said\n%s", strings.Join(*lines, "\n"))
	}
	if got := stackContainers(map[string]string{"STUB": "1"}); !slices.Contains(got, "stub-box") {
		t.Errorf("the stack's containers are %q", got)
	}
	traces := g.in.traces(g.r)
	units := slices.Index(traces, trace{File, "/stub-units", ""})
	stack := slices.Index(traces, trace{File, "/stub-stack", ""})
	env := slices.Index(traces, trace{File, filepath.Join(g.clone, ".env"), "data"})
	if units < 0 || stack < 0 || env < 0 || !(units < env && env < stack) {
		t.Errorf("the traces are %v", traces)
	}

	rm := NewRemoval(g.m, g.in.f(), nil, filepath.Join(g.root, "cache"))
	plan := planTexts(rm.Plan())
	if !after(plan, "Docker", "  · stub removed with the stack") {
		t.Errorf("the plan of uninstall is\n%s", strings.Join(plan, "\n"))
	}
	left := rm.Left()
	if l, b := slices.Index(left, "stub left: rm /stub"), slices.Index(left, "stub beyond the machine"); l < 0 || b < l {
		t.Errorf("uninstall leaves %q", left)
	}
	*lines = nil
	if err := g.do(rm.Steps()[3]); err != nil || !slices.Contains(*lines, "✓ stub removed") {
		t.Errorf("the stack's part of uninstall: %v, said %q", err, *lines)
	}
}

// TestTheStepsOfThePartsKeepTheirPlaces: with every part of the kit and
// every agent, the run takes its steps in this order — the cleanup and the
// renewal of the certificate beside the units, the test database and the
// tailnet node once the stack and its role are up, before the agents are
// wired.
func TestTheStepsOfThePartsKeepTheirPlaces(t *testing.T) {
	g := newRig(t, answer("--agents", "claude,codex,agy"), answer("--codex", "/usr/bin/codex"), homeFile(".codex/config.toml", ""),
		answer("--agy-home", "~"), homeFile(".gemini/config/mcp_config.json", ""),
		answer("--kit", "+gc,+tailscale,+lan,+domain,+testdb"), answer("--ts-authkey-file", "~/ts.key"), homeFile("ts.key", tsKey+"\n"),
		answer("--lan-addr", "192.168.1.2"), answer("--lan-cert", "lego"), answer("--tls-domain", "lan.example.org"),
		answer("--tls-email", "u@example.org"), answer("--tls-state", "~/lego"), answer("--tls-hook", "~/dns-hook"),
		answer("--domain", "panel.example.org"), answer("--bind", "127.0.0.1"))
	want := []string{"hostenv", "root", "usermgr", "codex-install", "agy-install", "envfile", "exec-build", "cctm", "exec-unit",
		"codex-timer", "gc-timer", "lan-tls", "compose", "approle", "testdb", "tailscale", "claude", "codex", "agy",
		"map", "collector-restart", "check", "check-session", "enroll"}
	if got := stepIDs(g.in); !slices.Equal(got, want) {
		t.Errorf("the steps are\n%q\nwant\n%q", got, want)
	}
}
