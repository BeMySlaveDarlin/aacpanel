package main

import (
	"bytes"
	"encoding/json"
	"fmt"

	"aacpanel/internal/action"
	"aacpanel/internal/schema"
)

// helperStart preserves the caller separately from the map's visual parent:
// a helper in another project still owes its opening session a report.
//
// The options of one start, under codex, are read for the agent that starts,
// known only here: the one the call named, laid over the launch already, or
// else the map's. Codex takes them all for its thread. Claude takes the model
// and the effort into the launch of this start, checked as the map checks its
// own values, and the journal names them, since the launch is not journaled;
// the map stays as it was.
func helperStart(p *action.Project, params, journal map[string]any) error {
	if value, present := params["openedBy"]; present {
		var ok bool
		p.OpenedBy, ok = value.(string)
		if !ok || p.OpenedBy == "" {
			return fmt.Errorf("openedBy must name the calling conversation")
		}
	}
	value, present := params["codex"]
	if !present {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var start *action.CodexLaunch
	read := json.NewDecoder(bytes.NewReader(raw))
	read.DisallowUnknownFields()
	if err := read.Decode(&start); err != nil || start == nil {
		return fmt.Errorf("codex must hold model, effort, sandbox or writableRoots")
	}
	launch := map[string]any{}
	if len(p.Launch) > 0 {
		if err := json.Unmarshal(p.Launch, &launch); err != nil {
			return err
		}
	}
	if agent, _ := launch["agent"].(string); agent == schema.AgentCodex {
		if err := start.Validate(); err != nil {
			return err
		}
		p.Codex = start
		return nil
	}
	if err := schema.CheckClaudeStart(*start); err != nil {
		return err
	}
	for key, value := range map[string]string{"model": start.Model, "effort": start.Effort} {
		if value != "" {
			launch[key], journal[key] = value, value
		}
	}
	p.Launch, err = json.Marshal(launch)
	return err
}
