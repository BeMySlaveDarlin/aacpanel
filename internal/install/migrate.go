package install

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/hostcfg"
)

// The move of an install's configuration from layout 0 into the panel's
// root, and back. Each piece goes by rename and leaves a link at its old
// place, so whatever still reads the old path reads the new file; each file
// whose reference is rewritten is copied aside first; the marker comes
// last, once everything it points at is in place. A rollback walks that
// record back while the links are there, and finish takes the links away
// and closes the rollback.

// MigrateActions are the actions of ./install.sh migrate, in the order a
// person takes them.
var MigrateActions = []string{"plan", "apply", "verify", "rollback", "finish"}

// migrateStep prefixes every step of a move: rollback forgets their lines.
const migrateStep = "migrate"

// migrateBackups keeps the copies of rewritten files apart from the
// install's own: a copy there is what the file was before the install.
const migrateBackups = "migrate"

// rename is a variable so a test can play a rename across file systems.
var rename = os.Rename

// migrateRecord is what the manifest holds of a move.
type migrateRecord struct {
	moved, rewrote, dirs []Entry
	finished             bool
}

func (in *Install) migrateRecord() migrateRecord {
	var rec migrateRecord
	es, _ := ReadManifest(filepath.Join(in.f().InstallDir, ManifestName))
	for _, e := range es {
		switch {
		case e.Kind == string(Migration) && e.Target == "finished":
			rec.finished = true
		case !strings.HasPrefix(e.Step, migrateStep):
		case e.Kind == string(Relocated):
			rec.moved = append(rec.moved, e)
		case e.Kind == string(Rewrote):
			rec.rewrote = append(rec.rewrote, e)
		case e.Kind == string(Dir):
			rec.dirs = append(rec.dirs, e)
		}
	}
	return rec
}

func (in *Install) layoutAt(v int) panelLayout { return in.f().layoutAt(v, in.M.Env, in.state()) }

// migrateSkip says why a piece stays where it is, or nothing when it moves.
// Only what lies at the place of layout 0 is the panel's to move: a lego
// directory of the person's own choosing stays, and so does all that names it.
func (in *Install) migrateSkip(m layoutMove) string {
	if m.Thing == thingLego {
		if own := in.legoState(); own != "" && own != m.From && own != m.To {
			return "lego keeps its own directory " + in.short(own) + ": it stays, and what names it is left as it is"
		}
	}
	// The layout makes the directory of every piece, so a run of the
	// installer on the new layout leaves an empty one where nothing came:
	// lego's on a machine without TLS.
	if !there(m.From) && emptyOrNone(m.To) {
		return "not on this machine: nothing to move"
	}
	return ""
}

// emptyOrNone tells whether nothing is at p, or an empty directory.
func emptyOrNone(p string) bool {
	st, err := os.Lstat(p)
	if err != nil {
		return true
	}
	if !st.IsDir() {
		return false
	}
	entries, err := os.ReadDir(p)
	return err == nil && len(entries) == 0
}

// legoState is the directory the TLS answers give lego, wherever they are.
func (in *Install) legoState() string {
	for _, v := range []int{0, 1} {
		raw, err := in.M.ReadFile(in.layoutAt(v).thing(thingTLS).Path)
		var c lanTLS
		if err == nil && json.Unmarshal(raw, &c) == nil {
			return c.State
		}
	}
	return ""
}

func there(p string) bool { _, err := os.Lstat(p); return err == nil }

// linked tells whether old is a link to the new place.
func linked(old, to string) bool {
	dest, err := os.Readlink(old)
	return err == nil && dest == to
}

// refFile is the file a reference lives in.
func (in *Install) refFile(c refChange, to panelLayout) string {
	switch c.Kind {
	case refEnvKey:
		return in.dotEnvPath()
	case refField:
		return to.thing(c.Target).Path
	}
	if c.Target == filepath.Base(collectorUnitPath) {
		return collectorUnitPath
	}
	return filepath.Join(in.userUnitDir(), c.Target)
}

