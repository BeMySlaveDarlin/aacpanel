// Package historymove moves only Claude data owned by a project's slug or
// conversation IDs. The source is kept outside the archive until the map commits.
package historymove

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/contourhome"
)

const shelf = ".aacpanel-project-moves"

var sessionID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Slug is Claude's lossy encoding of a project directory.
func Slug(path string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, path)
}

type entry struct {
	Path     string
	Mode     fs.FileMode
	Hash     [32]byte
	Existing bool
	created  bool
	half     bool
}

// Move is a recoverable transfer. Paths in Entries and Roots are relative to
// the two directories of the history, and the backup has the same layout as
// From. What the move made in the destination is in a log of its own, a line
// a path: the manifest holds every file of the project, and writing it anew
// after each of them costs the square of their number.
type Move struct {
	ID      string
	Project string
	From    string
	To      string
	Roots   []string
	Entries []entry
	Ready   bool

	dirs []string
	log  *os.File
}

// made is a line of the log: a directory or a file, as Move names them.
type made struct {
	Dir  string `json:",omitempty"`
	File string `json:",omitempty"`
}

// History is where the conversations of a contour are: in its config
// directory, or in shared/ of the agent when that directory is the home of an
// account of a working contour, which holds nothing of them but links.
func History(config string) string {
	if shared, ok := contourhome.SharedOf(config); ok {
		return shared
	}
	return config
}

// Run moves the history of a project and undoes the move when it fails or
// ctx ends. The shelf of the source is held from before the first look at
// either contour: whoever asks for the undo of this move, having given up on
// it, waits for the hold and finds it finished.
func Run(ctx context.Context, id, project, from, to string, quiet func() error) error {
	if err := os.MkdirAll(filepath.Join(History(from), shelf), 0o700); err != nil {
		return err
	}
	drop, err := hold(ctx, History(from))
	if err != nil {
		return err
	}
	defer drop()
	m, err := Prepare(ctx, id, project, from, to)
	if err != nil {
		return err
	}
	return m.Apply(ctx, quiet)
}

// hold takes the shelf of a contour for this process, waiting for the one
// that has it as long as ctx lasts.
func hold(ctx context.Context, from string) (func(), error) {
	dir, err := os.Open(filepath.Join(from, shelf))
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { dir.Close() }, nil
		}
		if errors.Is(err, syscall.EWOULDBLOCK) {
			select {
			case <-ctx.Done():
				err = fmt.Errorf("another project move of this contour is under way: %w", ctx.Err())
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		return nil, errors.Join(err, dir.Close())
	}
}

