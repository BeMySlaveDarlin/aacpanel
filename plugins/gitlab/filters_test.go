package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

type fakeGLPipeline struct {
	id     int64
	ref    string
	status string
	source string
	user   string
}

type fakeGLCall struct {
	query string
	vars  map[string]any
}

// filterFakeGitLab answers the GraphQL merge request queries and the REST
// lists behind filters. It evaluates the documents the plugin sends and
// refuses, as GitLab would, an argument a connection does not take, a
// negated field the input type does not have, and a variable declared but
// unused or used but undeclared.
type filterFakeGitLab struct {
	t         *testing.T
	srv       *httptest.Server
	viewer    string
	mrs       []fakeGLMRFixture
	pipelines map[string][]fakeGLPipeline
	refs      map[string]map[string][]map[string]any

	mu   sync.Mutex
	gql  []fakeGLCall
	rest []string
}

func baseMRFixtures() []fakeGLMRFixture {
	mr := func(proj string, iid int, title, author string) fakeGLMRFixture {
		return fakeGLMRFixture{
			IID: iid, Title: title, State: "opened", ProjectPath: proj, Author: author,
			WebURL:    fmt.Sprintf("https://%s/%s/-/merge_requests/%d", testHostA, proj, iid),
			UpdatedAt: fmt.Sprintf("2026-12-19T10:%02d:00Z", iid),
		}
	}
	m1 := mr("group/alpha", 1, "OAuth retry backoff", "dev")
	m1.Reviewers, m1.Labels, m1.Milestone, m1.SourceBranch, m1.TargetBranch, m1.PipelineStat = []string{"carol"}, []string{"bug"}, "Q1", "feat/x", "main", "failed"
	m2 := mr("group/beta", 2, "Webhook retry", "alice")
	m2.Reviewers, m2.Assignees, m2.Labels, m2.SourceBranch, m2.TargetBranch, m2.ApprovedBy = []string{"dev"}, []string{"dev"}, []string{"bug", "wip"}, "feat/x-2", "main", []string{"dev"}
	m3 := mr("group/alpha", 3, "Docs typo", "bob")
	m3.Assignees, m3.SourceBranch, m3.TargetBranch, m3.Draft = []string{"bob"}, "docs/typo", "develop", true
	m4 := mr("group/alpha", 4, "Refactor auth", "carol")
	m4.Reviewers, m4.Labels, m4.Milestone, m4.SourceBranch, m4.TargetBranch, m4.ApprovedBy = []string{"alice"}, []string{"good first issue", "bug"}, "Q1", "feat/x", "main", []string{"alice"}
	m5 := mr("group/beta", 5, "Bump deps", "alice")
	m5.Reviewers, m5.SourceBranch, m5.TargetBranch = []string{"bob"}, "deps", "main"
	m6 := mr("other/x", 6, "Elsewhere", "dev")
	m6.SourceBranch, m6.TargetBranch = "x", "main"
	return []fakeGLMRFixture{m1, m2, m3, m4, m5, m6}
}

func newFilterFakeGitLab(t *testing.T) *filterFakeGitLab {
	t.Helper()
	member := func(username, name string) map[string]any {
		return map[string]any{"id": 1, "username": username, "name": name}
	}
	named := func(key string, names ...string) []map[string]any {
		out := []map[string]any{}
		for _, n := range names {
			out = append(out, map[string]any{key: n})
		}
		return out
	}
	f := &filterFakeGitLab{
		t:      t,
		viewer: "dev",
		mrs:    baseMRFixtures(),
		pipelines: map[string][]fakeGLPipeline{
			"group/alpha": {
				{id: 11, ref: "feat/x", status: "failed", source: "merge_request_event", user: "dev"},
				{id: 12, ref: "main", status: "success", source: "push", user: "bob"},
				{id: 13, ref: "docs/typo", status: "running", source: "push", user: "bob"},
			},
			"group/beta": {
				{id: 21, ref: "feat/x-2", status: "success", source: "merge_request_event", user: "alice"},
				{id: 22, ref: "main", status: "failed", source: "push", user: "dev"},
				{id: 23, ref: "deps", status: "pending", source: "push", user: "alice"},
			},
		},
		refs: map[string]map[string][]map[string]any{
			"group/alpha": {
				"members":    {member("dev", "Dev One"), member("bob", "Bob"), member("carol", "Carol")},
				"labels":     named("name", "bug", "good first issue"),
				"milestones": named("title", "Q1"),
				"branches":   named("name", "main", "feat/x"),
			},
			"group/beta": {
				"members":    {member("dev", "Dev One"), member("alice", "Alice")},
				"labels":     named("name", "bug", "wip"),
				"milestones": named("title"),
				"branches":   named("name", "main", "feat/x-2"),
			},
		},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *filterFakeGitLab) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer test-gl-token" {
		http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	ep := r.URL.EscapedPath()
	if r.Method == http.MethodPost && ep == "/api/graphql" {
		f.serveGraphQL(w, r)
		return
	}
	f.mu.Lock()
	f.rest = append(f.rest, ep+"?"+r.URL.RawQuery)
	f.mu.Unlock()
	if ep == "/api/v4/user" {
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "username": f.viewer, "name": "Dev One"})
		return
	}
	rest, ok := strings.CutPrefix(ep, "/api/v4/projects/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	rawID, kind, _ := strings.Cut(rest, "/")
	proj, _ := url.PathUnescape(rawID)
	q := r.URL.Query()
	switch kind {
	case "pipelines":
		out := []map[string]any{}
		for _, pl := range f.pipelines[proj] {
			if (q.Get("ref") != "" && pl.ref != q.Get("ref")) || (q.Get("status") != "" && pl.status != q.Get("status")) ||
				(q.Get("source") != "" && pl.source != q.Get("source")) || (q.Get("username") != "" && pl.user != q.Get("username")) {
				continue
			}
			// The list does not say who ran a pipeline, as GitLab's does not.
			out = append(out, map[string]any{
				"id": pl.id, "ref": pl.ref, "sha": "abcdef1234", "status": pl.status, "source": pl.source,
				"updated_at": fmt.Sprintf("2026-12-19T10:%02d:00Z", pl.id),
			})
		}
		_ = json.NewEncoder(w).Encode(out)
	case "members/all", "labels", "milestones", "repository/branches":
		if kind == "milestones" && q.Get("state") != "active" {
			f.t.Errorf("milestones asked without state=active: %s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(f.refs[proj][strings.TrimSuffix(strings.TrimPrefix(kind, "repository/"), "/all")])
	default:
		http.NotFound(w, r)
	}
}

var declaredVarRe = regexp.MustCompile(`\$(\w+)\s*:`)

func (f *filterFakeGitLab) serveGraphQL(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		f.t.Errorf("bad GraphQL body: %v", err)
	}
	f.mu.Lock()
	f.gql = append(f.gql, fakeGLCall{query: req.Query, vars: req.Variables})
	f.mu.Unlock()
	data, errs, err := f.eval(req.Query, req.Variables)
	if err != nil {
		f.t.Errorf("GraphQL refused: %v\n%s", err, req.Query)
		_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]any{{"message": err.Error()}}})
		return
	}
	out := map[string]any{"data": data}
	if len(errs) > 0 {
		out["errors"] = errs
	}
	_ = json.NewEncoder(w).Encode(out)
}

