package main

import (
	"context"
	"encoding/json"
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
var maxRepoConcurrency = 4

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
	ctx *sdk.ContourContext
	gh  *ghClient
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
		return nil, fmt.Errorf("no GitHub repositories configured in settings.repos or contour git remotes")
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
	results := make([]repoData, len(targets))
	if len(targets) == 0 {
		return results, nil
	}
	workers := maxRepoConcurrency
	if workers < 1 {
		workers = 1
	}
	if workers > len(targets) {
		workers = len(targets)
	}
	jobs := make(chan int, len(targets))
	for i := range targets {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				t := targets[idx]
				rd := fn(ctx, t.full, t.owner, t.name)
				rd.repo = t.full
				rd.owner = t.owner
				rd.name = t.name
				results[idx] = rd
			}
		}()
	}
	wg.Wait()

	okCount := 0
	var firstErr *repoData
	for i := range results {
		if results[i].err == nil {
			okCount++
			continue
		}
		if firstErr == nil {
			firstErr = &results[i]
		}
	}
	if okCount == 0 && firstErr != nil {
		return nil, fmt.Errorf("all %d repositories failed (first: %s: %w)", len(results), firstErr.repo, firstErr.err)
	}
	return results, nil
}

func (p *githubPlugin) loadReposData(ctx context.Context, filter string, onlyRunsIfRelevant bool, runsPerPage int) (string, []repoData, error) {
	repoList, err := p.repos(filter)
	if err != nil {
		return "", nil, err
	}
	viewer, err := p.gh.ViewerLogin(ctx)
	if err != nil {
		return "", nil, err
	}
	results, err := fetchRepos(ctx, repoList, func(ctx context.Context, full, owner, name string) repoData {
		pulls, err := p.gh.ListPulls(ctx, owner, name, "open", 50)
		if err != nil {
			return repoData{err: err}
		}
		if onlyRunsIfRelevant {
			relevant := false
			for _, pr := range pulls {
				if isMinePR(pr, viewer) || requestsMyReview(pr, viewer) {
					relevant = true
					break
				}
			}
			if !relevant {
				return repoData{pulls: pulls}
			}
		}
		runs, err := p.gh.ListWorkflowRuns(ctx, owner, name, "", runsPerPage)
		if err != nil {
			return repoData{err: err}
		}
		return repoData{pulls: pulls, runs: runs}
	})
	if err != nil {
		return "", nil, err
	}
	return viewer, results, nil
}

