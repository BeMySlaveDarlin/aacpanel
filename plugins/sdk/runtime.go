package sdk

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Environment variables delivered by the host executor to a plugin process.
const (
	EnvPluginID    = "AACP_PLUGIN_ID"
	EnvInstance    = "AACP_PLUGIN_INSTANCE"
	EnvContour     = "AACP_PLUGIN_CONTOUR"
	EnvStateDir    = "AACP_PLUGIN_STATE_DIR"
	EnvSecretsDir  = "AACP_PLUGIN_SECRETS_DIR"
	EnvContextFile = "AACP_PLUGIN_CONTEXT_FILE"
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

// ContourContext matches the host's AACP_PLUGIN_CONTEXT_FILE payload
// (action.PluginContext plus instance settings) alongside process env identity.
type ContourContext struct {
	PluginID    string           `json:"-"`
	Instance    string           `json:"-"`
	ContourID   int              `json:"contourId"`
	ContourName string           `json:"contourName"`
	Projects    []ProjectContext `json:"projects"`
	Sessions    []SessionContext `json:"sessions"`
	Settings    map[string]any   `json:"settings"`
}

// ProjectContext describes one mapped project of the contour. Branches is
// derived from Sessions whose cwd lies within Path.
type ProjectContext struct {
	ID       int               `json:"id"`
	Name     string            `json:"name"`
	Path     string            `json:"path"`
	Remotes  map[string]string `json:"remotes,omitempty"`
	Branches []string          `json:"-"`
}

// SessionContext describes one live session running in the contour.
type SessionContext struct {
	Name   string `json:"name"`
	CWD    string `json:"cwd"`
	Branch string `json:"branch,omitempty"`
	Agent  string `json:"agent,omitempty"`
}

var loadedContext struct {
	mu          sync.Mutex
	target      *ContourContext
	path        string
	hash        [sha256.Size]byte
	projectsKey string
	settingsKey string
}

func parseContourContext(raw []byte) (*ContourContext, error) {
	ctx := &ContourContext{
		PluginID: strings.TrimSpace(os.Getenv(EnvPluginID)),
		Instance: strings.TrimSpace(os.Getenv(EnvInstance)),
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, ctx); err != nil {
			return nil, err
		}
	}
	if ctx.ContourName == "" {
		ctx.ContourName = strings.TrimSpace(os.Getenv(EnvContour))
	}
	assignSessionBranches(ctx)
	return ctx, nil
}

