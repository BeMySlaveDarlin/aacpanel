package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

// Missing conversations have no row in the live loop. Only a persisted
// restart attempt authorizes opening one again; a preparation alone does not.
func (s *Server) recoverRestarts(ctx context.Context, cycles []store.RestartCycle, snap restartCensus, now time.Time) (bool, error) {
	at := time.Unix(snap.At, 0)
	for _, c := range cycles {
		if c.Done || !at.After(c.CommandAt) {
			continue
		}
		old, replacement := false, false
		for _, row := range snap.Sessions {
			old = old || row.SessionID == c.Conversation
			replacement = replacement || row.Name == c.Session ||
				(c.Finish == store.PrepareConvert && row.Title != "" && row.Title == c.Session) ||
				(c.RecoveredSession != "" && row.Name == c.RecoveredSession)
		}
		// A conversion whose replacement is already live stays open across
		// failed close/kill retries until the old conversation leaves or the
		// attempt budget is spent.
		if c.Finish == store.PrepareConvert && c.RecoveredSession != "" {
			if !old {
				return true, s.finishRestart(ctx, c, "converted session is gone")
			}
			if c.AttemptedAt != nil && (!at.After(*c.AttemptedAt) || now.Before(c.AttemptedAt.Add(convertCloseRetry))) {
				continue
			}
			if c.Attempts >= restartAttempts {
				reason := fmt.Sprintf("old session %s did not stop after %d attempts; replacement %s stays open",
					c.Session, c.Attempts, c.RecoveredSession)
				if err := s.finishRestart(ctx, c, reason); err != nil {
					return true, err
				}
				s.journalCycleFailure(ctx, c, action.SessionConvert, reason)
				return true, nil
			}
			continue
		}
		if c.RecoveredSession == "" && !old && replacement {
			return true, s.finishRestart(ctx, c, "replacement is live")
		}
		if c.AttemptedAt != nil && (!at.After(*c.AttemptedAt) || now.Before(c.AttemptedAt.Add(restartGrace))) {
			continue
		}
		if c.Attempts >= restartAttempts {
			return true, s.finishRestart(ctx, c, "attempt limit reached")
		}
		if old {
			continue
		}
		closed, err := s.db.RestartClosed(ctx, c)
		if err != nil {
			return false, err
		}
		if closed {
			return true, s.finishRestart(ctx, c, "closed outside the restart cycle")
		}
		if c.Attempts == 0 || (c.Finish != "" && c.Finish != store.PrepareRestart) || (c.RecoveredSession != "" && !replacement) {
			return true, s.finishRestart(ctx, c, "conversation is closed")
		}
		c.Attempts++
		c.AttemptedAt = &now
		if err := s.db.KeepRestartCycle(ctx, c); err != nil {
			return false, err
		}
		if err := s.reopenRestart(ctx, &c); err != nil {
			log.Printf("context restart of %s: recovery attempt %d of %d: %v", c.Session, c.Attempts, restartAttempts, err)
			if c.Attempts == restartAttempts {
				return true, s.finishRestart(ctx, c, "attempt limit reached")
			}
			return true, nil
		}
		return true, s.finishRestart(ctx, c, "replacement started and intent delivered")
	}
	return false, nil
}

func (s *Server) finishRestart(ctx context.Context, c store.RestartCycle, reason string) error {
	c.Done, c.AttemptedAt = true, nil
	if err := s.db.KeepRestartCycle(ctx, c); err != nil {
		return err
	}
	if c.Finish == store.PrepareConvert {
		if err := s.db.ClearConvert(ctx, c.Conversation); err != nil {
			return err
		}
	}
	log.Printf("context restart of %s: %s", c.Session, reason)
	return nil
}

