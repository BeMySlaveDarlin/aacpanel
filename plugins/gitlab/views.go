package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"aacpanel/plugins/sdk"
)

var maxProjectConcurrency = sdk.DefaultConcurrency

type projectData struct {
	project   string
	mrs       []glMR
	pipelines []glPipeline
	allMRs    []glMR
	err       error
}

type gitlabPlugin struct {
	ctx   *sdk.ContourContext
	gl    *glClient
	cache *sdk.Cache
}

func (p *gitlabPlugin) invalidateProject(project string) {
	if p.cache != nil {
		p.cache.InvalidateTag(project)
	}
	if p.gl != nil {
		p.gl.InvalidateProject(project)
	}
}

type globalMRSnapshot struct {
	viewer string
	mrs    []glMR
}

func mrProjectPath(mr glMR) string {
	if full := strings.TrimSpace(mr.References.Full); full != "" {
		if path, _, ok := strings.Cut(full, "!"); ok && path != "" {
			return strings.Trim(path, "/")
		}
	}
	if mr.WebURL != "" {
		if u, err := url.Parse(mr.WebURL); err == nil {
			if path, _, ok := strings.Cut(u.Path, "/-/merge_requests/"); ok {
				return strings.Trim(path, "/")
			}
		}
	}
	return ""
}

func (p *gitlabPlugin) loadGlobalMRs(ctx context.Context, baseURL string) (viewer string, mrs []glMR, err error) {
	key := "global_mrs:" + baseURL
	if cached, ok := p.cache.Get(key); ok {
		snap := cached.(*globalMRSnapshot)
		return snap.viewer, snap.mrs, nil
	}
	viewer, combined, err := p.gl.FetchGlobalMRs(ctx, baseURL)
	if err != nil {
		return "", nil, err
	}
	snap := &globalMRSnapshot{viewer: viewer, mrs: combined}
	p.cache.Set(key, snap, "*")
	return snap.viewer, snap.mrs, nil
}

func (p *gitlabPlugin) loadPipelinesCached(ctx context.Context, baseURL string, projectList []string, branch string) ([]projectData, error) {
	return fetchProjects(projectList, func(proj string) (projectData, error) {
		plKey := "pipelines:" + strings.ToLower(proj) + ":" + branch
		if cached, ok := p.cache.Get(plKey); ok {
			return projectData{pipelines: cached.([]glPipeline)}, nil
		}
		pipelines, err := p.gl.ListPipelines(ctx, baseURL, proj, branch, 10)
		if err != nil {
			return projectData{}, err
		}
		p.cache.Set(plKey, pipelines, proj)
		return projectData{pipelines: pipelines}, nil
	})
}

func (p *gitlabPlugin) resolveTarget(filter string) (baseURL string, projects []string, err error) {
	baseURL, remoteHost, err := resolveBaseURL(p.ctx)
	if err != nil {
		return "", nil, err
	}
	if filter = strings.TrimSpace(filter); filter != "" {
		clean, err := validateProjectPath(filter)
		if err != nil {
			return "", nil, err
		}
		return baseURL, []string{clean}, nil
	}
	configured := sdk.StringSliceSetting(p.ctx.Settings, "projects")
	if len(configured) > 0 {
		out := make([]string, 0, len(configured))
		for _, proj := range configured {
			clean, err := validateProjectPath(proj)
			if err != nil {
				return "", nil, err
			}
			if !slices.Contains(out, clean) {
				out = append(out, clean)
			}
		}
		slices.Sort(out)
		return baseURL, out, nil
	}
	discovered := sdk.DiscoverHostProjects(p.ctx, remoteHost, 0)
	if len(discovered) == 0 {
		return "", nil, fmt.Errorf("no GitLab projects configured in settings.projects or contour git remotes for %s", remoteHost)
	}
	return baseURL, discovered, nil
}

func fetchProjects(projectList []string, fn func(project string) (projectData, error)) ([]projectData, error) {
	outcomes, err := sdk.FetchIsolated(projectList, maxProjectConcurrency, fn, func(proj string) string { return proj })
	if err != nil {
		return nil, err
	}
	results := make([]projectData, len(outcomes))
	for i, o := range outcomes {
		pd := o.Value
		pd.project = projectList[i]
		pd.err = o.Err
		results[i] = pd
	}
	return results, nil
}

