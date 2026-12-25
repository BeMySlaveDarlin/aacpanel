package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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
	"unicode/utf8"

	"aacpanel/internal/action"
	"aacpanel/internal/plugin"
	"aacpanel/plugins/sdk"
)

const (
	testBoardID   = "board-acme-1"
	testProjectID = "proj-acme-1"
	testViewerID  = "user-alice"
	testOtherID   = "user-bob"
	testColBack   = "col-backlog"
	testColTodo   = "col-todo"
	testColProg   = "col-progress"
	testColDone   = "col-done"
	testAPIKey    = "test-yg-api-key-12345"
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
		sharedBinDir, sharedBinErr = os.MkdirTemp("", "aacp-yougile-bin-")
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

func startYouGile(t *testing.T, pluginDir, apiBase, apiKey string, settings map[string]any, taskTTL string, sessions []action.PluginSessionInfo) (*plugin.Client, string) {
	t.Helper()
	stateDir := t.TempDir()
	secretsDir := t.TempDir()
	if apiKey != "" {
		if err := os.WriteFile(filepath.Join(secretsDir, secretAPIKey), []byte(apiKey+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if settings == nil {
		settings = map[string]any{}
	}
	ctxFile := filepath.Join(t.TempDir(), "context.json")
	payload := struct {
		action.PluginContext
		Settings map[string]any `json:"settings"`
	}{
		PluginContext: action.PluginContext{
			ContourID:   7,
			ContourName: "acme",
			Projects: []action.PluginProjectInfo{
				{ID: 1, Name: "web", Path: "/srv/proj/web"},
			},
			Sessions: sessions,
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
	extraEnv := []string{
		"AACP_PLUGIN_ID=yougile",
		"AACP_PLUGIN_INSTANCE=yougile_acme",
		"AACP_PLUGIN_CONTOUR=acme",
		"AACP_PLUGIN_STATE_DIR=" + stateDir,
		"AACP_PLUGIN_SECRETS_DIR=" + secretsDir,
		"AACP_PLUGIN_CONTEXT_FILE=" + ctxFile,
	}
	if apiBase != "" {
		extraEnv = append(extraEnv, envAPIBase+"="+apiBase)
	}
	if taskTTL != "" {
		extraEnv = append(extraEnv, envTaskTTL+"="+taskTTL)
	}
	c, err := plugin.Start(context.Background(), plugin.ClientOptions{
		Dir:            pluginDir,
		Command:        []string{"bin/server"},
		RequestTimeout: 10 * time.Second,
		ExtraEnv:       extraEnv,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := c.Initialize(context.Background()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	return c, stateDir
}

type fakeYGServer struct {
	srv *httptest.Server

	mu            sync.Mutex
	requests      []string
	counts        map[string]int
	authHeader    string
	columnQueries int
	return429     bool
	retryAfter    string
	etagTasks     string
	etagHits      int
	maxPageSize   int
	forbidReqs    *testing.T
	projects      []ygProject
	boards        []ygBoard
	columns       []ygColumn
	users         []ygUser
	viewer        ygUser
	tasks         []ygTask
	stickers      []ygStringSticker
	sprints       []ygSprintSticker
	chats         map[string][]ygChatMessage
	putCalls      []fakeYGWrite
	postChats     []fakeYGWrite
}

type fakeYGWrite struct {
	Path string
	Body map[string]any
}

func newFakeYGServer(t *testing.T) *fakeYGServer {
	t.Helper()
	nowMs := time.Now().UTC().UnixMilli()
	overdueMs := time.Now().UTC().Add(-48 * time.Hour).UnixMilli()
	futureMs := time.Now().UTC().Add(72 * time.Hour).UnixMilli()

	f := &fakeYGServer{
		counts: make(map[string]int),
		viewer: ygUser{
			ID:       testViewerID,
			Email:    "alice@acme.test",
			RealName: "Alice Example",
			Status:   "online",
		},
		users: []ygUser{
			{ID: testViewerID, Email: "alice@acme.test", RealName: "Alice Example", Status: "online"},
			{ID: testOtherID, Email: "bob@acme.test", RealName: "Bob Reviewer", Status: "online"},
		},
		projects: []ygProject{
			{ID: testProjectID, Title: "Acme Platform"},
			{ID: "proj-deleted", Title: "Old Project", Deleted: true},
		},
		boards: []ygBoard{
			{ID: testBoardID, Title: "Core Board", ProjectID: testProjectID},
			{ID: "board-2", Title: "Ops Board", ProjectID: testProjectID},
			{ID: "board-deleted", Title: "Gone Board", ProjectID: testProjectID, Deleted: true},
		},
		columns: []ygColumn{
			{ID: testColBack, Title: "Backlog", BoardID: testBoardID, Color: 1},
			{ID: testColTodo, Title: "To do", BoardID: testBoardID, Color: 7},
			{ID: testColProg, Title: "In progress", BoardID: testBoardID, Color: 4},
			{ID: testColDone, Title: "Done", BoardID: testBoardID, Color: 5},
			{ID: "col-deleted", Title: "Deleted Col", BoardID: testBoardID, Deleted: true},
		},
		stickers: []ygStringSticker{
			{
				ID:   "sticker-prio",
				Name: "Priority",
				States: []ygStringStickerState{
					{ID: "state-high", Name: "High", Color: "#EB3737"},
					{ID: "state-med", Name: "Medium", Color: "#F5CC00"},
				},
			},
		},
		sprints: []ygSprintSticker{
			{
				ID:   "sticker-sprint",
				Name: "Sprint",
				States: []ygSprintStickerState{
					{ID: "sprint-12", Name: "Sprint 12"},
				},
			},
		},
		tasks: []ygTask{
			{
				ID:            "task-1",
				Title:         "Build kanban board view",
				ColumnID:      testColProg,
				Description:   "<p>Implement <strong>board</strong> screen with <a href=\"https://example.test/spec\">spec</a>.</p><ul><li>Columns</li><li>Swipe</li></ul>",
				IDTaskProject: "APP-101",
				Timestamp:     nowMs,
				Assigned:      []string{testViewerID, testOtherID},
				Deadline:      &ygDeadline{Deadline: overdueMs, WithTime: false},
				Stickers: map[string]string{
					"sticker-prio":   "state-high",
					"sticker-sprint": "sprint-12",
					"sticker-empty":  "empty",
				},
				Checklists: []ygChecklist{
					{
						Title: "Steps",
						Items: []ygChecklistItem{
							{Title: "Add manifest", IsCompleted: true},
							{Title: "Add tests", IsCompleted: false},
						},
					},
				},
				Subtasks: []string{"sub-1"},
			},
			{
				ID:            "task-2",
				Title:         "Document API contract",
				ColumnID:      testColTodo,
				IDTaskProject: "APP-102",
				Timestamp:     nowMs,
				Assigned:      []string{testViewerID},
				Deadline:      &ygDeadline{Deadline: futureMs, WithTime: true},
			},
			{
				ID:            "task-3",
				Title:         "Finished cleanup",
				ColumnID:      testColDone,
				IDTaskProject: "APP-103",
				Timestamp:     nowMs,
				Assigned:      []string{testViewerID},
				Completed:     true,
				Deadline:      &ygDeadline{Deadline: overdueMs},
			},
			{
				ID:            "task-archived",
				Title:         "Archived item",
				ColumnID:      testColBack,
				IDTaskProject: "APP-104",
				Archived:      true,
				Assigned:      []string{testViewerID},
			},
			{
				ID:            "task-deleted",
				Title:         "Deleted item",
				ColumnID:      testColBack,
				IDTaskProject: "APP-105",
				Deleted:       true,
				Assigned:      []string{testViewerID},
			},
			{
				ID:            "task-other-board",
				Title:         "Task on another board",
				ColumnID:      "col-other-board",
				IDTaskProject: "OPS-1",
				Assigned:      []string{testViewerID},
			},
		},
		chats: map[string][]ygChatMessage{
			"task-1": {
				{
					ID:         1760000002000,
					FromUserID: testOtherID,
					Text:       "Looks good, check empty columns too.",
					TextHTML:   "<p>Looks good, check empty columns too.</p>",
					Label:      "Comment",
				},
				{
					ID:         1760000001000,
					FromUserID: testViewerID,
					Text:       "Started working on the layout.",
					TextHTML:   "<p>Started working on the layout.</p>",
					Label:      "Comment",
				},
				{
					ID:         1760000001500,
					FromUserID: testOtherID,
					Text:       "Deleted message",
					Deleted:    true,
				},
			},
		},
	}

	f.srv = httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeYGServer) apiURL() string {
	return f.srv.URL + "/api-v2"
}

func (f *fakeYGServer) resetCounts() {
	f.mu.Lock()
	f.requests = nil
	f.counts = make(map[string]int)
	f.columnQueries = 0
	f.etagHits = 0
	f.mu.Unlock()
}

func (f *fakeYGServer) totalRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeYGServer) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts[path]
}

func (f *fakeYGServer) set429(enabled bool, retryAfter string) {
	f.mu.Lock()
	f.return429 = enabled
	f.retryAfter = retryAfter
	f.mu.Unlock()
}

func (f *fakeYGServer) setForbidRequests(t *testing.T) {
	f.mu.Lock()
	f.forbidReqs = t
	f.mu.Unlock()
}

func (f *fakeYGServer) setMaxPageSize(n int) {
	f.mu.Lock()
	f.maxPageSize = n
	f.mu.Unlock()
}

func writeList[T any](w http.ResponseWriter, items []T) {
	_ = json.NewEncoder(w).Encode(ygListResponse[T]{
		Paging:  ygPaging{Count: len(items), Limit: pageLimit, Offset: 0, Next: false},
		Content: items,
	})
}

func writePagedList[T any](w http.ResponseWriter, r *http.Request, items []T, maxPage int) {
	limit := pageLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			limit = v
		}
	}
	if maxPage > 0 && limit > maxPage {
		limit = maxPage
	}
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			offset = v
		}
	}
	if offset > len(items) {
		offset = len(items)
	}
	end := offset + limit
	hasNext := false
	if end < len(items) {
		hasNext = true
	} else {
		end = len(items)
	}
	page := items[offset:end]
	_ = json.NewEncoder(w).Encode(ygListResponse[T]{
		Paging:  ygPaging{Count: len(page), Limit: limit, Offset: offset, Next: hasNext},
		Content: page,
	})
}

func (f *fakeYGServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
	f.counts[r.URL.Path]++
	f.authHeader = r.Header.Get("Authorization")
	if r.URL.Path == "/api-v2/task-list" && r.URL.Query().Get("columnId") != "" {
		f.columnQueries++
	}
	return429 := f.return429
	retryAfter := f.retryAfter
	etagTasks := f.etagTasks
	forbidReqs := f.forbidReqs
	maxPageSize := f.maxPageSize
	f.mu.Unlock()

	if forbidReqs != nil {
		forbidReqs.Errorf("unexpected HTTP request during forbidden window: %s %s", r.Method, r.URL.RequestURI())
	}

	if return429 {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"rate limit exceeded"}`))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api-v2/users/me":
		f.mu.Lock()
		v := f.viewer
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(v)

	case r.Method == http.MethodGet && r.URL.Path == "/api-v2/users":
		f.mu.Lock()
		items := append([]ygUser(nil), f.users...)
		f.mu.Unlock()
		writeList(w, items)

	case r.Method == http.MethodGet && r.URL.Path == "/api-v2/projects":
		f.mu.Lock()
		items := append([]ygProject(nil), f.projects...)
		f.mu.Unlock()
		writeList(w, items)

	case r.Method == http.MethodGet && r.URL.Path == "/api-v2/boards":
		f.mu.Lock()
		items := append([]ygBoard(nil), f.boards...)
		f.mu.Unlock()
		writeList(w, items)

	case r.Method == http.MethodGet && r.URL.Path == "/api-v2/columns":
		boardID := r.URL.Query().Get("boardId")
		f.mu.Lock()
		var items []ygColumn
		for _, c := range f.columns {
			if boardID == "" || c.BoardID == boardID {
				items = append(items, c)
			}
		}
		f.mu.Unlock()
		writeList(w, items)

	case r.Method == http.MethodGet && r.URL.Path == "/api-v2/task-list":
		if etagTasks != "" && r.Header.Get("If-None-Match") == etagTasks {
			f.mu.Lock()
			f.etagHits++
			f.mu.Unlock()
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if etagTasks != "" {
			w.Header().Set("ETag", etagTasks)
		}
		assignedRaw := r.URL.Query().Get("assignedTo")
		var wantAssigned []string
		if assignedRaw != "" {
			for _, part := range strings.Split(assignedRaw, ",") {
				if id := strings.TrimSpace(part); id != "" {
					wantAssigned = append(wantAssigned, id)
				}
			}
		}
		colFilter := r.URL.Query().Get("columnId")
		f.mu.Lock()
		var items []ygTask
		for _, task := range f.tasks {
			if colFilter != "" && task.ColumnID != colFilter {
				continue
			}
			if len(wantAssigned) > 0 {
				matchedAll := true
				for _, want := range wantAssigned {
					if !slices.Contains(task.Assigned, want) {
						matchedAll = false
						break
					}
				}
				if !matchedAll {
					continue
				}
			}
			items = append(items, task)
		}
		f.mu.Unlock()
		writePagedList(w, r, items, maxPageSize)

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api-v2/tasks/"):
		id, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/api-v2/tasks/"))
		f.mu.Lock()
		var found *ygTask
		for i := range f.tasks {
			if f.tasks[i].ID == id {
				cp := f.tasks[i]
				found = &cp
				break
			}
		}
		f.mu.Unlock()
		if found == nil {
			http.Error(w, `{"message":"task not found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(found)

	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api-v2/tasks/"):
		id, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/api-v2/tasks/"))
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.putCalls = append(f.putCalls, fakeYGWrite{Path: r.URL.Path, Body: body})
		for i := range f.tasks {
			if f.tasks[i].ID == id {
				if col, ok := body["columnId"].(string); ok {
					f.tasks[i].ColumnID = col
				}
				if done, ok := body["completed"].(bool); ok {
					f.tasks[i].Completed = done
				}
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id})

	case r.Method == http.MethodGet && r.URL.Path == "/api-v2/string-stickers":
		f.mu.Lock()
		items := append([]ygStringSticker(nil), f.stickers...)
		f.mu.Unlock()
		writeList(w, items)

	case r.Method == http.MethodGet && r.URL.Path == "/api-v2/sprint-stickers":
		f.mu.Lock()
		items := append([]ygSprintSticker(nil), f.sprints...)
		f.mu.Unlock()
		writeList(w, items)

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api-v2/chats/") && strings.HasSuffix(r.URL.Path, "/messages"):
		trimmed := strings.TrimPrefix(r.URL.Path, "/api-v2/chats/")
		taskID, _ := url.PathUnescape(strings.TrimSuffix(trimmed, "/messages"))
		f.mu.Lock()
		items := append([]ygChatMessage(nil), f.chats[taskID]...)
		f.mu.Unlock()
		writeList(w, items)

	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api-v2/chats/") && strings.HasSuffix(r.URL.Path, "/messages"):
		trimmed := strings.TrimPrefix(r.URL.Path, "/api-v2/chats/")
		taskID, _ := url.PathUnescape(strings.TrimSuffix(trimmed, "/messages"))
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.postChats = append(f.postChats, fakeYGWrite{Path: r.URL.Path, Body: body})
		f.chats[taskID] = append(f.chats[taskID], ygChatMessage{
			ID:         time.Now().UTC().UnixMilli(),
			FromUserID: testViewerID,
			Text:       fmt.Sprint(body["text"]),
			TextHTML:   fmt.Sprint(body["textHtml"]),
			Label:      fmt.Sprint(body["label"]),
		})
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": time.Now().UTC().UnixMilli()})

	default:
		http.NotFound(w, r)
	}
}

func TestYouGilePluginReproducibleBuild(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	bin1 := filepath.Join(dir1, "server")
	bin2 := filepath.Join(dir2, "server")
	buildReproducible(t, bin1)
	buildReproducible(t, bin2)

	h1 := sha256File(t, bin1)
	h2 := sha256File(t, bin2)
	if h1 != h2 {
		t.Fatalf("non-reproducible binary SHA-256: %s != %s", h1, h2)
	}
	p1 := copyPluginDir(t, bin1)
	p2 := copyPluginDir(t, bin2)
	dh1, err := plugin.HashDir(p1)
	if err != nil {
		t.Fatalf("HashDir p1: %v", err)
	}
	dh2, err := plugin.HashDir(p2)
	if err != nil {
		t.Fatalf("HashDir p2: %v", err)
	}
	if dh1 != dh2 {
		t.Fatalf("non-reproducible plugin directory hash: %s != %s", dh1, dh2)
	}
}

func TestYouGileManifestAndToolsReconcile(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)

	m, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.ID != "yougile" || m.APIVersion != 1 || m.Version != "0.4.0" {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}

	fake := newFakeYGServer(t)
	ctx := context.Background()

	// Without key or board, tools/list must match manifest with 0 HTTP calls and no enum.
	fake.setForbidRequests(t)
	cEmpty, _ := startYouGile(t, pluginDir, fake.apiURL(), "", map[string]any{}, "", nil)
	toolsEmpty, err := cEmpty.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools (empty): %v", err)
	}
	if err := plugin.ReconcileTools(m, toolsEmpty); err != nil {
		t.Fatalf("ReconcileTools (empty): %v", err)
	}
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("expected 0 HTTP calls on unconfigured ListTools, got %d", got)
	}
	for _, tool := range toolsEmpty {
		if tool.Name == "move_task" {
			props := tool.InputSchema["properties"].(map[string]any)
			col := props["columnId"].(map[string]any)
			if _, hasEnum := col["enum"]; hasEnum {
				t.Fatalf("did not expect enum without board/key, got %v", col)
			}
		}
	}

	// Even with board + api_key configured, cold tools/list must make 0 HTTP calls.
	cCfg, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{"board": testBoardID}, "", nil)
	initRes, err := cCfg.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize (configured): %v", err)
	}
	if initRes.ServerInfo.Version != "0.4.0" {
		t.Fatalf("server version = %q, want 0.4.0", initRes.ServerInfo.Version)
	}
	toolsCold, err := cCfg.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools (cold configured): %v", err)
	}
	if err := plugin.ReconcileTools(m, toolsCold); err != nil {
		t.Fatalf("ReconcileTools (cold configured): %v", err)
	}
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("expected 0 HTTP calls on cold configured ListTools, got %d", got)
	}

	// Warm caches via view_board, then forbid requests and verify dynamic schemas from cache.
	fake.setForbidRequests(nil)
	if res, err := cCfg.CallTool(ctx, "view_board", nil); err != nil || res.IsError {
		t.Fatalf("view_board warm failed: %+v err=%v", res, err)
	}
	fake.resetCounts()
	fake.setForbidRequests(t)
	toolsCfg, err := cCfg.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools (warm configured): %v", err)
	}
	fake.setForbidRequests(nil)
	if err := plugin.ReconcileTools(m, toolsCfg); err != nil {
		t.Fatalf("ReconcileTools (warm configured): %v", err)
	}
	foundEnum := false
	foundSave := false
	foundDelete := false
	for _, tool := range toolsCfg {
		switch tool.Name {
		case "move_task":
			props := tool.InputSchema["properties"].(map[string]any)
			col := props["columnId"].(map[string]any)
			rawEnum, ok := col["enum"].([]any)
			if !ok || len(rawEnum) != 4 {
				t.Fatalf("expected 4 dynamic column enum entries on move_task, got %v", col["enum"])
			}
			want := []string{"Backlog", "To do", "In progress", "Done"}
			for i, w := range want {
				if rawEnum[i] != w {
					t.Fatalf("enum[%d] = %v, want %q", i, rawEnum[i], w)
				}
			}
			foundEnum = true
		case "save_filter":
			// The schema is the shared one: tokens are checked against the
			// board's filter fields, so the form carries no options of its own.
			props := tool.InputSchema["properties"].(map[string]any)
			reqList, _ := tool.InputSchema["required"].([]any)
			if len(reqList) != 2 || reqList[0] != "view" || reqList[1] != "name" {
				t.Fatalf("save_filter required = %v, want [view name]", reqList)
			}
			for _, key := range []string{"view", "id", "name", "tokens", "text"} {
				if _, ok := props[key]; !ok {
					t.Fatalf("save_filter lacks %q: %+v", key, props)
				}
			}
			foundSave = true
		case "filter_values":
			if tool.Annotations == nil || tool.Annotations.ReadOnlyHint == nil || !*tool.Annotations.ReadOnlyHint {
				t.Fatalf("filter_values must be read-only, got %+v", tool.Annotations)
			}
		case "delete_filter":
			if tool.Annotations == nil || tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
				t.Fatalf("delete_filter must declare destructiveHint: true, got %+v", tool.Annotations)
			}
			foundDelete = true
		}
	}
	if !foundEnum || !foundSave || !foundDelete {
		t.Fatalf("missing expected tools: move_task=%v save_filter=%v delete_filter=%v", foundEnum, foundSave, foundDelete)
	}
}

