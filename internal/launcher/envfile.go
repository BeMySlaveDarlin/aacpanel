package launcher

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type sessionEnv struct {
	vars []string
	dir  string
	path string
}

const (
	envDirPrefix = "aacpanel-launch-"
	envFileName  = "env.sh"
)

func writeSessionEnv(vars []string) (*sessionEnv, []string, error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = os.TempDir()
	}
	dir, err := os.MkdirTemp(base, envDirPrefix)
	if err != nil {
		return nil, nil, fmt.Errorf("could not create the directory for the session environment: %w", err)
	}

	// The shell sets the variables by export, a builtin: no process is
	// started with them, so no argv carries a value, where any user of the
	// host reads it in /proc and a journal of execs keeps it for good. The
	// pane starts the shell under env -i, and PWD, which the shell exports of
	// its own, goes before claude starts.
	var warns []string
	var kept []string
	var b strings.Builder
	b.WriteString("# aacpanel session environment: read once and removed\n")
	b.WriteString("rm -f \"$0\" 2>/dev/null\n")
	set := map[string]bool{}
	for _, kv := range vars {
		name, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.ContainsRune(kv, 0):
			warns = append(warns, fmt.Sprintf(
				"variable %s did not reach the session: its value contains a NUL byte", name))
			continue
		case !shellName(name):
			// export refuses such a name, and the shell dies with the
			// session unstarted.
			warns = append(warns, fmt.Sprintf(
				"variable %q did not reach the session: the shell exports no such name", name))
			continue
		}
		b.WriteString("export " + shellQuote(kv) + "\n")
		kept = append(kept, kv)
		set[name] = true
	}
	if !set["PWD"] {
		b.WriteString("unset PWD\n")
	}
	b.WriteString("exec \"$@\"\n")

	path := filepath.Join(dir, envFileName)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, fmt.Errorf("session environment was not written: %w", err)
	}
	return &sessionEnv{vars: kept, dir: dir, path: path}, warns, nil
}

func (e *sessionEnv) remove() {
	if e == nil || e.dir == "" {
		return
	}
	_ = os.RemoveAll(e.dir)
}

// shellName says the shell exports a variable of the name: a letter or an
// underscore, then letters, digits and underscores.
func shellName(name string) bool {
	if name == "" {
		return false
	}
	for i, c := range name {
		switch {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
