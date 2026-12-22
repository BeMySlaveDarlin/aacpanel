package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"aacpanel/plugins/sdk"
)

func (p *gitlabPlugin) pollEvents(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	baseURL, projectList, err := p.resolveTarget("")
	if err != nil {
		return nil, err
	}
	u, err := p.gl.Viewer(ctx, baseURL)
	if err != nil {
		return nil, err
	}
	// Two calls per project keep poll_events well inside host timeouts.
	results, err := fetchProjects(projectList, func(proj string) (projectData, error) {
		allMRs, err := p.gl.ListMergeRequests(ctx, baseURL, proj, "all", 20)
		if err != nil {
			return projectData{}, err
		}
		pipelines, err := p.gl.ListPipelines(ctx, baseURL, proj, pipelineQuery{}, 10)
		if err != nil {
			return projectData{}, err
		}
		return projectData{allMRs: allMRs, pipelines: pipelines}, nil
	})
	if err != nil {
		return nil, err
	}

	type eventRow struct {
		at   string
		key  string
		item map[string]any
	}
	var rows []eventRow
	for _, pd := range results {
		if pd.err != nil {
			continue
		}
		var opened []glMR
		for _, mr := range pd.allMRs {
			if mr.State == "opened" {
				opened = append(opened, mr)
			}
		}
		branches := myBranches(opened, u.Username)

		for _, pl := range pd.pipelines {
			if !isMyPipeline(pl, u.Username, branches) {
				continue
			}
			if glRunStatus(pl.Status, false) != "bad" {
				continue
			}
			key := fmt.Sprintf("pipeline_failed:%s:%d", pd.project, pl.ID)
			ev := map[string]any{
				"event":     "pipeline_failed",
				"key":       key,
				"title":     sdk.TruncateRunes("Pipeline failed: "+pipelineTitle(pl), 200),
				"body":      fmt.Sprintf("%s · %s", pd.project, pl.Ref),
				"view":      "pipeline",
				"viewArgs":  map[string]any{"project": pd.project, "pipeline_id": pl.ID},
				"relations": pipelineRelations(pd.project, pl),
			}
			if pl.WebURL != "" {
				ev["url"] = pl.WebURL
			}
			at := firstNonEmpty(pl.UpdatedAt, pl.CreatedAt)
			if at != "" {
				ev["at"] = at
			}
			rows = append(rows, eventRow{at: at, key: key, item: ev})
		}

		for _, mr := range pd.allMRs {
			if mr.State == "opened" && requestsMyReview(mr, u.Username) && !isMineMR(mr, u.Username) && !approvedByViewer(mr, u.Username) {
				key := fmt.Sprintf("review_requested:%s:%d", pd.project, mr.IID)
				ev := map[string]any{
					"event":     "review_requested",
					"key":       key,
					"title":     sdk.TruncateRunes(fmt.Sprintf("Review requested: !%d %s", mr.IID, mr.Title), 200),
					"body":      fmt.Sprintf("%s · @%s", pd.project, mr.Author.Username),
					"view":      "mr",
					"viewArgs":  map[string]any{"project": pd.project, "iid": mr.IID},
					"relations": mrRelations(pd.project, mr),
				}
				if mr.WebURL != "" {
					ev["url"] = mr.WebURL
				}
				if mr.UpdatedAt != "" {
					ev["at"] = mr.UpdatedAt
				}
				rows = append(rows, eventRow{at: mr.UpdatedAt, key: key, item: ev})
			}

			if mr.State == "merged" && isMineMR(mr, u.Username) {
				key := fmt.Sprintf("mr_merged:%s:%d", pd.project, mr.IID)
				at := ""
				if mr.MergedAt != nil {
					at = *mr.MergedAt
				} else {
					at = mr.UpdatedAt
				}
				ev := map[string]any{
					"event":     "mr_merged",
					"key":       key,
					"title":     sdk.TruncateRunes(fmt.Sprintf("MR merged: !%d %s", mr.IID, mr.Title), 200),
					"body":      fmt.Sprintf("%s · %s -> %s", pd.project, mr.SourceBranch, mr.TargetBranch),
					"view":      "mr",
					"viewArgs":  map[string]any{"project": pd.project, "iid": mr.IID},
					"relations": mrRelations(pd.project, mr),
				}
				if mr.WebURL != "" {
					ev["url"] = mr.WebURL
				}
				if at != "" {
					ev["at"] = at
				}
				rows = append(rows, eventRow{at: at, key: key, item: ev})
			}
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