func TestYouGileRequestBudgetAndCaching(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	m, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeYGServer(t)
	c, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{
		"board": testBoardID,
		"team":  "acme-team",
	}, "", []action.PluginSessionInfo{
		{Name: "web", CWD: "/srv/proj/web", Branch: "feat/APP-101-board"},
	})
	ctx := context.Background()

	// Cold view_board: <= 6 requests (users/me, columns, single task-list?assignedTo=, string-stickers, sprint-stickers, users).
	res, err := c.CallTool(ctx, "view_board", nil)
	if err != nil || res.IsError {
		t.Fatalf("cold view_board failed: res=%+v err=%v", res, err)
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindBoard, res.StructuredContent); err != nil {
		t.Fatalf("board schema invalid: %v\n%s", err, string(res.StructuredContent))
	}
	fake.mu.Lock()
	coldTotal := len(fake.requests)
	coldReqs := append([]string(nil), fake.requests...)
	colQueries := fake.columnQueries
	auth := fake.authHeader
	fake.mu.Unlock()
	if auth != "Bearer "+testAPIKey {
		t.Fatalf("expected Bearer auth header, got %q", auth)
	}
	if colQueries != 0 {
		t.Fatalf("expected 0 columnId queries on task-list, got %d (%v)", colQueries, coldReqs)
	}
	if coldTotal > 6 {
		t.Fatalf("cold view_board exceeded budget (max 6): got %d (%v)", coldTotal, coldReqs)
	}
	if fake.count("/api-v2/users/me") != 1 || fake.count("/api-v2/columns") != 1 || fake.count("/api-v2/task-list") != 1 || fake.count("/api-v2/users") != 1 {
		t.Fatalf("unexpected cold request mix: %v", coldReqs)
	}

	var board struct {
		Columns []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Cards []struct {
				ID        string `json:"id"`
				Key       string `json:"key"`
				Title     string `json:"title"`
				URL       string `json:"url"`
				OpenArgs  map[string]any
				Relations map[string]any `json:"relations"`
				Badges    []struct {
					Label string `json:"label"`
					Tone  string `json:"tone"`
				} `json:"badges"`
			} `json:"cards"`
		} `json:"columns"`
	}
	if err := json.Unmarshal(res.StructuredContent, &board); err != nil {
		t.Fatal(err)
	}
	if len(board.Columns) != 4 || board.Columns[0].Title != "Backlog" || board.Columns[2].Title != "In progress" {
		t.Fatalf("unexpected column order: %+v", board.Columns)
	}
	if len(board.Columns[2].Cards) != 1 || board.Columns[2].Cards[0].Key != "APP-101" {
		t.Fatalf("expected APP-101 in In progress, got %+v", board.Columns[2].Cards)
	}
	card1 := board.Columns[2].Cards[0]
	if card1.URL != "https://yougile.com/team/acme-team/#APP-101" {
		t.Fatalf("unexpected card URL: %q", card1.URL)
	}
	if card1.Relations["branch"] != "feat/APP-101-board" || card1.Relations["externalKey"] != "APP-101" {
		t.Fatalf("unexpected card relations: %+v", card1.Relations)
	}
	hasOverdueBad := false
	for _, b := range card1.Badges {
		if strings.HasPrefix(b.Label, "Overdue ") && b.Tone == "bad" {
			hasOverdueBad = true
		}
	}
	if !hasOverdueBad {
		t.Fatalf("expected overdue badge with tone bad on APP-101, got %+v", card1.Badges)
	}

	// Warm view_board: 0 new requests.
	fake.resetCounts()
	resWarm, err := c.CallTool(ctx, "view_board", nil)
	if err != nil || resWarm.IsError {
		t.Fatalf("warm view_board failed: res=%+v err=%v", resWarm, err)
	}
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("expected 0 requests on warm view_board, got %d", got)
	}

	// Chip right after board: 0 new requests.
	resChip, err := c.CallTool(ctx, "view_chip", nil)
	if err != nil || resChip.IsError {
		t.Fatalf("view_chip failed: res=%+v err=%v", resChip, err)
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindChip, resChip.StructuredContent); err != nil {
		t.Fatalf("chip schema invalid: %v", err)
	}
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("expected 0 requests on view_chip after view_board, got %d", got)
	}

	// poll_events: 1 request (task-list?assignedTo=).
	resPoll, err := c.CallTool(ctx, "poll_events", nil)
	if err != nil || resPoll.IsError {
		t.Fatalf("poll_events failed: res=%+v err=%v", resPoll, err)
	}
	if err := plugin.ValidateEvents(resPoll.StructuredContent); err != nil {
		t.Fatalf("events schema invalid: %v", err)
	}
	if got := fake.totalRequests(); got != 1 || fake.count("/api-v2/task-list") != 1 {
		fake.mu.Lock()
		reqs := append([]string(nil), fake.requests...)
		fake.mu.Unlock()
		t.Fatalf("expected exactly 1 task-list request on poll_events, got %d (%v)", got, reqs)
	}
}

