package install

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"aacpanel/internal/contourhome"
)

// ---- the working contours of the panel's root ----

// The accounts of an agent in a working contour share all but their sign-in
// through shared/ (package contourhome), so the panel is wired into shared/
// once for them all: the executor wires it as it makes an account, an update
// wires it again with the kit of the run, and uninstall takes it out of the
// contours it leaves on the machine. The homes keep .claude.json of their
// own, and the panel's server with it, which claude mcp writes in each.
// agy's accounts share nothing, so the panel goes into every home of agy.

// contourAgent is the directory of an agent in a working contour, with the
// homes of its accounts and the old places of the homes moved into it.
type contourAgent struct {
	contourhome.Agent
	Homes []string
	// Old are the old places of the homes the manifest records moved into
	// the contour, each a link to the home of its account since. A start by
	// hand and a wrapper still read the hooks there, and codex keys the trust
	// of a hook by the path it reads hooks.json at, links and all.
	Old []string
}

// readers are the paths codex reads the hooks of shared/ at: the home of
// every account and the old place of every home moved in.
func (a contourAgent) readers() []string { return slices.Concat(a.Homes, a.Old) }

// contourAgents are the agents of the working contours under contours/ of
// the panel's root, by contour and agent, as the disk has them, with the old
// places of the homes the manifest's lines es record moved into them.
func contourAgents(root string, es []Entry) []contourAgent {
	held, err := os.ReadDir(filepath.Join(root, contourhome.Dir))
	if err != nil {
		return nil
	}
	var out []contourAgent
	for _, c := range held {
		if !c.IsDir() || contourhome.Name(c.Name()) != nil {
			continue
		}
		for _, name := range []string{"claude", "codex", "agy"} {
			a, err := contourhome.Of(root, c.Name(), name)
			if err != nil {
				continue
			}
			if st, err := os.Lstat(a.Dir); err != nil || !st.IsDir() {
				continue
			}
			homes, err := AccountHomes(a, "")
			if err != nil {
				continue
			}
			out = append(out, contourAgent{Agent: a, Homes: homes, Old: movedInto(es, homes)})
		}
	}
	return out
}

// movedHomes are the old places of the homes the lines es record moved into
// working contours, each a link into its contour since.
func movedHomes(es []Entry) []string {
	var out []string
	for _, e := range es {
		if e.Kind != string(ContourMoved) {
			continue
		}
		if st, err := os.Lstat(e.Target); err == nil && st.Mode()&fs.ModeSymlink != 0 {
			out = append(out, e.Target)
		}
	}
	return out
}

// movedInto are the old places of the homes moved into the homes given.
func movedInto(es []Entry, homes []string) []string {
	var out []string
	for _, old := range movedHomes(es) {
		if to, err := os.Readlink(old); err == nil && slices.Contains(homes, to) {
			out = append(out, old)
		}
	}
	return out
}

