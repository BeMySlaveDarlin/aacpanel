package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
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
	ctx     *sdk.ContourContext
	gl      *glClient
	cache   *sdk.Cache
	filters *sdk.FilterStore
	values  *sdk.FilterValueCache
}

func newGitLabPlugin(contourCtx *sdk.ContourContext, gl *glClient) *gitlabPlugin {
	return &gitlabPlugin{
		ctx:     contourCtx,
		gl:      gl,
		cache:   sdk.NewCache(sdk.DefaultCacheTTL),
		filters: sdk.NewFilterStore(nil),
		values:  sdk.NewFilterValueCache(),
	}
}

// errNoProjects is a contour with neither settings.projects nor remotes on
// the GitLab host. The merge requests list still opens, with the viewer's own
// merge requests and reviews across the host as its base.
var errNoProjects = errors.New("no GitLab projects configured in settings.projects or contour git remotes")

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

func (p *gitlabPlugin) cachedMRs(baseURL string, projectList []string, set sdk.FilterSet) (*globalMRSnapshot, bool) {
	key := "mrs:" + baseURL + ":" + strings.Join(projectList, ",") + ":" + set.Key()
	if set.Equal(mineMRSet) {
		key = "global_mrs:" + baseURL
	}
	if cached, ok := p.cache.Get(key); ok {
		return cached.(*globalMRSnapshot), true
	}
	return nil, false
}

// loadMRs reads the merge requests of a filter, kept by projects and filter.
// Mine is the chip's snapshot. Involves reads each person's authored and
// review-requested merge requests, one request per person; without Involves,
// the open merge requests of the projects, mrProjectsPerRequest a request.
// With no projects at all the base is the viewer's own merge requests and
// reviews, since the whole host is no base.
func (p *gitlabPlugin) loadMRs(ctx context.Context, baseURL string, projectList []string, set sdk.FilterSet) (*globalMRSnapshot, error) {
	if set.Equal(mineMRSet) {
		viewer, mrs, err := p.loadGlobalMRs(ctx, baseURL)
		if err != nil {
			return nil, err
		}
		return &globalMRSnapshot{viewer: viewer, mrs: mrs}, nil
	}
	key := "mrs:" + baseURL + ":" + strings.Join(projectList, ",") + ":" + set.Key()
	if cached, ok := p.cache.Get(key); ok {
		return cached.(*globalMRSnapshot), nil
	}
	viewer, err := p.gl.Viewer(ctx, baseURL)
	if err != nil {
		return nil, err
	}
	args := mrArgs(set.ResolveMe(viewer.Username))
	who := set.Values(fieldInvolves, sdk.FilterOpIs)
	if len(who) == 0 && len(projectList) == 0 {
		who = []string{sdk.FilterMe}
	}
	var mrs []glMR
	if len(who) == 0 {
		if mrs, err = p.gl.FetchProjectMRs(ctx, baseURL, projectList, args); err != nil {
			return nil, err
		}
	}
	for _, w := range who {
		if w == sdk.FilterMe {
			w = ""
		}
		list, err := p.gl.FetchUserMRs(ctx, baseURL, w, args)
		if err != nil {
			return nil, err
		}
		mrs = append(mrs, list...)
	}
	if len(who) > 1 {
		mrs = uniqueMRs(mrs)
	}
	snap := &globalMRSnapshot{viewer: viewer.Username, mrs: mrs}
	p.cache.Set(key, snap, "*")
	return snap, nil
}

func uniqueMRs(mrs []glMR) []glMR {
	seen := make(map[string]bool, len(mrs))
	return slices.DeleteFunc(mrs, func(mr glMR) bool {
		key := fmt.Sprintf("%s!%d", strings.ToLower(mrProjectPath(mr)), mr.IID)
		if seen[key] {
			return true
		}
		seen[key] = true
		return false
	})
}

// loadPipelinesCached reads the latest pipelines of each project with pq,
// one list per user named in users, kept per project and query: the chip and
// a view asking the same query share them.
func (p *gitlabPlugin) loadPipelinesCached(ctx context.Context, baseURL string, projectList []string, pq pipelineQuery, users []string) ([]projectData, error) {
	return p.loadPipelinesCachedWithSem(ctx, baseURL, projectList, pq, users, nil)
}

func (p *gitlabPlugin) fetchPipelines(ctx context.Context, baseURL, proj string, q pipelineQuery, sem chan struct{}) ([]glPipeline, error) {
	plKey := "pipelines:" + strings.ToLower(proj) + ":" + q.key()
	if cached, ok := p.cache.Get(plKey); ok {
		return cached.([]glPipeline), nil
	}
	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	pipelines, err := p.gl.ListPipelines(ctx, baseURL, proj, q, 10)
	if err != nil {
		return nil, err
	}
	p.cache.Set(plKey, pipelines, proj)
	return pipelines, nil
}