func shortRepoErr(err error) string {
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 120 {
		return msg[:117] + "..."
	}
	return msg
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

func runToneOf(runStatus string) string {
	switch runStatus {
	case "ok":
		return "ok"
	case "bad":
		return "bad"
	case "running", "queued", "warn":
		return "warn"
	default:
		return "idle"
	}
}

func runLabelOf(runStatus string) string {
	switch runStatus {
	case "ok":
		return "passed"
	case "bad":
		return "failed"
	case "running":
		return "running"
	case "queued":
		return "queued"
	case "skipped":
		return "skipped"
	case "cancelled":
		return "cancelled"
	default:
		return "unknown"
	}
}

func latestRunByBranch(runs []ghWorkflowRun, branch string) *ghWorkflowRun {
	for i := range runs {
		if runs[i].HeadBranch == branch {
			return &runs[i]
		}
	}
	return nil
}

func capChipValue(n int) string {
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}

func worseTone(a, b string) string {
	rank := map[string]int{"idle": 0, "ok": 1, "warn": 2, "bad": 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

func prRelations(repo string, pr ghPull) map[string]any {
	rel := map[string]any{
		"repo":          repo,
		"sessionPrompt": fmt.Sprintf("Work on GitHub PR %s#%d: %s", repo, pr.Number, pr.Title),
	}
	if pr.Head.Ref != "" {
		rel["branch"] = pr.Head.Ref
	}
	if key := sdk.ExtractExternalKey(pr.Title, pr.Head.Ref); key != "" {
		rel["externalKey"] = key
	}
	return rel
}

func runRelations(repo string, run ghWorkflowRun) map[string]any {
	title := run.DisplayTitle
	if title == "" {
		title = run.Name
	}
	rel := map[string]any{
		"repo":          repo,
		"sessionPrompt": fmt.Sprintf("Inspect CI run %s#%d (%s)", repo, run.ID, title),
	}
	if run.HeadBranch != "" {
		rel["branch"] = run.HeadBranch
	}
	if key := sdk.ExtractExternalKey(title, run.HeadBranch); key != "" {
		rel["externalKey"] = key
	}
	return rel
}

type wfBranchKey struct {
	workflow string
	branch   string
}

func workflowRunKey(run ghWorkflowRun) string {
	switch {
	case run.WorkflowID > 0:
		return fmt.Sprintf("id:%d", run.WorkflowID)
	case run.Path != "":
		return "path:" + run.Path
	case run.Name != "":
		return "name:" + run.Name
	default:
		return fmt.Sprintf("run:%d", run.ID)
	}
}

func isNewerRun(candidate, current ghWorkflowRun) bool {
	if candidate.CreatedAt != "" && current.CreatedAt != "" && candidate.CreatedAt != current.CreatedAt {
		return candidate.CreatedAt > current.CreatedAt
	}
	if candidate.UpdatedAt != "" && current.UpdatedAt != "" && candidate.UpdatedAt != current.UpdatedAt {
		return candidate.UpdatedAt > current.UpdatedAt
	}
	if candidate.ID != current.ID {
		return candidate.ID > current.ID
	}
	return candidate.RunAttempt > current.RunAttempt
}

func countChipCI(runs []ghWorkflowRun, viewer string, branches map[string]bool) (failedPairs, activeRuns int) {
	latestByPair := make(map[wfBranchKey]ghWorkflowRun)
	for _, run := range runs {
		if isMyRun(run, viewer, branches) {
			st := runStatusOf(run.Status, run.Conclusion)
			if st == "running" || st == "queued" {
				activeRuns++
			}
		}
		key := wfBranchKey{workflow: workflowRunKey(run), branch: run.HeadBranch}
		cur, exists := latestByPair[key]
		if !exists || isNewerRun(run, cur) {
			latestByPair[key] = run
		}
	}
	for _, latest := range latestByPair {
		if !isMyRun(latest, viewer, branches) {
			continue
		}
		if runStatusOf(latest.Status, latest.Conclusion) == "bad" {
			failedPairs++
		}
	}
	return failedPairs, activeRuns
}

func (p *githubPlugin) viewChip(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	viewer, repos, err := p.loadReposData(ctx, "", false, 30)
	if err != nil {
		return nil, err
	}
	prCount := 0
	reviewWaiting := false
	ciFailedCount := 0
	ciActiveCount := 0

	for _, rd := range repos {
		if rd.err != nil {
			continue
		}
		branches := myBranches(rd.pulls, viewer)
		for _, pr := range rd.pulls {
			mine := isMinePR(pr, viewer)
			rev := requestsMyReview(pr, viewer)
			if mine || rev {
				prCount++
			}
			if rev && !mine {
				reviewWaiting = true
			}
		}
		failed, active := countChipCI(rd.runs, viewer, branches)
		ciFailedCount += failed
		ciActiveCount += active
	}

	prTone := "idle"
	if prCount > 0 {
		prTone = "ok"
	}
	if reviewWaiting {
		prTone = "warn"
	}
	ciCount := ciFailedCount + ciActiveCount
	ciTone := "idle"
	if ciFailedCount > 0 {
		ciTone = "bad"
	}

	segments := []map[string]any{
		{"icon": "pr", "value": capChipValue(prCount), "tone": prTone, "view": "prs"},
		{"icon": "ci", "value": capChipValue(ciCount), "tone": ciTone, "view": "runs"},
	}
	overallTone := worseTone(prTone, ciTone)
	summary := fmt.Sprintf("%d PR, %d CI active/failing", prCount, ciCount)
	data := map[string]any{
		"tone":     overallTone,
		"segments": segments,
	}
	return sdk.StructuredResult(summary, data), nil
}

func (p *githubPlugin) viewPRs(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo string `json:"repo"`
	}
	_ = json.Unmarshal(rawArgs, &args)

	viewer, repos, err := p.loadReposData(ctx, args.Repo, true, 20)
	if err != nil {
		return nil, err
	}

	type prRow struct {
		updated string
		item    map[string]any
	}
	var rows []prRow
	for _, rd := range repos {
		if rd.err != nil {
			continue
		}
		for _, pr := range rd.pulls {
			mine := isMinePR(pr, viewer)
			rev := requestsMyReview(pr, viewer)
			if !mine && !rev {
				continue
			}
			group := "Mine"
			if rev && !mine {
				group = "Review requested"
			}
			badges := make([]map[string]any, 0, 2)
			if pr.Draft {
				badges = append(badges, map[string]any{"label": "draft", "tone": "idle"})
			}
			if run := latestRunByBranch(rd.runs, pr.Head.Ref); run != nil {
				st := runStatusOf(run.Status, run.Conclusion)
				badges = append(badges, map[string]any{"label": "CI " + runLabelOf(st), "tone": runToneOf(st), "icon": "ci"})
			}
			if rev && !mine {
				badges = append(badges, map[string]any{"label": "review", "tone": "warn", "icon": "pr"})
			}
			item := map[string]any{
				"id":        fmt.Sprintf("%s#%d", rd.repo, pr.Number),
				"title":     fmt.Sprintf("#%d %s", pr.Number, pr.Title),
				"subtitle":  fmt.Sprintf("%s · %s -> %s · @%s", rd.repo, pr.Head.Ref, pr.Base.Ref, pr.User.Login),
				"group":     group,
				"badges":    badges,
				"openArgs":  map[string]any{"repo": rd.repo, "number": pr.Number},
				"relations": prRelations(rd.repo, pr),
				"actions": []map[string]any{
					{
						"tool":  "review_pr",
						"title": "Approve",
						"tone":  "ok",
						"args":  map[string]any{"repo": rd.repo, "number": pr.Number, "event": "APPROVE"},
					},
				},
			}
			if pr.HTMLURL != "" {
				item["url"] = pr.HTMLURL
			}
			if pr.UpdatedAt != "" {
				item["updatedAt"] = pr.UpdatedAt
			}
			rows = append(rows, prRow{updated: pr.UpdatedAt, item: item})
		}
	}

	slices.SortFunc(rows, func(a, b prRow) int {
		return strings.Compare(b.updated, a.updated)
	})
	items := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.item)
	}
	data := map[string]any{
		"title":     "Pull Requests",
		"emptyText": "No open pull requests for this contour.",
		"items":     items,
	}
	return sdk.StructuredResult(fmt.Sprintf("%d pull requests", len(rows)), data), nil
}

