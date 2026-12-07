package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"aacpanel/internal/action"
)

// Restart holds the pause lock through this reply, so a waking child cannot
// read its old opener after PassOwners has changed the host's opening record.
func (s *Server) doAction(ctx context.Context, req action.Request) (action.Response, error) {
	resp, err := s.exec.Do(ctx, req)
	if on := startedOn(req); err == nil && resp.Account != nil && on != nil && s.db != nil {
		// A start on an account guards its home first: a home that drifted
		// apart is said the way the service's own guard says it.
		said, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		s.homeGuarded(said, *on, *resp.Account)
		cancel()
	}
	if err != nil || resp.Ownership == nil {
		return resp, err
	}
	passed := resp.Ownership
	clearCmd := req.Kind == action.SessionCommand && req.Command != nil && req.Command.Name == "clear"
	if req.Kind != action.SessionRestart && req.Kind != action.SessionReset && !clearCmd {
		return resp, fmt.Errorf("an ownership transfer came from an action other than restart or reset")
	}
	if err := passed.Validate(); err != nil {
		return resp, err
	}
	if req.Conversation != "" && req.Conversation != passed.From {
		return resp, fmt.Errorf("the ownership transfer names another restarted conversation")
	}
	if s.db == nil {
		return resp, fmt.Errorf("the ownership transfer needs the database of sleeping sessions")
	}
	// The host action can consume its entire deadline. Its completed transfer
	// still needs a bounded database write after the caller stops waiting.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	now := time.Now()
	host, err := s.db.HostID(save, s.hostName)
	if err == nil {
		err = s.db.PassPauseOwners(save, host, passed.From, passed.Conversation, passed.Name, now)
	}
	if err == nil && (req.Kind == action.SessionReset || clearCmd) {
		err = s.db.MoveConversation(save, host, passed.From, passed.Conversation, passed.Name, now)
	}
	if err == nil && (req.Kind == action.SessionReset || clearCmd) {
		s.markSwitchHealed(passed.From, passed.Conversation)
	}
	if err != nil {
		err = fmt.Errorf("the host passed its children from %s to %s, but the service state could not follow: %w", passed.From, passed.Conversation, err)
		if !resp.OK && resp.Error != "" {
			err = errors.Join(errors.New(resp.Error), err)
		}
	}
	return resp, err
}

func (s *Server) markSwitchHealed(from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	s.healedMu.Lock()
	if s.healedSwitches == nil {
		s.healedSwitches = map[string]string{}
	}
	s.healedSwitches[to] = from
	s.healedMu.Unlock()
}

// healConversationSwitch idempotently repairs pauses and conversation-keyed DB
// rows when a live stream or agy holder reports SwitchedFrom after a late or
// interrupted reset whose executor reply did not reach doAction.
func (s *Server) healConversationSwitch(ctx context.Context, hostID int, from, to, name string, at time.Time) error {
	if from == "" || to == "" || from == to || s.db == nil {
		return nil
	}
	s.healedMu.Lock()
	already := s.healedSwitches[to] == from
	s.healedMu.Unlock()
	if already {
		return nil
	}
	if err := s.db.PassPauseOwners(ctx, hostID, from, to, name, at); err != nil {
		return err
	}
	if err := s.db.MoveConversation(ctx, hostID, from, to, name, at); err != nil {
		return err
	}
	s.markSwitchHealed(from, to)
	return nil
}

// startedOn is the account a request starts a session on, or resumes a codex
// thread on: its home is guarded before the start.
func startedOn(req action.Request) *action.AccountRef {
	if req.Project != nil {
		return req.Project.Account
	}
	if req.Kind == action.SessionResume {
		return req.Account
	}
	return nil
}