var (
	mrFilterArgs = []string{"authorUsername", "reviewerUsername", "reviewerWildcardId", "assigneeUsername", "assigneeWildcardId",
		"approvedBy", "labelName", "milestoneTitle", "milestoneWildcardId", "sourceBranches", "targetBranches", "draft", "search", "in", "not"}
	mrNotArgs = []string{"authorUsername", "reviewerUsername", "assigneeUsernames", "approvedBy", "labelName", "milestoneTitle", "sourceBranches", "targetBranches"}
)

func (f *filterFakeGitLab) eval(query string, vars map[string]any) (map[string]any, []map[string]any, error) {
	root, frags, err := parseGraphQLDoc(query)
	if err != nil {
		return nil, nil, err
	}
	declared := map[string]bool{}
	if head, _, ok := strings.Cut(query, "{"); ok {
		for _, m := range declaredVarRe.FindAllStringSubmatch(head, -1) {
			declared[m[1]] = true
		}
	}
	used := map[string]bool{}
	var evalErr error
	value := func(raw string) any {
		name, isVar := strings.CutPrefix(raw, "$")
		if !isVar {
			return raw
		}
		if !declared[name] {
			evalErr = fmt.Errorf("variable $%s used but not declared", name)
		}
		used[name] = true
		return vars[name]
	}
	conn := func(cf gqlField, base func(fakeGLMRFixture) bool, banned ...string) map[string]any {
		args := map[string]any{}
		for name, raw := range cf.args {
			if name == "state" || name == "sort" || name == "first" {
				continue
			}
			if !slices.Contains(mrFilterArgs, name) || slices.Contains(banned, name) {
				evalErr = fmt.Errorf("%s does not take argument %q", cf.name, name)
			}
			args[name] = value(raw)
		}
		var nodeFields []gqlField
		for _, sf := range cf.sub {
			if sf.name == "nodes" {
				nodeFields = sf.sub
			}
		}
		nodes := []map[string]any{}
		for _, mr := range f.mrs {
			if mr.State != "opened" || !base(mr) {
				continue
			}
			ok, err := mrArgsHold(mr, args)
			if err != nil {
				evalErr = err
			}
			if !ok {
				continue
			}
			node, err := projectMRNode(mr, nodeFields, frags)
			if err != nil {
				evalErr = err
			}
			nodes = append(nodes, node)
		}
		return map[string]any{"nodes": nodes}
	}
	userNode := func(rf gqlField, who string) map[string]any {
		out := map[string]any{}
		for _, cf := range rf.sub {
			switch cf.name {
			case "username", "name":
				out[cf.key()] = who
			case "authoredMergeRequests":
				out[cf.key()] = conn(cf, func(mr fakeGLMRFixture) bool { return mr.Author == who }, "authorUsername")
			case "reviewRequestedMergeRequests":
				out[cf.key()] = conn(cf, func(mr fakeGLMRFixture) bool { return slices.Contains(mr.Reviewers, who) }, "reviewerUsername", "reviewerWildcardId")
			default:
				evalErr = fmt.Errorf("unknown user field %q", cf.name)
			}
		}
		return out
	}
	data := map[string]any{}
	var errs []map[string]any
	for _, rf := range root {
		switch rf.name {
		case "currentUser":
			data[rf.key()] = userNode(rf, f.viewer)
		case "user":
			who, _ := value(rf.args["username"]).(string)
			data[rf.key()] = userNode(rf, who)
		case "project":
			path, _ := value(rf.args["fullPath"]).(string)
			if path == "group/broken" {
				data[rf.key()] = nil
				errs = append(errs, map[string]any{"message": "project is gone", "path": []any{rf.key()}})
				continue
			}
			out := map[string]any{}
			for _, cf := range rf.sub {
				if cf.name != "mergeRequests" {
					evalErr = fmt.Errorf("unknown project field %q", cf.name)
					continue
				}
				out[cf.key()] = conn(cf, func(mr fakeGLMRFixture) bool { return mr.ProjectPath == path })
			}
			data[rf.key()] = out
		default:
			evalErr = fmt.Errorf("unknown root field %q", rf.name)
		}
	}
	for name := range declared {
		if !used[name] {
			evalErr = fmt.Errorf("variable $%s declared but not used", name)
		}
	}
	return data, errs, evalErr
}

func strList(v any) []string {
	var out []string
	if items, ok := v.([]any); ok {
		for _, it := range items {
			s, _ := it.(string)
			out = append(out, s)
		}
	}
	return out
}