// readRef is the value a reference holds in its file now; an absent key of
// the .env reads empty, as the layout writes it.
func readRef(read func(string) ([]byte, error), c refChange, file string) (string, error) {
	raw, err := read(file)
	if err != nil {
		return "", err
	}
	switch c.Kind {
	case refEnvKey:
		return hostcfg.Parse(raw)[c.Key], nil
	case refField:
		var t lanTLS
		if c.Key != "state" || json.Unmarshal(raw, &t) != nil {
			return "", fmt.Errorf("%s holds no field %s", file, c.Key)
		}
		return t.State, nil
	case refArg:
		for _, l := range strings.Split(string(raw), "\n") {
			if rest, ok := strings.CutPrefix(l, "ExecStart="); ok {
				words := strings.Fields(rest)
				if i := slices.Index(words, c.Key); i >= 0 && i+1 < len(words) {
					return words[i+1], nil
				}
			}
		}
	default:
		for _, l := range strings.Split(string(raw), "\n") {
			if v, ok := strings.CutPrefix(l, c.Key+"="); ok {
				return v, nil
			}
		}
	}
	return "", fmt.Errorf("%s names no %s", file, c.Key)
}

// writeRef points a reference at its new value and leaves the rest of the
// file as it was.
func writeRef(c refChange, file string) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	st, err := os.Stat(file)
	if err != nil {
		return err
	}
	if raw, err = rewriteRef(c, raw); err != nil {
		return err
	}
	return writeFile(file, raw, st.Mode().Perm())
}

// rewriteRef is writeRef on the bytes of a file.
func rewriteRef(c refChange, raw []byte) ([]byte, error) {
	switch c.Kind {
	case refEnvKey:
		raw = Edit(raw, []Var{{Key: c.Key, Value: c.To}}, nil, nil)
	case refField:
		var t lanTLS
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, err
		}
		t.State = c.To
		out, err := json.MarshalIndent(t, "", "  ")
		if err != nil {
			return nil, err
		}
		raw = append(out, '\n')
	case refArg:
		lines := strings.Split(string(raw), "\n")
		for i, l := range lines {
			if strings.HasPrefix(l, "ExecStart=") {
				lines[i] = strings.Replace(l, " "+c.Key+" "+c.From, " "+c.Key+" "+c.To, 1)
			}
		}
		raw = []byte(strings.Join(lines, "\n"))
	default:
		lines := strings.Split(string(raw), "\n")
		for i, l := range lines {
			if l == c.Key+"="+c.From {
				lines[i] = c.Key + "=" + c.To
			}
		}
		raw = []byte(strings.Join(lines, "\n"))
	}
	return raw, nil
}

// movePath moves a file or a directory tree. A rename across file systems
// fails with EXDEV: then the piece is copied with its modes beside its new
// place, renamed into it, and the source goes only after the copy is whole.
func movePath(from, to string) error {
	err := rename(from, to)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	tmp := to + ".moving"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := copyTree(from, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, to); err != nil {
		return err
	}
	return os.RemoveAll(from)
}

func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, dst)
		case d.IsDir():
			if err := os.Mkdir(dst, info.Mode().Perm()); err != nil {
				return err
			}
			return os.Chmod(dst, info.Mode().Perm())
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return writeFile(dst, raw, info.Mode().Perm())
	})
}

// migrateBackup copies a file aside before its first rewrite.
func (in *Install) migrateBackup(path string) (string, error) {
	dir := filepath.Join(in.f().InstallDir, "backups", migrateBackups)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	to := filepath.Join(dir, strings.ReplaceAll(strings.TrimPrefix(path, "/"), "/", "_")+".orig")
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	return to, writeFile(to, raw, st.Mode().Perm())
}

// foreign are the files in the old directories of the configuration that
// are not the panel's: they stay where they are. The state directory is
// left out, since everything there is the collector's.
func (in *Install) foreign(ms []layoutMove) []string {
	var dirs []string
	known := map[string]bool{}
	for _, m := range ms {
		known[m.From] = true
		if d := filepath.Dir(m.From); d != in.state() && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	var out []string
	for _, d := range dirs {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if p := filepath.Join(d, e.Name()); !known[p] {
				out = append(out, p)
			}
		}
	}
	return out
}

// errNothingToMove is a move asked of an install whose configuration has
// been in the panel's root from the start.
var errNothingToMove = errors.New("nothing to move: the configuration has been in the panel's root since the install")