func isMineMR(mr glMR, viewer string) bool {
	return strings.EqualFold(mr.Author.Username, viewer)
}

func requestsMyReview(mr glMR, viewer string) bool {
	for _, r := range mr.Reviewers {
		if strings.EqualFold(r.Username, viewer) {
			return true
		}
	}
	return false
}

func approvedByViewer(mr glMR, viewer string) bool {
	for _, a := range mr.ApprovedBy {
		if strings.EqualFold(a.User.Username, viewer) {
			return true
		}
	}
	return false
}

func isRetryablePipelineStatus(status string) bool {
	st := glRunStatus(status, false)
	return st == "bad" || st == "cancelled"
}

func mrTitleText(iid int, title string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	return fmt.Sprintf("MR !%d", iid)
}

func pipelineSubtitle(ref, sha string) string {
	switch {
	case ref != "" && sha != "":
		return ref + " · " + sha
	case ref != "":
		return ref
	default:
		return sha
	}
}

func retryPipelineTitle(status string) string {
	if strings.EqualFold(status, "failed") {
		return "Retry failed"
	}
	return "Retry"
}

func isDraftMR(mr glMR) bool {
	return mr.Draft || mr.WorkInProg
}

func myBranches(mrs []glMR, viewer string) map[string]bool {
	out := make(map[string]bool)
	for _, mr := range mrs {
		if isMineMR(mr, viewer) && mr.SourceBranch != "" {
			out[mr.SourceBranch] = true
		}
	}
	return out
}

func isMyPipeline(pl glPipeline, viewer string, branches map[string]bool) bool {
	if pl.User != nil && pl.User.Username != "" {
		if strings.EqualFold(pl.User.Username, viewer) {
			return true
		}
		return pl.Ref != "" && branches[pl.Ref]
	}
	// GitLab's list pipelines endpoint omits user; scope to the viewer's MR branches
	// when available, otherwise keep project pipelines visible.
	if len(branches) > 0 && pl.Ref != "" {
		return branches[pl.Ref]
	}
	return true
}

func glRunStatus(status string, allowFailure bool) string {
	switch strings.ToLower(status) {
	case "success":
		return "ok"
	case "failed":
		if allowFailure {
			return "warn"
		}
		return "bad"
	case "running":
		return "running"
	case "pending", "created", "waiting_for_resource", "preparing", "scheduled":
		return "queued"
	case "canceled", "cancelled":
		return "cancelled"
	case "skipped", "manual":
		return "skipped"
	default:
		return "unknown"
	}
}

func pipelineWorkflowKey(pl glPipeline) string {
	switch {
	case pl.Name != "":
		return "name:" + pl.Name
	case pl.Source != "":
		return "source:" + pl.Source
	default:
		return "pipeline"
	}
}

func pipelineTitle(pl glPipeline) string {
	if pl.Name != "" {
		return pl.Name
	}
	if pl.Source != "" {
		return fmt.Sprintf("Pipeline #%d (%s)", pl.ID, pl.Source)
	}
	return fmt.Sprintf("Pipeline #%d", pl.ID)
}

func mrRelations(project string, mr glMR) map[string]any {
	return sdk.MakeRelations(
		project,
		mr.SourceBranch,
		fmt.Sprintf("Work on GitLab MR %s!%d: %s", project, mr.IID, mr.Title),
		mr.Title, mr.SourceBranch,
	)
}

func pipelineRelations(project string, pl glPipeline) map[string]any {
	title := pipelineTitle(pl)
	return sdk.MakeRelations(
		project,
		pl.Ref,
		fmt.Sprintf("Inspect GitLab pipeline %s#%d (%s)", project, pl.ID, title),
		title, pl.Ref,
	)
}

func countChipPipelines(pipelines []glPipeline, viewer string, branches map[string]bool, now time.Time) (failedPairs, activeRuns int) {
	items := make([]sdk.CIRun, len(pipelines))
	for i, pl := range pipelines {
		items[i] = sdk.CIRun{
			WorkflowKey: pipelineWorkflowKey(pl),
			Branch:      pl.Ref,
			Status:      glRunStatus(pl.Status, false),
			CreatedAt:   pl.CreatedAt,
			UpdatedAt:   pl.UpdatedAt,
			ID:          pl.ID,
			Mine:        isMyPipeline(pl, viewer, branches),
		}
	}
	return sdk.CountCurrentCI(items, now)
}

