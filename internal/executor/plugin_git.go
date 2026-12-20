package executor

import (
	"bufio"
	"net/url"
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
			remote := strings.TrimSpace(val)
			if remote != "" {
				if remotes == nil {
					remotes = map[string]string{}
				}
				remotes[currentRemote] = remote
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

// stripRemoteCredentials removes credentials a remote URL may carry, so a
// plugin sees where a project lives but not how its owner signs in to it: an
// http(s) remote loses its whole userinfo (a token often stands in the user
// name), an ssh one keeps the user name and loses the password. scp-like
// remotes (git@host:path) carry no secret and pass as they are.
func stripRemoteCredentials(remote string) string {
	if !strings.Contains(remote, "://") {
		return remote
	}
	u, err := url.Parse(remote)
	if err != nil || u.User == nil {
		return remote
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		u.User = nil
	default:
		u.User = url.User(u.User.Username())
	}
	return u.String()
}

// stripRemotesCredentials applies stripRemoteCredentials to every remote.
func stripRemotesCredentials(remotes map[string]string) map[string]string {
	if len(remotes) == 0 {
		return remotes
	}
	out := make(map[string]string, len(remotes))
	for name, remote := range remotes {
		out[name] = stripRemoteCredentials(remote)
	}
	return out
}
