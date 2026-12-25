package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"aacpanel/plugins/sdk"
)

// maxRepoConcurrency caps simultaneous GitHub API repository workers so views
// stay well inside host call timeouts without flooding api.github.com.
var maxRepoConcurrency = sdk.DefaultConcurrency

type repoData struct {
	repo   string
	owner  string
	name   string
	pulls  []ghPull
	runs   []ghWorkflowRun
	closed []ghPull
	err    error
}

type githubPlugin struct {
	ctx     *sdk.ContourContext
	gh      *ghClient
	cache   *sdk.Cache
	filters *sdk.FilterStore
	values  *sdk.FilterValueCache
}

func newGitHubPlugin(contourCtx *sdk.ContourContext, gh *ghClient) *githubPlugin {
	return &githubPlugin{
		ctx:     contourCtx,
		gh:      gh,
		cache:   sdk.NewCache(sdk.DefaultCacheTTL),
		filters: sdk.NewFilterStore(nil),
		values:  sdk.NewFilterValueCache(),
	}
}

// errNoRepos is a contour with neither settings.repos nor GitHub remotes. The
// pull requests list still opens, with the viewer's own pull requests and
// reviews across GitHub as its base.
var errNoRepos = errors.New("no GitHub repositories configured in settings.repos or contour git remotes")

func (p *githubPlugin) invalidateRepo(repo string) {
	if p.cache != nil {
		p.cache.InvalidateTag(repo)
	}
	if p.gh != nil {
		p.gh.InvalidateRepo(repo)
	}
}

func snapshotKey(repoList []string, plan prPlan) string {
	return "snapshot:" + strings.Join(repoList, ",") + "|" + plan.key()
}

func (p *githubPlugin) cachedSnapshot(repoList []string, plan prPlan, scope snapshotScope) (*ghSearchSnapshot, bool) {
	if cached, ok := p.cache.Get(snapshotKey(repoList, plan)); ok {
		if snap := cached.(*ghSearchSnapshot); snap.Scope >= scope {
			return snap, true
		}
	}
	return nil, false
}

// loadSnapshot reads the pull requests of a search plan across repoList, kept
// by repositories and plan: a cached snapshot of a broader scope serves
// narrower callers (chip -> prs -> runs) with no extra request.
func (p *githubPlugin) loadSnapshot(ctx context.Context, repoList []string, plan prPlan, scope snapshotScope) (*ghSearchSnapshot, error) {
	if snap, ok := p.cachedSnapshot(repoList, plan, scope); ok {
		return snap, nil
	}
	searches := plan.searches
	if scope == scopeBranches {
		searches = plan.authorSearches()
	}
	snap, err := p.gh.SearchPRs(ctx, repoList, searches, plan.filterFields && scope >= scopePRs, scope)
	if err != nil {
		return nil, err
	}
	p.cache.Set(snapshotKey(repoList, plan), snap, "*")
	return snap, nil
}

