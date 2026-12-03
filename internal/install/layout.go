package install

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"aacpanel/internal/hostpaths"
)

// panelLayout is where one version of the layout keeps the panel's
// configuration, and what outside it names each piece. The installer, its
// plan and its removal ask it instead of the version, so a move between two
// versions is computed from two of these and nothing else.
type panelLayout struct {
	Version int
	// Root and Marker are empty for version 0, which keeps its configuration
	// in the state directory and the XDG configuration and has no directory
	// of its own.
	Root, Marker string
	// Dirs are the directories the layout makes, the root first.
	Dirs   []layoutDir
	Things []configThing
}

type layoutDir struct {
	Path string
	Mode fs.FileMode
}

// configThing is one piece of the configuration with the mode the installer
// gives it.
type configThing struct {
	Name string
	Path string
	Dir  bool
	Mode fs.FileMode
	Refs []configRef
}

const (
	thingHost = "host"
	thingTLS  = "tls"
	thingLego = "lego"
)

// configRef is a place outside a piece of the configuration that names it.
// An empty Value is a key the layout does not write.
type configRef struct {
	Kind   refKind
	Target string // a unit, the clone's .env, or the piece that holds the field
	Key    string
	Value  string
}

type refKind string

const (
	refDirective refKind = "directive" // Key is a directive of the unit
	refArg       refKind = "arg"       // Key is the option of ExecStart the value follows
	refEnvKey    refKind = "envkey"    // Key is a key of the clone's .env
	refField     refKind = "field"     // Key is a field of the JSON of another piece
)

const dotEnvTarget = ".env"

// layoutOf is version v of the layout over an account's paths. Only the
// configuration differs between versions; the directories of version 1 are
// private, since the root holds the ACME account.
func layoutOf(v int, p hostpaths.Paths) panelLayout {
	p = p.WithLayout(v)
	host, tls, lego := p.HostEnv(), p.TLSAnswers(), p.Lego()
	// Compose mounts the state directory for the description unless the
	// .env names the directory the layout keeps it in.
	mount := ""
	if v == 1 {
		mount = filepath.Dir(host)
	}
	l := panelLayout{Version: v, Things: []configThing{
		{Name: thingHost, Path: host, Mode: 0o644, Refs: []configRef{
			{refDirective, filepath.Base(collectorUnitPath), "EnvironmentFile", "-" + host},
			{refDirective, execService, "EnvironmentFile", "-" + host},
			{refEnvKey, dotEnvTarget, HostCfgDirEnv, mount},
		}},
		{Name: thingTLS, Path: tls, Mode: 0o600},
		{Name: thingLego, Path: lego, Dir: true, Mode: 0o700, Refs: []configRef{
			{refEnvKey, dotEnvTarget, "AACP_TLS_DIR", filepath.Join(lego, "certificates")},
			{refArg, tlsService, "--path", lego},
			{refField, thingTLS, "state", lego},
		}},
	}}
	if v != 1 {
		return l
	}
	l.Root, l.Marker = p.Root(), p.Marker()
	l.Dirs = []layoutDir{{l.Root, 0o700}}
	for _, t := range l.Things {
		dir := t.Path
		if !t.Dir {
			dir = filepath.Dir(t.Path)
		}
		// The directories between the root and a piece are the layout's too,
		// from the top down: one made only as a parent would get the mode a
		// parent gets, open to every user.
		var below []string
		for d := dir; d != l.Root && withinRoot(l.Root, d); d = filepath.Dir(d) {
			below = append(below, d)
		}
		for i := len(below) - 1; i >= 0; i-- {
			if !l.makes(below[i]) {
				l.Dirs = append(l.Dirs, layoutDir{below[i], 0o700})
			}
		}
	}
	return l
}

// marked tells whether the marker in place selects this layout.
func (l panelLayout) marked(m Machine) bool {
	if l.Marker == "" {
		return false
	}
	raw, err := m.ReadFile(l.Marker)
	return err == nil && strings.TrimSpace(string(raw)) == strconv.Itoa(l.Version)
}

