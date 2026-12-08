package launcher

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/hook"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/toolset"
)

var routeVars = []string{"CLAUDE_PROFILE", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN"}

func isRouteVar(name string) bool { return slices.Contains(routeVars, name) }

var grantedVars = append(append([]string{}, routeVars...), "CLAUDE_CODE_TMPDIR", AutoCompactEnv, toolset.WordEnv)

// AutoCompactEnv is the size at which claude summarizes a conversation, and
// NoAutoCompactEnv turns that summarizing off. The panel's context cap
// restarts a session with a handoff, and claude's own summarizing would come
// first: its auto size folds a 1M window at about 40%, below any cap the map
// allows, and even a window set to the cap folds a little before it. A session
// the panel starts therefore never summarizes on its own; /compact by hand
// still does. A launch whose env names any of the compaction variables keeps
// its own values.
const (
	AutoCompactEnv   = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"
	NoAutoCompactEnv = "DISABLE_AUTO_COMPACT"
	noCompactEnv     = "DISABLE_COMPACT"
)

func withoutAutoCompact(p Params) Params {
	for _, name := range []string{NoAutoCompactEnv, noCompactEnv, AutoCompactEnv} {
		if _, own := p.Env[name]; own {
			return p
		}
	}
	env := maps.Clone(p.Env)
	if env == nil {
		env = map[string]string{}
	}
	env[NoAutoCompactEnv] = "1"
	p.Env = env
	return p
}

func isGrantedVar(name string) bool { return slices.Contains(grantedVars, name) }

var graphicalVars = []string{
	"DBUS_SESSION_BUS_ADDRESS", "DISPLAY", "XAUTHORITY", "WAYLAND_DISPLAY",
	"XDG_CURRENT_DESKTOP", "XDG_SESSION_TYPE", "XDG_SESSION_CLASS", "XDG_SESSION_ID",
	"KDE_FULL_SESSION", "KDE_SESSION_VERSION",
}

// graphicalProcs carry the environment of a desktop. On Wayland GNOME's
// shell starts before its X server and holds no DISPLAY; the settings
// daemon of X comes up with that server and holds it, with its XAUTHORITY.
var graphicalProcs = []string{
	"plasmashell", "ksmserver", "kwin_x11", "kded6",
	"gnome-shell", "gsd-xsettings", "gnome-session-binary",
	"xfce4-session", "mate-session", "cinnamon-session",
}

var unitVars = []string{
	"INVOCATION_ID", "JOURNAL_STREAM", "NOTIFY_SOCKET", "MANAGERPID",
	"LISTEN_FDS", "LISTEN_PID", "LISTEN_FDNAMES", "SYSTEMD_EXEC_PID",
}

const scratchDir = ".cache/claude-tmp"

// ParentEnv names, in the environment of a session, the session that had the
// panel open it. The collector reads it from the process and the list stands
// the session under its parent. It lives as long as the process does, so a
// restart and a move start the next process with it again. Every process the
// launcher starts loses the one it inherited: a
// terminal or a session started from inside a session with a parent is not a
// child of that parent.
const ParentEnv = "AACP_PARENT"

const (
	defaultTerm = "xterm-256color"
	defaultLang = hostcfg.DefaultLang
)

func childEnv(own []string, params Params, display, lang, configDir string) ([]string, []string) {
	var warns []string
	env := map[string]string{}
	for _, kv := range own {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(name, "CLAUDE") && !isRouteVar(name) {
			continue
		}
		if slices.Contains(unitVars, name) || name == ParentEnv || name == hook.HeldEnv || name == hook.PIDEnv {
			continue
		}
		env[name] = value
	}

	if graphical, ok := graphicalEnv(display); ok {
		for name, value := range graphical {
			env[name] = value
		}
	} else if !windowless() {
		warns = append(warns, fmt.Sprintf(
			"no graphical session found on DISPLAY=%s — the environment stayed the one of the caller; "+
				"if this is a start from a unit, the session gets the systemd bus and Chrome hangs in it", display))
	}
	// An address with no socket behind it is worse than no address at all: a
	// client believes it and hangs on the dead path instead of falling back.
	// The name leaves the map entirely — an empty value is still a variable,
	// and a client reads it the same way.
	if warn := checkBus(env["DBUS_SESSION_BUS_ADDRESS"]); warn != "" {
		delete(env, "DBUS_SESSION_BUS_ADDRESS")
		warns = append(warns, warn)
	}

	if home := env["HOME"]; home != "" {
		env["CLAUDE_CODE_TMPDIR"] = filepath.Join(home, scratchDir)
	}

	if configDir != "" {
		env["CLAUDE_CONFIG_DIR"] = configDir
	}

	if env["TERM"] == "" {
		env["TERM"] = defaultTerm
	}
	if env["LANG"] == "" {
		if lang == "" {
			lang = defaultLang
		}
		env["LANG"] = lang
	}

	if params.tools != "" {
		env[toolset.WordEnv] = strconv.Itoa(toolset.WordMax)
	}

	for name, value := range params.Env {
		env[name] = value
	}

	out := make([]string, 0, len(env))
	for name, value := range env {
		out = append(out, name+"="+value)
	}
	slices.Sort(out)
	return out, warns
}

// signedWith gives a session on the home of a claude account what it signs in
// with: the token of an account on its token, and no token at all on any
// other home, whatever the caller's environment held — a token left in would
// sign the session in as an account the home is not. A config directory that
// is no home of a claude account keeps the environment as it is: the wrapper
// of its contour signs it in.
func signedWith(env []string, configDir, token string, onToken bool) []string {
	if _, agent, _, ok := contourhome.Parse(configDir); !ok || agent != accounttoken.Agent {
		return env
	}
	out := withoutToken(env)
	if onToken {
		out = append(out, accounttoken.Env+"="+token)
		slices.Sort(out)
	}
	return out
}

// withoutToken is the environment without the token claude signs in with: a
// window shows a session and signs nothing in.
func withoutToken(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(kv, accounttoken.Env+"=")
	})
}