func (p *githubPlugin) repos(filter string) ([]string, error) {
	if filter = strings.TrimSpace(filter); filter != "" {
		if _, _, err := splitRepo(filter); err != nil {
			return nil, err
		}
		return []string{filter}, nil
	}
	configured := sdk.StringSliceSetting(p.ctx.Settings, "repos")
	if len(configured) > 0 {
		out := make([]string, 0, len(configured))
		for _, r := range configured {
			if _, _, err := splitRepo(r); err != nil {
				return nil, err
			}
			if !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
		slices.Sort(out)
		return out, nil
	}
	discovered := sdk.DiscoverHostRepos(p.ctx, "github.com")
	if len(discovered) == 0 {
		return nil, errNoRepos
	}
	return discovered, nil
}

func fetchRepos(ctx context.Context, repoList []string, fn func(ctx context.Context, full, owner, name string) repoData) ([]repoData, error) {
	type target struct {
		full, owner, name string
	}
	targets := make([]target, len(repoList))
	for i, full := range repoList {
		owner, name, err := splitRepo(full)
		if err != nil {
			return nil, err
		}
		targets[i] = target{full: full, owner: owner, name: name}
	}
	outcomes, err := sdk.FetchIsolated(targets, maxRepoConcurrency, func(t target) (repoData, error) {
		rd := fn(ctx, t.full, t.owner, t.name)
		rd.repo = t.full
		rd.owner = t.owner
		rd.name = t.name
		return rd, rd.err
	}, func(t target) string { return t.full })
	if err != nil {
		return nil, err
	}
	results := make([]repoData, len(outcomes))
	for i, o := range outcomes {
		rd := o.Value
		rd.repo = targets[i].full
		rd.owner = targets[i].owner
		rd.name = targets[i].name
		rd.err = o.Err
		results[i] = rd
	}
	return results, nil
}

func shortRepoErr(err error) string {
	return sdk.ShortErr(err)
}

func isMinePR(pr ghPull, viewer string) bool {
	return strings.EqualFold(pr.User.Login, viewer)
}

func requestsMyReview(pr ghPull, viewer string) bool {
	for _, r := range pr.RequestedReviewers {
		if strings.EqualFold(r.Login, viewer) {
			return true
		}
	}
	return false
}

func myBranches(pulls []ghPull, viewer string) map[string]bool {
	out := make(map[string]bool)
	for _, pr := range pulls {
		if isMinePR(pr, viewer) && pr.Head.Ref != "" {
			out[pr.Head.Ref] = true
		}
	}
	return out
}

func isMyRun(run ghWorkflowRun, viewer string, branches map[string]bool) bool {
	if strings.EqualFold(run.Actor.Login, viewer) {
		return true
	}
	return run.HeadBranch != "" && branches[run.HeadBranch]
}

func runStatusOf(status, conclusion string) string {
	switch strings.ToLower(status) {
	case "queued", "requested", "waiting", "pending":
		return "queued"
	case "in_progress":
		return "running"
	case "completed":
		switch strings.ToLower(conclusion) {
		case "success", "neutral":
			return "ok"
		case "failure", "timed_out", "action_required", "startup_failure":
			return "bad"
		case "skipped":
			return "skipped"
		case "cancelled":
			return "cancelled"
		default:
			return "unknown"
		}
	default:
		return "unknown"
	}
}

func isRetryableRunStatus(runStatus string) bool {
	return runStatus == "bad" || runStatus == "cancelled"
}

func prTitleText(number int, title string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	return fmt.Sprintf("PR #%d", number)
}

func runSubtitle(branch, sha string) string {
	switch {
	case branch != "" && sha != "":
		return branch + " · " + sha
	case branch != "":
		return branch
	default:
		return sha
	}
}

func runToneOf(runStatus string) string {
	return sdk.RunTone(runStatus)
}

func runLabelOf(runStatus string) string {
	return sdk.RunLabel(runStatus)
}

func latestRunByBranch(runs []ghWorkflowRun, branch string) *ghWorkflowRun {
	for i := range runs {
		if runs[i].HeadBranch == branch {
			return &runs[i]
		}
	}
	return nil
}

func worseTone(a, b string) string {
	return sdk.WorseTone(a, b)
}

func prRelations(repo string, pr ghPull) map[string]any {
	return sdk.MakeRelations(
		repo,
		pr.Head.Ref,
		fmt.Sprintf("Work on GitHub PR %s#%d: %s", repo, pr.Number, pr.Title),
		pr.Title, pr.Head.Ref,
	)
}

func runRelations(repo string, run ghWorkflowRun) map[string]any {
	title := run.DisplayTitle
	if title == "" {
		title = run.Name
	}
	return sdk.MakeRelations(
		repo,
		run.HeadBranch,
		fmt.Sprintf("Inspect CI run %s#%d (%s)", repo, run.ID, title),
		title, run.HeadBranch,
	)
}

func (p *githubPlugin) viewChip(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	const cacheKey = "view_chip"
	if cached, ok := p.cache.Get(cacheKey); ok {
		return cached.(*sdk.CallResult), nil
	}
	repoList, err := p.repos("")
	if err != nil {
		return nil, err
	}
	snap, err := p.loadSnapshot(ctx, repoList, planPRSearches(minePRSet, repoList), scopeChip)
	if err != nil {
		return nil, err
	}
	prCount := 0
	reviewWaiting := false
	ciByRepo := make(map[string][]sdk.CIRun)
	for _, pr := range snap.PRs {
		mine := strings.EqualFold(pr.Author, snap.Viewer)
		rev := slices.ContainsFunc(pr.Reviewers, func(login string) bool {
			return strings.EqualFold(login, snap.Viewer)
		})
		if mine || rev {
			prCount++
		}
		if rev && !mine {
			reviewWaiting = true
		}
		if mine {
			repoKey := strings.ToLower(pr.Repo)
			ciByRepo[repoKey] = append(ciByRepo[repoKey], rollupToCIRuns(pr.HeadRef, pr.RollupState, pr.CheckNodes, pr.UpdatedAt, true)...)
		}
	}
	for _, r := range snap.Repos {
		if r.Branch == "" {
			continue
		}
		mine := r.CommitAuthor == "" || strings.EqualFold(r.CommitAuthor, snap.Viewer)
		repoKey := strings.ToLower(r.NameWithOwner)
		ciByRepo[repoKey] = append(ciByRepo[repoKey], rollupToCIRuns(r.Branch, r.RollupState, r.CheckNodes, r.CommittedDate, mine)...)
	}
	ciFailedCount := 0
	ciActiveCount := 0
	now := time.Now()
	for _, runs := range ciByRepo {
		failed, active := sdk.CountCurrentCI(runs, now)
		ciFailedCount += failed
		ciActiveCount += active
	}
	summary, data := sdk.BuildChip("pr", prCount, reviewWaiting, ciFailedCount, ciActiveCount, "prs", "runs")
	res := sdk.StructuredResult(summary, data)
	p.cache.Set(cacheKey, res, "*")
	return res, nil
}

func (p *githubPlugin) viewPRs(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo   string         `json:"repo"`
		Filter *sdk.FilterArg `json:"filter"`
	}
	if err := sdk.ParseViewArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	applied, err := p.filters.Resolve(prFilterView, args.Filter)
	if err != nil {
		return nil, err
	}
	list, err := p.prListing(ctx, strings.TrimSpace(args.Repo), applied.Set)
	if err != nil {
		return nil, err
	}
	return list.Result("No open pull requests for this contour.", applied), nil
}