func TestYouGile429StaleAndRetryAfter(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	m, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeYGServer(t)
	c, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{"board": testBoardID}, "40ms", nil)
	ctx := context.Background()

	cold, err := c.CallTool(ctx, "view_board", nil)
	if err != nil || cold.IsError {
		t.Fatalf("cold view_board failed: %+v err=%v", cold, err)
	}
	time.Sleep(60 * time.Millisecond)

	fake.resetCounts()
	fake.set429(true, "60")

	stale1, err := c.CallTool(ctx, "view_board", nil)
	if err != nil || stale1.IsError {
		t.Fatalf("view_board should degrade gracefully on 429, got res=%+v err=%v", stale1, err)
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindBoard, stale1.StructuredContent); err != nil {
		t.Fatalf("stale board schema invalid: %v", err)
	}
	var b1 struct {
		Title   string `json:"title"`
		Columns []struct {
			Cards []map[string]any `json:"cards"`
		} `json:"columns"`
	}
	if err := json.Unmarshal(stale1.StructuredContent, &b1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(b1.Title), "stale") {
		t.Fatalf("expected stale marker in board title, got %q", b1.Title)
	}
	if len(b1.Columns) != 4 || len(b1.Columns[2].Cards) != 1 {
		t.Fatalf("expected previous board cards in stale response, got %+v", b1.Columns)
	}
	if got := fake.totalRequests(); got != 1 {
		t.Fatalf("expected 1 network attempt hitting 429, got %d", got)
	}

	// Second call after task TTL but still within Retry-After must hit zero network requests.
	time.Sleep(60 * time.Millisecond)
	fake.resetCounts()
	stale2, err := c.CallTool(ctx, "view_board", nil)
	if err != nil || stale2.IsError {
		t.Fatalf("second stale view_board failed: %+v err=%v", stale2, err)
	}
	if !strings.Contains(strings.ToLower(stale2.Content[0].Text), "stale") {
		t.Fatalf("expected stale marker in summary, got %q", stale2.Content[0].Text)
	}
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("expected 0 network calls during Retry-After cooldown, got %d", got)
	}

	// Chip and poll_events also avoid the network during cooldown.
	chipRes, err := c.CallTool(ctx, "view_chip", nil)
	if err != nil || chipRes.IsError || !strings.Contains(strings.ToLower(chipRes.Content[0].Text), "stale") {
		t.Fatalf("expected stale chip during cooldown, got res=%+v err=%v", chipRes, err)
	}
	pollRes, err := c.CallTool(ctx, "poll_events", nil)
	if err != nil || pollRes.IsError || !strings.Contains(strings.ToLower(pollRes.Content[0].Text), "stale") {
		t.Fatalf("expected stale poll_events during cooldown, got res=%+v err=%v", pollRes, err)
	}
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("expected 0 network calls for chip/poll during Retry-After, got %d", got)
	}

	// Verify in-process recovery after Retry-After expires clears stale marker.
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, secretAPIKey), []byte(testAPIKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvSecretsDir, secretsDir)
	t.Setenv(sdk.EnvStateDir, t.TempDir())
	t.Setenv(envAPIBase, fake.apiURL())

	now := time.Now().UTC()
	cli := newYGClient()
	cli.now = func() time.Time { return now }
	app := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, cli, 40*time.Millisecond)

	fake.set429(false, "")
	if _, err := app.viewBoard(ctx, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	now = now.Add(1 * time.Second)
	fake.set429(true, "60")
	rStale, err := app.viewBoard(ctx, nil)
	if err != nil || !strings.Contains(strings.ToLower(rStale.Summary), "stale") {
		t.Fatalf("expected stale response on 429, got %+v err=%v", rStale, err)
	}
	now = now.Add(61 * time.Second)
	fake.set429(false, "")
	rFresh, err := app.viewBoard(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(rFresh.Summary), "stale") {
		t.Fatalf("expected fresh response after Retry-After expiry, got %q", rFresh.Summary)
	}
}

