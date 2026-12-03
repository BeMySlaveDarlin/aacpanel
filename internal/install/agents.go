package install

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"aacpanel/internal/contours"
	"aacpanel/internal/hook"
)

// ---- the agents ----

// agent is a program whose sessions the panel runs, as the installer knows
// it: where the check finds it, what a run asks of it, the steps that put
// it and the panel into its homes, and what the plan, the check and the
// removal say of it. claude, codex and agy are three of them; another is one
// more value in agents, and the code that walks agents names none of them.
//
// A run serves the agents the person chose and no other: an agent left out
// has no questions, steps or lines of its own, and its wiring of an earlier
// install is taken off.
type agent interface {
	// name is the agent's program, as the answers and the flags name it.
	name() string
	// inspect looks for the agent's program in the check of the machine.
	inspect(c *checker)
	// program is where the agent's program is, and missing what puts it
	// there when the machine has none; prerequisite asks whether to.
	program(s *Survey) string
	missing(s *Survey) (Missing, bool)
	prerequisite(s *Survey, m Missing) Question
	// native is how the vendor's installer put the program on the machine,
	// and the command that takes it away: uninstall leaves it and names it.
	native() (how, remove string)
	// wired tells whether an earlier install put the panel into its homes.
	wired(s *Survey) bool
	// flagged tells whether the command line answers a question of its own:
	// the flags of a run made before the agents were chosen choose it.
	flagged(r *Run) bool
	// blocks are the blocks of questions the agent asks, in their order.
	blocks() []agentBlock
	// questions are the questions of one of its blocks.
	questions(s *Survey, b BlockID) []Question
	// steps are its steps at a stage of the run, and plan their lines.
	steps(in *Install, at stage) []*Step
	plan(s *Survey, at stage) []PlanRow
	// values are its lines among the values of the plan, each in parts.
	values(s *Survey) [][]string
	// mind are what its answers leave undone, and warnings what only the
	// person can complete on the machine: the check names them too.
	mind(s *Survey) []string
	warnings(s *Survey) []string
	// links are its links of the check's chain.
	links(in *Install, r *Run) []chainLink
	// traces are what an install by hand left in its homes.
	traces(in *Install) []trace
	// contours are the contours of the map its homes stand for.
	contours(s *Survey) []contour
	// undos are the undos of the kinds of the lines its steps record, and
	// owns tells whether a line is of its wiring or of its units: what
	// taking the agent off takes back. Its program stays either way.
	undos() map[Kind]func(*Run, Entry) error
	owns(e Entry) bool
	// removal names, for the plan of uninstall, what unwire takes out of
	// its homes, and left what it leaves there as data, each with the
	// command that deletes it.
	removal(rm *Removal) []string
	left(rm *Removal) []string
	unwire(rm *Removal, r *Run) error
}

// agents are the agents the installer serves, in the order of their steps
// and of their lines everywhere.
var agents = []agent{claudeAgent{}, codexAgent{}, agyAgent{}}

// stage is where the steps of the agents and of the parts of the kit, and
// the agents' lines in the plan, stand among the run's own.
type stage int

const (
	// stageInstall puts an agent's program on the machine: after the user's
	// manager is up, before the executor is built.
	stageInstall stage = iota
	// stageUnits are units of an agent's own, after the executor's unit.
	stageUnits
	// stageStack stands beside the stack once it is up and its role made,
	// before the agents are wired: what a part of the kit needs it up for.
	// No agent has steps there.
	stageStack
	// stageWire puts the panel into the homes of an agent: after the stack
	// is up, before the map is made.
	stageWire
)

// agentBlock is a block of questions an agent asks: its title, and the
// questions it holds by the part of their ID before a colon.
type agentBlock struct {
	ID    BlockID
	Title string
	Asks  []string
}

// contour is a contour of the map an agent's home stands for: the name, the
// directory a claude account is, none for another agent's, and how its
// sessions are kept.
type contour struct {
	Dir, Name, ConfigDir, Transport string
}

// agentNamed is the agent of the name.
func agentNamed(name string) (agent, bool) {
	for _, a := range agents {
		if a.name() == name {
			return a, true
		}
	}
	return nil, false
}

// ---- the agents a run serves ----