// MigrateSteps are the steps of an action of ./install.sh migrate.
func (in *Install) MigrateSteps(action string) ([]*Step, error) {
	rec := in.migrateRecord()
	from, to := in.layoutAt(0), in.layoutAt(1)
	marked := to.marked(in.M)
	fresh := marked && len(rec.moved) == 0
	switch action {
	case "plan", "apply":
		if fresh || rec.finished {
			return []*Step{{ID: migrateStep + "-none", Title: "Configuration", Verify: func(r *Run) error {
				r.Say(Pass, errNothingToMove.Error())
				return nil
			}}}, nil
		}
		if action == "plan" {
			return []*Step{in.migratePlanStep(from, to)}, nil
		}
		return in.migrateApplySteps(from, to), nil
	case "verify":
		if fresh || rec.finished {
			return nil, errNothingToMove
		}
		if len(rec.moved) == 0 {
			return nil, errors.New("nothing was moved: ./install.sh migrate apply moves the configuration first")
		}
		return []*Step{in.migrateVerifyStep(from, to)}, nil
	case "rollback":
		switch {
		case rec.finished:
			return nil, errors.New("the move was finished: the old places are gone, and there is nothing to roll back to")
		case fresh:
			return nil, errNothingToMove
		case len(rec.moved) == 0:
			return nil, errors.New("nothing was moved, so nothing rolls back")
		}
		return in.migrateRollbackSteps(rec, to), nil
	case "finish":
		switch {
		case rec.finished:
			return nil, errors.New("the move is finished already")
		case fresh:
			return nil, errNothingToMove
		case len(rec.moved) == 0 || !marked:
			return nil, errors.New("the move is not done: ./install.sh migrate apply first, then migrate verify")
		}
		return []*Step{in.migrateFinishStep(rec)}, nil
	}
	return nil, fmt.Errorf("migrate takes %s, not %q", strings.Join(MigrateActions, ", "), action)
}

// migrateMoves are the moves of 0 → 1 with why each piece that stays, stays.
func (in *Install) migrateMoves(from, to panelLayout) (moving []layoutMove, staying map[string]string) {
	staying = map[string]string{}
	for _, m := range moves(from, to) {
		if why := in.migrateSkip(m); why != "" {
			staying[m.Thing] = why
			continue
		}
		moving = append(moving, m)
	}
	return moving, staying
}

func (in *Install) migratePlanStep(from, to panelLayout) *Step {
	return &Step{ID: migrateStep + "-plan", Title: "The move", Verify: func(r *Run) error {
		for _, line := range in.migratePlan(from, to) {
			r.Say(Note, line)
		}
		return nil
	}}
}

// migratePlan is what a move does, a line a piece: migrate plan says it,
// and so does the plan of a run that moves after its steps. A line that
// starts with two spaces is a reference the piece above it rewrites.
func (in *Install) migratePlan(from, to panelLayout) []string {
	moving, staying := in.migrateMoves(from, to)
	out := []string{"directories, as you: " + in.short(to.Root) + " and its configuration, private to you"}
	for _, m := range moves(from, to) {
		if why, ok := staying[m.Thing]; ok {
			out = append(out, m.Thing+": "+why)
		}
	}
	for _, m := range moving {
		out = append(out, m.Thing+": "+in.short(m.From)+" → "+in.short(m.To)+", a link left at "+in.short(m.From)+" until migrate finish")
		for _, c := range m.Refs {
			who := "as you"
			if c.Target == filepath.Base(collectorUnitPath) {
				who = "as root, one sudo"
			}
			out = append(out, "  "+in.refName(c)+" → "+keyValue(c.To)+" ("+who+")")
		}
	}
	out = append(out,
		"the layout marker "+in.short(to.Marker)+", last",
		"restarted: "+execService+", the container aacpanel (the .env mounts the new place), "+in.agent()+" (sudo)")
	for _, p := range in.foreign(moving) {
		out = append(out, "stays, not the panel's: "+in.short(p))
	}
	return out
}

func (in *Install) refName(c refChange) string {
	switch c.Kind {
	case refEnvKey:
		return ".env " + c.Key
	case refField:
		return in.short(c.Target) + " " + c.Key
	case refArg:
		return c.Target + " " + c.Key
	}
	return c.Target + " " + c.Key
}

// keyValue is the value a reference is given; empty takes the key away.
func keyValue(v string) string {
	if v == "" {
		return "(no key)"
	}
	return v
}