func projectsFingerprint(projects []ProjectContext) string {
	type projKey struct {
		ID      int               `json:"id"`
		Name    string            `json:"name"`
		Path    string            `json:"path"`
		Remotes map[string]string `json:"remotes,omitempty"`
	}
	norm := make([]projKey, len(projects))
	for i, p := range projects {
		norm[i] = projKey{ID: p.ID, Name: p.Name, Path: p.Path, Remotes: p.Remotes}
	}
	raw, _ := json.Marshal(norm)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func settingsFingerprint(settings map[string]any) string {
	if len(settings) == 0 {
		return ""
	}
	raw, _ := json.Marshal(settings)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// refreshLoadedContext reloads AACP_PLUGIN_CONTEXT_FILE into the snapshot
// returned by LoadContext when the file contents changed, invalidating derived
// caches only when project membership or settings change. It runs before each
// MCP request so a handler sees one consistent snapshot for its entire call.
func refreshLoadedContext() {
	loadedContext.mu.Lock()
	defer loadedContext.mu.Unlock()
	if loadedContext.target == nil || loadedContext.path == "" {
		return
	}
	if strings.TrimSpace(os.Getenv(EnvContextFile)) != loadedContext.path {
		return
	}
	raw, err := os.ReadFile(loadedContext.path)
	if err != nil {
		return
	}
	sum := sha256.Sum256(raw)
	if sum == loadedContext.hash {
		return
	}
	next, err := parseContourContext(raw)
	if err != nil {
		return
	}
	nextProj := projectsFingerprint(next.Projects)
	nextSettings := settingsFingerprint(next.Settings)
	changed := nextProj != loadedContext.projectsKey || nextSettings != loadedContext.settingsKey
	*loadedContext.target = *next
	loadedContext.hash = sum
	loadedContext.projectsKey = nextProj
	loadedContext.settingsKey = nextSettings
	if changed {
		invalidateContextCaches()
	}
}

// LoadContext reads AACP_PLUGIN_CONTEXT_FILE and fills identity metadata from
// AACP_PLUGIN_ID, AACP_PLUGIN_INSTANCE, and AACP_PLUGIN_CONTOUR (falling back
// when contourName in the file is empty). Session branches are mapped onto the
// deepest matching project directory.
func LoadContext() (*ContourContext, error) {
	path := strings.TrimSpace(os.Getenv(EnvContextFile))
	var raw []byte
	var err error
	if path != "" {
		raw, err = os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s (%s): %w", EnvContextFile, path, err)
		}
	}
	ctx, err := parseContourContext(raw)
	if err != nil {
		return nil, fmt.Errorf("parse %s (%s): %w", EnvContextFile, path, err)
	}
	loadedContext.mu.Lock()
	if path != "" {
		loadedContext.target = ctx
		loadedContext.path = path
		loadedContext.hash = sha256.Sum256(raw)
		loadedContext.projectsKey = projectsFingerprint(ctx.Projects)
		loadedContext.settingsKey = settingsFingerprint(ctx.Settings)
	} else {
		loadedContext.target = nil
		loadedContext.path = ""
	}
	loadedContext.mu.Unlock()
	return ctx, nil
}

func assignSessionBranches(ctx *ContourContext) {
	if ctx == nil || len(ctx.Projects) == 0 || len(ctx.Sessions) == 0 {
		return
	}
	cleaned := make([]string, len(ctx.Projects))
	for i, p := range ctx.Projects {
		if p.Path != "" {
			cleaned[i] = filepath.Clean(p.Path)
		}
	}
	branchSets := make([]map[string]bool, len(ctx.Projects))
	for _, s := range ctx.Sessions {
		branch := strings.TrimSpace(s.Branch)
		if branch == "" || strings.TrimSpace(s.CWD) == "" {
			continue
		}
		cwd := filepath.Clean(s.CWD)
		bestIdx := -1
		bestLen := -1
		for i, projPath := range cleaned {
			if projPath == "" || !pathWithin(projPath, cwd) {
				continue
			}
			if len(projPath) > bestLen {
				bestIdx = i
				bestLen = len(projPath)
			}
		}
		if bestIdx < 0 {
			continue
		}
		if branchSets[bestIdx] == nil {
			branchSets[bestIdx] = make(map[string]bool)
		}
		branchSets[bestIdx][branch] = true
	}
	for i, set := range branchSets {
		if len(set) == 0 {
			continue
		}
		list := make([]string, 0, len(set))
		for b := range set {
			list = append(list, b)
		}
		slices.Sort(list)
		ctx.Projects[i].Branches = list
	}
}

func pathWithin(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// StringSetting returns a trimmed string from settings[key], or empty if absent.
func StringSetting(settings map[string]any, key string) string {
	if settings == nil {
		return ""
	}
	s, ok := settings[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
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

// ReadSecret loads <AACP_PLUGIN_SECRETS_DIR>/<id> without exposing secret
// values in errors.
func ReadSecret(id string) (string, error) {
	if !secretIDPattern.MatchString(id) {
		return "", fmt.Errorf("invalid secret id %q", id)
	}
	dir := strings.TrimSpace(os.Getenv(EnvSecretsDir))
	if dir == "" {
		return "", fmt.Errorf("%w: missing required secret %q", ErrSecretMissing, id)
	}
	path := filepath.Join(dir, id)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: missing required secret %q", ErrSecretMissing, id)
		}
		return "", fmt.Errorf("read secret %q: %w", id, err)
	}
	val := strings.TrimRight(string(raw), "\r\n")
	if val == "" {
		return "", fmt.Errorf("%w: secret %q file is empty", ErrSecretMissing, id)
	}
	return val, nil
}

// ParseGitRemote extracts the lowercase hostname and project path (with at least
// two non-empty path segments) from HTTPS, HTTP, SSH, or SCP-style git remote URLs.
func ParseGitRemote(rawURL string) (host, projectPath string, ok bool) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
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
		// SCP-like syntax: [user@]host:group/[sub/]repo.git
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
	if remoteHost == "" {
		return "", "", false
	}
	remotePath = strings.TrimSuffix(strings.TrimSuffix(remotePath, "/"), ".git")
	parts := strings.Split(remotePath, "/")
	if len(parts) < 2 {
		return "", "", false
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", "", false
		}
	}
	return remoteHost, remotePath, true
}

