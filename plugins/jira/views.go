package main

import (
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

type issueSnapshot struct {
	issues    []jiraIssue
	fetchedAt time.Time
}

type cachedIssueCard struct {
	issue       *jiraIssue
	transitions []jiraTransition
	at          time.Time
}

type jiraPlugin struct {
	ctx        *sdk.ContourContext
	jira       *jiraClient
	metaCache  *sdk.Cache
	issueCache *sdk.Cache
	filters    *sdk.FilterStore
	values     *sdk.FilterValueCache

	mu          sync.Mutex
	stateFile   *sdk.StateFile
	stateLoaded bool
	state       persistedState
	// lastIssues holds the last search of the viewer's issues and of the
	// board's latest filter, by JQL: under a 429 each view falls back only to
	// its own query, so a board never shows another filter's issues as its own.
	lastIssues      map[string]*issueSnapshot
	lastStatuses    []jiraStatus
	lastStatusScope string
	lastIssueCards  map[string]*cachedIssueCard
}

func newJiraPlugin(contourCtx *sdk.ContourContext, client *jiraClient, issueTTL time.Duration) *jiraPlugin {
	if issueTTL <= 0 {
		issueTTL = issueCacheTTL
	}
	return &jiraPlugin{
		ctx:            contourCtx,
		jira:           client,
		metaCache:      sdk.NewCache(metaCacheTTL),
		issueCache:     sdk.NewCache(issueTTL),
		filters:        sdk.NewFilterStore(nil),
		values:         sdk.NewFilterValueCache(),
		stateFile:      sdk.NewStateFile(stateFileName),
		lastIssues:     make(map[string]*issueSnapshot),
		lastIssueCards: make(map[string]*cachedIssueCard),
	}
}

func (p *jiraPlugin) now() time.Time {
	if p.jira != nil {
		return p.jira.clockNow()
	}
	return time.Now()
}

func (p *jiraPlugin) ensureStateLocked() {
	if p.stateLoaded {
		return
	}
	p.stateFile.Load(&p.state)
	p.stateLoaded = true
}

func (p *jiraPlugin) saveStateLocked() {
	_ = p.stateFile.Save(p.state)
}

func (p *jiraPlugin) requireConfig() (baseURL, email string, err error) {
	rawBase := sdk.StringSetting(p.ctx.Settings, "baseUrl")
	if rawBase == "" {
		return "", "", errors.New("Jira URL is not configured; set baseUrl in plugin settings")
	}
	baseURL, _, err = sdk.NormalizeHTTPBaseURL(rawBase)
	if err != nil {
		return "", "", err
	}
	email = sdk.StringSetting(p.ctx.Settings, "email")
	if email == "" {
		return "", "", errors.New("Jira account email is not configured; set email in plugin settings")
	}
	if strings.ContainsAny(email, "\r\n") {
		return "", "", errors.New("Jira account email contains invalid control characters")
	}
	return baseURL, email, nil
}

func (p *jiraPlugin) currentCredHash(baseURL, email string) string {
	tok, err := readToken()
	if err != nil {
		return ""
	}
	return sdk.HashSecret(baseURL, email, tok)
}

func (p *jiraPlugin) invalidateIssueCache() {
	if p.issueCache != nil {
		p.issueCache.Clear()
	}
	if p.jira != nil && p.jira.etags != nil {
		p.jira.etags.InvalidateTag("issues")
	}
}

func (p *jiraPlugin) configuredProjects() []string {
	raw := sdk.StringSliceSetting(p.ctx.Settings, "projects")
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, r := range raw {
		pk, err := validateProjectKey(r)
		if err != nil {
			continue
		}
		upper := strings.ToUpper(pk)
		if !seen[upper] {
			seen[upper] = true
			out = append(out, pk)
		}
	}
	return out
}

func (p *jiraPlugin) loadMyself(ctx context.Context, baseURL, email string) (*jiraUser, error) {
	credHash := p.currentCredHash(baseURL, email)
	if credHash == "" {
		if _, err := readToken(); err != nil {
			return nil, err
		}
	}
	cacheKey := "myself:" + credHash
	if cached, ok := p.metaCache.Get(cacheKey); ok {
		return cached.(*jiraUser), nil
	}
	p.mu.Lock()
	p.ensureStateLocked()
	sameCred := p.state.CredHash != "" && p.state.CredHash == credHash
	persisted := p.state.Myself
	persistedAt := p.state.MyselfAt
	p.mu.Unlock()
	if sameCred && persisted != nil && persisted.AccountID != "" && p.now().Sub(persistedAt) < metaCacheTTL {
		p.metaCache.Set(cacheKey, persisted, "meta")
		return persisted, nil
	}
	user, err := p.jira.Myself(ctx, baseURL, email)
	if err != nil {
		if _, rl := sdk.IsRateLimited(err); rl && sameCred && persisted != nil && persisted.AccountID != "" {
			return persisted, nil
		}
		return nil, err
	}
	p.metaCache.Set(cacheKey, user, "meta")
	p.mu.Lock()
	p.ensureStateLocked()
	if p.state.CredHash != "" && p.state.CredHash != credHash {
		p.state.Projects = nil
		p.state.ProjectsAt = time.Time{}
		p.state.Statuses = nil
		p.state.StatusesAt = time.Time{}
		p.state.StatusesScope = ""
		p.state.BoardScope = ""
		p.state.BoardStatuses = nil
		p.state.BoardAt = time.Time{}
	}
	if p.state.Myself != nil && p.state.Myself.AccountID != "" && p.state.Myself.AccountID != user.AccountID {
		p.state.PollInit = false
		p.state.PollIssues = nil
		p.state.SelfMoves = nil
	}
	p.state.CredHash = credHash
	p.state.Myself = user
	p.state.MyselfAt = p.now()
	p.saveStateLocked()
	p.mu.Unlock()
	return user, nil
}

func (p *jiraPlugin) loadProjects(ctx context.Context, baseURL, email string, forceFresh bool) ([]jiraProject, bool, error) {
	credHash := p.currentCredHash(baseURL, email)
	cacheKey := "projects:" + credHash
	if !forceFresh {
		if cached, ok := p.metaCache.Get(cacheKey); ok {
			return slices.Clone(cached.([]jiraProject)), false, nil
		}
		p.mu.Lock()
		p.ensureStateLocked()
		sameCred := p.state.CredHash == credHash
		persisted := slices.Clone(p.state.Projects)
		persistedAt := p.state.ProjectsAt
		p.mu.Unlock()
		if sameCred && len(persisted) > 0 && p.now().Sub(persistedAt) < metaCacheTTL {
			p.metaCache.Set(cacheKey, slices.Clone(persisted), "meta")
			return persisted, false, nil
		}
	}
	projects, err := p.jira.ListProjects(ctx, baseURL, email)
	if err != nil {
		if _, rl := sdk.IsRateLimited(err); rl {
			p.mu.Lock()
			p.ensureStateLocked()
			fallback := slices.Clone(p.state.Projects)
			sameCred := p.state.CredHash == credHash
			p.mu.Unlock()
			if sameCred && len(fallback) > 0 {
				return fallback, true, nil
			}
		}
		return nil, false, err
	}
	p.metaCache.Set(cacheKey, slices.Clone(projects), "meta")
	p.mu.Lock()
	p.ensureStateLocked()
	if p.state.CredHash != "" && p.state.CredHash != credHash {
		p.state.Statuses = nil
		p.state.StatusesAt = time.Time{}
		p.state.StatusesScope = ""
		p.state.BoardScope = ""
		p.state.BoardStatuses = nil
		p.state.BoardAt = time.Time{}
	}
	p.state.CredHash = credHash
	p.state.Projects = slices.Clone(projects)
	p.state.ProjectsAt = p.now()
	p.saveStateLocked()
	p.mu.Unlock()
	return projects, false, nil
}

func dedupeStatusesWorkflowOrder(raw []jiraStatus) []jiraStatus {
	var active []jiraStatus
	var done []jiraStatus
	seen := make(map[string]bool, len(raw))
	for _, st := range raw {
		id := strings.TrimSpace(st.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if isDoneStatus(&st) {
			done = append(done, st)
		} else {
			active = append(active, st)
		}
	}
	return append(active, done...)
}

func (p *jiraPlugin) cachedStatusesOnly(scope string) []jiraStatus {
	if cached, ok := p.metaCache.Get("statuses:" + scope); ok {
		return slices.Clone(cached.([]jiraStatus))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastStatusScope == scope && len(p.lastStatuses) > 0 {
		return slices.Clone(p.lastStatuses)
	}
	p.ensureStateLocked()
	if p.state.StatusesScope == scope && len(p.state.Statuses) > 0 {
		return slices.Clone(p.state.Statuses)
	}
	return nil
}

func statusScopeKey(projectKeys []string) string {
	if len(projectKeys) == 0 {
		return "__all__"
	}
	norm := make([]string, len(projectKeys))
	for i, k := range projectKeys {
		norm[i] = strings.ToUpper(k)
	}
	slices.Sort(norm)
	return strings.Join(norm, ",")
}

func (p *jiraPlugin) loadWorkflowStatuses(ctx context.Context, baseURL, email string, projectKeys []string, forceFresh bool) ([]jiraStatus, bool, error) {
	scope := statusScopeKey(projectKeys)
	cacheKey := "statuses:" + scope
	if !forceFresh {
		if cached, ok := p.metaCache.Get(cacheKey); ok {
			return slices.Clone(cached.([]jiraStatus)), false, nil
		}
		p.mu.Lock()
		p.ensureStateLocked()
		sameScope := p.state.StatusesScope == scope && len(p.state.Statuses) > 0
		persisted := slices.Clone(p.state.Statuses)
		persistedAt := p.state.StatusesAt
		p.mu.Unlock()
		if sameScope && p.now().Sub(persistedAt) < metaCacheTTL {
			p.metaCache.Set(cacheKey, slices.Clone(persisted), "meta")
			p.mu.Lock()
			p.lastStatuses = slices.Clone(persisted)
			p.lastStatusScope = scope
			p.mu.Unlock()
			return persisted, false, nil
		}
	}

	var raw []jiraStatus
	if len(projectKeys) > 0 {
		outcomes, err := sdk.FetchIsolated(projectKeys, sdk.DefaultConcurrency, func(pk string) ([]jiraStatus, error) {
			return p.jira.ListProjectStatuses(ctx, baseURL, email, pk)
		}, func(pk string) string { return pk })
		if err != nil {
			if _, rl := sdk.IsRateLimited(err); rl {
				if fb := p.cachedStatusesOnly(scope); len(fb) > 0 {
					return fb, true, nil
				}
			}
			return nil, false, err
		}
		for _, o := range outcomes {
			if o.Err == nil {
				raw = append(raw, o.Value...)
			}
		}
	} else {
		list, err := p.jira.ListAllStatuses(ctx, baseURL, email)
		if err != nil {
			if _, rl := sdk.IsRateLimited(err); rl {
				if fb := p.cachedStatusesOnly(scope); len(fb) > 0 {
					return fb, true, nil
				}
			}
			return nil, false, err
		}
		raw = list
	}
	statuses := dedupeStatusesWorkflowOrder(raw)
	p.metaCache.Set(cacheKey, slices.Clone(statuses), "meta")
	p.mu.Lock()
	p.ensureStateLocked()
	p.state.StatusesScope = scope
	p.state.Statuses = slices.Clone(statuses)
	p.state.StatusesAt = p.now()
	p.lastStatuses = slices.Clone(statuses)
	p.lastStatusScope = scope
	p.saveStateLocked()
	p.mu.Unlock()
	return statuses, false, nil
}

// boardSource names the agile board whose columns order the board view: the
// board setting, or else the first board the agile API returns for the first
// configured project. Both are empty when there is neither.
func (p *jiraPlugin) boardSource() (boardID, projectKey string) {
	if id := sdk.StringSetting(p.ctx.Settings, "board"); id != "" {
		return id, ""
	}
	if projects := p.configuredProjects(); len(projects) > 0 {
		return "", strings.ToUpper(projects[0])
	}
	return "", ""
}

// loadBoardOrder reads the status ids of the agile board's columns in board
// order. It is metadata like the statuses: held for metaCacheTTL in memory
// and in state.json, and every outcome is held, so a board view asks the
// agile API at most once for the board list and once for the configuration
// in that time. A failed lookup (no Jira Software, no board, no permission)
// holds an empty order and the board keeps the workflow order; a 429 serves
// the last order known for the board.
func (p *jiraPlugin) loadBoardOrder(ctx context.Context, baseURL, email string) []string {
	boardID, projectKey := p.boardSource()
	if boardID == "" && projectKey == "" {
		return nil
	}
	scope := "first:" + projectKey
	if boardID != "" {
		scope = "id:" + boardID
	}
	cacheKey := "board:" + scope
	if cached, ok := p.metaCache.Get(cacheKey); ok {
		return slices.Clone(cached.([]string))
	}
	p.mu.Lock()
	p.ensureStateLocked()
	sameScope := p.state.BoardScope == scope
	persisted := slices.Clone(p.state.BoardStatuses)
	persistedAt := p.state.BoardAt
	p.mu.Unlock()
	if sameScope && p.now().Sub(persistedAt) < metaCacheTTL {
		p.metaCache.Set(cacheKey, slices.Clone(persisted), "meta")
		return persisted
	}

	order, err := p.fetchBoardOrder(ctx, baseURL, email, boardID, projectKey)
	if _, rl := sdk.IsRateLimited(err); rl {
		if !sameScope {
			persisted = nil
		}
		p.metaCache.Set(cacheKey, slices.Clone(persisted), "meta")
		return persisted
	}
	if err != nil {
		order = nil
	}
	p.metaCache.Set(cacheKey, slices.Clone(order), "meta")
	p.mu.Lock()
	p.ensureStateLocked()
	p.state.BoardScope = scope
	p.state.BoardStatuses = slices.Clone(order)
	p.state.BoardAt = p.now()
	p.saveStateLocked()
	p.mu.Unlock()
	return order
}

func (p *jiraPlugin) fetchBoardOrder(ctx context.Context, baseURL, email, boardID, projectKey string) ([]string, error) {
	if boardID == "" {
		boards, err := p.jira.ListBoards(ctx, baseURL, email, projectKey, 1, 1)
		if err != nil {
			return nil, err
		}
		if len(boards) == 0 {
			return nil, nil
		}
		boardID = strconv.FormatInt(boards[0].ID, 10)
	}
	return p.jira.BoardColumnStatuses(ctx, baseURL, email, boardID)
}

// orderStatusesByBoard lays the board view's columns out as the agile board
// does. statuses come in workflow order with Done-category statuses last.
// Open statuses the agile board maps to a column come first, column by column
// and, within one column, in the order its configuration lists them; open
// statuses the agile board does not show follow in workflow order; Done
// statuses stay last in workflow order wherever the agile board puts them.
func orderStatusesByBoard(statuses []jiraStatus, boardOrder []string) []jiraStatus {
	if len(boardOrder) == 0 {
		return statuses
	}
	rank := make(map[string]int, len(boardOrder))
	for i, id := range boardOrder {
		if _, ok := rank[id]; !ok {
			rank[id] = i
		}
	}
	var onBoard, offBoard, done []jiraStatus
	for _, st := range statuses {
		_, ranked := rank[st.ID]
		switch {
		case isDoneStatus(&st):
			done = append(done, st)
		case ranked:
			onBoard = append(onBoard, st)
		default:
			offBoard = append(offBoard, st)
		}
	}
	slices.SortStableFunc(onBoard, func(a, b jiraStatus) int { return rank[a.ID] - rank[b.ID] })
	return slices.Concat(onBoard, offBoard, done)
}

func (p *jiraPlugin) loadMyIssues(ctx context.Context, baseURL, email string, forceFresh bool) ([]jiraIssue, time.Time, bool, error) {
	return p.loadIssues(ctx, baseURL, email, buildAssignedJQL(p.configuredProjects()), forceFresh)
}

// loadIssues runs a search, cached by its JQL: the board on Mine and the chip
// ask the same query and share one answer, and switching filters back and
// forth within the TTL asks nothing.
func (p *jiraPlugin) loadIssues(ctx context.Context, baseURL, email, jql string, forceFresh bool) ([]jiraIssue, time.Time, bool, error) {
	cacheKey := "issues:" + jql
	if !forceFresh {
		if cached, ok := p.issueCache.Get(cacheKey); ok {
			snap := cached.(*issueSnapshot)
			return slices.Clone(snap.issues), snap.fetchedAt, false, nil
		}
	}
	fields := strings.Split(boardSearchFields, ",")
	issues, err := p.jira.SearchJQL(ctx, baseURL, email, jql, fields, maxSearchTotal)
	if err != nil {
		if _, rl := sdk.IsRateLimited(err); rl {
			p.mu.Lock()
			prev := p.lastIssues[jql]
			p.mu.Unlock()
			if prev != nil {
				return slices.Clone(prev.issues), prev.fetchedAt, true, nil
			}
		}
		return nil, time.Time{}, false, err
	}
	fetchedAt := p.now()
	snap := &issueSnapshot{issues: slices.Clone(issues), fetchedAt: fetchedAt}
	p.issueCache.Set(cacheKey, snap, "issues")
	assigned := buildAssignedJQL(p.configuredProjects())
	p.mu.Lock()
	for k := range p.lastIssues {
		if k != jql && k != assigned {
			delete(p.lastIssues, k)
		}
	}
	p.lastIssues[jql] = snap
	p.mu.Unlock()
	return slices.Clone(issues), fetchedAt, false, nil
}

func isDoneStatus(st *jiraStatus) bool {
	if st == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(st.StatusCategory.Key), "done")
}

func statusTone(st *jiraStatus) string {
	if st == nil {
		return "idle"
	}
	switch strings.ToLower(strings.TrimSpace(st.StatusCategory.Key)) {
	case "done":
		return "ok"
	case "indeterminate":
		return "warn"
	default:
		return "idle"
	}
}

func priorityTone(prio *jiraPriority) string {
	if prio == nil {
		return "idle"
	}
	name := strings.ToLower(strings.TrimSpace(prio.Name))
	switch {
	case strings.Contains(name, "highest"), strings.Contains(name, "blocker"), strings.Contains(name, "critical"), name == "high":
		return "bad"
	case strings.Contains(name, "medium"):
		return "warn"
	default:
		return "idle"
	}
}

func isIssueOverdue(issue jiraIssue, now time.Time) bool {
	if isDoneStatus(issue.Fields.Status) {
		return false
	}
	raw := strings.TrimSpace(issue.Fields.DueDate)
	if raw == "" {
		return false
	}
	due, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return false
	}
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	return due.Before(today)
}

func dueBadge(issue jiraIssue, now time.Time) map[string]any {
	raw := strings.TrimSpace(issue.Fields.DueDate)
	if raw == "" {
		return nil
	}
	due, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return sdk.MakeBadge("Due "+raw, "idle", "")
	}
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	switch {
	case !isDoneStatus(issue.Fields.Status) && due.Before(today):
		return sdk.MakeBadge("Overdue "+raw, "bad", "")
	case !isDoneStatus(issue.Fields.Status) && !due.After(today.AddDate(0, 0, 1)):
		return sdk.MakeBadge("Due "+raw, "warn", "")
	default:
		return sdk.MakeBadge("Due "+raw, "idle", "")
	}
}

