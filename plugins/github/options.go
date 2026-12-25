package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"aacpanel/plugins/sdk"
)

const (
	unavailableRepoHint = "token has no access — the token covers only its resource owner's repositories"
	ownNotFoundRepoHint = "not found — renamed or deleted"
)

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
	return sdk.TruncateRunes(strings.Join(parts, " · "), 300)
}

func (p *githubPlugin) repoOption(r ghRepo, isSuggested bool, projects, renamedFrom []string) sdk.Option {
	owner := r.Owner.Login
	if owner == "" {
		owner, _, _ = strings.Cut(r.FullName, "/")
	}
	return sdk.Option{
		Value:       r.FullName,
		Label:       r.FullName,
		Group:       owner,
		Hint:        formatRepoHint(r, projects, renamedFrom),
		Suggested:   isSuggested,
		Unavailable: false,
	}
}

func (p *githubPlugin) listRepos(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	remotes := sdk.ContourRemotesByHost(p.ctx, "github.com", 2)
	repos, truncated, err := p.gh.ListUserRepos(ctx, sdk.MaxOptions)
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
			suggestedProjects[key] = sdk.AppendUniqueSorted(suggestedProjects[key], cr.Projects...)
		} else {
			missingKeys = append(missingKeys, key)
		}
	}
	slices.Sort(missingKeys)

	type probeResult struct {
		repo *ghRepo
		err  error
	}
	probes := sdk.ForEachBounded(missingKeys, maxRepoConcurrency, func(key string) probeResult {
		cr := remotes[key]
		owner, name, err := splitRepo(cr.Path)
		if err != nil {
			return probeResult{err: err}
		}
		repo, err := p.gh.GetRepo(ctx, owner, name)
		return probeResult{repo: repo, err: err}
	})

	needViewer := false
	for _, pr := range probes {
		if code, ok := sdk.HTTPStatusOf(pr.err); ok && code == http.StatusNotFound {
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
	unavailableOpts := make([]sdk.Option, 0)
	for i, key := range missingKeys {
		cr := remotes[key]
		owner, _, _ := strings.Cut(cr.Path, "/")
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
			suggestedProjects[canonKey] = sdk.AppendUniqueSorted(suggestedProjects[canonKey], cr.Projects...)
			if !strings.EqualFold(canon, cr.Path) {
				renamedFrom[canonKey] = sdk.AppendUniqueSorted(renamedFrom[canonKey], cr.Path)
			}
			continue
		}
		hint := unavailableRepoHint
		if code, ok := sdk.HTTPStatusOf(pr.err); ok {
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
				hint = "unavailable — " + sdk.ShortErr(pr.err)
			}
		} else if pr.err != nil {
			hint = "unavailable — " + sdk.ShortErr(pr.err)
		}
		unavailableOpts = append(unavailableOpts, sdk.Option{
			Value:       cr.Path,
			Label:       cr.Path,
			Group:       owner,
			Hint:        hint,
			Suggested:   true,
			Unavailable: true,
		})
	}

	var suggestedAvail []sdk.Option
	var otherAvail []sdk.Option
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

	visible := len(repos)
	shown := min(sdk.MaxOptions, len(suggestedAvail)+len(unavailableOpts)+len(otherAvail))
	var note string
	switch {
	case truncated:
		note = fmt.Sprintf("%d+ repositories visible to the token (showing first %d)", visible, shown)
	case visible == 1:
		note = "1 repository visible to the token"
	default:
		note = fmt.Sprintf("%d repositories visible to the token", visible)
	}
	return sdk.BuildOptionsResult(suggestedAvail, unavailableOpts, otherAvail, note), nil
}