// agentsQuestion asks which agents the panel runs. The suggestion is what
// an earlier install chose — the agents host.env names — else what it wired,
// else what the machine has, and an agent a flag of its own names; nothing
// suggested leaves the question to a person. The choice host.env keeps
// stands whatever the homes hold now: an agent chosen with nothing of it
// wired yet, or one whose last home moved into a working contour, stays in,
// and leaving it out takes it off, which only the person does. An install
// made before the choice is read by what it wired, an agent the manifest
// holds lines of counting as wired whatever its files say now.
func (s *Survey) agentsQuestion() Question {
	var names []string
	for _, a := range agents {
		names = append(names, a.name())
	}
	q := Question{
		ID: "agents", Tab: "Agents", Prompt: "Which agents do you use?", Form: Many,
		Note:  "Each one chosen gets its questions, the panel's hooks and tools in its homes, and its contours on the map.",
		Least: "Choose at least one agent.", Flag: "--agents", Values: names,
	}
	var wired []string
	if s.Earlier() {
		chosen, named := s.before(HostEnvFile, contours.AgentsEnv)
		named = named && strings.TrimSpace(chosen) != ""
		recorded := s.recorded()
		for _, a := range agents {
			switch {
			case named && slices.Contains(split(strings.ReplaceAll(chosen, " ", "")), a.name()):
				wired = append(wired, a.name())
			case !named && (a.wired(s) || slices.ContainsFunc(recorded, a.owns)):
				wired = append(wired, a.name())
			}
		}
	}
	q.source = "found on this machine"
	if len(wired) > 0 {
		q.source = "the earlier install"
	}
	for _, a := range agents {
		o := Option{Value: a.name(), Source: "found on this machine"}
		_, gone := a.missing(s)
		switch {
		case gone:
			o.Detail = "not on this machine: the installer puts it in place, as you"
		case a.program(s) != "":
			o.Detail = s.Facts.Short(a.program(s))
		}
		o.On = !gone
		if len(wired) > 0 {
			o.On, o.Source = slices.Contains(wired, a.name()), "the earlier install"
		}
		if a.flagged(s.run) {
			o.On, o.Source = true, "flag"
		}
		q.Options = append(q.Options, o)
	}
	q.Default = picked(q)
	q.Required = q.Default == ""
	return q
}