func issueRelations(ctx *sdk.ContourContext, issue jiraIssue) map[string]any {
	title := strings.TrimSpace(issue.Fields.Summary)
	if title == "" {
		title = issue.Key
	}
	rel := map[string]any{
		"externalKey":   issue.Key,
		"sessionPrompt": fmt.Sprintf("Work on Jira issue %s: %s", issue.Key, title),
	}
	if branch := sdk.MatchSessionBranchForKey(ctx, issue.Key); branch != "" {
		rel["branch"] = branch
	}
	return rel
}

func userDisplay(u *jiraUser) string {
	if u == nil {
		return ""
	}
	if name := strings.TrimSpace(u.DisplayName); name != "" {
		return name
	}
	if email := strings.TrimSpace(u.Email); email != "" {
		local, _, ok := strings.Cut(email, "@")
		if ok && local != "" {
			return local
		}
		return email
	}
	return u.AccountID
}

func deriveProjectKeysFromIssues(issues []jiraIssue, limit int) []string {
	seen := make(map[string]bool)
	var out []string
	for _, issue := range issues {
		pk := ""
		if issue.Fields.Project != nil && strings.TrimSpace(issue.Fields.Project.Key) != "" {
			pk = strings.TrimSpace(issue.Fields.Project.Key)
		} else if prefix, _, ok := strings.Cut(issue.Key, "-"); ok && prefix != "" {
			pk = prefix
		}
		if pk == "" {
			continue
		}
		upper := strings.ToUpper(pk)
		if !seen[upper] {
			seen[upper] = true
			out = append(out, pk)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	slices.Sort(out)
	return out
}

func (p *jiraPlugin) viewBoard(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Filter *sdk.FilterArg `json:"filter"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	baseURL, email, err := p.requireConfig()
	if err != nil {
		return nil, err
	}
	view := boardFilterView()
	if args.Filter != nil {
		if err := checkEnumValues(view.Fields, args.Filter.Tokens); err != nil {
			return nil, err
		}
	}
	applied, err := p.filters.Resolve(view, args.Filter)
	if err != nil {
		return nil, err
	}
	projects := p.configuredProjects()
	issues, fetchedAt, issueStale, err := p.loadIssues(ctx, baseURL, email, buildIssueJQL(projects, applied.Set, p.now()), false)
	if err != nil {
		return nil, err
	}

	statusProjects := projects
	if len(statusProjects) == 0 && len(issues) > 0 {
		statusProjects = deriveProjectKeysFromIssues(issues, 10)
	}
	statuses, statusStale, statusErr := p.loadWorkflowStatuses(ctx, baseURL, email, statusProjects, false)
	if statusErr != nil && len(issues) == 0 {
		return nil, statusErr
	}
	stale := issueStale || statusStale

	// Ensure every status present on returned issues appears as a column before Done columns.
	seenID := make(map[string]bool, len(statuses))
	for _, st := range statuses {
		seenID[st.ID] = true
	}
	for _, issue := range issues {
		if issue.Fields.Status == nil || issue.Fields.Status.ID == "" || seenID[issue.Fields.Status.ID] {
			continue
		}
		seenID[issue.Fields.Status.ID] = true
		statuses = append(statuses, *issue.Fields.Status)
	}
	statuses = orderStatusesByBoard(dedupeStatusesWorkflowOrder(statuses), p.loadBoardOrder(ctx, baseURL, email))

	colIdx := make(map[string]int, len(statuses))
	cardsByCol := make([][]map[string]any, len(statuses))
	for i, st := range statuses {
		colIdx[st.ID] = i
		cardsByCol[i] = []map[string]any{}
	}

	now := p.now()
	cardCount := 0
	for _, issue := range issues {
		if issue.Fields.Status == nil || isDoneStatus(issue.Fields.Status) {
			continue
		}
		idx, ok := colIdx[issue.Fields.Status.ID]
		if !ok {
			continue
		}
		badges := make([]map[string]any, 0, 3)
		if issue.Fields.IssueType != nil && strings.TrimSpace(issue.Fields.IssueType.Name) != "" {
			badges = append(badges, sdk.MakeBadge(strings.TrimSpace(issue.Fields.IssueType.Name), "idle", ""))
		}
		if issue.Fields.Priority != nil && strings.TrimSpace(issue.Fields.Priority.Name) != "" {
			badges = append(badges, sdk.MakeBadge(strings.TrimSpace(issue.Fields.Priority.Name), priorityTone(issue.Fields.Priority), ""))
		}
		if b := dueBadge(issue, now); b != nil {
			badges = append(badges, b)
		}
		summary := strings.TrimSpace(issue.Fields.Summary)
		if summary == "" {
			summary = issue.Key
		}
		card := map[string]any{
			"id":        issue.Key,
			"key":       issue.Key,
			"title":     summary,
			"openArgs":  map[string]any{"issueKey": issue.Key},
			"relations": issueRelations(p.ctx, issue),
		}
		if assignee := userDisplay(issue.Fields.Assignee); assignee != "" {
			card["assignee"] = assignee
		}
		if len(badges) > 0 {
			card["badges"] = badges
		}
		if u := buildIssueURL(baseURL, issue.Key); u != "" {
			card["url"] = u
		}
		cardsByCol[idx] = append(cardsByCol[idx], card)
		cardCount++
	}

	columns := make([]map[string]any, len(statuses))
	for i, st := range statuses {
		name := strings.TrimSpace(st.Name)
		if name == "" {
			name = st.ID
		}
		columns[i] = map[string]any{
			"id":    st.ID,
			"title": name,
			"tone":  statusTone(&st),
			"cards": cardsByCol[i],
		}
	}

	title := "Jira Board"
	if len(projects) == 1 {
		title = projects[0] + " Board"
	} else if len(projects) > 1 {
		title = strings.Join(projects, ", ") + " Board"
	}
	// The search stops at maxSearchTotal issues, newest updates first; the
	// title says so, as the board has no other place for a note.
	capped := len(issues) >= maxSearchTotal
	if capped {
		title += fmt.Sprintf(" (first %d shown)", maxSearchTotal)
	}
	if stale {
		title += " (stale)"
	}

	payload := map[string]any{
		"title": title,
		"move": map[string]any{
			"tool":      "move_issue",
			"cardArg":   "issueKey",
			"columnArg": "statusId",
		},
		"filter":  applied.Block(p.peopleLabel(issues)),
		"columns": columns,
	}
	if !fetchedAt.IsZero() {
		payload["updatedAt"] = fetchedAt.UTC().Format(time.RFC3339)
	}
	summary := fmt.Sprintf("%d issues across %d columns", cardCount, len(columns))
	if capped {
		summary += fmt.Sprintf(" (first %d shown)", maxSearchTotal)
	}
	if stale {
		summary += " (stale; rate limited)"
	}
	return sdk.StructuredResult(summary, payload), nil
}

func (p *jiraPlugin) viewChip(ctx context.Context, _ json.RawMessage) (*sdk.CallResult, error) {
	baseURL, email, err := p.requireConfig()
	if err != nil {
		return nil, err
	}
	issues, _, stale, err := p.loadMyIssues(ctx, baseURL, email, false)
	if err != nil {
		return nil, err
	}
	selected := sdk.StringSliceSetting(p.ctx.Settings, "chipStatuses")
	selectedIDs := make(map[string]bool, len(selected))
	selectedNames := make(map[string]bool, len(selected))
	for _, s := range selected {
		selectedIDs[s] = true
		selectedNames[strings.ToLower(s)] = true
	}

	now := p.now()
	total := 0
	overdue := 0
	for _, issue := range issues {
		st := issue.Fields.Status
		if len(selected) > 0 {
			if st == nil || (!selectedIDs[st.ID] && !selectedNames[strings.ToLower(strings.TrimSpace(st.Name))]) {
				continue
			}
		} else if isDoneStatus(st) {
			continue
		}
		total++
		if isIssueOverdue(issue, now) {
			overdue++
		}
	}
	summary, data := sdk.BuildTaskChip("task", total, overdue, "board", stale)
	return sdk.StructuredResult(summary, data), nil
}

func (p *jiraPlugin) fallbackIssueCard(issueKey string) (*cachedIssueCard, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cc, ok := p.lastIssueCards[issueKey]; ok && cc.issue != nil {
		return cc, true
	}
	var found *cachedIssueCard
	for _, snap := range p.lastIssues {
		if found != nil && !snap.fetchedAt.After(found.at) {
			continue
		}
		for i := range snap.issues {
			if strings.EqualFold(snap.issues[i].Key, issueKey) {
				cp := snap.issues[i]
				found = &cachedIssueCard{issue: &cp, at: snap.fetchedAt}
				break
			}
		}
	}
	return found, found != nil
}

func (p *jiraPlugin) viewIssue(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		IssueKey string `json:"issueKey"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	issueKey, err := validateIssueKey(args.IssueKey)
	if err != nil {
		return nil, err
	}
	baseURL, email, err := p.requireConfig()
	if err != nil {
		return nil, err
	}

	stale := false
	issue, err := p.jira.GetIssue(ctx, baseURL, email, issueKey)
	if err != nil {
		if _, rl := sdk.IsRateLimited(err); rl {
			if fb, ok := p.fallbackIssueCard(issueKey); ok {
				issue = fb.issue
				stale = true
			} else {
				return nil, err
			}
		} else {
			return nil, err
		}
	}

	transitions, trErr := p.jira.GetTransitions(ctx, baseURL, email, issueKey, false)
	if trErr != nil {
		if _, rl := sdk.IsRateLimited(trErr); rl {
			stale = true
			if fb, ok := p.fallbackIssueCard(issueKey); ok {
				transitions = fb.transitions
			}
		} else {
			return nil, trErr
		}
	}
	if !stale {
		p.mu.Lock()
		p.lastIssueCards[issueKey] = &cachedIssueCard{
			issue:       issue,
			transitions: slices.Clone(transitions),
			at:          p.now(),
		}
		p.mu.Unlock()
	}

	now := p.now()
	badges := make([]map[string]any, 0, 5)
	tone := statusTone(issue.Fields.Status)
	if issue.Fields.IssueType != nil && strings.TrimSpace(issue.Fields.IssueType.Name) != "" {
		badges = append(badges, sdk.MakeBadge(strings.TrimSpace(issue.Fields.IssueType.Name), "idle", ""))
	}
	if issue.Fields.Priority != nil && strings.TrimSpace(issue.Fields.Priority.Name) != "" {
		pt := priorityTone(issue.Fields.Priority)
		badges = append(badges, sdk.MakeBadge(strings.TrimSpace(issue.Fields.Priority.Name), pt, ""))
		if pt == "bad" {
			tone = "bad"
		}
	}
	if b := dueBadge(*issue, now); b != nil {
		badges = append(badges, b)
		if b["tone"] == "bad" {
			tone = "bad"
		}
	}
	if stale {
		badges = append(badges, sdk.MakeBadge("stale", "warn", ""))
		tone = sdk.WorseTone(tone, "warn")
	}

	fields := make([]map[string]any, 0, 7)
	if issue.Fields.IssueType != nil && strings.TrimSpace(issue.Fields.IssueType.Name) != "" {
		fields = append(fields, map[string]any{"label": "Type", "value": strings.TrimSpace(issue.Fields.IssueType.Name)})
	}
	if issue.Fields.Priority != nil && strings.TrimSpace(issue.Fields.Priority.Name) != "" {
		fields = append(fields, map[string]any{"label": "Priority", "value": strings.TrimSpace(issue.Fields.Priority.Name), "tone": priorityTone(issue.Fields.Priority)})
	}
	statusName := ""
	if issue.Fields.Status != nil {
		statusName = strings.TrimSpace(issue.Fields.Status.Name)
		if statusName != "" {
			fields = append(fields, map[string]any{"label": "Status", "value": statusName, "tone": statusTone(issue.Fields.Status)})
		}
	}
	if assignee := userDisplay(issue.Fields.Assignee); assignee != "" {
		fields = append(fields, map[string]any{"label": "Assignee", "value": assignee})
	}
	if reporter := userDisplay(issue.Fields.Reporter); reporter != "" {
		fields = append(fields, map[string]any{"label": "Reporter", "value": reporter})
	}
	if due := strings.TrimSpace(issue.Fields.DueDate); due != "" {
		entry := map[string]any{"label": "Due date", "value": due}
		if isIssueOverdue(*issue, now) {
			entry["tone"] = "bad"
		}
		fields = append(fields, entry)
	}
	if len(issue.Fields.Labels) > 0 {
		fields = append(fields, map[string]any{"label": "Labels", "value": strings.Join(issue.Fields.Labels, ", ")})
	}

	markdown := adfToMarkdown(issue.Fields.Description)
	links := []map[string]any{}
	if u := buildIssueURL(baseURL, issue.Key); u != "" {
		links = append(links, map[string]any{"title": "Open in Jira", "url": u})
	}

	threads := buildCommentThreads(issue.Key, issue.Fields.Comment)
	actions := make([]map[string]any, 0, len(transitions)+1)
	for _, tr := range transitions {
		label := strings.TrimSpace(tr.Name)
		if label == "" {
			label = tr.To.Name
		}
		if label == "" {
			label = "Transition " + tr.ID
		}
		actions = append(actions, map[string]any{
			"tool":  "move_issue",
			"title": label,
			"group": "lifecycle",
			"args": map[string]any{
				"issueKey":     issue.Key,
				"transitionId": tr.ID,
			},
		})
	}
	actions = append(actions, map[string]any{
		"tool":  "comment_issue",
		"title": "Comment",
		"group": "conversation",
		"args":  map[string]any{"issueKey": issue.Key},
	})

	summaryText := strings.TrimSpace(issue.Fields.Summary)
	if summaryText == "" {
		summaryText = issue.Key
	}
	title := issue.Key + " · " + summaryText
	subtitle := statusName
	if stale {
		if subtitle != "" {
			subtitle += " · stale"
		} else {
			subtitle = "stale"
		}
	}
	card := map[string]any{
		"id":        issue.Key,
		"title":     title,
		"subtitle":  subtitle,
		"tone":      tone,
		"badges":    badges,
		"fields":    fields,
		"markdown":  markdown,
		"links":     links,
		"relations": issueRelations(p.ctx, *issue),
		"actions":   actions,
		"threads":   threads,
	}
	summary := title
	if stale {
		summary += " (stale; rate limited)"
	}
	return sdk.StructuredResult(summary, card), nil
}

func buildCommentThreads(issueKey string, list *jiraCommentList) []map[string]any {
	if list == nil || len(list.Comments) == 0 {
		return []map[string]any{}
	}
	sorted := slices.Clone(list.Comments)
	slices.SortFunc(sorted, func(a, b jiraComment) int {
		if c := strings.Compare(a.Created, b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	authorOf := func(c jiraComment) string {
		if name := userDisplay(c.Author); name != "" {
			return name
		}
		return "user"
	}
	timeOf := func(c jiraComment) string {
		if ts := strings.TrimSpace(c.Created); ts != "" {
			return ts
		}
		if ts := strings.TrimSpace(c.Updated); ts != "" {
			return ts
		}
		return time.Unix(0, 0).UTC().Format(time.RFC3339)
	}
	root := sorted[0]
	replies := make([]map[string]any, 0, len(sorted)-1)
	for _, c := range sorted[1:] {
		replies = append(replies, map[string]any{
			"id":     c.ID,
			"author": authorOf(c),
			"at":     timeOf(c),
			"body":   adfToMarkdown(c.Body),
		})
	}
	return []map[string]any{
		{
			"id":      "comments-" + issueKey,
			"author":  authorOf(root),
			"at":      timeOf(root),
			"body":    adfToMarkdown(root.Body),
			"replies": replies,
		},
	}
}
