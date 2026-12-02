package executor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	registry "aacpanel/internal/contours"
)

// sessionsDirs are the directories of live sessions, each once. The accounts
// of a working contour share theirs through a link: read through every
// account, one session would be two of the same name, and a name found twice
// is refused as ambiguous. A directory is told by its real path.
func sessionsDirs() []string {
	if p := os.Getenv(sessionsEnv); p != "" {
		return []string{p}
	}
	var out, real []string
	for i, conf := range registry.ConfigDirs() {
		dir := filepath.Join(conf, "sessions")
		if i > 0 {
			if st, err := os.Stat(dir); err != nil || !st.IsDir() {
				continue
			}
		}
		at := dir
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			at = resolved
		}
		if slices.Contains(out, dir) || slices.Contains(real, at) {
			continue
		}
		out, real = append(out, dir), append(real, at)
	}
	return out
}

func contours() []registry.Contour {
	return registry.Load()
}

func configFileFor(dir string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	for _, c := range contours() {
		if c.Prefix != "*" && !strings.HasPrefix(strings.TrimRight(dir, "/")+"/", c.Prefix) {
			continue
		}
		if registry.IsDefaultConfig(c.Config, home) {
			break
		}
		return filepath.Join(c.Config, ".claude.json"), nil
	}
	return filepath.Join(home, ".claude.json"), nil
}

const sessionsEnv = "AACP_SESSIONS"

const registryEnv = registry.RegistryEnv
