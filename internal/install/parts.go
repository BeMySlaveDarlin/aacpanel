package install

import (
	"slices"
)

// ---- the parts of the kit with a household of their own ----

// part is a part of the kit with more of its own than a hook the agents
// carry: its line in the kit, the questions it asks among the ways in, the
// steps that put it on the machine and take an earlier install's off, what
// the plan, the check and uninstall say of it, and the keys of .env it
// writes. gc, tailscale, lan, domain and testdb are such parts; another is
// one more value in parts, and the code that walks parts names none of them.
// The parts that only wire a hook stand in kitHooks.
//
// A part answers for the run as it stands: whether the kit holds it, and
// what an earlier install left of it, are its own to read.
type part interface {
	// kit is its line in the question of the kit.
	kit() Part
	// wired tells whether an earlier install put it in, by what that
	// install left on the machine and in the .env.
	wired(m Machine, f Facts, e earlier) bool
	// asks are the questions it asks among the ways in, by their IDs, and
	// questions those questions as the answers so far make them.
	asks() []string
	questions(s *Survey) []Question
	// steps are its steps at a stage of the run, and plan their lines.
	steps(in *Install, at stage) []*Step
	plan(s *Survey) []PlanRow
	// values are its lines among the values of the plan, each in parts.
	values(s *Survey) [][]string
	// mind are what its answers leave undone, and warnings what the report
	// warns of once the run is over.
	mind(s *Survey) []string
	warnings(s *Survey) []string
	// dotEnv are the keys of .env its answers set and those they take back;
	// envKeys are the keys it writes, which go back to the template once
	// the kit of an earlier install loses it.
	dotEnv(s *Survey) (set []Var, drop []string)
	envKeys(s *Survey) []string
	// packages are what apt installs for it, services its services of the
	// compose file, and containers the containers the check expects of it
	// by the .env.
	packages(s *Survey) []string
	services(s *Survey) []string
	containers(env map[string]string) []string
	// passkeys is where the passkeys live when it is the way in that holds
	// them.
	passkeys(s *Survey) (host, why string, ok bool)
	// links are its links of the check's chain, read with the .env.
	links(in *Install, r *Run, env map[string]string) []chainLink
	// traces are what an install by hand left of it, at a stage.
	traces(in *Install, r *Run, at stage) []trace
	// undos are the undos of the kinds of the lines its steps record.
	undos() map[Kind]func(*Run, Entry) error
	// removal names what uninstall takes away of it with the stack, and
	// remove takes it; left is what stays on the machine, each with the
	// command that deletes it, and beyond what stays outside the machine.
	removal(rm *Removal) []string
	remove(rm *Removal, r *Run) error
	left(rm *Removal) []string
	beyond(rm *Removal) []string
}

// parts are the parts with a household of their own, in the order of the
// kit, and of their lines wherever no order of a place's own is given
// below.
var parts = []part{gcPart{}, tailscalePart{}, lanPart{}, domainPart{}, testdbPart{}}

// The places whose lines keep an order of their own: it is older than the
// list, and the run writes and says what it did before in that order. A part
// a place does not name comes after the named ones, in the order of parts.
var (
	stepOrder  = []string{"gc", "lan", "testdb", "tailscale"}
	planOrder  = []string{"testdb", "gc", "lan"}
	checkOrder = []string{"lan", "tailscale", "gc"}
	envOrder   = []string{"domain", "lan"}
)

// partsIn are the parts in the order of a place: the named first, then the
// rest in the order of parts.
func partsIn(order []string) []part {
	var out []part
	for _, id := range order {
		for _, p := range parts {
			if p.kit().ID == id {
				out = append(out, p)
			}
		}
	}
	for _, p := range parts {
		if !slices.Contains(order, p.kit().ID) {
			out = append(out, p)
		}
	}
	return out
}

// partKit are the lines of the parts in the question of the kit.
func partKit() []Part {
	var out []Part
	for _, p := range parts {
		out = append(out, p.kit())
	}
	return out
}

// partAsking tells whether a part asks the question of the name.
func partAsking(name string) bool {
	return slices.ContainsFunc(parts, func(p part) bool { return slices.Contains(p.asks(), name) })
}

// legs are the ways in besides this machine the kit holds, in the order of
// parts.
func (s *Survey) legs() []string {
	var out []string
	for _, p := range parts {
		if k := p.kit(); k.Group == GroupLegs && s.Has(k.ID) {
			out = append(out, k.ID)
		}
	}
	return out
}

// partSteps are the steps of every part at a stage.
func (in *Install) partSteps(at stage) []*Step {
	var out []*Step
	for _, p := range partsIn(stepOrder) {
		out = append(out, p.steps(in, at)...)
	}
	return out
}

// partTraces are what an install by hand left of every part, at a stage.
func (in *Install) partTraces(r *Run, at stage) []trace {
	var out []trace
	for _, p := range parts {
		out = append(out, p.traces(in, r, at)...)
	}
	return out
}

// partServices are the compose services of the parts the kit holds.
func (s *Survey) partServices() []string {
	var out []string
	for _, p := range parts {
		out = append(out, p.services(s)...)
	}
	return out
}