// prListing reads the pull requests of a filter: the search narrows what
// GitHub can, and every token is checked on the returned nodes.
func (p *githubPlugin) prListing(ctx context.Context, repoArg string, set sdk.FilterSet) (*sdk.FilteredList, error) {
	key := "view_prs:" + repoArg + ":" + set.Key()
	if cached, ok := p.cache.Get(key); ok {
		return cached.(*sdk.FilteredList), nil
	}
	repoList, err := p.repos(repoArg)
	if err != nil && !errors.Is(err, errNoRepos) {
		return nil, err
	}
	tag := cmp.Or(repoArg, "*")
	narrowed := narrowRepos(repoList, set)
	list := &sdk.FilteredList{Title: "Pull Requests"}
	if len(repoList) > 0 && len(narrowed) == 0 {
		list.Summary = "0 pull requests"
		p.cache.Set(key, list, tag)
		return list, nil
	}
	plan := planPRSearches(set, narrowed)
	snap, err := p.loadSnapshot(ctx, narrowed, plan, scopePRs)
	if err != nil {
		return nil, err
	}
	resolved := set.ResolveMe(snap.Viewer)
	for _, pr := range snap.PRs {
		if prMatches(pr, resolved, plan.textInMemory) {
			list.Items = append(list.Items, prRow(pr, snap.Viewer))
		}
	}
	sdk.SortListItemsDesc(list.Items)
	sdk.SortGroupLast(list.Items, groupOther)
	list.Summary = fmt.Sprintf("%d pull requests", len(list.Items))
	if plan.cut {
		list.Title += " (filtered within the first 50)"
		list.Summary += "; some filters did not fit GitHub's search and were checked on its first 50 results"
	}
	p.cache.Set(key, list, tag)
	return list, nil
}

func prRow(pr ghSearchPR, viewer string) sdk.ListItem {
	mine := strings.EqualFold(pr.Author, viewer)
	rev := slices.ContainsFunc(pr.Reviewers, func(login string) bool {
		return strings.EqualFold(login, viewer)
	})
	group := groupOther
	switch {
	case mine:
		group = groupMine
	case rev:
		group = groupReview
	}
	badges := make([]map[string]any, 0, 3)
	if pr.Draft {
		badges = append(badges, sdk.MakeBadge("draft", "idle", ""))
	}
	if st := rollupStatusToRunStatus(pr.RollupState); st != "" {
		badges = append(badges, sdk.MakeBadge("CI "+runLabelOf(st), runToneOf(st), "ci"))
	}
	if rev && !mine {
		badges = append(badges, sdk.MakeBadge("review", "warn", "pr"))
	}
	rel := sdk.MakeRelations(
		pr.Repo,
		pr.HeadRef,
		fmt.Sprintf("Work on GitHub PR %s#%d: %s", pr.Repo, pr.Number, pr.Title),
		pr.Title, pr.HeadRef,
	)
	var rowActions []map[string]any
	if !mine {
		rowActions = []map[string]any{
			{
				"tool":  "review_pr",
				"title": "Approve",
				"tone":  "ok",
				"group": "review",
				"args":  map[string]any{"repo": pr.Repo, "number": pr.Number, "event": "APPROVE"},
			},
		}
	}
	return sdk.ListItem{
		ID:        fmt.Sprintf("%s#%d", pr.Repo, pr.Number),
		Title:     prTitleText(pr.Number, pr.Title),
		Subtitle:  fmt.Sprintf("%s → %s · @%s", pr.HeadRef, pr.BaseRef, pr.Author),
		Group:     group,
		Badges:    badges,
		URL:       pr.URL,
		OpenArgs:  map[string]any{"repo": pr.Repo, "number": pr.Number},
		Relations: rel,
		Actions:   rowActions,
		UpdatedAt: pr.UpdatedAt,
	}
}