// ParseGitRemoteRepo parses owner/repo for the target host from HTTPS, SSH, or
// SCP-style git remote URLs.
func ParseGitRemoteRepo(rawURL, host string) (owner, repo string, ok bool) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return "", "", false
	}
	remoteHost, remotePath, ok := ParseGitRemote(rawURL)
	if !ok || remoteHost != host {
		return "", "", false
	}
	parts := strings.Split(remotePath, "/")
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// ContourRemote groups contour project names referencing a git remote path.
type ContourRemote struct {
	Path     string
	Projects []string
}

// ContourRemotesByHost indexes git remotes matching host by lowercase path.
// When exactSegments > 0, only paths with that many segments are included.
func ContourRemotesByHost(ctx *ContourContext, host string, exactSegments int) map[string]*ContourRemote {
	out := make(map[string]*ContourRemote)
	host = strings.ToLower(strings.TrimSpace(host))
	if ctx == nil || host == "" {
		return out
	}
	for _, proj := range ctx.Projects {
		for _, rawURL := range proj.Remotes {
			remoteHost, projectPath, ok := ParseGitRemote(rawURL)
			if !ok || remoteHost != host {
				continue
			}
			if exactSegments > 0 && len(strings.Split(projectPath, "/")) != exactSegments {
				continue
			}
			key := strings.ToLower(projectPath)
			entry, exists := out[key]
			if !exists {
				entry = &ContourRemote{Path: projectPath}
				out[key] = entry
			}
			if proj.Name != "" && !slices.Contains(entry.Projects, proj.Name) {
				entry.Projects = append(entry.Projects, proj.Name)
			}
		}
	}
	for _, entry := range out {
		slices.Sort(entry.Projects)
	}
	return out
}

// DiscoverHostProjects returns deduplicated, sorted project paths collected from
// project git remotes matching host. When exactSegments > 0, only paths with
// that many segments are included.
func DiscoverHostProjects(ctx *ContourContext, host string, exactSegments int) []string {
	remotes := ContourRemotesByHost(ctx, host, exactSegments)
	if len(remotes) == 0 {
		return nil
	}
	out := make([]string, 0, len(remotes))
	for _, entry := range remotes {
		out = append(out, entry.Path)
	}
	slices.Sort(out)
	return out
}

// DiscoverHostRepos returns deduplicated, sorted owner/repo entries collected
// from project git remotes matching host.
func DiscoverHostRepos(ctx *ContourContext, host string) []string {
	return DiscoverHostProjects(ctx, host, 2)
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

// NormalizeHTTPBaseURL trims trailing slashes and validates an http or https
// URL with a hostname and no embedded credentials or whitespace.
func NormalizeHTTPBaseURL(raw string) (baseURL, host string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("baseUrl is empty")
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return "", "", fmt.Errorf("invalid baseUrl %q: must not contain whitespace", raw)
	}
	trimmed := strings.TrimRight(raw, "/")
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return "", "", fmt.Errorf("invalid baseUrl %q: expected http:// or https:// URL without credentials", raw)
	}
	return trimmed, strings.ToLower(u.Hostname()), nil
}

