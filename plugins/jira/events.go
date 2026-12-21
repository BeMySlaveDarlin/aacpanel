package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"aacpanel/plugins/sdk"
)

func (p *jiraPlugin) recordSelfMove(issueKey, statusID string) {
	p.mu.Lock()
	p.ensureStateLocked()
	if p.state.SelfMoves == nil {
		p.state.SelfMoves = make(map[string]selfMoveSnap)
	}
	// Keep PollIssues at the last status actually returned by poll_events;
	// advancing it here masks SelfMoves suppression and risks a spurious
	// reverse issue_moved event while Jira's search index catches up.
	p.state.SelfMoves[issueKey] = selfMoveSnap{
		StatusID: statusID,
		At:       p.now(),
	}
	st := p.state
	p.mu.Unlock()
	savePersistedState(st)
}

func (p *jiraPlugin) pollEvents(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	baseURL, email, err := p.requireConfig()
	if err != nil {
		return nil, err
	}
	issues, fetchedAt, stale, err := p.loadMyIssues(ctx, baseURL, email, true)
	if err != nil {
		return nil, err
	}
	if stale {
		return sdk.StructuredResult("0 events (stale; rate limited)", map[string]any{"events": []map[string]any{}}), nil
	}

	now := p.now()
	atStr := fetchedAt.UTC().Format(time.RFC3339)
	current := make(map[string]pollIssueSnap, len(issues))
	currentIssues := make(map[string]jiraIssue, len(issues))
	for _, issue := range issues {
		if issue.Key == "" || issue.Fields.Status == nil || issue.Fields.Status.ID == "" {
			continue
		}
		current[issue.Key] = pollIssueSnap{
			StatusID:   issue.Fields.Status.ID,
			StatusName: strings.TrimSpace(issue.Fields.Status.Name),
			Summary:    strings.TrimSpace(issue.Fields.Summary),
		}
		currentIssues[issue.Key] = issue
	}

	p.mu.Lock()
	p.ensureStateLocked()
	initialized := p.state.PollInit
	prevIssues := p.state.PollIssues
	selfMoves := p.state.SelfMoves
	if prevIssues == nil {
		prevIssues = make(map[string]pollIssueSnap)
	}
	nextSelfMoves := make(map[string]selfMoveSnap)
	for key, sm := range selfMoves {
		if now.Sub(sm.At) <= selfMoveMaxAge {
			nextSelfMoves[key] = sm
		}
	}

	type eventRow struct {
		at   string
		key  string
		item map[string]any
	}
	var rows []eventRow

	if initialized {
		for issueKey, cur := range current {
			issue := currentIssues[issueKey]
			label := issueKey
			if cur.Summary != "" {
				label = issueKey + " " + cur.Summary
			}
			prev, existed := prevIssues[issueKey]
			if !existed {
				evKey := "issue_assigned:" + issueKey
				ev := map[string]any{
					"event":     "issue_assigned",
					"key":       evKey,
					"title":     sdk.TruncateRunes("Assigned: "+label, 200),
					"view":      "issue",
					"viewArgs":  map[string]any{"issueKey": issueKey},
					"relations": issueRelations(p.ctx, issue),
					"at":        atStr,
				}
				if cur.StatusName != "" {
					ev["body"] = cur.StatusName
				}
				if u := buildIssueURL(baseURL, issueKey); u != "" {
					ev["url"] = u
				}
				rows = append(rows, eventRow{at: atStr, key: evKey, item: ev})
				continue
			}
			if cur.StatusID == prev.StatusID {
				continue
			}
			if sm, ok := nextSelfMoves[issueKey]; ok && sm.StatusID == cur.StatusID {
				delete(nextSelfMoves, issueKey)
				continue
			}
			fromName := prev.StatusName
			if fromName == "" {
				fromName = prev.StatusID
			}
			toName := cur.StatusName
			if toName == "" {
				toName = cur.StatusID
			}
			evKey := fmt.Sprintf("issue_moved:%s:%s->%s", issueKey, prev.StatusID, cur.StatusID)
			ev := map[string]any{
				"event":     "issue_moved",
				"key":       evKey,
				"title":     sdk.TruncateRunes("Moved: "+label, 200),
				"body":      fmt.Sprintf("%s -> %s", fromName, toName),
				"view":      "issue",
				"viewArgs":  map[string]any{"issueKey": issueKey},
				"relations": issueRelations(p.ctx, issue),
				"at":        atStr,
			}
			if u := buildIssueURL(baseURL, issueKey); u != "" {
				ev["url"] = u
			}
			rows = append(rows, eventRow{at: atStr, key: evKey, item: ev})
		}
	}

	p.state.PollInit = true
	p.state.PollIssues = current
	p.state.SelfMoves = nextSelfMoves
	st := p.state
	p.mu.Unlock()
	savePersistedState(st)

	slices.SortFunc(rows, func(a, b eventRow) int {
		if c := strings.Compare(b.at, a.at); c != 0 {
			return c
		}
		return strings.Compare(a.key, b.key)
	})
	events := make([]map[string]any, len(rows))
	for i, r := range rows {
		events[i] = r.item
	}
	return sdk.StructuredResult(fmt.Sprintf("%d events", len(events)), map[string]any{"events": events}), nil
}
