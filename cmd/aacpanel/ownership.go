package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/store"
)

// switchReasons is what each action that hands a session to another
// conversation is kept as. A recovery open finishes an interrupted restart, and
// the only command that hands one over is /clear.
var switchReasons = map[action.Kind]string{
	action.SessionRestart: store.SwitchRestart,
	action.SessionOpen:    store.SwitchRestart,
	action.SessionConvert: store.SwitchConvert,
	action.SessionReset:   store.SwitchReset,
	action.SessionMove:    store.SwitchMove,
	action.SessionCommand: store.SwitchClear,
}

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
	if err == nil && resp.OK && s.db != nil {
		s.syncSessionStart(ctx, req, resp)
	}
	if err != nil || resp.Ownership == nil {
		return resp, err
	}
	passed := resp.Ownership
	clearCmd := req.Kind == action.SessionCommand && req.Command != nil && req.Command.Name == "clear"
	recoveryOpen := req.Kind == action.SessionOpen && req.Conversation != ""
	if req.Kind != action.SessionRestart && req.Kind != action.SessionConvert && req.Kind != action.SessionReset && req.Kind != action.SessionMove && !clearCmd && !recoveryOpen {
		return resp, fmt.Errorf("an ownership transfer came from an action other than restart, convert, reset, move or recovery open")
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
	if err == nil {
		reason := switchReasons[req.Kind]
		switch req.Kind {
		case action.SessionReset, action.SessionMove, action.SessionCommand:
			err = s.db.MoveConversation(save, host, passed.From, passed.Conversation, passed.Name, reason, now)
		default:
			err = s.db.MoveActs(save, host, passed.From, passed.Conversation, passed.Name, reason, now)
		}
	}
	if err != nil {
		err = fmt.Errorf("the host passed its children from %s to %s, but the service state could not follow: %w", passed.From, passed.Conversation, err)
		if !resp.OK && resp.Error != "" {
			err = errors.Join(errors.New(resp.Error), err)
		}
	}
	return resp, err
}

// healConversationSwitch idempotently repairs pauses and conversation-keyed DB
// rows when a live stream or agy holder reports SwitchedFrom after a late or
// interrupted reset whose executor reply did not reach doAction. Persistence
// lives in session_switches so service restarts never replay the transfer.
func (s *Server) healConversationSwitch(ctx context.Context, hostID int, from, to, name string, switchedAt, at time.Time) error {
	if from == "" || to == "" || from == to || s.db == nil {
		return nil
	}
	_, err := s.db.HealConversationSwitch(ctx, hostID, from, to, name, switchedAt, at)
	return err
}

// syncSessionStart clears saved starts after an agent conversion and carries
// them across restarts, resets and recovery opens that assign a new address.
func (s *Server) syncSessionStart(ctx context.Context, req action.Request, resp action.Response) {
	newName := resp.Session
	if newName == "" && resp.Ownership != nil {
		newName = resp.Ownership.Name
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	host, err := s.db.HostID(save, s.hostName)
	if err != nil {
		log.Printf("session start sync for %s: %v", req.Target, err)
		return
	}
	if req.Kind == action.SessionConvert {
		for _, name := range []string{req.Target, newName} {
			if name == "" {
				continue
			}
			if err := s.db.KeepSessionStart(save, host, name, store.SessionStart{}); err != nil {
				log.Printf("session start clear for %s: %v", name, err)
			}
		}
		return
	}
	recoveryOpen := req.Kind == action.SessionOpen && req.Conversation != ""
	if (req.Kind == action.SessionRestart || req.Kind == action.SessionReset || recoveryOpen) &&
		newName != "" && req.Target != "" && newName != req.Target {
		if err := s.db.MoveSessionStart(save, host, req.Target, newName); err != nil {
			log.Printf("session start move %s -> %s: %v", req.Target, newName, err)
		}
	}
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