// AccountHomes are the homes of the accounts of the agent, and of account
// when one is about to be made, in the order of their names.
func AccountHomes(a contourhome.Agent, account string) ([]string, error) {
	var names []string
	if account != "" {
		names = append(names, account)
	}
	entries, err := os.ReadDir(filepath.Join(a.Dir, "accounts"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() && contourhome.Name(e.Name()) == nil && !slices.Contains(names, e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	homes := make([]string, len(names))
	for i, name := range names {
		homes[i] = a.Account(name)
	}
	return homes, nil
}

// WireShared wires the panel of the wiring into what the accounts of the
// agent share, as the installer wires the homes it lists: claude's
// settings.json, codex's hooks.json and the panel's server in config.toml,
// with the trust of the hooks at the path every home reads them by — codex
// keys the trust of a hook by that path, links and all, so a hook trusted at
// shared/ is untrusted in every home. agy's accounts share nothing: its
// server, rules and hooks go into every home of the list. A file that needs
// nothing is not written, and the person's own entries stay. It says
// whether it wrote.
func WireShared(a contourhome.Agent, homes []string, w Wiring) (bool, error) {
	if err := os.MkdirAll(a.Shared(), 0o700); err != nil {
		return false, err
	}
	return wireShared(a, homes, w, true, nil)
}

// sharedWired tells whether what the accounts of the agent share holds the
// panel of the wiring as WireShared puts it, changing nothing.
func sharedWired(a contourhome.Agent, homes []string, w Wiring) (bool, error) {
	changed, err := wireShared(a, homes, w, false, nil)
	return !changed, err
}

// wireShared is WireShared, writing only when write says so; before, when
// there is one, is told of each file about to be written, what it held and
// what it will hold, and a refusal of its writes nothing more.
func wireShared(a contourhome.Agent, homes []string, w Wiring, write bool, before beforeWrite) (bool, error) {
	switch a.Name {
	case "claude":
		return rewriteShared(a, "settings.json", write, before, func(raw []byte) ([]byte, error) {
			out, _, err := Wire(raw, w)
			return out, err
		})
	case "codex":
		return rewireSharedCodex(a, write, before, func(hooks, config []byte) ([]byte, []byte, error) {
			hooksOut, configOut, _, err := WireCodex(hooks, config, codexHooksFile(a.Shared()), w)
			if err != nil {
				return nil, nil, err
			}
			if configOut, _, err = WireCodexServer(configOut, CodexServer(w)); err != nil {
				return nil, nil, err
			}
			for _, home := range homes {
				if configOut, _, err = TrustCodexHooks(hooksOut, configOut, codexHooksFile(home)); err != nil {
					return nil, nil, err
				}
			}
			return hooksOut, configOut, nil
		})
	case "agy":
		return rewireAgyHomes(a, homes, w, false, write, before)
	}
	return false, fmt.Errorf("no wiring of the agent %q", a.Name)
}

// unwireShared takes the panel out of what the accounts of the agent share:
// its hooks, status line and rules out of claude's settings.json; its hooks,
// their trust at shared/ and at every home, and its server out of codex's
// hooks.json and config.toml; its server, rules and hooks out of every home
// of agy. The person's own entries stay. It says whether it wrote.
func unwireShared(a contourhome.Agent, homes []string) (bool, error) {
	switch a.Name {
	case "claude":
		return rewriteShared(a, "settings.json", true, nil, func(raw []byte) ([]byte, error) {
			out, _, err := Unwire(raw)
			return out, err
		})
	case "codex":
		return rewireSharedCodex(a, true, nil, func(hooks, config []byte) ([]byte, []byte, error) {
			hooksOut, configOut, _, err := UnwireCodex(hooks, config, codexHooksFile(a.Shared()))
			if err != nil {
				return nil, nil, err
			}
			// The trust of a home goes by the hooks as the home read them:
			// the file before the panel left it.
			for _, home := range homes {
				if _, configOut, _, err = UnwireCodex(hooks, configOut, codexHooksFile(home)); err != nil {
					return nil, nil, err
				}
			}
			configOut, _, err = UnwireCodexServer(configOut)
			return hooksOut, configOut, err
		})
	case "agy":
		return rewireAgyHomes(a, homes, Wiring{}, true, true, nil)
	}
	return false, fmt.Errorf("no wiring of the agent %q", a.Name)
}

// rewireAgyHomes wires the panel of w into the files of every home of agy,
// or takes it out of them, and writes the ones it changed when write says
// so. A file not there is edited from nothing; one that does not parse
// stops it, named, its home left whole.
func rewireAgyHomes(a contourhome.Agent, homes []string, w Wiring, unwire, write bool, before beforeWrite) (bool, error) {
	changed := false
	for _, home := range homes {
		type edit struct {
			path      string
			was, will []byte
		}
		var edits []edit
		for _, f := range agyFiles(home, w) {
			raw, err := readIfThere(f.path)
			if err != nil {
				return changed, err
			}
			change := f.wire
			if unwire {
				change = f.unwire
			}
			out, c, err := change(raw)
			if err != nil {
				return changed, fmt.Errorf("the panel's wiring of agy in %s is left as it is: %s: %w", home, f.path, err)
			}
			if c {
				edits = append(edits, edit{f.path, raw, out})
			}
		}
		for _, e := range edits {
			changed = true
			if !write {
				continue
			}
			if before != nil {
				if err := before(e.path, e.was, e.will); err != nil {
					return changed, err
				}
			}
			if err := os.MkdirAll(filepath.Dir(e.path), 0o700); err != nil {
				return changed, err
			}
			if err := writeShared(a, e.path, e.will); err != nil {
				return changed, err
			}
		}
	}
	return changed, nil
}

// beforeWrite is told of a file of shared/ about to be written: what it held,
// nil when it was not there, and what it will hold.
type beforeWrite func(path string, was, will []byte) error

// rewriteShared edits a file of shared/, and writes it when the edit changed
// it and write says so; a file not there is edited from nothing.
func rewriteShared(a contourhome.Agent, name string, write bool, before beforeWrite, edit func([]byte) ([]byte, error)) (bool, error) {
	path := filepath.Join(a.Shared(), name)
	raw, err := readIfThere(path)
	if err != nil {
		return false, err
	}
	out, err := edit(raw)
	if err != nil {
		return false, fmt.Errorf("%s is left as it is: %w", path, err)
	}
	if bytes.Equal(raw, out) || !write {
		return !bytes.Equal(raw, out), nil
	}
	if before != nil {
		if err := before(path, raw, out); err != nil {
			return false, err
		}
	}
	return true, writeShared(a, path, out)
}

// rewireSharedCodex edits hooks.json and config.toml of codex's shared/ as
// one, as rewriteShared edits a file.
func rewireSharedCodex(a contourhome.Agent, write bool, before beforeWrite, edit func(hooks, config []byte) ([]byte, []byte, error)) (bool, error) {
	hooksPath, configPath := codexHooksFile(a.Shared()), codexConfigFile(a.Shared())
	hooks, err := readIfThere(hooksPath)
	if err != nil {
		return false, err
	}
	config, err := readIfThere(configPath)
	if err != nil {
		return false, err
	}
	hooksOut, configOut, err := edit(hooks, config)
	if err != nil {
		return false, fmt.Errorf("the hooks and the server of codex in %s are left as they are: %w", a.Shared(), err)
	}
	changed := false
	for _, f := range []struct {
		path      string
		was, will []byte
	}{{hooksPath, hooks, hooksOut}, {configPath, config, configOut}} {
		if bytes.Equal(f.was, f.will) {
			continue
		}
		if !write {
			changed = true
			continue
		}
		if before != nil {
			if err := before(f.path, f.was, f.will); err != nil {
				return changed, err
			}
		}
		if err := writeShared(a, f.path, f.will); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

func readIfThere(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return raw, err
}

// writeShared replaces a file of shared/, or of a home of agy, through a
// temporary beside shared/, not in it: a guard of an account at work links
// every entry of shared/ it finds, a temporary too.
func writeShared(a contourhome.Agent, path string, raw []byte) error {
	tmp, err := os.CreateTemp(a.Dir, ".supply-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// contoursHeld tells whether the panel's root holds working contours.
func (in *Install) contoursHeld() bool {
	root := in.layout().Root
	return root != "" && len(contourAgents(root, nil)) > 0
}

// manifest are the lines of the install's manifest; none before the first.
func (in *Install) manifest() []Entry {
	es, _ := ReadManifest(filepath.Join(in.f().InstallDir, ManifestName))
	return es
}

// contoursStep wires the panel into the working contours of the panel's
// root again, with the kit of this run, as the executor wires a contour when
// it makes an account: a kit changed reaches every contour now, not with its
// next account. It mends the links of shared/ that lead into the home of an
// account too, as the guard does, for a contour no guard runs on now.
// Nothing of it is on record in the manifest: uninstall finds the contours
// on the disk.
func (in *Install) contoursStep() *Step {
	root := in.layout().Root
	return &Step{ID: "contours", Title: "Working contours",
		Done: func(*Run) (bool, error) {
			w := in.wiring()
			for _, a := range contourAgents(root, in.manifest()) {
				if !contourWired(a, w) {
					return false, nil
				}
				if links, err := a.Unmended(); err != nil || len(links) > 0 {
					return false, nil
				}
			}
			return true, nil
		},
		Apply: func(r *Run) error {
			w := in.wiring()
			for _, a := range contourAgents(root, in.manifest()) {
				if err := in.wireContour(r, a, w, nil); err != nil {
					return err
				}
				mended, err := a.Mend()
				if err != nil {
					return fmt.Errorf("the links of %s into the homes of its accounts were not mended: %w", a.Shared(), err)
				}
				for _, l := range mended {
					r.Change(filepath.Join(a.Shared(), l))
				}
				if len(mended) > 0 {
					r.Say(Pass, in.short(a.Shared())+" · "+strings.Join(mended, ", ")+" pointed into shared/ from the home of an account")
				}
			}
			return nil
		},
	}
}

// contourWired tells whether the agent of a working contour holds the panel
// of the wiring: in what its accounts share, trusted where it is read, and
// as the server of every home of claude.
func contourWired(a contourAgent, w Wiring) bool {
	if wired, err := sharedWired(a.Agent, a.readers(), w); err != nil || !wired {
		return false
	}
	for _, home := range a.Homes {
		raw, _ := readIfThere(filepath.Join(home, ".claude.json"))
		if _, same := HasServer(raw, w); a.Name == "claude" && !same {
			return false
		}
	}
	return true
}

// wireContour wires the panel of the wiring into the agent of a working
// contour: into what its accounts share, codex's hooks trusted at every path
// they are read at, and the server into every home of claude that lacks it,
// one of another path taken out first, by claude's own program as the
// executor gives it. before, when there is one, is told of each file of
// shared/ about to be written.
func (in *Install) wireContour(r *Run, a contourAgent, w Wiring, before beforeWrite) error {
	if err := os.MkdirAll(a.Shared(), 0o700); err != nil {
		return err
	}
	var wrote []string
	changed, err := wireShared(a.Agent, a.readers(), w, true, func(path string, was, will []byte) error {
		wrote = append(wrote, path)
		if before == nil {
			return nil
		}
		return before(path, was, will)
	})
	where := wiredAt(a.Agent)
	switch {
	case err != nil:
		return &Failed{Diagnosis: err.Error(), Fix: []string{"Fix the file and run ./install.sh again."}}
	case changed:
		for _, path := range wrote {
			r.Change(path)
		}
		r.Say(Pass, in.short(where)+" · the panel of this install, written into "+fileNames(wrote))
	default:
		r.Say(Pass, in.short(where)+" · in place already")
	}
	if a.Name != "claude" {
		return nil
	}
	claude := NativeClaude(in.home())
	for _, home := range a.Homes {
		raw, err := readIfThere(filepath.Join(home, ".claude.json"))
		if err != nil {
			return err
		}
		there, same := HasServer(raw, w)
		if same {
			continue
		}
		if !nativeThere(in.M, claude) {
			r.Say(Warn, "the panel's server is not given to "+in.short(home)+": "+noNative(in.short(claude)))
			r.Remind("The homes of the working contours have no panel server until claude's own program is at " + in.short(claude) +
				" and ./install.sh runs again.")
			continue
		}
		if err := in.addMCP(r, claude, home, filepath.Join(home, ".claude.json"), there, []string{"CLAUDE_CONFIG_DIR=" + home}, nil); err != nil {
			return err
		}
	}
	return nil
}

// wiredAt is where the panel's wiring of the agent of a working contour
// lies: shared/, or for agy, whose homes hold it each, accounts/.
func wiredAt(a contourhome.Agent) string {
	if a.Name == "agy" {
		return filepath.Join(a.Dir, "accounts")
	}
	return a.Shared()
}

// fileNames are the names of the files of paths.
func fileNames(paths []string) string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = filepath.Base(p)
	}
	return strings.Join(out, ", ")
}

// nativeThere tells whether claude's own program is in place to run.
func nativeThere(m Machine, path string) bool {
	st, err := m.Stat(path)
	return err == nil && st.Mode.IsRegular() && st.Mode&0o111 != 0
}

// noNative is why a home of an account gets no claude mcp: its own program
// is not there, and a claude of PATH is not taken in its place.
func noNative(at string) string {
	return "claude's own program is not at " + at + ", and a claude of PATH may be a wrapper that sends the server into another account"
}
