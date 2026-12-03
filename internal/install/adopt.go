package install

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// ---- taking over what is in place ----

// Adopted marks a line of the manifest for a thing the installer found in
// place rather than made: an install by hand, or the root part an
// administrator ran for a person without sudo. Uninstall takes such a thing
// away only where it knows it for the panel's beyond doubt — a unit by its
// name, the compose project, a hook by the tail of its path, the server by
// its name — and leaves linger it did not turn on, whatever happens.
const Adopted = "adopted"

// trace is a thing of the panel the machine may hold without the manifest
// knowing it.
type trace struct {
	kind         Kind
	target, meta string
}

// traces are the things of the panel this machine holds, found by the same
// looks the steps take before they change anything.
func (in *Install) traces(r *Run) []trace {
	var out []trace
	there := func(path string) bool { _, err := in.M.Stat(path); return err == nil }
	if there(in.state()) {
		out = append(out, trace{Dir, in.state(), ""})
	}
	if there(in.hostEnvPath()) {
		out = append(out, trace{File, in.hostEnvPath(), "data"})
	}
	for _, unit := range []string{collectorUnitPath, collectorSocketPath} {
		if there(unit) {
			out = append(out, trace{SysUnit, unit, ""})
		}
	}
	for _, unit := range []string{in.seenSocket(), in.agent()} {
		if in.ask(r, "systemctl", "is-enabled", unit) == "enabled" {
			out = append(out, trace{Enabled, "system " + unit, ""})
		}
	}
	if there(lingerPath(in.user())) {
		out = append(out, trace{Linger, in.user(), ""})
	}
	if there(in.execPath()) {
		out = append(out, trace{File, in.execPath(), ""})
	}
	if unit := filepath.Join(in.userUnitDir(), execService); there(unit) {
		out = append(out, trace{UserUnit, unit, ""})
	}
	if in.ask(r, "systemctl", "--user", "is-enabled", execService) == "enabled" {
		out = append(out, trace{Enabled, "user " + execService, ""})
	}
	out = append(out, in.partTraces(r, stageUnits)...)
	if there(in.dotEnvPath()) {
		out = append(out, trace{File, in.dotEnvPath(), "data"})
	}
	if in.ask(r, in.docker("ps", "-aq", "--filter", "label=com.docker.compose.project="+Project)...) != "" {
		out = append(out, trace{Compose, Project, "project"})
	}
	if _, err := r.Exec(Cmd{Argv: in.docker("volume", "inspect", DBVolume), Quiet: true, Limit: time.Minute}); err == nil {
		out = append(out, trace{Volume, DBVolume, "data"})
	}
	out = append(out, in.partTraces(r, stageStack)...)
	for _, a := range in.S.inRun() {
		out = append(out, a.traces(in)...)
	}
	return out
}

func (in *Install) userUnitDir() string {
	return filepath.Join(in.home(), ".config", "systemd", "user")
}

func lingerPath(user string) string { return "/var/lib/systemd/linger/" + user }

// unowned are the traces the manifest does not hold.
func (in *Install) unowned(r *Run) []trace {
	var out []trace
	for _, t := range in.traces(r) {
		if !r.Recorded(t.kind, t.target) {
			out = append(out, t)
		}
	}
	return out
}

// adoptStep takes over what is in place and the manifest does not hold:
// an install by hand, or a root part an administrator ran. Nothing on the
// machine changes; the manifest learns of each thing, marked adopted, before
// a step after it changes it — and so records no line of its own for it.
func (in *Install) adoptStep() *Step {
	return &Step{ID: "adopt", Title: "Take over what is in place",
		Done: func(r *Run) (bool, error) { return len(in.unowned(r)) == 0, nil },
		Apply: func(r *Run) error {
			found := in.unowned(r)
			var names []string
			for _, t := range found {
				if err := r.Adopt(t.kind, t.target, t.meta); err != nil {
					return err
				}
				names = append(names, in.short(t.target))
			}
			r.Say(Pass, fmt.Sprintf("%s taken into the manifest as found: %s", count(len(found), "thing"), strings.Join(names, " · ")))
			if slicesHasKind(found, Linger) {
				r.Say(Note, "linger was on before the installer: uninstall leaves it on")
			}
			return nil
		},
		Undo: UndoKind,
	}
}

func slicesHasKind(ts []trace, k Kind) bool {
	for _, t := range ts {
		if t.kind == k {
			return true
		}
	}
	return false
}
