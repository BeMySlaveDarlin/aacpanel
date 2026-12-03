// Package shadow keeps a shadow home: a directory a program is started with
// as its home, holding entries of its own and, for every other entry of the
// home it shadows, a link to it. The home of an account of a working
// contour is a shadow of what the accounts of its agent share (package
// contourhome).
//
// A tidy writes into the shadow alone, never into the home it shadows.
package shadow

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Result is what a tidy did, or would do: the names it linked to the home,
// its links it took out because their entry left the home, and the entries
// the shadow holds of its own — a file, a directory, a link of the person's
// — which it leaves alone.
type Result struct {
	Linked, Unlinked, Apart []string
}

// Clean tells whether a tidy has nothing to do.
func (r Result) Clean() bool { return len(r.Linked) == 0 && len(r.Unlinked) == 0 }

// Tidy brings a shadow in line with the home, making it when it is not
// there: every entry of the home but the names kept, and the one the shadow
// lies in, gets a link where the shadow has nothing of the name; a link of
// the tidy's whose entry left the home goes; a file, a directory or a link
// of the shadow's own stays and is named. A tidy run again does nothing.
//
// A name kept is a pattern of filepath.Match: a program that writes a file
// of its own through a temporary one beside it keeps the temporary too.
func Tidy(home, dir string, keep ...string) (Result, error) { return tidy(home, dir, keep, true) }

// Look is what Tidy would do, changing nothing. A shadow that is not there is
// an error of fs.ErrNotExist.
func Look(home, dir string, keep ...string) (Result, error) { return tidy(home, dir, keep, false) }

func tidy(home, dir string, keep []string, apply bool) (Result, error) {
	home, dir = filepath.Clean(home), filepath.Clean(dir)
	var r Result
	if !filepath.IsAbs(home) || !filepath.IsAbs(dir) {
		return r, fmt.Errorf("a shadow and its home are absolute paths: %s, %s", dir, home)
	}
	// A shadow over the home would be the home, and a home inside the
	// shadow would be linked into itself.
	if within(dir, home) {
		return r, fmt.Errorf("the shadow %s holds the home %s", dir, home)
	}
	for _, p := range keep {
		if _, err := filepath.Match(p, ""); err != nil {
			return r, fmt.Errorf("a name kept %q: %w", p, err)
		}
	}
	// The entry the shadow lies in is a name, not a pattern.
	var in string
	if within(home, dir) {
		rel, _ := filepath.Rel(home, dir)
		in = strings.Split(rel, string(filepath.Separator))[0]
	}
	// The shadow is made before the home is read: the directory it lies in
	// is then an entry of the home on the first tidy as on every one after.
	if apply {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return r, err
		}
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return r, err
	}
	have, err := os.ReadDir(dir)
	if err != nil {
		return r, err
	}
	for _, e := range have {
		name := e.Name()
		if kept(keep, name) {
			continue
		}
		at := filepath.Join(dir, name)
		var to string
		if e.Type()&fs.ModeSymlink != 0 {
			if to, err = os.Readlink(at); err != nil {
				return r, err
			}
		}
		// A link of the tidy's leads to the entry of its name in the home and
		// nowhere else. Any other is the person's — a link to a disk that is
		// not mounted now leads nowhere too — and is theirs to take out.
		if to != filepath.Join(home, name) {
			r.Apart = append(r.Apart, name)
			continue
		}
		// The target itself, not what it leads to: a link of the home that
		// leads nowhere is still the home's entry, and the shadow keeps
		// following it.
		if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if apply {
			if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return r, err
			}
		}
		r.Unlinked = append(r.Unlinked, name)
	}
	for _, e := range entries {
		name := e.Name()
		if name == in || kept(keep, name) {
			continue
		}
		at := filepath.Join(dir, name)
		if _, err := os.Lstat(at); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return r, err
		}
		if apply {
			// Another tidy of the same shadow — a session starting while
			// the installer runs — may have linked it a moment ago.
			if err := os.Symlink(filepath.Join(home, name), at); err != nil && !errors.Is(err, fs.ErrExist) {
				return r, err
			}
		}
		r.Linked = append(r.Linked, name)
	}
	return r, nil
}

// kept tells whether a pattern of keep matches the name; the patterns are
// checked when a tidy starts.
func kept(keep []string, name string) bool {
	return slices.ContainsFunc(keep, func(p string) bool {
		ok, _ := filepath.Match(p, name)
		return ok
	})
}

// within tells whether path lies under dir, dir itself among them.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
