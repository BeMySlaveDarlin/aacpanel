package plugin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const maxManifestBytes = 1 << 20

var (
	toolNamePattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	networkHostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)
)

// SettingsOptionSpec describes one dynamic settings option tool declared by x-options.
type SettingsOptionSpec struct {
	Tool    string
	Secrets bool
}

// NetworkSettingField describes one string setting marked x-network: true.
type NetworkSettingField struct {
	Field string `json:"field"`
	Title string `json:"title"`
}

// NetworkSettingHost reports the resolved host from a configured x-network setting.
type NetworkSettingHost struct {
	Field string `json:"field"`
	Host  string `json:"host"`
}

// ValidateNetworkURL parses raw as an http or https URL with a host and no
// embedded credentials, returning the normalized lowercase host[:port].
func ValidateNetworkURL(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("must be an http(s) URL with a host")
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return "", errors.New("must not contain whitespace")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("URL scheme must be http or https")
	}
	if u.User != nil {
		return "", errors.New("URL must not include credentials")
	}
	hostname := u.Hostname()
	if hostname == "" {
		return "", errors.New("URL must include a host")
	}
	if portStr := u.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return "", fmt.Errorf("invalid port %q", portStr)
		}
	}
	if net.ParseIP(hostname) == nil && !networkHostPattern.MatchString(hostname) {
		return "", fmt.Errorf("invalid host %q", hostname)
	}
	return strings.ToLower(u.Host), nil
}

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
// FilterValues names the read-only tool that suggests values for the view's
// filter fields; only list and board views take it.
type ViewSpec struct {
	ID           string       `json:"id"`
	Title        string       `json:"title,omitempty"`
	Kind         string       `json:"kind"`
	Tool         string       `json:"tool"`
	Tab          bool         `json:"tab,omitempty"`
	Open         string       `json:"open,omitempty"`
	Refresh      *RefreshSpec `json:"refresh,omitempty"`
	FilterValues string       `json:"filterValues,omitempty"`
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

// FilterValuesTools returns the sorted, deduplicated filter values tools
// declared on views; several views may share one.
func (m *Manifest) FilterValuesTools() []string {
	var out []string
	for _, v := range m.Views {
		if v.FilterValues != "" && !slices.Contains(out, v.FilterValues) {
			out = append(out, v.FilterValues)
		}
	}
	slices.Sort(out)
	return out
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

// SettingsOption returns the x-options spec declared on settings.properties[field].
// Secrets defaults to true when omitted.
func (m *Manifest) SettingsOption(field string) (SettingsOptionSpec, bool) {
	if m == nil || len(m.Settings) == 0 || field == "" {
		return SettingsOptionSpec{}, false
	}
	props, ok := m.Settings["properties"].(map[string]any)
	if !ok {
		return SettingsOptionSpec{}, false
	}
	prop, ok := props[field].(map[string]any)
	if !ok {
		return SettingsOptionSpec{}, false
	}
	xopt, ok := prop["x-options"].(map[string]any)
	if !ok {
		return SettingsOptionSpec{}, false
	}
	tool, ok := xopt["tool"].(string)
	if !ok || tool == "" {
		return SettingsOptionSpec{}, false
	}
	needSecrets := true
	if v, ok := xopt["secrets"].(bool); ok {
		needSecrets = v
	}
	return SettingsOptionSpec{Tool: tool, Secrets: needSecrets}, true
}

// SettingsOptionTool returns the x-options tool declared on settings.properties[field].
func (m *Manifest) SettingsOptionTool(field string) (string, bool) {
	spec, ok := m.SettingsOption(field)
	if !ok {
		return "", false
	}
	return spec.Tool, true
}

// ToolAllowsMissingSecrets reports whether any settings property declares tool
// via x-options with secrets: false.
func (m *Manifest) ToolAllowsMissingSecrets(tool string) bool {
	if m == nil || len(m.Settings) == 0 || tool == "" {
		return false
	}
	props, ok := m.Settings["properties"].(map[string]any)
	if !ok {
		return false
	}
	for _, rawProp := range props {
		prop, ok := rawProp.(map[string]any)
		if !ok {
			continue
		}
		xopt, ok := prop["x-options"].(map[string]any)
		if !ok {
			continue
		}
		t, _ := xopt["tool"].(string)
		needSecrets, hasSecrets := xopt["secrets"].(bool)
		if t == tool && hasSecrets && !needSecrets {
			return true
		}
	}
	return false
}

// NetworkSettingFields returns the sorted list of string settings properties
// marked x-network: true.
func (m *Manifest) NetworkSettingFields() []NetworkSettingField {
	out := []NetworkSettingField{}
	if m == nil || len(m.Settings) == 0 {
		return out
	}
	props, ok := m.Settings["properties"].(map[string]any)
	if !ok {
		return out
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, field := range keys {
		prop, ok := props[field].(map[string]any)
		if !ok {
			continue
		}
		typ, _ := prop["type"].(string)
		if typ != "string" {
			continue
		}
		if flag, ok := prop["x-network"].(bool); !ok || !flag {
			continue
		}
		title, _ := prop["title"].(string)
		title = strings.TrimSpace(title)
		if title == "" {
			title = field
		}
		out = append(out, NetworkSettingField{Field: field, Title: title})
	}
	return out
}

// NetworkSettingHosts returns the resolved hosts for all configured x-network
// string settings in settings.
func (m *Manifest) NetworkSettingHosts(settings map[string]any) []NetworkSettingHost {
	out := []NetworkSettingHost{}
	for _, f := range m.NetworkSettingFields() {
		raw, ok := settings[f.Field].(string)
		if !ok || raw == "" {
			continue
		}
		host, err := ValidateNetworkURL(raw)
		if err != nil {
			continue
		}
		out = append(out, NetworkSettingHost{Field: f.Field, Host: host})
	}
	return out
}

// SettingsOptionTools returns the sorted, deduplicated list of all x-options
// tool names declared under settings.properties.
func (m *Manifest) SettingsOptionTools() []string {
	if m == nil || len(m.Settings) == 0 {
		return nil
	}
	props, ok := m.Settings["properties"].(map[string]any)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, rawProp := range props {
		prop, ok := rawProp.(map[string]any)
		if !ok {
			continue
		}
		xopt, ok := prop["x-options"].(map[string]any)
		if !ok {
			continue
		}
		tool, ok := xopt["tool"].(string)
		if !ok || tool == "" || seen[tool] {
			continue
		}
		seen[tool] = true
		out = append(out, tool)
	}
	slices.Sort(out)
	return out
}

// HasSettingsOptionTool reports whether tool is declared via x-options on any
// settings property.
func (m *Manifest) HasSettingsOptionTool(tool string) bool {
	if tool == "" {
		return false
	}
	return slices.Contains(m.SettingsOptionTools(), tool)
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

	for i, v := range m.Views {
		if v.FilterValues == "" {
			continue
		}
		path := fmt.Sprintf("views[%d].filterValues", i)
		if v.Kind != KindList && v.Kind != KindBoard {
			add(path, "filterValues is only allowed on list and board views")
		}
		if prev, clash := readOnlyTools[v.FilterValues]; clash {
			add(path, fmt.Sprintf("tool %q collides with read-only declaration %s", v.FilterValues, prev))
		}
		if actionTools[v.FilterValues] {
			add(path, fmt.Sprintf("tool %q collides with action declaration", v.FilterValues))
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
		if _, hasRootXOpt := m.Settings["x-options"]; hasRootXOpt {
			add("settings.x-options", "x-options is only allowed on properties of type string or array of string")
		}
		if _, hasRootXNet := m.Settings["x-network"]; hasRootXNet {
			add("settings.x-network", "x-network is only allowed on string properties")
		}
		if props, ok := m.Settings["properties"].(map[string]any); ok {
			propKeys := make([]string, 0, len(props))
			for k := range props {
				propKeys = append(propKeys, k)
			}
			slices.Sort(propKeys)
			for _, field := range propKeys {
				prop, ok := props[field].(map[string]any)
				if !ok {
					continue
				}
				if rawXNet, hasXNet := prop["x-network"]; hasXNet {
					path := "settings.properties." + field + ".x-network"
					typ, _ := prop["type"].(string)
					if typ != "string" {
						add(path, "x-network is only allowed on string properties")
					} else if _, ok := rawXNet.(bool); !ok {
						add(path, "x-network must be a boolean")
					}
				}
				rawXOpt, hasXOpt := prop["x-options"]
				if !hasXOpt {
					continue
				}
				path := "settings.properties." + field + ".x-options"
				if !isStringOrStringArraySchema(prop) {
					add(path, "x-options is only allowed on string or array of string properties")
					continue
				}
				xopt, ok := rawXOpt.(map[string]any)
				if !ok {
					add(path, "x-options must be an object with a non-empty tool name")
					continue
				}
				extraKeys := make([]string, 0, len(xopt))
				for k := range xopt {
					if k != "tool" && k != "secrets" {
						extraKeys = append(extraKeys, k)
					}
				}
				slices.Sort(extraKeys)
				for _, k := range extraKeys {
					add(path+"."+k, "unexpected property")
				}
				if rawSecrets, hasSecrets := xopt["secrets"]; hasSecrets {
					if _, ok := rawSecrets.(bool); !ok {
						add(path+".secrets", "secrets must be a boolean")
					}
				}
				rawTool, hasTool := xopt["tool"]
				if !hasTool {
					add(path+".tool", "missing required property")
					continue
				}
				tool, ok := rawTool.(string)
				if !ok || tool == "" {
					add(path+".tool", "tool must be a non-empty string")
					continue
				}
				if !toolNamePattern.MatchString(tool) {
					add(path+".tool", fmt.Sprintf("invalid tool name %q", tool))
					continue
				}
				if prev, clash := readOnlyTools[tool]; clash {
					add(path+".tool", fmt.Sprintf("tool %q collides with read-only declaration %s", tool, prev))
				}
				if actionTools[tool] {
					add(path+".tool", fmt.Sprintf("tool %q collides with action declaration", tool))
				}
			}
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

func isStringOrStringArraySchema(prop map[string]any) bool {
	typ, _ := prop["type"].(string)
	switch typ {
	case "string":
		return true
	case "array":
		items, ok := prop["items"].(map[string]any)
		if !ok {
			return false
		}
		itemType, _ := items["type"].(string)
		return itemType == "string"
	default:
		return false
	}
}

func compileSettingsSchema(settings map[string]any) (*jsonschema.Schema, error) {
	return compileObjectSchema(settings, "https://aacpanel.dev/plugin/settings.schema.json")
}

func compileObjectSchema(schema map[string]any, schemaURL string) (*jsonschema.Schema, error) {
	raw, err := marshalJSON(schema)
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
	if err := c.AddResource(schemaURL, doc); err != nil {
		return nil, err
	}
	return c.Compile(schemaURL)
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
	if err := validateAgainst("settings", sch, raw); err != nil {
		return err
	}
	netFields := m.NetworkSettingFields()
	if len(netFields) == 0 {
		return nil
	}
	required := map[string]bool{}
	if rawReq, ok := m.Settings["required"].([]any); ok {
		for _, item := range rawReq {
			if name, ok := item.(string); ok {
				required[name] = true
			}
		}
	}
	var netErrs []FieldError
	for _, f := range netFields {
		rawVal, ok := obj[f.Field]
		if !ok || rawVal == nil {
			continue
		}
		strVal, _ := rawVal.(string)
		if strVal == "" {
			if required[f.Field] {
				netErrs = append(netErrs, FieldError{Path: f.Field, Message: "must be an http(s) URL with a host"})
			}
			continue
		}
		if _, err := ValidateNetworkURL(strVal); err != nil {
			netErrs = append(netErrs, FieldError{Path: f.Field, Message: err.Error()})
		}
	}
	if len(netErrs) > 0 {
		slices.SortFunc(netErrs, func(a, b FieldError) int { return strings.Compare(a.Path, b.Path) })
		return &ValidationError{Target: "settings", Fields: netErrs}
	}
	return nil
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
