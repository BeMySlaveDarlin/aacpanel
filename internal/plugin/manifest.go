package plugin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const maxManifestBytes = 1 << 20

// ErrUnsupportedAPIVersion marks a manifest whose apiVersion this panel build
// does not accept.
var ErrUnsupportedAPIVersion = errors.New("unsupported plugin apiVersion")

// Manifest describes a plugin read from aacpanel-plugin.json without executing
// any plugin code.
type Manifest struct {
	APIVersion  int               `json:"apiVersion"`
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	Icons       map[string]string `json:"icons,omitempty"`
	Chip        *ChipSpec         `json:"chip,omitempty"`
	Server      ServerSpec        `json:"server"`
	Network     []string          `json:"network,omitempty"`
	Secrets     []SecretSpec      `json:"secrets,omitempty"`
	Settings    map[string]any    `json:"settings,omitempty"`
	Views       []ViewSpec        `json:"views,omitempty"`
	Pages       []PageSpec        `json:"pages,omitempty"`
	Actions     []ActionSpec      `json:"actions,omitempty"`
	Events      []EventSpec       `json:"events,omitempty"`
	Poll        *PollSpec         `json:"poll,omitempty"`
}

// ChipSpec declares the contour chip tool and optional refresh policy.
type ChipSpec struct {
	Tool    string       `json:"tool"`
	Refresh *RefreshSpec `json:"refresh,omitempty"`
}

// RefreshSpec controls when the panel refreshes a view or chip.
type RefreshSpec struct {
	OnOpen   bool `json:"onOpen,omitempty"`
	EveryMin int  `json:"everyMin,omitempty"`
}

// ServerSpec defines how the stdio MCP server process is started.
type ServerSpec struct {
	Command []string `json:"command"`
}

// SecretSpec declares a credential entered in instance settings on the host.
type SecretSpec struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Hint     string `json:"hint,omitempty"`
	Required bool   `json:"required,omitempty"`
}

// ViewSpec declares a panel-rendered view backed by a read-only MCP tool.
type ViewSpec struct {
	ID      string       `json:"id"`
	Title   string       `json:"title,omitempty"`
	Kind    string       `json:"kind"`
	Tool    string       `json:"tool"`
	Tab     bool         `json:"tab,omitempty"`
	Open    string       `json:"open,omitempty"`
	Refresh *RefreshSpec `json:"refresh,omitempty"`
}

// PageSpec declares a sandboxed MCP Apps HTML page served over ui://.
type PageSpec struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Resource string `json:"resource"`
}

// ActionSpec declares a tool that performs an operation on behalf of the user
// or an agent.
type ActionSpec struct {
	Tool    string `json:"tool"`
	Title   string `json:"title"`
	Changes bool   `json:"changes,omitempty"`
	Danger  bool   `json:"danger,omitempty"`
}

// EventSpec declares a pushable event kind.
type EventSpec struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Push  bool   `json:"push,omitempty"`
}

// PollSpec declares how frequently the panel wakes the plugin to check events.
type PollSpec struct {
	EveryMin int    `json:"everyMin"`
	Tool     string `json:"tool,omitempty"`
}

// PollTool returns the configured poll tool or DefaultPollTool when omitted.
func (m *Manifest) PollTool() string {
	if m.Poll == nil {
		return ""
	}
	if m.Poll.Tool != "" {
		return m.Poll.Tool
	}
	return DefaultPollTool
}

// ViewByID returns the declared view with id.
func (m *Manifest) ViewByID(id string) (ViewSpec, bool) {
	for _, v := range m.Views {
		if v.ID == id {
			return v, true
		}
	}
	return ViewSpec{}, false
}

// HasAction reports whether tool is declared in actions.
func (m *Manifest) HasAction(tool string) bool {
	for _, a := range m.Actions {
		if a.Tool == tool {
			return true
		}
	}
	return false
}

// HasEvent reports whether id is declared in events.
func (m *Manifest) HasEvent(id string) bool {
	for _, e := range m.Events {
		if e.ID == id {
			return true
		}
	}
	return false
}

// SupportsAPIVersion reports whether a panel speaking current accepts apiVersion.
// Panels accept the current contract version and the immediately preceding one.
func SupportsAPIVersion(apiVersion, current int) bool {
	if apiVersion < 1 || current < 1 {
		return false
	}
	return apiVersion == current || apiVersion == current-1
}