func TestYouGileActionsInvalidateCache(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	fake := newFakeYGServer(t)
	c, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{"board": testBoardID}, "", nil)
	ctx := context.Background()

	// Cold load + warm verification.
	if res, err := c.CallTool(ctx, "view_board", nil); err != nil || res.IsError {
		t.Fatalf("cold view_board: %+v err=%v", res, err)
	}
	fake.resetCounts()
	if res, err := c.CallTool(ctx, "view_board", nil); err != nil || res.IsError {
		t.Fatalf("warm view_board: %+v err=%v", res, err)
	}
	if fake.totalRequests() != 0 {
		t.Fatalf("expected 0 requests on warm view_board, got %d", fake.totalRequests())
	}

	// move_task by column ID invalidates task cache.
	if res, err := c.CallTool(ctx, "move_task", map[string]any{"taskId": "task-2", "columnId": testColProg}); err != nil || res.IsError {
		t.Fatalf("move_task (id): %+v err=%v", res, err)
	}
	fake.resetCounts()
	movedBoard, err := c.CallTool(ctx, "view_board", nil)
	if err != nil || movedBoard.IsError {
		t.Fatalf("post-move view_board: %+v err=%v", movedBoard, err)
	}
	if fake.count("/api-v2/task-list") != 1 {
		t.Fatalf("expected move_task to invalidate task-list cache (want 1 fetch), got %d", fake.count("/api-v2/task-list"))
	}
	if !strings.Contains(string(movedBoard.StructuredContent), `"APP-102"`) {
		t.Fatalf("expected APP-102 in board after move")
	}

	// move_task by column title also works.
	if res, err := c.CallTool(ctx, "move_task", map[string]any{"taskId": "task-2", "columnId": "Done"}); err != nil || res.IsError {
		t.Fatalf("move_task (title): %+v err=%v", res, err)
	}
	fake.mu.Lock()
	if len(fake.putCalls) != 2 || fake.putCalls[1].Body["columnId"] != testColDone {
		t.Fatalf("unexpected move_task PUT payloads: %+v", fake.putCalls)
	}
	fake.mu.Unlock()

	// complete_task invalidates task cache.
	if res, err := c.CallTool(ctx, "complete_task", map[string]any{"taskId": "task-1", "completed": true}); err != nil || res.IsError {
		t.Fatalf("complete_task: %+v err=%v", res, err)
	}
	fake.resetCounts()
	if _, err := c.CallTool(ctx, "view_board", nil); err != nil {
		t.Fatal(err)
	}
	if fake.count("/api-v2/task-list") != 1 {
		t.Fatalf("expected complete_task to invalidate task-list cache, got %d", fake.count("/api-v2/task-list"))
	}

	// comment_task sends text, textHtml, label and invalidates task cache.
	if res, err := c.CallTool(ctx, "comment_task", map[string]any{"taskId": "task-1", "body": "Ready for QA\nLine 2"}); err != nil || res.IsError {
		t.Fatalf("comment_task: %+v err=%v", res, err)
	}
	fake.mu.Lock()
	if len(fake.postChats) != 1 {
		t.Fatalf("expected 1 chat POST, got %d", len(fake.postChats))
	}
	chatBody := fake.postChats[0].Body
	fake.mu.Unlock()
	if chatBody["text"] != "Ready for QA\nLine 2" || !strings.Contains(fmt.Sprint(chatBody["textHtml"]), "<br>") || chatBody["label"] == "" {
		t.Fatalf("unexpected comment_task payload: %+v", chatBody)
	}
	fake.resetCounts()
	if _, err := c.CallTool(ctx, "view_board", nil); err != nil {
		t.Fatal(err)
	}
	if fake.count("/api-v2/task-list") != 1 {
		t.Fatalf("expected comment_task to invalidate task-list cache, got %d", fake.count("/api-v2/task-list"))
	}
}

