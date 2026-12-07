package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/store"
	"aacpanel/internal/taskreg"
)

// ResetContextInput carries the inputs used to compose what a session receives
// in its fresh context after a context reset. Keeping composition in this file
// allows swapping the handoff algorithm without touching any agent reset path.
type ResetContextInput struct {
	Agent            string
	ReadyIntent      string
	ConfiguredIntent string
	Handoff          *taskreg.Handoff
	HasHook          bool
}

func formatResetHandoff(h taskreg.Handoff) string {
	return fmt.Sprintf("Continue from the handoff “%s”: read it with handoff_read key=%s, then take its next step.", h.Title, h.Key)
}

// composeResetMessage builds the first message delivered to a fresh context
// after a reset. Claude receives its handoff through the task-context hook on
// SessionStart, so the first message carries the explicit intent (falling back
// to the configured restart message or a pointer to the handoff). Agents
// without that SessionStart hook receive the handoff pointer in the first
// message alongside any explicit or configured intent.
func composeResetMessage(in ResetContextInput) string {
	ready := strings.TrimSpace(in.ReadyIntent)
	configured := strings.TrimSpace(in.ConfiguredIntent)
	if in.HasHook {
		if ready != "" {
			return ready
		}
		if configured != "" {
			return configured
		}
		if in.Handoff != nil {
			return formatResetHandoff(*in.Handoff)
		}
		return ""
	}
	if in.Handoff != nil {
		handoff := formatResetHandoff(*in.Handoff)
		switch {
		case ready != "" && strings.Contains(ready, in.Handoff.Key):
			return ready
		case ready != "":
			return handoff + "\n\n" + ready
		case configured != "" && strings.Contains(configured, in.Handoff.Key):
			return configured
		case configured != "":
			return handoff + "\n\n" + configured
		default:
			return handoff
		}
	}
	if ready != "" {
		return ready
	}
	return configured
}

// composeResetContext gathers the live session's latest handoff and fallback
// restart message, then delegates composition to composeResetMessage.
func (s *Server) composeResetContext(ctx context.Context, live host.LiveSession, projectID int, launch json.RawMessage, readyIntent string) (string, error) {
	var configured string
	if len(launch) > 0 {
		var values map[string]any
		if err := json.Unmarshal(launch, &values); err == nil {
			configured, _ = values["intent"].(string)
		}
	}
	if strings.TrimSpace(configured) == "" && s.exec != nil && live.Name != "" {
		if own, err := s.exec.Intents(ctx, live.Name); err == nil {
			configured = own[sessionintent.Restart]
		}
	}
	var handoff *taskreg.Handoff
	if s.db != nil && projectID > 0 && live.SessionID != "" {
		if started, err := time.Parse(time.RFC3339Nano, live.StartedAt); err == nil && !started.IsZero() {
			h, err := s.db.SessionHandoff(ctx, projectID, live.SessionID, started)
			if err == nil {
				handoff = &h
			} else if !errors.Is(err, store.ErrNotFound) {
				return "", err
			}
		}
	}
	hasHook := live.Agent == "" || live.Agent == schema.AgentClaude
	return composeResetMessage(ResetContextInput{
		Agent:            live.Agent,
		ReadyIntent:      readyIntent,
		ConfiguredIntent: configured,
		Handoff:          handoff,
		HasHook:          hasHook,
	}), nil
}
