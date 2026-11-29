package install

import (
	"path/filepath"
	"strings"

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

func (s *Survey) tlsConfigPath() string {
	return filepath.Join(s.paths().Config(), "lan-tls.json")
}

func (in *Install) tlsConfigPath() string { return in.S.tlsConfigPath() }

func (in *Install) defaultHostState() string {
	return in.f().paths(func(key string) string {
		if key == "AACP_STATE_DIR" {
			return ""
		}
		return in.M.Env(key)
	}).HostState()
}

func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *Survey) userState() bool {
	return s.Facts.Layout == 1 && withinRoot(s.paths().Root(), s.StateDir())
}

func (in *Install) userState() bool { return in.S.userState() }