// ParseManifest validates raw JSON against manifest.schema.json, checks
// apiVersion compatibility, and enforces cross-field rules that JSON Schema
// alone does not express cleanly.
func ParseManifest(raw []byte) (*Manifest, error) {
	set, err := loadSchemas()
	if err != nil {
		return nil, err
	}
	if err := validateAgainst("manifest", set.manifest, raw); err != nil {
		return nil, err
	}
	var m Manifest
	dec := jsonNewStrictDecoder(raw)
	if err := dec.Decode(&m); err != nil {
		return nil, &ValidationError{
			Target: "manifest",
			Fields: []FieldError{{Path: "$", Message: err.Error()}},
		}
	}
	if !SupportsAPIVersion(m.APIVersion, CurrentAPIVersion) {
		reason := fmt.Sprintf("plugin requires apiVersion %d, panel supports %s", m.APIVersion, supportedVersionRange(CurrentAPIVersion))
		if m.APIVersion < CurrentAPIVersion-1 {
			reason = fmt.Sprintf("plugin apiVersion %d is too old, panel supports %s (plugin must be updated)", m.APIVersion, supportedVersionRange(CurrentAPIVersion))
		}
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedAPIVersion, reason)
	}
	if errs := validateManifestSemantics(&m); len(errs) > 0 {
		return nil, &ValidationError{Target: "manifest", Fields: errs}
	}
	return &m, nil
}

func supportedVersionRange(current int) string {
	if current <= 1 {
		return fmt.Sprintf("%d", current)
	}
	return fmt.Sprintf("%d and %d", current-1, current)
}

