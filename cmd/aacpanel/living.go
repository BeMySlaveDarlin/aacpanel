package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/session"
	"aacpanel/internal/store"
)

const livingEvery = 5 * time.Second
const livingFresh = 30 * time.Second

type livingState struct {
	mu           sync.Mutex
	boot         string
	at           int64
	spansPending bool
}

type livingChecklist struct {
	Items []struct {
		Text   string `json:"text"`
		Status string `json:"status"`
	} `json:"items"`
}

type livingRow struct {
	host.LiveSession
	Profile       string           `json:"profile"`
	ConfigDir     string           `json:"configDir"`
	CodexHome     string           `json:"codexHome"`
	Pause         *pauseAlarm      `json:"pauseAlarm"`
	Status        string           `json:"status,omitempty"`
	StatusAt      int64            `json:"statusUpdatedAt,omitempty"`
	LastRequestAt string           `json:"lastRequestAt,omitempty"`
	TurnOver      bool             `json:"turnOver,omitempty"`
	Work          json.RawMessage  `json:"work,omitempty"`
	Ask           json.RawMessage  `json:"ask,omitempty"`
	Permission    json.RawMessage  `json:"permission,omitempty"`
	Checklist     *livingChecklist `json:"checklist,omitempty"`
	Processes     int              `json:"processes,omitempty"`
}

func hasJSONValue(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null" && s != "{}" && s != "[]"
}

func activeChecklistStep(c *livingChecklist) string {
	if c == nil {
		return ""
	}
	for _, it := range c.Items {
		if it.Status == "active" {
			if text := strings.TrimSpace(it.Text); text != "" {
				return text
			}
		}
	}
	return ""
}

func livingWorkNames(workRaw json.RawMessage, processes int) []string {
	var parsed struct {
		Names []string `json:"names"`
	}
	if len(workRaw) > 0 {
		_ = json.Unmarshal(workRaw, &parsed)
	}
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, n := range parsed.Names {
		add(n)
	}
	if len(out) == 0 && len(workRaw) > 0 {
		if ok, desc := session.BackgroundWork(workRaw); ok && desc != "" {
			add(desc)
		}
	}
	if processes == 1 {
		add("1 background terminal")
	} else if processes > 1 {
		add(fmt.Sprintf("%d background terminals", processes))
	}
	return out
}

type accountRun struct {
	SessionID string `json:"sessionId"`
	ConfigDir string `json:"configDir"`
}

type livingSnapshot struct {
	BootID      string       `json:"bootId"`
	At          int64        `json:"sessionsAt"`
	Notes       []string     `json:"sessionNotes"`
	Sessions    []livingRow  `json:"sessions"`
	AccountRuns []accountRun `json:"accountRuns,omitempty"`
}

func (s *Server) livingSnapshot(now time.Time) (livingSnapshot, error) {
	var snap livingSnapshot
	raw, err := s.host.Raw()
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

// codexShownName returns the name a codex thread reads by across the panel,
// matching shownName in web/src/agent.js: the title the panel gave the thread,
// else the project's session name, else the internal codex-<tail> address.
func codexShownName(title string, found mapProject, inMap bool, fallback string) string {
	if title != "" {
		return title
	}
	if inMap {
		if name := sessionNameOf(found.project); name != "" {
			return name
		}
	}
	return fallback
}

// agyShownName matches shownName in web/src/agent.js for Gemini sessions:
// title first, else project session when the name is a generated agy- id.
func agyShownName(title string, found mapProject, inMap bool, fallback string) string {
	if title != "" {
		return title
	}
	if inMap && agyInternalNameRe.MatchString(fallback) {
		if name := sessionNameOf(found.project); name != "" {
			return name
		}
	}
	return fallback
}

func (s *Server) keepLiving(ctx context.Context, now time.Time) error {
	snap, err := s.livingSnapshot(now)
	if err != nil {
		return err
	}
	s.living.mu.Lock()
	sameBoot := s.living.boot == snap.BootID
	retrySpans := sameBoot && snap.At == s.living.at && s.living.spansPending
	skip := sameBoot && snap.At <= s.living.at && !retrySpans
	s.living.mu.Unlock()
	if skip {
		return nil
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
		accountDir := ranOn
		if agent == schema.AgentCodex && row.CodexHome != "" {
			if _, parsedAgent, _, ok := contourhome.Parse(row.CodexHome); ok && parsedAgent == schema.AgentCodex {
				accountDir = row.CodexHome
			}
		}
		found, inMap := projectAt(profiles, row.CWD, s.worktrees(), s.db.ProjectRoots())
		if id := ids.accountOfFor(accountDir, agent); id != 0 {
			spanSession := row.Name
			if agent == schema.AgentCodex {
				spanSession = codexShownName(row.Title, found, inMap, row.Name)
			} else if agent == schema.AgentAgy {
				spanSession = agyShownName(row.Title, found, inMap, row.Name)
			}
			onAccounts = append(onAccounts, store.AccountSeen{Conversation: row.SessionID, Session: spanSession, AccountID: id})
		}
		waiting := row.Status == "waiting" || hasJSONValue(row.Ask) || hasJSONValue(row.Permission)
		item := store.LivingSession{
			Conversation:  row.SessionID,
			Session:       row.Name,
			CWD:           row.CWD,
			Contour:       row.Profile,
			ConfigDir:     ranOn,
			Transport:     row.Transport,
			Agent:         agent,
			Outside:       row.Outside,
			Busy:          !waiting && row.Status == "busy" && !row.TurnOver,
			Waiting:       waiting,
			ActiveStep:    activeChecklistStep(row.Checklist),
			Work:          livingWorkNames(row.Work, row.Processes),
			ShutdownSaved: s.shutdownSavedFor(snap.BootID, row.SessionID),
		}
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
		if inMap {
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
	for _, run := range snap.AccountRuns {
		if run.SessionID == "" {
			continue
		}
		if id := ids.accountOfFor(run.ConfigDir, schema.AgentCodex); id != 0 {
			onAccounts = append(onAccounts, store.AccountSeen{Conversation: run.SessionID, Session: "", AccountID: id})
		}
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
	accepted, err := s.db.KeepLiving(ctx, hostID, snap.BootID, at, live)
	if err != nil {
		return err
	}
	if !accepted && !retrySpans {
		return nil
	}
	err = s.db.KeepAccountSpans(ctx, at, at.Add(livingEvery), onAccounts)
	s.living.mu.Lock()
	if accepted && (s.living.boot != snap.BootID || snap.At >= s.living.at) {
		s.living.boot = snap.BootID
		s.living.at = snap.At
		s.living.spansPending = err != nil
	} else if retrySpans && s.living.boot == snap.BootID && snap.At == s.living.at && err == nil {
		s.living.spansPending = false
	}
	s.living.mu.Unlock()
	return err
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
