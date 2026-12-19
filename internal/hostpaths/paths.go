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

// Marker is the file in the root whose version selects the layout.
func (p Paths) Marker() string { return filepath.Join(p.Root(), "layout") }

// Layout requires the marker's supported version: an empty directory or an
// unfinished migration must not redirect a running installation.
func (p Paths) Layout() int {
	if p.layout != nil {
		return *p.layout
	}
	raw, err := os.ReadFile(p.Marker())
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
	return DefaultHostState
}

// HostEnv is the host description. AACP_HOSTCFG names the file itself: the
// container reads it from a mount of its own.
func (p Paths) HostEnv() string {
	if path := p.get("AACP_HOSTCFG"); path != "" {
		return path
	}
	if p.Layout() == 1 {
		return filepath.Join(p.config("host"), "host.env")
	}
	return filepath.Join(p.HostState(), "host.env")
}

// TLSAnswers are the installer's answers about the home-network certificate.
func (p Paths) TLSAnswers() string {
	if p.Layout() == 1 {
		return filepath.Join(p.config("tls"), "lan-tls.json")
	}
	return filepath.Join(p.legacyConfig(), "lan-tls.json")
}

// Lego is the ACME account and the certificates lego keeps for the home network.
func (p Paths) Lego() string {
	if p.Layout() == 1 {
		return p.config("lego")
	}
	return filepath.Join(p.legacyConfig(), "lego")
}

// config is a directory of one consumer in the root. Only configuration
// moves there: the container mounts the host description alone, and the
// TLS answers and the ACME account never reach it.
func (p Paths) config(consumer string) string {
	return filepath.Join(p.Root(), "config", consumer)
}

func (p Paths) legacyConfig() string {
	return filepath.Join(p.xdg("XDG_CONFIG_HOME", ".config"), "aacpanel")
}

func (p Paths) State() string { return p.persistentState("aacpanel") }

func (p Paths) Stream() string { return p.persistentState("aacpanel-stream") }

func (p Paths) Files() string {
	if dir := p.get("AACP_FILES"); dir != "" {
		return dir
	}
	if base := p.get("XDG_DATA_HOME"); base != "" {
		return filepath.Join(base, "aacpanel-exec", "files")
	}
	if p.get("HOME") == "" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("aacpanel-exec-files-%d", os.Getuid()))
	}
	return filepath.Join(p.xdg("XDG_DATA_HOME", ".local", "share"), "aacpanel-exec", "files")
}

func (p Paths) Cache() string {
	return filepath.Join(p.xdg("XDG_CACHE_HOME", ".cache"), "aacpanel")
}

func (p Paths) Install() string {
	return filepath.Join(p.xdg("XDG_STATE_HOME", ".local", "state"), "aacpanel-install")
}

func (p Paths) InstallCache() string {
	if dir := p.get("AACP_INSTALL_CACHE"); dir != "" {
		return dir
	}
	return filepath.Join(p.xdg("XDG_CACHE_HOME", ".cache"), "aacpanel-install")
}

func (p Paths) Executor() string {
	return filepath.Join(p.get("HOME"), "bin", "aacpanel-exec")
}

// Plugins holds approved read-only plugin copies keyed by plugin id and content hash.
func (p Paths) Plugins() string {
	return filepath.Join(p.Root(), "plugins")
}

// PluginState holds writable per-instance state directories on the host.
func (p Paths) PluginState() string {
	return filepath.Join(p.State(), "plugins")
}

// PluginContext holds per-instance contour context files handed to plugin units read-only.
func (p Paths) PluginContext() string {
	return filepath.Join(p.State(), "plugins-ctx")
}

// PluginDev holds lock-backed registrations for host-only plugin dev sessions.
func (p Paths) PluginDev() string {
	return filepath.Join(p.State(), "plugins-dev")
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

func HostState() string     { return New(os.Getenv).HostState() }
func State() string         { return New(os.Getenv).State() }
func Stream() string        { return New(os.Getenv).Stream() }
func Files() string         { return New(os.Getenv).Files() }
func HostEnv() string       { return New(os.Getenv).HostEnv() }
func Cache() string         { return New(os.Getenv).Cache() }
func Plugins() string       { return New(os.Getenv).Plugins() }
func PluginState() string   { return New(os.Getenv).PluginState() }
func PluginContext() string { return New(os.Getenv).PluginContext() }
func PluginDev() string     { return New(os.Getenv).PluginDev() }
