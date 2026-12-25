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
	ownNotFoundProjectHint     = "not found — renamed or deleted"
	foreignNotFoundProjectHint = "not found or token has no access"
	noAccessProjectHint        = "token has no access to this project"
)

func (p *gitlabPlugin) listHosts(_ context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	// Never read secrets or hit the network here: the host runs list_hosts
	// with an empty secrets directory before a token is configured.
	hosts := discoverGitLabHosts(p.ctx)
	opts := make([]sdk.Option, 0, len(hosts))
	for _, h := range hosts {
		hint := fmt.Sprintf("%d projects in contour", h.projects)
		if h.projects == 1 {
			hint = "1 project in contour"
		}
		opts = append(opts, sdk.Option{
			Value:     h.origin,
			Label:     h.origin,
			Group:     h.host,
			Hint:      hint,
			Suggested: true,
		})
	}
	note := "No GitLab hosts found in contour git remotes"
	if len(opts) == 1 {
		note = "1 GitLab host found in contour git remotes"
	} else if len(opts) > 1 {
		note = fmt.Sprintf("%d GitLab hosts found in contour git remotes", len(opts))
	}
	return sdk.BuildOptionsResult(opts, nil, nil, note), nil
}

func formatProjectHint(proj glProject, projects, renamedFrom []string) string {
	parts := make([]string, 0, 4)
	if proj.Visibility != "" {
		parts = append(parts, proj.Visibility)
	}
	if proj.Archived {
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

func projectGroup(proj glProject) string {
	if proj.Namespace.FullPath != "" {
		return proj.Namespace.FullPath
	}
	if idx := strings.LastIndex(proj.PathWithNamespace, "/"); idx > 0 {
		return proj.PathWithNamespace[:idx]
	}
	return proj.PathWithNamespace
}

func projectOption(proj glProject, isSuggested bool, projects, renamedFrom []string) sdk.Option {
	return sdk.Option{
		Value:       proj.PathWithNamespace,
		Label:       proj.PathWithNamespace,
		Group:       projectGroup(proj),
		Hint:        formatProjectHint(proj, projects, renamedFrom),
		Suggested:   isSuggested,
		Unavailable: false,
	}
}

func (p *gitlabPlugin) listProjects(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	baseURL, remoteHost, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	remotes := sdk.ContourRemotesByHost(p.ctx, remoteHost, 0)
	projects, truncated, err := p.gl.ListMembershipProjects(ctx, baseURL, sdk.MaxOptions)
	if err != nil {
		return nil, err
	}

	byKey := make(map[string]glProject, len(projects))
	memberKeys := make([]string, 0, len(projects))
	for _, proj := range projects {
		name := strings.TrimSpace(proj.PathWithNamespace)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, exists := byKey[key]; exists {
			continue
		}
		proj.PathWithNamespace = name
		byKey[key] = proj
		memberKeys = append(memberKeys, key)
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
		proj *glProject
		err  error
	}
	probes := sdk.ForEachBounded(missingKeys, maxProjectConcurrency, func(key string) probeResult {
		cr := remotes[key]
		projPath, err := validateProjectPath(cr.Path)
		if err != nil {
			return probeResult{err: err}
		}
		proj, err := p.gl.GetProject(ctx, baseURL, projPath)
		return probeResult{proj: proj, err: err}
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
		if u, err := p.gl.Viewer(ctx, baseURL); err == nil {
			viewer = u.Username
		}
	}

	extraSeen := make(map[string]bool)
	var extraResolvedKeys []string
	unavailableOpts := make([]sdk.Option, 0)
	for i, key := range missingKeys {
		cr := remotes[key]
		topGroup, _, _ := strings.Cut(cr.Path, "/")
		pr := probes[i]
		if pr.err == nil && pr.proj != nil && strings.TrimSpace(pr.proj.PathWithNamespace) != "" {
			canon := strings.TrimSpace(pr.proj.PathWithNamespace)
			canonKey := strings.ToLower(canon)
			if _, exists := byKey[canonKey]; !exists {
				resolved := *pr.proj
				resolved.PathWithNamespace = canon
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
		hint := foreignNotFoundProjectHint
		if code, ok := sdk.HTTPStatusOf(pr.err); ok {
			switch code {
			case http.StatusNotFound:
				if viewer != "" && strings.EqualFold(topGroup, viewer) {
					hint = ownNotFoundProjectHint
				} else {
					hint = foreignNotFoundProjectHint
				}
			case http.StatusUnauthorized, http.StatusForbidden:
				hint = noAccessProjectHint
			default:
				hint = "unavailable — " + sdk.ShortErr(pr.err)
			}
		} else if pr.err != nil {
			hint = "unavailable — " + sdk.ShortErr(pr.err)
		}
		unavailableOpts = append(unavailableOpts, sdk.Option{
			Value:       cr.Path,
			Label:       cr.Path,
			Group:       topGroup,
			Hint:        hint,
			Suggested:   true,
			Unavailable: true,
		})
	}

	var suggestedAvail []sdk.Option
	var otherAvail []sdk.Option
	for _, key := range memberKeys {
		proj := byKey[key]
		names, isSuggested := suggestedProjects[key]
		if isSuggested {
			suggestedAvail = append(suggestedAvail, projectOption(proj, true, names, renamedFrom[key]))
		} else {
			otherAvail = append(otherAvail, projectOption(proj, false, nil, nil))
		}
	}
	for _, key := range extraResolvedKeys {
		proj := byKey[key]
		suggestedAvail = append(suggestedAvail, projectOption(proj, true, suggestedProjects[key], renamedFrom[key]))
	}

	visible := len(projects)
	shown := min(sdk.MaxOptions, len(suggestedAvail)+len(unavailableOpts)+len(otherAvail))
	var note string
	switch {
	case truncated:
		note = fmt.Sprintf("%d+ projects visible to the token (showing first %d)", visible, shown)
	case visible == 1:
		note = "1 project visible to the token"
	default:
		note = fmt.Sprintf("%d projects visible to the token", visible)
	}
	return sdk.BuildOptionsResult(suggestedAvail, unavailableOpts, otherAvail, note), nil
}
