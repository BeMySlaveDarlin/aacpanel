package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"aacpanel/plugins/sdk"
)

const (
	maxRepoOptions      = 1000
	unavailableRepoHint = "token has no access — the token covers only its resource owner's repositories"
	ownNotFoundRepoHint = "not found — renamed or deleted"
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

func formatRepoHint(r ghRepo, projects, renamedFrom []string) string {
	parts := make([]string, 0, 4)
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
	if len(renamedFrom) > 0 {
		parts = append(parts, "renamed from "+strings.Join(renamedFrom, ", "))
	}
	return truncateEvent(strings.Join(parts, " · "), 300)
}

func appendUniqueSorted(dst []string, items ...string) []string {
	for _, it := range items {
		if it != "" && !slices.Contains(dst, it) {
			dst = append(dst, it)
		}
	}
	slices.Sort(dst)
	return dst
}

func (p *githubPlugin) repoOption(r ghRepo, isSuggested bool, projects, renamedFrom []string) map[string]any {
	owner := r.Owner.Login
	if owner == "" {
		owner, _, _ = strings.Cut(r.FullName, "/")
	}
	return map[string]any{
		"value":       r.FullName,
		"label":       truncateEvent(r.FullName, 200),
		"group":       truncateEvent(owner, 120),
		"hint":        formatRepoHint(r, projects, renamedFrom),
		"suggested":   isSuggested,
		"unavailable": false,
	}
}

func (p *githubPlugin) listRepos(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	remotes := contourGitHubRemotes(p.ctx)
	repos, truncated, err := p.gh.ListUserRepos(ctx, maxRepoOptions)
	if err != nil {
		return nil, err
	}

	byKey := make(map[string]ghRepo, len(repos))
	userRepoKeys := make([]string, 0, len(repos))
	for _, r := range repos {
		name := strings.TrimSpace(r.FullName)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, exists := byKey[key]; exists {
			continue
		}
		r.FullName = name
		byKey[key] = r
		userRepoKeys = append(userRepoKeys, key)
	}

	suggestedProjects := make(map[string][]string, len(remotes))
	renamedFrom := make(map[string][]string)
	missingKeys := make([]string, 0)
	for key, cr := range remotes {
		if _, exists := byKey[key]; exists {
			suggestedProjects[key] = appendUniqueSorted(suggestedProjects[key], cr.projects...)
		} else {
			missingKeys = append(missingKeys, key)
		}
	}
	slices.Sort(missingKeys)

	type probeResult struct {
		repo *ghRepo
		err  error
	}
	probes := make([]probeResult, len(missingKeys))
	if len(missingKeys) > 0 {
		workers := maxRepoConcurrency
		if workers < 1 {
			workers = 1
		}
		if workers > len(missingKeys) {
			workers = len(missingKeys)
		}
		jobs := make(chan int, len(missingKeys))
		for i := range missingKeys {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					cr := remotes[missingKeys[idx]]
					owner, name, err := splitRepo(cr.repo)
					if err != nil {
						probes[idx] = probeResult{err: err}
						continue
					}
					repo, err := p.gh.GetRepo(ctx, owner, name)
					probes[idx] = probeResult{repo: repo, err: err}
				}
			}()
		}
		wg.Wait()
	}

	needViewer := false
	for _, pr := range probes {
		if code, ok := httpStatusOf(pr.err); ok && code == http.StatusNotFound {
			needViewer = true
			break
		}
	}
	viewer := ""
	if needViewer {
		if login, err := p.gh.ViewerLogin(ctx); err == nil {
			viewer = login
		}
	}

	extraSeen := make(map[string]bool)
	var extraResolvedKeys []string
	unavailableOpts := make([]map[string]any, 0)
	for i, key := range missingKeys {
		cr := remotes[key]
		owner, _, _ := strings.Cut(cr.repo, "/")
		pr := probes[i]
		if pr.err == nil && pr.repo != nil && strings.TrimSpace(pr.repo.FullName) != "" {
			canon := strings.TrimSpace(pr.repo.FullName)
			canonKey := strings.ToLower(canon)
			if _, exists := byKey[canonKey]; !exists {
				resolved := *pr.repo
				resolved.FullName = canon
				byKey[canonKey] = resolved
				if !extraSeen[canonKey] {
					extraSeen[canonKey] = true
					extraResolvedKeys = append(extraResolvedKeys, canonKey)
				}
			}
			suggestedProjects[canonKey] = appendUniqueSorted(suggestedProjects[canonKey], cr.projects...)
			if !strings.EqualFold(canon, cr.repo) {
				renamedFrom[canonKey] = appendUniqueSorted(renamedFrom[canonKey], cr.repo)
			}
			continue
		}
		hint := unavailableRepoHint
		if code, ok := httpStatusOf(pr.err); ok {
			switch code {
			case http.StatusNotFound:
				if viewer != "" && strings.EqualFold(owner, viewer) {
					hint = ownNotFoundRepoHint
				} else {
					hint = unavailableRepoHint
				}
			case http.StatusUnauthorized, http.StatusForbidden:
				hint = unavailableRepoHint
			default:
				hint = "unavailable — " + shortRepoErr(pr.err)
			}
		} else if pr.err != nil {
			hint = "unavailable — " + shortRepoErr(pr.err)
		}
		unavailableOpts = append(unavailableOpts, map[string]any{
			"value":       cr.repo,
			"label":       truncateEvent(cr.repo, 200),
			"group":       truncateEvent(owner, 120),
			"hint":        truncateEvent(hint, 300),
			"suggested":   true,
			"unavailable": true,
		})
	}

	var suggestedAvail []map[string]any
	var otherAvail []map[string]any
	for _, key := range userRepoKeys {
		r := byKey[key]
		projects, isSuggested := suggestedProjects[key]
		if isSuggested {
			suggestedAvail = append(suggestedAvail, p.repoOption(r, true, projects, renamedFrom[key]))
		} else {
			otherAvail = append(otherAvail, p.repoOption(r, false, nil, nil))
		}
	}
	for _, key := range extraResolvedKeys {
		r := byKey[key]
		suggestedAvail = append(suggestedAvail, p.repoOption(r, true, suggestedProjects[key], renamedFrom[key]))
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
