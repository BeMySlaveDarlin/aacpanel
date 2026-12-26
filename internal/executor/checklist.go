package executor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"aacpanel/internal/action"
	formquestion "aacpanel/internal/question"
	"aacpanel/internal/stream"
)

func (e *Executor) ChecklistCurrent(ctx context.Context, target, conversation string, input action.ChecklistInput) (action.ChecklistVerdict, error) {
	if err := (action.Request{Ask: action.AskChecklist, Target: target, Conversation: conversation, Checklist: &input}).Validate(); err != nil {
		return action.ChecklistVerdict{}, err
	}
	agent, home, dir, matched, err := e.checkTarget(target, conversation)
	if err != nil {
		return action.ChecklistVerdict{}, err
	}
	if matched {
		if !formquestion.ChecklistCheckEnabled(agent) {
			return action.ChecklistVerdict{Current: false, Confidence: 1}, nil
		}
		body, err := json.Marshal(input)
		if err != nil {
			return action.ChecklistVerdict{}, err
		}
		spec, err := checkSpec(agent, home, dir, string(body), stream.ChecklistPrompt(), true)
		if err != nil {
			return action.ChecklistVerdict{}, err
		}
		rep, err := e.runOneShot(ctx, "reviewing checklist", spec)
		if err != nil {
			return action.ChecklistVerdict{}, err
		}
		return stream.ParseChecklistReply(rep.Text)
	}
	s, err := findOneLiveSession(target)
	if err != nil {
		return action.ChecklistVerdict{}, err
	}
	if s.SessionID != conversation {
		return action.ChecklistVerdict{}, errors.New("the session runs another conversation")
	}
	probe, err := probeOf(s)
	if err != nil {
		return action.ChecklistVerdict{}, err
	}
	return stream.ClassifyChecklist(ctx, probe, input)
}

func (e *Executor) Children(ctx context.Context, target, conversation string) ([]action.ChildSession, error) {
	owner, err := e.openingSession(conversation)
	if err != nil {
		return nil, err
	}
	if owner.Name != target || owner.Conversation == "" {
		return nil, errors.New("the session runs another conversation")
	}
	records, err := stream.OpenedSessions()
	if err != nil {
		return nil, err
	}
	var children []action.ChildSession
	for _, record := range records {
		if record.Conversation != conversation {
			continue
		}
		id := record.SessionID
		if id == "" && !strings.HasPrefix(record.Key, "process-") {
			id = record.Key
		}
		children = append(children, action.ChildSession{Key: record.Key, Conversation: id})
	}
	return children, nil
}
