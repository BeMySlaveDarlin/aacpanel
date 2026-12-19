package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"aacpanel/plugins/sdk"
)

func (p *githubPlugin) pollEvents(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	viewer, repos, err := p.loadReposData(ctx, "")
	if err != nil {
		return nil, err
	}
	type eventRow struct {
		at   string
		key  string
		item map[string]any
	}
	var rows []eventRow

	for _, rd := range repos {
		branches := myBranches(rd.pulls, viewer)
		for _, run := range rd.runs {
			if !isMyRun(run, viewer, branches) {
				continue
			}
			if runStatusOf(run.Status, run.Conclusion) != "bad" {
				continue
			}
			attempt := run.RunAttempt
			if attempt <= 0 {
				attempt = 1
			}
			key := fmt.Sprintf("ci_failed:%s:%d:%d", rd.repo, run.ID, attempt)
			runTitle := run.DisplayTitle
			if runTitle == "" {
				runTitle = run.Name
			}
			ev := map[string]any{
				"event":     "ci_failed",
				"key":       key,
				"title":     truncateEvent("CI failed: "+runTitle, 200),
				"body":      fmt.Sprintf("%s · %s", rd.repo, run.HeadBranch),
				"view":      "run",
				"viewArgs":  map[string]any{"repo": rd.repo, "run_id": run.ID},
				"relations": runRelations(rd.repo, run),
			}
			if run.HTMLURL != "" {
				ev["url"] = run.HTMLURL
			}
			if run.UpdatedAt != "" {
				ev["at"] = run.UpdatedAt
			}
			rows = append(rows, eventRow{at: run.UpdatedAt, key: key, item: ev})
		}

		for _, pr := range rd.pulls {
			if !requestsMyReview(pr, viewer) || isMinePR(pr, viewer) {
				continue
			}
			key := fmt.Sprintf("review_requested:%s:%d", rd.repo, pr.Number)
			ev := map[string]any{
				"event":     "review_requested",
				"key":       key,
				"title":     truncateEvent(fmt.Sprintf("Review requested: #%d %s", pr.Number, pr.Title), 200),
				"body":      fmt.Sprintf("%s · @%s", rd.repo, pr.User.Login),
				"view":      "pr",
				"viewArgs":  map[string]any{"repo": rd.repo, "number": pr.Number},
				"relations": prRelations(rd.repo, pr),
			}
			if pr.HTMLURL != "" {
				ev["url"] = pr.HTMLURL
			}
			if pr.UpdatedAt != "" {
				ev["at"] = pr.UpdatedAt
			}
			rows = append(rows, eventRow{at: pr.UpdatedAt, key: key, item: ev})
		}

		closed, err := p.gh.ListPulls(ctx, rd.owner, rd.name, "closed")
		if err != nil {
			return nil, err
		}
		for _, pr := range closed {
			if pr.MergedAt == nil || !isMinePR(pr, viewer) {
				continue
			}
			key := fmt.Sprintf("pr_merged:%s:%d", rd.repo, pr.Number)
			ev := map[string]any{
				"event":     "pr_merged",
				"key":       key,
				"title":     truncateEvent(fmt.Sprintf("PR merged: #%d %s", pr.Number, pr.Title), 200),
				"body":      fmt.Sprintf("%s · %s -> %s", rd.repo, pr.Head.Ref, pr.Base.Ref),
				"view":      "pr",
				"viewArgs":  map[string]any{"repo": rd.repo, "number": pr.Number},
				"relations": prRelations(rd.repo, pr),
			}
			if pr.HTMLURL != "" {
				ev["url"] = pr.HTMLURL
			}
			ev["at"] = *pr.MergedAt
			rows = append(rows, eventRow{at: *pr.MergedAt, key: key, item: ev})
		}
	}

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

func truncateEvent(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
