package install

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stubAgent is an agent only the tests know: a line, a question, a step and
// a line of the plan at every stage, a link of the check, a trace and a part
// of uninstall. No code outside agents names it.
type stubAgent struct{}

var stubAt = map[stage]string{stageInstall: "stub-install", stageUnits: "stub-units", stageWire: "stub-wire"}

func (stubAgent) inspect(c *checker) { c.add(Pass, "stub here") }

func (stubAgent) prerequisite(_ *Survey, m Missing) (Question, bool) {
	if m.Name != "stub" {
		return Question{}, false
	}
	return prerequisite(m, "stub is not installed. Install it?", "", "Yes — as you"), true
}

func (stubAgent) blocks() []agentBlock {
	return []agentBlock{{ID: "S", Title: "Stub", Asks: []string{"stub"}}}
}

func (stubAgent) questions(*Survey, BlockID) []Question {
	return []Question{{ID: "stub", Prompt: "What starts stub?", Form: One, Flag: "--stub"}}
}

func (stubAgent) steps(_ *Install, at stage) []*Step { return []*Step{{ID: stubAt[at], Title: "Stub"}} }
func (stubAgent) plan(_ *Survey, at stage) []PlanRow { return []PlanRow{planLine(stubAt[at], TagNew)} }
func (stubAgent) values(*Survey) [][]string          { return [][]string{{"stub value"}} }
func (stubAgent) mind(*Survey) []string              { return []string{"stub mind"} }
func (stubAgent) warnings(*Survey) []string          { return []string{"stub warning"} }
func (stubAgent) links(*Install, *Run) []chainLink   { return []chainLink{pass("stub holds")} }
func (stubAgent) traces(*Install) []trace            { return []trace{{File, "/stub", ""}} }
func (stubAgent) undos() map[Kind]func(*Run, Entry) error {
	return nil
}
func (stubAgent) removal(*Removal) []string { return []string{"stub taken out"} }
func (stubAgent) unwire(_ *Removal, r *Run) error {
	r.Say(Pass, "stub unwired")
	return nil
}
func (stubAgent) tidy(_ *Removal, r *Run) error {
	r.Say(Note, "stub tidied")
	return nil
}

// withStub puts the stub after the agents the installer serves, for one
// test.
func withStub(t *testing.T) {
	was := agents
	agents = append(slices.Clone(agents), stubAgent{})
	t.Cleanup(func() { agents = was })
}

// after tells whether next comes right after prev in list.
func after(list []string, prev, next string) bool {
	i := slices.Index(list, prev)
	return i >= 0 && i+1 < len(list) && list[i+1] == next
}

func planTexts(rows []PlanRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Text)
	}
	return out
}

