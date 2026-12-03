package executor

import (
	"encoding/hex"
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

// ownConfig is the config directory a live session found in dir runs with.
// The accounts of a working contour share one directory of live sessions,
// read once under the first of them: a session there runs on the account its
// own CLAUDE_CONFIG_DIR names, as the collector places it. A background
// session whose environment does not say is told by its job: the service of
// an account keeps the jobs it runs in a jobs/ of the account's own, so the
// home that has the job is the one the session runs on. A directory not
// shared, or a session neither tells, leaves the one read.
func ownConfig(dir string, pid int, job string) string {
	config := filepath.Dir(dir)
	if info, err := os.Lstat(dir); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return config
	}
	read, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return config
	}
	shares := func(c string) bool {
		mine, err := filepath.EvalSymlinks(filepath.Join(c, "sessions"))
		return err == nil && mine == read
	}
	if own := environOf(pid, "CLAUDE_CONFIG_DIR"); filepath.IsAbs(own) && shares(filepath.Clean(own)) {
		return filepath.Clean(own)
	}
	if raw, err := hex.DecodeString(job); err != nil || len(raw) != 4 {
		return config
	}
	for _, h := range registry.AccountHomes("claude") {
		if _, err := os.Stat(filepath.Join(h.Dir, "jobs", job)); err == nil && shares(h.Dir) {
			return h.Dir
		}
	}
	return config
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
