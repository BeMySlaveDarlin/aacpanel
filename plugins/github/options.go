package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"aacpanel/plugins/sdk"
)

const (
	maxRepoOptions      = 1000
	unavailableRepoHint = "token has no access — the token covers only its resource owner's repositories"
)

type contourRemote struct {
	repo     string
	projects []string
}

func contourGitHubRemotes(ctx *sdk.ContourContext) map[string]*contourRemote {
	out := make(map[string]*contourRemote)
	if ctx == nil {
		return out
	}
	for _, proj := range ctx.Projects {
		for _, rawURL := range proj.Remotes {
			owner, name, ok := sdk.ParseGitRemoteRepo(rawURL, "github.com")
			if !ok {
				continue
			}
			full := owner + "/" + name
			key := strings.ToLower(full)
			entry, exists := out[key]
			if !exists {
				entry = &contourRemote{repo: full}
				out[key] = entry
			}
			if proj.Name != "" && !slices.Contains(entry.projects, proj.Name) {
				entry.projects = append(entry.projects, proj.Name)
			}
		}
	}
	for _, entry := range out {
		slices.Sort(entry.projects)
	}
	return out
}

func formatRepoHint(r ghRepo, projects []string) string {
	parts := make([]string, 0, 3)
	if r.Private {
		parts = append(parts, "private")
	} else {
		parts = append(parts, "public")
	}
	if r.Archived {
		parts = append(parts, "archived")
	}
	if len(projects) == 1 {
		parts = append(parts, "project "+projects[0])
	} else if len(projects) > 1 {
		parts = append(parts, "projects "+strings.Join(projects, ", "))
	}
	return truncateEvent(strings.Join(parts, " · "), 300)
}

func (p *githubPlugin) listRepos(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	remotes := contourGitHubRemotes(p.ctx)
	repos, truncated, err := p.gh.ListUserRepos(ctx, maxRepoOptions)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(repos))
	var suggestedAvail []map[string]any
	var otherAvail []map[string]any
	for _, r := range repos {
		if strings.TrimSpace(r.FullName) == "" {
			continue
		}
		key := strings.ToLower(r.FullName)
		if seen[key] {
			continue
		}
		seen[key] = true
		owner := r.Owner.Login
		if owner == "" {
			owner, _, _ = strings.Cut(r.FullName, "/")
		}
		cr, isSuggested := remotes[key]
		var projects []string
		if isSuggested {
			projects = cr.projects
		}
		opt := map[string]any{
			"value":       r.FullName,
			"label":       truncateEvent(r.FullName, 200),
			"group":       truncateEvent(owner, 120),
			"hint":        formatRepoHint(r, projects),
			"suggested":   isSuggested,
			"unavailable": false,
		}
		if isSuggested {
			suggestedAvail = append(suggestedAvail, opt)
		} else {
			otherAvail = append(otherAvail, opt)
		}
	}

	missingKeys := make([]string, 0)
	for key := range remotes {
		if !seen[key] {
			missingKeys = append(missingKeys, key)
		}
	}
	slices.Sort(missingKeys)

	unavailableOpts := make([]map[string]any, 0, len(missingKeys))
	for _, key := range missingKeys {
		cr := remotes[key]
		owner, _, _ := strings.Cut(cr.repo, "/")
		unavailableOpts = append(unavailableOpts, map[string]any{
			"value":       cr.repo,
			"label":       truncateEvent(cr.repo, 200),
			"group":       truncateEvent(owner, 120),
			"hint":        truncateEvent(unavailableRepoHint, 300),
			"suggested":   true,
			"unavailable": true,
		})
	}

	// Keep suggested and unavailable contour remotes ahead of the 1000-option ceiling
	// so inaccessible remotes remain visible even on large accounts.
	options := make([]map[string]any, 0, min(maxRepoOptions, len(suggestedAvail)+len(unavailableOpts)+len(otherAvail)))
	appendUpTo := func(list []map[string]any) {
		for _, opt := range list {
			if len(options) >= maxRepoOptions {
				return
			}
			options = append(options, opt)
		}
	}
	appendUpTo(suggestedAvail)
	appendUpTo(unavailableOpts)
	appendUpTo(otherAvail)

	visible := len(repos)
	var note string
	switch {
	case truncated:
		note = fmt.Sprintf("%d+ repositories visible to the token (showing first %d)", visible, len(options))
	case visible == 1:
		note = "1 repository visible to the token"
	default:
		note = fmt.Sprintf("%d repositories visible to the token", visible)
	}
	note = truncateEvent(note, 500)
	return sdk.StructuredResult(note, map[string]any{
		"options": options,
		"note":    note,
	}), nil
}
