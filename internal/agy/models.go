package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/hostpaths"
)

// effortOrder is the canonical display order of thinking levels.
var effortOrder = []string{"low", "medium", "high", "xhigh", "max"}

// effortSuffixes are ordered longest-first so "-xhigh" matches before "-high".
var effortSuffixes = []string{"-xhigh", "-medium", "-high", "-low", "-max"}

// IsGeminiModel reports whether a model identifier belongs to Gemini (including
// Orchestrator) rather than a third-party model exposed by agy such as claude-*.
func IsGeminiModel(id string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(id)), "gemini-")
}

// SplitModelID splits a flat agy model id such as "gemini-4-neon-xhigh" into
// its base model ("gemini-4-neon") and thinking level ("xhigh"). Models without
// a thinking-level suffix (such as "gemini-pro-orchestrator-neon") return an
// empty effort.
func SplitModelID(id string) (base, effort string) {
	id = strings.TrimSpace(id)
	lower := strings.ToLower(id)
	for _, suf := range effortSuffixes {
		if strings.HasSuffix(lower, suf) && len(id) > len(suf) {
			return id[:len(id)-len(suf)], suf[1:]
		}
	}
	return id, ""
}

// FilterConfigOptions removes non-Gemini models from the "model" selector while
// preserving all other ACP config options unchanged.
func FilterConfigOptions(opts []ConfigOption) []ConfigOption {
	if len(opts) == 0 {
		return []ConfigOption{}
	}
	out := make([]ConfigOption, 0, len(opts))
	for _, opt := range opts {
		cp := opt
		if opt.ID == "model" {
			kept := make([]ConfigChoice, 0, len(opt.Options))
			for _, choice := range opt.Options {
				if IsGeminiModel(choice.Value) {
					kept = append(kept, choice)
				}
			}
			cp.Options = kept
		} else if opt.Options == nil {
			cp.Options = []ConfigChoice{}
		} else {
			cp.Options = slices.Clone(opt.Options)
		}
		out = append(out, cp)
	}
	return out
}

// AvailableModel is one entry in ACP's models.availableModels list.
type AvailableModel struct {
	ModelID string `json:"modelId"`
	Name    string `json:"name"`
}

// ModelsFromSession builds the grouped Gemini-only model catalog from ACP's
// availableModels and configOptions. Third-party models (claude-*) are omitted.
func ModelsFromSession(avail []AvailableModel, opts []ConfigOption) []Model {
	labelByBase := map[string]string{}
	var configBases []ConfigChoice
	for _, opt := range opts {
		if opt.ID != "model" {
			continue
		}
		for _, c := range opt.Options {
			if IsGeminiModel(c.Value) {
				labelByBase[c.Value] = c.Name
				configBases = append(configBases, c)
			}
		}
	}

	var order []string
	byBase := map[string]*Model{}
	add := func(base, name, effort string) {
		m, ok := byBase[base]
		if !ok {
			if nice := labelByBase[base]; nice != "" {
				name = nice
			}
			if name == "" {
				name = base
			}
			m = &Model{Model: base, Name: name, Efforts: []string{}}
			byBase[base] = m
			order = append(order, base)
		}
		if effort != "" {
			if m.Effort == "" {
				m.Effort = effort
			}
			if !slices.Contains(m.Efforts, effort) {
				m.Efforts = append(m.Efforts, effort)
			}
		}
	}

	for _, a := range avail {
		if !IsGeminiModel(a.ModelID) {
			continue
		}
		base, effort := SplitModelID(a.ModelID)
		name := a.Name
		if effort != "" {
			name = stripEffortLabel(name)
		}
		add(base, name, effort)
	}
	for _, c := range configBases {
		base, effort := SplitModelID(c.Value)
		add(base, c.Name, effort)
	}

	out := make([]Model, 0, len(order))
	for _, base := range order {
		m := byBase[base]
		sortEfforts(m.Efforts)
		out = append(out, *m)
	}
	return out
}

// ParseModelsOutput parses the text output of `agy models`, stripping spinner
// carriage returns, filtering to Gemini models, and grouping thinking levels
// under each base model.
func ParseModelsOutput(stdout string) []Model {
	var avail []AvailableModel
	for _, rawLine := range strings.Split(stdout, "\n") {
		if i := strings.LastIndexByte(rawLine, '\r'); i >= 0 {
			rawLine = rawLine[i+1:]
		}
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		id, rest, _ := strings.Cut(line, " ")
		if tab := strings.IndexByte(line, '\t'); tab >= 0 && (id == line || tab < len(id)) {
			id, rest, _ = strings.Cut(line, "\t")
		}
		id = strings.TrimSpace(id)
		if !IsGeminiModel(id) {
			continue
		}
		avail = append(avail, AvailableModel{ModelID: id, Name: strings.TrimSpace(rest)})
	}
	return ModelsFromSession(avail, nil)
}

func stripEffortLabel(name string) string {
	trimmed := strings.TrimSpace(name)
	i := strings.LastIndex(trimmed, " (")
	if i <= 0 || !strings.HasSuffix(trimmed, ")") {
		return trimmed
	}
	tag := strings.ToLower(strings.TrimSpace(trimmed[i+2 : len(trimmed)-1]))
	switch tag {
	case "low", "medium", "high", "xhigh", "extra", "max":
		return strings.TrimSpace(trimmed[:i])
	default:
		return trimmed
	}
}

func sortEfforts(efforts []string) {
	rank := func(e string) int {
		if i := slices.Index(effortOrder, e); i >= 0 {
			return i
		}
		return len(effortOrder)
	}
	slices.SortStableFunc(efforts, func(a, b string) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
}

// ModelCache is the Gemini model catalog persisted from the latest ACP
// handshake or `agy models` poll so screens can show choices with no live
// session running.
type ModelCache struct {
	At     int64   `json:"at"`
	Models []Model `json:"models"`
}

// ModelsPath is where the latest Gemini model catalog is stored on disk.
func ModelsPath() string {
	return filepath.Join(hostpaths.Stream(), "agy-models.json")
}

// KeepModels writes the Gemini model catalog atomically.
func KeepModels(models []Model, now time.Time) error {
	if len(models) == 0 {
		return nil
	}
	body, err := json.Marshal(ModelCache{At: now.Unix(), Models: models})
	if err != nil {
		return err
	}
	path := ModelsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agy-models-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ReadModels reads the last persisted Gemini model catalog, if any.
func ReadModels() ([]Model, bool) {
	raw, err := os.ReadFile(ModelsPath())
	if err != nil {
		return nil, false
	}
	var cache ModelCache
	if json.Unmarshal(raw, &cache) != nil || len(cache.Models) == 0 {
		return nil, false
	}
	out := make([]Model, 0, len(cache.Models))
	for _, m := range cache.Models {
		if !IsGeminiModel(m.Model) {
			continue
		}
		if m.Efforts == nil {
			m.Efforts = []string{}
		}
		out = append(out, m)
	}
	return out, len(out) > 0
}
