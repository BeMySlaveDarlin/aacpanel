package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/session"
	"aacpanel/internal/store"
	"aacpanel/internal/taskreg"
)

func convertAgentLabel(agent string) string {
	switch agent {
	case schema.AgentCodex:
		return "Codex"
	case schema.AgentAgy:
		return "Gemini"
	default:
		return "Claude Code"
	}
}

func convertCommand(targetAgent string) string {
	return fmt.Sprintf("The panel will convert this session to %s. ", convertAgentLabel(targetAgent)) + savePreparation +
		"Write a handoff with handoff_write so the new session can pick up where you left off. " +
		"Then call session_ready (mcp__aacpanel__session_ready), optionally with intent for the new session's first message, " +
		"and end the turn. Do not call session_restart or session_convert."
}

const convertReminder = "The panel is waiting for session_ready to convert this session. Finish saving the task registry and handoff with handoff_write, " +
	"commit completed work, and stop your background commands, agents, workflows and panel observers. Call session_ready, optionally with intent, and end the turn. " +
	"The panel will convert this session even if preparation is unfinished five minutes after this reminder. " +
	"Do not call session_restart or session_convert."

func convertWorkReminder(work string) string {
	return "Readiness was accepted, but this session still has " + work + " at work. Cleanly stop that work, then end the turn and wait. " +
		"The panel will convert this session even if that work is unfinished five minutes after this reminder. " +
		"Do not call session_restart or session_convert."
}

func convertMessage(text string) string {
	return action.PanelMessage(action.PanelSessionConvert, text)
}

func validConvertAgent(agent string) bool {
	return agent == schema.AgentClaude || agent == schema.AgentCodex || agent == schema.AgentAgy
}

func currentAgent(live host.LiveSession) string {
	if live.Agent == schema.AgentCodex || live.Agent == schema.AgentAgy {
		return live.Agent
	}
	return schema.AgentClaude
}

// convertSessionName keeps the human-visible session name across agent switches:
// a Codex thread carries its own name in Title when valid, while Claude and
// Gemini already live under their own name.
func convertSessionName(live host.LiveSession) string {
	if live.Agent == schema.AgentCodex {
		if title := strings.TrimSpace(live.Title); title != "" && action.ValidParent(title) == nil {
			return title
		}
	}
	return live.Name
}

// handoffIntent formats the standard opening message that points a new session
// at the handoff written by the old session.
func handoffIntent(title, key string) string {
	return fmt.Sprintf("Continue from the handoff “%s”: read it with handoff_read key=%s, then take its next step.", title, key)
}

// composeConvertIntent is the single place that builds what the new session
// receives after a conversion, so the handoff transfer algorithm can be swapped
// without changing the save-ready cycle or the executor.
func (s *Server) composeConvertIntent(ctx context.Context, live host.LiveSession, projectID int, readyIntent string, since time.Time, fallbackLaunch json.RawMessage) (string, error) {
	handoffSince := since
	if started, err := time.Parse(time.RFC3339Nano, live.StartedAt); err == nil && !started.IsZero() && (handoffSince.IsZero() || started.Before(handoffSince)) {
		handoffSince = started
	}
	var handoff *taskreg.Handoff
	if s.db != nil && projectID > 0 && live.SessionID != "" {
		h, err := s.db.SessionHandoff(ctx, projectID, live.SessionID, handoffSince)
		if err == nil {
			handoff = &h
		} else if !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
	}
	ready := strings.TrimSpace(readyIntent)
	if handoff != nil {
		base := handoffIntent(handoff.Title, handoff.Key)
		if ready == "" {
			return base, nil
		}
		if strings.Contains(ready, handoff.Key) {
			return ready, nil
		}
		return base + "\n\n" + ready, nil
	}
	if ready != "" {
		return ready, nil
	}
	var values map[string]any
	if len(fallbackLaunch) > 0 && json.Unmarshal(fallbackLaunch, &values) == nil {
		if text, _ := values["restartIntent"].(string); strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text), nil
		}
	}
	return "", nil
}

type convertWay struct {
	Name        string
	Project     *action.Project
	ProjectID   int
	TargetAgent string
}

