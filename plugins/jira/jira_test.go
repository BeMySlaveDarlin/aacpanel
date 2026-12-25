package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/plugin"
	"aacpanel/plugins/sdk"
)

const (
	testBaseURL = "https://acme.atlassian.net"
	testEmail   = "dev@acme.example"
	testToken   = "jira-api-token-secret-123"
)

var (
	sharedBinOnce sync.Once
	sharedBinDir  string
	sharedBinPath string
	sharedBinErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedBinDir != "" {
		_ = os.RemoveAll(sharedBinDir)
	}
	os.Exit(code)
}

func sharedServerBin(t *testing.T) string {
	t.Helper()
	sharedBinOnce.Do(func() {
		sharedBinDir, sharedBinErr = os.MkdirTemp("", "aacp-jira-bin-")
		if sharedBinErr != nil {
			return
		}
		sharedBinPath = filepath.Join(sharedBinDir, "server")
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", sharedBinPath, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			sharedBinErr = fmt.Errorf("go build failed: %v\n%s", err, out)
		}
	})
	if sharedBinErr != nil {
		t.Fatal(sharedBinErr)
	}
	return sharedBinPath
}

func buildReproducible(t *testing.T, outPath string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", outPath, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func copyPluginDir(t *testing.T, binaryPath string) string {
	t.Helper()
	dst := t.TempDir()
	for _, rel := range []string{"aacpanel-plugin.json", "icon.svg", "icons/task.svg"} {
		raw, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binDst := filepath.Join(dst, "bin", "server")
	if err := os.MkdirAll(filepath.Dir(binDst), 0o755); err != nil {
		t.Fatal(err)
	}
	rawBin, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binDst, rawBin, 0o755); err != nil {
		t.Fatal(err)
	}
	return dst
}

type fakeJiraServer struct {
	srv *httptest.Server

	mu                 sync.Mutex
	issues             []jiraIssue
	projects           []jiraProject
	projStatuses       map[string][]jiraProjectIssueTypeStatuses
	allStatuses        []jiraStatus
	transitionsByIssue map[string][]jiraTransition
	lastTransitionPost map[string]any
	lastCommentPost    map[string]any
	searchPages        map[string]jiraSearchJQLResp
	searchCalls        int
	totalCalls         int
	legacySearchCalls  atomic.Int64
	searchTokens       []string
	lastJQL            string
	return429          bool
	retryAfter         string
	forbid             bool
	failNonAdvancing   bool
	searchPageSize     int
	pathCalls          map[string]int
	users              []jiraUser
	userQueries        []url.Values
	labels             []string
	priorities         []jiraPriority
	issueTypes         []jiraIssueType
	// boards are the agile boards by projectKeyOrId, "" for every board;
	// boardConfigs the board configurations by board id; a non-zero
	// agileStatus answers every agile request with that status.
	boards       map[string][]jiraBoard
	boardConfigs map[string]jiraBoardConfig
	agileStatus  int
	boardQueries []url.Values
}

func (f *fakeJiraServer) calls(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pathCalls[path]
}

func (f *fakeJiraServer) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.totalCalls
}

func (f *fakeJiraServer) jql() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastJQL
}

func statusTodo() jiraStatus {
	return jiraStatus{ID: "10001", Name: "To Do", StatusCategory: jiraStatusCategory{ID: 2, Key: "new", Name: "To Do"}}
}

func statusInProgress() jiraStatus {
	return jiraStatus{ID: "10002", Name: "In Progress", StatusCategory: jiraStatusCategory{ID: 4, Key: "indeterminate", Name: "In Progress"}}
}

func statusReview() jiraStatus {
	return jiraStatus{ID: "10003", Name: "In Review", StatusCategory: jiraStatusCategory{ID: 4, Key: "indeterminate", Name: "In Progress"}}
}

func statusDone() jiraStatus {
	return jiraStatus{ID: "10004", Name: "Done", StatusCategory: jiraStatusCategory{ID: 3, Key: "done", Name: "Done"}}
}