func (in *Install) migrateApplySteps(from, to panelLayout) []*Step {
	moving, _ := in.migrateMoves(from, to)
	// A directory that is itself a piece arrives with the move.
	var dirs []layoutDir
	for _, d := range to.Dirs {
		if !slices.ContainsFunc(moving, func(m layoutMove) bool { return m.To == d.Path }) {
			dirs = append(dirs, d)
		}
	}
	steps := []*Step{{ID: migrateStep + "-dirs", Title: "Configuration directories", Undo: UndoKind,
		Done: func(*Run) (bool, error) {
			for _, d := range dirs {
				if st, err := os.Stat(d.Path); err != nil || !st.IsDir() || st.Mode().Perm() != d.Mode {
					return false, nil
				}
			}
			return true, nil
		},
		Apply: func(r *Run) error {
			if why := in.f().rootUnfit(in.M); why != "" {
				return &Failed{Diagnosis: to.Root + " cannot hold the panel's configuration: " + why, Fix: []string{rootFix}}
			}
			for _, d := range dirs {
				if err := in.makeDirs(r, d.Path); err != nil {
					return err
				}
				if err := os.Chmod(d.Path, d.Mode); err != nil {
					return err
				}
			}
			return nil
		}}}
	for _, m := range moving {
		steps = append(steps, in.moveStep(m))
	}
	var user, root []refChange
	for _, m := range moving {
		for _, c := range m.Refs {
			if c.Target == filepath.Base(collectorUnitPath) {
				root = append(root, c)
			} else {
				user = append(user, c)
			}
		}
	}
	steps = append(steps, in.refsStep(user, to))
	for _, c := range root {
		steps = append(steps, in.collectorRefStep(c))
	}
	steps = append(steps, &Step{ID: migrateStep + "-marker", Title: "Layout marker", Undo: UndoKind,
		Done: func(*Run) (bool, error) { return to.marked(in.M), nil },
		Apply: func(r *Run) error {
			if err := in.touch(r, File, to.Marker, ""); err != nil {
				return err
			}
			return writeFile(to.Marker, []byte(fmt.Sprintf("%d\n", to.Version)), 0o600)
		}})
	return append(steps, in.migrateRestartStep(), &Step{ID: migrateStep + "-left", Title: "Left in place", Verify: func(r *Run) error {
		for _, p := range in.foreign(moving) {
			r.Say(Note, "stays, not the panel's: "+in.short(p))
		}
		r.Say(Pass, "./install.sh migrate verify checks the move; migrate finish takes the links away, migrate rollback undoes it until then")
		return nil
	}})
}

// moveStep moves one piece and leaves a link at its old place. A run that
// died between the rename and the link finds the piece moved and links it.
func (in *Install) moveStep(m layoutMove) *Step {
	return &Step{ID: migrateStep + "-" + m.Thing, Title: "Move " + m.Thing, Undo: UndoKind,
		Done: func(*Run) (bool, error) { return there(m.To) && linked(m.From, m.To), nil },
		Apply: func(r *Run) error {
			if err := r.Once(Relocated, m.To, "from="+m.From); err != nil {
				return err
			}
			if !linked(m.From, m.To) && there(m.From) {
				if there(m.To) {
					return &Failed{Diagnosis: "both " + m.From + " and " + m.To + " are there",
						Fix: []string{"Keep the one that is the panel's and move the other away, then ./install.sh migrate apply again."}}
				}
				if err := movePath(m.From, m.To); err != nil {
					return fmt.Errorf("%s did not move to %s: %w", m.From, m.To, err)
				}
			}
			if !linked(m.From, m.To) {
				if err := os.Symlink(m.To, m.From); err != nil {
					return err
				}
			}
			r.Say(Pass, in.short(m.From)+" → "+in.short(m.To)+", linked from its old place")
			return nil
		}}
}

// refsStep points what names a moved piece at its new place, the person's
// files only. A reference that names neither place is somebody else's and
// stays.
func (in *Install) refsStep(cs []refChange, to panelLayout) *Step {
	pending := func() (out []refChange) {
		for _, c := range cs {
			if v, err := readRef(in.M.ReadFile, c, in.refFile(c, to)); err == nil && v == c.From {
				out = append(out, c)
			}
		}
		return out
	}
	return &Step{ID: migrateStep + "-refs", Title: "What names the configuration", Undo: UndoKind,
		Done: func(*Run) (bool, error) { return len(pending()) == 0, nil },
		Apply: func(r *Run) error {
			for _, c := range cs {
				file := in.refFile(c, to)
				v, err := readRef(in.M.ReadFile, c, file)
				switch {
				case err != nil:
					r.Say(Note, in.refName(c)+": "+err.Error())
					continue
				case v == c.To:
					continue
				case v != c.From:
					r.Say(Note, in.refName(c)+" names "+v+", not the old place: it stays as it is")
					continue
				}
				if !r.Recorded(Rewrote, file) {
					orig, err := in.migrateBackup(file)
					if err != nil {
						return err
					}
					if err := r.Record(Rewrote, file, "orig="+orig); err != nil {
						return err
					}
				}
				if err := writeRef(c, file); err != nil {
					return err
				}
				r.Say(Pass, in.refName(c)+" → "+keyValue(c.To))
			}
			return nil
		}}
}