// convertPlan resolves the target agent's account, home and launch parameters
// from the map for live's project and contour, refusing before anything is
// queued or closed whenever the target is missing or unavailable.
func (s *Server) convertPlan(ctx context.Context, live host.LiveSession, targetAgent string) (convertWay, error) {
	if !validConvertAgent(targetAgent) {
		return convertWay{}, fmt.Errorf("target agent must be %s, %s or %s", schema.AgentClaude, schema.AgentCodex, schema.AgentAgy)
	}
	if targetAgent == currentAgent(live) {
		return convertWay{}, fmt.Errorf("session %s already runs %s", live.Name, targetAgent)
	}
	if err := s.serves(targetAgent); err != nil {
		return convertWay{}, fmt.Errorf("session %s cannot be converted to %s: %w", live.Name, targetAgent, err)
	}
	if live.CWD == "" {
		return convertWay{}, fmt.Errorf("the working directory of session %s is not known", live.Name)
	}
	want, found, err := s.launchProject(ctx, nil, live.CWD, "")
	if err != nil {
		return convertWay{}, err
	}
	if want == nil {
		return convertWay{}, fmt.Errorf("session %s cannot be converted: its directory %s is not in a project of the map", live.Name, live.CWD)
	}
	values, valid := launchOf(want.Launch)
	if !valid || values["panelTools"] == false {
		return convertWay{}, fmt.Errorf("conversion needs a project of the map with panel tools enabled")
	}
	launch, err := withAgent(want.Launch, targetAgent)
	if err != nil {
		return convertWay{}, err
	}
	want.Launch = launch
	if err := s.startOn(ctx, want, found, targetAgent); err != nil {
		return convertWay{}, err
	}
	if err := homeless(want, found); err != nil {
		return convertWay{}, fmt.Errorf("session %s cannot be converted to %s: %w", live.Name, targetAgent, err)
	}
	if targetAgent == schema.AgentCodex && want.Account == nil && s.host != nil && len(s.host.Contours()) > 0 {
		st := s.contourStates().of(found.profile)
		if st.CodexHome == "" {
			return convertWay{}, fmt.Errorf("session %s cannot be converted to %s: contour %s has no codex account or home — add one to the contour and bind it",
				live.Name, schema.AgentCodex, found.profile.Name)
		}
		profile := found.profile
		profile.CodexHome = st.CodexHome
		if why := codexOff(profile, profileGroup(found), found.project); why != "" {
			return convertWay{}, fmt.Errorf("session %s cannot be converted to %s: %s", live.Name, schema.AgentCodex, why)
		}
	}
	want.Session = convertSessionName(live)
	want.Parent = live.OpenedBy()
	return convertWay{
		Name:        live.Name,
		Project:     want,
		ProjectID:   found.project.ID,
		TargetAgent: targetAgent,
	}, nil
}

func profileGroup(m mapProject) store.ProfileGroup {
	for _, g := range m.profile.Groups {
		if g.ID == m.project.GroupID || (m.project.GroupID == 0 && g.Name == m.group) {
			return g
		}
	}
	return store.ProfileGroup{}
}