func (p *githubPlugin) viewRuns(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo   string         `json:"repo"`
		Branch string         `json:"branch"`
		Filter *sdk.FilterArg `json:"filter"`
	}
	if err := sdk.ParseViewArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	applied, err := p.filters.Resolve(runFilterView, args.Filter)
	if err != nil {
		return nil, err
	}
	list, err := p.runListing(ctx, strings.TrimSpace(args.Repo), strings.TrimSpace(args.Branch), applied.Set)
	if err != nil {
		return nil, err
	}
	return list.Result("No workflow runs found.", applied), nil
}

// loadRuns fetches the latest runs of each repository with rq, reading cache
// hits without waiting on sem. sem, when non-nil, bounds combined upstream
// requests with a concurrent snapshot GraphQL call.
func (p *githubPlugin) loadRuns(ctx context.Context, repoList []string, rq runQuery, sem chan struct{}) ([]repoData, error) {
	return fetchRepos(ctx, repoList, func(ctx context.Context, full, owner, name string) repoData {
		runKey := "runs:" + strings.ToLower(full) + ":" + rq.key()
		if cached, ok := p.cache.Get(runKey); ok {
			return repoData{runs: cached.([]ghWorkflowRun)}
		}
		if sem != nil {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return repoData{err: ctx.Err()}
			}
		}
		runs, err := p.gh.ListWorkflowRuns(ctx, owner, name, rq, 10)
		if err != nil {
			return repoData{err: err}
		}
		p.cache.Set(runKey, runs, full)
		return repoData{runs: runs}
	})
}

func (p *githubPlugin) loadRunsWithSnapshot(ctx context.Context, repoList []string, plan prPlan, rq runQuery) (*ghSearchSnapshot, []repoData, error) {
	sem := make(chan struct{}, max(1, maxRepoConcurrency))
	gctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Reserve a slot synchronously so the GraphQL query starts immediately and
	// never queues behind REST workers while keeping total concurrency capped.
	sem <- struct{}{}
	var (
		snap    *ghSearchSnapshot
		snapErr error
		wg      sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() { <-sem }()
		snap, snapErr = p.loadSnapshot(gctx, repoList, plan, scopeBranches)
		if snapErr != nil {
			cancel()
		}
	}()
	results, runsErr := p.loadRuns(gctx, repoList, rq, sem)
	if runsErr != nil {
		cancel()
	}
	wg.Wait()
	if snapErr != nil && !errors.Is(snapErr, context.Canceled) {
		return nil, nil, snapErr
	}
	if runsErr != nil {
		return nil, nil, runsErr
	}
	if snapErr != nil {
		return nil, nil, snapErr
	}
	return snap, results, nil
}

