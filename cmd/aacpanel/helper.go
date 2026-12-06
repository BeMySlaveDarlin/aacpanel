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
	if agent == schema.AgentAgy {
		if err := schema.CheckAgyStart(*start); err != nil {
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

// pickAccount puts a new session on the account the open names over the one
// startOn picked by the binding: an account of the agent that starts, in the
// contour the project is of, named as the screens and session_open know it.
// Any other name is refused with the reason rather than started on the
// binding. The journal names the account only where it is not the binding's,
// and keepStart keeps it for the session then: a session opened on the bound
// account follows the binding as every other does.
func pickAccount(want *action.Project, found mapProject, params, journal map[string]any) error {
	raw, present := params["account"]
	if !present || raw == nil {
		return nil
	}
	name, _ := raw.(string)
	if name == "" {
		return fmt.Errorf("account must name an account of the contour the project is of")
	}
	agent := action.LaunchAgent(want.Launch)
	for _, a := range found.profile.Accounts {
		if a.Agent != agent || a.Name != name {
			continue
		}
		picked := startRef(found.profile.Name, a)
		if want.Account == nil || *want.Account != *picked {
			journal["account"] = name
		}
		want.Account, want.ConfigDir, want.Contour = picked, "", ""
		return nil
	}
	return fmt.Errorf("account %q is not a %s account of contour %s, which project %q is of", name, agent,
		found.profile.Name, found.project.Name)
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
	if start.Model == "" && start.Effort == "" {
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

// keepStart records under the name a Claude session came up under the model,
// the effort and the account its start was given, as the journal of the open
// names them: the account only where it is not the binding's, which pickAccount
// tells. A restart, a move and an automatic resume keep the name, and
// startOver lays them over the map again. A new session given none, and a
// resume someone asked for, drop the name's row: either is another session
// under the name than the one whose start it was. An automatic resume — a
// wake, a revive after a reboot — brings the same session back and leaves the
// row as it is.
func (s *Server) keepStart(ctx context.Context, req action.Request, resp action.Response, journal map[string]any, automatic bool) error {
	switch {
	case s.db == nil:
		return nil
	case req.Kind == action.SessionResume && (automatic || req.Agent == action.ResumeCodex || req.Agent == action.ResumeAgy):
		return nil
	case req.Kind != action.SessionOpen && req.Kind != action.SessionResume:
		return nil
	}
	if req.Project != nil {
		if agent, err := launchAgent(req.Project.Launch); err != nil || agent == schema.AgentCodex || agent == schema.AgentAgy {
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
		if account, _ := journal["account"].(string); account != "" && req.Project != nil && req.Project.Account != nil {
			start.AccountContour, start.Account = req.Project.Account.Contour, account
		}
	}
	host, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return err
	}
	return s.db.KeepSessionStart(ctx, host, name, start)
}

// noteGone puts into the journal of a start why the account of the session's
// own start was not laid over its binding.
func noteGone(journal map[string]any, gone string) {
	if gone != "" {
		journal["accountGone"] = gone
	}
}

// keptStart is the start kept under a session's name, empty where none is.
func (s *Server) keptStart(ctx context.Context, name string) (store.SessionStart, error) {
	if s.db == nil || name == "" {
		return store.SessionStart{}, nil
	}
	host, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return store.SessionStart{}, err
	}
	return s.db.SessionStartOf(ctx, host, name)
}

// startOver lays the start kept under a session's name over the project it
// comes back with from the map: the model and the effort over its launch, and
// the account of the start over the one startOn picked, while that account is
// still claude's in the contour the project is of. An account the map no
// longer holds there — deleted, or the project moved to another contour — is
// not laid over the binding in silence: the session starts on the binding,
// and the note returned says why, for the journal of the start.
func (s *Server) startOver(ctx context.Context, name string, want *action.Project, found mapProject) (string, error) {
	start, err := s.keptStart(ctx, name)
	if err != nil {
		return "", err
	}
	if want.Launch, err = withStart(want.Launch, start); err != nil || start.Account == "" {
		return "", err
	}
	if start.AccountContour == found.profile.Name {
		for _, a := range found.profile.Accounts {
			if a.Agent == schema.AgentClaude && a.Name == start.Account {
				want.Account = startRef(found.profile.Name, a)
				want.ConfigDir, want.Contour = "", ""
				return "", nil
			}
		}
	}
	return fmt.Sprintf("account %s of contour %s, which the session was opened on, is not a claude account of "+
		"contour %s that project %q is of any more: the session starts on the account the map binds",
		start.Account, start.AccountContour, found.profile.Name, found.project.Name), nil
}