func (m *Move) dir() string               { return filepath.Join(m.From, shelf, m.ID) }
func (m *Move) backup(path string) string { return filepath.Join(m.dir(), "source", path) }
func (m *Move) save() error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	path := filepath.Join(m.dir(), "move.json")
	if err := os.WriteFile(path+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func (m *Move) logged(line made) error {
	raw, err := json.Marshal(line)
	if err != nil {
		return err
	}
	_, err = m.log.Write(append(raw, '\n'))
	return err
}

// load reads a move another process left behind. A path is logged before it is
// made, so a line cut short made nothing, and the last whole one may name a
// file half copied.
func load(from, id string) (*Move, error) {
	raw, err := os.ReadFile(filepath.Join(from, shelf, id, "move.json"))
	if err != nil {
		return nil, err
	}
	var m Move
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	log, err := os.Open(filepath.Join(from, shelf, id, "made.log"))
	if errors.Is(err, fs.ErrNotExist) {
		return &m, nil
	}
	if err != nil {
		return nil, err
	}
	defer log.Close()
	files := make(map[string]*entry, len(m.Entries))
	for i := range m.Entries {
		files[m.Entries[i].Path] = &m.Entries[i]
	}
	var last *entry
	for in := bufio.NewReader(log); ; {
		raw, err := in.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		var line made
		if err := json.Unmarshal(raw, &line); err != nil {
			return nil, err
		}
		last = nil
		if line.Dir != "" {
			m.dirs = append(m.dirs, line.Dir)
		} else if last = files[line.File]; last != nil {
			last.created = true
		} else {
			return nil, fmt.Errorf("the log of project move %s names %s, which it does not carry", id, line.File)
		}
	}
	if last != nil {
		last.half = !m.Ready
	}
	return &m, nil
}

// Pending refuses a new launch or move until an unfinished move has been
// resolved, including after an executor restart.
func Pending(configs []string, project string) error {
	for _, config := range configs {
		config = History(config)
		dirs, err := os.ReadDir(filepath.Join(config, shelf))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, dir := range dirs {
			raw, err := os.ReadFile(filepath.Join(config, shelf, dir.Name(), "move.json"))
			if err != nil {
				return fmt.Errorf("unfinished project move %s: %w", dir.Name(), err)
			}
			var m Move
			if err := json.Unmarshal(raw, &m); err != nil {
				return err
			}
			if project == m.Project || strings.HasPrefix(project, m.Project+string(filepath.Separator)) {
				return fmt.Errorf("project %s has unfinished move %s; resolve its map commit before starting a session or another move", m.Project, m.ID)
			}
		}
	}
	return nil
}

// Prepare checks the complete merge before either account is changed. Links
// and special files are refused: following one would move another project's data.
func Prepare(ctx context.Context, id, project, from, to string) (*Move, error) {
	from, to = History(from), History(to)
	m := &Move{ID: id, Project: project, From: from, To: to}
	if err := Pending([]string{from, to}, project); err != nil {
		return nil, err
	}
	roots, err := owned(from, Slug(project))
	if err != nil {
		return nil, err
	}
	m.Roots = roots
	for _, root := range roots {
		if err := plainParents(from, root); err != nil {
			return nil, err
		}
		err := filepath.WalkDir(filepath.Join(from, root), func(path string, d fs.DirEntry, walkErr error) error {
			if err := errors.Join(walkErr, ctx.Err()); err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !d.IsDir() && !info.Mode().IsRegular() {
				return fmt.Errorf("cannot move special file %s", path)
			}
			rel, err := filepath.Rel(from, path)
			if err != nil {
				return err
			}
			e := entry{Path: rel, Mode: info.Mode()}
			dst := filepath.Join(to, rel)
			if err := plainParents(to, rel); err != nil {
				return err
			}
			other, err := os.Lstat(dst)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			e.Existing = err == nil
			if e.Existing && (d.IsDir() != other.IsDir() || (!other.IsDir() && !other.Mode().IsRegular())) {
				return fmt.Errorf("destination clash: %s has a different file type", dst)
			}
			if !d.IsDir() {
				e.Hash, err = digest(path)
				if err != nil {
					return err
				}
				if e.Existing {
					sum, err := digest(dst)
					if err != nil {
						return err
					}
					if sum != e.Hash {
						return fmt.Errorf("destination clash: %s differs; nothing was moved", dst)
					}
				}
			}
			m.Entries = append(m.Entries, e)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return m, nil
}

// Apply publishes copies without replacing any file, then renames the source
// roots into the undo. A failure returns both accounts to their original state.
func (m *Move) Apply(ctx context.Context, quiet func() error) (err error) {
	if err := os.MkdirAll(filepath.Dir(m.dir()), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(m.dir(), 0o700); err != nil {
		return err
	}
	if err := m.save(); err != nil {
		return err
	}
	if m.log, err = os.OpenFile(filepath.Join(m.dir(), "made.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, m.log.Close())
		if err != nil {
			err = errors.Join(err, m.Rollback())
		}
	}()
	for i := range m.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := &m.Entries[i]
		if e.Existing {
			continue
		}
		dst := filepath.Join(m.To, e.Path)
		if err := m.mkdir(filepath.Dir(dst)); err != nil {
			return err
		}
		if e.Mode.IsDir() {
			if err := m.mkdir(dst); err != nil {
				return err
			}
			continue
		}
		if err := m.logged(made{File: e.Path}); err != nil {
			return err
		}
		if err := copyNew(filepath.Join(m.From, e.Path), dst, e.Mode); err != nil {
			return err
		}
		e.created = true
	}
	// A session opened at the keyboard while the copies were made must not
	// have its transcript renamed out from under it.
	if err := quiet(); err != nil {
		return err
	}
	roots, err := owned(m.From, Slug(m.Project))
	if err != nil {
		return err
	}
	if !slices.Equal(roots, m.Roots) {
		return fmt.Errorf("project session files changed during the move")
	}
	paths := make(map[string]bool, len(m.Entries))
	for _, e := range m.Entries {
		paths[e.Path] = true
	}
	for _, root := range m.Roots {
		if err := filepath.WalkDir(filepath.Join(m.From, root), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(m.From, path)
			if err != nil {
				return err
			}
			if !paths[rel] {
				return fmt.Errorf("%s appeared during the move", rel)
			}
			delete(paths, rel)
			return nil
		}); err != nil {
			return err
		}
	}
	if len(paths) != 0 {
		return fmt.Errorf("project files disappeared during the move")
	}
	for _, e := range m.Entries {
		if e.Mode.IsDir() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		sum, err := digest(filepath.Join(m.From, e.Path))
		if err != nil {
			return err
		}
		if sum != e.Hash {
			return fmt.Errorf("%s changed during the move", e.Path)
		}
		sum, err = digest(filepath.Join(m.To, e.Path))
		if err != nil {
			return err
		}
		if sum != e.Hash {
			return fmt.Errorf("destination %s changed during the move", e.Path)
		}
	}
	for _, root := range m.Roots {
		dst := m.backup(root)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(m.From, root), dst); err != nil {
			return err
		}
	}
	m.Ready = true
	return m.save()
}

func (m *Move) mkdir(path string) error {
	if path == m.To {
		return nil
	}
	st, err := os.Lstat(path)
	if err == nil {
		if !st.IsDir() {
			return fmt.Errorf("%s is not a directory", path)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := m.mkdir(filepath.Dir(path)); err != nil {
		return err
	}
	if err := m.logged(made{Dir: path}); err != nil {
		return err
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	m.dirs = append(m.dirs, path)
	return nil
}

// Finish addresses the same transfer even if the service lost its first reply.
func Finish(ctx context.Context, id, project, from, to string, commit bool) error {
	from, to = History(from), History(to)
	drop, err := hold(ctx, from)
	if errors.Is(err, fs.ErrNotExist) && !commit {
		return nil
	}
	if err != nil {
		return err
	}
	defer drop()
	m, err := load(from, id)
	if errors.Is(err, fs.ErrNotExist) && !commit {
		return nil
	}
	if err != nil {
		return err
	}
	if m.ID != id || m.Project != project || m.From != from || m.To != to {
		return fmt.Errorf("project move identity changed")
	}
	if !commit {
		return m.Rollback()
	}
	if !m.Ready {
		return fmt.Errorf("project move %s has not finished copying", id)
	}
	return os.RemoveAll(m.dir())
}

// Rollback never removes a destination file that predated the move.
func (m *Move) Rollback() error {
	var errs []error
	for _, root := range m.Roots {
		backup := m.backup(root)
		if _, err := os.Lstat(backup); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		original := filepath.Join(m.From, root)
		if _, err := os.Lstat(original); err == nil {
			errs = append(errs, fmt.Errorf("rollback cannot replace %s", original))
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		if err := os.Rename(backup, original); err != nil {
			errs = append(errs, err)
		}
	}
	// Keep the destination readable if restoring the source failed.
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	for _, e := range m.Entries {
		if !e.created {
			continue
		}
		path := filepath.Join(m.To, e.Path)
		sum, err := digest(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if sum != e.Hash && !e.half {
			errs = append(errs, fmt.Errorf("rollback cannot remove changed file %s", path))
			continue
		}
		if err := os.Remove(path); err != nil {
			errs = append(errs, err)
		}
	}
	for _, dir := range slices.Backward(m.dirs) {
		_ = os.Remove(dir)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return os.RemoveAll(m.dir())
}

func plainParents(base, rel string) error {
	for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
		st, err := os.Lstat(filepath.Join(base, dir))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return fmt.Errorf("%s is not a plain directory", filepath.Join(base, dir))
		}
	}
	return nil
}

func digest(path string) ([32]byte, error) {
	var out [32]byte
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return out, err
	}
	copy(out[:], h.Sum(nil))
	return out, nil
}

func copyNew(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode.Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	err = errors.Join(err, out.Close())
	if err != nil {
		return errors.Join(err, os.Remove(dst))
	}
	st, err := in.Stat()
	if err != nil {
		return errors.Join(err, os.Remove(dst))
	}
	if err := os.Chtimes(dst, st.ModTime(), st.ModTime()); err != nil {
		return errors.Join(err, os.Remove(dst))
	}
	return nil
}