// agentsFlag reads --agents: names of agents, in any order, at least one.
func agentsFlag(raw string) (string, error) {
	var names []string
	for _, a := range agents {
		names = append(names, a.name())
	}
	given := split(raw)
	for _, n := range given {
		if !slices.Contains(names, n) {
			return "", fmt.Errorf("--agents knows %s, not %q", strings.Join(names, ", "), n)
		}
	}
	var out []string
	for _, n := range names {
		if slices.Contains(given, n) {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("--agents takes at least one of %s", strings.Join(names, ", "))
	}
	return strings.Join(out, ","), nil
}

// inRun are the agents the run serves, in the order of agents: the answer,
// or before it is given the suggestion.
func (s *Survey) inRun() []agent {
	chosen := split(s.valueOr("agents", s.agentsQuestion().Default))
	var out []agent
	for _, a := range agents {
		if slices.Contains(chosen, a.name()) {
			out = append(out, a)
		}
	}
	return out
}

// uses tells whether the run serves the agent.
func (s *Survey) uses(a agent) bool {
	return slices.ContainsFunc(s.inRun(), func(b agent) bool { return b.name() == a.name() })
}

// agentRefused is the stop of a run whose answers leave it without an agent,
// or choose one the check found that cannot run.
func (s *Survey) agentRefused() error {
	if g, ok := s.Value("agents"); ok && g.Value == "" {
		return errors.New("stop: no agent is chosen, and the panel runs none: pass --agents with at least one")
	}
	for _, a := range s.inRun() {
		if why, ok := s.blocked[a.name()]; ok {
			return errors.New(why)
		}
	}
	return nil
}

// agentSteps are the steps at a stage of every agent the run serves.
func (in *Install) agentSteps(at stage) []*Step {
	var out []*Step
	for _, a := range in.S.inRun() {
		out = append(out, a.steps(in, at)...)
	}
	return out
}

// agentPlan are the lines of the plan at a stage of every agent the run
// serves; the agents it takes off say so with the wiring.
func (s *Survey) agentPlan(at stage) []PlanRow {
	var out []PlanRow
	for _, a := range s.inRun() {
		out = append(out, a.plan(s, at)...)
	}
	if at == stageWire {
		for _, a := range s.agentsOff() {
			out = append(out, planLine(a.name()+": the panel taken out of its homes, as uninstall takes it — not among the agents now", ""))
		}
	}
	return out
}

// agentBlockOf is the agent whose block b is.
func agentBlockOf(b BlockID) (agent, agentBlock, bool) {
	for _, a := range agents {
		for _, ab := range a.blocks() {
			if ab.ID == b {
				return a, ab, true
			}
		}
	}
	return nil, agentBlock{}, false
}

// agentAsking is the block of an agent that asks the question of the name.
func agentAsking(name string) (BlockID, bool) {
	for _, a := range agents {
		for _, ab := range a.blocks() {
			if slices.Contains(ab.Asks, name) {
				return ab.ID, true
			}
		}
	}
	return "", false
}

// ---- an agent taken off ----

// agentsOff are the agents the run does not serve whose wiring or units the
// manifest holds: an earlier install put them in, and they go.
func (s *Survey) agentsOff() []agent {
	recorded := s.recorded()
	var out []agent
	for _, a := range agents {
		if !s.uses(a) && slices.ContainsFunc(recorded, a.owns) {
			out = append(out, a)
		}
	}
	return out
}

// recorded are the lines of the manifest of the install on the machine,
// none where there is no manifest.
func (s *Survey) recorded() []Entry {
	es, _ := ReadManifest(filepath.Join(s.Facts.InstallDir, ManifestName))
	return es
}

// offStep takes an agent left out of the run off, as uninstall takes it:
// its wiring by its own undo, its units disabled and removed, and its lines
// then leave the manifest. Its program stays.
func (in *Install) offStep(a agent) *Step {
	owned := func(r *Run) []Entry {
		if r.Manifest == nil {
			return nil
		}
		es, _ := ReadManifest(r.Manifest.Path)
		var out []Entry
		for _, e := range es {
			if a.owns(e) {
				out = append(out, e)
			}
		}
		return out
	}
	return &Step{ID: a.name() + "-off", Title: "Take " + a.name() + " off", Undo: UndoKind,
		Done: func(r *Run) (bool, error) { return len(owned(r)) == 0, nil },
		Apply: func(r *Run) error {
			es := owned(r)
			var enabled, units []Entry
			for _, e := range es {
				switch Kind(e.Kind) {
				case Enabled:
					enabled = append(enabled, e)
				case UserUnit:
					units = append(units, e)
				}
			}
			rm := NewRemoval(in.M, in.f(), es, "")
			if err := a.unwire(rm, r); err != nil {
				return err
			}
			for _, l := range a.left(rm) {
				r.Remind(l)
			}
			if err := takeUnits(r, enabled, units); err != nil {
				return err
			}
			if err := r.Manifest.Drop(func(e Entry) bool { return slices.Contains(es, e) }); err != nil {
				return err
			}
			r.TookAway(a.name() + "'s wiring")
			return nil
		},
		Verify: func(r *Run) error {
			if len(owned(r)) != 0 {
				return &Failed{Diagnosis: "the wiring of " + a.name() + " is still on record after it was taken off"}
			}
			r.Say(Pass, a.name()+" is not among the agents: the panel is out of its homes")
			return nil
		},
	}
}

// agentOffSteps take off every agent the run leaves out and an earlier
// install wired.
func (in *Install) agentOffSteps() []*Step {
	var out []*Step
	for _, a := range in.S.agentsOff() {
		out = append(out, in.offStep(a))
	}
	return out
}

// ---- the kit's hooks, for every agent ----

// kitHook is a hook of the kit: the part it belongs to, the executor's hook
// it runs, with the script forms an update replaces, and what that hook is —
// the events, the matcher, the timeout — as the executor's table has it.
type kitHook struct {
	Part string
	// Hook is the executor's hook the entry runs, aacpanel-exec hook <Hook>;
	// empty only for a retired hook, whose entry is removed.
	Hook string
	// Script is only a migration recognizer. Its path within the clone
	// tells the python forms of the entry — test -f <clone>/<script> &&
	// python3 <clone>/<script>,
	// with the state directory before python3 or without, and the bare
	// python3 <clone>/<script> of a hand — from any clone.
	Script string
	hook.Spec
}

// kitHooks are the hooks of the kit, in the order the wiring writes them.
var kitHooks = []kitHook{
	kitOf("relay", "ask-hook", "agent/ask-hook.py"),
	kitOf("relay", "turn", ""),
	kitOf("copies", "artifact-copy", "deploy/claude/artifact-copy.py"),
	kitOf("nudge", "checklist-reminder", "deploy/claude/checklist-reminder.py"),
	kitOf("stamp", "prompt-stamp", "deploy/claude/prompt-stamp.py"),
	kitOf("background", "background-reminder", "deploy/claude/background-reminder.py"),
	kitOf("heavy", "heavy-gate", ""),
	kitOf("tools", "task-context", ""),
}

// kitOf is the executor's hook of the name in a part of the kit. A name the
// executor does not serve stops the installer at its start: the entry would
// run nothing and exit 0.
func kitOf(part, name, script string) kitHook {
	spec, ok := hook.Of(name)
	if !ok {
		panic("the kit runs a hook the executor does not serve: " + name)
	}
	return kitHook{Part: part, Hook: name, Script: script, Spec: spec}
}

// retiredHooks are the hooks the kit must not wire. No part of the kit puts
// them in, and the wiring takes their entries out of every file it wires,
// whatever the kit. Each is removed only from the event it stood under then:
// the same hook can still serve another event.
var retiredHooks = []kitHook{
	{Hook: "prompt-stamp", Script: "deploy/claude/prompt-stamp.py", Spec: hook.Spec{Event: "PostToolBatch"}},
	{Hook: "context-guard", Script: "deploy/claude/context-guard.py", Spec: hook.Spec{Event: "Stop"}},
	{Script: "deploy/claude/brief-waiting.py", Spec: hook.Spec{Event: "SessionStart"}},
	{Script: "deploy/claude/cost-snapshot.py", Spec: hook.Spec{Event: "Stop"}},
	{Script: "deploy/claude/cost-snapshot.py", Spec: hook.Spec{Event: "SubagentStop"}},
}

// owns tells whether the command of an entry is the hook's: it runs the
// executor's hook of the name, or the script, in any of their forms. A hook
// born in the executor has no script to be told by.
func (h kitHook) owns(command string) bool {
	return (h.Script != "" && runs(command, h.Script)) || (h.Hook != "" && runsHook(command, h.Hook))
}

// askHook is the hook of the question relay: the one hook every account
// carries, which the check after the wiring counts.
var askHook = kitHooks[0]

// Wiring is what the settings of an account are to carry: the parts of the
// kit, the clone their scripts run from, the executor their hooks run, the
// state directory.
type Wiring struct {
	Clone string
	Exec  string
	Kit   []string
	State string
}

func (w Wiring) has(part string) bool { return slices.Contains(w.Kit, part) }

// command is the command of a hook in the settings. An executor that is not there
// makes the shell exit 127, an error claude passes over, and the executor
// itself exits 0 on anything it meets.
func (w Wiring) command(h kitHook) string {
	state := ""
	if h.State && w.State != "" && w.State != DefaultStateDir {
		state = "AACP_STATE_DIR=" + shellQuote(w.State) + " "
	}
	return state + w.Exec + " " + hook.Command + " " + h.Hook
}

// runs tells whether a command runs the script: a word of it is the
// script's path, whatever clone it lies in.
func runs(command, script string) bool {
	for _, f := range strings.Fields(command) {
		if f == script || strings.HasSuffix(f, "/"+script) {
			return true
		}
	}
	return false
}

// execName is the executor's binary, wherever an install put it.
const execName = "aacpanel-exec"

// runsHook tells whether a command runs the executor's hook of the name: a
// word of it is the executor, from any directory, and the two after it are
// the hook command and the name.
func runsHook(command, name string) bool {
	f := strings.Fields(command)
	for i := 0; i+2 < len(f); i++ {
		if filepath.Base(f[i]) == execName && f[i+1] == hook.Command && f[i+2] == name {
			return true
		}
	}
	return false
}

// ---- the panel's server and hooks, as this install runs them ----

func (in *Install) wiring() Wiring {
	return Wiring{Clone: in.clone(), Exec: in.execPath(), Kit: split(in.S.valueOr("kit", "")), State: in.state()}
}

// mcpServer is the entry of a server as claude keeps it.
type mcpServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

func (a mcpServer) same(b mcpServer) bool {
	return a.Command == b.Command && slices.Equal(a.Args, b.Args) && maps.Equal(a.Env, b.Env)
}

// mcpWant is the panel's server of this install.
func (in *Install) mcpWant() mcpServer { return PanelServer(in.wiring()) }

// PanelServer is the panel's server as the wiring names it: the executor in
// its MCP mode, told the state directory when it is not the default. The
// executor wires the homes of the accounts of working contours with it, so
// they carry the server the installer gives the accounts it wires.
func PanelServer(w Wiring) mcpServer {
	env := map[string]string{}
	if w.State != "" && w.State != DefaultStateDir {
		env["AACP_STATE_DIR"] = w.State
	}
	return mcpServer{Command: w.Exec, Args: []string{"-mcp"}, Env: env}
}