// withParent puts the session that had this one opened into its environment,
// over any the launch parameters name: the parent is the panel's to say.
func withParent(env []string, parent string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(kv, ParentEnv+"=")
	})
	if parent != "" {
		out = append(out, ParentEnv+"="+parent)
		slices.Sort(out)
	}
	return out
}

func graphicalEnv(display string) (map[string]string, bool) {
	want := screenless(display)
	for _, comm := range graphicalProcs {
		for _, pid := range pidsByComm(comm) {
			if !ownProcess(pid) {
				continue
			}
			env := map[string]string{}
			for _, kv := range procEnviron(pid) {
				name, value, ok := strings.Cut(kv, "=")
				if ok && slices.Contains(graphicalVars, name) {
					env[name] = value
				}
			}
			if screenless(env["DISPLAY"]) != want {
				continue
			}
			return env, true
		}
	}
	return nil, false
}

func screenless(display string) string {
	if i := strings.LastIndex(display, "."); i > 0 {
		return display[:i]
	}
	return display
}

func ownProcess(pid int) bool {
	info, err := os.Stat(filepath.Join(procRoot(), fmt.Sprint(pid)))
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid()
}

func checkBus(addr string) string {
	path, ok := strings.CutPrefix(addr, "unix:path=")
	if !ok {
		return ""
	}
	path, _, _ = strings.Cut(path, ",")
	if info, err := os.Stat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		return ""
	}
	return "bus " + addr + " is named, but there is no socket at that path — the variable is dropped and the session takes the system bus; " +
		"Chrome started there needs --password-store=basic, the wallet on the system bus stays closed and Chrome hangs waiting for it"
}

func leaks(pid int) []string {
	var out []string
	for _, kv := range procEnviron(pid) {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "CLAUDE") && !isGrantedVar(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
