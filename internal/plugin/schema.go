// Package plugin defines the panel's plugin contract: manifest and view response
// schemas, deterministic directory hashing, a minimal stdio MCP client, tool
// reconciliation, static/live checks, and Go plugin scaffolding.
package plugin

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

const (
	// ManifestFile is the manifest filename read from a plugin directory without
	// executing any plugin code.
	ManifestFile = "aacpanel-plugin.json"

	// CurrentAPIVersion is the plugin contract version spoken by this panel build.
	// The panel accepts CurrentAPIVersion and CurrentAPIVersion - 1.
	CurrentAPIVersion = 1

	// DefaultPollTool is the MCP tool called to poll events when poll.tool is omitted.
	DefaultPollTool = "poll_events"

	schemaBaseURL = "https://aacpanel.dev/schema/v1/"
)

// View and response schema kind names.
const (
	KindList     = "list"
	KindCard     = "card"
	KindBoard    = "board"
	KindPipeline = "pipeline"
	KindTiles    = "tiles"
	KindToggle   = "toggle"
	KindChip     = "chip"
	KindEvents   = "events"
	KindOptions  = "options"
	KindNeeds    = "needs"
)

//go:embed schema/*.json
var SchemaFS embed.FS

var schemaFiles = []string{
	"common.schema.json",
	"manifest.schema.json",
	"list.schema.json",
	"card.schema.json",
	"board.schema.json",
	"pipeline.schema.json",
	"tiles.schema.json",
	"toggle.schema.json",
	"chip.schema.json",
	"events.schema.json",
	"options.schema.json",
	"needs.schema.json",
}

// SchemaNames returns the embedded JSON Schema filenames in load order.
func SchemaNames() []string {
	return slices.Clone(schemaFiles)
}

// SchemaBytes returns the raw JSON bytes of one embedded schema file.
func SchemaBytes(name string) ([]byte, error) {
	if !slices.Contains(schemaFiles, name) {
		return nil, fmt.Errorf("unknown plugin schema %q", name)
	}
	return SchemaFS.ReadFile("schema/" + name)
}

// denyLoader prevents schema compilation from ever reading host files or the network.
type denyLoader struct{}

func (denyLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("external schema reference %q is not allowed", url)
}

type compiledSchemas struct {
	manifest *jsonschema.Schema
	views    map[string]*jsonschema.Schema
	events   *jsonschema.Schema
	options  *jsonschema.Schema
	needs    *jsonschema.Schema
}

var (
	schemasOnce sync.Once
	schemasSet  *compiledSchemas
	schemasErr  error
	errPrinter  = message.NewPrinter(language.English)
)

func loadSchemas() (*compiledSchemas, error) {
	schemasOnce.Do(func() {
		compiler := jsonschema.NewCompiler()
		compiler.DefaultDraft(jsonschema.Draft2020)
		compiler.UseLoader(denyLoader{})
		for _, name := range schemaFiles {
			raw, err := SchemaFS.ReadFile("schema/" + name)
			if err != nil {
				schemasErr = fmt.Errorf("read embedded schema %s: %w", name, err)
				return
			}
			doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
			if err != nil {
				schemasErr = fmt.Errorf("parse embedded schema %s: %w", name, err)
				return
			}
			if err := compiler.AddResource(schemaBaseURL+name, doc); err != nil {
				schemasErr = fmt.Errorf("register embedded schema %s: %w", name, err)
				return
			}
		}
		compile := func(name string) (*jsonschema.Schema, error) {
			s, err := compiler.Compile(schemaBaseURL + name)
			if err != nil {
				return nil, fmt.Errorf("compile embedded schema %s: %w", name, err)
			}
			return s, nil
		}
		manifest, err := compile("manifest.schema.json")
		if err != nil {
			schemasErr = err
			return
		}
		views := make(map[string]*jsonschema.Schema, 7)
		for _, kindName := range []string{KindList, KindCard, KindBoard, KindPipeline, KindTiles, KindToggle, KindChip} {
			s, err := compile(kindName + ".schema.json")
			if err != nil {
				schemasErr = err
				return
			}
			views[kindName] = s
		}
		events, err := compile("events.schema.json")
		if err != nil {
			schemasErr = err
			return
		}
		options, err := compile("options.schema.json")
		if err != nil {
			schemasErr = err
			return
		}
		needs, err := compile("needs.schema.json")
		if err != nil {
			schemasErr = err
			return
		}
		schemasSet = &compiledSchemas{
			manifest: manifest,
			views:    views,
			events:   events,
			options:  options,
			needs:    needs,
		}
	})
	return schemasSet, schemasErr
}