// runListing reads the latest runs of each repository with what GitHub
// filters runs on, and checks every token on them. Involves reads the open
// pull requests of the people it names, for the branches they come from: the
// viewer's are the chip's snapshot. When the REST query does not need viewer,
// it overlaps the GraphQL request. A branch the view names is the branch of a
// pull request card, whoever's it is, so Involves does not narrow it; the
// other tokens do.
func (p *githubPlugin) runListing(ctx context.Context, repoArg, branch string, set sdk.FilterSet) (*sdk.FilteredList, error) {
	if branch != "" {
		set = set.Without(fieldInvolves)
	}
	key := "view_runs:" + repoArg + ":" + branch + ":" + set.Key()
	if cached, ok := p.cache.Get(key); ok {
		return cached.(*sdk.FilteredList), nil
	}
	repoList, err := p.repos(repoArg)
	if err != nil {
		return nil, err
	}
	viewer := ""
	var branches involvedBranches
	var results []repoData
	rawRQ := runQueryFor(set, branch)
	involves := set.Only(fieldInvolves)
	switch {
	case len(involves.Tokens) > 0 && rawRQ.Actor != sdk.FilterMe:
		plan := planPRSearches(involves, repoList)
		if snap, ok := p.cachedSnapshot(repoList, plan, scopeBranches); ok {
			viewer = snap.Viewer
			branches = branchAuthors(snap.PRs)
			results, err = p.loadRuns(ctx, repoList, rawRQ, nil)
		} else {
			var snap *ghSearchSnapshot
			snap, results, err = p.loadRunsWithSnapshot(ctx, repoList, plan, rawRQ)
			if err == nil {
				viewer = snap.Viewer
				branches = branchAuthors(snap.PRs)
			}
		}
	case len(involves.Tokens) > 0:
		var snap *ghSearchSnapshot
		snap, err = p.loadSnapshot(ctx, repoList, planPRSearches(involves, repoList), scopeBranches)
		if err == nil {
			viewer = snap.Viewer
			branches = branchAuthors(snap.PRs)
			results, err = p.loadRuns(ctx, repoList, runQueryFor(set.ResolveMe(viewer), branch), nil)
		}
	case set.UsesMe():
		viewer, err = p.gh.ViewerLogin(ctx)
		if err == nil {
			results, err = p.loadRuns(ctx, repoList, runQueryFor(set.ResolveMe(viewer), branch), nil)
		}
	default:
		results, err = p.loadRuns(ctx, repoList, rawRQ, nil)
	}
	if err != nil {
		return nil, err
	}
	resolved := set.ResolveMe(viewer)

	list := &sdk.FilteredList{Title: "CI/CD Runs"}
	if branch != "" {
		list.Title = "CI/CD · " + branch
	}
	for _, rd := range results {
		if rd.err != nil {
			continue
		}
		for _, run := range rd.runs {
			if !runMatches(rd.repo, run, resolved, branches) {
				continue
			}
			st := runStatusOf(run.Status, run.Conclusion)
			title := run.DisplayTitle
			if title == "" {
				title = run.Name
			}
			var rowActions []map[string]any
			if isRetryableRunStatus(st) {
				rowActions = []map[string]any{
					{
						"tool":  "rerun_ci",
						"title": "Rerun CI",
						"group": "ci",
						"args":  map[string]any{"repo": rd.repo, "run_id": run.ID, "failed_only": st == "bad"},
					},
				}
			}
			list.Items = append(list.Items, sdk.ListItem{
				ID:        fmt.Sprintf("%s#%d", rd.repo, run.ID),
				Title:     title,
				Subtitle:  runSubtitle(run.HeadBranch, shortSHA(run.HeadSHA)),
				Badges:    []map[string]any{sdk.MakeBadge(runLabelOf(st), runToneOf(st), "ci")},
				URL:       run.HTMLURL,
				OpenArgs:  map[string]any{"repo": rd.repo, "run_id": run.ID},
				Relations: runRelations(rd.repo, run),
				Actions:   rowActions,
				UpdatedAt: run.UpdatedAt,
			})
		}
	}
	sdk.SortListItemsDesc(list.Items)
	list.Summary = fmt.Sprintf("%d workflow runs", len(list.Items))
	p.cache.Set(key, list, cmp.Or(repoArg, "*"))
	return list, nil
}