func (p *gitlabPlugin) viewChip(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	const cacheKey = "view_chip"
	if cached, ok := p.cache.Get(cacheKey); ok {
		return cached.(*sdk.CallResult), nil
	}
	baseURL, projectList, err := p.resolveTarget("")
	if err != nil {
		return nil, err
	}
	viewer, globalMRs, err := p.loadGlobalMRs(ctx, baseURL)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(projectList))
	for _, proj := range projectList {
		allowed[strings.ToLower(proj)] = true
	}
	mrsByProj := make(map[string][]glMR, len(projectList))
	mrCount := 0
	reviewWaiting := false
	for _, mr := range globalMRs {
		proj := mrProjectPath(mr)
		pk := strings.ToLower(proj)
		if !allowed[pk] {
			continue
		}
		mrsByProj[pk] = append(mrsByProj[pk], mr)
		mine := isMineMR(mr, viewer)
		rev := requestsMyReview(mr, viewer)
		if mine || rev {
			mrCount++
		}
		if rev && !mine && !approvedByViewer(mr, viewer) {
			reviewWaiting = true
		}
	}
	projects, err := p.loadPipelinesCached(ctx, baseURL, projectList, "")
	if err != nil {
		return nil, err
	}
	ciFailed := 0
	ciActive := 0
	now := time.Now()
	for _, pd := range projects {
		if pd.err != nil {
			continue
		}
		branches := myBranches(mrsByProj[strings.ToLower(pd.project)], viewer)
		failed, active := countChipPipelines(pd.pipelines, viewer, branches, now)
		ciFailed += failed
		ciActive += active
	}
	summary, data := sdk.BuildChip("mr", mrCount, reviewWaiting, ciFailed, ciActive, "mrs", "pipelines")
	res := sdk.StructuredResult(summary, data)
	p.cache.Set(cacheKey, res, "*")
	return res, nil
}

func (p *gitlabPlugin) viewMRs(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project string `json:"project"`
	}
	_ = json.Unmarshal(rawArgs, &args)
	cacheKey := "view_mrs:" + strings.TrimSpace(args.Project)
	if cached, ok := p.cache.Get(cacheKey); ok {
		return cached.(*sdk.CallResult), nil
	}

	baseURL, projectList, err := p.resolveTarget(args.Project)
	if err != nil {
		return nil, err
	}
	viewer, globalMRs, err := p.loadGlobalMRs(ctx, baseURL)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]string, len(projectList))
	for _, proj := range projectList {
		allowed[strings.ToLower(proj)] = proj
	}

	var items []sdk.ListItem
	for _, mr := range globalMRs {
		rawProj := mrProjectPath(mr)
		proj, ok := allowed[strings.ToLower(rawProj)]
		if !ok {
			continue
		}
		mine := isMineMR(mr, viewer)
		rev := requestsMyReview(mr, viewer)
		if !mine && !rev {
			continue
		}
		approvedByMe := approvedByViewer(mr, viewer)
		group := "Mine"
		if !mine && rev {
			if approvedByMe {
				group = "Approved by you"
			} else {
				group = "Review requested"
			}
		}
		badges := make([]map[string]any, 0, 4)
		if isDraftMR(mr) {
			badges = append(badges, sdk.MakeBadge("draft", "idle", ""))
		}
		if mr.HeadPipeline != nil {
			st := glRunStatus(mr.HeadPipeline.Status, false)
			badges = append(badges, sdk.MakeBadge("CI "+sdk.RunLabel(st), sdk.RunTone(st), "ci"))
		}
		if rev && !mine && approvedByMe {
			badges = append(badges, sdk.MakeBadge("approved", "ok", ""))
		} else {
			if mr.Approved != nil {
				if *mr.Approved {
					badges = append(badges, sdk.MakeBadge("approved", "ok", ""))
				} else {
					badges = append(badges, sdk.MakeBadge("needs approval", "warn", ""))
				}
			} else if len(mr.ApprovedBy) > 0 {
				badges = append(badges, sdk.MakeBadge(fmt.Sprintf("%d approved", len(mr.ApprovedBy)), "ok", ""))
			}
			if rev && !mine {
				badges = append(badges, sdk.MakeBadge("review", "warn", "mr"))
			}
		}
		var rowActions []map[string]any
		if !mine && !approvedByMe {
			rowActions = []map[string]any{
				{
					"tool":  "approve_mr",
					"title": "Approve",
					"tone":  "ok",
					"group": "review",
					"args":  map[string]any{"project": proj, "iid": mr.IID},
				},
			}
		}
		items = append(items, sdk.ListItem{
			ID:        fmt.Sprintf("%s!%d", proj, mr.IID),
			Title:     mrTitleText(mr.IID, mr.Title),
			Subtitle:  fmt.Sprintf("%s → %s · @%s", mr.SourceBranch, mr.TargetBranch, mr.Author.Username),
			Group:     group,
			Badges:    badges,
			URL:       mr.WebURL,
			OpenArgs:  map[string]any{"project": proj, "iid": mr.IID},
			Relations: mrRelations(proj, mr),
			Actions:   rowActions,
			UpdatedAt: mr.UpdatedAt,
		})
	}

	sdk.SortListItemsDesc(items)
	data := sdk.BuildListView("Merge Requests", "No open merge requests for this contour.", items)
	res := sdk.StructuredResult(fmt.Sprintf("%d merge requests", len(items)), data)
	tag := "*"
	if strings.TrimSpace(args.Project) != "" {
		tag = strings.TrimSpace(args.Project)
	}
	p.cache.Set(cacheKey, res, tag)
	return res, nil
}