// FieldError names one failing field path and the reason it was rejected.
type FieldError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (f FieldError) String() string {
	return f.Path + ": " + f.Message
}

// ValidationError collects every field error produced for a manifest or response.
type ValidationError struct {
	Target string
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.String()
	}
	return fmt.Sprintf("invalid %s: %s", e.Target, strings.Join(parts, "; "))
}

// ValidateView checks a JSON response payload against the schema for kind
// (list, card, board, pipeline, tiles, toggle, or chip).
func ValidateView(kindName string, raw []byte) error {
	set, err := loadSchemas()
	if err != nil {
		return err
	}
	sch, ok := set.views[kindName]
	if !ok {
		return fmt.Errorf("unknown plugin view kind %q", kindName)
	}
	if err := validateAgainst(kindName+" view", sch, raw); err != nil {
		return err
	}
	if kindName == KindBoard {
		return validateBoardSemantics(raw)
	}
	return nil
}

func validateBoardSemantics(raw []byte) error {
	var payload struct {
		Filters *struct {
			Items []struct {
				ID     string `json:"id"`
				Active bool   `json:"active"`
			} `json:"items"`
		} `json:"filters"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Filters == nil {
		return nil
	}
	var errs []FieldError
	seen := make(map[string]bool, len(payload.Filters.Items))
	activeSeen := false
	for i, item := range payload.Filters.Items {
		if seen[item.ID] {
			errs = append(errs, FieldError{
				Path:    fmt.Sprintf("filters.items[%d].id", i),
				Message: fmt.Sprintf("duplicate filter id %q", item.ID),
			})
		}
		seen[item.ID] = true
		if item.Active {
			if activeSeen {
				errs = append(errs, FieldError{
					Path:    fmt.Sprintf("filters.items[%d].active", i),
					Message: "at most one filter may be active",
				})
			}
			activeSeen = true
		}
	}
	if len(errs) > 0 {
		return &ValidationError{Target: "board view", Fields: errs}
	}
	return nil
}

// ValidateEvents checks a JSON event-poll response against events.schema.json.
func ValidateEvents(raw []byte) error {
	set, err := loadSchemas()
	if err != nil {
		return err
	}
	return validateAgainst("events response", set.events, raw)
}

// ValidateOptions checks a JSON dynamic settings options response against
// options.schema.json and verifies that option values are unique.
func ValidateOptions(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return &ValidationError{
			Target: "options response",
			Fields: []FieldError{{Path: "$", Message: "options tool returned no structuredContent"}},
		}
	}
	set, err := loadSchemas()
	if err != nil {
		return err
	}
	if err := validateAgainst("options response", set.options, raw); err != nil {
		return err
	}
	var payload struct {
		Options []struct {
			Value string `json:"value"`
		} `json:"options"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return &ValidationError{
			Target: "options response",
			Fields: []FieldError{{Path: "$", Message: "invalid JSON: " + err.Error()}},
		}
	}
	seen := make(map[string]bool, len(payload.Options))
	var dups []FieldError
	for i, opt := range payload.Options {
		if seen[opt.Value] {
			dups = append(dups, FieldError{
				Path:    fmt.Sprintf("options[%d].value", i),
				Message: fmt.Sprintf("duplicate option value %q", opt.Value),
			})
			continue
		}
		seen[opt.Value] = true
	}
	if len(dups) > 0 {
		return &ValidationError{Target: "options response", Fields: dups}
	}
	return nil
}

