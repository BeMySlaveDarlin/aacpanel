// Package hostpaths resolves the panel's persistent paths on the host.
// Runtime sockets and agent homes belong to their own protocols.
package hostpaths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const DefaultHostState = "/var/lib/aacpanel"

// Paths takes its environment from the caller so the installer can inspect
// another account without borrowing paths from its own process.
type Paths struct {
	get    func(string) string
	layout *int
}

func New(get func(string) string) Paths { return Paths{get: get} }

// WithLayout lets an installer plan paths before publishing the marker.
func (p Paths) WithLayout(layout int) Paths {
	p.layout = &layout
	return p
}

func (p Paths) WithHome(home string) Paths {
	get := p.get
	p.get = func(key string) string {
		if key == "HOME" {
			return home
		}
		return get(key)
	}
	return p
}

func (p Paths) Root() string {
	if root := p.get("AACP_ROOT"); root != "" {
		return root
	}
	return filepath.Join(p.get("HOME"), ".aacpanel")
}

// Layout requires the marker's supported version: an empty directory or an
// unfinished migration must not redirect a running installation.
func (p Paths) Layout() int {
	if p.layout != nil {
		return *p.layout
	}
	raw, err := os.ReadFile(filepath.Join(p.Root(), "layout"))
	if err == nil && strings.TrimSpace(string(raw)) == "1" {
		return 1
	}
	return 0
}

func (p Paths) xdg(key string, fallback ...string) string {
	if base := p.get(key); base != "" {
		return base
	}
	return filepath.Join(append([]string{p.get("HOME")}, fallback...)...)
}

func (p Paths) persistentState(name string) string {
	base := p.get("XDG_STATE_HOME")
	if base == "" {
		home := p.get("HOME")
		if home == "" {
			home = os.TempDir()
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, name)
}

func (p Paths) HostState() string {
	if dir := p.get("AACP_STATE_DIR"); dir != "" {
		return dir
	}
	if p.Layout() == 1 {
		return filepath.Join(p.Root(), "host")
	}
	return DefaultHostState
}

func (p Paths) State() string {
	if p.Layout() == 1 {
		return filepath.Join(p.Root(), "state")
	}
	return p.persistentState("aacpanel")
}

func (p Paths) Stream() string {
	if p.Layout() == 1 {
		return filepath.Join(p.Root(), "stream")
	}
	return p.persistentState("aacpanel-stream")
}

func (p Paths) Files() string {
	if dir := p.get("AACP_FILES"); dir != "" {
		return dir
	}
	if p.Layout() == 1 {
		return filepath.Join(p.Root(), "files")
	}
	if base := p.get("XDG_DATA_HOME"); base != "" {
		return filepath.Join(base, "aacpanel-exec", "files")
	}
	if p.get("HOME") == "" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("aacpanel-exec-files-%d", os.Getuid()))
	}
	return filepath.Join(p.xdg("XDG_DATA_HOME", ".local", "share"), "aacpanel-exec", "files")
}

func (p Paths) Config() string {
	if p.Layout() == 1 {
		return filepath.Join(p.Root(), "config")
	}
	return filepath.Join(p.xdg("XDG_CONFIG_HOME", ".config"), "aacpanel")
}

func (p Paths) Cache() string {
	if p.Layout() == 1 {
		return filepath.Join(p.Root(), "cache")
	}
	return filepath.Join(p.xdg("XDG_CACHE_HOME", ".cache"), "aacpanel")
}

func (p Paths) Install() string {
	if p.Layout() == 1 {
		return filepath.Join(p.Root(), "install")
	}
	return filepath.Join(p.xdg("XDG_STATE_HOME", ".local", "state"), "aacpanel-install")
}

func (p Paths) InstallCache() string {
	if dir := p.get("AACP_INSTALL_CACHE"); dir != "" {
		return dir
	}
	if p.Layout() == 1 {
		return filepath.Join(p.Root(), "cache", "install")
	}
	return filepath.Join(p.xdg("XDG_CACHE_HOME", ".cache"), "aacpanel-install")
}

func (p Paths) Executor() string {
	if p.Layout() == 1 {
		return filepath.Join(p.Root(), "bin", "aacpanel-exec")
	}
	return filepath.Join(p.get("HOME"), "bin", "aacpanel-exec")
}

// OwnerHome is also used in the container, where HOME belongs to the service.
// A description may name a nonstandard host home; absent that, keep the
// conventional path used by installations without that field.
func (p Paths) OwnerHome(unixUser string) string {
	if home := p.get("AACP_HOST_HOME"); home != "" {
		return home
	}
	return filepath.Join("/home", unixUser)
}

func Root() string         { return New(os.Getenv).Root() }
func Layout() int          { return New(os.Getenv).Layout() }
func HostState() string    { return New(os.Getenv).HostState() }
func State() string        { return New(os.Getenv).State() }
func Stream() string       { return New(os.Getenv).Stream() }
func Files() string        { return New(os.Getenv).Files() }
func Config() string       { return New(os.Getenv).Config() }
func Cache() string        { return New(os.Getenv).Cache() }
func Install() string      { return New(os.Getenv).Install() }
func InstallCache() string { return New(os.Getenv).InstallCache() }
func Executor() string     { return New(os.Getenv).Executor() }