func TestYouGileChipColumnsAndOverdueTone(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	m, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeYGServer(t)
	ctx := context.Background()

	// Empty chipColumns: counts task-1 (overdue, open) + task-2 (future, open); excludes task-3 (completed).
	cAll, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{"board": testBoardID}, "", nil)
	resAll, err := cAll.CallTool(ctx, "view_chip", nil)
	if err != nil || resAll.IsError {
		t.Fatalf("view_chip (empty chipColumns): %+v err=%v", resAll, err)
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindChip, resAll.StructuredContent); err != nil {
		t.Fatal(err)
	}
	var chipAll struct {
		Tone     string `json:"tone"`
		Segments []struct {
			Icon  string `json:"icon"`
			Value string `json:"value"`
			Tone  string `json:"tone"`
			View  string `json:"view"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(resAll.StructuredContent, &chipAll); err != nil {
		t.Fatal(err)
	}
	if chipAll.Tone != "bad" || len(chipAll.Segments) != 1 || chipAll.Segments[0].Value != "2" || chipAll.Segments[0].Tone != "bad" || chipAll.Segments[0].Icon != "task" {
		t.Fatalf("unexpected chip (empty chipColumns): %+v", chipAll)
	}

	// Scoped to To do (no overdue tasks): count 1, tone ok.
	cTodo, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{
		"board":       testBoardID,
		"chipColumns": []string{testColTodo},
	}, "", nil)
	resTodo, err := cTodo.CallTool(ctx, "view_chip", nil)
	if err != nil || resTodo.IsError {
		t.Fatalf("view_chip (To do): %+v err=%v", resTodo, err)
	}
	var chipTodo struct {
		Tone     string `json:"tone"`
		Segments []struct {
			Value string `json:"value"`
			Tone  string `json:"tone"`
		} `json:"segments"`
	}
	_ = json.Unmarshal(resTodo.StructuredContent, &chipTodo)
	if chipTodo.Tone != "ok" || chipTodo.Segments[0].Value != "1" {
		t.Fatalf("unexpected chip (To do): %+v", chipTodo)
	}

	// Scoped to Done (task-3 is completed even with past deadline): count 1, tone ok (not bad).
	cDone, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{
		"board":       testBoardID,
		"chipColumns": []string{testColDone},
	}, "", nil)
	resDone, err := cDone.CallTool(ctx, "view_chip", nil)
	if err != nil || resDone.IsError {
		t.Fatalf("view_chip (Done): %+v err=%v", resDone, err)
	}
	var chipDone struct {
		Tone     string `json:"tone"`
		Segments []struct {
			Value string `json:"value"`
			Tone  string `json:"tone"`
		} `json:"segments"`
	}
	_ = json.Unmarshal(resDone.StructuredContent, &chipDone)
	if chipDone.Tone != "ok" || chipDone.Segments[0].Value != "1" {
		t.Fatalf("completed overdue task should not turn chip bad: %+v", chipDone)
	}
}

func TestYouGileTaskCardAndChat(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	m, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeYGServer(t)
	ctx := context.Background()

	cWithTeam, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{
		"board": testBoardID,
		"team":  "acme-team",
	}, "", nil)
	res, err := cWithTeam.CallTool(ctx, "view_task", map[string]any{"taskId": "task-1"})
	if err != nil || res.IsError {
		t.Fatalf("view_task failed: %+v err=%v", res, err)
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindCard, res.StructuredContent); err != nil {
		t.Fatalf("card schema invalid: %v\n%s", err, string(res.StructuredContent))
	}

	var card struct {
		Title    string `json:"title"`
		Markdown string `json:"markdown"`
		Tone     string `json:"tone"`
		Links    []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
		} `json:"links"`
		Fields []struct {
			Label string `json:"label"`
			Value string `json:"value"`
			Tone  string `json:"tone"`
		} `json:"fields"`
		Actions []struct {
			Tool  string         `json:"tool"`
			Group string         `json:"group"`
			Args  map[string]any `json:"args"`
		} `json:"actions"`
		Threads []struct {
			Author  string `json:"author"`
			Body    string `json:"body"`
			Replies []struct {
				Author string `json:"author"`
				Body   string `json:"body"`
			} `json:"replies"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(res.StructuredContent, &card); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(card.Title, "APP-101") || card.Tone != "bad" {
		t.Fatalf("unexpected card header: title=%q tone=%q", card.Title, card.Tone)
	}
	if !strings.Contains(card.Markdown, "**board**") || !strings.Contains(card.Markdown, "[spec](https://example.test/spec)") || !strings.Contains(card.Markdown, "- [x] Add manifest") {
		t.Fatalf("unexpected card markdown:\n%s", card.Markdown)
	}
	if len(card.Links) != 1 || card.Links[0].Title != "Open in YouGile" || card.Links[0].URL != "https://yougile.com/team/acme-team/#APP-101" {
		t.Fatalf("unexpected links: %+v", card.Links)
	}
	if len(card.Threads) != 1 || card.Threads[0].Author != "Alice Example" || len(card.Threads[0].Replies) != 1 || card.Threads[0].Replies[0].Author != "Bob Reviewer" {
		t.Fatalf("unexpected chat thread (expected deleted message skipped and oldest-first): %+v", card.Threads)
	}
	groups := make(map[string]string)
	for _, act := range card.Actions {
		if act.Group == "review" {
			t.Fatalf("YouGile must not expose review verdict actions: %+v", card.Actions)
		}
		groups[act.Tool] = act.Group
	}
	if groups["move_task"] != "lifecycle" || groups["complete_task"] != "lifecycle" || groups["comment_task"] != "conversation" {
		t.Fatalf("unexpected action groups: %+v", groups)
	}

	// Without team setting, external link is omitted.
	cNoTeam, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{"board": testBoardID}, "", nil)
	resNoTeam, err := cNoTeam.CallTool(ctx, "view_task", map[string]any{"taskId": "task-1"})
	if err != nil || resNoTeam.IsError {
		t.Fatalf("view_task (no team): %+v err=%v", resNoTeam, err)
	}
	var cardNoTeam struct {
		Links []map[string]any `json:"links"`
	}
	_ = json.Unmarshal(resNoTeam.StructuredContent, &cardNoTeam)
	if len(cardNoTeam.Links) != 0 {
		t.Fatalf("expected no links when team setting is empty, got %+v", cardNoTeam.Links)
	}
}