func (p *gitlabPlugin) viewPipelines(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project string `json:"project"`
		Branch  string `json:"branch"`
	}
	_ = json.Unmarshal(rawArgs, &args)
	cacheKey := "view_pipelines:" + strings.TrimSpace(args.Project) + ":" + strings.TrimSpace(args.Branch)
	if cached, ok := p.cache.Get(cacheKey); ok {
		return cached.(*sdk.CallResult), nil
	}

	baseURL, projectList, err := p.resolveTarget(args.Project)
	if err != nil {
		return nil, err
	}
	viewer := ""
	mrsByProj := make(map[string][]glMR)
	if args.Branch == "" {
		var globalMRs []glMR
		viewer, globalMRs, err = p.loadGlobalMRs(ctx, baseURL)
		if err != nil {
			return nil, err
		}
		for _, mr := range globalMRs {
			pk := strings.ToLower(mrProjectPath(mr))
			mrsByProj[pk] = append(mrsByProj[pk], mr)
		}
	}
	results, err := p.loadPipelinesCached(ctx, baseURL, projectList, args.Branch)
	if err != nil {
		return nil, err
	}

	var items []sdk.ListItem
	for _, pd := range results {
		if pd.err != nil {
			continue
		}
		var branches map[string]bool
		if args.Branch == "" {
			branches = myBranches(mrsByProj[strings.ToLower(pd.project)], viewer)
		}
		for _, pl := range pd.pipelines {
			if args.Branch == "" && !isMyPipeline(pl, viewer, branches) {
				continue
			}
			st := glRunStatus(pl.Status, false)
			var rowActions []map[string]any
			if isRetryablePipelineStatus(pl.Status) {
				rowActions = []map[string]any{
					{
						"tool":  "retry_pipeline",
						"title": retryPipelineTitle(pl.Status),
						"group": "ci",
						"args":  map[string]any{"project": pd.project, "pipeline_id": pl.ID},
					},
				}
			}
			items = append(items, sdk.ListItem{
				ID:        fmt.Sprintf("%s#%d", pd.project, pl.ID),
				Title:     pipelineTitle(pl),
				Subtitle:  pipelineSubtitle(pl.Ref, sdk.ShortSHA(pl.SHA)),
				Badges:    []map[string]any{sdk.MakeBadge(sdk.RunLabel(st), sdk.RunTone(st), "ci")},
				URL:       pl.WebURL,
				OpenArgs:  map[string]any{"project": pd.project, "pipeline_id": pl.ID},
				Relations: pipelineRelations(pd.project, pl),
				Actions:   rowActions,
				UpdatedAt: firstNonEmpty(pl.UpdatedAt, pl.CreatedAt),
			})
		}
	}

	sdk.SortListItemsDesc(items)
	title := "CI/CD Pipelines"
	if args.Branch != "" {
		title = "CI/CD · " + args.Branch
	}
	data := sdk.BuildListView(title, "No pipelines found.", items)
	res := sdk.StructuredResult(fmt.Sprintf("%d pipelines", len(items)), data)
	tag := "*"
	if strings.TrimSpace(args.Project) != "" {
		tag = strings.TrimSpace(args.Project)
	}
	p.cache.Set(cacheKey, res, tag)
	return res, nil
}