// mrArgsHold applies mergeRequests filter arguments with GitLab's meaning.
func mrArgsHold(mr fakeGLMRFixture, args map[string]any) (bool, error) {
	wildcard := func(v any, list []string) bool {
		if v == "NONE" {
			return len(list) == 0
		}
		return len(list) > 0
	}
	all := func(want, have []string) bool {
		return !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(have, w) })
	}
	anyOf := func(want, have []string) bool {
		return slices.ContainsFunc(want, func(w string) bool { return slices.Contains(have, w) })
	}
	var milestone []string
	if mr.Milestone != "" {
		milestone = []string{mr.Milestone}
	}
	for name, v := range args {
		s, _ := v.(string)
		var ok bool
		switch name {
		case "authorUsername":
			ok = mr.Author == s
		case "reviewerUsername":
			ok = slices.Contains(mr.Reviewers, s)
		case "reviewerWildcardId":
			ok = wildcard(v, mr.Reviewers)
		case "assigneeUsername":
			ok = slices.Contains(mr.Assignees, s)
		case "assigneeWildcardId":
			ok = wildcard(v, mr.Assignees)
		case "approvedBy":
			ok = all(strList(v), mr.ApprovedBy)
		case "labelName":
			ok = all(strList(v), mr.Labels)
		case "milestoneTitle":
			ok = mr.Milestone == s
		case "milestoneWildcardId":
			ok = wildcard(v, milestone)
		case "sourceBranches":
			ok = slices.Contains(strList(v), mr.SourceBranch)
		case "targetBranches":
			ok = slices.Contains(strList(v), mr.TargetBranch)
		case "draft":
			ok = v == mr.Draft
		case "in":
			if !slices.Equal(strList(v), []string{"TITLE"}) {
				return false, fmt.Errorf("in = %v, want [TITLE]", v)
			}
			ok = true
		case "search":
			if _, scoped := args["in"]; !scoped {
				return false, errors.New("search without in: [TITLE] reads descriptions too")
			}
			ok = sdk.TextInTitle(mr.Title, s)
		case "not":
			not, _ := v.(map[string]any)
			ok = true
			for key, nv := range not {
				ns, _ := nv.(string)
				switch key {
				case "authorUsername":
					ok = ok && mr.Author != ns
				case "reviewerUsername":
					ok = ok && !slices.Contains(mr.Reviewers, ns)
				case "milestoneTitle":
					ok = ok && mr.Milestone != ns
				case "assigneeUsernames":
					ok = ok && !anyOf(strList(nv), mr.Assignees)
				case "approvedBy":
					ok = ok && !anyOf(strList(nv), mr.ApprovedBy)
				case "labelName":
					ok = ok && !anyOf(strList(nv), mr.Labels)
				case "sourceBranches":
					ok = ok && !slices.Contains(strList(nv), mr.SourceBranch)
				case "targetBranches":
					ok = ok && !slices.Contains(strList(nv), mr.TargetBranch)
				}
				if !slices.Contains(mrNotArgs, key) {
					return false, fmt.Errorf("not does not take %q", key)
				}
			}
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func (f *filterFakeGitLab) calls() ([]fakeGLCall, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.gql), slices.Clone(f.rest)
}

func (f *filterFakeGitLab) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gql, f.rest = nil, nil
}

