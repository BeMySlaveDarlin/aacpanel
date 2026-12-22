package plugin

import (
	"fmt"
	"slices"
	"strings"
)

// ReconcileError lists every mismatch between a plugin manifest and the server's
// tools/list response.
type ReconcileError struct {
	Problems []string
}

func (e *ReconcileError) Error() string {
	return "manifest does not match server tools/list: " + strings.Join(e.Problems, "; ")
}

// ReconcileTools verifies a strict match between manifest declarations (views,
// their filter values tools, chip, actions, and poll) and the tools advertised
// by tools/list. View, filter values, chip, and poll tools must declare
// annotations.readOnlyHint: true; actions marked changes must not declare
// readOnlyHint: true.
func ReconcileTools(m *Manifest, tools []MCPTool) error {
	var problems []string
	byName := make(map[string]MCPTool, len(tools))
	for _, t := range tools {
		if _, dup := byName[t.Name]; dup {
			problems = append(problems, fmt.Sprintf("server advertised duplicate tool %q", t.Name))
			continue
		}
		byName[t.Name] = t
	}

	declared := make(map[string]bool)
	requireReadOnly := func(role, toolName string) {
		declared[toolName] = true
		tool, ok := byName[toolName]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s tool %q is missing from server tools/list", role, toolName))
			return
		}
		if !isReadOnly(tool) {
			problems = append(problems, fmt.Sprintf("%s tool %q must set annotations.readOnlyHint to true", role, toolName))
		}
	}

	for _, v := range m.Views {
		requireReadOnly(fmt.Sprintf("view %q", v.ID), v.Tool)
	}
	if m.Chip != nil {
		requireReadOnly("chip", m.Chip.Tool)
	}
	if m.Poll != nil {
		requireReadOnly("poll", m.PollTool())
	}
	for _, fvTool := range m.FilterValuesTools() {
		requireReadOnly("filter values", fvTool)
	}
	// Settings option tools are checked at call time when absent so a missing
	// tool reports a clear error on demand instead of blocking plugin startup.
	for _, optTool := range m.SettingsOptionTools() {
		declared[optTool] = true
		if tool, ok := byName[optTool]; ok && !isReadOnly(tool) {
			problems = append(problems, fmt.Sprintf("settings option tool %q must set annotations.readOnlyHint to true", optTool))
		}
	}

	for _, a := range m.Actions {
		declared[a.Tool] = true
		tool, ok := byName[a.Tool]
		if !ok {
			problems = append(problems, fmt.Sprintf("action tool %q is missing from server tools/list", a.Tool))
			continue
		}
		if a.Changes && isReadOnly(tool) {
			problems = append(problems, fmt.Sprintf("action tool %q declares changes: true in manifest but readOnlyHint: true in server tools/list", a.Tool))
		}
	}

	var extra []string
	for name := range byName {
		if !declared[name] {
			extra = append(extra, name)
		}
	}
	slices.Sort(extra)
	for _, name := range extra {
		problems = append(problems, fmt.Sprintf("server tool %q is not declared in manifest", name))
	}

	if len(problems) > 0 {
		return &ReconcileError{Problems: problems}
	}
	return nil
}

func isReadOnly(tool MCPTool) bool {
	return tool.Annotations != nil && tool.Annotations.ReadOnlyHint != nil && *tool.Annotations.ReadOnlyHint
}