func (p *gitlabPlugin) viewMR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project string `json:"project"`
		IID     int    `json:"iid"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.IID <= 0 {
		return nil, fmt.Errorf("iid must be positive")
	}
	projPath, err := validateProjectPath(args.Project)
	if err != nil {
		return nil, err
	}
	baseURL, _, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	viewer, err := p.gl.Viewer(ctx, baseURL)
	if err != nil {
		return nil, err
	}
	var (
		mr          *glMR
		approvals   *glApprovals
		discussions []glDiscussion
		diffs       []glDiff
		mrPipelines []glPipeline
		mrErr       error
		discErr     error
		diffErr     error
		wg          sync.WaitGroup
	)
	wg.Add(5)
	go func() {
		defer wg.Done()
		mr, mrErr = p.gl.GetMergeRequest(ctx, baseURL, projPath, args.IID)
	}()
	go func() {
		defer wg.Done()
		// Older GitLab editions or restricted projects may return 403/404 here.
		if a, err := p.gl.GetMRApprovals(ctx, baseURL, projPath, args.IID); err == nil {
			approvals = a
		}
	}()
	go func() {
		defer wg.Done()
		discussions, discErr = p.gl.ListMRDiscussions(ctx, baseURL, projPath, args.IID)
	}()
	go func() {
		defer wg.Done()
		diffs, diffErr = p.gl.ListMRDiffs(ctx, baseURL, projPath, args.IID)
	}()
	go func() {
		defer wg.Done()
		if list, err := p.gl.ListMRPipelines(ctx, baseURL, projPath, args.IID); err == nil {
			mrPipelines = list
		}
	}()
	wg.Wait()
	for _, e := range []error{mrErr, discErr, diffErr} {
		if e != nil {
			return nil, e
		}
	}

	pl := mr.HeadPipeline
	if pl == nil && len(mrPipelines) > 0 {
		pl = &mrPipelines[0]
	}

	tone := "ok"
	badges := make([]map[string]any, 0, 4)
	if mr.MergedAt != nil || mr.State == "merged" {
		badges = append(badges, sdk.MakeBadge("merged", "ok", ""))
	} else if mr.State != "opened" {
		badges = append(badges, sdk.MakeBadge(mr.State, "idle", ""))
		tone = "idle"
	} else if isDraftMR(*mr) {
		badges = append(badges, sdk.MakeBadge("draft", "idle", ""))
		tone = "idle"
	}
	if pl != nil {
		st := glRunStatus(pl.Status, false)
		ciTone := sdk.RunTone(st)
		badges = append(badges, sdk.MakeBadge("CI "+sdk.RunLabel(st), ciTone, "ci"))
		tone = sdk.WorseTone(tone, ciTone)
	}

	approvedByMe := false
	approvalSummary := "none"
	if approvals != nil {
		names := make([]string, 0, len(approvals.ApprovedBy))
		for _, a := range approvals.ApprovedBy {
			if a.User.Username != "" {
				names = append(names, "@"+a.User.Username)
				if strings.EqualFold(a.User.Username, viewer.Username) {
					approvedByMe = true
				}
			}
		}
		switch {
		case approvals.Approved && len(names) > 0:
			approvalSummary = "approved by " + strings.Join(names, ", ")
			badges = append(badges, sdk.MakeBadge("approved", "ok", ""))
		case approvals.Approved:
			approvalSummary = "approved"
			badges = append(badges, sdk.MakeBadge("approved", "ok", ""))
		case approvals.ApprovalsLeft > 0:
			approvalSummary = fmt.Sprintf("%d left", approvals.ApprovalsLeft)
			if len(names) > 0 {
				approvalSummary += " (" + strings.Join(names, ", ") + ")"
			}
			badges = append(badges, sdk.MakeBadge("needs approval", "warn", ""))
		}
	}

	reviewers := make([]string, 0, len(mr.Reviewers))
	for _, r := range mr.Reviewers {
		if r.Username != "" {
			reviewers = append(reviewers, "@"+r.Username)
		}
	}
	reviewerSummary := "none"
	if len(reviewers) > 0 {
		reviewerSummary = strings.Join(reviewers, ", ")
	}

	addLines, delLines := countDiffStats(diffs)
	fields := []map[string]any{
		{"label": "Author", "value": "@" + mr.Author.Username},
		{"label": "Branch", "value": fmt.Sprintf("%s -> %s", mr.SourceBranch, mr.TargetBranch)},
		{"label": "Changes", "value": fmt.Sprintf("+%d -%d (%d files)", addLines, delLines, len(diffs))},
		{"label": "Approvals", "value": approvalSummary},
		{"label": "Reviewers", "value": reviewerSummary},
	}
	if pl != nil {
		st := glRunStatus(pl.Status, false)
		fields = append(fields, map[string]any{
			"label": "Pipeline",
			"value": sdk.RunLabel(st),
			"tone":  sdk.RunTone(st),
		})
	}

	links := make([]map[string]any, 0, 3)
	if mr.WebURL != "" {
		links = append(links, map[string]any{"title": "Open on GitLab", "url": mr.WebURL})
	}
	links = append(links, map[string]any{
		"title": "CI/CD pipelines for branch",
		"view":  "pipelines",
		"args":  map[string]any{"project": projPath, "branch": mr.SourceBranch},
	})
	if pl != nil {
		st := glRunStatus(pl.Status, false)
		links = append(links, map[string]any{
			"title": "Latest pipeline",
			"view":  "pipeline",
			"args":  map[string]any{"project": projPath, "pipeline_id": pl.ID},
			"tone":  sdk.RunTone(st),
		})
	}

	actions := make([]map[string]any, 0, 5)
	if !isMineMR(*mr, viewer.Username) {
		if approvedByMe {
			actions = append(actions, map[string]any{
				"tool":  "unapprove_mr",
				"title": "Unapprove",
				"tone":  "warn",
				"group": "review",
				"args":  map[string]any{"project": projPath, "iid": args.IID},
			})
		} else {
			actions = append(actions, map[string]any{
				"tool":    "approve_mr",
				"title":   "Approve",
				"primary": true,
				"tone":    "ok",
				"group":   "review",
				"args":    map[string]any{"project": projPath, "iid": args.IID},
			})
		}
	}
	actions = append(actions, map[string]any{
		"tool":  "comment_mr",
		"title": "Comment",
		"group": "conversation",
		"args":  map[string]any{"project": projPath, "iid": args.IID},
	})
	if pl != nil && isRetryablePipelineStatus(pl.Status) {
		actions = append(actions, map[string]any{
			"tool":  "retry_pipeline",
			"title": retryPipelineTitle(pl.Status),
			"group": "ci",
			"args":  map[string]any{"project": projPath, "pipeline_id": pl.ID},
		})
	}
	if mr.State == "opened" {
		actions = append(actions,
			map[string]any{
				"tool":    "merge_mr",
				"title":   "Merge MR",
				"primary": true,
				"group":   "lifecycle",
				"args":    map[string]any{"project": projPath, "iid": args.IID},
			},
			map[string]any{
				"tool":  "close_mr",
				"title": "Close MR",
				"tone":  "bad",
				"group": "lifecycle",
				"args":  map[string]any{"project": projPath, "iid": args.IID},
			},
		)
	}

	threads := buildGLThreads(projPath, args.IID, discussions, diffs)
	markdown := buildMRMarkdown(mr.Description, diffs)
	card := map[string]any{
		"id":        fmt.Sprintf("%s!%d", projPath, mr.IID),
		"title":     mrTitleText(mr.IID, mr.Title),
		"subtitle":  projPath,
		"tone":      tone,
		"badges":    badges,
		"fields":    fields,
		"markdown":  markdown,
		"links":     links,
		"relations": mrRelations(projPath, *mr),
		"actions":   actions,
		"threads":   threads,
	}
	return sdk.StructuredResult(fmt.Sprintf("%s!%d: %s", projPath, mr.IID, mr.Title), card), nil
}

func buildMRMarkdown(description string, diffs []glDiff) string {
	var b strings.Builder
	desc := strings.TrimSpace(description)
	if desc != "" {
		b.WriteString(desc)
	}
	const maxFiles = 30
	const maxDiffBytes = 128 << 10
	written := 0
	for i, d := range diffs {
		if i >= maxFiles || written >= maxDiffBytes || strings.TrimSpace(d.Diff) == "" {
			break
		}
		oldPath := d.OldPath
		if oldPath == "" {
			oldPath = d.NewPath
		}
		newPath := d.NewPath
		if newPath == "" {
			newPath = oldPath
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		block := "```diff\n--- a/" + oldPath + "\n+++ b/" + newPath + "\n" + strings.TrimRight(d.Diff, "\n") + "\n```"
		b.WriteString(block)
		written += len(block)
	}
	return b.String()
}

func countDiffStats(diffs []glDiff) (add, del int) {
	for _, d := range diffs {
		for _, line := range strings.Split(d.Diff, "\n") {
			if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
				add++
			} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
				del++
			}
		}
	}
	return add, del
}

func buildGLThreads(project string, iid int, discussions []glDiscussion, diffs []glDiff) []map[string]any {
	diffByPath := make(map[string]glDiff, len(diffs)*2)
	for _, d := range diffs {
		if d.NewPath != "" {
			diffByPath[d.NewPath] = d
		}
		if d.OldPath != "" {
			diffByPath[d.OldPath] = d
		}
	}
	out := make([]map[string]any, 0, len(discussions))
	for _, disc := range discussions {
		var notes []glNote
		for _, n := range disc.Notes {
			if !n.System {
				notes = append(notes, n)
			}
		}
		if len(notes) == 0 {
			continue
		}
		root := notes[0]
		th := map[string]any{
			"id":     disc.ID,
			"author": root.Author.Username,
			"at":     root.CreatedAt,
			"body":   root.Body,
			"replyAction": map[string]any{
				"tool":  "reply_thread",
				"title": "Reply",
				"args":  map[string]any{"project": project, "iid": iid, "discussion_id": disc.ID},
			},
		}
		if root.Resolvable {
			resolved := true
			for _, n := range notes {
				if n.Resolvable && !n.Resolved {
					resolved = false
					break
				}
			}
			th["resolved"] = resolved
		}
		if root.Position != nil {
			file := firstNonEmpty(root.Position.NewPath, root.Position.OldPath)
			if file != "" {
				th["file"] = file
			}
			targetLine := 0
			if root.Position.NewLine != nil && *root.Position.NewLine > 0 {
				targetLine = *root.Position.NewLine
			} else if root.Position.OldLine != nil && *root.Position.OldLine > 0 {
				targetLine = *root.Position.OldLine
			}
			if targetLine > 0 {
				th["line"] = targetLine
			}
			if d, ok := diffByPath[file]; ok {
				if snippet := sliceDiffSnippet(d.Diff, targetLine); len(snippet) > 0 {
					th["snippet"] = snippet
				}
			}
		}
		if len(notes) > 1 {
			replies := make([]map[string]any, 0, len(notes)-1)
			for _, r := range notes[1:] {
				replies = append(replies, map[string]any{
					"id":     strconv.FormatInt(r.ID, 10),
					"author": r.Author.Username,
					"at":     r.CreatedAt,
					"body":   r.Body,
				})
			}
			th["replies"] = replies
		}
		out = append(out, th)
	}
	return out
}

func sliceDiffSnippet(diff string, targetLine int) []map[string]any {
	lines := sdk.ParseDiffHunk(diff)
	if len(lines) == 0 || targetLine <= 0 {
		return lines
	}
	hit := -1
	for i, entry := range lines {
		if ln, ok := entry["line"].(int); ok && ln == targetLine {
			hit = i
			break
		}
	}
	if hit < 0 {
		if len(lines) > 8 {
			return lines[:8]
		}
		return lines
	}
	start := max(0, hit-3)
	end := min(len(lines), hit+4)
	return lines[start:end]
}

func (p *gitlabPlugin) viewPipeline(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project    string `json:"project"`
		PipelineID int64  `json:"pipeline_id"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.PipelineID <= 0 {
		return nil, fmt.Errorf("pipeline_id must be positive")
	}
	projPath, err := validateProjectPath(args.Project)
	if err != nil {
		return nil, err
	}
	baseURL, _, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	var (
		pl      *glPipeline
		jobs    []glJob
		plErr   error
		jobsErr error
		wg      sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		pl, plErr = p.gl.GetPipeline(ctx, baseURL, projPath, args.PipelineID)
	}()
	go func() {
		defer wg.Done()
		jobs, jobsErr = p.gl.ListPipelineJobs(ctx, baseURL, projPath, args.PipelineID)
	}()
	wg.Wait()
	if plErr != nil {
		return nil, plErr
	}
	if jobsErr != nil {
		return nil, jobsErr
	}

	slices.SortFunc(jobs, func(a, b glJob) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})

	hasRESTNeeds := false
	for _, j := range jobs {
		if len(j.Needs) > 0 {
			hasRESTNeeds = true
			break
		}
	}
	var gqlNeeds map[string][]string
	if !hasRESTNeeds && len(jobs) > 0 && pl.IID > 0 {
		gqlNeeds = p.gl.GetPipelineJobNeeds(ctx, baseURL, projPath, pl.IID)
	}

	idByName := make(map[string]string, len(jobs))
	for _, j := range jobs {
		idByName[strings.ToLower(j.Name)] = strconv.FormatInt(j.ID, 10)
	}

	stages := make([]string, 0)
	jobItems := make([]map[string]any, 0, len(jobs))
	for _, j := range jobs {
		if j.Stage != "" && !slices.Contains(stages, j.Stage) {
			stages = append(stages, j.Stage)
		}
		entry := map[string]any{
			"id":     strconv.FormatInt(j.ID, 10),
			"name":   j.Name,
			"status": glRunStatus(j.Status, j.AllowFailure),
		}
		if j.Stage != "" {
			entry["stage"] = j.Stage
		}
		if j.Duration > 0 {
			entry["duration"] = sdk.FormatDuration(time.Duration(j.Duration * float64(time.Second)))
		} else if dur := sdk.SpanDuration(j.StartedAt, j.FinishedAt); dur != "" {
			entry["duration"] = dur
		}
		rawNeeds := j.Needs
		if len(rawNeeds) == 0 && len(gqlNeeds) > 0 {
			rawNeeds = gqlNeeds[j.Name]
		}
		if len(rawNeeds) > 0 {
			resolved := make([]string, 0, len(rawNeeds))
			for _, dep := range rawNeeds {
				if id, ok := idByName[strings.ToLower(dep)]; ok {
					resolved = append(resolved, id)
				} else {
					resolved = append(resolved, dep)
				}
			}
			entry["needs"] = resolved
		}
		if j.WebURL != "" {
			entry["logUrl"] = j.WebURL
		}
		jobItems = append(jobItems, entry)
	}

	status := glRunStatus(pl.Status, false)
	links := make([]map[string]any, 0, 1)
	if pl.WebURL != "" {
		links = append(links, map[string]any{"title": "Open on GitLab", "url": pl.WebURL})
	}
	pipeline := map[string]any{
		"id":        fmt.Sprintf("%s#%d", projPath, pl.ID),
		"title":     pipelineTitle(*pl),
		"subtitle":  pipelineSubtitle(pl.Ref, sdk.ShortSHA(pl.SHA)),
		"status":    status,
		"stages":    stages,
		"links":     links,
		"relations": pipelineRelations(projPath, *pl),
		"jobs":      jobItems,
	}
	if isRetryablePipelineStatus(pl.Status) {
		pipeline["actions"] = []map[string]any{
			{
				"tool":  "retry_pipeline",
				"title": retryPipelineTitle(pl.Status),
				"tone":  "warn",
				"group": "ci",
				"args":  map[string]any{"project": projPath, "pipeline_id": pl.ID},
			},
		}
	}
	if pl.WebURL != "" {
		pipeline["url"] = pl.WebURL
	}
	if start := firstNonEmpty(pl.StartedAt, pl.CreatedAt); start != "" {
		pipeline["startedAt"] = start
	}
	if pl.Duration > 0 {
		pipeline["duration"] = sdk.FormatDuration(time.Duration(pl.Duration * float64(time.Second)))
	}
	return sdk.StructuredResult(fmt.Sprintf("%s#%d: %s", projPath, pl.ID, sdk.RunLabel(status)), pipeline), nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