func validateManifestSemantics(m *Manifest) []FieldError {
	var errs []FieldError
	add := func(path, msg string) {
		errs = append(errs, FieldError{Path: path, Message: msg})
	}

	viewIDs := make(map[string]bool, len(m.Views))
	for i, v := range m.Views {
		if viewIDs[v.ID] {
			add(fmt.Sprintf("views[%d].id", i), fmt.Sprintf("duplicate view id %q", v.ID))
		}
		viewIDs[v.ID] = true
	}
	for i, v := range m.Views {
		if v.Open != "" && !viewIDs[v.Open] {
			add(fmt.Sprintf("views[%d].open", i), fmt.Sprintf("references unknown view %q", v.Open))
		}
	}

	seen := func(field, label string, items []string) {
		have := make(map[string]bool, len(items))
		for i, val := range items {
			if have[val] {
				add(fmt.Sprintf("%s[%d]", field, i), fmt.Sprintf("duplicate %s %q", label, val))
			}
			have[val] = true
		}
	}
	pageIDs := make([]string, len(m.Pages))
	for i, p := range m.Pages {
		pageIDs[i] = p.ID
	}
	seen("pages", "page id", pageIDs)

	secretIDs := make([]string, len(m.Secrets))
	for i, s := range m.Secrets {
		secretIDs[i] = s.ID
	}
	seen("secrets", "secret id", secretIDs)

	eventIDs := make([]string, len(m.Events))
	for i, e := range m.Events {
		eventIDs[i] = e.ID
	}
	seen("events", "event id", eventIDs)

	readOnlyTools := make(map[string]string)
	for i, v := range m.Views {
		if prev, dup := readOnlyTools[v.Tool]; dup {
			add(fmt.Sprintf("views[%d].tool", i), fmt.Sprintf("tool %q is already used by %s", v.Tool, prev))
		} else {
			readOnlyTools[v.Tool] = fmt.Sprintf("views[%d]", i)
		}
	}
	if m.Chip != nil {
		if prev, dup := readOnlyTools[m.Chip.Tool]; dup {
			add("chip.tool", fmt.Sprintf("tool %q is already used by %s", m.Chip.Tool, prev))
		} else {
			readOnlyTools[m.Chip.Tool] = "chip"
		}
	}
	if m.Poll != nil {
		pt := m.PollTool()
		if prev, dup := readOnlyTools[pt]; dup {
			add("poll.tool", fmt.Sprintf("tool %q is already used by %s", pt, prev))
		} else {
			readOnlyTools[pt] = "poll"
		}
	}

	actionTools := make(map[string]bool, len(m.Actions))
	for i, a := range m.Actions {
		if actionTools[a.Tool] {
			add(fmt.Sprintf("actions[%d].tool", i), fmt.Sprintf("duplicate action tool %q", a.Tool))
		}
		actionTools[a.Tool] = true
		if prev, clash := readOnlyTools[a.Tool]; clash {
			add(fmt.Sprintf("actions[%d].tool", i), fmt.Sprintf("tool %q collides with read-only declaration %s", a.Tool, prev))
		}
	}

	if m.Icon != "" {
		if err := validateRelPath(m.Icon); err != nil {
			add("icon", err.Error())
		}
	}
	iconKeys := make([]string, 0, len(m.Icons))
	for k := range m.Icons {
		iconKeys = append(iconKeys, k)
	}
	slices.Sort(iconKeys)
	for _, k := range iconKeys {
		if err := validateRelPath(m.Icons[k]); err != nil {
			add("icons."+k, err.Error())
		}
	}

	if len(m.Server.Command) > 0 {
		cmd0 := m.Server.Command[0]
		if strings.HasPrefix(cmd0, "/") || strings.Contains(cmd0, `\`) {
			add("server.command[0]", "command must be a relative path inside the plugin directory or a bare executable name")
		} else if strings.Contains(cmd0, "/") || strings.HasPrefix(cmd0, ".") {
			if err := validateRelPath(cmd0); err != nil {
				add("server.command[0]", err.Error())
			}
		}
	}

	if len(m.Settings) > 0 {
		if _, err := compileSettingsSchema(m.Settings); err != nil {
			add("settings", fmt.Sprintf("invalid JSON Schema: %v", err))
		}
	}

	slices.SortFunc(errs, func(a, b FieldError) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Message, b.Message)
	})
	return errs
}

func compileSettingsSchema(settings map[string]any) (*jsonschema.Schema, error) {
	raw, err := marshalJSON(settings)
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(denyLoader{})
	const url = "https://aacpanel.dev/plugin/settings.schema.json"
	if err := c.AddResource(url, doc); err != nil {
		return nil, err
	}
	return c.Compile(url)
}

// ValidateSettings checks instance settings against manifest.Settings.
// When the manifest declares no settings schema, only an empty object is accepted.
func ValidateSettings(m *Manifest, settings map[string]any) error {
	if m == nil {
		return errors.New("manifest is nil")
	}
	if len(m.Settings) == 0 {
		if len(settings) == 0 {
			return nil
		}
		errs := make([]FieldError, 0, len(settings))
		for k := range settings {
			errs = append(errs, FieldError{Path: k, Message: "plugin declares no settings schema"})
		}
		slices.SortFunc(errs, func(a, b FieldError) int { return strings.Compare(a.Path, b.Path) })
		return &ValidationError{Target: "settings", Fields: errs}
	}
	sch, err := compileSettingsSchema(m.Settings)
	if err != nil {
		return &ValidationError{
			Target: "settings",
			Fields: []FieldError{{Path: "$", Message: fmt.Sprintf("invalid settings schema: %v", err)}},
		}
	}
	obj := settings
	if obj == nil {
		obj = map[string]any{}
	}
	raw, err := marshalJSON(obj)
	if err != nil {
		return &ValidationError{
			Target: "settings",
			Fields: []FieldError{{Path: "$", Message: err.Error()}},
		}
	}
	return validateAgainst("settings", sch, raw)
}

func validateRelPath(p string) error {
	if p == "" {
		return errors.New("path must not be empty")
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, `\`) {
		return fmt.Errorf("path %q must be relative with forward slashes", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == ".." {
			return fmt.Errorf("path %q must stay inside the plugin directory", p)
		}
	}
	if filepath.Clean(filepath.FromSlash(p)) == "." {
		return fmt.Errorf("path %q must name a file inside the plugin directory", p)
	}
	return nil
}

// LoadManifest reads and validates aacpanel-plugin.json from dir without
// running any plugin code, and checks that declared icon files exist inside dir.
func LoadManifest(dir string) (*Manifest, error) {
	absDir, err := canonicalDir(dir)
	if err != nil {
		return nil, err
	}
	manifestPath, err := containedRegularFile(absDir, ManifestFile)
	if err != nil {
		return nil, fmt.Errorf("manifest %s: %w", ManifestFile, err)
	}
	f, err := os.Open(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", ManifestFile, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", ManifestFile, err)
	}
	if len(raw) > maxManifestBytes {
		return nil, fmt.Errorf("manifest %s exceeds %d bytes", ManifestFile, maxManifestBytes)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	var fileErrs []FieldError
	if m.Icon != "" {
		if _, err := containedRegularFile(absDir, m.Icon); err != nil {
			fileErrs = append(fileErrs, FieldError{Path: "icon", Message: err.Error()})
		}
	}
	iconKeys := make([]string, 0, len(m.Icons))
	for k := range m.Icons {
		iconKeys = append(iconKeys, k)
	}
	slices.Sort(iconKeys)
	for _, k := range iconKeys {
		if _, err := containedRegularFile(absDir, m.Icons[k]); err != nil {
			fileErrs = append(fileErrs, FieldError{Path: "icons." + k, Message: err.Error()})
		}
	}
	if len(fileErrs) > 0 {
		return nil, &ValidationError{Target: "manifest", Fields: fileErrs}
	}
	return m, nil
}

func canonicalDir(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("plugin directory path is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve plugin directory %q: %w", dir, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve plugin directory %q: %w", dir, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("stat plugin directory %q: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("plugin path %q is not a directory", dir)
	}
	return resolved, nil
}

func isWithin(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func containedRegularFile(absDir, relSlash string) (string, error) {
	if err := validateRelPath(relSlash); err != nil {
		return "", err
	}
	joined := filepath.Join(absDir, filepath.FromSlash(relSlash))
	if !isWithin(absDir, joined) {
		return "", fmt.Errorf("path %q escapes the plugin directory", relSlash)
	}
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", fmt.Errorf("missing file %q: %w", relSlash, err)
	}
	if !isWithin(absDir, resolved) {
		return "", fmt.Errorf("path %q resolves outside the plugin directory", relSlash)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("stat %q: %w", relSlash, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%q is not a regular file", relSlash)
	}
	return resolved, nil
}