func TestYouGilePollEventsAssignedAndMoved(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	fake := newFakeYGServer(t)
	c, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{
		"board": testBoardID,
		"team":  "acme-team",
	}, "", nil)
	ctx := context.Background()

	// Warm board so viewer and columns are cached.
	if res, err := c.CallTool(ctx, "view_board", nil); err != nil || res.IsError {
		t.Fatalf("view_board: %+v err=%v", res, err)
	}

	// Poll 1: baseline snapshot (0 events, 1 HTTP request).
	fake.resetCounts()
	p1, err := c.CallTool(ctx, "poll_events", nil)
	if err != nil || p1.IsError {
		t.Fatalf("poll #1: %+v err=%v", p1, err)
	}
	if got := fake.totalRequests(); got != 1 {
		t.Fatalf("poll #1 expected 1 request, got %d", got)
	}
	if err := plugin.ValidateEvents(p1.StructuredContent); err != nil {
		t.Fatal(err)
	}
	var ev1 struct {
		Events []map[string]any `json:"events"`
	}
	_ = json.Unmarshal(p1.StructuredContent, &ev1)
	if len(ev1.Events) != 0 {
		t.Fatalf("expected 0 baseline events on poll #1, got %+v", ev1.Events)
	}

	// Move task-1 via our own move_task (should be suppressed).
	if res, err := c.CallTool(ctx, "move_task", map[string]any{"taskId": "task-1", "columnId": testColDone}); err != nil || res.IsError {
		t.Fatalf("move_task: %+v err=%v", res, err)
	}

	// Colleague moves task-2 externally and assigns task-new to us.
	fake.mu.Lock()
	for i := range fake.tasks {
		if fake.tasks[i].ID == "task-2" {
			fake.tasks[i].ColumnID = testColProg
		}
	}
	fake.tasks = append(fake.tasks, ygTask{
		ID:            "task-new",
		Title:         "Urgent bugfix",
		ColumnID:      testColTodo,
		IDTaskProject: "APP-199",
		Assigned:      []string{testViewerID},
	})
	fake.mu.Unlock()

	fake.resetCounts()
	p2, err := c.CallTool(ctx, "poll_events", nil)
	if err != nil || p2.IsError {
		t.Fatalf("poll #2: %+v err=%v", p2, err)
	}
	if got := fake.totalRequests(); got != 1 {
		t.Fatalf("poll #2 expected 1 request, got %d", got)
	}
	if err := plugin.ValidateEvents(p2.StructuredContent); err != nil {
		t.Fatal(err)
	}
	var ev2 struct {
		Events []struct {
			Event string `json:"event"`
			Key   string `json:"key"`
			Body  string `json:"body"`
		} `json:"events"`
	}
	_ = json.Unmarshal(p2.StructuredContent, &ev2)
	if len(ev2.Events) != 2 {
		t.Fatalf("expected 2 events (task_assigned + external task_moved), got %+v", ev2.Events)
	}
	seen := make(map[string]string)
	for _, ev := range ev2.Events {
		seen[ev.Key] = ev.Event + ":" + ev.Body
	}
	if seen["task_assigned:task-new"] != "task_assigned:To do" {
		t.Fatalf("missing expected task_assigned event: %+v", ev2.Events)
	}
	if seen["task_moved:task-2:col-todo->col-progress"] != "task_moved:To do -> In progress" {
		t.Fatalf("missing expected external task_moved event: %+v", ev2.Events)
	}
}