func (p *gitlabPlugin) loadPipelinesCachedWithSem(ctx context.Context, baseURL string, projectList []string, pq pipelineQuery, users []string, sem chan struct{}) ([]projectData, error) {
	if len(users) == 0 {
		users = []string{""}
	}
	return fetchProjects(projectList, func(proj string) (projectData, error) {
		var out []glPipeline
		for _, user := range users {
			q := pq
			q.Username = user
			pipelines, err := p.fetchPipelines(ctx, baseURL, proj, q, sem)
			if err != nil {
				return projectData{}, err
			}
			out = append(out, pipelines...)
		}
		if len(users) > 1 {
			seen := make(map[int64]bool, len(out))
			out = slices.DeleteFunc(out, func(pl glPipeline) bool {
				dup := seen[pl.ID]
				seen[pl.ID] = true
				return dup
			})
		}
		return projectData{pipelines: out}, nil
	})
}

func (p *gitlabPlugin) loadMRsAndPipelines(ctx context.Context, baseURL string, projectList []string, involves sdk.FilterSet, pq pipelineQuery, users []string) (*globalMRSnapshot, []projectData, error) {
	if cached, ok := p.cachedMRs(baseURL, projectList, involves); ok {
		projects, err := p.loadPipelinesCachedWithSem(ctx, baseURL, projectList, pq, users, nil)
		if err != nil {
			return nil, nil, err
		}
		return cached, projects, nil
	}
	sem := make(chan struct{}, max(1, maxProjectConcurrency))
	gctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Reserve a slot synchronously so the GraphQL query starts immediately and
	// never queues behind project REST workers while keeping total concurrency capped.
	sem <- struct{}{}
	var (
		snap  *globalMRSnapshot
		mrErr error
		wg    sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() { <-sem }()
		snap, mrErr = p.loadMRs(gctx, baseURL, projectList, involves)
		if mrErr != nil {
			cancel()
		}
	}()
	projects, plErr := p.loadPipelinesCachedWithSem(gctx, baseURL, projectList, pq, users, sem)
	if plErr != nil {
		cancel()
	}
	wg.Wait()
	if mrErr != nil && !errors.Is(mrErr, context.Canceled) {
		return nil, nil, mrErr
	}
	if plErr != nil {
		return nil, nil, plErr
	}
	if mrErr != nil {
		return nil, nil, mrErr
	}
	return snap, projects, nil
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
		return baseURL, nil, fmt.Errorf("%w for %s", errNoProjects, remoteHost)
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
	snap, projects, err := p.loadMRsAndPipelines(ctx, baseURL, projectList, mineMRSet, pipelineQuery{}, nil)
	if err != nil {
		return nil, err
	}
	viewer, globalMRs := snap.viewer, snap.mrs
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
		Project string         `json:"project"`
		Filter  *sdk.FilterArg `json:"filter"`
	}
	if err := sdk.ParseViewArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	applied, err := p.filters.Resolve(mrFilterView, args.Filter)
	if err != nil {
		return nil, err
	}
	list, err := p.mrListing(ctx, strings.TrimSpace(args.Project), applied.Set)
	if err != nil {
		return nil, err
	}
	return list.Result("No open merge requests for this contour.", applied), nil
}

// mrListing reads the merge requests of a filter: the query narrows what
// GitLab can, and every token is checked on the merge requests it returns.
func (p *gitlabPlugin) mrListing(ctx context.Context, projectArg string, set sdk.FilterSet) (*sdk.FilteredList, error) {
	key := "view_mrs:" + projectArg + ":" + set.Key()
	if cached, ok := p.cache.Get(key); ok {
		return cached.(*sdk.FilteredList), nil
	}
	baseURL, projectList, err := p.resolveTarget(projectArg)
	if err != nil && !errors.Is(err, errNoProjects) {
		return nil, err
	}
	tag := cmp.Or(projectArg, "*")
	narrowed := narrowProjects(projectList, set)
	list := &sdk.FilteredList{Title: "Merge Requests", Summary: "0 merge requests"}
	if len(projectList) > 0 && len(narrowed) == 0 {
		p.cache.Set(key, list, tag)
		return list, nil
	}
	snap, err := p.loadMRs(ctx, baseURL, narrowed, set)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]string, len(narrowed))
	for _, proj := range narrowed {
		allowed[strings.ToLower(proj)] = proj
	}
	resolved := set.ResolveMe(snap.viewer)
	for _, mr := range snap.mrs {
		proj := mrProjectPath(mr)
		if len(allowed) > 0 {
			var ok bool
			if proj, ok = allowed[strings.ToLower(proj)]; !ok {
				continue
			}
		}
		if mrMatches(mr, proj, resolved) {
			list.Items = append(list.Items, mrRow(mr, proj, snap.viewer))
		}
	}
	sdk.SortListItemsDesc(list.Items)
	sdk.SortGroupLast(list.Items, groupOther)
	list.Summary = fmt.Sprintf("%d merge requests", len(list.Items))
	p.cache.Set(key, list, tag)
	return list, nil
}