func newGLFilterTestApp(t *testing.T, apiURL string, projects ...string) *gitlabPlugin {
	t.Helper()
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte("test-gl-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvStateDir, t.TempDir())
	t.Setenv(sdk.EnvSecretsDir, secretsDir)
	t.Setenv(envAPIBase, apiURL)
	settings := map[string]any{"baseUrl": testURLA}
	if len(projects) > 0 {
		list := make([]any, len(projects))
		for i, p := range projects {
			list[i] = p
		}
		settings["projects"] = list
	}
	return newGitLabPlugin(&sdk.ContourContext{Settings: settings}, newGLClient())
}

type glListResp struct {
	Title  string           `json:"title"`
	Filter *sdk.FilterBlock `json:"filter"`
	Items  []struct {
		ID    string `json:"id"`
		Group string `json:"group"`
	} `json:"items"`
}

func (r glListResp) ids() []string {
	out := make([]string, len(r.Items))
	for i, it := range r.Items {
		out[i] = it.ID
	}
	return out
}

func (r glListResp) active() []string {
	var out []string
	for _, s := range r.Filter.Saved {
		if s.Active {
			out = append(out, s.ID)
		}
	}
	return out
}

func glTok(field, op, value string) sdk.FilterToken {
	return sdk.FilterToken{Field: field, Op: op, Value: value}
}

func glFilterArg(text string, tokens ...sdk.FilterToken) map[string]any {
	return map[string]any{"filter": sdk.FilterArg{Tokens: tokens, Text: text}}
}

func callGLList(t *testing.T, view func(context.Context, json.RawMessage) (*sdk.CallResult, error), args map[string]any, m *plugin.Manifest) glListResp {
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
	var out glListResp
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func loadGLManifest(t *testing.T) *plugin.Manifest {
	t.Helper()
	m, err := plugin.LoadManifest(copyPluginDir(t, sharedServerBin(t)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestGitLabFilterMineKeepsTheChipRequest(t *testing.T) {
	fake := newFilterFakeGitLab(t)
	app := newGLFilterTestApp(t, fake.srv.URL, "group/alpha", "group/beta")
	m := loadGLManifest(t)

	mine := callGLList(t, app.viewMRs, nil, m)
	gql, rest := fake.calls()
	if len(gql) != 1 || len(rest) != 0 || len(gql[0].vars) != 0 || !strings.Contains(gql[0].query, "currentUser {") || strings.Contains(gql[0].query, "assignees {") {
		t.Fatalf("cold Mine must send the chip's single GraphQL query: %d GraphQL, REST %v\n%s", len(gql), rest, gql[0].query)
	}
	if !slices.Equal(mine.ids(), []string{"group/beta!2", "group/alpha!1"}) || !slices.Equal(mine.active(), []string{builtinMine}) {
		t.Fatalf("Mine rows %v active %v", mine.ids(), mine.active())
	}
	if mine.Items[0].Group != groupApproved || mine.Items[1].Group != groupMine {
		t.Fatalf("Mine groups = %+v", mine.Items)
	}

	fake.reset()
	if _, err := app.viewChip(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if gql, _ := fake.calls(); len(gql) != 0 {
		t.Fatalf("chip after Mine sent %d GraphQL requests, want 0", len(gql))
	}

	fake.reset()
	authored := callGLList(t, app.viewMRs, map[string]any{"filter": map[string]any{"saved": builtinAuthored}}, m)
	gql, rest = fake.calls()
	if len(gql) != 1 || len(rest) != 0 || gql[0].vars["authorUsername"] != "dev" || gql[0].vars["p0"] != "group/alpha" || gql[0].vars["p1"] != "group/beta" {
		t.Fatalf("Authored: %d GraphQL %v, REST %v", len(gql), gql[0].vars, rest)
	}
	if !slices.Equal(authored.ids(), []string{"group/alpha!1"}) || !slices.Equal(authored.active(), []string{builtinAuthored}) {
		t.Fatalf("Authored rows %v active %v", authored.ids(), authored.active())
	}

	fake.reset()
	_ = callGLList(t, app.viewMRs, map[string]any{"filter": map[string]any{"saved": builtinMine}}, nil)
	_ = callGLList(t, app.viewMRs, map[string]any{"filter": map[string]any{"saved": builtinAuthored}}, nil)
	if gql, rest := fake.calls(); len(gql)+len(rest) != 0 {
		t.Fatalf("switching filters within the TTL sent %d GraphQL and %v REST requests", len(gql), rest)
	}

	base := callGLList(t, app.viewMRs, glFilterArg(""), m)
	if !slices.Equal(base.ids(), []string{"group/beta!2", "group/alpha!1", "group/beta!5", "group/alpha!4", "group/alpha!3"}) {
		t.Fatalf("base rows = %v", base.ids())
	}
	if base.Items[2].Group != groupOther {
		t.Fatalf("base groups = %+v", base.Items)
	}
}

func TestGitLabFilterTokensToArgs(t *testing.T) {
	fake := newFilterFakeGitLab(t)
	app := newGLFilterTestApp(t, fake.srv.URL, "group/alpha", "group/beta")
	m := loadGLManifest(t)
	if _, err := app.viewChip(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	run := func(t *testing.T, args map[string]any) (glListResp, []fakeGLCall) {
		t.Helper()
		fake.reset()
		res := callGLList(t, app.viewMRs, args, m)
		gql, _ := fake.calls()
		return res, gql
	}
	jsonOf := func(v any) string {
		raw, _ := json.Marshal(v)
		return string(raw)
	}

	t.Run("arguments", func(t *testing.T) {
		res, gql := run(t, glFilterArg("auth",
			glTok(fieldAuthor, "!=", sdk.FilterMe), glTok(fieldReviewer, "=", "alice"), glTok(fieldApprovedBy, "=", "alice"),
			glTok(fieldLabel, "=", "bug"), glTok(fieldLabel, "!=", "wip"), glTok(fieldMilestone, "=", "Q1"),
			glTok(fieldSourceBranch, "=", "feat/x"), glTok(fieldTargetBranch, "=", "main"), glTok(fieldDraft, "=", "no")))
		if len(gql) != 1 {
			t.Fatalf("%d GraphQL requests, want 1", len(gql))
		}
		want := `{"approvedBy":["alice"],"draft":false,"in":["TITLE"],"labelName":["bug"],"milestoneTitle":"Q1",` +
			`"not":{"authorUsername":"dev","labelName":["wip"]},"p0":"group/alpha","p1":"group/beta","reviewerUsername":"alice",` +
			`"search":"auth","sourceBranches":["feat/x"],"targetBranches":["main"]}`
		if got := jsonOf(gql[0].vars); got != want {
			t.Fatalf("variables = %s\nwant        %s", got, want)
		}
		if !slices.Equal(res.ids(), []string{"group/alpha!4"}) {
			t.Fatalf("rows = %v", res.ids())
		}
	})

	t.Run("none and any go as wildcards", func(t *testing.T) {
		res, gql := run(t, glFilterArg("", glTok(fieldReviewer, "=", sdk.FilterNone), glTok(fieldAssignee, "=", sdk.FilterAny), glTok(fieldMilestone, "=", sdk.FilterNone)))
		want := `{"assigneeWildcardId":"ANY","milestoneWildcardId":"NONE","p0":"group/alpha","p1":"group/beta","reviewerWildcardId":"NONE"}`
		if got := jsonOf(gql[0].vars); got != want {
			t.Fatalf("variables = %s, want %s", got, want)
		}
		if !slices.Equal(res.ids(), []string{"group/alpha!3"}) {
			t.Fatalf("rows = %v", res.ids())
		}
	})

	t.Run("what the arguments cannot say is checked on the rows", func(t *testing.T) {
		res, gql := run(t, glFilterArg("", glTok(fieldAuthor, "=", "alice"), glTok(fieldAuthor, "=", "bob"),
			glTok(fieldLabel, "=", sdk.FilterAny), glTok(fieldAssignee, "!=", sdk.FilterNone)))
		if got := jsonOf(gql[0].vars); got != `{"p0":"group/alpha","p1":"group/beta"}` {
			t.Fatalf("variables = %s, want projects only", got)
		}
		if !slices.Equal(res.ids(), []string{"group/beta!2"}) {
			t.Fatalf("rows = %v", res.ids())
		}
	})

	t.Run("involves is each person's authored and review-requested merge requests", func(t *testing.T) {
		res, gql := run(t, glFilterArg("", glTok(fieldInvolves, "=", sdk.FilterMe), glTok(fieldInvolves, "=", "alice")))
		if len(gql) != 2 || !strings.Contains(gql[0].query, "currentUser {") || gql[1].vars["who"] != "alice" {
			t.Fatalf("Involves me and alice: %d requests %v", len(gql), gql)
		}
		ids := res.ids()
		slices.Sort(ids)
		if !slices.Equal(ids, []string{"group/alpha!1", "group/alpha!4", "group/beta!2", "group/beta!5"}) {
			t.Fatalf("rows = %v (beta!2 comes twice and must show once)", res.ids())
		}
		res, gql = run(t, glFilterArg("", glTok(fieldInvolves, "=", sdk.FilterMe), glTok(fieldAuthor, "=", "alice")))
		if len(gql) != 1 || gql[0].vars["authorUsername"] != "alice" || !slices.Equal(res.ids(), []string{"group/beta!2"}) {
			t.Fatalf("Involves me and Author alice: rows %v", res.ids())
		}
	})

	t.Run("project tokens narrow the projects", func(t *testing.T) {
		_, gql := run(t, glFilterArg("", glTok(fieldProject, "=", "group/alpha")))
		if got := jsonOf(gql[0].vars); got != `{"p0":"group/alpha"}` {
			t.Fatalf("variables = %s", got)
		}
		res, gql := run(t, glFilterArg("", glTok(fieldProject, "!=", "group/alpha"), glTok(fieldProject, "!=", "group/beta")))
		if len(gql) != 0 || len(res.Items) != 0 {
			t.Fatalf("no project left: %d requests, rows %v", len(gql), res.ids())
		}
	})

	t.Run("a filter it cannot apply fails the view", func(t *testing.T) {
		for _, bad := range []sdk.FilterToken{
			glTok("column", "=", "x"), glTok(fieldInvolves, "!=", sdk.FilterMe), glTok(fieldDraft, "=", sdk.FilterMe), glTok(fieldProject, "=", sdk.FilterAny),
		} {
			raw, _ := json.Marshal(glFilterArg("", bad))
			if _, err := app.viewMRs(context.Background(), raw); !errors.Is(err, sdk.ErrBadFilter) {
				t.Fatalf("view_mrs(%+v) = %v, want bad_filter", bad, err)
			}
		}
	})

	t.Run("saved filters", func(t *testing.T) {
		save := app.filters.SaveFilterTool(app.filterViewFor)
		raw, _ := json.Marshal(map[string]any{"view": mrsViewID, "name": "Bugs", "tokens": []sdk.FilterToken{glTok(fieldLabel, "=", "bug")}})
		res, err := save.Call(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		var saved struct {
			FilterID string `json:"filterId"`
		}
		b, _ := json.Marshal(res.Structured)
		_ = json.Unmarshal(b, &saved)
		got := callGLList(t, app.viewMRs, nil, m)
		if !slices.Equal(got.active(), []string{saved.FilterID}) || !slices.Equal(got.ids(), []string{"group/beta!2", "group/alpha!1", "group/alpha!4"}) {
			t.Fatalf("saved filter: active %v rows %v", got.active(), got.ids())
		}
		raw, _ = json.Marshal(map[string]any{"view": mrsViewID, "id": saved.FilterID})
		if _, err := app.filters.DeleteFilterTool(app.filterViewFor).Call(context.Background(), raw); err != nil {
			t.Fatal(err)
		}
		if got := callGLList(t, app.viewMRs, nil, m); !slices.Equal(got.active(), []string{builtinMine}) {
			t.Fatalf("deleting the active filter must open Mine, got %v", got.active())
		}
	})
}

func TestGitLabFilterBatchesAndFallback(t *testing.T) {
	fake := newFilterFakeGitLab(t)
	app := newGLFilterTestApp(t, fake.srv.URL, "group/alpha", "group/beta", "group/broken", "group/gamma")
	m := loadGLManifest(t)
	res := callGLList(t, app.viewMRs, glFilterArg(""), m)
	gql, _ := fake.calls()
	var batches []string
	for _, call := range gql {
		var projects []string
		for _, alias := range []string{"p0", "p1", "p2", "p3"} {
			if proj, ok := call.vars[alias].(string); ok {
				projects = append(projects, proj)
			}
		}
		batches = append(batches, strings.Join(projects, ","))
	}
	slices.Sort(batches)
	if !slices.Equal(batches, []string{"group/alpha,group/beta,group/broken", "group/gamma"}) {
		t.Fatalf("four projects must go as 3 + 1, got %v", batches)
	}
	if len(res.Items) != 5 {
		t.Fatalf("a failing project must leave the rest: rows %v", res.ids())
	}

	// No projects at all: the viewer's own merge requests across the host.
	fakeNone := newFilterFakeGitLab(t)
	appNone := newGLFilterTestApp(t, fakeNone.srv.URL)
	resNone := callGLList(t, appNone.viewMRs, glFilterArg("", glTok(fieldLabel, "=", "bug")), m)
	gql, _ = fakeNone.calls()
	if len(gql) != 1 || !strings.Contains(gql[0].query, "currentUser {") || strList(gql[0].vars["labelName"])[0] != "bug" {
		t.Fatalf("no projects: %d requests", len(gql))
	}
	if !slices.Equal(resNone.ids(), []string{"group/beta!2", "group/alpha!1"}) || resNone.Filter == nil {
		t.Fatalf("no projects: rows %v", resNone.ids())
	}
}

// With no projects configured or discovered, the viewer's merge requests come
// from every project of the host, and only the Project tokens themselves keep
// a project in or out.
func TestGitLabFilterProjectWithoutConfiguredProjects(t *testing.T) {
	fake := newFilterFakeGitLab(t)
	app := newGLFilterTestApp(t, fake.srv.URL)
	m := loadGLManifest(t)
	sorted := func(r glListResp) []string {
		ids := r.ids()
		slices.Sort(ids)
		return ids
	}

	if got := sorted(callGLList(t, app.viewMRs, glFilterArg(""), m)); !slices.Equal(got, []string{"group/alpha!1", "group/beta!2", "other/x!6"}) {
		t.Fatalf("the base must hold merge requests of three projects, got %v", got)
	}
	if got := sorted(callGLList(t, app.viewMRs, glFilterArg("", glTok(fieldProject, "=", "group/alpha")), m)); !slices.Equal(got, []string{"group/alpha!1"}) {
		t.Fatalf("Project = group/alpha kept %v", got)
	}
	if got := sorted(callGLList(t, app.viewMRs, glFilterArg("", glTok(fieldProject, "!=", "group/alpha")), m)); !slices.Equal(got, []string{"group/beta!2", "other/x!6"}) {
		t.Fatalf("Project != group/alpha kept %v", got)
	}
}

func TestGitLabPipelineFilters(t *testing.T) {
	fake := newFilterFakeGitLab(t)
	app := newGLFilterTestApp(t, fake.srv.URL, "group/alpha", "group/beta")
	m := loadGLManifest(t)
	plain := []string{
		"/api/v4/projects/group%2Falpha/pipelines?order_by=id&per_page=10&sort=desc",
		"/api/v4/projects/group%2Fbeta/pipelines?order_by=id&per_page=10&sort=desc",
	}
	sorted := func(rest []string) []string {
		slices.Sort(rest)
		return rest
	}

	if _, err := app.viewChip(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, rest := fake.calls(); !slices.Equal(sorted(rest), plain) {
		t.Fatalf("chip pipelines = %v", rest)
	}
	fake.reset()
	mine := callGLList(t, app.viewPipelines, nil, m)
	if gql, rest := fake.calls(); len(gql)+len(rest) != 0 {
		t.Fatalf("Mine after the chip sent %d GraphQL and %v REST requests, want 0", len(gql), rest)
	}
	// Beta has no merge request of the viewer, and its list does not say who
	// ran a pipeline, so all of beta's count as the viewer's, as the chip counts them.
	if !slices.Equal(mine.ids(), []string{"group/beta#23", "group/beta#22", "group/beta#21", "group/alpha#11"}) || !slices.Equal(mine.active(), []string{builtinMine}) {
		t.Fatalf("Mine rows %v active %v", mine.ids(), mine.active())
	}

	res := callGLList(t, app.viewPipelines, glFilterArg("", glTok(fieldUser, "=", sdk.FilterMe), glTok(fieldStatus, "=", "failed"), glTok(fieldSource, "=", "push"), glTok(fieldBranch, "=", "main")), m)
	gql, rest := fake.calls()
	want := []string{
		"/api/v4/projects/group%2Falpha/pipelines?order_by=id&per_page=10&ref=main&sort=desc&source=push&status=failed&username=dev",
		"/api/v4/projects/group%2Fbeta/pipelines?order_by=id&per_page=10&ref=main&sort=desc&source=push&status=failed&username=dev",
	}
	if len(gql) != 0 || !slices.Equal(sorted(rest), want) {
		t.Fatalf("tokens to REST: %d GraphQL, REST %v", len(gql), rest)
	}
	if !slices.Equal(res.ids(), []string{"group/beta#22"}) {
		t.Fatalf("rows = %v", res.ids())
	}

	fake.reset()
	res = callGLList(t, app.viewPipelines, glFilterArg("", glTok(fieldStatus, "!=", "success"), glTok(fieldStatus, "!=", "pending")), m)
	if gql, rest := fake.calls(); len(gql)+len(rest) != 0 {
		t.Fatalf("!= must reuse the plain lists: %d GraphQL, REST %v", len(gql), rest)
	}
	if !slices.Equal(res.ids(), []string{"group/beta#22", "group/alpha#13", "group/alpha#11"}) {
		t.Fatalf("rows = %v", res.ids())
	}

	res = callGLList(t, app.viewPipelines, glFilterArg("", glTok(fieldInvolves, "=", "alice")), m)
	gql, rest = fake.calls()
	if len(gql) != 1 || gql[0].vars["who"] != "alice" || len(rest) != 0 {
		t.Fatalf("Involves alice: %d GraphQL, REST %v", len(gql), rest)
	}
	if !slices.Equal(res.ids(), []string{"group/beta#23", "group/beta#21", "group/alpha#13", "group/alpha#12", "group/alpha#11"}) {
		t.Fatalf("alice's pipelines = %v", res.ids())
	}

	fake.reset()
	res = callGLList(t, app.viewPipelines, map[string]any{"project": "group/alpha", "branch": "feat/x", "filter": sdk.FilterArg{Tokens: []sdk.FilterToken{glTok(fieldStatus, "=", "failed")}}}, m)
	_, rest = fake.calls()
	if !slices.Equal(rest, []string{"/api/v4/projects/group%2Falpha/pipelines?order_by=id&per_page=10&ref=feat%2Fx&sort=desc&status=failed"}) || !slices.Equal(res.ids(), []string{"group/alpha#11"}) {
		t.Fatalf("branch argument: REST %v rows %v", rest, res.ids())
	}
}

// A merge request card links the pipelines of its branch, whoever's merge
// request it is: with Mine active, the branch still lists its pipelines,
// Involves does not narrow them, and the other tokens do.
func TestGitLabPipelinesBranchArgumentListsEveryone(t *testing.T) {
	fake := newFilterFakeGitLab(t)
	app := newGLFilterTestApp(t, fake.srv.URL, "group/alpha", "group/beta")
	m := loadGLManifest(t)

	res := callGLList(t, app.viewPipelines, map[string]any{"project": "group/alpha", "branch": "docs/typo"}, m)
	gql, rest := fake.calls()
	if !slices.Equal(res.ids(), []string{"group/alpha#13"}) {
		t.Fatalf("pipelines of bob's branch under Mine = %v, want his pipeline", res.ids())
	}
	if len(gql) != 0 || !slices.Equal(rest, []string{"/api/v4/projects/group%2Falpha/pipelines?order_by=id&per_page=10&ref=docs%2Ftypo&sort=desc"}) {
		t.Fatalf("a branch argument needs no merge requests: %d GraphQL, REST %v", len(gql), rest)
	}
	if !slices.Equal(res.active(), []string{builtinMine}) || len(res.Filter.Tokens) != 1 || res.Filter.Tokens[0].Field != fieldInvolves {
		t.Fatalf("the block must show the stored filter: active %v tokens %+v", res.active(), res.Filter.Tokens)
	}

	res = callGLList(t, app.viewPipelines, map[string]any{"project": "group/alpha", "branch": "docs/typo", "filter": sdk.FilterArg{Tokens: []sdk.FilterToken{
		glTok(fieldInvolves, "=", sdk.FilterMe), glTok(fieldStatus, "=", "failed"),
	}}}, m)
	if len(res.Items) != 0 {
		t.Fatalf("Status still applies with a branch argument: rows %v", res.ids())
	}
}

func TestGitLabFilterValues(t *testing.T) {
	fake := newFilterFakeGitLab(t)
	app := newGLFilterTestApp(t, fake.srv.URL, "group/alpha", "group/beta")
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
		{mrsViewID, fieldAuthor, "", []string{sdk.FilterMe, "alice", "bob", "carol", "dev"}},
		{mrsViewID, fieldReviewer, "car", []string{"carol"}},
		{mrsViewID, fieldApprovedBy, "@d", []string{"dev"}},
		{mrsViewID, fieldAssignee, "one", []string{"dev"}},
		{pipelinesViewID, fieldUser, "", []string{sdk.FilterMe, "alice", "bob", "carol", "dev"}},
		{mrsViewID, fieldLabel, "", []string{"bug", "good first issue", "wip"}},
		{mrsViewID, fieldMilestone, "", []string{"Q1"}},
		{mrsViewID, fieldSourceBranch, "feat", []string{"feat/x", "feat/x-2"}},
		{pipelinesViewID, fieldBranch, "beta", []string{"feat/x-2", "main"}},
		{mrsViewID, fieldProject, "", []string{"group/alpha", "group/beta"}},
		{mrsViewID, fieldDraft, "", []string{"yes", "no"}},
		{pipelinesViewID, fieldStatus, "fail", []string{"failed"}},
		{pipelinesViewID, fieldSource, "merge", []string{"merge_request_event"}},
	}
	for _, tc := range cases {
		if got := values(tc.view, tc.field, tc.query); !slices.Equal(got, tc.want) {
			t.Fatalf("filter_values(%s, %s, %q) = %v, want %v", tc.view, tc.field, tc.query, got, tc.want)
		}
	}
	_, rest := fake.calls()
	slices.Sort(rest)
	want := []string{
		"/api/v4/projects/group%2Falpha/labels?per_page=100", "/api/v4/projects/group%2Falpha/members/all?per_page=100",
		"/api/v4/projects/group%2Falpha/milestones?state=active&per_page=100", "/api/v4/projects/group%2Falpha/repository/branches?per_page=100",
		"/api/v4/projects/group%2Fbeta/labels?per_page=100", "/api/v4/projects/group%2Fbeta/members/all?per_page=100",
		"/api/v4/projects/group%2Fbeta/milestones?state=active&per_page=100", "/api/v4/projects/group%2Fbeta/repository/branches?per_page=100",
	}
	if !slices.Equal(rest, want) {
		t.Fatalf("cold requests = %v, want one list per kind and project", rest)
	}
	fake.reset()
	for _, tc := range cases {
		_ = values(tc.view, tc.field, tc.query)
	}
	if gql, rest := fake.calls(); len(gql)+len(rest) != 0 {
		t.Fatalf("warm filter_values sent %d GraphQL and %v REST requests", len(gql), rest)
	}
	for _, bad := range []map[string]any{{"view": mrsViewID, "field": fieldUser}, {"view": "mr", "field": fieldAuthor}} {
		raw, _ := json.Marshal(bad)
		if _, err := app.filterValues(context.Background(), raw); !errors.Is(err, sdk.ErrBadFilter) {
			t.Fatalf("filter_values(%v) = %v, want bad_filter", bad, err)
		}
	}
}

func TestGitLabChipAndPipelinesOverlap(t *testing.T) {
	const delay = 150 * time.Millisecond
	projects := []string{"group/alpha", "group/beta", "group/gamma"}

	var (
		gqlActive    atomic.Int64
		restActive   atomic.Int64
		sawOverlap   atomic.Bool
		inFlight     atomic.Int64
		peakInFlight atomic.Int64
		gqlStatus    atomic.Int64
		rest429Proj  atomic.Value // "" | "group/gamma" | "*"
		mu           sync.Mutex
		gqlCount     int
		restPaths    []string
	)
	gqlStatus.Store(http.StatusOK)
	rest429Proj.Store("")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := peakInFlight.Load()
			if cur <= prev || peakInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		ep := r.URL.EscapedPath()
		isGQL := ep == "/api/graphql"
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
			mu.Lock()
			gqlCount++
			mu.Unlock()
			if st := int(gqlStatus.Load()); st != http.StatusOK {
				http.Error(w, `{"message":"Unauthorized"}`, st)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			fixtures := []fakeGLMRFixture{
				{IID: 1, Title: "Alpha MR", State: "opened", SourceBranch: "feat/a", TargetBranch: "main", WebURL: testURLA + "/group/alpha/-/merge_requests/1", UpdatedAt: "2026-12-19T10:15:00Z", ProjectPath: "group/alpha", Author: "dev"},
				{IID: 2, Title: "Beta MR", State: "opened", SourceBranch: "feat/b", TargetBranch: "main", WebURL: testURLA + "/group/beta/-/merge_requests/2", UpdatedAt: "2026-12-19T10:16:00Z", ProjectPath: "group/beta", Author: "alice", Reviewers: []string{"dev"}},
			}
			_ = json.NewEncoder(w).Encode(evalGitLabGraphQL(raw, "dev", fixtures, nil))
			return
		}
		mu.Lock()
		restPaths = append(restPaths, ep+"?"+r.URL.RawQuery)
		mu.Unlock()
		rest, ok := strings.CutPrefix(ep, "/api/v4/projects/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		rawID, kind, _ := strings.Cut(rest, "/")
		proj, _ := url.PathUnescape(rawID)
		if kind != "pipelines" {
			http.NotFound(w, r)
			return
		}
		if mode := rest429Proj.Load().(string); mode == "*" || mode == proj {
			http.Error(w, `{"message":"429 Too Many Requests"}`, http.StatusTooManyRequests)
			return
		}
		ref := "main"
		if proj == "group/alpha" {
			ref = "feat/a"
		}
		pls := []map[string]any{
			{"id": 100, "iid": 1, "name": "CI", "ref": ref, "sha": "abc123", "status": "success", "source": "push", "updated_at": "2026-12-19T10:10:00Z"},
		}
		_ = json.NewEncoder(w).Encode(pls)
	}))
	defer srv.Close()

	reset := func() {
		sawOverlap.Store(false)
		peakInFlight.Store(0)
		mu.Lock()
		gqlCount, restPaths = 0, nil
		mu.Unlock()
	}
	snapshot := func() (int, []string, bool, int64) {
		mu.Lock()
		defer mu.Unlock()
		return gqlCount, slices.Clone(restPaths), sawOverlap.Load(), peakInFlight.Load()
	}

	t.Run("cold chip overlaps MR and pipelines and warms mrs and pipelines", func(t *testing.T) {
		app := newGLFilterTestApp(t, srv.URL, projects...)
		reset()
		start := time.Now()
		if _, err := app.viewChip(context.Background(), nil); err != nil {
			t.Fatalf("viewChip: %v", err)
		}
		elapsed := time.Since(start)
		gql, rest, overlap, peak := snapshot()
		if !overlap {
			t.Fatal("expected GraphQL and REST to overlap on cold viewChip")
		}
		if elapsed >= 260*time.Millisecond {
			t.Fatalf("cold viewChip took %v, want < 260ms (sequential is >= 300ms)", elapsed)
		}
		if gql != 1 || len(rest) != 3 {
			t.Fatalf("got %d GraphQL and %d REST (%v), want 1 and 3", gql, len(rest), rest)
		}
		if peak > int64(maxProjectConcurrency) {
			t.Fatalf("peakInFlight = %d, exceeds %d", peak, maxProjectConcurrency)
		}

		// Warm mrs and pipelines after chip cost zero requests.
		reset()
		_ = callGLList(t, app.viewMRs, nil, nil)
		_ = callGLList(t, app.viewPipelines, nil, nil)
		if gql, rest, _, _ := snapshot(); gql+len(rest) != 0 {
			t.Fatalf("viewMRs+viewPipelines after viewChip made %d GraphQL and %d REST requests", gql, len(rest))
		}
	})

	t.Run("cold pipelines overlaps MR and pipelines", func(t *testing.T) {
		app := newGLFilterTestApp(t, srv.URL, projects...)
		reset()
		start := time.Now()
		list := callGLList(t, app.viewPipelines, nil, nil)
		elapsed := time.Since(start)
		gql, rest, overlap, peak := snapshot()
		if !overlap {
			t.Fatal("expected GraphQL and REST to overlap on cold viewPipelines")
		}
		if elapsed >= 260*time.Millisecond {
			t.Fatalf("cold viewPipelines took %v, want < 260ms (sequential is >= 300ms)", elapsed)
		}
		if gql != 1 || len(rest) != 3 {
			t.Fatalf("got %d GraphQL and %d REST, want 1 and 3", gql, len(rest))
		}
		if peak > int64(maxProjectConcurrency) {
			t.Fatalf("peakInFlight = %d, exceeds %d", peak, maxProjectConcurrency)
		}
		if len(list.Items) != 3 {
			t.Fatalf("viewPipelines got %d items, want 3", len(list.Items))
		}
	})

	t.Run("user=@me waits for viewer without overlap", func(t *testing.T) {
		app := newGLFilterTestApp(t, srv.URL, projects...)
		reset()
		raw, _ := json.Marshal(glFilterArg("", glTok(fieldInvolves, "=", sdk.FilterMe), glTok(fieldUser, "=", sdk.FilterMe)))
		if _, err := app.viewPipelines(context.Background(), raw); err != nil {
			t.Fatalf("viewPipelines user=@me: %v", err)
		}
		gql, rest, overlap, _ := snapshot()
		if overlap {
			t.Fatal("user=@me must wait for GraphQL viewer before sending REST")
		}
		if gql != 1 || len(rest) != 3 {
			t.Fatalf("got %d GraphQL and %d REST", gql, len(rest))
		}
		for _, p := range rest {
			if !strings.Contains(p, "username=dev") || strings.Contains(p, "@me") {
				t.Fatalf("expected resolved username=dev in %q", p)
			}
		}
	})

	t.Run("partial failure isolates 429 on one project", func(t *testing.T) {
		rest429Proj.Store("group/gamma")
		defer rest429Proj.Store("")
		app := newGLFilterTestApp(t, srv.URL, projects...)
		if _, err := app.viewChip(context.Background(), nil); err != nil {
			t.Fatalf("viewChip partial fail: %v", err)
		}
		list := callGLList(t, app.viewPipelines, nil, nil)
		if !slices.Equal(list.ids(), []string{"group/alpha#100", "group/beta#100"}) {
			t.Fatalf("viewPipelines partial ids = %v", list.ids())
		}
	})

	t.Run("whole failure on 401 GraphQL or 429 all projects", func(t *testing.T) {
		gqlStatus.Store(http.StatusUnauthorized)
		app := newGLFilterTestApp(t, srv.URL, projects...)
		if _, err := app.viewChip(context.Background(), nil); err == nil {
			t.Fatal("viewChip expected error on 401 GraphQL")
		}
		if _, err := app.viewPipelines(context.Background(), nil); err == nil {
			t.Fatal("viewPipelines expected error on 401 GraphQL")
		}
		gqlStatus.Store(http.StatusOK)
		rest429Proj.Store("*")
		defer rest429Proj.Store("")
		app2 := newGLFilterTestApp(t, srv.URL, projects...)
		if _, err := app2.viewChip(context.Background(), nil); err == nil {
			t.Fatal("viewChip expected error when all projects return 429")
		}
		if _, err := app2.viewPipelines(context.Background(), nil); err == nil {
			t.Fatal("viewPipelines expected error when all projects return 429")
		}
	})
}