// The task list may still show the old column right after our own move. The
// snapshot follows the list alone, and the recorded move absorbs the change
// once, whenever the list catches up; later moves by others are announced.
func TestYouGileSelfMoveSurvivesLaggingListAndIsAbsorbedOnce(t *testing.T) {
	fake := newFakeYGServer(t)
	app, _, _ := newInProcessTestApp(t, fake, 60*time.Second)
	ctx := context.Background()
	setColumn := func(col string) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for i := range fake.tasks {
			if fake.tasks[i].ID == "task-1" {
				fake.tasks[i].ColumnID = col
			}
		}
	}
	moved := func(step string) []string {
		t.Helper()
		res, err := app.pollEvents(ctx, nil)
		if err != nil {
			t.Fatalf("%s: poll_events: %v", step, err)
		}
		raw, err := json.Marshal(res.Structured)
		if err != nil {
			t.Fatal(err)
		}
		if err := plugin.ValidateEvents(raw); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		var out struct {
			Events []struct {
				Event string `json:"event"`
				Key   string `json:"key"`
			} `json:"events"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, ev := range out.Events {
			if ev.Event == "task_moved" {
				keys = append(keys, ev.Key)
			}
		}
		return keys
	}

	if got := moved("baseline"); len(got) != 0 {
		t.Fatalf("baseline poll must be silent, got %v", got)
	}
	res, err := app.actionMoveTask(ctx, json.RawMessage(`{"taskId":"task-1","columnId":"`+testColDone+`"}`))
	if err != nil || res.IsError {
		t.Fatalf("move_task: %+v err=%v", res, err)
	}

	setColumn(testColProg)
	if got := moved("lagging list"); len(got) != 0 {
		t.Fatalf("a list still showing the old column after our own move must stay silent, got %v", got)
	}
	setColumn(testColDone)
	if got := moved("list caught up"); len(got) != 0 {
		t.Fatalf("our own move must not be announced, got %v", got)
	}

	setColumn(testColProg)
	if got := moved("colleague moves away"); !slices.Equal(got, []string{"task_moved:task-1:col-done->col-progress"}) {
		t.Fatalf("colleague's move away: got %v", got)
	}
	setColumn(testColDone)
	if got := moved("colleague moves back"); !slices.Equal(got, []string{"task_moved:task-1:col-progress->col-done"}) {
		t.Fatalf("colleague's move back into our former target: got %v", got)
	}
}

func TestYouGileOptionsTools(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	fake := newFakeYGServer(t)
	ctx := context.Background()

	cNoBoard, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{}, "", nil)
	boardsRes, err := cNoBoard.CallTool(ctx, "list_boards", nil)
	if err != nil || boardsRes.IsError {
		t.Fatalf("list_boards: %+v err=%v", boardsRes, err)
	}
	if err := plugin.ValidateOptions(boardsRes.StructuredContent); err != nil {
		t.Fatalf("list_boards options schema invalid: %v", err)
	}
	var bOpts struct {
		Options []sdk.Option `json:"options"`
	}
	_ = json.Unmarshal(boardsRes.StructuredContent, &bOpts)
	if len(bOpts.Options) != 2 || bOpts.Options[0].Group != "Acme Platform" {
		t.Fatalf("unexpected board options (deleted board must be excluded): %+v", bOpts.Options)
	}

	colsEmptyRes, err := cNoBoard.CallTool(ctx, "list_columns", nil)
	if err != nil || colsEmptyRes.IsError {
		t.Fatalf("list_columns (no board): %+v err=%v", colsEmptyRes, err)
	}
	if err := plugin.ValidateOptions(colsEmptyRes.StructuredContent); err != nil {
		t.Fatal(err)
	}

	cBoard, _ := startYouGile(t, pluginDir, fake.apiURL(), testAPIKey, map[string]any{"board": testBoardID}, "", nil)
	colsRes, err := cBoard.CallTool(ctx, "list_columns", nil)
	if err != nil || colsRes.IsError {
		t.Fatalf("list_columns (with board): %+v err=%v", colsRes, err)
	}
	if err := plugin.ValidateOptions(colsRes.StructuredContent); err != nil {
		t.Fatal(err)
	}
	var cOpts struct {
		Options []struct {
			Value string `json:"value"`
			Label string `json:"label"`
		} `json:"options"`
	}
	_ = json.Unmarshal(colsRes.StructuredContent, &cOpts)
	if len(cOpts.Options) != 4 || cOpts.Options[0].Value != testColBack || cOpts.Options[3].Label != "Done" {
		t.Fatalf("unexpected column options: %+v", cOpts.Options)
	}
}

func TestYouGileClientETag304(t *testing.T) {
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, secretAPIKey), []byte(testAPIKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvSecretsDir, secretsDir)

	var hits, notModified atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") == `"yg-v1"` {
			notModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"yg-v1"`)
		w.Header().Set("Content-Type", "application/json")
		writeList(w, []ygTask{{ID: "task-7", Title: "Cached"}})
	}))
	defer srv.Close()
	t.Setenv(envAPIBase, srv.URL+"/api-v2")

	cli := newYGClient()
	ctx := context.Background()
	t1, err := cli.ListAssignedTasks(ctx, testViewerID)
	if err != nil || len(t1) != 1 || t1[0].ID != "task-7" {
		t.Fatalf("first fetch failed: %+v err=%v", t1, err)
	}
	t2, err := cli.ListAssignedTasks(ctx, testViewerID)
	if err != nil || len(t2) != 1 || t2[0].ID != "task-7" {
		t.Fatalf("304 fetch failed: %+v err=%v", t2, err)
	}
	if notModified.Load() != 1 {
		t.Fatalf("expected 1 conditional 304 response, got %d", notModified.Load())
	}
	cli.etags.InvalidateTag("tasks")
	if _, err := cli.ListAssignedTasks(ctx, testViewerID); err != nil {
		t.Fatal(err)
	}
	if notModified.Load() != 1 || hits.Load() != 3 {
		t.Fatalf("expected ETag cleared after InvalidateTag (hits=3, notModified=1), got hits=%d notModified=%d", hits.Load(), notModified.Load())
	}
}

