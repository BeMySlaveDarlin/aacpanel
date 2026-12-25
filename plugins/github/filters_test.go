package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aacpanel/internal/plugin"
	"aacpanel/plugins/sdk"
)

type fakePR struct {
	repo      string
	number    int
	title     string
	author    string
	reviewers []string
	assignees []string
	labels    []string
	milestone string
	head      string
	base      string
	draft     bool
	rollup    string
}

type fakeRun struct {
	id         int64
	branch     string
	actor      string
	status     string
	conclusion string
	event      string
}

type fakeGQLCall struct {
	query string
	vars  map[string]any
}

// filterFakeGitHub answers the GraphQL snapshot and the REST lists behind
// filters. Its search evaluates every qualifier the plugin sends and fails
// the test on one it does not know, on a repeated qualifier GitHub does not
// document, and on a query over 256 characters.
type filterFakeGitHub struct {
	t      *testing.T
	srv    *httptest.Server
	viewer string
	prs    []fakePR
	runs   map[string][]fakeRun
	refs   map[string]map[string][]string

	mu   sync.Mutex
	gql  []fakeGQLCall
	rest []string
}

var (
	fakeSearchAlias = regexp.MustCompile(`(\w+): search\(type: ISSUE, first: 50, query: \$(\w+)\)`)
	fakeRepoAlias   = regexp.MustCompile(`(r\d+): repository\(owner: \$(o\d+), name: \$(n\d+)\)`)
)

func basePRFixtures() []fakePR {
	return []fakePR{
		{repo: "acme/alpha", number: 1, title: "OAuth retry backoff", author: "dev", reviewers: []string{"carol"}, labels: []string{"bug"}, milestone: "Q1 sprint", head: "feat/x", base: "main", rollup: "FAILURE"},
		{repo: "acme/beta", number: 2, title: "Webhook retry", author: "alice", reviewers: []string{"dev"}, assignees: []string{"dev"}, labels: []string{"bug", "wip"}, head: "feat/x-2", base: "main", rollup: "SUCCESS"},
		{repo: "acme/alpha", number: 3, title: "Docs typo", author: "bob", assignees: []string{"bob"}, head: "docs/typo", base: "develop", draft: true, rollup: "PENDING"},
		{repo: "acme/alpha", number: 4, title: "Refactor auth", author: "carol", reviewers: []string{"alice"}, labels: []string{"good first issue", "bug"}, milestone: "Q1 sprint", head: "feat/x", base: "main", rollup: "FAILURE"},
		{repo: "acme/beta", number: 5, title: "Bump deps", author: "alice", reviewers: []string{"bob"}, head: "deps", base: "main", rollup: "SUCCESS"},
		{repo: "other/repo", number: 6, title: "Elsewhere", author: "dev", head: "x", base: "main"},
	}
}