// collectorRefStep points the collector's system unit at the moved host
// description, through root.sh as the install does.
func (in *Install) collectorRefStep(c refChange) *Step {
	host := strings.TrimPrefix(c.To, "-")
	return &Step{ID: migrateStep + "-root", Title: "Root part", Undo: UndoKind,
		Done: func(*Run) (bool, error) {
			v, err := readRef(in.M.ReadFile, c, collectorUnitPath)
			return err == nil && v == c.To, nil
		},
		Apply: func(r *Run) error {
			return r.AsRoot("Root command", "Points the collector's unit at "+host+". Nothing else runs as root.",
				"apply", "--user", in.user(), "--state", in.state(), "--host-env", host)
		}}
}

// migrateRestartStep restarts what reads the configuration, in the order of
// an update: the executor, the container with its mounts, the collector.
func (in *Install) migrateRestartStep() *Step {
	return &Step{ID: migrateStep + "-restart", Title: "Restarts", Undo: UndoKind, Apply: func(r *Run) error {
		if err := userctl(r, "daemon-reload"); err != nil {
			return fail("systemctl --user daemon-reload fails", err)
		}
		if _, err := r.Exec(Cmd{Argv: []string{"systemctl", "--user", "restart", execService}, Limit: time.Minute}); err != nil {
			return in.execDiagnosis(r, err)
		}
		if err := in.composeUp(r); err != nil {
			return err
		}
		return r.AsRoot("Root command", "Restarts the collector, which reads the host description: "+in.agent()+".",
			"restart-agent", "--user", in.user())
	}}
}

func (in *Install) migrateVerifyStep(from, to panelLayout) *Step {
	return &Step{ID: migrateStep + "-verify", Title: "The move", Verify: func(r *Run) error {
		bad := 0
		say := func(ok bool, text string) {
			if ok {
				r.Say(Pass, text)
			} else {
				bad++
				r.Say(Stop, text)
			}
		}
		moving, staying := in.migrateMoves(from, to)
		for name, why := range staying {
			r.Say(Note, name+": "+why)
		}
		for _, m := range moving {
			st, err := os.Lstat(m.To)
			say(err == nil && st.Mode()&fs.ModeSymlink == 0, m.Thing+": "+in.short(m.To)+" is there")
			say(linked(m.From, m.To), m.Thing+": "+in.short(m.From)+" links to it")
			for _, c := range m.Refs {
				v, err := readRef(in.M.ReadFile, c, in.refFile(c, to))
				switch {
				case err != nil:
					r.Say(Note, in.refName(c)+": "+err.Error())
				case v == c.To:
					say(true, in.refName(c)+" names the new place")
				case v == c.From:
					say(false, in.refName(c)+" still names the old place")
				default:
					r.Say(Note, in.refName(c)+" names "+v+": not the panel's, left as it is")
				}
			}
		}
		say(to.marked(in.M), "the layout marker "+in.short(to.Marker))
		host := to.thing(thingHost).Path
		for _, u := range []struct {
			argv []string
			name string
		}{{[]string{"systemctl", "--user", "show", "-p", "EnvironmentFiles", execService}, execService},
			{[]string{"systemctl", "show", "-p", "EnvironmentFiles", in.agent()}, in.agent()}} {
			out, err := r.Exec(Cmd{Argv: u.argv, Limit: 30 * time.Second})
			say(err == nil && strings.Contains(out, host), u.name+" reads "+in.short(host))
		}
		out, err := r.Exec(Cmd{Argv: in.docker("inspect", "-f", "{{range .Mounts}}{{.Destination}}={{.Source}} {{end}}", "aacpanel"), Limit: 30 * time.Second})
		say(err == nil && slices.Contains(strings.Fields(out), "/host-config="+filepath.Dir(host)), "the container aacpanel mounts "+in.short(filepath.Dir(host)))
		if bad > 0 {
			return &Failed{Diagnosis: unheld(bad),
				Fix: []string{"./install.sh migrate apply finishes a move that stopped; ./install.sh migrate rollback puts everything back."}}
		}
		return nil
	}}
}

// unheld is the end of a verify of a move whose checks did not all hold.
func unheld(n int) string {
	return fmt.Sprintf("%s of the move %s not hold", count(n, "check"), map[bool]string{true: "does", false: "do"}[n == 1])
}