// TestAnAgentJoinsTheQuestionsStepsAndPlan: an agent added to the list
// alone has its line in the check of the machine, its block of questions,
// its program asked about and left out of apt, a step at every stage and
// the plan's line of each, each after those of codex.
func TestAnAgentJoinsTheQuestionsStepsAndPlan(t *testing.T) {
	withStub(t)

	findings := Inspect(desktop(), clone).Findings
	at := slices.IndexFunc(findings, func(f Finding) bool { return strings.HasPrefix(f.Text, "claude 2.1.283") })
	if at < 0 || at+1 >= len(findings) || findings[at+1].Text != "stub here" {
		t.Errorf("the check of the machine does not find the agent after claude: %v", findings)
	}
	if got := runBlocks(); !slices.Equal(got, []BlockID{BlockP, BlockA, BlockB, BlockC, BlockL, BlockX, "S", BlockK, BlockD, BlockT, BlockF, BlockM}) {
		t.Errorf("the blocks of a run are %q", got)
	}
	if BlockID("S").Title() != "Stub" || blockOf("stub") != "S" {
		t.Errorf("the block of the agent is titled %q, and its question is of block %q", BlockID("S").Title(), blockOf("stub"))
	}

	g := newRig(t, lacking(missingClaude), answer("--install-claude", "yes"),
		lacking(Missing{Name: "stub", Command: "sudo apt install stub"}),
		homeFile(".codex/config.toml", ""), answer("--codex", "/usr/bin/codex"),
		homeFile(".claude/.credentials.json", "{}"))
	if qs := g.in.S.Questions("S"); len(qs) != 1 || qs[0].ID != "stub" || qs[0].Block != "S" {
		t.Errorf("the block of the agent asks %v", ids(qs))
	}
	if q := find(t, g.in.S, BlockP, "pkg:stub"); q.Prompt != "stub is not installed. Install it?" {
		t.Errorf("the missing agent is asked about as %q", q.Prompt)
	}
	if slices.Contains(g.in.S.Packages(), "stub") {
		t.Errorf("apt installs the agent: %q", g.in.S.Packages())
	}

	steps := stepIDs(g.in)
	for prev, next := range map[string]string{"claude-install": "stub-install", "stub-install": "envfile",
		"codex-timer": "stub-units", "codex": "stub-wire"} {
		if !after(steps, prev, next) {
			t.Errorf("the steps are %q: %s does not come right after %s", steps, next, prev)
		}
	}

	plan := planTexts(g.in.S.Plan())
	codexValues := slices.IndexFunc(plan, func(l string) bool { return strings.HasPrefix(l, "  codex /usr/bin/codex") })
	for prev, next := range map[string]string{"  · claude, with Anthropic's native installer": "  · stub-install",
		"  · aacpanel-codex-update.timer, every six hours": "  · stub-units", "  · stub-wire": "Values"} {
		if !after(plan, prev, next) {
			t.Errorf("the plan does not say %q right after %q:\n%s", next, prev, strings.Join(plan, "\n"))
		}
	}
	if codex := slices.IndexFunc(plan, func(l string) bool { return strings.HasPrefix(l, "In codex settings") }); codex < 0 || codex > slices.Index(plan, "  · stub-wire") {
		t.Errorf("the agent's settings come before codex's:\n%s", strings.Join(plan, "\n"))
	}
	if codexValues < 0 || plan[codexValues+1] != "  stub value" {
		t.Errorf("the values of the agent do not come after codex's:\n%s", strings.Join(plan, "\n"))
	}
	// What the answers leave undone first, every agent's; then what only
	// the person completes on the machine.
	mind := g.in.S.Mind()
	if len(mind) != 3 || mind[0] != "stub mind" || !strings.HasPrefix(mind[1], "claude onboarding is incomplete in ~/.claude") || mind[2] != "stub warning" {
		t.Errorf("the plan minds %q", mind)
	}
}

// TestAnAgentJoinsTheCheckAdoptionAndUninstall: the agent's link stands in
// the check's chain after claude's, its traces are taken over with the
// rest, and uninstall names its part, takes it out with the others' and
// tidies after every agent's wiring is out.
func TestAnAgentJoinsTheCheckAdoptionAndUninstall(t *testing.T) {
	withStub(t)
	g := newRig(t)
	g.chainUp()
	lines := g.said()
	if err := g.do(g.in.CheckStep()); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(*lines, "\n"))
	}
	if !after(*lines, "✓ claude wiring in ~/.claude: hook once, status line chained, MCP server listed", "✓ stub holds") ||
		!after(*lines, "✓ stub holds", "✓ the map has 1 contour") {
		t.Errorf("the check said\n%s", strings.Join(*lines, "\n"))
	}
	if traces := g.in.traces(g.r); len(traces) == 0 || traces[len(traces)-1] != (trace{File, "/stub", ""}) {
		t.Errorf("the traces are %v", traces)
	}

	rm := NewRemoval(g.m, g.in.f(), nil, filepath.Join(g.root, "cache"))
	plan := planTexts(rm.Plan())
	if !after(plan, "Claude settings — first, while the executor of their hooks is there", "  · stub taken out") {
		t.Errorf("the plan of uninstall is\n%s", strings.Join(plan, "\n"))
	}
	*lines = nil
	if err := g.do(rm.Steps()[0]); err != nil {
		t.Fatal(err)
	}
	if want := []string{"✓ stub unwired", "· the manifest holds no claude settings", "· stub tidied"}; !slices.Equal(*lines, want) {
		t.Errorf("uninstall said %q, want %q", *lines, want)
	}
}
