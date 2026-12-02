package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// ---- the weekly cleanup of docker, a part of the kit ----

// The cleanup is two units of the user: the service that prunes docker's
// build cache and its untagged images, and the timer that starts it once a
// week. The service reaches docker through the docker group, as the person
// does, so it needs no root.
const (
	gcService = "aacpanel-docker-gc.service"
	gcTimer   = "aacpanel-docker-gc.timer"
)

// gcPart is the cleanup: its timer while the kit holds it, taken away when
// the kit leaves it out.
type gcPart struct{}

func (gcPart) kit() Part {
	return Part{"gc", "Docker cleanup", "weekly prune of unused images — of the whole machine", GroupAsk, ""}
}

func (gcPart) wired(m Machine, f Facts, _ earlier) bool {
	_, err := m.Stat(filepath.Join(f.Account.Home, ".config", "systemd", "user", gcTimer))
	return err == nil
}

func (gcPart) asks() []string                   { return nil }
func (gcPart) questions(*Survey) []Question     { return nil }
func (gcPart) values(*Survey) [][]string        { return nil }
func (gcPart) mind(*Survey) []string            { return nil }
func (gcPart) warnings(*Survey) []string        { return nil }
func (gcPart) dotEnv(*Survey) ([]Var, []string) { return nil, nil }
func (gcPart) envKeys(*Survey) []string         { return nil }
func (gcPart) packages(*Survey) []string        { return nil }
func (gcPart) services(*Survey) []string        { return nil }
func (gcPart) containers(map[string]string) []string {
	return nil
}
func (gcPart) passkeys(*Survey) (string, string, bool) { return "", "", false }
func (gcPart) undos() map[Kind]func(*Run, Entry) error { return nil }
func (gcPart) removal(*Removal) []string               { return nil }
func (gcPart) remove(*Removal, *Run) error             { return nil }
func (gcPart) left(*Removal) []string                  { return nil }
func (gcPart) beyond(*Removal) []string                { return nil }

func (gcPart) steps(in *Install, at stage) []*Step {
	switch {
	case at != stageUnits:
		return nil
	case in.S.Has("gc"):
		return []*Step{in.gcTimerStep()}
	case in.gcThere():
		return []*Step{in.gcOffStep()}
	}
	return nil
}

func (gcPart) plan(s *Survey) []PlanRow {
	timer := filepath.Join(s.Facts.Account.Home, ".config", "systemd", "user", gcTimer)
	if s.Has("gc") {
		return []PlanRow{planLine(gcTimer+", weekly", s.tagOf(timer))}
	}
	if s.tagOf(timer) == TagThere {
		return []PlanRow{planLine(gcTimer+" taken away: the kit leaves it out", "")}
	}
	return nil
}

func (gcPart) links(in *Install, r *Run, _ map[string]string) []chainLink {
	if !in.S.Has("gc") {
		return nil
	}
	return []chainLink{in.gcLink(r)}
}

// traces are the units of the cleanup among the user's, after the
// executor's, and its timer enabled.
func (gcPart) traces(in *Install, r *Run, at stage) []trace {
	if at != stageUnits {
		return nil
	}
	var out []trace
	for _, unit := range []string{gcService, gcTimer} {
		path := filepath.Join(in.userUnitDir(), unit)
		if _, err := in.M.Stat(path); err == nil {
			out = append(out, trace{UserUnit, path, ""})
		}
	}
	if in.ask(r, "systemctl", "--user", "is-enabled", gcTimer) == "enabled" {
		out = append(out, trace{Enabled, "user " + gcTimer, ""})
	}
	return out
}

func (in *Install) gcTimerStep() *Step {
	return in.timerStep("gc-timer", "Docker cleanup timer", gcService, gcTimer, "weekly: docker builder prune, docker image prune")
}

// gcThere tells whether a unit of the cleanup is among the user's.
func (in *Install) gcThere() bool {
	for _, name := range []string{gcService, gcTimer} {
		if _, err := in.M.Stat(filepath.Join(in.userUnitDir(), name)); err == nil {
			return true
		}
	}
	return false
}

// gcLines are the lines of the manifest that stand for the cleanup: the
// timer enabled, its two units, and the directory enable made for the link
// of the timer.
func (in *Install) gcLines(r *Run) (enabled, units, dirs []Entry) {
	if r.Manifest == nil {
		return nil, nil, nil
	}
	es, _ := ReadManifest(r.Manifest.Path)
	dir := in.userUnitDir()
	for _, e := range es {
		switch {
		case e.Kind == string(Enabled) && e.Target == "user "+gcTimer:
			enabled = append(enabled, e)
		case e.Kind == string(UserUnit) && (e.Target == filepath.Join(dir, gcService) || e.Target == filepath.Join(dir, gcTimer)):
			units = append(units, e)
		case e.Kind == string(Dir) && e.Target == filepath.Join(dir, "timers.target.wants"):
			dirs = append(dirs, e)
		}
	}
	return enabled, units, dirs
}

// gcOffStep takes the cleanup away when the kit leaves it out, as hooks of
// parts left out go from claude's settings: by the undo uninstall takes it
// away with, and its lines then leave the manifest. Units of the cleanup the
// manifest does not hold are not the installer's, and stay.
func (in *Install) gcOffStep() *Step {
	return &Step{ID: "gc-timer-off", Title: "Remove the docker cleanup timer",
		Done: func(r *Run) (bool, error) {
			enabled, units, dirs := in.gcLines(r)
			return len(enabled)+len(units)+len(dirs) == 0, nil
		},
		Apply: func(r *Run) error {
			enabled, units, dirs := in.gcLines(r)
			if err := takeUnits(r, enabled, units); err != nil {
				return err
			}
			for _, e := range dirs {
				if err := undoDir(r, e); err != nil {
					return err
				}
			}
			// A directory with something else in it stays, and so does its
			// line; the rest is gone from the machine and leaves the record.
			err := r.Manifest.Drop(func(e Entry) bool {
				if slices.Contains(dirs, e) {
					_, err := os.Stat(e.Target)
					return errors.Is(err, fs.ErrNotExist)
				}
				return slices.Contains(enabled, e) || slices.Contains(units, e)
			})
			if err != nil {
				return err
			}
			r.TookAway(gcTimer)
			return nil
		},
		Verify: func(r *Run) error {
			for _, name := range []string{gcService, gcTimer} {
				path := filepath.Join(in.userUnitDir(), name)
				if r.Recorded(UserUnit, path) {
					return &Failed{Diagnosis: path + " is still on record after the cleanup was taken away"}
				}
			}
			r.Say(Pass, "the kit leaves the docker cleanup out: "+gcTimer+" and its service are gone")
			return nil
		},
		Undo: UndoKind,
	}
}

// gcLink is the weekly cleanup of docker, when the kit holds it. The panel
// works without it, so a timer that is off is a warning.
func (in *Install) gcLink(r *Run) chainLink {
	active, enabled := in.unitState(r, true, gcTimer)
	if active != "active" || enabled != "enabled" {
		return chainLink{mark: Warn, text: fmt.Sprintf("%s is %s and %s: docker's build cache grows until it runs; "+
			"systemctl --user enable --now %s", gcTimer, orNone(active), orNone(enabled), gcTimer)}
	}
	return pass("%s active and enabled", gcTimer)
}