// migrateRollbackSteps undo a move while its links are there: refuse before
// any change while claude or codex working contours or moved homes remain in
// the root, then take the accounts of agy out while the panel still reads it,
// remove the marker so nothing is sent to the root any more, restore what
// names the pieces, move the pieces back, remove empty contour directories
// and the layout directories, and drop the record.
func (in *Install) migrateRollbackSteps(rec migrateRecord, to panelLayout) []*Step {
	host := to.thing(thingHost).Path
	var steps []*Step
	if len(in.movedContours()) > 0 || len(claudeCodexContours(to.Root)) > 0 {
		steps = append(steps, in.migrateBeforeBackStep(to.Root))
	}
	if len(agyHomes(to.Root)) > 0 {
		steps = append(steps, in.agyBackStep(to.Root))
	}
	steps = append(steps, &Step{ID: migrateStep + "-unmark", Title: "Layout marker", Undo: UndoKind,
		Done:  func(*Run) (bool, error) { return !there(to.Marker), nil },
		Apply: func(*Run) error { return removeIfThere(to.Marker) }})
	c := to.ref(refDirective, filepath.Base(collectorUnitPath), "EnvironmentFile")
	steps = append(steps, &Step{ID: migrateStep + "-root-back", Title: "Root part", Undo: UndoKind,
		Done: func(*Run) (bool, error) {
			v, err := readRef(in.M.ReadFile, refChange{Kind: c.Kind, Target: c.Target, Key: c.Key}, collectorUnitPath)
			return err != nil || v != c.Value, nil
		},
		Apply: func(r *Run) error {
			return r.AsRoot("Root command", "Points the collector's unit back at the state directory. Nothing else runs as root.",
				"apply", "--user", in.user(), "--state", in.state())
		}})
	steps = append(steps, &Step{ID: migrateStep + "-refs-back", Title: "What names the configuration", Undo: UndoKind,
		Apply: func(r *Run) error {
			for i := len(rec.rewrote) - 1; i >= 0; i-- {
				e := rec.rewrote[i]
				refs := in.movedRefs(rec, to, e.Target)
				since, err := changedSince(e, refs)
				if err != nil {
					return err
				}
				if !since {
					if err := undoRewrote(r, e); err != nil {
						return err
					}
					r.Say(Pass, in.short(e.Target)+" as it was")
					continue
				}
				// An update since the move wrote the file again, for the
				// panel of now: its copy of before the move would take
				// that back. What the move pointed at the new places goes
				// back, the rest of the file stays.
				for j := len(refs) - 1; j >= 0; j-- {
					c := refs[j]
					if v, err := readRef(os.ReadFile, c, e.Target); err != nil || v != c.To {
						continue
					}
					if err := writeRef(refChange{Kind: c.Kind, Target: c.Target, Key: c.Key, From: c.To, To: c.From}, e.Target); err != nil {
						return err
					}
				}
				r.Say(Pass, in.short(e.Target)+" names the old places again, and keeps what changed in it since the move")
			}
			return nil
		}})
	for i := len(rec.moved) - 1; i >= 0; i-- {
		e := rec.moved[i]
		steps = append(steps, &Step{ID: migrateStep + "-back", Title: "Move back " + in.short(metaValue(e.Meta, "from")), Undo: UndoKind,
			Apply: func(r *Run) error { return undoMoved(r, e) }})
	}
	return append(steps, &Step{ID: migrateStep + "-forget", Title: "The record of the move", Undo: UndoKind,
		Apply: func(r *Run) error {
			if err := cleanEmptyContours(to.Root); err != nil {
				return err
			}
			for i := len(rec.dirs) - 1; i >= 0; i-- {
				if err := undoDir(r, rec.dirs[i]); err != nil {
					return err
				}
			}
			if err := r.Manifest.Drop(func(e Entry) bool { return strings.HasPrefix(e.Step, migrateStep) }); err != nil {
				return err
			}
			if err := os.RemoveAll(filepath.Join(in.f().InstallDir, "backups", migrateBackups)); err != nil {
				return err
			}
			r.Say(Pass, "the configuration is where it was, "+in.short(filepath.Dir(host))+" no more")
			return nil
		}}, in.migrateRestartStep())
}

// migrateFinishStep takes the links away and closes the rollback: the
// copies of the rewritten files and the record of the moves go with them.
func (in *Install) migrateFinishStep(rec migrateRecord) *Step {
	return &Step{ID: migrateStep + "-finish", Title: "Links of the old places", Undo: UndoKind, Apply: func(r *Run) error {
		for _, e := range rec.moved {
			old := metaValue(e.Meta, "from")
			if !linked(old, e.Target) {
				r.Say(Note, in.short(old)+" is not the link the move left: it stays")
				continue
			}
			if err := os.Remove(old); err != nil {
				return err
			}
			r.Say(Pass, in.short(old)+" removed")
		}
		if err := r.Manifest.Drop(func(e Entry) bool {
			return strings.HasPrefix(e.Step, migrateStep) && (e.Kind == string(Relocated) || e.Kind == string(Rewrote))
		}); err != nil {
			return err
		}
		if err := os.RemoveAll(filepath.Join(in.f().InstallDir, "backups", migrateBackups)); err != nil {
			return err
		}
		return r.Record(Migration, "finished", "")
	}}
}

