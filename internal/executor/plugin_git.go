package executor

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"

	"aacpanel/internal/role"
)

// readGitRemotes parses [remote "<name>"] url entries from the repository's
// common git config without executing git.
func readGitRemotes(projectPath string) map[string]string {
	if projectPath == "" {
		return nil
	}
	gitDir := role.Repo(projectPath)
	if gitDir == "" {
		return nil
	}
	cfgPath := filepath.Join(gitDir, "config")
	f, err := os.Open(cfgPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	var remotes map[string]string
	currentRemote := ""
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section := strings.TrimSpace(line[1 : len(line)-1])
			currentRemote = parseRemoteSection(section)
			continue
		}
		if currentRemote == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "url") {
			url := strings.TrimSpace(val)
			if url != "" {
				if remotes == nil {
					remotes = map[string]string{}
				}
				remotes[currentRemote] = url
			}
		}
	}
	return remotes
}

func parseRemoteSection(section string) string {
	rest, ok := strings.CutPrefix(section, "remote ")
	if !ok {
		return ""
	}
	rest = strings.TrimSpace(rest)
	if len(rest) >= 2 && rest[0] == '"' && rest[len(rest)-1] == '"' {
		return strings.TrimSpace(rest[1 : len(rest)-1])
	}
	return ""
}
