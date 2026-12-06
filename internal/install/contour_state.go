package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"aacpanel/internal/sessionfile"
)

// What the panel keeps of a session by its place — its role, its checklist,
// its pin, its own messages — lies in the owner's state under a name made of
// the config directory of its account (sessionfile, mcp.Place.Clean): the
// home of an account and the old place of a home moved into a contour are
// named by shared/ of their agent, every other directory by itself. The move
// of a home renames what was kept under the old place for shared/, and a
// rollback renames it back: a session started on the account, at the old
// place or woken from sleep finds what it had, and nothing waits under a name
// nobody reads until the sweep takes it.

// placedKinds are the directories of the owner's state whose files are named
// by the place of a session.
var placedKinds = []string{"roles", "checklists", "pins", "intents"}

// placedWhere are the fields a file of a session names its place by beside
// the config directory, in the order its name is looked for: the repository,
// and the directory a checklist kept by it.
var placedWhere = []string{"repo", "dir"}

// placedFile is a file kept by the place of a session that a new config
// directory renames: where it lies, the name the new key gives it, and what
// it holds then.
type placedFile struct {
	path, to string
	body     []byte
}

func (in *Install) placedDirs() []string {
	state := in.paths().State()
	out := make([]string, 0, len(placedKinds))
	for _, kind := range placedKinds {
		out = append(out, filepath.Join(state, kind))
	}
	return out
}

// keptUnder are the files of sessions keyed by the config directory from,
// each with the name and the body to key it by. A file whose name its own
// fields do not make — a checklist of a codex thread, one filed under a
// conversation — is kept by something else and stays.
func keptUnder(dirs []string, from, to string) ([]placedFile, error) {
	var out []placedFile
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			path := filepath.Join(dir, e.Name())
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			if name, body, ok := rekeyed(raw, e.Name(), from, to); ok {
				out = append(out, placedFile{path: path, to: filepath.Join(dir, name), body: body})
			}
		}
	}
	return out, nil
}

// rekeyed is a file of a session keyed by from as it is keyed by to: its new
// name and its body with the config directory to.
func rekeyed(raw []byte, name, from, to string) (string, []byte, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return "", nil, false
	}
	text := func(key string) string {
		var s string
		_ = json.Unmarshal(fields[key], &s)
		return s
	}
	if text("configDir") != from {
		return "", nil, false
	}
	for _, field := range placedWhere {
		where := text(field)
		if where == "" || sessionfile.Name(from, where, text("name")) != name {
			continue
		}
		fields["configDir"], _ = json.Marshal(to)
		body, err := json.Marshal(fields)
		if err != nil {
			return "", nil, false
		}
		return sessionfile.Name(to, where, text("name")), body, true
	}
	return "", nil, false
}

// move renames the file for its new key. The file keeps its age, by which
// the sweep of checklists goes; of two files of one session the newer stays.
func (f placedFile) move() error {
	st, err := os.Stat(f.path)
	if err != nil {
		return err
	}
	if was, err := os.Stat(f.to); err == nil && !was.ModTime().Before(st.ModTime()) {
		return os.Remove(f.path)
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".rekey-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(f.body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(st.Mode().Perm()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chtimes(tmp.Name(), st.ModTime(), st.ModTime()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), f.to); err != nil {
		return err
	}
	return os.Remove(f.path)
}

// rekeyState renames the files of the sessions kept under from for to, and
// says what it did.
func (in *Install) rekeyState(r *Run, from, to string) error {
	files, err := keptUnder(in.placedDirs(), from, to)
	if err != nil {
		return fmt.Errorf("the files the panel keeps of the sessions of %s were not read: %w", from, err)
	}
	for _, f := range files {
		if err := f.move(); err != nil {
			return fmt.Errorf("%s was not renamed for %s: %w", f.path, to, err)
		}
	}
	if len(files) == 0 {
		r.Say(Pass, "the panel keeps no file of the sessions of "+in.short(from)+": nothing to rename")
		return nil
	}
	r.Say(Pass, fmt.Sprintf("%s of the sessions of %s renamed for %s", keptFiles(len(files)), in.short(from), in.short(to)))
	r.Change("the files the panel keeps of the sessions of " + from + " renamed for " + to)
	return nil
}

func keptFiles(n int) string {
	if n == 1 {
		return "1 file the panel keeps — role, checklist, pin, messages —"
	}
	return fmt.Sprintf("%d files the panel keeps — roles, checklists, pins, messages —", n)
}

// contourStateStep renames what the panel keeps of the sessions of the home
// for shared/, once the home is there: until then a session started at the
// old place keys it by the old place still.
func (in *Install) contourStateStep(c *contourMove) *Step {
	return &Step{ID: c.id(), Title: "What the panel keeps of the sessions",
		Done: func(*Run) (bool, error) {
			files, err := keptUnder(in.placedDirs(), c.Old, c.Of.Shared())
			return err == nil && len(files) == 0, err
		},
		Apply: func(r *Run) error { return in.rekeyState(r, c.Old, c.Of.Shared()) }}
}

// contourStateBack renames it back for the old place, where the home is again.
func (in *Install) contourStateBack(c *contourMove) *Step {
	return &Step{ID: c.id(), Title: "What the panel keeps of the sessions",
		Apply: func(r *Run) error { return in.rekeyState(r, c.Of.Shared(), c.Old) }}
}

// sayStatePlan says what the move renames of what the panel keeps of the
// sessions of the home.
func (in *Install) sayStatePlan(r *Run, c *contourMove) {
	files, err := keptUnder(in.placedDirs(), c.Old, c.Of.Shared())
	switch {
	case err != nil:
		r.Say(Warn, "the files the panel keeps of the sessions of "+in.short(c.Old)+" are not read: "+err.Error())
	case len(files) == 0:
		r.Say(Note, "the panel keeps no file of the sessions of "+in.short(c.Old)+": nothing to rename")
	default:
		r.Say(Note, keptFiles(len(files))+" of the sessions of "+in.short(c.Old)+" renamed for "+in.short(c.Of.Shared())+
			": the sessions of the account and of the old place find them there")
	}
}