// undoMoved puts a moved piece back at its old place: the link goes, and
// the piece is moved back unless the old place holds something else.
func undoMoved(r *Run, e Entry) error {
	old := metaValue(e.Meta, "from")
	if linked(old, e.Target) {
		if err := os.Remove(old); err != nil {
			return err
		}
	}
	switch {
	case !there(e.Target):
		return nil
	case there(old):
		r.Say(Warn, old+" is there again: "+e.Target+" stays where it is")
		return nil
	}
	if err := movePath(e.Target, old); err != nil {
		return fmt.Errorf("%s did not move back to %s: %w", e.Target, old, err)
	}
	r.Say(Pass, e.Target+" back at "+old)
	return nil
}

// movedRefs are the references of the person's files in file that the move
// recorded in rec pointed at the new places, in the order it rewrote them.
func (in *Install) movedRefs(rec migrateRecord, to panelLayout, file string) []refChange {
	var out []refChange
	for _, m := range moves(in.layoutAt(0), to) {
		if !slices.ContainsFunc(rec.moved, func(e Entry) bool { return e.Target == m.To }) {
			continue
		}
		for _, c := range m.Refs {
			if c.Target != filepath.Base(collectorUnitPath) && in.refFile(c, to) == file {
				out = append(out, c)
			}
		}
	}
	return out
}

// changedSince tells whether a file the move rewrote holds anything but what
// the move wrote: its copy of before the move with the references refs
// pointed at the new places.
func changedSince(e Entry, refs []refChange) (bool, error) {
	orig := metaValue(e.Meta, "orig")
	if orig == "absent" {
		return false, nil
	}
	want, err := os.ReadFile(orig)
	if err != nil {
		return false, fmt.Errorf("the copy of %s is gone: %w", e.Target, err)
	}
	for _, c := range refs {
		at := func(string) ([]byte, error) { return want, nil }
		if v, err := readRef(at, c, e.Target); err != nil || v != c.From {
			continue
		}
		if want, err = rewriteRef(c, want); err != nil {
			return false, err
		}
	}
	have, err := os.ReadFile(e.Target)
	if err != nil {
		return false, err
	}
	return !bytes.Equal(have, want), nil
}

type movedContour struct{ old, contour, agent, account string }

// movedContours are the homes contour apply recorded moving into the root,
// ordered by contour, agent and old path.
func (in *Install) movedContours() []movedContour {
	var out []movedContour
	for _, e := range in.manifest() {
		if e.Kind != string(ContourMoved) {
			continue
		}
		contour, _ := url.PathUnescape(metaValue(e.Meta, "contour"))
		account, _ := url.PathUnescape(metaValue(e.Meta, "account"))
		out = append(out, movedContour{
			old:     e.Target,
			contour: contour,
			agent:   metaValue(e.Meta, "agent"),
			account: account,
		})
	}
	slices.SortFunc(out, func(a, b movedContour) int {
		return cmp.Or(cmp.Compare(a.contour, b.contour), cmp.Compare(a.agent, b.agent), cmp.Compare(a.old, b.old))
	})
	return out
}

type contourDisk struct {
	contour, agent, dir string
	accounts            []string
}

// claudeCodexContours lists non-empty claude and codex directories under
// contours/ of root. agy is left out: agyBackStep handles it separately.
func claudeCodexContours(root string) []contourDisk {
	if root == "" {
		return nil
	}
	held, err := os.ReadDir(filepath.Join(root, contourhome.Dir))
	if err != nil {
		return nil
	}
	var out []contourDisk
	for _, c := range held {
		if !c.IsDir() || contourhome.Name(c.Name()) != nil {
			continue
		}
		for _, agent := range []string{"claude", "codex"} {
			a, err := contourhome.Of(root, c.Name(), agent)
			if err != nil {
				continue
			}
			if st, err := os.Lstat(a.Dir); err != nil || !st.IsDir() || emptyOrNone(a.Dir) {
				continue
			}
			var accounts []string
			entries, _ := os.ReadDir(filepath.Join(a.Dir, "accounts"))
			for _, e := range entries {
				if e.IsDir() && contourhome.Name(e.Name()) == nil {
					accounts = append(accounts, e.Name())
				}
			}
			out = append(out, contourDisk{contour: c.Name(), agent: agent, dir: a.Dir, accounts: accounts})
		}
	}
	return out
}