func (p *githubPlugin) viewPR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo   string `json:"repo"`
		Number int    `json:"number"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.Number <= 0 {
		return nil, fmt.Errorf("number must be positive")
	}
	owner, name, err := splitRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	pr, err := p.gh.GetPull(ctx, owner, name, args.Number)
	if err != nil {
		return nil, err
	}
	var (
		issueComments []ghComment
		pullComments  []ghComment
		reviews       []ghReview
		runs          []ghWorkflowRun
		resolvedMap   map[int64]bool
		viewer        string
		issueErr      error
		pullErr       error
		reviewErr     error
		runsErr       error
		viewerErr     error
		wg            sync.WaitGroup
	)
	wg.Add(6)
	go func() {
		defer wg.Done()
		issueComments, issueErr = p.gh.ListIssueComments(ctx, owner, name, args.Number)
	}()
	go func() {
		defer wg.Done()
		pullComments, pullErr = p.gh.ListPullComments(ctx, owner, name, args.Number)
	}()
	go func() {
		defer wg.Done()
		reviews, reviewErr = p.gh.ListPullReviews(ctx, owner, name, args.Number)
	}()
	go func() {
		defer wg.Done()
		runs, runsErr = p.gh.ListWorkflowRuns(ctx, owner, name, runQuery{Branch: pr.Head.Ref}, 10)
	}()
	go func() {
		defer wg.Done()
		resolvedMap = p.gh.ListReviewThreadStates(ctx, owner, name, args.Number)
	}()
	go func() {
		defer wg.Done()
		viewer, viewerErr = p.gh.ViewerLogin(ctx)
	}()
	wg.Wait()
	for _, err := range []error{issueErr, pullErr, reviewErr, runsErr, viewerErr} {
		if err != nil {
			return nil, err
		}
	}

	latestRun := latestRunByBranch(runs, pr.Head.Ref)
	tone := "ok"
	badges := make([]map[string]any, 0, 3)
	if pr.MergedAt != nil {
		badges = append(badges, map[string]any{"label": "merged", "tone": "ok"})
	} else if pr.State != "open" {
		badges = append(badges, map[string]any{"label": pr.State, "tone": "idle"})
		tone = "idle"
	} else if pr.Draft {
		badges = append(badges, map[string]any{"label": "draft", "tone": "idle"})
		tone = "idle"
	}
	if latestRun != nil {
		st := runStatusOf(latestRun.Status, latestRun.Conclusion)
		ciTone := runToneOf(st)
		badges = append(badges, map[string]any{"label": "CI " + runLabelOf(st), "tone": ciTone, "icon": "ci"})
		tone = worseTone(tone, ciTone)
	}

	reviewSummary := summarizeReviews(reviews, pr.RequestedReviewers)
	fields := []map[string]any{
		{"label": "Author", "value": "@" + pr.User.Login},
		{"label": "Branch", "value": fmt.Sprintf("%s -> %s", pr.Head.Ref, pr.Base.Ref)},
		{"label": "Changes", "value": fmt.Sprintf("+%d -%d (%d files)", pr.Additions, pr.Deletions, pr.ChangedFiles)},
		{"label": "Reviewers", "value": reviewSummary},
	}
	if latestRun != nil {
		st := runStatusOf(latestRun.Status, latestRun.Conclusion)
		fields = append(fields, map[string]any{
			"label": "CI",
			"value": runLabelOf(st),
			"tone":  runToneOf(st),
		})
	}

	links := make([]map[string]any, 0, 3)
	if pr.HTMLURL != "" {
		links = append(links, map[string]any{"title": "Open on GitHub", "url": pr.HTMLURL})
	}
	links = append(links, map[string]any{
		"title": "CI/CD runs for branch",
		"view":  "runs",
		"args":  map[string]any{"repo": args.Repo, "branch": pr.Head.Ref},
	})
	if latestRun != nil {
		st := runStatusOf(latestRun.Status, latestRun.Conclusion)
		links = append(links, map[string]any{
			"title": "Latest CI run",
			"view":  "run",
			"args":  map[string]any{"repo": args.Repo, "run_id": latestRun.ID},
			"tone":  runToneOf(st),
		})
	}

	actions := make([]map[string]any, 0, 6)
	if !isMinePR(*pr, viewer) {
		actions = append(actions,
			map[string]any{
				"tool":    "review_pr",
				"title":   "Approve",
				"primary": true,
				"tone":    "ok",
				"group":   "review",
				"args":    map[string]any{"repo": args.Repo, "number": args.Number, "event": "APPROVE"},
			},
			map[string]any{
				"tool":  "review_pr",
				"title": "Request changes",
				"tone":  "warn",
				"group": "review",
				"args":  map[string]any{"repo": args.Repo, "number": args.Number, "event": "REQUEST_CHANGES"},
			},
		)
	}
	actions = append(actions, map[string]any{
		"tool":  "comment_pr",
		"title": "Comment",
		"group": "conversation",
		"args":  map[string]any{"repo": args.Repo, "number": args.Number},
	})
	if latestRun != nil {
		st := runStatusOf(latestRun.Status, latestRun.Conclusion)
		if isRetryableRunStatus(st) {
			actions = append(actions, map[string]any{
				"tool":  "rerun_ci",
				"title": "Rerun CI",
				"group": "ci",
				"args":  map[string]any{"repo": args.Repo, "run_id": latestRun.ID, "failed_only": st == "bad"},
			})
		}
	}
	if pr.State == "open" {
		actions = append(actions,
			map[string]any{
				"tool":    "merge_pr",
				"title":   "Merge PR",
				"primary": true,
				"group":   "lifecycle",
				"args":    map[string]any{"repo": args.Repo, "number": args.Number},
			},
			map[string]any{
				"tool":  "close_pr",
				"title": "Close PR",
				"tone":  "bad",
				"group": "lifecycle",
				"args":  map[string]any{"repo": args.Repo, "number": args.Number},
			},
		)
	}

	threads := buildThreads(args.Repo, args.Number, pullComments, issueComments, resolvedMap)
	card := map[string]any{
		"id":        fmt.Sprintf("%s#%d", args.Repo, pr.Number),
		"title":     prTitleText(pr.Number, pr.Title),
		"subtitle":  args.Repo,
		"tone":      tone,
		"badges":    badges,
		"fields":    fields,
		"markdown":  pr.Body,
		"links":     links,
		"relations": prRelations(args.Repo, *pr),
		"actions":   actions,
		"threads":   threads,
	}
	return sdk.StructuredResult(fmt.Sprintf("%s#%d: %s", args.Repo, pr.Number, pr.Title), card), nil
}

func summarizeReviews(reviews []ghReview, requested []ghUser) string {
	latest := make(map[string]string)
	for _, r := range reviews {
		if r.User.Login == "" || r.State == "" || r.State == "PENDING" {
			continue
		}
		latest[r.User.Login] = strings.ToLower(r.State)
	}
	var parts []string
	logins := make([]string, 0, len(latest))
	for login := range latest {
		logins = append(logins, login)
	}
	slices.Sort(logins)
	for _, login := range logins {
		parts = append(parts, "@"+login+": "+strings.ReplaceAll(latest[login], "_", " "))
	}
	for _, req := range requested {
		if req.Login != "" {
			parts = append(parts, "@"+req.Login+": requested")
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

func buildThreads(repo string, number int, codeComments, generalComments []ghComment, resolved map[int64]bool) []map[string]any {
	roots := make([]ghComment, 0)
	repliesByRoot := make(map[int64][]ghComment)
	for _, c := range codeComments {
		if c.InReplyToID != nil && *c.InReplyToID > 0 {
			repliesByRoot[*c.InReplyToID] = append(repliesByRoot[*c.InReplyToID], c)
		} else {
			roots = append(roots, c)
		}
	}

	out := make([]map[string]any, 0, len(roots)+len(generalComments))
	for _, root := range roots {
		th := map[string]any{
			"id":     fmt.Sprintf("code-%d", root.ID),
			"author": root.User.Login,
			"at":     root.CreatedAt,
			"body":   root.Body,
			"replyAction": map[string]any{
				"tool":  "reply_thread",
				"title": "Reply",
				"args":  map[string]any{"repo": repo, "number": number, "comment_id": root.ID},
			},
		}
		if root.Path != "" {
			th["file"] = root.Path
		}
		if root.Line != nil && *root.Line > 0 {
			th["line"] = *root.Line
		} else if root.OriginalLn != nil && *root.OriginalLn > 0 {
			th["line"] = *root.OriginalLn
		}
		if snippet := parseDiffHunk(root.DiffHunk); len(snippet) > 0 {
			th["snippet"] = snippet
		}
		if isResolved, ok := resolved[root.ID]; ok {
			th["resolved"] = isResolved
		}
		if reps := repliesByRoot[root.ID]; len(reps) > 0 {
			list := make([]map[string]any, 0, len(reps))
			for _, r := range reps {
				list = append(list, map[string]any{
					"id":     strconv.FormatInt(r.ID, 10),
					"author": r.User.Login,
					"at":     r.CreatedAt,
					"body":   r.Body,
				})
			}
			th["replies"] = list
		}
		out = append(out, th)
	}

	for _, c := range generalComments {
		out = append(out, map[string]any{
			"id":     fmt.Sprintf("issue-%d", c.ID),
			"author": c.User.Login,
			"at":     c.CreatedAt,
			"body":   c.Body,
			"replyAction": map[string]any{
				"tool":  "comment_pr",
				"title": "Comment",
				"args":  map[string]any{"repo": repo, "number": number},
			},
		})
	}
	return out
}

func parseDiffHunk(hunk string) []map[string]any {
	return sdk.ParseDiffHunk(hunk)
}

func (p *githubPlugin) viewRun(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo  string `json:"repo"`
		RunID int64  `json:"run_id"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.RunID <= 0 {
		return nil, fmt.Errorf("run_id must be positive")
	}
	owner, name, err := splitRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	var (
		run     *ghWorkflowRun
		jobs    []ghJob
		runErr  error
		jobsErr error
		wg      sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		run, runErr = p.gh.GetWorkflowRun(ctx, owner, name, args.RunID)
	}()
	go func() {
		defer wg.Done()
		jobs, jobsErr = p.gh.ListRunJobs(ctx, owner, name, args.RunID)
	}()
	wg.Wait()
	if runErr != nil {
		return nil, runErr
	}
	if jobsErr != nil {
		return nil, jobsErr
	}
	wfDefs := p.gh.GetWorkflowNeeds(ctx, owner, name, run.Path, run.HeadSHA)
	needsByJobID := resolveJobNeeds(jobs, wfDefs)

	status := runStatusOf(run.Status, run.Conclusion)
	title := run.DisplayTitle
	if title == "" {
		title = run.Name
	}

	var startedAt time.Time
	var latestEnd time.Time
	jobItems := make([]map[string]any, 0, len(jobs))
	for _, j := range jobs {
		jStart, okStart := parseTime(j.StartedAt)
		jEnd, okEnd := parseTime(j.CompletedAt)
		if okStart && (startedAt.IsZero() || jStart.Before(startedAt)) {
			startedAt = jStart
		}
		if okEnd && jEnd.After(latestEnd) {
			latestEnd = jEnd
		}
		steps := make([]map[string]any, 0, len(j.Steps))
		for _, s := range j.Steps {
			step := map[string]any{
				"name":   s.Name,
				"status": runStatusOf(s.Status, s.Conclusion),
			}
			if dur := spanDuration(s.StartedAt, s.CompletedAt); dur != "" {
				step["duration"] = dur
			}
			steps = append(steps, step)
		}
		entry := map[string]any{
			"id":     strconv.FormatInt(j.ID, 10),
			"name":   j.Name,
			"status": runStatusOf(j.Status, j.Conclusion),
			"steps":  steps,
		}
		if dur := spanDuration(j.StartedAt, j.CompletedAt); dur != "" {
			entry["duration"] = dur
		}
		if needs := needsByJobID[j.ID]; len(needs) > 0 {
			entry["needs"] = needs
		}
		if j.HTMLURL != "" {
			entry["logUrl"] = j.HTMLURL
		}
		jobItems = append(jobItems, entry)
	}

	links := make([]map[string]any, 0, 2)
	if run.HTMLURL != "" {
		links = append(links, map[string]any{"title": "Open on GitHub", "url": run.HTMLURL})
	}
	if len(run.PullRequests) > 0 {
		prNum := run.PullRequests[0].Number
		links = append(links, map[string]any{
			"title": fmt.Sprintf("PR #%d", prNum),
			"view":  "pr",
			"args":  map[string]any{"repo": args.Repo, "number": prNum},
		})
	}

	pipeline := map[string]any{
		"id":        fmt.Sprintf("%s#%d", args.Repo, run.ID),
		"title":     title,
		"subtitle":  runSubtitle(run.HeadBranch, shortSHA(run.HeadSHA)),
		"status":    status,
		"links":     links,
		"relations": runRelations(args.Repo, *run),
		"jobs":      jobItems,
	}
	if isRetryableRunStatus(status) {
		var actions []map[string]any
		if status == "bad" {
			actions = append(actions, map[string]any{
				"tool":  "rerun_ci",
				"title": "Rerun failed jobs",
				"tone":  "warn",
				"group": "ci",
				"args":  map[string]any{"repo": args.Repo, "run_id": run.ID, "failed_only": true},
			})
		}
		actions = append(actions, map[string]any{
			"tool":  "rerun_ci",
			"title": "Rerun all jobs",
			"group": "ci",
			"args":  map[string]any{"repo": args.Repo, "run_id": run.ID, "failed_only": false},
		})
		pipeline["actions"] = actions
	}
	if run.HTMLURL != "" {
		pipeline["url"] = run.HTMLURL
	}
	if run.RunStartedAt != "" {
		pipeline["startedAt"] = run.RunStartedAt
	} else if !startedAt.IsZero() {
		pipeline["startedAt"] = startedAt.UTC().Format(time.RFC3339)
	}
	if !startedAt.IsZero() && !latestEnd.IsZero() && latestEnd.After(startedAt) {
		pipeline["duration"] = sdk.FormatDuration(latestEnd.Sub(startedAt))
	}
	return sdk.StructuredResult(fmt.Sprintf("%s#%d: %s", args.Repo, run.ID, runLabelOf(status)), pipeline), nil
}

