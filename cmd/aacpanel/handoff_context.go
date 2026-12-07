package main

import (
	"context"
	"strings"
	"sync"

	"aacpanel/internal/chat"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/taskreg"
)

// handoffFeedTimeout defaults to taskreg.JournalFeedTimeout and may be
// shortened in tests to exercise collector timeouts quickly.
var handoffFeedTimeout = taskreg.JournalFeedTimeout

// captureHandoffContext gathers the transfer stamp and trimmed session journal
// for a handoff_write call. Collector failures or timeouts never fail the
// handoff: the stamp keeps what is known and the journal records why it was
// not captured.
func (s *Server) captureHandoffContext(ctx context.Context, live *host.LiveSession, actor taskreg.Actor, project mapProject, cwd string) (*taskreg.TransferStamp, string, error) {
	stamp := &taskreg.TransferStamp{
		Session: actor.Name,
		CWD:     cwd,
		Reason:  taskreg.ReasonOwn,
	}
	if live != nil {
		stamp.Conversation = live.SessionID
		stamp.Agent = normalizeStampAgent(live.Agent)
		stamp.Contour, stamp.Account = resolveStampContourAccount(live, stamp.Agent, project)
		stamp.Model = live.Model
		stamp.Role = live.Role
		if live.SessionID != "" && s.db != nil {
			reason, err := s.db.PendingSaveReason(ctx, live.SessionID)
			if err != nil {
				return nil, "", err
			}
			stamp.Reason = reason
		}
	} else {
		stamp.Contour = project.profile.Name
	}

	// Capture the conversation journal and repository branch concurrently under
	// one shared timeout so a slow or down collector cannot stall handoff_write.
	feedCtx, cancel := context.WithTimeout(ctx, handoffFeedTimeout)
	defer cancel()

	var journal, branch string
	var wg sync.WaitGroup
	if live != nil && live.SessionID != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.chat == nil || !s.chat.Available() {
				journal = taskreg.UnavailableJournal(chat.ErrUnavailable.Error())
				return
			}
			got, err := s.chat.Journal(feedCtx, live.SessionID)
			if err != nil {
				journal = taskreg.UnavailableJournal(err.Error())
				return
			}
			journal = got
		}()
	}
	if cwd != "" && s.chat != nil && s.chat.Available() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := s.chat.Repo(feedCtx, chat.RepoReq{Op: "refs", Cwd: cwd})
			if err == nil && rep != nil && !rep.NoRepo {
				branch = strings.TrimSpace(rep.Branch)
			}
		}()
	}
	wg.Wait()
	stamp.Branch = branch
	return stamp, journal, nil
}

func normalizeStampAgent(agent string) string {
	if strings.TrimSpace(agent) == "" {
		return schema.AgentClaude
	}
	return agent
}

func resolveStampContourAccount(live *host.LiveSession, agent string, project mapProject) (contour, account string) {
	for _, dir := range []string{live.ConfigDir, live.CodexHome, live.AgyHome} {
		if c, _, a, ok := contourhome.Parse(dir); ok {
			contour, account = c, a
			break
		}
	}
	if live.Account != nil {
		for _, dir := range []string{live.Account.ConfigDir, live.Account.CodexHome} {
			if c, _, a, ok := contourhome.Parse(dir); ok {
				if contour == "" {
					contour = c
				}
				if account == "" {
					account = a
				}
				break
			}
		}
		if account == "" && strings.TrimSpace(live.Account.Profile) != "" {
			account = strings.TrimSpace(live.Account.Profile)
		}
	}
	if contour == "" && strings.TrimSpace(live.Profile) != "" {
		contour = strings.TrimSpace(live.Profile)
	}
	if contour == "" {
		contour = project.profile.Name
	}
	if account == "" && contour == project.profile.Name {
		if boundID := project.profile.Bindings[agent]; boundID != 0 {
			for _, a := range project.profile.Accounts {
				if a.ID == boundID {
					account = a.Name
					break
				}
			}
		}
	}
	return contour, account
}