func (s *Server) prepareConvert(w http.ResponseWriter, r *http.Request, target string, params map[string]any) {
	if s.db == nil || s.host == nil || s.exec == nil {
		http.Error(w, "the conversion cycle is unavailable", http.StatusServiceUnavailable)
		return
	}
	var options struct {
		Agent        string `json:"agent"`
		Conversation string `json:"conversation"`
		Anyway       bool   `json:"anyway"`
	}
	raw, err := json.Marshal(params)
	if err == nil {
		err = json.Unmarshal(raw, &options)
	}
	if err != nil || !validConvertAgent(options.Agent) {
		http.Error(w, fmt.Sprintf("conversion needs target agent %s, %s or %s", schema.AgentClaude, schema.AgentCodex, schema.AgentAgy), http.StatusBadRequest)
		return
	}
	var (
		live host.LiveSession
		ok   bool
	)
	if options.Conversation != "" {
		live, ok = s.host.LiveSessionOf(options.Conversation)
		if !ok {
			http.Error(w, fmt.Sprintf("no live session runs conversation %s", options.Conversation), http.StatusConflict)
			return
		}
		if target != "" && target != live.Name {
			http.Error(w, fmt.Sprintf("conversation %s runs in session %s, not in %s", options.Conversation, live.Name, target), http.StatusBadRequest)
			return
		}
	} else {
		live, ok = s.host.LiveSession(target)
		if !ok {
			http.Error(w, fmt.Sprintf("session %s is not live", target), http.StatusConflict)
			return
		}
	}
	if why := s.agentOutOfReach(live.Name); why != "" {
		http.Error(w, why, http.StatusConflict)
		return
	}
	if live.Outside || live.Transport == "bg" || live.SessionID == "" ||
		((live.Agent == schema.AgentCodex || live.Agent == schema.AgentAgy) && live.Transport == "tmux") {
		http.Error(w, "conversion needs a managed live session with a known conversation", http.StatusConflict)
		return
	}
	if _, err := s.convertPlan(r.Context(), live, options.Agent); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	journalParams := map[string]any{
		"agent":        options.Agent,
		"conversation": live.SessionID,
		"prepare":      true,
	}
	if options.Anyway {
		journalParams["anyway"] = true
	}
	id, err := s.logActionAttempt(r, string(action.SessionConvert), live.Name, journalParams)
	if err != nil {
		historyError(w, err)
		return
	}
	err = s.db.BeginConvert(r.Context(), live.SessionID, live.Name, options.Agent, options.Anyway, time.Now())
	outcome := store.ActionOutcome{
		Result: store.ActionOK,
		Detail: fmt.Sprintf("Conversion to %s queued; the panel waits for the session to save.", convertAgentLabel(options.Agent)),
	}
	if err != nil {
		outcome.Result, outcome.Error = store.ActionFailed, err.Error()
	}
	if logErr := s.db.LogResult(r.Context(), id, outcome); logErr != nil {
		log.Printf("session convert journal: %v", logErr)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "logged": true, "detail": outcome.Detail})
}

func nextConvert(c store.RestartCycle, conv store.ConvertTarget, s restartSession, snapshotAt, now time.Time) restartStep {
	if c.Done || (c.AttemptedAt != nil && now.Before(c.AttemptedAt.Add(restartGrace))) {
		return restartStep{}
	}
	if !c.Commanded {
		if s.idle() {
			return restartStep{Kind: action.SessionSend, Text: convertMessage(convertCommand(conv.TargetAgent))}
		}
		return restartStep{}
	}
	if s.refusedSince(c.CommandAt) {
		return restartStep{Kind: action.SessionConvert, Text: c.Intent, Anyway: true}
	}
	busy, work := session.BackgroundWork(s.Work)
	readyIdle := c.ReadyAt != nil && snapshotAt.After(*c.ReadyAt) && s.idle()
	if readyIdle && (!busy || conv.Anyway) {
		return restartStep{Kind: action.SessionConvert, Text: c.Intent, Anyway: conv.Anyway}
	}
	if c.RemindedAt != nil {
		if !now.Before(c.RemindedAt.Add(restartGrace)) {
			return restartStep{Kind: action.SessionConvert, Text: c.Intent, Anyway: true}
		}
		return restartStep{}
	}
	if readyIdle && busy {
		return restartStep{Kind: action.SessionSend, Text: convertMessage(convertWorkReminder(work))}
	}
	requestAt, _ := time.Parse(time.RFC3339Nano, s.LastRequestAt)
	if c.ReadyAt == nil && s.idle() && (s.StatusAt > c.CommandAt.UnixMilli() || requestAt.After(c.CommandAt)) && snapshotAt.After(c.CommandAt) {
		return restartStep{Kind: action.SessionSend, Text: convertMessage(convertReminder)}
	}
	return restartStep{}
}