// cleanEmptyContours removes empty claude, codex, contour and contours/
// directories left after moving contours out of root. Non-empty directories,
// such as an agy account kept by the panel, stay untouched.
func cleanEmptyContours(root string) error {
	base := filepath.Join(root, contourhome.Dir)
	held, err := os.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, c := range held {
		if !c.IsDir() || contourhome.Name(c.Name()) != nil {
			continue
		}
		cdir := filepath.Join(base, c.Name())
		if err := removeEmpty(filepath.Join(cdir, "claude"), filepath.Join(cdir, "codex"), cdir); err != nil {
			return err
		}
	}
	return removeEmpty(base)
}

func accountWord(names []string) string {
	if len(names) == 1 {
		return "account " + names[0]
	}
	return "accounts " + strings.Join(names, ", ")
}

func (in *Install) asidePath(root, contour, agent string) (base, dst string) {
	base = filepath.Join(in.home(), "aacpanel-contours-aside")
	if withinRoot(root, base) {
		base = root + "-contours-aside"
	}
	return base, filepath.Join(base, contour+"-"+agent)
}

func (in *Install) migrateBeforeBackStep(root string) *Step {
	return &Step{ID: migrateStep + "-before-back", Title: "Before the move back",
		Apply: func(r *Run) error { return in.migrateBeforeBack(r, root) }}
}

// migrateBeforeBack refuses rollback before any change while moved homes or
// claude/codex working contours remain in the root, collecting all obstacles
// from the manifest and disk without touching the panel.
func (in *Install) migrateBeforeBack(r *Run, root string) error {
	moved := in.movedContours()
	disks := claudeCodexContours(root)
	if len(moved) == 0 && len(disks) == 0 {
		return nil
	}
	var rollbackFix, deleteFix, moveFix []string
	for _, m := range moved {
		r.Say(Stop, fmt.Sprintf("contour %s, %s, account %s: moved from %s",
			m.contour, m.agent, m.account, in.short(m.old)))
		rollbackFix = append(rollbackFix, fmt.Sprintf("Roll back contour %s (%s, account %s): ./install.sh contour rollback %s",
			m.contour, m.agent, m.account, in.short(m.old)))
	}
	for _, d := range disks {
		if slices.ContainsFunc(moved, func(m movedContour) bool { return m.contour == d.contour && m.agent == d.agent }) {
			continue
		}
		if len(d.accounts) > 0 {
			r.Say(Stop, fmt.Sprintf("contour %s, %s, %s: %s",
				d.contour, d.agent, accountWord(d.accounts), in.short(d.dir)))
			deleteFix = append(deleteFix, fmt.Sprintf("On the panel's Accounts screen, delete %s of %s in contour %s if still listed.",
				accountWord(d.accounts), d.agent, d.contour))
		} else {
			r.Say(Stop, fmt.Sprintf("contour %s, %s: %s", d.contour, d.agent, in.short(d.dir)))
		}
		base, dst := in.asidePath(root, d.contour, d.agent)
		moveFix = append(moveFix, fmt.Sprintf("Move %s out of %s: mkdir -p %s && mv %s %s",
			in.short(d.dir), in.short(root), shellQuote(base), shellQuote(d.dir), shellQuote(dst)))
	}
	fix := slices.Concat(rollbackFix, deleteFix)
	if len(moveFix) > 0 {
		fix = append(fix, "In each directory below, shared/ holds conversation history and transcripts; after the move, absolute links in accounts/<account> will dangle while the data stays intact in shared/:")
		fix = append(fix, moveFix...)
	}
	fix = append(fix, "Then run ./install.sh migrate rollback again.")
	return &Failed{
		Diagnosis: "migrate rollback stopped: claude or codex contours remain in " + in.short(root),
		Fix:       fix,
	}
}

// undoRewrote gives a rewritten file back byte for byte; one that was not
// there before goes.
func undoRewrote(_ *Run, e Entry) error {
	orig := metaValue(e.Meta, "orig")
	if orig == "absent" {
		return removeIfThere(e.Target)
	}
	raw, err := os.ReadFile(orig)
	if err != nil {
		return fmt.Errorf("the copy of %s is gone: %w", e.Target, err)
	}
	st, err := os.Stat(orig)
	if err != nil {
		return err
	}
	return writeFile(e.Target, raw, st.Mode().Perm())
}