func resolveJobNeeds(jobs []ghJob, defs []workflowJobDef) map[int64][]string {
	out := make(map[int64][]string)
	if len(defs) == 0 {
		return out
	}
	idByKey := make(map[string]string)
	for _, j := range jobs {
		lower := strings.ToLower(j.Name)
		idByKey[lower] = strconv.FormatInt(j.ID, 10)
	}
	keyToJobID := make(map[string]string)
	for _, d := range defs {
		lowerKey := strings.ToLower(d.key)
		if d.name != "" {
			if id, ok := idByKey[strings.ToLower(d.name)]; ok {
				keyToJobID[lowerKey] = id
				continue
			}
		}
		if id, ok := idByKey[lowerKey]; ok {
			keyToJobID[lowerKey] = id
		}
	}
	defByName := make(map[string]workflowJobDef)
	for _, d := range defs {
		defByName[strings.ToLower(d.key)] = d
		if d.name != "" {
			defByName[strings.ToLower(d.name)] = d
		}
	}
	for _, j := range jobs {
		def, ok := defByName[strings.ToLower(j.Name)]
		if !ok || len(def.needs) == 0 {
			continue
		}
		resolved := make([]string, 0, len(def.needs))
		for _, dep := range def.needs {
			if id, ok := keyToJobID[strings.ToLower(dep)]; ok {
				resolved = append(resolved, id)
			} else {
				resolved = append(resolved, dep)
			}
		}
		out[j.ID] = resolved
	}
	return out
}

func parseTime(raw string) (time.Time, bool) {
	return sdk.ParseRFC3339(raw)
}

func spanDuration(startRaw, endRaw string) string {
	return sdk.SpanDuration(startRaw, endRaw)
}

func shortSHA(sha string) string {
	return sdk.ShortSHA(sha)
}
