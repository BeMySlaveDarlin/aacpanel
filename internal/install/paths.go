package install

import (
	"path/filepath"
	"strings"

	"aacpanel/internal/hostcfg"
	"aacpanel/internal/hostpaths"
)

func pathsFor(env func(string) string, home string) hostpaths.Paths {
	return hostpaths.New(env).WithHome(home)
}

func (f Facts) paths(env func(string) string) hostpaths.Paths {
	return pathsFor(env, f.Account.Home).WithLayout(f.Layout)
}

func (s *Survey) paths() hostpaths.Paths   { return s.Facts.paths(s.m.Env) }
func (in *Install) paths() hostpaths.Paths { return in.f().paths(in.M.Env) }

// layout is the layout of this install for a state directory. The installer
// places the description by its own answers: an AACP_HOSTCFG or
// AACP_STATE_DIR of the installing shell would point the units at a file no
// process they start looks for.
func (f Facts) layout(env func(string) string, state string) panelLayout {
	return f.layoutAt(f.Layout, env, state)
}

// layoutAt is version v of the layout for this install, whatever its marker.
func (f Facts) layoutAt(v int, env func(string) string, state string) panelLayout {
	return layoutOf(v, pathsFor(func(key string) string {
		switch key {
		case hostcfg.PathEnv:
			return ""
		case hostcfg.StateDirEnv:
			return state
		}
		return env(key)
	}, f.Account.Home))
}

func (f Facts) hostEnvPath(env func(string) string, state string) string {
	return f.layout(env, state).thing(thingHost).Path
}

func (s *Survey) layout() panelLayout   { return s.Facts.layout(s.m.Env, s.StateDir()) }
func (in *Install) layout() panelLayout { return in.S.layout() }

func (s *Survey) hostEnvPath() string { return s.layout().thing(thingHost).Path }

func (s *Survey) tlsConfigPath() string { return s.layout().thing(thingTLS).Path }

func (in *Install) tlsConfigPath() string { return in.S.tlsConfigPath() }

// rootUnfit says why the panel's root cannot be a directory of its own, or
// nothing when it can. The home and any directory above it are refused, with
// symlinks resolved: making the root private, writing the marker in it or
// removing it whole would reach the home.
func (f Facts) rootUnfit(m Machine) string {
	root := f.paths(m.Env).Root()
	if !filepath.IsAbs(root) {
		return "not an absolute path"
	}
	realRoot, errRoot := m.Real(root)
	for _, home := range []string{f.Account.Home, m.Env("HOME")} {
		if home == "" {
			continue
		}
		realHome, errHome := m.Real(home)
		if withinRoot(root, home) || (errRoot == nil && errHome == nil && withinRoot(realRoot, realHome)) {
			return "it is the home " + home + " or above it"
		}
	}
	return ""
}

// rootFix is what a refused root asks of the person.
const rootFix = "Unset AACP_ROOT, or point it at a directory of its own, such as ~/.aacpanel."

// withinRoot tells whether path is root or lies below it.
func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
