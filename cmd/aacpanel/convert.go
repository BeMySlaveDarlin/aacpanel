package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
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

var convertReminder = cycleWaitingReminder(
	"The panel is waiting for session_ready to convert this session.",
	"Call session_ready, optionally with intent, and end the turn.",
	" The panel will convert this session even if preparation is unfinished five minutes after this reminder.",
	"Do not call session_restart or session_convert.",
)

func convertWorkReminder(work string) string {
	return cycleWorkReminder(
		work,
		" The panel will convert this session even if that work is unfinished five minutes after this reminder.",
		"Do not call session_restart or session_convert.",
	)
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

// composeConvertIntent builds the target session's first message by pointing it
// at the handoff written by the old session via handoff_read.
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
		base := taskreg.HandoffIntent(handoff.Title, handoff.Key)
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
		Caller       string `json:"caller"`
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

	caller := ""
	childConv := ""
	if rawCaller, hasCaller := params["caller"]; hasCaller {
		var ok bool
		caller, ok = rawCaller.(string)
		if !ok || caller == "" || target == "" {
			http.Error(w, "a child conversion needs a caller conversation and a target name", http.StatusBadRequest)
			return
		}
		if options.Conversation != "" && options.Conversation != caller {
			http.Error(w, "a child conversion cannot name a different conversation than its caller", http.StatusBadRequest)
			return
		}
		if err := (action.Request{Ask: action.AskChild, Target: target, Caller: caller}).Validate(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Verify ownership against the host's opening record, never the
		// collector snapshot: any lookup error or executor without child
		// checks must refuse rather than convert target by name.
		checked, err := s.exec.CheckChild(r.Context(), target, caller)
		if err != nil {
			status := http.StatusForbidden
			if errors.Is(err, action.ErrUnavailable) {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		if checked == caller {
			http.Error(w, "a child conversion cannot target the calling session itself", http.StatusForbidden)
			return
		}
		childConv = checked
	}

	// Share pauseMu with restartOnce so a cap restart and a conversion cannot
	// start on the same conversation concurrently.
	s.pauseMu.Lock()
	defer s.pauseMu.Unlock()

	var (
		live host.LiveSession
		ok   bool
	)
	if childConv != "" {
		live, ok = s.host.LiveSessionOf(childConv)
		if !ok {
			http.Error(w, fmt.Sprintf("no live session runs conversation %s", childConv), http.StatusConflict)
			return
		}
	} else if options.Conversation != "" {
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
	if !managedLiveSession(live) {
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
	if caller != "" {
		journalParams["caller"] = caller
	}
	if options.Anyway {
		journalParams["anyway"] = true
	}
	s.queuePreparation(w, r, action.SessionConvert, live.Name, journalParams,
		fmt.Sprintf("Conversion to %s queued; the panel waits for the session to save.", convertAgentLabel(options.Agent)),
		func(w http.ResponseWriter, err error) {
			http.Error(w, err.Error(), http.StatusConflict)
		},
		func(ctx context.Context) error {
			return s.db.BeginConvert(ctx, live.SessionID, live.Name, options.Agent, options.Anyway, time.Now())
		})
}

var convertCloseRetry = 30 * time.Second

func nextConvert(c store.RestartCycle, conv store.ConvertTarget, s restartSession, snapshotAt, now time.Time) restartStep {
	if c.RecoveredSession != "" {
		if c.Done || (c.AttemptedAt != nil && now.Before(c.AttemptedAt.Add(convertCloseRetry))) {
			return restartStep{}
		}
		kind := action.SessionKill
		if s.Agent == schema.AgentCodex {
			kind = action.SessionClose
		}
		return restartStep{Kind: kind}
	}
	spec := cycleSpec{
		finish:   action.SessionConvert,
		command:  convertCommand(conv.TargetAgent),
		canForce: true,
		anyway:   conv.Anyway,
		reminder: func(work string) string {
			if work != "" {
				return convertWorkReminder(work)
			}
			return convertReminder
		},
	}
	return nextCycleStep(c, spec, s, snapshotAt, now)
}

func findLiveConvertReplacement(c store.RestartCycle, conv store.ConvertTarget, old restartSession, sessions []restartSession) string {
	wantName := convertSessionName(old.LiveSession)
	for _, row := range sessions {
		if row.SessionID == c.Conversation || row.CWD != old.CWD || currentAgent(row.LiveSession) != conv.TargetAgent {
			continue
		}
		if row.Name == wantName || (row.Title != "" && row.Title == wantName) {
			return row.Name
		}
	}
	return ""
}

func (s *Server) stepConvert(ctx context.Context, c store.RestartCycle, conv store.ConvertTarget, row restartSession, sessions []restartSession, snapshotAt, now time.Time) (bool, error) {
	c.Session = row.Name
	if c.RecoveredSession == "" && c.Attempts > 0 {
		if rep := findLiveConvertReplacement(c, conv, row, sessions); rep != "" {
			c.RecoveredSession = rep
			c.Attempts = 1
		}
	}
	step := nextConvert(c, conv, row, snapshotAt, now)
	if step.Kind == "" {
		return false, nil
	}
	return s.runCycleStep(ctx, c, row, step, now, false, "session convert", func(ctx context.Context, c store.RestartCycle, step restartStep) (string, error) {
		return s.convertAction(ctx, c, conv, row, step)
	})
}

func (s *Server) convertAction(ctx context.Context, c store.RestartCycle, conv store.ConvertTarget, row restartSession, step restartStep) (string, error) {
	req, params := cycleRequest(c, step)
	params["agent"] = conv.TargetAgent
	var err error
	if step.Kind == action.SessionClose || step.Kind == action.SessionKill {
		req.Conversation = c.Conversation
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
				plan.Project.Launch, err = withLaunchField(plan.Project.Launch, "intent", intent)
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
	resp, err := s.restartDelivery(ctx, req, params, err)
	return resp.Session, err
}
