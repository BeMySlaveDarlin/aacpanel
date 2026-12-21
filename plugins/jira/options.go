package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"aacpanel/plugins/sdk"
)

func suggestedProjectPrefixes(ctx *sdk.ContourContext) map[string]bool {
	out := make(map[string]bool)
	if ctx == nil {
		return out
	}
	for _, s := range ctx.Sessions {
		if key := sdk.ExtractExternalKey(s.Branch); key != "" {
			if prefix, _, ok := strings.Cut(key, "-"); ok && prefix != "" {
				out[strings.ToUpper(prefix)] = true
			}
		}
	}
	return out
}

func (p *jiraPlugin) listProjects(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	baseURL, email, err := p.requireConfig()
	if err != nil {
		return nil, err
	}
	projects, stale, err := p.loadProjects(ctx, baseURL, email, true)
	if err != nil {
		return nil, err
	}
	suggestedPrefixes := suggestedProjectPrefixes(p.ctx)
	var suggested []sdk.Option
	var other []sdk.Option
	for _, proj := range projects {
		name := strings.TrimSpace(proj.Name)
		label := proj.Key
		if name != "" && !strings.EqualFold(name, proj.Key) {
			label = fmt.Sprintf("%s · %s", proj.Key, name)
		}
		opt := sdk.Option{
			Value:     proj.Key,
			Label:     label,
			Hint:      proj.Style,
			Suggested: suggestedPrefixes[strings.ToUpper(proj.Key)],
		}
		if opt.Suggested {
			suggested = append(suggested, opt)
		} else {
			other = append(other, opt)
		}
	}
	sortOpts := func(list []sdk.Option) {
		slices.SortFunc(list, func(a, b sdk.Option) int {
			return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
		})
	}
	sortOpts(suggested)
	sortOpts(other)

	total := len(suggested) + len(other)
	note := fmt.Sprintf("%d projects available", total)
	if total == 1 {
		note = "1 project available"
	}
	if stale {
		note += " (stale; rate limited)"
	}
	return sdk.BuildOptionsResult(suggested, nil, other, note), nil
}

func (p *jiraPlugin) listStatuses(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	baseURL, email, err := p.requireConfig()
	if err != nil {
		return nil, err
	}
	projects := p.configuredProjects()
	statuses, stale, err := p.loadWorkflowStatuses(ctx, baseURL, email, projects, true)
	if err != nil {
		return nil, err
	}
	opts := make([]sdk.Option, 0, len(statuses))
	for _, st := range statuses {
		label := strings.TrimSpace(st.Name)
		if label == "" {
			label = st.ID
		}
		group := strings.TrimSpace(st.StatusCategory.Name)
		opts = append(opts, sdk.Option{
			Value: st.ID,
			Label: label,
			Group: group,
			Hint:  st.ID,
		})
	}
	note := fmt.Sprintf("%d statuses available", len(opts))
	if len(opts) == 1 {
		note = "1 status available"
	}
	if len(projects) > 0 {
		note += " for " + strings.Join(projects, ", ")
	}
	if stale {
		note += " (stale; rate limited)"
	}
	return sdk.BuildOptionsResult(nil, nil, opts, note), nil
}