func (l panelLayout) thing(name string) configThing {
	for _, t := range l.Things {
		if t.Name == name {
			return t
		}
	}
	return configThing{}
}

func (l panelLayout) ref(kind refKind, target, key string) configRef {
	for _, t := range l.Things {
		for _, r := range t.Refs {
			if r.Kind == kind && r.Target == target && r.Key == key {
				return r
			}
		}
	}
	return configRef{Kind: kind, Target: target, Key: key}
}

// makes tells whether the layout makes dir.
func (l panelLayout) makes(dir string) bool {
	for _, d := range l.Dirs {
		if d.Path == dir {
			return true
		}
	}
	return false
}

// layoutMove is a piece of the configuration going to where another layout
// keeps it, with the references to rewrite.
type layoutMove struct {
	Thing    string
	From, To string
	Refs     []refChange
}

// refChange rewrites one reference; an empty From or To is a key absent.
type refChange struct {
	Kind     refKind
	Target   string
	Key      string
	From, To string
}

// moves are the pieces of the configuration that differ between two
// layouts, in the order of their pieces. Nothing is done on the disk: a move
// of the configuration reads them.
func moves(from, to panelLayout) []layoutMove {
	var out []layoutMove
	for _, a := range from.Things {
		b := to.thing(a.Name)
		m := layoutMove{Thing: a.Name, From: a.Path, To: b.Path}
		for _, r := range a.Refs {
			if w := to.ref(r.Kind, r.Target, r.Key); w.Value != r.Value {
				m.Refs = append(m.Refs, refChange{r.Kind, r.Target, r.Key, r.Value, w.Value})
			}
		}
		if m.From != m.To || len(m.Refs) > 0 {
			out = append(out, m)
		}
	}
	return out
}

// The marker redirects every process, so publish it only after all of its
// directories exist and before the root step starts the collector.
func (in *Install) layoutStep() *Step {
	return &Step{ID: "layout", Title: "Panel configuration",
		Done: func(*Run) (bool, error) {
			l := in.layout()
			if in.f().rootUnfit(in.M) != "" {
				return false, nil
			}
			if pathsFor(in.M.Env, in.home()).Layout() != l.Version {
				return false, nil
			}
			for _, d := range l.Dirs {
				if st, err := in.M.Stat(d.Path); err != nil || !st.Mode.IsDir() || st.Mode.Perm() != d.Mode {
					return false, nil
				}
			}
			return true, nil
		},
		Apply: func(r *Run) error {
			l := in.layout()
			// Refused before anything is made: the home is not the panel's.
			if why := in.f().rootUnfit(in.M); why != "" {
				return &Failed{Diagnosis: l.Root + " cannot hold the panel's configuration: " + why, Fix: []string{rootFix}}
			}
			for _, d := range l.Dirs {
				if err := in.makeDirs(r, d.Path); err != nil {
					return err
				}
				if st, err := os.Stat(d.Path); err != nil || !st.IsDir() {
					return fmt.Errorf("%s is not a directory", d.Path)
				}
				// A directory made before this run may be open to others; its
				// mode must protect the configuration whatever the home's mode.
				if err := os.Chmod(d.Path, d.Mode); err != nil {
					return err
				}
			}
			if err := in.touch(r, File, l.Marker, ""); err != nil {
				return err
			}
			return writeFile(l.Marker, []byte(fmt.Sprintf("%d\n", l.Version)), 0o600)
		},
		Verify: func(*Run) error {
			l := in.layout()
			if st, err := in.M.Stat(l.Root); err != nil || st.Mode.Perm() != l.Dirs[0].Mode {
				return fmt.Errorf("%s is not private to the installing user", l.Root)
			}
			if pathsFor(in.M.Env, in.home()).Layout() != l.Version {
				return fmt.Errorf("%s does not select the installed layout", l.Marker)
			}
			return nil
		},
		Undo: UndoKind,
	}
}