func (s *Server) stepConvert(ctx context.Context, c store.RestartCycle, conv store.ConvertTarget, row restartSession, snapshotAt, now time.Time) (bool, error) {
	c.Session = row.Name
	step := nextConvert(c, conv, row, snapshotAt, now)
	if step.Kind == "" {
		return false, nil
	}
	c.AttemptedAt = &now
	if step.Kind == action.SessionConvert {
		c.Attempts++
		c.CWD, c.Parent = row.CWD, row.OpenedBy()
	}
	if err := s.db.KeepRestartCycle(ctx, c); err != nil {
		return true, err
	}
	deliveryBegan := time.Now()
	err := s.convertAction(ctx, c, conv, row, step)
	if err != nil {
		log.Printf("session convert of %s to %s: %v", c.Session, conv.TargetAgent, err)
		if step.Kind == action.SessionConvert && c.Attempts >= restartAttempts {
			if err := s.finishRestart(ctx, c, "conversion attempt limit reached"); err != nil {
				return true, err
			}
			_ = s.db.ClearConvert(ctx, c.Conversation)
		}
		return true, nil
	}
	c.AttemptedAt = nil
	if step.Kind == action.SessionConvert {
		c.Done = true
	} else if !c.Commanded {
		c.Commanded = true
		c.CommandAt = now
	} else {
		deliveredAt := now.Add(time.Since(deliveryBegan))
		c.RemindedAt = &deliveredAt
	}
	if err := s.db.KeepRestartCycle(ctx, c); err != nil {
		return true, err
	}
	if c.Done {
		if err := s.db.ClearConvert(ctx, c.Conversation); err != nil {
			log.Printf("session convert cleanup of %s: %v", c.Session, err)
		}
	}
	return true, nil
}

func (s *Server) convertAction(ctx context.Context, c store.RestartCycle, conv store.ConvertTarget, row restartSession, step restartStep) error {
	ctx, cancel := context.WithTimeout(ctx, action.Timeout(step.Kind, execTimeout))
	defer cancel()
	params := map[string]any{
		"conversation": c.Conversation,
		"agent":        conv.TargetAgent,
		"automatic":    true,
	}
	if step.Kind == action.SessionSend {
		params["chars"] = len([]rune(step.Text))
	}
	if step.Anyway {
		params["anyway"] = true
	}
	req := action.Request{
		Kind:   step.Kind,
		Target: c.Session,
		Device: action.PanelSessionConvert,
	}
	var err error
	if step.Kind == action.SessionSend {
		req.Text = step.Text
	} else if step.Kind == action.SessionConvert {
		plan, planErr := s.convertPlan(ctx, row.LiveSession, conv.TargetAgent)
		err = planErr
		if err == nil {
			since := conv.CreatedAt
			if since.IsZero() || (!c.CommandAt.IsZero() && c.CommandAt.Before(since)) {
				since = c.CommandAt
			}
			intent, intentErr := s.composeConvertIntent(ctx, row.LiveSession, plan.ProjectID, step.Text, since, plan.Project.Launch)
			if intentErr != nil {
				err = intentErr
			} else {
				plan.Project.Launch, err = withIntent(plan.Project.Launch, intent)
				if intent != "" {
					params["intent"] = intent
				}
			}
		}
		if err == nil {
			params["project"] = plan.ProjectID
			params["path"] = plan.Project.Path
			req.Project = plan.Project
			req.Conversation = c.Conversation
			req.Anyway = step.Anyway
		}
	}
	_, err = s.restartDelivery(ctx, req, params, err)
	return err
}

func withIntent(raw json.RawMessage, intent string) (json.RawMessage, error) {
	launch := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &launch); err != nil {
			return nil, fmt.Errorf("the launch of the project was not parsed: %w", err)
		}
	}
	launch["intent"] = intent
	return json.Marshal(launch)
}

// recoverConverts finishes conversion cycles whose old conversation has left
// the live snapshot without letting recoverRestarts reopen them under the old
// agent.
func (s *Server) recoverConverts(ctx context.Context, cycles []store.RestartCycle, converts map[string]store.ConvertTarget, snap restartCensus, now time.Time) (bool, error) {
	if len(converts) == 0 {
		return false, nil
	}
	at := time.Unix(snap.At, 0)
	for _, c := range cycles {
		if _, ok := converts[c.Conversation]; !ok {
			continue
		}
		if c.Done || !at.After(c.CommandAt) {
			continue
		}
		old := false
		for _, row := range snap.Sessions {
			if row.SessionID == c.Conversation {
				old = true
				break
			}
		}
		if old {
			continue
		}
		if c.AttemptedAt != nil && (!at.After(*c.AttemptedAt) || now.Before(c.AttemptedAt.Add(restartGrace))) {
			continue
		}
		if err := s.finishRestart(ctx, c, "converted conversation is gone"); err != nil {
			return false, err
		}
		if err := s.db.ClearConvert(ctx, c.Conversation); err != nil {
			log.Printf("session convert cleanup of %s: %v", c.Session, err)
		}
		return true, nil
	}
	return false, nil
}
