package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"aacpanel/internal/action"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

// helperStart preserves the caller separately from the map's visual parent:
// a helper in another project still owes its opening session a report.
//
// The options of one start, under codex, are read for the agent that starts,
// known only here: the one the call named, laid over the launch already, or
// else the map's. Codex takes them all for its thread. Claude takes the model
// and the effort into the launch of this start, checked as the map checks its
// own values, and the journal names them, since the launch is not journaled;
// the map stays as it was, and keepStart keeps them for the session.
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
	agent, err := launchAgent(p.Launch)
	if err != nil {
		return err
	}
	if agent == schema.AgentCodex {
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
			journal[key] = value
		}
	}
	p.Launch, err = withStart(p.Launch, store.SessionStart{Model: start.Model, Effort: start.Effort})
	return err
}

// launchAgent is the agent a launch starts, empty for claude's default.
func launchAgent(raw json.RawMessage) (string, error) {
	var launch struct{ Agent string }
	if len(raw) == 0 {
		return "", nil
	}
	err := json.Unmarshal(raw, &launch)
	return launch.Agent, err
}

// withStart lays the model and the effort of one start over a launch. Only
// claude reads them: the launch of codex passes claude's keys over.
func withStart(raw json.RawMessage, start store.SessionStart) (json.RawMessage, error) {
	if start == (store.SessionStart{}) {
		return raw, nil
	}
	launch := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &launch); err != nil {
			return nil, fmt.Errorf("the launch of the project was not parsed: %w", err)
		}
	}
	if start.Model != "" {
		launch["model"] = start.Model
	}
	if start.Effort != "" {
		launch["effort"] = start.Effort
	}
	return json.Marshal(launch)
}

// keepStart records under the name a Claude session came up under the model
// and the effort its start was given, as the journal of the open names them.
// A restart, a move and an automatic resume keep the name, and startOver lays
// them over the map again. A new session given none, and a resume someone
// asked for, drop the name's row: either is another session under the name
// than the one whose start it was. An automatic resume — a wake, a revive
// after a reboot — brings the same session back and leaves the row as it is.
func (s *Server) keepStart(ctx context.Context, req action.Request, resp action.Response, journal map[string]any, automatic bool) error {
	switch {
	case s.db == nil:
		return nil
	case req.Kind == action.SessionResume && (automatic || req.Agent == action.ResumeCodex):
		return nil
	case req.Kind != action.SessionOpen && req.Kind != action.SessionResume:
		return nil
	}
	if req.Project != nil {
		if agent, err := launchAgent(req.Project.Launch); err != nil || agent == schema.AgentCodex {
			return err
		}
	}
	name := resp.Session
	if name == "" {
		name = req.Target
	}
	if name == "" {
		return nil
	}
	var start store.SessionStart
	if req.Kind == action.SessionOpen {
		start.Model, _ = journal["model"].(string)
		start.Effort, _ = journal["effort"].(string)
	}
	host, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return err
	}
	return s.db.KeepSessionStart(ctx, host, name, start)
}

// startOver lays the start kept under a session's name over the launch it
// comes back with from the map.
func (s *Server) startOver(ctx context.Context, name string, raw json.RawMessage) (json.RawMessage, error) {
	if s.db == nil || name == "" {
		return raw, nil
	}
	host, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return nil, err
	}
	start, err := s.db.SessionStartOf(ctx, host, name)
	if err != nil {
		return nil, err
	}
	return withStart(raw, start)
}