func mrRow(mr glMR, proj, viewer string) sdk.ListItem {
	mine := isMineMR(mr, viewer)
	rev := requestsMyReview(mr, viewer)
	approvedByMe := approvedByViewer(mr, viewer)
	group := groupOther
	switch {
	case mine:
		group = groupMine
	case rev && approvedByMe:
		group = groupApproved
	case rev:
		group = groupReview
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
	return sdk.ListItem{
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
	}
}

func (p *gitlabPlugin) viewPipelines(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project string         `json:"project"`
		Branch  string         `json:"branch"`
		Filter  *sdk.FilterArg `json:"filter"`
	}
	if err := sdk.ParseViewArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	applied, err := p.filters.Resolve(pipelineFilterView, args.Filter)
	if err != nil {
		return nil, err
	}
	list, err := p.pipelineListing(ctx, strings.TrimSpace(args.Project), strings.TrimSpace(args.Branch), applied.Set)
	if err != nil {
		return nil, err
	}
	return list.Result("No pipelines found.", applied), nil
}

// pipelineListing reads the latest pipelines of each project with what
// GitLab filters pipelines on, and checks every token on them. Involves
// reads the merge requests of the people it names, for the branches they
// come from: the viewer's are the chip's snapshot. A branch the view names is
// the branch of a merge request card, whoever's it is, so Involves does not
// narrow it; the other tokens do.
func (p *gitlabPlugin) pipelineListing(ctx context.Context, projectArg, branch string, set sdk.FilterSet) (*sdk.FilteredList, error) {
	if branch != "" {
		set = set.Without(fieldInvolves)
	}
	key := "view_pipelines:" + projectArg + ":" + branch + ":" + set.Key()
	if cached, ok := p.cache.Get(key); ok {
		return cached.(*sdk.FilteredList), nil
	}
	baseURL, projectList, err := p.resolveTarget(projectArg)
	if err != nil {
		return nil, err
	}
	viewer := ""
	var authors map[string]map[string][]string
	var results []projectData
	rawUsers := set.Values(fieldUser, sdk.FilterOpIs)
	involves := set.Only(fieldInvolves)
	switch {
	case len(involves.Tokens) > 0 && !slices.Contains(rawUsers, sdk.FilterMe):
		var snap *globalMRSnapshot
		snap, results, err = p.loadMRsAndPipelines(ctx, baseURL, projectList, involves, pipelineQueryFor(set, branch), rawUsers)
		if err == nil {
			viewer = snap.viewer
			authors = branchAuthors(snap.mrs)
		}
	case len(involves.Tokens) > 0:
		var snap *globalMRSnapshot
		snap, err = p.loadMRs(ctx, baseURL, projectList, involves)
		if err == nil {
			viewer = snap.viewer
			authors = branchAuthors(snap.mrs)
			resolved := set.ResolveMe(viewer)
			results, err = p.loadPipelinesCached(ctx, baseURL, projectList, pipelineQueryFor(resolved, branch), resolved.Values(fieldUser, sdk.FilterOpIs))
		}
	case set.UsesMe():
		var u *glUser
		u, err = p.gl.Viewer(ctx, baseURL)
		if err == nil {
			viewer = u.Username
			resolved := set.ResolveMe(viewer)
			results, err = p.loadPipelinesCached(ctx, baseURL, projectList, pipelineQueryFor(resolved, branch), resolved.Values(fieldUser, sdk.FilterOpIs))
		}
	default:
		results, err = p.loadPipelinesCached(ctx, baseURL, projectList, pipelineQueryFor(set, branch), rawUsers)
	}
	if err != nil {
		return nil, err
	}
	resolved := set.ResolveMe(viewer)

	list := &sdk.FilteredList{Title: "CI/CD Pipelines"}
	if branch != "" {
		list.Title = "CI/CD · " + branch
	}
	for _, pd := range results {
		if pd.err != nil {
			continue
		}
		for _, pl := range pd.pipelines {
			if !pipelineMatches(pd.project, pl, resolved, authors) {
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
			list.Items = append(list.Items, sdk.ListItem{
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
	sdk.SortListItemsDesc(list.Items)
	list.Summary = fmt.Sprintf("%d pipelines", len(list.Items))
	p.cache.Set(key, list, cmp.Or(projectArg, "*"))
	return list, nil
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