func (p *githubPlugin) viewRuns(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
	}
	_ = json.Unmarshal(rawArgs, &args)

	repoList, err := p.repos(args.Repo)
	if err != nil {
		return nil, err
	}
	viewer, err := p.gh.ViewerLogin(ctx)
	if err != nil {
		return nil, err
	}

	results, err := fetchRepos(ctx, repoList, func(ctx context.Context, full, owner, name string) repoData {
		var pulls []ghPull
		if args.Branch == "" {
			var err error
			pulls, err = p.gh.ListPulls(ctx, owner, name, "open", 50)
			if err != nil {
				return repoData{err: err}
			}
		}
		runs, err := p.gh.ListWorkflowRuns(ctx, owner, name, args.Branch, 30)
		if err != nil {
			return repoData{err: err}
		}
		return repoData{pulls: pulls, runs: runs}
	})
	if err != nil {
		return nil, err
	}

	type runRow struct {
		updated string
		item    map[string]any
	}
	var rows []runRow
	for _, rd := range results {
		if rd.err != nil {
			continue
		}
		var branches map[string]bool
		if args.Branch == "" {
			branches = myBranches(rd.pulls, viewer)
		}
		for _, run := range rd.runs {
			if args.Branch == "" && !isMyRun(run, viewer, branches) {
				continue
			}
			st := runStatusOf(run.Status, run.Conclusion)
			title := run.DisplayTitle
			if title == "" {
				title = run.Name
			}
			item := map[string]any{
				"id":        fmt.Sprintf("%s#%d", rd.repo, run.ID),
				"title":     title,
				"subtitle":  fmt.Sprintf("%s · %s · %s", rd.repo, run.HeadBranch, shortSHA(run.HeadSHA)),
				"badges":    []map[string]any{{"label": runLabelOf(st), "tone": runToneOf(st), "icon": "ci"}},
				"openArgs":  map[string]any{"repo": rd.repo, "run_id": run.ID},
				"relations": runRelations(rd.repo, run),
				"actions": []map[string]any{
					{
						"tool":  "rerun_ci",
						"title": "Rerun CI",
						"args":  map[string]any{"repo": rd.repo, "run_id": run.ID, "failed_only": st == "bad"},
					},
				},
			}
			if run.HTMLURL != "" {
				item["url"] = run.HTMLURL
			}
			if run.UpdatedAt != "" {
				item["updatedAt"] = run.UpdatedAt
			}
			rows = append(rows, runRow{updated: run.UpdatedAt, item: item})
		}
	}

	slices.SortFunc(rows, func(a, b runRow) int {
		return strings.Compare(b.updated, a.updated)
	})
	items := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.item)
	}
	title := "CI/CD Runs"
	if args.Branch != "" {
		title = "CI/CD · " + args.Branch
	}
	data := map[string]any{
		"title":     title,
		"emptyText": "No workflow runs found.",
		"items":     items,
	}
	return sdk.StructuredResult(fmt.Sprintf("%d workflow runs", len(rows)), data), nil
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
		issueErr      error
		pullErr       error
		reviewErr     error
		runsErr       error
		wg            sync.WaitGroup
	)
	wg.Add(5)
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
		runs, runsErr = p.gh.ListWorkflowRuns(ctx, owner, name, pr.Head.Ref, 10)
	}()
	go func() {
		defer wg.Done()
		resolvedMap = p.gh.ListReviewThreadStates(ctx, owner, name, args.Number)
	}()
	wg.Wait()
	for _, err := range []error{issueErr, pullErr, reviewErr, runsErr} {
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

	actions := []map[string]any{
		{
			"tool":    "review_pr",
			"title":   "Approve",
			"primary": true,
			"tone":    "ok",
			"args":    map[string]any{"repo": args.Repo, "number": args.Number, "event": "APPROVE"},
		},
		{
			"tool":  "review_pr",
			"title": "Request changes",
			"tone":  "warn",
			"args":  map[string]any{"repo": args.Repo, "number": args.Number, "event": "REQUEST_CHANGES"},
		},
		{
			"tool":  "comment_pr",
			"title": "Comment",
			"args":  map[string]any{"repo": args.Repo, "number": args.Number},
		},
	}
	if latestRun != nil {
		st := runStatusOf(latestRun.Status, latestRun.Conclusion)
		actions = append(actions, map[string]any{
			"tool":  "rerun_ci",
			"title": "Rerun CI",
			"args":  map[string]any{"repo": args.Repo, "run_id": latestRun.ID, "failed_only": st == "bad"},
		})
	}
	if pr.State == "open" {
		actions = append(actions, map[string]any{
			"tool":  "merge_pr",
			"title": "Merge PR",
			"tone":  "bad",
			"args":  map[string]any{"repo": args.Repo, "number": args.Number},
		})
	}

	threads := buildThreads(args.Repo, args.Number, pullComments, issueComments, resolvedMap)
	card := map[string]any{
		"id":        fmt.Sprintf("%s#%d", args.Repo, pr.Number),
		"title":     fmt.Sprintf("#%d %s", pr.Number, pr.Title),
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
	if strings.TrimSpace(hunk) == "" {
		return nil
	}
	lines := strings.Split(hunk, "\n")
	newLine := 0
	var out []map[string]any
	for _, raw := range lines {
		if strings.HasPrefix(raw, "@@") {
			newLine = parseHunkNewStart(raw)
			continue
		}
		if raw == "" {
			continue
		}
		kind := "ctx"
		text := raw
		lineNum := 0
		switch raw[0] {
		case '+':
			kind = "add"
			text = raw[1:]
			lineNum = newLine
			newLine++
		case '-':
			kind = "del"
			text = raw[1:]
		case ' ':
			text = raw[1:]
			lineNum = newLine
			newLine++
		default:
			continue
		}
		entry := map[string]any{"kind": kind, "text": text}
		if lineNum > 0 {
			entry["line"] = lineNum
		}
		out = append(out, entry)
	}
	return out
}

func parseHunkNewStart(header string) int {
	idx := strings.Index(header, "+")
	if idx < 0 {
		return 0
	}
	rest := header[idx+1:]
	end := strings.IndexAny(rest, ", ")
	if end >= 0 {
		rest = rest[:end]
	}
	n, err := strconv.Atoi(rest)
	if err != nil {
		return 0
	}
	return n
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
		"subtitle":  fmt.Sprintf("%s · %s · %s", args.Repo, run.HeadBranch, shortSHA(run.HeadSHA)),
		"status":    status,
		"links":     links,
		"relations": runRelations(args.Repo, *run),
		"actions": []map[string]any{
			{
				"tool":  "rerun_ci",
				"title": "Rerun failed jobs",
				"tone":  "warn",
				"args":  map[string]any{"repo": args.Repo, "run_id": run.ID, "failed_only": true},
			},
			{
				"tool":  "rerun_ci",
				"title": "Rerun all jobs",
				"args":  map[string]any{"repo": args.Repo, "run_id": run.ID, "failed_only": false},
			},
		},
		"jobs": jobItems,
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
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func spanDuration(startRaw, endRaw string) string {
	start, ok1 := parseTime(startRaw)
	end, ok2 := parseTime(endRaw)
	if !ok1 || !ok2 || !end.After(start) {
		return ""
	}
	return sdk.FormatDuration(end.Sub(start))
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