// ValidateNeeds checks an action structuredContent payload requesting extra
// fields against needs.schema.json, ensures every required entry names a
// declared property, and compiles inputSchema as Draft 2020-12 JSON Schema.
func ValidateNeeds(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return &ValidationError{
			Target: "needs response",
			Fields: []FieldError{{Path: "$", Message: "action returned no structuredContent"}},
		}
	}
	set, err := loadSchemas()
	if err != nil {
		return err
	}
	if err := validateAgainst("needs response", set.needs, raw); err != nil {
		return err
	}
	var payload struct {
		Needs struct {
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"needs"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return &ValidationError{
			Target: "needs response",
			Fields: []FieldError{{Path: "$", Message: "invalid JSON: " + err.Error()}},
		}
	}
	props, _ := payload.Needs.InputSchema["properties"].(map[string]any)
	var errs []FieldError
	if reqRaw, ok := payload.Needs.InputSchema["required"].([]any); ok {
		for i, item := range reqRaw {
			key, ok := item.(string)
			if !ok {
				continue
			}
			if _, exists := props[key]; !exists {
				errs = append(errs, FieldError{
					Path:    fmt.Sprintf("needs.inputSchema.required[%d]", i),
					Message: fmt.Sprintf("required field %q is not defined in properties", key),
				})
			}
		}
	}
	if _, err := compileObjectSchema(payload.Needs.InputSchema, "https://aacpanel.dev/plugin/needs-input.schema.json"); err != nil {
		errs = append(errs, FieldError{
			Path:    "needs.inputSchema",
			Message: fmt.Sprintf("invalid JSON Schema: %v", err),
		})
	}
	if len(errs) > 0 {
		return &ValidationError{Target: "needs response", Fields: errs}
	}
	return nil
}

// ValidateActionResult validates action structuredContent when it contains a
// "needs" key, leaving other action structured payloads untouched.
func ValidateActionResult(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil
	}
	if _, hasNeeds := obj["needs"]; !hasNeeds {
		return nil
	}
	return ValidateNeeds(trimmed)
}

func validateAgainst(target string, sch *jsonschema.Schema, raw []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return &ValidationError{
			Target: target,
			Fields: []FieldError{{Path: "$", Message: "invalid JSON: " + err.Error()}},
		}
	}
	if err := sch.Validate(doc); err != nil {
		return &ValidationError{
			Target: target,
			Fields: extractFieldErrors(err),
		}
	}
	return nil
}

func extractFieldErrors(err error) []FieldError {
	var verr *jsonschema.ValidationError
	if !errors.As(err, &verr) {
		return []FieldError{{Path: "$", Message: err.Error()}}
	}
	var out []FieldError
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		switch k := e.ErrorKind.(type) {
		case *kind.Required:
			for _, prop := range k.Missing {
				out = append(out, FieldError{
					Path:    formatPath(append(slices.Clone(e.InstanceLocation), prop)),
					Message: "missing required property",
				})
			}
			return
		case *kind.AdditionalProperties:
			for _, prop := range k.Properties {
				out = append(out, FieldError{
					Path:    formatPath(append(slices.Clone(e.InstanceLocation), prop)),
					Message: "unexpected property",
				})
			}
			return
		case *kind.OneOf, *kind.AnyOf:
			// Descending into every failed branch buries the actual field path
			// under unrelated errors from branches the caller did not intend.
			out = append(out, FieldError{
				Path:    formatPath(e.InstanceLocation),
				Message: e.ErrorKind.LocalizedString(errPrinter),
			})
			return
		}
		if len(e.Causes) > 0 {
			for _, cause := range e.Causes {
				walk(cause)
			}
			return
		}
		out = append(out, FieldError{
			Path:    formatPath(e.InstanceLocation),
			Message: e.ErrorKind.LocalizedString(errPrinter),
		})
	}
	walk(verr)
	if len(out) == 0 {
		out = append(out, FieldError{Path: "$", Message: verr.Error()})
	}
	slices.SortFunc(out, func(a, b FieldError) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Message, b.Message)
	})
	return slices.Compact(out)
}

func formatPath(tokens []string) string {
	if len(tokens) == 0 {
		return "$"
	}
	var b strings.Builder
	for _, tok := range tokens {
		if _, err := strconv.Atoi(tok); err == nil {
			b.WriteByte('[')
			b.WriteString(tok)
			b.WriteByte(']')
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(tok)
	}
	return b.String()
}