// StateFilePath resolves filename inside AACP_PLUGIN_STATE_DIR, returning empty
// when the state directory env var is unset.
func StateFilePath(filename string) string {
	dir := strings.TrimSpace(os.Getenv(EnvStateDir))
	if dir == "" || filename == "" {
		return ""
	}
	return filepath.Join(dir, filename)
}

// WriteFileAtomic writes raw to path via a synced temp file and rename.
func WriteFileAtomic(path, tmpPattern string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// LoadStateJSON decodes filename from AACP_PLUGIN_STATE_DIR into dst.
func LoadStateJSON(filename string, dst any) bool {
	path := StateFilePath(filename)
	if path == "" || dst == nil {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return json.Unmarshal(raw, dst) == nil
}

// SaveStateJSON atomically writes v as JSON to filename in AACP_PLUGIN_STATE_DIR.
func SaveStateJSON(filename string, v any) error {
	path := StateFilePath(filename)
	if path == "" {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, "."+filename+"-*.tmp", raw)
}

// StateFile reads and atomically writes one JSON file in AACP_PLUGIN_STATE_DIR,
// skipping writes when the encoded bytes match what was last loaded from or
// written to the same path.
type StateFile struct {
	filename string
	mu       sync.Mutex
	lastPath string
	lastRaw  []byte
	hasLast  bool
}

// NewStateFile creates a StateFile bound to filename inside AACP_PLUGIN_STATE_DIR.
func NewStateFile(filename string) *StateFile {
	return &StateFile{filename: filename}
}

// Load decodes filename into dst and remembers the raw bytes on success.
func (s *StateFile) Load(dst any) bool {
	if s == nil || dst == nil {
		return false
	}
	path := StateFilePath(s.filename)
	if path == "" {
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, dst) != nil {
		s.mu.Lock()
		s.lastPath = ""
		s.lastRaw = nil
		s.hasLast = false
		s.mu.Unlock()
		return false
	}
	s.mu.Lock()
	s.lastPath = path
	s.lastRaw = bytes.Clone(raw)
	s.hasLast = true
	s.mu.Unlock()
	return true
}

// Save atomically writes v as JSON unless the bytes match the last loaded or saved snapshot.
func (s *StateFile) Save(v any) error {
	if s == nil {
		return nil
	}
	path := StateFilePath(s.filename)
	if path == "" {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasLast && s.lastPath == path && bytes.Equal(s.lastRaw, raw) {
		return nil
	}
	if err := WriteFileAtomic(path, "."+s.filename+"-*.tmp", raw); err != nil {
		return err
	}
	s.lastPath = path
	s.lastRaw = raw
	s.hasLast = true
	return nil
}

// HashSecret returns a short non-reversible hex digest over NUL-joined secret parts
// so persisted cache metadata can be invalidated when credentials change.
func HashSecret(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// MatchSessionBranchForKey returns the first live session branch containing key
// as a whole case-insensitive token.
func MatchSessionBranchForKey(ctx *ContourContext, key string) string {
	if ctx == nil || key == "" {
		return ""
	}
	upperKey := strings.ToUpper(key)
	for _, s := range ctx.Sessions {
		branch := strings.TrimSpace(s.Branch)
		if branch == "" {
			continue
		}
		if containsKeyToken(strings.ToUpper(branch), upperKey) {
			return branch
		}
	}
	return ""
}

func containsKeyToken(haystack, needle string) bool {
	isWord := func(b byte) bool {
		return (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
	}
	for start := 0; start < len(haystack); {
		idx := strings.Index(haystack[start:], needle)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(needle)
		leftOK := pos == 0 || !isWord(haystack[pos-1])
		rightOK := end == len(haystack) || !isWord(haystack[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
	return false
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
