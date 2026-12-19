package sdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Environment variables defining the file-based runtime contract between the
// host executor and a plugin process.
const (
	// EnvContextFile points to a JSON file holding the contour context.
	EnvContextFile = "AACP_PLUGIN_CONTEXT"
	// EnvSettingsFile optionally points to a standalone JSON file holding
	// instance settings (overrides settings embedded in the context file).
	EnvSettingsFile = "AACP_PLUGIN_SETTINGS"
	// EnvSecretsDir points to a directory containing one file per secret id.
	EnvSecretsDir = "AACP_PLUGIN_SECRETS_DIR"
	// EnvStateDir points to the plugin instance's writable state directory.
	EnvStateDir = "AACP_PLUGIN_STATE_DIR"
)

// ErrSecretMissing is returned when a required secret file is absent or empty.
var ErrSecretMissing = errors.New("plugin secret is not configured")

var secretIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

var externalKeyPattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9])([A-Z]{2,10}-[0-9]{1,6})(?:$|[^A-Za-z0-9])`)

var ignoredKeyPrefixes = map[string]bool{
	"UTF":  true,
	"ISO":  true,
	"SHA":  true,
	"HTTP": true,
	"TLS":  true,
	"AES":  true,
	"RSA":  true,
	"MD":   true,
}

// ContourContext describes the contour passed to the plugin at startup.
type ContourContext struct {
	Contour  string           `json:"contour,omitempty"`
	Instance string           `json:"instance,omitempty"`
	Settings map[string]any   `json:"settings,omitempty"`
	Projects []ProjectContext `json:"projects,omitempty"`
}

// ProjectContext describes one project belonging to the contour.
type ProjectContext struct {
	Name     string       `json:"name,omitempty"`
	Path     string       `json:"path,omitempty"`
	Remote   string       `json:"remote,omitempty"`
	Remotes  []RemoteSpec `json:"remotes,omitempty"`
	Branches []string     `json:"branches,omitempty"`
}

// RemoteSpec accepts either a plain remote URL string or an object {"name","url"}.
type RemoteSpec struct {
	Name string `json:"name,omitempty"`
	URL  string `json:"url"`
}

// UnmarshalJSON decodes either a string URL or an object with name and url.
func (r *RemoteSpec) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err == nil {
		r.URL = raw
		return nil
	}
	type alias RemoteSpec
	var obj alias
	if err := json.Unmarshal(data, &obj); err != nil {
		return fmt.Errorf("remote entry must be a URL string or {name, url} object: %w", err)
	}
	*r = RemoteSpec(obj)
	return nil
}

// LoadContext reads the contour context from AACP_PLUGIN_CONTEXT and optionally
// overlays instance settings from AACP_PLUGIN_SETTINGS. Unset variables yield
// an empty context without error.
func LoadContext() (*ContourContext, error) {
	ctx := &ContourContext{}
	if path := strings.TrimSpace(os.Getenv(EnvContextFile)); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s (%s): %w", EnvContextFile, path, err)
		}
		if err := json.Unmarshal(raw, ctx); err != nil {
			return nil, fmt.Errorf("parse %s (%s): %w", EnvContextFile, path, err)
		}
	}
	if path := strings.TrimSpace(os.Getenv(EnvSettingsFile)); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s (%s): %w", EnvSettingsFile, path, err)
		}
		var settings map[string]any
		if err := json.Unmarshal(raw, &settings); err != nil {
			return nil, fmt.Errorf("parse %s (%s): %w", EnvSettingsFile, path, err)
		}
		ctx.Settings = settings
	}
	return ctx, nil
}

// StringSliceSetting returns a trimmed slice of non-empty strings from settings[key].
func StringSliceSetting(settings map[string]any, key string) []string {
	if settings == nil {
		return nil
	}
	raw, ok := settings[key]
	if !ok {
		return nil
	}
	var out []string
	switch v := raw.(type) {
	case []string:
		for _, item := range v {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
	}
	return out
}

// ReadSecret loads secret id from disk without exposing secret values in errors.
// It checks AACP_PLUGIN_SECRET_<UPPER_ID>_FILE, then AACP_PLUGIN_SECRETS_DIR/<id>,
// then systemd's CREDENTIALS_DIRECTORY/<id>.
func ReadSecret(id string) (string, error) {
	if !secretIDPattern.MatchString(id) {
		return "", fmt.Errorf("invalid secret id %q", id)
	}
	var candidates []string
	explicitEnv := "AACP_PLUGIN_SECRET_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_FILE"
	if p := strings.TrimSpace(os.Getenv(explicitEnv)); p != "" {
		candidates = append(candidates, p)
	}
	if dir := strings.TrimSpace(os.Getenv(EnvSecretsDir)); dir != "" {
		candidates = append(candidates, filepath.Join(dir, id))
	}
	if dir := strings.TrimSpace(os.Getenv("CREDENTIALS_DIRECTORY")); dir != "" {
		candidates = append(candidates, filepath.Join(dir, id))
	}
	for _, path := range candidates {
		raw, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", fmt.Errorf("read secret %q: %w", id, err)
		}
		val := strings.TrimRight(string(raw), "\r\n")
		if val == "" {
			return "", fmt.Errorf("%w: secret %q file is empty", ErrSecretMissing, id)
		}
		return val, nil
	}
	return "", fmt.Errorf("%w: missing required secret %q", ErrSecretMissing, id)
}

// ParseGitRemoteRepo parses owner/repo for the target host from HTTPS, SSH, or
// SCP-style git remote URLs.
func ParseGitRemoteRepo(rawURL, host string) (owner, repo string, ok bool) {
	rawURL = strings.TrimSpace(rawURL)
	host = strings.ToLower(strings.TrimSpace(host))
	if rawURL == "" || host == "" {
		return "", "", false
	}
	var remoteHost, remotePath string
	if strings.Contains(rawURL, "://") {
		u, err := url.Parse(rawURL)
		if err != nil {
			return "", "", false
		}
		remoteHost = strings.ToLower(u.Hostname())
		remotePath = strings.TrimPrefix(u.Path, "/")
	} else {
		// SCP-like syntax: [user@]host:owner/repo.git
		_, afterAt, hasAt := strings.Cut(rawURL, "@")
		spec := rawURL
		if hasAt {
			spec = afterAt
		}
		h, p, hasColon := strings.Cut(spec, ":")
		if !hasColon {
			return "", "", false
		}
		remoteHost = strings.ToLower(strings.TrimSpace(h))
		remotePath = strings.TrimPrefix(p, "/")
	}
	if remoteHost != host {
		return "", "", false
	}
	remotePath = strings.TrimSuffix(strings.TrimSuffix(remotePath, "/"), ".git")
	parts := strings.Split(remotePath, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	if parts[0] == "." || parts[0] == ".." || parts[1] == "." || parts[1] == ".." {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// DiscoverHostRepos returns deduplicated, sorted owner/repo entries collected
// from project git remotes matching host.
func DiscoverHostRepos(ctx *ContourContext, host string) []string {
	if ctx == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		owner, repo, ok := ParseGitRemoteRepo(raw, host)
		if !ok {
			return
		}
		full := owner + "/" + repo
		if !seen[full] {
			seen[full] = true
			out = append(out, full)
		}
	}
	for _, p := range ctx.Projects {
		if p.Remote != "" {
			add(p.Remote)
		}
		for _, r := range p.Remotes {
			add(r.URL)
		}
	}
	slices.Sort(out)
	return out
}

// ExtractExternalKey returns the first issue key such as LMS-1234 found in the
// given texts, skipping common technical prefixes (UTF, ISO, SHA, HTTP, etc.).
func ExtractExternalKey(texts ...string) string {
	for _, text := range texts {
		for _, m := range externalKeyPattern.FindAllStringSubmatch(text, -1) {
			key := m[1]
			prefix, _, _ := strings.Cut(key, "-")
			if ignoredKeyPrefixes[prefix] {
				continue
			}
			return key
		}
	}
	return ""
}

// FormatDuration renders a duration compactly for UI badges and pipeline steps.
func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	sec := int(d.Round(time.Second).Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	min := sec / 60
	sec %= 60
	if min < 60 {
		if sec == 0 {
			return fmt.Sprintf("%dm", min)
		}
		return fmt.Sprintf("%dm %ds", min, sec)
	}
	hr := min / 60
	min %= 60
	if min == 0 {
		return fmt.Sprintf("%dh", hr)
	}
	return fmt.Sprintf("%dh %dm", hr, min)
}