func newFilterFakeGitHub(t *testing.T, prs []fakePR) *filterFakeGitHub {
	t.Helper()
	f := &filterFakeGitHub{
		t:      t,
		viewer: "dev",
		prs:    prs,
		runs: map[string][]fakeRun{
			"acme/alpha": {
				{id: 101, branch: "feat/x", actor: "dev", status: "completed", conclusion: "failure", event: "pull_request"},
				{id: 102, branch: "main", actor: "bob", status: "completed", conclusion: "success", event: "push"},
				{id: 103, branch: "feat/x", actor: "bob", status: "in_progress", event: "pull_request"},
			},
			"acme/beta": {
				{id: 201, branch: "feat/x-2", actor: "alice", status: "completed", conclusion: "success", event: "pull_request"},
				{id: 202, branch: "main", actor: "dev", status: "completed", conclusion: "failure", event: "push"},
				{id: 203, branch: "deps", actor: "alice", status: "queued", event: "push"},
			},
		},
		refs: map[string]map[string][]string{
			"acme/alpha": {"assignees": {"dev", "bob", "carol"}, "labels": {"bug", "good first issue"}, "milestones": {"Q1 sprint"}, "branches": {"main", "feat/x"}},
			"acme/beta":  {"assignees": {"dev", "alice"}, "labels": {"bug", "wip"}, "milestones": {}, "branches": {"main", "feat/x-2"}},
		},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *filterFakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer test-token" {
		http.Error(w, `{"message":"bad credentials"}`, http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPost && r.URL.Path == "/graphql" {
		f.serveGraphQL(w, r)
		return
	}
	f.mu.Lock()
	f.rest = append(f.rest, r.URL.Path+"?"+r.URL.RawQuery)
	f.mu.Unlock()
	if r.URL.Path == "/user" {
		_ = json.NewEncoder(w).Encode(map[string]any{"login": f.viewer})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/repos/"), "/")
	if len(parts) < 3 {
		http.NotFound(w, r)
		return
	}
	repo := parts[0] + "/" + parts[1]
	switch kind := strings.Join(parts[2:], "/"); kind {
	case "actions/runs":
		f.serveRuns(w, r, repo)
	case "assignees", "labels", "milestones", "branches":
		if kind == "milestones" && r.URL.Query().Get("state") != "open" {
			f.t.Errorf("milestones asked without state=open: %s", r.URL.RawQuery)
		}
		key := map[string]string{"assignees": "login", "labels": "name", "milestones": "title", "branches": "name"}[kind]
		out := []map[string]any{}
		for _, name := range f.refs[repo][kind] {
			out = append(out, map[string]any{key: name})
		}
		_ = json.NewEncoder(w).Encode(out)
	default:
		http.NotFound(w, r)
	}
}

func (f *filterFakeGitHub) serveRuns(w http.ResponseWriter, r *http.Request, repo string) {
	q := r.URL.Query()
	out := []map[string]any{}
	for _, run := range f.runs[repo] {
		if b := q.Get("branch"); b != "" && run.branch != b {
			continue
		}
		if a := q.Get("actor"); a != "" && run.actor != a {
			continue
		}
		if s := q.Get("status"); s != "" && run.status != s && run.conclusion != s {
			continue
		}
		if e := q.Get("event"); e != "" && run.event != e {
			continue
		}
		out = append(out, map[string]any{
			"id": run.id, "name": "CI", "display_title": fmt.Sprintf("run %d", run.id),
			"head_branch": run.branch, "head_sha": "abcdef1234", "status": run.status, "conclusion": run.conclusion,
			"event": run.event, "updated_at": fmt.Sprintf("2026-12-19T10:%02d:00Z", run.id%60), "actor": map[string]any{"login": run.actor},
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": out})
}

func (f *filterFakeGitHub) serveGraphQL(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		f.t.Errorf("bad GraphQL body: %v", err)
	}
	f.mu.Lock()
	f.gql = append(f.gql, fakeGQLCall{query: req.Query, vars: req.Variables})
	f.mu.Unlock()
	withFields := strings.Contains(req.Query, "assignees(first: 10)")
	data := map[string]any{"viewer": map[string]any{"login": f.viewer}}
	for _, m := range fakeSearchAlias.FindAllStringSubmatch(req.Query, -1) {
		q, _ := req.Variables[m[2]].(string)
		nodes := []map[string]any{}
		for _, pr := range f.search(q) {
			nodes = append(nodes, fakePRNode(pr, withFields))
		}
		data[m[1]] = map[string]any{"nodes": nodes}
	}
	for _, m := range fakeRepoAlias.FindAllStringSubmatch(req.Query, -1) {
		data[m[1]] = map[string]any{
			"nameWithOwner":    fmt.Sprintf("%v/%v", req.Variables[m[2]], req.Variables[m[3]]),
			"defaultBranchRef": map[string]any{"name": "main", "target": map[string]any{"committedDate": "2026-12-19T09:00:00Z"}},
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func fakePRNode(pr fakePR, withFields bool) map[string]any {
	users := func(logins []string, wrap string) []map[string]any {
		out := []map[string]any{}
		for _, l := range logins {
			if wrap != "" {
				out = append(out, map[string]any{wrap: map[string]any{"login": l}})
			} else {
				out = append(out, map[string]any{"login": l})
			}
		}
		return out
	}
	node := map[string]any{
		"number": pr.number, "title": pr.title, "isDraft": pr.draft,
		"url":       fmt.Sprintf("https://github.com/%s/pull/%d", pr.repo, pr.number),
		"updatedAt": fmt.Sprintf("2026-12-19T10:%02d:00Z", pr.number), "headRefName": pr.head, "baseRefName": pr.base,
		"author": map[string]any{"login": pr.author}, "repository": map[string]any{"nameWithOwner": pr.repo},
		"reviewRequests": map[string]any{"nodes": users(pr.reviewers, "requestedReviewer")},
	}
	if pr.rollup != "" {
		node["commits"] = map[string]any{"nodes": []map[string]any{{"commit": map[string]any{
			"committedDate":     "2026-12-19T10:00:00Z",
			"statusCheckRollup": map[string]any{"state": pr.rollup, "contexts": map[string]any{"nodes": []any{}}},
		}}}}
	}
	if withFields {
		labels := []map[string]any{}
		for _, l := range pr.labels {
			labels = append(labels, map[string]any{"name": l})
		}
		node["assignees"] = map[string]any{"nodes": users(pr.assignees, "")}
		node["labels"] = map[string]any{"nodes": labels}
		if pr.milestone != "" {
			node["milestone"] = map[string]any{"title": pr.milestone}
		}
	}
	return node
}

// splitSearch splits a search into terms, keeping quoted parts whole.
func splitSearch(q string) []string {
	var out []string
	var cur strings.Builder
	quoted := false
	for _, r := range q {
		switch {
		case r == '"':
			quoted = !quoted
			cur.WriteRune(r)
		case r == ' ' && !quoted:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func (f *filterFakeGitHub) search(q string) []fakePR {
	if len(q) > maxSearchLen {
		f.t.Errorf("search of %d characters is over GitHub's limit: %q", len(q), q)
	}
	ciOf := map[string]string{"SUCCESS": "success", "FAILURE": "failure", "PENDING": "pending"}
	repos := map[string]bool{}
	seen := map[string]bool{}
	var words []string
	inTitle := false
	var conds []func(fakePR) bool
	for _, term := range splitSearch(q) {
		neg := strings.HasPrefix(term, "-")
		body := strings.TrimPrefix(term, "-")
		name, value, isQual := strings.Cut(body, ":")
		if !isQual || strings.HasPrefix(body, `"`) {
			words = append(words, strings.ToLower(strings.Trim(body, `"`)))
			continue
		}
		value = strings.Trim(value, `"`)
		if value == "@me" {
			value = f.viewer
		}
		if !neg && name != "label" && name != "repo" && name != "is" {
			key := name
			if name == "no" {
				key += ":" + value
			}
			if seen[key] {
				f.t.Errorf("qualifier %s repeated in %q", key, q)
			}
			seen[key] = true
		}
		var c func(fakePR) bool
		switch name {
		case "is":
			continue
		case "in":
			inTitle = value == "title"
			continue
		case "repo":
			repos[strings.ToLower(value)] = true
			continue
		case "author":
			c = func(pr fakePR) bool { return pr.author == value }
		case "review-requested":
			c = func(pr fakePR) bool { return slices.Contains(pr.reviewers, value) }
		case "assignee":
			c = func(pr fakePR) bool { return slices.Contains(pr.assignees, value) }
		case "label":
			c = func(pr fakePR) bool { return slices.Contains(pr.labels, value) }
		case "milestone":
			c = func(pr fakePR) bool { return pr.milestone == value }
		case "head":
			c = func(pr fakePR) bool { return strings.HasPrefix(pr.head, value) }
		case "base":
			c = func(pr fakePR) bool { return pr.base == value }
		case "draft":
			c = func(pr fakePR) bool { return pr.draft == (value == "true") }
		case "status":
			c = func(pr fakePR) bool { return ciOf[pr.rollup] == value }
		case "no":
			if neg {
				f.t.Errorf("no: cannot be negated: %q", q)
			}
			c = map[string]func(fakePR) bool{
				"assignee":  func(pr fakePR) bool { return len(pr.assignees) == 0 },
				"label":     func(pr fakePR) bool { return len(pr.labels) == 0 },
				"milestone": func(pr fakePR) bool { return pr.milestone == "" },
			}[value]
		}
		if c == nil {
			f.t.Errorf("unknown search term %q in %q", term, q)
			return nil
		}
		if neg {
			inner := c
			c = func(pr fakePR) bool { return !inner(pr) }
		}
		conds = append(conds, c)
	}
	if len(words) > 0 && !inTitle {
		f.t.Errorf("text searched outside titles: %q", q)
	}
	var out []fakePR
	for _, pr := range f.prs {
		if len(repos) > 0 && !repos[strings.ToLower(pr.repo)] {
			continue
		}
		ok := !slices.ContainsFunc(conds, func(c func(fakePR) bool) bool { return !c(pr) })
		for _, w := range words {
			ok = ok && strings.Contains(strings.ToLower(pr.title), w)
		}
		if ok {
			out = append(out, pr)
		}
	}
	return out
}

func (f *filterFakeGitHub) calls() (gql []fakeGQLCall, rest []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.gql), slices.Clone(f.rest)
}

func (f *filterFakeGitHub) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gql, f.rest = nil, nil
}

func newFilterTestApp(t *testing.T, apiURL string, settings map[string]any) *githubPlugin {
	t.Helper()
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvStateDir, t.TempDir())
	t.Setenv(sdk.EnvSecretsDir, secretsDir)
	t.Setenv(envAPIBase, apiURL)
	return newGitHubPlugin(&sdk.ContourContext{Settings: settings}, newGHClient())
}

func twoRepos() map[string]any {
	return map[string]any{"repos": []any{"acme/alpha", "acme/beta"}}
}

type filterListResp struct {
	Title  string           `json:"title"`
	Filter *sdk.FilterBlock `json:"filter"`
	Items  []struct {
		ID    string `json:"id"`
		Group string `json:"group"`
	} `json:"items"`
}

func (r filterListResp) ids() []string {
	out := make([]string, len(r.Items))
	for i, it := range r.Items {
		out[i] = it.ID
	}
	return out
}

func (r filterListResp) active() []string {
	var out []string
	for _, s := range r.Filter.Saved {
		if s.Active {
			out = append(out, s.ID)
		}
	}
	return out
}

func tok(field, op, value string) sdk.FilterToken {
	return sdk.FilterToken{Field: field, Op: op, Value: value}
}

func callList(t *testing.T, view func(context.Context, json.RawMessage) (*sdk.CallResult, error), args map[string]any, m *plugin.Manifest) filterListResp {
	t.Helper()
	var raw json.RawMessage
	if args != nil {
		raw, _ = json.Marshal(args)
	}
	res, err := view(context.Background(), raw)
	if err != nil {
		t.Fatalf("view(%v): %v", args, err)
	}
	payload, _ := json.Marshal(res.Structured)
	if m != nil {
		if err := plugin.ValidateViewForManifest(m, plugin.KindList, payload); err != nil {
			t.Fatalf("list with filter block fails validation: %v\n%s", err, payload)
		}
	}
	var out filterListResp
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func filterArg(text string, tokens ...sdk.FilterToken) map[string]any {
	return map[string]any{"filter": sdk.FilterArg{Tokens: tokens, Text: text}}
}

func loadTestManifest(t *testing.T) *plugin.Manifest {
	t.Helper()
	m, err := plugin.LoadManifest(copyPluginDir(t, sharedServerBin(t)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func searchVars(t *testing.T, call fakeGQLCall) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range fakeSearchAlias.FindAllStringSubmatch(call.query, -1) {
		q, _ := call.vars[m[2]].(string)
		out[m[1]] = q
	}
	return out
}

func TestGitHubFilterMineKeepsTheChipRequest(t *testing.T) {
	fake := newFilterFakeGitHub(t, basePRFixtures())
	app := newFilterTestApp(t, fake.srv.URL, twoRepos())
	m := loadTestManifest(t)

	mine := callList(t, app.viewPRs, nil, m)
	gql, rest := fake.calls()
	if len(gql) != 1 || len(rest) != 0 {
		t.Fatalf("cold Mine sent %d GraphQL and %v REST requests, want 1 and none", len(gql), rest)
	}
	want := map[string]string{
		"mine":   "is:pr is:open author:@me repo:acme/alpha repo:acme/beta",
		"review": "is:pr is:open review-requested:@me repo:acme/alpha repo:acme/beta",
	}
	if got := searchVars(t, gql[0]); !sameMap(got, want) {
		t.Fatalf("Mine searches = %v, want the chip's %v", got, want)
	}
	if strings.Contains(gql[0].query, "assignees(") {
		t.Fatal("Mine must not ask for the fields only filter tokens read")
	}
	if strings.Contains(gql[0].query, "contexts(last:") || strings.Contains(gql[0].query, "defaultBranchRef") {
		t.Fatalf("cold Mine PRs must omit contexts and defaultBranchRef:\n%s", gql[0].query)
	}
	if !strings.Contains(gql[0].query, "statusCheckRollup") || !strings.Contains(gql[0].query, "r0:") || !strings.Contains(gql[0].query, "r1:") {
		t.Fatalf("cold Mine PRs must keep statusCheckRollup and repo aliases:\n%s", gql[0].query)
	}
	if !slices.Equal(mine.ids(), []string{"acme/beta#2", "acme/alpha#1"}) || !slices.Equal(mine.active(), []string{builtinMine}) {
		t.Fatalf("Mine rows %v active %v", mine.ids(), mine.active())
	}
	var saved []string
	for _, s := range mine.Filter.Saved {
		saved = append(saved, s.ID)
	}
	if !slices.Equal(saved, []string{builtinMine, builtinAuthored, builtinReview}) {
		t.Fatalf("built-ins = %v", saved)
	}

	fake.reset()
	if _, err := app.viewChip(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if gql, rest := fake.calls(); len(gql) != 1 || len(rest) != 0 {
		t.Fatalf("chip after cold PRs sent %d GraphQL and %v REST requests, want 1 upgrade", len(gql), rest)
	} else if !strings.Contains(gql[0].query, "contexts(last:") || !strings.Contains(gql[0].query, "defaultBranchRef") {
		t.Fatalf("chip upgrade must request contexts and defaultBranchRef:\n%s", gql[0].query)
	}
	fake.reset()
	_ = callList(t, app.viewPRs, nil, m)
	if _, err := app.viewChip(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if gql, rest := fake.calls(); len(gql)+len(rest) != 0 {
		t.Fatalf("warm PRs and chip after upgrade sent %d GraphQL and %v REST requests, want 0", len(gql), rest)
	}

	// chip -> prs -> runs shares a single GraphQL request.
	seqApp := newFilterTestApp(t, fake.srv.URL, twoRepos())
	fake.reset()
	if _, err := seqApp.viewChip(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	_ = callList(t, seqApp.viewPRs, nil, m)
	_ = callList(t, seqApp.viewRuns, nil, m)
	if gql, rest := fake.calls(); len(gql) != 1 || len(rest) != 2 {
		t.Fatalf("chip -> prs -> runs sent %d GraphQL and %d REST requests (%v), want 1 and 2", len(gql), len(rest), rest)
	}

	fake.reset()
	authored := callList(t, app.viewPRs, map[string]any{"filter": map[string]any{"saved": builtinAuthored}}, m)
	gql, _ = fake.calls()
	if len(gql) != 1 || !sameMap(searchVars(t, gql[0]), map[string]string{"search": "is:pr is:open author:@me repo:acme/alpha repo:acme/beta"}) {
		t.Fatalf("Authored searches = %v", searchVars(t, gql[0]))
	}
	if !slices.Equal(authored.ids(), []string{"acme/alpha#1"}) || !slices.Equal(authored.active(), []string{builtinAuthored}) {
		t.Fatalf("Authored rows %v active %v", authored.ids(), authored.active())
	}

	// Back and forth within the cache's life costs nothing.
	fake.reset()
	_ = callList(t, app.viewPRs, map[string]any{"filter": map[string]any{"saved": builtinMine}}, nil)
	_ = callList(t, app.viewPRs, map[string]any{"filter": map[string]any{"saved": builtinAuthored}}, nil)
	if gql, rest := fake.calls(); len(gql)+len(rest) != 0 {
		t.Fatalf("switching filters within the TTL sent %d GraphQL and %v REST requests", len(gql), rest)
	}

	// The base without tokens: every open pull request of the repositories,
	// the ones not involving the viewer last.
	base := callList(t, app.viewPRs, filterArg(""), m)
	if !slices.Equal(base.ids(), []string{"acme/beta#2", "acme/alpha#1", "acme/beta#5", "acme/alpha#4", "acme/alpha#3"}) {
		t.Fatalf("base rows = %v", base.ids())
	}
	groups := map[string]string{}
	for _, it := range base.Items {
		groups[it.ID] = it.Group
	}
	if groups["acme/alpha#1"] != groupMine || groups["acme/beta#2"] != groupReview || groups["acme/alpha#4"] != groupOther {
		t.Fatalf("base groups = %v", groups)
	}
}

func sameMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestGitHubFilterTokensToSearch(t *testing.T) {
	fake := newFilterFakeGitHub(t, basePRFixtures())
	app := newFilterTestApp(t, fake.srv.URL, twoRepos())
	m := loadTestManifest(t)
	repos := " repo:acme/alpha repo:acme/beta"

	one := func(t *testing.T, args map[string]any) (filterListResp, map[string]string) {
		t.Helper()
		fake.reset()
		res := callList(t, app.viewPRs, args, m)
		gql, _ := fake.calls()
		if len(gql) != 1 {
			t.Fatalf("filter sent %d GraphQL requests, want 1", len(gql))
		}
		return res, searchVars(t, gql[0])
	}

	t.Run("qualifiers", func(t *testing.T) {
		res, q := one(t, filterArg("auth",
			tok(fieldAuthor, "!=", sdk.FilterMe), tok(fieldReviewer, "=", "alice"),
			tok(fieldLabel, "=", "bug"), tok(fieldLabel, "!=", "wip"), tok(fieldMilestone, "=", "Q1 sprint"),
			tok(fieldBranch, "=", "feat/x"), tok(fieldTarget, "=", "main"), tok(fieldCI, "=", "failure"), tok(fieldDraft, "=", "no")))
		want := `is:pr is:open -author:@me review-requested:alice label:bug -label:wip milestone:"Q1 sprint" head:feat/x base:main status:failure draft:false` + repos + ` "auth" in:title`
		if q["search"] != want || len(q) != 1 {
			t.Fatalf("search = %v\nwant %q", q, want)
		}
		if !slices.Equal(res.ids(), []string{"acme/alpha#4"}) {
			t.Fatalf("rows = %v", res.ids())
		}
		var chips []string
		for _, c := range res.Filter.Tokens {
			chips = append(chips, c.Field+c.Op+c.Label)
		}
		if !slices.Contains(chips, "author!=me") || !slices.Contains(chips, "ci=Failing") {
			t.Fatalf("chips = %v", chips)
		}
	})

	t.Run("none goes as no:", func(t *testing.T) {
		res, q := one(t, filterArg("", tok(fieldAssignee, "=", sdk.FilterNone), tok(fieldLabel, "=", sdk.FilterNone), tok(fieldMilestone, "=", sdk.FilterNone)))
		if want := "is:pr is:open no:assignee no:label no:milestone" + repos; q["search"] != want {
			t.Fatalf("search = %q, want %q", q["search"], want)
		}
		if !slices.Equal(res.ids(), []string{"acme/beta#5"}) {
			t.Fatalf("rows = %v", res.ids())
		}
	})

	t.Run("what search cannot say is checked on the rows", func(t *testing.T) {
		res, q := one(t, filterArg("",
			tok(fieldAuthor, "=", "alice"), tok(fieldAuthor, "=", "bob"),
			tok(fieldReviewer, "=", sdk.FilterAny), tok(fieldBranch, "!=", "feat/x"), tok(fieldAssignee, "!=", sdk.FilterNone)))
		if want := "is:pr is:open" + repos; q["search"] != want {
			t.Fatalf("search = %q, want the base %q", q["search"], want)
		}
		if !slices.Equal(res.ids(), []string{"acme/beta#2"}) {
			t.Fatalf("rows = %v, want beta#2 only (alice or bob, a reviewer, an assignee, branch feat/x-2 is not feat/x)", res.ids())
		}
	})

	t.Run("involves is two searches per person merged", func(t *testing.T) {
		res, q := one(t, filterArg("", tok(fieldInvolves, "=", sdk.FilterMe), tok(fieldInvolves, "=", "alice")))
		want := map[string]string{
			"mine":    "is:pr is:open author:@me" + repos,
			"review":  "is:pr is:open review-requested:@me" + repos,
			"mine1":   "is:pr is:open author:alice" + repos,
			"review1": "is:pr is:open review-requested:alice" + repos,
		}
		if !sameMap(q, want) {
			t.Fatalf("searches = %v, want %v", q, want)
		}
		ids := res.ids()
		slices.Sort(ids)
		if !slices.Equal(ids, []string{"acme/alpha#1", "acme/alpha#4", "acme/beta#2", "acme/beta#5"}) {
			t.Fatalf("rows = %v (beta#2 is in two searches and must show once)", res.ids())
		}
	})

	t.Run("too long for search is checked on the first results", func(t *testing.T) {
		var labels []string
		var toks []sdk.FilterToken
		for i := range 12 {
			l := fmt.Sprintf("area-%02d-component", i)
			labels = append(labels, l)
			toks = append(toks, tok(fieldLabel, "=", l))
		}
		fake.prs = append(basePRFixtures(),
			fakePR{repo: "acme/alpha", number: 7, title: "Release prep", author: "bob", labels: labels, head: "rel", base: "main"},
			fakePR{repo: "acme/alpha", number: 8, title: "Release notes", author: "bob", labels: labels[:10], head: "rel2", base: "main"},
			fakePR{repo: "acme/alpha", number: 9, title: "Other thing", author: "bob", labels: labels, head: "rel3", base: "main"},
		)
		defer func() { fake.prs = basePRFixtures() }()
		res, q := one(t, filterArg("release", toks...))
		if len(q["search"]) > maxSearchLen || strings.Contains(q["search"], "release") {
			t.Fatalf("search = %q (%d)", q["search"], len(q["search"]))
		}
		if !slices.Equal(res.ids(), []string{"acme/alpha#7"}) || !strings.HasSuffix(res.Title, "(filtered within the first 50)") {
			t.Fatalf("rows = %v title %q", res.ids(), res.Title)
		}
	})

	t.Run("repo tokens narrow the repositories", func(t *testing.T) {
		_, q := one(t, filterArg("", tok(fieldRepo, "=", "acme/alpha")))
		if q["search"] != "is:pr is:open repo:acme/alpha" {
			t.Fatalf("search = %q", q["search"])
		}
		fake.reset()
		res := callList(t, app.viewPRs, filterArg("", tok(fieldRepo, "!=", "acme/alpha"), tok(fieldRepo, "!=", "acme/beta")), m)
		if gql, _ := fake.calls(); len(gql) != 0 || len(res.Items) != 0 {
			t.Fatalf("no repository left: %d requests, rows %v", len(gql), res.ids())
		}
	})

	t.Run("a filter it cannot apply fails the view", func(t *testing.T) {
		for _, bad := range []sdk.FilterToken{
			tok("column", "=", "x"), tok(fieldInvolves, "!=", sdk.FilterMe), tok(fieldDraft, "=", sdk.FilterMe), tok(fieldRepo, "=", sdk.FilterNone),
		} {
			raw, _ := json.Marshal(filterArg("", bad))
			if _, err := app.viewPRs(context.Background(), raw); !errors.Is(err, sdk.ErrBadFilter) {
				t.Fatalf("view_prs(%+v) = %v, want bad_filter", bad, err)
			}
		}
	})

	t.Run("saved filters", func(t *testing.T) {
		save := app.filters.SaveFilterTool(app.filterViewFor)
		raw, _ := json.Marshal(map[string]any{"view": prsViewID, "name": "Bugs", "tokens": []sdk.FilterToken{tok(fieldLabel, "=", "bug")}})
		res, err := save.Call(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		var saved struct {
			FilterID string `json:"filterId"`
		}
		b, _ := json.Marshal(res.Structured)
		_ = json.Unmarshal(b, &saved)
		got := callList(t, app.viewPRs, nil, m)
		if !slices.Equal(got.active(), []string{saved.FilterID}) || !slices.Equal(got.ids(), []string{"acme/beta#2", "acme/alpha#1", "acme/alpha#4"}) {
			t.Fatalf("saved filter: active %v rows %v", got.active(), got.ids())
		}
		del := app.filters.DeleteFilterTool(app.filterViewFor)
		raw, _ = json.Marshal(map[string]any{"view": prsViewID, "id": saved.FilterID})
		if _, err := del.Call(context.Background(), raw); err != nil {
			t.Fatal(err)
		}
		if got := callList(t, app.viewPRs, nil, m); !slices.Equal(got.active(), []string{builtinMine}) {
			t.Fatalf("deleting the active filter must open Mine, got %v", got.active())
		}
		raw, _ = json.Marshal(map[string]any{"view": "pr", "name": "x"})
		if _, err := save.Call(context.Background(), raw); !errors.Is(err, sdk.ErrBadFilter) {
			t.Fatalf("saving a filter of the card view = %v, want bad_filter", err)
		}
	})
}

func TestGitHubFilterWithoutRepositories(t *testing.T) {
	fake := newFilterFakeGitHub(t, basePRFixtures())
	app := newFilterTestApp(t, fake.srv.URL, nil)
	m := loadTestManifest(t)

	res := callList(t, app.viewPRs, filterArg("", tok(fieldLabel, "=", "bug")), m)
	gql, _ := fake.calls()
	want := map[string]string{"mine": "is:pr is:open author:@me label:bug", "review": "is:pr is:open review-requested:@me label:bug"}
	if len(gql) != 1 || !sameMap(searchVars(t, gql[0]), want) {
		t.Fatalf("searches = %v, want the viewer's own %v", searchVars(t, gql[0]), want)
	}
	if !slices.Equal(res.ids(), []string{"acme/beta#2", "acme/alpha#1"}) || res.Filter == nil {
		t.Fatalf("rows = %v, filter block %v", res.ids(), res.Filter != nil)
	}
}

func TestGitHubRunFilters(t *testing.T) {
	fake := newFilterFakeGitHub(t, basePRFixtures())
	app := newFilterTestApp(t, fake.srv.URL, twoRepos())
	m := loadTestManifest(t)
	runsOf := func(rest []string) []string {
		var out []string
		for _, r := range rest {
			if strings.Contains(r, "/actions/runs?") {
				out = append(out, r)
			}
		}
		slices.Sort(out)
		return out
	}

	// Mine reads the chip's snapshot and the plain latest runs.
	if _, err := app.viewChip(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	fake.reset()
	mine := callList(t, app.viewRuns, nil, m)
	gql, rest := fake.calls()
	if len(gql) != 0 || !slices.Equal(runsOf(rest), []string{"/repos/acme/alpha/actions/runs?per_page=10", "/repos/acme/beta/actions/runs?per_page=10"}) || len(rest) != 2 {
		t.Fatalf("Mine runs: %d GraphQL, REST %v", len(gql), rest)
	}
	if !slices.Equal(mine.ids(), []string{"acme/alpha#103", "acme/alpha#101", "acme/beta#202"}) || !slices.Equal(mine.active(), []string{builtinMine}) {
		t.Fatalf("Mine runs = %v active %v", mine.ids(), mine.active())
	}

	fake.reset()
	res := callList(t, app.viewRuns, filterArg("", tok(fieldActor, "=", sdk.FilterMe), tok(fieldStatus, "=", "failure"), tok(fieldEvent, "=", "push"), tok(fieldBranch, "=", "main")), m)
	gql, rest = fake.calls()
	wantRest := []string{
		"/repos/acme/alpha/actions/runs?actor=dev&branch=main&event=push&per_page=10&status=failure",
		"/repos/acme/beta/actions/runs?actor=dev&branch=main&event=push&per_page=10&status=failure",
	}
	if len(gql) != 0 || !slices.Equal(runsOf(rest), wantRest) || len(rest) != 2 {
		t.Fatalf("tokens to REST: %d GraphQL, REST %v", len(gql), rest)
	}
	if !slices.Equal(res.ids(), []string{"acme/beta#202"}) {
		t.Fatalf("rows = %v", res.ids())
	}

	fake.reset()
	res = callList(t, app.viewRuns, filterArg("", tok(fieldStatus, "!=", "success"), tok(fieldStatus, "!=", "queued")), m)
	// "!=" stays out of the request, so the plain lists Mine read serve it.
	gql, rest = fake.calls()
	if len(gql)+len(rest) != 0 {
		t.Fatalf("!= must reuse the plain run lists: %d GraphQL, REST %v", len(gql), rest)
	}
	if !slices.Equal(res.ids(), []string{"acme/alpha#103", "acme/alpha#101", "acme/beta#202"}) {
		t.Fatalf("rows = %v", res.ids())
	}

	fake.reset()
	res = callList(t, app.viewRuns, filterArg("", tok(fieldInvolves, "=", "alice")), m)
	gql, rest = fake.calls()
	if len(rest) != 0 {
		t.Fatalf("Involves alice reuses the plain run lists, got REST %v", rest)
	}
	if len(gql) != 1 || searchVars(t, gql[0])["mine"] != "is:pr is:open author:alice repo:acme/alpha repo:acme/beta" {
		t.Fatalf("Involves alice reads her pull requests: %d requests", len(gql))
	}
	if !slices.Equal(res.ids(), []string{"acme/beta#203", "acme/beta#201"}) {
		t.Fatalf("alice's runs = %v", res.ids())
	}

	fake.reset()
	res = callList(t, app.viewRuns, map[string]any{"repo": "acme/alpha", "branch": "feat/x", "filter": sdk.FilterArg{Tokens: []sdk.FilterToken{tok(fieldBranch, "=", "main")}}}, m)
	_, rest = fake.calls()
	if !slices.Equal(runsOf(rest), []string{"/repos/acme/alpha/actions/runs?branch=feat%2Fx&per_page=10"}) || len(res.Items) != 0 {
		t.Fatalf("branch argument goes to the request and tokens still apply: REST %v rows %v", rest, res.ids())
	}
}

// A pull request card links the runs of its branch, whoever's pull request it
// is: with Mine active, the branch still lists its runs, Involves does not
// narrow them, and the other tokens do.
func TestGitHubRunsBranchArgumentListsEveryone(t *testing.T) {
	fake := newFilterFakeGitHub(t, basePRFixtures())
	app := newFilterTestApp(t, fake.srv.URL, twoRepos())
	m := loadTestManifest(t)

	res := callList(t, app.viewRuns, map[string]any{"repo": "acme/beta", "branch": "feat/x-2"}, m)
	gql, rest := fake.calls()
	if !slices.Equal(res.ids(), []string{"acme/beta#201"}) {
		t.Fatalf("runs of alice's branch under Mine = %v, want her run", res.ids())
	}
	if len(gql) != 0 || !slices.Equal(rest, []string{"/repos/acme/beta/actions/runs?branch=feat%2Fx-2&per_page=10"}) {
		t.Fatalf("a branch argument needs no pull requests: %d GraphQL, REST %v", len(gql), rest)
	}
	if !slices.Equal(res.active(), []string{builtinMine}) || len(res.Filter.Tokens) != 1 || res.Filter.Tokens[0].Field != fieldInvolves {
		t.Fatalf("the block must show the stored filter: active %v tokens %+v", res.active(), res.Filter.Tokens)
	}

	res = callList(t, app.viewRuns, map[string]any{"repo": "acme/beta", "branch": "feat/x-2", "filter": sdk.FilterArg{Tokens: []sdk.FilterToken{
		tok(fieldInvolves, "=", sdk.FilterMe), tok(fieldStatus, "=", "failure"),
	}}}, m)
	if len(res.Items) != 0 {
		t.Fatalf("Status still applies with a branch argument: rows %v", res.ids())
	}
}

func TestGitHubFilterValues(t *testing.T) {
	fake := newFilterFakeGitHub(t, basePRFixtures())
	app := newFilterTestApp(t, fake.srv.URL, twoRepos())
	values := func(view, field, query string) []string {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"view": view, "field": field, "query": query})
		res, err := app.filterValues(context.Background(), raw)
		if err != nil {
			t.Fatalf("filter_values(%s, %s, %q): %v", view, field, query, err)
		}
		payload, _ := json.Marshal(res.Structured)
		if err := plugin.ValidateOptions(payload); err != nil {
			t.Fatalf("filter_values answer: %v\n%s", err, payload)
		}
		var out struct {
			Options []struct {
				Value string `json:"value"`
			} `json:"options"`
		}
		_ = json.Unmarshal(payload, &out)
		var vals []string
		for _, o := range out.Options {
			vals = append(vals, o.Value)
		}
		return vals
	}
	cases := []struct {
		view, field, query string
		want               []string
	}{
		{prsViewID, fieldAuthor, "", []string{sdk.FilterMe, "alice", "bob", "carol", "dev"}},
		{prsViewID, fieldReviewer, "ca", []string{"carol"}},
		{prsViewID, fieldInvolves, "", []string{sdk.FilterMe, "alice", "bob", "carol", "dev"}},
		{runsViewID, fieldActor, "e", []string{sdk.FilterMe, "alice", "dev"}},
		{prsViewID, fieldLabel, "", []string{"bug", "good first issue", "wip"}},
		{prsViewID, fieldMilestone, "", []string{"Q1 sprint"}},
		{prsViewID, fieldBranch, "feat", []string{"feat/x", "feat/x-2"}},
		{runsViewID, fieldBranch, "beta", []string{"feat/x-2", "main"}},
		{prsViewID, fieldRepo, "", []string{"acme/alpha", "acme/beta"}},
		{prsViewID, fieldDraft, "", []string{"yes", "no"}},
		{runsViewID, fieldEvent, "pull", []string{"pull_request", "pull_request_target"}},
	}
	for _, tc := range cases {
		if got := values(tc.view, tc.field, tc.query); !slices.Equal(got, tc.want) {
			t.Fatalf("filter_values(%s, %s, %q) = %v, want %v", tc.view, tc.field, tc.query, got, tc.want)
		}
	}
	_, rest := fake.calls()
	slices.Sort(rest)
	want := []string{
		"/repos/acme/alpha/assignees?per_page=100", "/repos/acme/alpha/branches?per_page=100",
		"/repos/acme/alpha/labels?per_page=100", "/repos/acme/alpha/milestones?per_page=100&state=open",
		"/repos/acme/beta/assignees?per_page=100", "/repos/acme/beta/branches?per_page=100",
		"/repos/acme/beta/labels?per_page=100", "/repos/acme/beta/milestones?per_page=100&state=open",
	}
	if !slices.Equal(rest, want) {
		t.Fatalf("cold requests = %v, want one list per kind and repository", rest)
	}
	fake.reset()
	for _, tc := range cases {
		_ = values(tc.view, tc.field, tc.query)
	}
	if gql, rest := fake.calls(); len(gql)+len(rest) != 0 {
		t.Fatalf("warm filter_values sent %d GraphQL and %v REST requests", len(gql), rest)
	}
	for _, bad := range []map[string]any{{"view": prsViewID, "field": fieldActor}, {"view": "pr", "field": fieldAuthor}} {
		raw, _ := json.Marshal(bad)
		if _, err := app.filterValues(context.Background(), raw); !errors.Is(err, sdk.ErrBadFilter) {
			t.Fatalf("filter_values(%v) = %v, want bad_filter", bad, err)
		}
	}
}

func TestGitHubRunsOverlapAndGraphQLScope(t *testing.T) {
	const delay = 150 * time.Millisecond
	repos := []string{"acme/alpha", "acme/beta", "acme/gamma"}
	settings := map[string]any{"repos": []any{"acme/alpha", "acme/beta", "acme/gamma"}}

	var (
		gqlActive    atomic.Int64
		restActive   atomic.Int64
		sawOverlap   atomic.Bool
		inFlight     atomic.Int64
		peakInFlight atomic.Int64
		rest429Repo  atomic.Value
		gqlNullMode  atomic.Int64 // 0=ok, 1=r2 null, 2=all null
		mu           sync.Mutex
		gqlQueries   []string
		restPaths    []string
	)
	rest429Repo.Store("")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := peakInFlight.Load()
			if cur <= prev || peakInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		isGQL := r.URL.Path == "/graphql"
		if isGQL {
			gqlActive.Add(1)
			defer gqlActive.Add(-1)
			if restActive.Load() > 0 {
				sawOverlap.Store(true)
			}
		} else {
			restActive.Add(1)
			defer restActive.Add(-1)
			if gqlActive.Load() > 0 {
				sawOverlap.Store(true)
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-r.Context().Done():
			timer.Stop()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if isGQL {
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Query string `json:"query"`
			}
			_ = json.Unmarshal(raw, &req)
			mu.Lock()
			gqlQueries = append(gqlQueries, req.Query)
			mu.Unlock()
			prs := []map[string]any{
				{
					"number": 1, "title": "Auth", "isDraft": false,
					"url": "https://github.com/acme/alpha/pull/1", "updatedAt": "2026-12-19T10:15:00Z",
					"headRefName": "feat/auth", "baseRefName": "main",
					"author": map[string]any{"login": "dev"}, "repository": map[string]any{"nameWithOwner": "acme/alpha"},
				},
				{
					"number": 2, "title": "Beta", "isDraft": false,
					"url": "https://github.com/acme/beta/pull/2", "updatedAt": "2026-12-19T10:16:00Z",
					"headRefName": "feat/beta", "baseRefName": "main",
					"author": map[string]any{"login": "dev"}, "repository": map[string]any{"nameWithOwner": "acme/beta"},
				},
			}
			mode := gqlNullMode.Load()
			if mode == 2 {
				prs = nil
			}
			data := map[string]any{"viewer": map[string]any{"login": "dev"}}
			for k, v := range evalGraphQLSearchFields(raw, "dev", prs) {
				data[k] = v
			}
			var errs []map[string]any
			for i, full := range repos {
				alias := fmt.Sprintf("r%d", i)
				if mode == 2 || (mode == 1 && i == 2) {
					data[alias] = nil
					errs = append(errs, map[string]any{"message": "unavailable", "path": []any{alias}})
					continue
				}
				data[alias] = map[string]any{
					"nameWithOwner": full,
					"defaultBranchRef": map[string]any{
						"name":   "main",
						"target": map[string]any{"committedDate": "2026-12-19T09:00:00Z"},
					},
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "errors": errs})
			return
		}
		mu.Lock()
		restPaths = append(restPaths, r.URL.Path+"?"+r.URL.RawQuery)
		mu.Unlock()
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/repos/"), "/")
		if len(parts) >= 3 && parts[2] == "actions" {
			repo := parts[0] + "/" + parts[1]
			if repo == rest429Repo.Load().(string) {
				http.Error(w, `{"message":"rate limit"}`, http.StatusTooManyRequests)
				return
			}
			runs := []map[string]any{
				{"id": 100, "name": "CI", "display_title": "CI " + repo, "head_branch": "main", "head_sha": "abc123", "status": "completed", "conclusion": "success", "updated_at": "2026-12-19T10:10:00Z", "actor": map[string]any{"login": "dev"}},
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": runs})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	reset := func() {
		sawOverlap.Store(false)
		peakInFlight.Store(0)
		mu.Lock()
		gqlQueries, restPaths = nil, nil
		mu.Unlock()
	}
	snapshot := func() ([]string, []string, bool, int64) {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(gqlQueries), slices.Clone(restPaths), sawOverlap.Load(), peakInFlight.Load()
	}

	t.Run("cold runs overlaps trimmed GraphQL and REST", func(t *testing.T) {
		app := newFilterTestApp(t, srv.URL, settings)
		reset()
		start := time.Now()
		list := callList(t, app.viewRuns, nil, nil)
		elapsed := time.Since(start)
		gql, rest, overlap, peak := snapshot()
		if !overlap {
			t.Fatal("expected GraphQL and REST to overlap on cold viewRuns")
		}
		if elapsed >= 260*time.Millisecond {
			t.Fatalf("cold viewRuns took %v, want < 260ms (sequential is >= 300ms)", elapsed)
		}
		if len(gql) != 1 || len(rest) != 3 {
			t.Fatalf("got %d GraphQL and %d REST (%v), want 1 and 3", len(gql), len(rest), rest)
		}
		if peak > int64(maxRepoConcurrency) {
			t.Fatalf("peakInFlight = %d, exceeds %d", peak, maxRepoConcurrency)
		}
		for _, banned := range []string{"defaultBranchRef", "contexts(last:", "statusCheckRollup", "reviewRequests", "review:"} {
			if strings.Contains(gql[0], banned) {
				t.Fatalf("runs GraphQL query must omit %q:\n%s", banned, gql[0])
			}
		}
		for _, want := range []string{"r0:", "r1:", "r2:", "mine:"} {
			if !strings.Contains(gql[0], want) {
				t.Fatalf("runs GraphQL query must keep %q:\n%s", want, gql[0])
			}
		}
		if len(list.Items) != 3 {
			t.Fatalf("unexpected runs ids: %v", list.ids())
		}

		// Warm repeat costs zero upstream requests.
		reset()
		if _, err := app.viewRuns(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		if gql, rest, _, _ := snapshot(); len(gql)+len(rest) != 0 {
			t.Fatalf("warm viewRuns made %d GraphQL and %d REST requests", len(gql), len(rest))
		}
	})

	t.Run("cold prs trims contexts and warms runs", func(t *testing.T) {
		app := newFilterTestApp(t, srv.URL, settings)
		reset()
		if _, err := app.viewPRs(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		gql, rest, _, _ := snapshot()
		if len(gql) != 1 || len(rest) != 0 {
			t.Fatalf("cold viewPRs made %d GraphQL and %d REST", len(gql), len(rest))
		}
		if strings.Contains(gql[0], "contexts(last:") || strings.Contains(gql[0], "defaultBranchRef") {
			t.Fatalf("cold viewPRs must omit contexts and defaultBranchRef:\n%s", gql[0])
		}
		if !strings.Contains(gql[0], "statusCheckRollup") || !strings.Contains(gql[0], "state") || !strings.Contains(gql[0], "r2:") {
			t.Fatalf("cold viewPRs must keep rollup.state and repo aliases:\n%s", gql[0])
		}
		reset()
		if _, err := app.viewRuns(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		if gql, rest, _, _ := snapshot(); len(gql) != 0 || len(rest) != 3 {
			t.Fatalf("viewRuns after viewPRs made %d GraphQL and %d REST, want 0 and 3", len(gql), len(rest))
		}
	})

	t.Run("chip warms prs and runs with one GraphQL", func(t *testing.T) {
		app := newFilterTestApp(t, srv.URL, settings)
		reset()
		if _, err := app.viewChip(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		gql, rest, _, _ := snapshot()
		if len(gql) != 1 || len(rest) != 0 {
			t.Fatalf("cold viewChip made %d GraphQL and %d REST", len(gql), len(rest))
		}
		if !strings.Contains(gql[0], "contexts(last:") || !strings.Contains(gql[0], "defaultBranchRef") {
			t.Fatalf("viewChip must request contexts and defaultBranchRef:\n%s", gql[0])
		}
		reset()
		if _, err := app.viewPRs(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		if gql, rest, _, _ := snapshot(); len(gql)+len(rest) != 0 {
			t.Fatalf("viewPRs after viewChip made %d GraphQL and %d REST", len(gql), len(rest))
		}
		reset()
		if _, err := app.viewRuns(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		if gql, rest, _, _ := snapshot(); len(gql) != 0 || len(rest) != 3 {
			t.Fatalf("viewRuns after viewChip+viewPRs made %d GraphQL and %d REST, want 0 and 3", len(gql), len(rest))
		}
	})

	t.Run("actor=@me waits for viewer without overlap", func(t *testing.T) {
		app := newFilterTestApp(t, srv.URL, settings)
		reset()
		raw, _ := json.Marshal(filterArg("", tok(fieldInvolves, "=", sdk.FilterMe), tok(fieldActor, "=", sdk.FilterMe)))
		if _, err := app.viewRuns(context.Background(), raw); err != nil {
			t.Fatalf("viewRuns actor=@me: %v", err)
		}
		gql, rest, overlap, _ := snapshot()
		if overlap {
			t.Fatal("actor=@me must wait for GraphQL viewer before sending REST")
		}
		if len(gql) != 1 || len(rest) != 3 {
			t.Fatalf("got %d GraphQL and %d REST", len(gql), len(rest))
		}
		for _, p := range rest {
			if !strings.Contains(p, "actor=dev") || strings.Contains(p, "@me") {
				t.Fatalf("expected resolved actor=dev in %q", p)
			}
		}
	})

	t.Run("partial failure isolates 429 and null repo alias", func(t *testing.T) {
		gqlNullMode.Store(1)
		rest429Repo.Store("acme/gamma")
		defer func() {
			gqlNullMode.Store(0)
			rest429Repo.Store("")
		}()
		app := newFilterTestApp(t, srv.URL, settings)
		if _, err := app.viewChip(context.Background(), nil); err != nil {
			t.Fatalf("viewChip partial fail: %v", err)
		}
		prs := callList(t, app.viewPRs, nil, nil)
		if !slices.Equal(prs.ids(), []string{"acme/beta#2", "acme/alpha#1"}) {
			t.Fatalf("viewPRs partial ids = %v", prs.ids())
		}
		runs := callList(t, app.viewRuns, nil, nil)
		if !slices.Equal(runs.ids(), []string{"acme/alpha#100", "acme/beta#100"}) {
			t.Fatalf("viewRuns partial ids = %v", runs.ids())
		}
	})

	t.Run("all repos failing reports error in every view", func(t *testing.T) {
		gqlNullMode.Store(2)
		defer gqlNullMode.Store(0)
		app := newFilterTestApp(t, srv.URL, settings)
		for name, fn := range map[string]func(context.Context, json.RawMessage) (*sdk.CallResult, error){
			"viewPRs":  app.viewPRs,
			"viewRuns": app.viewRuns,
			"viewChip": app.viewChip,
		} {
			_, err := fn(context.Background(), nil)
			if err == nil || !strings.Contains(err.Error(), "all 3 repositories failed") {
				t.Fatalf("%s error = %v, want 'all 3 repositories failed'", name, err)
			}
		}
	})
}
