package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

const livingEvery = 5 * time.Second
const livingFresh = 30 * time.Second

type livingRow struct {
	host.LiveSession
	Profile       string          `json:"profile"`
	ConfigDir     string          `json:"configDir"`
	Pause         *pauseAlarm     `json:"pauseAlarm"`
	Status        string          `json:"status,omitempty"`
	StatusAt      int64           `json:"statusUpdatedAt,omitempty"`
	LastRequestAt string          `json:"lastRequestAt,omitempty"`
	TurnOver      bool            `json:"turnOver,omitempty"`
	Work          json.RawMessage `json:"work,omitempty"`
}

type livingSnapshot struct {
	BootID   string      `json:"bootId"`
	At       int64       `json:"sessionsAt"`
	Notes    []string    `json:"sessionNotes"`
	Sessions []livingRow `json:"sessions"`
}

func (s *Server) livingSnapshot(now time.Time) (livingSnapshot, error) {
	var snap livingSnapshot
	raw, err := s.host.JSON()
	if err != nil {
		return snap, err
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return snap, err
	}
	at := time.Unix(snap.At, 0)
	if snap.BootID == "" || snap.At == 0 || now.Sub(at) > livingFresh || at.After(now.Add(time.Second)) || len(snap.Notes) > 0 || snap.Sessions == nil {
		return snap, fmt.Errorf("a complete fresh host census with its boot identity is not available")
	}
	return snap, nil
}

func (s *Server) keepLiving(ctx context.Context, now time.Time) error {
	snap, err := s.livingSnapshot(now)
	if err != nil {
		return err
	}
	profiles, err := s.db.Profiles(ctx)
	if err != nil {
		return err
	}
	hostID, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return err
	}
	parents := map[string]string{}
	for _, row := range snap.Sessions {
		parents[row.Name] = row.SessionID
	}
	live := make([]store.LivingSession, 0, len(snap.Sessions))
	ids := contourIDsOf(profiles)
	var onAccounts []store.AccountSeen
	for _, row := range snap.Sessions {
		if row.SessionID == "" {
			continue
		}
		agent := row.Agent
		if agent == "" {
			agent = schema.AgentClaude
		}
		ranOn := row.ConfigDir
		if agent == schema.AgentAgy && row.AgyHome != "" {
			ranOn = row.AgyHome
		}
		if id := ids.accountOf(ranOn); id != 0 {
			onAccounts = append(onAccounts, store.AccountSeen{Conversation: row.SessionID, Session: row.Name, AccountID: id})
		}
		item := store.LivingSession{Conversation: row.SessionID, Session: row.Name, CWD: row.CWD, Contour: row.Profile,
			ConfigDir: ranOn, Transport: row.Transport, Agent: agent, Outside: row.Outside}
		if row.Parent != nil {
			item.Parent = row.Parent.Session
			item.ParentConversation = parents[item.Parent]
		}
		if row.Pause != nil {
			item.Pause, err = json.Marshal(row.Pause)
			if err != nil {
				return err
			}
		}
		if found, ok := projectAt(profiles, row.CWD, s.worktrees(), s.db.ProjectRoots()); ok {
			item.ProjectID, item.Project = found.project.ID, found.project.Name
			item.ConfigDir = keptOnFor(item.Agent, ranOn, found.profile)
			// A thread of codex keeps the contour its codex home is named by:
			// the executor finds the daemon that resumes it by that name.
			if item.Agent != schema.AgentCodex {
				item.Contour = found.profile.Name
			}
		}
		live = append(live, item)
	}
	at := time.Unix(snap.At, 0)
	liveIDs := make(map[string]bool, len(snap.Sessions))
	for _, row := range snap.Sessions {
		if row.SessionID != "" {
			liveIDs[row.SessionID] = true
		}
	}
	for _, row := range snap.Sessions {
		if row.SwitchedFrom != "" && row.SessionID != "" && row.SwitchedFrom != row.SessionID {
			if liveIDs[row.SwitchedFrom] {
				continue
			}
			var switchedAt time.Time
			if row.SwitchedAt != "" {
				if parsed, err := time.Parse(time.RFC3339Nano, row.SwitchedAt); err == nil {
					switchedAt = parsed
				}
			}
			if err := s.healConversationSwitch(ctx, hostID, row.SwitchedFrom, row.SessionID, row.Name, switchedAt, at); err != nil {
				log.Printf("heal conversation switch %s -> %s: %v", row.SwitchedFrom, row.SessionID, err)
			}
		}
	}
	if err := s.db.KeepLiving(ctx, hostID, snap.BootID, at, live); err != nil {
		return err
	}
	return s.db.KeepAccountSpans(ctx, at, at.Add(livingEvery), onAccounts)
}

func (s *Server) runLiving(ctx context.Context) {
	tick := time.NewTicker(livingEvery)
	defer tick.Stop()
	lastErr := ""
	for {
		err := s.keepLiving(ctx, time.Now())
		if err != nil && err.Error() != lastErr {
			log.Printf("session census: %v", err)
			lastErr = err.Error()
		}
		if err == nil {
			lastErr = ""
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) archivedParent(ctx context.Context, conversation string) (string, string, error) {
	if s.db == nil || s.host == nil {
		return "", "", nil
	}
	hostID, err := s.db.HostID(ctx, s.hostName)
	if err != nil {
		return "", "", err
	}
	row, err := s.db.LivingConversation(ctx, hostID, conversation)
	pauses, pauseErr := s.sessionPauses(ctx)
	if pauseErr != nil {
		return "", "", pauseErr
	} else if p, ok := pauseConversation(pauses, conversation); ok {
		row = &p.LivingSession
	}
	if err != nil || row == nil || row.Parent == "" {
		return "", "", err
	}
	parent, live := s.host.LiveSession(row.Parent)
	if row.ParentConversation != "" {
		parent, live = s.host.LiveSessionOf(row.ParentConversation)
	}
	if !live || parent.Outside {
		for _, p := range pauses {
			if p.Sleeping && ((row.ParentConversation != "" && p.Conversation == row.ParentConversation) || (row.ParentConversation == "" && p.Session == row.Parent)) {
				return p.Session, "", nil
			}
		}
		return "", "parent " + row.Parent + " is not live; resumed without a parent", nil
	}
	return parent.Name, "", nil
}