// journalCycleFailure records a visible failure entry in the action journal
// when a cycle gives up after spending its retry budget.
func (s *Server) journalCycleFailure(ctx context.Context, c store.RestartCycle, kind action.Kind, message string) {
	params := map[string]any{
		"conversation": c.Conversation,
		"automatic":    true,
		"attempts":     c.Attempts,
	}
	if c.RecoveredSession != "" {
		params["replacement"] = c.RecoveredSession
	}
	id, err := s.db.LogAttempt(ctx, store.Action{
		Kind:       string(kind),
		Target:     c.Session,
		DeviceName: preparationOrigin(c),
		Params:     params,
	})
	if err == nil {
		err = s.db.LogResult(ctx, id, store.ActionOutcome{Result: store.ActionFailed, Error: message})
	}
	if err != nil {
		log.Printf("%s journal: %v", preparationOrigin(c), err)
	}
}

func (s *Server) reopenRestart(ctx context.Context, c *store.RestartCycle) error {
	params := map[string]any{"conversation": c.Conversation, "automatic": true, "recovery": true, "attempt": c.Attempts}
	if c.RecoveredSession == "" {
		project, gone, err := s.recoveryProject(ctx, *c)
		noteGone(params, gone)
		req := action.Request{Kind: action.SessionOpen, Target: c.Session, Conversation: c.Conversation,
			Project: project, Device: action.PanelContextRestart}
		resp, err := s.restartDelivery(ctx, req, params, err)
		if err != nil {
			return err
		}
		c.RecoveredSession = resp.Session
		if c.RecoveredSession == "" {
			c.RecoveredSession = c.Session
		}
		// A failed message delivery must retry on this session, not open
		// another one after the service starts again.
		if err := s.db.KeepRestartCycle(ctx, *c); err != nil {
			return err
		}
	}
	if c.Intent == "" {
		return nil
	}
	_, err := s.restartDelivery(ctx, action.Request{Kind: action.SessionSend, Target: c.RecoveredSession,
		Text: preparationMessage(*c, c.Intent), Device: action.PanelContextRestart}, params, nil)
	return err
}

// recoveryLaunch drops the map's opening/restart message when the cycle has
// its own intent to deliver via SessionSend after reopening.
func recoveryLaunch(raw json.RawMessage, cycleIntent string) (json.RawMessage, error) {
	launch, err := restartLaunch(raw)
	if err != nil || cycleIntent == "" {
		return launch, err
	}
	return withLaunchField(launch, "intent", "")
}

// recoveryProject is the project the replacement of a closed conversation
// opens in, with the start kept under its name, and why the account of that
// start was not laid over the binding where it was not.
func (s *Server) recoveryProject(ctx context.Context, c store.RestartCycle) (*action.Project, string, error) {
	host, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return nil, "", err
	}
	living, err := s.db.LivingConversation(ctx, host, c.Conversation)
	if err != nil {
		return nil, "", err
	}
	if c.CWD == "" {
		if living != nil {
			c.CWD, c.Parent = living.CWD, living.Parent
		} else {
			c.CWD, _, err = s.db.SessionResumeAt(ctx, host, c.Conversation)
			if err != nil {
				return nil, "", err
			}
		}
	}
	if c.CWD == "" {
		return nil, "", fmt.Errorf("the closed conversation's project is not known")
	}
	project, found, err := s.launchProject(ctx, nil, c.CWD, "")
	if err != nil {
		return nil, "", err
	}
	if project == nil {
		return nil, "", fmt.Errorf("the closed conversation no longer belongs to a project of the map")
	}
	if living != nil && living.Agent == schema.AgentCodex {
		if err := s.serves(schema.AgentCodex); err != nil {
			return nil, "", err
		}
		if err := s.asCodex(ctx, project, found); err != nil {
			return nil, "", err
		}
	} else if living != nil && living.Agent == schema.AgentAgy {
		if err := s.serves(schema.AgentAgy); err != nil {
			return nil, "", err
		}
		if err := s.asAgy(ctx, project, found); err != nil {
			return nil, "", err
		}
	} else if err := restartsClaude(c.Session, project.Launch); err != nil {
		return nil, "", err
	}
	if project.Launch, err = recoveryLaunch(project.Launch, c.Intent); err != nil {
		return nil, "", err
	}
	project.Session, project.Parent = c.Session, c.Parent
	gone, err := s.startOver(ctx, c.Session, project, found)
	if err != nil {
		return nil, "", err
	}
	return project, gone, homeless(project, found)
}