func TestYouGileMissingSecret(t *testing.T) {
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	fake := newFakeYGServer(t)
	c, _ := startYouGile(t, pluginDir, fake.apiURL(), "", map[string]any{"board": testBoardID}, "", nil)

	res, err := c.CallTool(context.Background(), "view_board", nil)
	if err != nil {
		t.Fatalf("unexpected RPC error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].Text, "secret") {
		t.Fatalf("expected missing secret tool error, got %+v", res)
	}
	if fake.totalRequests() != 0 {
		t.Fatalf("expected 0 HTTP requests without secret, got %d", fake.totalRequests())
	}
}

func TestYouGileStatePersistenceAcrossRestart(t *testing.T) {
	fake := newFakeYGServer(t)
	secretsDir := t.TempDir()
	stateDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, secretAPIKey), []byte(testAPIKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvSecretsDir, secretsDir)
	t.Setenv(sdk.EnvStateDir, stateDir)
	t.Setenv(envAPIBase, fake.apiURL())

	ctx := context.Background()
	app1 := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, newYGClient(), 60*time.Second)
	if _, err := app1.viewBoard(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := fake.totalRequests(); got != 6 {
		t.Fatalf("first process expected 6 requests, got %d", got)
	}

	// Second process sharing stateDir reuses persisted viewer, columns, stickers, and users (only 1 task-list call).
	fake.resetCounts()
	app2 := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, newYGClient(), 60*time.Second)
	if _, err := app2.viewBoard(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := fake.totalRequests(); got != 1 || fake.count("/api-v2/task-list") != 1 {
		t.Fatalf("second process expected 1 task-list request only, got %d", got)
	}
}

func TestYouGileClientFormatsHTMLErrorsAndJSONErrors(t *testing.T) {
	blockPage, err := os.ReadFile("../sdk/testdata/yougile_403.html")
	if err != nil {
		t.Fatal(err)
	}
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write(blockPage)
		case 1:
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`<html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1><p>nginx/1.24.0</p></body></html>`))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"task not found"}`))
		}
	}))
	t.Cleanup(srv.Close)

	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, secretAPIKey), []byte("test-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvSecretsDir, secretsDir)
	t.Setenv(envAPIBase, srv.URL)
	c := newYGClient()

	_, err = c.ListColumns(context.Background(), testBoardID)
	if err == nil {
		t.Fatal("expected 403 error")
	}
	msg := err.Error()
	if !utf8.ValidString(msg) || strings.ContainsRune(msg, utf8.RuneError) {
		t.Fatalf("403 error has invalid UTF-8: %q", msg)
	}
	if strings.Contains(msg, "<html") || !strings.Contains(msg, "Доступ ограничен") || !strings.Contains(msg, "Доступ к ресурсу временно ограничен с вашего IP-адреса") || !strings.Contains(msg, "VPN") {
		t.Fatalf("unexpected 403 error message: %q", msg)
	}

	mode.Store(1)
	_, err = c.ListColumns(context.Background(), testBoardID)
	if err == nil || !strings.Contains(err.Error(), "502 Bad Gateway: nginx/1.24.0") || strings.Contains(err.Error(), "<") {
		t.Fatalf("unexpected 502 error message: %v", err)
	}

	mode.Store(2)
	_, err = c.ListColumns(context.Background(), testBoardID)
	if err == nil || !strings.Contains(err.Error(), "returned 404: task not found") {
		t.Fatalf("unexpected 404 JSON error message: %v", err)
	}
}

func TestYouGileLegacyStateFileAndWriteOnChange(t *testing.T) {
	ctx := context.Background()
	eventCount := func(t *testing.T, res *sdk.CallResult) int {
		t.Helper()
		return len(res.Structured.(map[string]any)["events"].([]map[string]any))
	}

	t.Run("legacy file skips unchanged writes and flushes expiry and snapshot changes", func(t *testing.T) {
		fake := newFakeYGServer(t)
		app, stateDir, setNow := newInProcessTestApp(t, fake, 60*time.Second)
		baseNow := time.Now().UTC().Truncate(time.Second)
		setNow(&baseNow)

		cols := make([]ygColumn, 0, len(fake.columns))
		colIDs := make(map[string]bool)
		for _, col := range fake.columns {
			if !col.Deleted && col.ID != "" {
				cols = append(cols, col)
				colIDs[col.ID] = true
			}
		}
		pollTasks := make(map[string]pollTaskSnap)
		for _, task := range fake.tasks {
			if task.Deleted || task.Archived || task.ColumnID == "" || !colIDs[task.ColumnID] {
				continue
			}
			pollTasks[task.ID] = pollTaskSnap{
				ColumnID: task.ColumnID,
				Key:      taskKey(task),
				Title:    taskTitle(task),
			}
		}
		viewer := fake.viewer
		legacyRaw, err := json.Marshal(persistedState{
			KeyHash:   sdk.HashSecret(testAPIKey),
			Viewer:    &viewer,
			ViewerAt:  baseNow,
			BoardID:   testBoardID,
			Columns:   cols,
			ColumnsAt: baseNow,
			PollInit:  true,
			PollTasks: pollTasks,
			SelfMoves: map[string]selfMoveSnap{
				"task-1": {ColumnID: testColTodo, At: baseNow.Add(-23 * time.Hour)},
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

		fake.resetCounts()
		p1, err := app.pollEvents(ctx, nil)
		if err != nil || eventCount(t, p1) != 0 {
			t.Fatalf("poll 1: res=%+v err=%v", p1, err)
		}
		if got := fake.totalRequests(); got != 1 || fake.count("/api-v2/task-list") != 1 {
			t.Fatalf("poll 1 expected 1 task-list request, got %d", got)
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
		fake.tasks[0].Archived = true
		fake.mu.Unlock()
		p4, err := app.pollEvents(ctx, nil)
		if err != nil || eventCount(t, p4) != 0 {
			t.Fatalf("poll 4 (archived task): res=%+v err=%v", p4, err)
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
		fake := newFakeYGServer(t)
		fake.tasks = nil
		app, stateDir, _ := newInProcessTestApp(t, fake, 60*time.Second)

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
