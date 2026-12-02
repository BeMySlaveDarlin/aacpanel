package install

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"aacpanel/internal/hook"
)

// ---- the agents ----

// agent is a program whose sessions the panel runs, as the installer knows
// it: where the check finds it, what a run asks of it, the steps that put
// it and the panel into its homes, and what the plan, the check and the
// removal say of it. claude and codex are two of them; another is one more
// value in agents, and the code that walks agents names none of them.
type agent interface {
	// inspect looks for the agent's program in the check of the machine.
	inspect(c *checker)
	// prerequisite is the question of a program the check found missing,
	// when that program is the agent itself.
	prerequisite(s *Survey, m Missing) (Question, bool)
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
	// undos are the undos of the kinds of the lines its steps record.
	undos() map[Kind]func(*Run, Entry) error
	// removal names, for the plan of uninstall, what unwire takes out of
	// its homes; tidy runs after every agent's unwire.
	removal(rm *Removal) []string
	unwire(rm *Removal, r *Run) error
	tidy(rm *Removal, r *Run) error
}

// agents are the agents the installer serves, in the order of their steps
// and of their lines everywhere.
var agents = []agent{claudeAgent{}, codexAgent{}}

// stage is where the steps of the agents, and their lines in the plan,
// stand among the run's own.
type stage int

const (
	// stageInstall puts an agent's program on the machine: after the user's
	// manager is up, before the executor is built.
	stageInstall stage = iota
	// stageUnits are units of an agent's own, after the executor's unit.
	stageUnits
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

// agentSteps are the steps of every agent at a stage.
func (in *Install) agentSteps(at stage) []*Step {
	var out []*Step
	for _, a := range agents {
		out = append(out, a.steps(in, at)...)
	}
	return out
}

// agentPlan are the lines of the plan of every agent at a stage.
func (s *Survey) agentPlan(at stage) []PlanRow {
	var out []PlanRow
	for _, a := range agents {
		out = append(out, a.plan(s, at)...)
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

// agentPrerequisite is the question of a missing program that is an agent.
func (s *Survey) agentPrerequisite(m Missing) (Question, bool) {
	for _, a := range agents {
		if q, ok := a.prerequisite(s, m); ok {
			return q, true
		}
	}
	return Question{}, false
}

// ---- the kit's hooks, for every agent ----

// kitHook is a hook of the kit: the event and the matcher it stands under,
// and the executor's hook it runs, with the script forms an update replaces.
type kitHook struct {
	Part    string
	Event   string
	Matcher string
	// Hook is the executor's hook the entry runs, aacpanel-exec hook <Hook>;
	// empty only for a retired hook, whose entry is removed.
	Hook string
	// Script is only a migration recognizer. Its path within the clone
	// tells the python forms of the entry — test -f <clone>/<script> &&
	// python3 <clone>/<script>,
	// with the state directory before python3 or without, and the bare
	// python3 <clone>/<script> of a hand — from any clone.
	Script  string
	Args    string // after the script or the hook's name
	Timeout int    // zero writes none: claude's own applies
	// State is a hook that reads the collector's snapshot or keeps files of
	// its own in the state directory: a state directory other than the
	// default is named in its command.
	State bool
	// Codex is a hook codex runs as well, from the hooks.json of its home.
	Codex bool
}

var kitHooks = []kitHook{
	{Part: "relay", Event: "PreToolUse", Matcher: "AskUserQuestion", Hook: "ask-hook", Script: "agent/ask-hook.py", Timeout: 5, Codex: true},
	{Part: "relay", Event: "Stop", Hook: "turn", Timeout: 20},
	{Part: "copies", Event: "PostToolUse", Matcher: "Artifact", Hook: "artifact-copy", Script: "deploy/claude/artifact-copy.py", Timeout: 10},
	{Part: "nudge", Event: "Stop", Hook: "checklist-reminder", Script: "deploy/claude/checklist-reminder.py", Timeout: 20, Codex: true},
	{Part: "stamp", Event: "UserPromptSubmit", Hook: "prompt-stamp", Script: "deploy/claude/prompt-stamp.py", Timeout: 5, State: true, Codex: true},
	{Part: "background", Event: "Stop", Hook: "background-reminder", Script: "deploy/claude/background-reminder.py", Timeout: 5, State: true, Codex: true},
	{Part: "heavy", Event: "PreToolUse", Matcher: "Bash", Hook: "heavy-gate", Timeout: 5, Codex: true},
	{Part: "tools", Event: "SessionStart", Hook: "task-context", Timeout: 3, Codex: true},
}

// retiredHooks are the hooks the kit must not wire. No part of the kit puts
// them in, and the wiring takes their entries out of every file it wires,
// whatever the kit. Each is removed only from its event: the same hook can
// still serve another event.
var retiredHooks = []kitHook{
	{Event: "PostToolBatch", Hook: "prompt-stamp", Script: "deploy/claude/prompt-stamp.py"},
	{Event: "Stop", Hook: "context-guard", Script: "deploy/claude/context-guard.py"},
	{Event: "SessionStart", Script: "deploy/claude/brief-waiting.py"},
	{Event: "Stop", Script: "deploy/claude/cost-snapshot.py"},
	{Event: "SubagentStop", Script: "deploy/claude/cost-snapshot.py"},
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
	args := ""
	if h.Args != "" {
		args = " " + h.Args
	}
	return state + w.Exec + " " + hook.Command + " " + h.Hook + args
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

// mcpWant is the panel's server: the executor in its MCP mode, told the
// state directory when it is not the default.
func (in *Install) mcpWant() mcpServer {
	env := map[string]string{}
	if in.state() != DefaultStateDir {
		env["AACP_STATE_DIR"] = in.state()
	}
	return mcpServer{Command: in.execPath(), Args: []string{"-mcp"}, Env: env}
}