func newFakeJiraServer(t *testing.T) *fakeJiraServer {
	t.Helper()
	stTodo := statusTodo()
	stProg := statusInProgress()
	stRev := statusReview()
	stDone := statusDone()

	descADF := json.RawMessage(`{
		"type": "doc",
		"version": 1,
		"content": [
			{"type": "heading", "attrs": {"level": 2}, "content": [{"type": "text", "text": "Summary"}]},
			{"type": "paragraph", "content": [
				{"type": "text", "text": "Fix ", "marks": []},
				{"type": "text", "text": "pagination", "marks": [{"type": "strong"}]},
				{"type": "text", "text": " for "},
				{"type": "mention", "attrs": {"id": "u-1", "text": "alice"}},
				{"type": "text", "text": " see "},
				{"type": "text", "text": "docs", "marks": [{"type": "link", "attrs": {"href": "https://example.com/docs"}}]},
				{"type": "text", "text": " due "},
				{"type": "date", "attrs": {"timestamp": "1766361600000"}},
				{"type": "text", "text": " "},
				{"type": "status", "attrs": {"text": "READY"}}
			]},
			{"type": "bulletList", "content": [
				{"type": "listItem", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Use nextPageToken"}]}]},
				{"type": "listItem", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Cap at 500 issues"}]}]}
			]},
			{"type": "codeBlock", "attrs": {"language": "go"}, "content": [{"type": "text", "text": "resp.NextPageToken = \"\""}]},
			{"type": "table", "content": [
				{"type": "tableRow", "content": [
					{"type": "tableHeader", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Field"}]}]},
					{"type": "tableHeader", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Value"}]}]}
				]},
				{"type": "tableRow", "content": [
					{"type": "tableCell", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Key"}]}]},
					{"type": "tableCell", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "LMS-101"}]}]}
				]}
			]}
		]
	}`)

	commentADF := json.RawMessage(`{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"First comment"}]}]}`)

	f := &fakeJiraServer{
		projects: []jiraProject{
			{ID: "p1", Key: "LMS", Name: "Learning Platform", Style: "classic"},
			{ID: "p2", Key: "OPS", Name: "Operations", Style: "next-gen"},
			{ID: "p3", Key: "OLD", Name: "Archived", Archived: true},
		},
		projStatuses: map[string][]jiraProjectIssueTypeStatuses{
			"LMS": {
				{ID: "it1", Name: "Task", Statuses: []jiraStatus{stTodo, stProg, stDone}},
				{ID: "it2", Name: "Bug", Statuses: []jiraStatus{stTodo, stProg, stRev, stDone}},
			},
			"OPS": {
				{ID: "it3", Name: "Story", Statuses: []jiraStatus{stTodo, stRev, stDone}},
			},
		},
		allStatuses: []jiraStatus{stTodo, stProg, stRev, stDone},
		issues: []jiraIssue{
			{
				ID:  "101",
				Key: "LMS-101",
				Fields: jiraIssueFields{
					Summary:     "Migrate JQL search pagination",
					Description: descADF,
					Status:      &stProg,
					IssueType:   &jiraIssueType{Name: "Task"},
					Priority:    &jiraPriority{Name: "High"},
					Assignee:    &jiraUser{AccountID: "acc-1", DisplayName: "Alice Dev"},
					Reporter:    &jiraUser{AccountID: "acc-2", DisplayName: "Bob Lead"},
					DueDate:     "2026-12-01",
					Labels:      []string{"backend", "api"},
					Project:     &jiraProject{Key: "LMS", Name: "Learning Platform"},
					Updated:     "2026-12-22T01:00:00Z",
					Comment: &jiraCommentList{
						Total: 1,
						Comments: []jiraComment{
							{
								ID:      "c-1",
								Author:  &jiraUser{AccountID: "acc-2", DisplayName: "Bob Lead"},
								Body:    commentADF,
								Created: "2026-12-21T12:00:00Z",
							},
						},
					},
				},
			},
			{
				ID:  "102",
				Key: "OPS-202",
				Fields: jiraIssueFields{
					Summary:   "Check alert routing",
					Status:    &stTodo,
					IssueType: &jiraIssueType{Name: "Bug"},
					Priority:  &jiraPriority{Name: "Medium"},
					Assignee:  &jiraUser{AccountID: "acc-1", DisplayName: "Alice Dev"},
					DueDate:   "2027-01-15",
					Project:   &jiraProject{Key: "OPS", Name: "Operations"},
					Updated:   "2026-12-22T00:30:00Z",
				},
			},
		},
		transitionsByIssue: map[string][]jiraTransition{
			"LMS-101": {
				{
					ID:   "tr-review",
					Name: "Send to Review",
					To:   stRev,
				},
				{
					ID:   "tr-done",
					Name: "Close Issue",
					To:   stDone,
					Fields: map[string]jiraTransitionField{
						"resolution": {
							Required: true,
							Name:     "Resolution",
							Key:      "resolution",
							Schema:   jiraFieldSchema{Type: "resolution", System: "resolution"},
							AllowedValues: []jiraAllowedValue{
								{ID: "10000", Name: "Done"},
								{ID: "10001", Name: "Won't Do"},
							},
						},
						"comment": {
							Required: true,
							Name:     "Comment",
							Key:      "comment",
							Schema:   jiraFieldSchema{Type: "string", System: "comment"},
						},
						"customfield_10042": {
							Required: true,
							Name:     "Story Points",
							Key:      "customfield_10042",
							Schema:   jiraFieldSchema{Type: "number", Custom: "com.atlassian.jira.plugin.system.customfieldtypes:float"},
						},
						"priority": {
							Required:        true,
							HasDefaultValue: true,
							Name:            "Priority",
							Key:             "priority",
							Schema:          jiraFieldSchema{Type: "priority", System: "priority"},
						},
					},
				},
				{
					ID:   "tr-assign",
					Name: "Hand Off",
					To:   stTodo,
					Fields: map[string]jiraTransitionField{
						"assignee": {
							Required: true,
							Name:     "Assignee",
							Key:      "assignee",
							Schema:   jiraFieldSchema{Type: "user", System: "assignee"},
						},
					},
				},
			},
		},
		searchPageSize: 1,
		pathCalls:      make(map[string]int),
		users: []jiraUser{
			{AccountID: "acc-1", DisplayName: "Alice Dev", Email: testEmail},
			{AccountID: "acc-2", DisplayName: "Bob Lead"},
			{AccountID: "acc-3", DisplayName: "Carol Ops", Email: "carol@acme.example"},
		},
		labels:     []string{"backend", "api", "frontend"},
		priorities: []jiraPriority{{ID: "1", Name: "Highest"}, {ID: "2", Name: "High"}, {ID: "3", Name: "Medium"}},
		issueTypes: []jiraIssueType{{ID: "1", Name: "Task"}, {ID: "2", Name: "Bug"}, {ID: "3", Name: "Task"}, {ID: "4", Name: "Story"}},
	}

	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeJiraServer) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	f.mu.Lock()
	f.totalCalls++
	f.pathCalls[r.URL.Path]++
	forbid := f.forbid
	return429 := f.return429
	retryAfter := f.retryAfter
	f.mu.Unlock()

	if r.URL.Path == "/rest/api/3/search" {
		f.legacySearchCalls.Add(1)
		http.Error(w, `{"errorMessages":["legacy search removed"]}`, http.StatusGone)
		return
	}

	user, pass, ok := r.BasicAuth()
	if !ok || user != testEmail || pass != testToken {
		http.Error(w, `{"errorMessages":["unauthorized"]}`, http.StatusUnauthorized)
		return
	}
	if forbid {
		http.Error(w, `{"errorMessages":["unexpected HTTP call"]}`, http.StatusInternalServerError)
		return
	}
	if return429 {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errorMessages":["rate limit exceeded"]}`))
		return
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/search/jql":
		var req struct {
			JQL           string   `json:"jql"`
			Fields        []string `json:"fields"`
			MaxResults    int      `json:"maxResults"`
			NextPageToken string   `json:"nextPageToken"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.searchCalls++
		f.lastJQL = req.JQL
		f.searchTokens = append(f.searchTokens, req.NextPageToken)
		nonAdv := f.failNonAdvancing
		pageSize := f.searchPageSize
		issues := slices.Clone(f.issues)
		f.mu.Unlock()

		if nonAdv {
			_ = json.NewEncoder(w).Encode(jiraSearchJQLResp{Issues: issues[:min(1, len(issues))], NextPageToken: "stuck-tok", IsLast: false})
			return
		}
		if pageSize <= 0 {
			pageSize = len(issues)
			if pageSize == 0 {
				pageSize = 1
			}
		}
		start := 0
		if req.NextPageToken != "" {
			if idx, err := strconv.Atoi(strings.TrimPrefix(req.NextPageToken, "tok-")); err == nil {
				start = idx
			}
		}
		if start >= len(issues) {
			_ = json.NewEncoder(w).Encode(jiraSearchJQLResp{Issues: []jiraIssue{}, IsLast: true})
			return
		}
		end := min(len(issues), start+pageSize)
		resp := jiraSearchJQLResp{Issues: issues[start:end], IsLast: end >= len(issues)}
		if end < len(issues) {
			resp.NextPageToken = fmt.Sprintf("tok-%d", end)
		}
		_ = json.NewEncoder(w).Encode(resp)

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/myself":
		_ = json.NewEncoder(w).Encode(jiraUser{AccountID: "acc-1", DisplayName: "Alice Dev", Email: testEmail})

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/project/search":
		f.mu.Lock()
		projects := slices.Clone(f.projects)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(jiraProjectSearchResp{StartAt: 0, MaxResults: 50, Total: len(projects), IsLast: true, Values: projects})

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/3/project/") && strings.HasSuffix(r.URL.Path, "/statuses"):
		trimmed := strings.TrimPrefix(r.URL.Path, "/rest/api/3/project/")
		pk := strings.TrimSuffix(trimmed, "/statuses")
		f.mu.Lock()
		groups := f.projStatuses[pk]
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(groups)

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/user/assignable/multiProjectSearch":
		q := strings.ToLower(r.URL.Query().Get("query"))
		f.mu.Lock()
		f.userQueries = append(f.userQueries, r.URL.Query())
		var found []jiraUser
		for _, u := range f.users {
			if strings.Contains(strings.ToLower(u.DisplayName), q) {
				found = append(found, u)
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(found)

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/label":
		f.mu.Lock()
		labels := slices.Clone(f.labels)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(jiraPage[string]{MaxResults: 1000, Total: len(labels), IsLast: true, Values: labels})

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/priority/search":
		f.mu.Lock()
		prios := slices.Clone(f.priorities)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(jiraPage[jiraPriority]{MaxResults: 100, Total: len(prios), IsLast: true, Values: prios})

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issuetype":
		f.mu.Lock()
		types := slices.Clone(f.issueTypes)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(types)

	case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/status":
		f.mu.Lock()
		all := slices.Clone(f.allStatuses)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(all)

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/agile/1.0/board"):
		f.handleAgile(w, r)

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/") && strings.HasSuffix(r.URL.Path, "/transitions"):
		key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/"), "/transitions")
		expand := r.URL.Query().Get("expand")
		f.mu.Lock()
		trs := slices.Clone(f.transitionsByIssue[key])
		f.mu.Unlock()
		if !strings.Contains(expand, "transitions.fields") {
			for i := range trs {
				trs[i].Fields = nil
			}
		}
		_ = json.NewEncoder(w).Encode(jiraTransitionsResp{Transitions: trs})

	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/") && strings.HasSuffix(r.URL.Path, "/transitions"):
		key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/"), "/transitions")
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		f.mu.Lock()
		f.lastTransitionPost = payload
		if trObj, ok := payload["transition"].(map[string]any); ok {
			id, _ := trObj["id"].(string)
			for _, tr := range f.transitionsByIssue[key] {
				if tr.ID == id {
					st := tr.To
					for i := range f.issues {
						if f.issues[i].Key == key {
							f.issues[i].Fields.Status = &st
						}
					}
					break
				}
			}
		}
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/") && strings.HasSuffix(r.URL.Path, "/comment"):
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		f.mu.Lock()
		f.lastCommentPost = payload
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"c-new"}`))

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/"):
		key := strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/")
		f.mu.Lock()
		var found *jiraIssue
		for i := range f.issues {
			if f.issues[i].Key == key {
				cp := f.issues[i]
				found = &cp
				break
			}
		}
		f.mu.Unlock()
		if found == nil {
			http.Error(w, `{"errorMessages":["issue not found"]}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(found)

	default:
		http.Error(w, `{"errorMessages":["unhandled path"]}`, http.StatusNotFound)
	}
}

// handleAgile answers the board list one page at a time and a board's
// configuration, or every agile request with agileStatus when it is set.
func (f *fakeJiraServer) handleAgile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	boardID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/agile/1.0/board/"), "/configuration")
	f.mu.Lock()
	status := f.agileStatus
	boards := slices.Clone(f.boards[q.Get("projectKeyOrId")])
	cfg, hasCfg := f.boardConfigs[boardID]
	if r.URL.Path == "/rest/agile/1.0/board" {
		f.boardQueries = append(f.boardQueries, q)
	}
	f.mu.Unlock()

	if status != 0 {
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "60")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"errorMessages":["agile API refused the request"]}`))
		return
	}
	if r.URL.Path == "/rest/agile/1.0/board" {
		start, _ := strconv.Atoi(q.Get("startAt"))
		size, _ := strconv.Atoi(q.Get("maxResults"))
		start = min(start, len(boards))
		end := min(len(boards), start+size)
		_ = json.NewEncoder(w).Encode(jiraPage[jiraBoard]{StartAt: start, MaxResults: size, Total: len(boards), IsLast: end >= len(boards), Values: boards[start:end]})
		return
	}
	if !hasCfg || !strings.HasSuffix(r.URL.Path, "/configuration") {
		http.Error(w, `{"errorMessages":["board not found"]}`, http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(cfg)
}

func startJira(t *testing.T, pluginDir, apiURL, token string, settings map[string]any, stateDir string, sessions []action.PluginSessionInfo) (*plugin.Client, string) {
	t.Helper()
	if stateDir == "" {
		stateDir = t.TempDir()
	}
	secretsDir := t.TempDir()
	if token != "" {
		if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte(token), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctxFile := filepath.Join(t.TempDir(), "context.json")
	payload := struct {
		action.PluginContext
		Settings map[string]any `json:"settings"`
	}{
		PluginContext: action.PluginContext{
			ContourID:   2,
			ContourName: "algo",
			Sessions:    sessions,
		},
		Settings: settings,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctxFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"AACP_PLUGIN_ID=jira",
		"AACP_PLUGIN_INSTANCE=jira_algo",
		"AACP_PLUGIN_CONTOUR=algo",
		"AACP_PLUGIN_STATE_DIR=" + stateDir,
		"AACP_PLUGIN_SECRETS_DIR=" + secretsDir,
		"AACP_PLUGIN_CONTEXT_FILE=" + ctxFile,
		envAPIBase + "=" + apiURL,
	}
	client, err := plugin.Start(context.Background(), plugin.ClientOptions{
		Dir:            pluginDir,
		Command:        []string{"bin/server"},
		RequestTimeout: 10 * time.Second,
		ExtraEnv:       env,
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, stateDir
}

func newInProcessApp(t *testing.T, fake *fakeJiraServer, settings map[string]any, stateDir string) (*jiraPlugin, func(*time.Time)) {
	t.Helper()
	if stateDir == "" {
		stateDir = t.TempDir()
	}
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, "token"), []byte(testToken), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvStateDir, stateDir)
	t.Setenv(sdk.EnvSecretsDir, secretsDir)
	t.Setenv(envAPIBase, fake.srv.URL)

	nowVal := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	jc := newJiraClient()
	jc.now = func() time.Time { return nowVal }
	app := newJiraPlugin(&sdk.ContourContext{
		ContourID:   2,
		ContourName: "algo",
		Settings:    settings,
		Sessions: []sdk.SessionContext{
			{Name: "lms-work", Branch: "feat/LMS-101-jql"},
		},
	}, jc, issueCacheTTL)
	app.metaCache = sdk.NewCache(metaCacheTTL)
	return app, func(next *time.Time) { nowVal = *next }
}

func TestJiraManifestReconcileAndReproducibleBuild(t *testing.T) {
	bin1 := sharedServerBin(t)
	bin2 := filepath.Join(t.TempDir(), "server2")
	buildReproducible(t, bin2)
	if sha256File(t, bin1) != sha256File(t, bin2) {
		t.Fatal("jira plugin binary is not reproducible across builds")
	}

	pluginDir := copyPluginDir(t, bin1)
	m, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.ID != "jira" || m.APIVersion != 1 {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}

	fake := newFakeJiraServer(t)
	fake.mu.Lock()
	fake.forbid = true
	fake.mu.Unlock()

	client, _ := startJira(t, pluginDir, fake.srv.URL, testToken, map[string]any{
		"baseUrl": testBaseURL,
		"email":   testEmail,
	}, "", nil)
	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if err := plugin.ReconcileTools(m, tools); err != nil {
		t.Fatalf("ReconcileTools: %v", err)
	}
	if fake.totalCalls != 0 {
		t.Fatalf("expected 0 HTTP calls during ListTools, got %d", fake.totalCalls)
	}
}

func TestJiraBoardPaginationColumnsAndSearchEndpoint(t *testing.T) {
	fake := newFakeJiraServer(t)
	app, _ := newInProcessApp(t, fake, map[string]any{
		"baseUrl":  testBaseURL,
		"email":    testEmail,
		"projects": []string{"LMS", "OPS"},
	}, "")
	m, err := plugin.LoadManifest(".")
	if err != nil {
		t.Fatal(err)
	}

	res, err := app.viewBoard(context.Background(), nil)
	if err != nil || res.IsError {
		t.Fatalf("viewBoard failed: res=%+v err=%v", res, err)
	}
	raw, _ := json.Marshal(res.Structured)
	if err := plugin.ValidateViewForManifest(m, plugin.KindBoard, raw); err != nil {
		t.Fatalf("board schema validation failed: %v", err)
	}
	if fake.legacySearchCalls.Load() != 0 {
		t.Fatalf("legacy /rest/api/3/search called %d times", fake.legacySearchCalls.Load())
	}
	if fake.searchCalls != 2 || !slices.Equal(fake.searchTokens, []string{"", "tok-1"}) {
		t.Fatalf("expected 2 paginated search/jql calls with tok-1, got calls=%d tokens=%v", fake.searchCalls, fake.searchTokens)
	}
	if !strings.Contains(fake.lastJQL, `project in ("LMS", "OPS")`) {
		t.Fatalf("unexpected JQL: %q", fake.lastJQL)
	}

	var board struct {
		Columns []struct {
			ID    string           `json:"id"`
			Title string           `json:"title"`
			Cards []map[string]any `json:"cards"`
		} `json:"columns"`
	}
	_ = json.Unmarshal(raw, &board)
	colIDs := make([]string, len(board.Columns))
	for i, c := range board.Columns {
		colIDs[i] = c.ID
	}
	// Deduplicated across LMS Task/Bug and OPS Story, with Done last and empty.
	wantOrder := []string{"10001", "10002", "10003", "10004"}
	if !slices.Equal(colIDs, wantOrder) {
		t.Fatalf("columns = %v, want %v", colIDs, wantOrder)
	}
	if len(board.Columns[3].Cards) != 0 {
		t.Fatalf("Done column must stay empty as drop target, got %+v", board.Columns[3].Cards)
	}
	if len(board.Columns[1].Cards) != 1 || board.Columns[1].Cards[0]["key"] != "LMS-101" {
		t.Fatalf("expected LMS-101 in In Progress, got %+v", board.Columns[1].Cards)
	}
	rel := board.Columns[1].Cards[0]["relations"].(map[string]any)
	if rel["branch"] != "feat/LMS-101-jql" || rel["externalKey"] != "LMS-101" {
		t.Fatalf("unexpected card relations: %+v", rel)
	}

	// Warm chip right after board issues 0 additional HTTP calls.
	beforeChip := fake.totalCalls
	chipRes, err := app.viewChip(context.Background(), nil)
	if err != nil || chipRes.IsError {
		t.Fatalf("viewChip failed: res=%+v err=%v", chipRes, err)
	}
	chipRaw, _ := json.Marshal(chipRes.Structured)
	if err := plugin.ValidateViewForManifest(m, plugin.KindChip, chipRaw); err != nil {
		t.Fatalf("chip schema validation failed: %v", err)
	}
	if fake.totalCalls != beforeChip {
		t.Fatalf("expected 0 HTTP calls for warm viewChip, got %d", fake.totalCalls-beforeChip)
	}
	chipObj := chipRes.Structured.(map[string]any)
	if chipObj["tone"] != "bad" {
		t.Fatalf("expected bad chip tone for overdue issue, got %+v", chipObj)
	}

	// Explicit chipStatuses narrows counter to non-overdue status.
	app.ctx.Settings["chipStatuses"] = []string{"10001"}
	chipFiltered, err := app.viewChip(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if chipFiltered.Structured.(map[string]any)["tone"] != "ok" {
		t.Fatalf("expected ok chip tone for status 10001, got %+v", chipFiltered.Structured)
	}

	// Non-advancing nextPageToken returns error instead of looping.
	fake.mu.Lock()
	fake.failNonAdvancing = true
	fake.mu.Unlock()
	if _, err := app.jira.SearchJQL(context.Background(), testBaseURL, testEmail, "assignee = currentUser()", []string{"summary"}, 50); err == nil {
		t.Fatal("expected error for non-advancing nextPageToken")
	}
}

func TestJiraMoveIssueDirectNeedsRetryAndUnsupported(t *testing.T) {
	fake := newFakeJiraServer(t)
	app, _ := newInProcessApp(t, fake, map[string]any{
		"baseUrl": testBaseURL,
		"email":   testEmail,
	}, "")

	// 1. Direct transition without required fields succeeds immediately.
	directRes, err := app.actionMoveIssue(context.Background(), json.RawMessage(`{"issueKey":"LMS-101","statusId":"10003"}`))
	if err != nil || directRes.IsError || directRes.Structured != nil {
		t.Fatalf("direct move failed: res=%+v err=%v", directRes, err)
	}
	if fake.lastTransitionPost == nil {
		t.Fatal("expected POST /transitions for direct move")
	}

	// 2. Transition with required resolution + comment + number (skipping default priority) returns needs.
	needsRes, err := app.actionMoveIssue(context.Background(), json.RawMessage(`{"issueKey":"LMS-101","transitionId":"tr-done"}`))
	if err != nil || needsRes.IsError || needsRes.Structured == nil {
		t.Fatalf("expected non-error needs response, got res=%+v err=%v", needsRes, err)
	}
	needsRaw, _ := json.Marshal(needsRes.Structured)
	if err := plugin.ValidateNeeds(needsRaw); err != nil {
		t.Fatalf("needs payload failed ValidateNeeds: %v\n%s", err, needsRaw)
	}
	var needsEnv struct {
		Needs struct {
			Title       string `json:"title"`
			InputSchema struct {
				Required   []string       `json:"required"`
				Properties map[string]any `json:"properties"`
			} `json:"inputSchema"`
		} `json:"needs"`
	}
	_ = json.Unmarshal(needsRaw, &needsEnv)
	if needsEnv.Needs.Title != "Close Issue" {
		t.Fatalf("unexpected needs title: %q", needsEnv.Needs.Title)
	}
	if _, hasDefaultField := needsEnv.Needs.InputSchema.Properties["priority"]; hasDefaultField {
		t.Fatal("field with hasDefaultValue=true must not be requested")
	}
	if !slices.Equal(needsEnv.Needs.InputSchema.Required, []string{"resolution", "customfield_10042", "comment"}) {
		t.Fatalf("unexpected required order: %v", needsEnv.Needs.InputSchema.Required)
	}

	// 3. Retry with fields executes transition and sends ADF comment update.
	retryArgs := `{"issueKey":"LMS-101","transitionId":"tr-done","fields":{"resolution":"10000","comment":"Shipped\nVerified","customfield_10042":3}}`
	doneRes, err := app.actionMoveIssue(context.Background(), json.RawMessage(retryArgs))
	if err != nil || doneRes.IsError {
		t.Fatalf("retry move failed: res=%+v err=%v", doneRes, err)
	}
	postedFields, _ := fake.lastTransitionPost["fields"].(map[string]any)
	resObj, _ := postedFields["resolution"].(map[string]any)
	if resObj["id"] != "10000" || postedFields["customfield_10042"] != float64(3) {
		t.Fatalf("unexpected posted fields: %+v", fake.lastTransitionPost)
	}
	updObj, _ := fake.lastTransitionPost["update"].(map[string]any)
	commentOps, _ := updObj["comment"].([]any)
	if len(commentOps) != 1 {
		t.Fatalf("expected ADF comment update, got %+v", fake.lastTransitionPost)
	}

	// 4. Unsupported required field returns error with browse URL.
	_, err = app.actionMoveIssue(context.Background(), json.RawMessage(`{"issueKey":"LMS-101","transitionId":"tr-assign"}`))
	if err == nil || !strings.Contains(err.Error(), "Assignee") || !strings.Contains(err.Error(), "https://acme.atlassian.net/browse/LMS-101") {
		t.Fatalf("expected unsupported-field error with browse URL, got: %v", err)
	}
}

func TestJiraIssueCardADFAndComment(t *testing.T) {
	fake := newFakeJiraServer(t)
	app, _ := newInProcessApp(t, fake, map[string]any{
		"baseUrl": testBaseURL,
		"email":   testEmail,
	}, "")
	m, err := plugin.LoadManifest(".")
	if err != nil {
		t.Fatal(err)
	}

	res, err := app.viewIssue(context.Background(), json.RawMessage(`{"issueKey":"LMS-101"}`))
	if err != nil || res.IsError {
		t.Fatalf("viewIssue failed: res=%+v err=%v", res, err)
	}
	raw, _ := json.Marshal(res.Structured)
	if err := plugin.ValidateViewForManifest(m, plugin.KindCard, raw); err != nil {
		t.Fatalf("card schema validation failed: %v", err)
	}
	card := res.Structured.(map[string]any)
	md := card["markdown"].(string)
	for _, want := range []string{"## Summary", "**pagination**", "@alice", "[docs](https://example.com/docs)", "2025-12-22", "[READY]", "- Use nextPageToken", "```go", "| Field | Value |"} {
		if !strings.Contains(md, want) {
			t.Errorf("ADF markdown missing %q:\n%s", want, md)
		}
	}

	if _, err := app.actionCommentIssue(context.Background(), json.RawMessage(`{"issueKey":"LMS-101","body":"Line 1\nLine 2\n\nPara 2"}`)); err != nil {
		t.Fatalf("comment_issue failed: %v", err)
	}
	bodyADF, _ := fake.lastCommentPost["body"].(map[string]any)
	content, _ := bodyADF["content"].([]any)
	if bodyADF["type"] != "doc" || len(content) != 2 {
		t.Fatalf("unexpected ADF comment payload: %+v", fake.lastCommentPost)
	}
}

func TestJiraPollEventsOptionsDiskCacheAnd429(t *testing.T) {
	fake := newFakeJiraServer(t)
	stateDir := t.TempDir()
	app, setNow := newInProcessApp(t, fake, map[string]any{
		"baseUrl":  testBaseURL,
		"email":    testEmail,
		"projects": []string{"LMS"},
	}, stateDir)

	// 1. Options tools.
	projRes, err := app.listProjects(context.Background(), nil)
	if err != nil {
		t.Fatalf("listProjects: %v", err)
	}
	projRaw, _ := json.Marshal(projRes.Structured)
	if err := plugin.ValidateOptions(projRaw); err != nil {
		t.Fatalf("listProjects schema: %v", err)
	}
	if !strings.Contains(string(projRaw), `"suggested":true`) {
		t.Fatalf("expected LMS suggested from branch, got %s", projRaw)
	}

	stRes, err := app.listStatuses(context.Background(), nil)
	if err != nil {
		t.Fatalf("listStatuses: %v", err)
	}
	stRaw, _ := json.Marshal(stRes.Structured)
	if err := plugin.ValidateOptions(stRaw); err != nil {
		t.Fatalf("listStatuses schema: %v", err)
	}

	// Disk cache persists myself/projects/statuses without storing raw secret.
	if _, err := app.loadMyself(context.Background(), testBaseURL, testEmail); err != nil {
		t.Fatalf("loadMyself: %v", err)
	}
	rawState, err := os.ReadFile(filepath.Join(stateDir, stateFileName))
	if err != nil {
		t.Fatalf("state.json missing: %v", err)
	}
	if strings.Contains(string(rawState), testToken) {
		t.Fatal("raw API token leaked into state.json")
	}

	// 2. Poll events: initial seed 0, new issue assigned, external move reported, self-move suppressed.
	p0, err := app.pollEvents(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p0Raw, _ := json.Marshal(p0.Structured)
	if err := plugin.ValidateEvents(p0Raw); err != nil {
		t.Fatal(err)
	}
	if len(p0.Structured.(map[string]any)["events"].([]map[string]any)) != 0 {
		t.Fatalf("initial poll must emit 0 events: %+v", p0.Structured)
	}

	app.recordSelfMove("OPS-202", "10002")
	fake.mu.Lock()
	stProg := statusInProgress()
	stRev := statusReview()
	stTodo := statusTodo()
	fake.issues[0].Fields.Status = &stRev
	fake.issues[1].Fields.Status = &stProg
	fake.issues = append(fake.issues, jiraIssue{
		ID:  "103",
		Key: "LMS-103",
		Fields: jiraIssueFields{
			Summary: "New assigned issue",
			Status:  &stTodo,
			Project: &jiraProject{Key: "LMS"},
		},
	})
	fake.mu.Unlock()

	p1, err := app.pollEvents(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	p1Raw, _ := json.Marshal(p1.Structured)
	if err := plugin.ValidateEvents(p1Raw); err != nil {
		t.Fatal(err)
	}
	evs := p1.Structured.(map[string]any)["events"].([]map[string]any)
	if len(evs) != 2 {
		t.Fatalf("expected 2 events (LMS-103 assigned, LMS-101 moved, OPS-202 suppressed), got %+v", evs)
	}

	// 3. HTTP 429 returns stale board and suppresses requests during Retry-After.
	if _, err := app.viewBoard(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	app.invalidateIssueCache()
	fake.mu.Lock()
	fake.return429 = true
	fake.retryAfter = "60"
	callsBefore := fake.totalCalls
	fake.mu.Unlock()

	staleBoard, err := app.viewBoard(context.Background(), nil)
	if err != nil || !strings.Contains(staleBoard.Summary, "stale") {
		t.Fatalf("expected stale board on 429, got res=%+v err=%v", staleBoard, err)
	}
	callsAfter429 := fake.totalCalls
	if callsAfter429-callsBefore != 1 {
		t.Fatalf("expected 1 call hitting 429, got %d", callsAfter429-callsBefore)
	}
	if _, err := app.viewBoard(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if fake.totalCalls != callsAfter429 {
		t.Fatalf("expected 0 calls during Retry-After cooldown, got %d", fake.totalCalls-callsAfter429)
	}

	// Recovery after Retry-After expiry.
	fake.mu.Lock()
	fake.return429 = false
	fake.mu.Unlock()
	later := time.Date(2026, 12, 22, 10, 2, 0, 0, time.UTC)
	setNow(&later)
	fresh, err := app.viewBoard(context.Background(), nil)
	if err != nil || strings.Contains(fresh.Summary, "stale") {
		t.Fatalf("expected fresh board after cooldown, got res=%+v err=%v", fresh, err)
	}
}

func TestJiraSubprocessBoardCardNeedsAndEvents(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	m, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	fake := newFakeJiraServer(t)
	client, _ := startJira(t, pluginDir, fake.srv.URL, testToken, map[string]any{
		"baseUrl":  testBaseURL,
		"email":    testEmail,
		"projects": []string{"LMS", "OPS"},
	}, "", []action.PluginSessionInfo{
		{Name: "lms-work", Branch: "feat/LMS-101-jql"},
	})
	ctx := context.Background()

	boardRes, err := client.CallTool(ctx, "view_board", nil)
	if err != nil || boardRes.IsError {
		t.Fatalf("subprocess view_board failed: res=%+v err=%v", boardRes, err)
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindBoard, boardRes.StructuredContent); err != nil {
		t.Fatalf("subprocess view_board schema: %v", err)
	}

	issueRes, err := client.CallTool(ctx, "view_issue", map[string]any{"issueKey": "LMS-101"})
	if err != nil || issueRes.IsError {
		t.Fatalf("subprocess view_issue failed: res=%+v err=%v", issueRes, err)
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindCard, issueRes.StructuredContent); err != nil {
		t.Fatalf("subprocess view_issue schema: %v", err)
	}

	needsRes, err := client.CallTool(ctx, "move_issue", map[string]any{
		"issueKey":     "LMS-101",
		"transitionId": "tr-done",
	})
	if err != nil || needsRes.IsError {
		t.Fatalf("subprocess move_issue needs failed: res=%+v err=%v", needsRes, err)
	}
	if err := plugin.ValidateNeeds(needsRes.StructuredContent); err != nil {
		t.Fatalf("subprocess move_issue ValidateNeeds: %v\n%s", err, needsRes.StructuredContent)
	}

	doneRes, err := client.CallTool(ctx, "move_issue", map[string]any{
		"issueKey":     "LMS-101",
		"transitionId": "tr-done",
		"fields": map[string]any{
			"resolution":        "10000",
			"comment":           "Done via stdio",
			"customfield_10042": 2,
		},
	})
	if err != nil || doneRes.IsError {
		t.Fatalf("subprocess move_issue retry failed: res=%+v err=%v", doneRes, err)
	}

	chipRes, err := client.CallTool(ctx, "view_chip", nil)
	if err != nil || chipRes.IsError {
		t.Fatalf("subprocess view_chip failed: res=%+v err=%v", chipRes, err)
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindChip, chipRes.StructuredContent); err != nil {
		t.Fatalf("subprocess view_chip schema: %v", err)
	}

	pollRes, err := client.CallTool(ctx, "poll_events", nil)
	if err != nil || pollRes.IsError {
		t.Fatalf("subprocess poll_events failed: res=%+v err=%v", pollRes, err)
	}
	if err := plugin.ValidateEvents(pollRes.StructuredContent); err != nil {
		t.Fatalf("subprocess poll_events schema: %v", err)
	}
}

func TestJiraMoveIssueSelfSuppressionAndExternalMove(t *testing.T) {
	settings := map[string]any{
		"baseUrl": testBaseURL,
		"email":   testEmail,
	}

	t.Run("self_move_suppressed", func(t *testing.T) {
		fake := newFakeJiraServer(t)
		app, _ := newInProcessApp(t, fake, settings, "")

		p0, err := app.pollEvents(context.Background(), nil)
		if err != nil {
			t.Fatalf("initial pollEvents: %v", err)
		}
		if got := p0.Structured.(map[string]any)["events"].([]map[string]any); len(got) != 0 {
			t.Fatalf("initial poll must emit 0 events, got %+v", got)
		}
		if got := app.state.PollIssues["LMS-101"].StatusID; got != "10002" {
			t.Fatalf("initial PollIssues[LMS-101].StatusID = %q, want 10002", got)
		}

		moveRes, err := app.actionMoveIssue(context.Background(), json.RawMessage(`{"issueKey":"LMS-101","statusId":"10003"}`))
		if err != nil || moveRes.IsError {
			t.Fatalf("actionMoveIssue failed: res=%+v err=%v", moveRes, err)
		}

		p1, err := app.pollEvents(context.Background(), nil)
		if err != nil {
			t.Fatalf("post-move pollEvents: %v", err)
		}
		p1Raw, _ := json.Marshal(p1.Structured)
		if err := plugin.ValidateEvents(p1Raw); err != nil {
			t.Fatalf("post-move events schema: %v", err)
		}
		if got := p1.Structured.(map[string]any)["events"].([]map[string]any); len(got) != 0 {
			t.Fatalf("self-move must not emit issue_moved, got %+v", got)
		}
		if got := app.state.PollIssues["LMS-101"].StatusID; got != "10003" {
			t.Fatalf("post-move PollIssues[LMS-101].StatusID = %q, want 10003", got)
		}

		// Subsequent external move confirms the consumed SelfMoves entry does not suppress future events.
		fake.mu.Lock()
		stTodo := statusTodo()
		fake.issues[0].Fields.Status = &stTodo
		fake.mu.Unlock()

		p2, err := app.pollEvents(context.Background(), nil)
		if err != nil {
			t.Fatalf("follow-up external pollEvents: %v", err)
		}
		p2Raw, _ := json.Marshal(p2.Structured)
		if err := plugin.ValidateEvents(p2Raw); err != nil {
			t.Fatalf("follow-up events schema: %v", err)
		}
		evs := p2.Structured.(map[string]any)["events"].([]map[string]any)
		if len(evs) != 1 || evs[0]["event"] != "issue_moved" || evs[0]["key"] != "issue_moved:LMS-101:10003->10001" {
			t.Fatalf("expected 1 follow-up external issue_moved (10003->10001), got %+v", evs)
		}
	})

	t.Run("external_move_emitted", func(t *testing.T) {
		fake := newFakeJiraServer(t)
		app, _ := newInProcessApp(t, fake, settings, "")

		p0, err := app.pollEvents(context.Background(), nil)
		if err != nil {
			t.Fatalf("initial pollEvents: %v", err)
		}
		if got := p0.Structured.(map[string]any)["events"].([]map[string]any); len(got) != 0 {
			t.Fatalf("initial poll must emit 0 events, got %+v", got)
		}
		if got := app.state.PollIssues["LMS-101"].StatusID; got != "10002" {
			t.Fatalf("initial PollIssues[LMS-101].StatusID = %q, want 10002", got)
		}

		fake.mu.Lock()
		stRev := statusReview()
		fake.issues[0].Fields.Status = &stRev
		fake.mu.Unlock()

		p1, err := app.pollEvents(context.Background(), nil)
		if err != nil {
			t.Fatalf("external pollEvents: %v", err)
		}
		p1Raw, _ := json.Marshal(p1.Structured)
		if err := plugin.ValidateEvents(p1Raw); err != nil {
			t.Fatalf("external events schema: %v", err)
		}
		evs := p1.Structured.(map[string]any)["events"].([]map[string]any)
		if len(evs) != 1 {
			t.Fatalf("expected 1 external issue_moved event, got %+v", evs)
		}
		ev := evs[0]
		if ev["event"] != "issue_moved" || ev["key"] != "issue_moved:LMS-101:10002->10003" || ev["body"] != "In Progress -> In Review" {
			t.Fatalf("unexpected external issue_moved event: %+v", ev)
		}
	})
}

func TestJiraLegacyStateFileAndWriteOnChange(t *testing.T) {
	ctx := context.Background()
	eventCount := func(t *testing.T, res *sdk.CallResult) int {
		t.Helper()
		return len(res.Structured.(map[string]any)["events"].([]map[string]any))
	}

	t.Run("legacy file skips unchanged writes and flushes expiry and snapshot changes", func(t *testing.T) {
		fake := newFakeJiraServer(t)
		stateDir := t.TempDir()
		baseNow := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

		pollIssues := make(map[string]pollIssueSnap, len(fake.issues))
		for _, issue := range fake.issues {
			pollIssues[issue.Key] = pollIssueSnap{
				StatusID:   issue.Fields.Status.ID,
				StatusName: strings.TrimSpace(issue.Fields.Status.Name),
				Summary:    strings.TrimSpace(issue.Fields.Summary),
			}
		}
		legacyRaw, err := json.Marshal(persistedState{
			CredHash:   sdk.HashSecret(testBaseURL, testEmail, testToken),
			PollInit:   true,
			PollIssues: pollIssues,
			SelfMoves: map[string]selfMoveSnap{
				"LMS-101": {StatusID: "10002", At: baseNow.Add(-23 * time.Hour)},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		statePath := filepath.Join(stateDir, stateFileName)
		if err := os.WriteFile(statePath, legacyRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		infoLegacy, err := os.Stat(statePath)
		if err != nil {
			t.Fatal(err)
		}

		app, setNow := newInProcessApp(t, fake, map[string]any{
			"baseUrl":  testBaseURL,
			"email":    testEmail,
			"projects": []string{"LMS"},
		}, stateDir)

		p1, err := app.pollEvents(ctx, nil)
		if err != nil || eventCount(t, p1) != 0 {
			t.Fatalf("poll 1: res=%+v err=%v", p1, err)
		}
		info1, err := os.Stat(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(infoLegacy, info1) {
			t.Fatal("unchanged poll against legacy state.json must not rewrite disk file")
		}

		later := baseNow.Add(2 * time.Hour)
		setNow(&later)
		p2, err := app.pollEvents(ctx, nil)
		if err != nil || eventCount(t, p2) != 0 {
			t.Fatalf("poll 2 (expired selfMove): res=%+v err=%v", p2, err)
		}
		info2, err := os.Stat(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(info1, info2) {
			t.Fatal("expired selfMoves must trigger state.json rewrite")
		}
		var afterExpiry persistedState
		if !sdk.LoadStateJSON(stateFileName, &afterExpiry) || len(afterExpiry.SelfMoves) != 0 {
			t.Fatalf("expected expired selfMoves removed from disk, got %+v", afterExpiry.SelfMoves)
		}

		p3, err := app.pollEvents(ctx, nil)
		if err != nil || eventCount(t, p3) != 0 {
			t.Fatalf("poll 3 (steady after expiry): res=%+v err=%v", p3, err)
		}
		info3, err := os.Stat(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(info2, info3) {
			t.Fatal("unchanged poll after expiry must not rewrite state.json")
		}

		fake.mu.Lock()
		fake.issues = fake.issues[:len(fake.issues)-1]
		fake.mu.Unlock()
		p4, err := app.pollEvents(ctx, nil)
		if err != nil || eventCount(t, p4) != 0 {
			t.Fatalf("poll 4 (removed issue): res=%+v err=%v", p4, err)
		}
		info4, err := os.Stat(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(info3, info4) {
			t.Fatal("snapshot change must rewrite state.json even with 0 events")
		}
	})

	t.Run("initial empty poll writes pollInit", func(t *testing.T) {
		fake := newFakeJiraServer(t)
		fake.issues = nil
		stateDir := t.TempDir()
		app, _ := newInProcessApp(t, fake, map[string]any{
			"baseUrl":  testBaseURL,
			"email":    testEmail,
			"projects": []string{"LMS"},
		}, stateDir)

		p0, err := app.pollEvents(ctx, nil)
		if err != nil || eventCount(t, p0) != 0 {
			t.Fatalf("initial empty poll: res=%+v err=%v", p0, err)
		}
		raw, err := os.ReadFile(filepath.Join(stateDir, stateFileName))
		if err != nil {
			t.Fatalf("expected state.json written on initial empty poll: %v", err)
		}
		if !strings.Contains(string(raw), `"pollInit":true`) {
			t.Fatalf("expected pollInit:true in state.json, got %s", raw)
		}
	})
}
