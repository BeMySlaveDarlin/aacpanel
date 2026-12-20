package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/plugin"
	"aacpanel/plugins/sdk"
)

const testCarolID = "user-carol"

type boardRespView struct {
	Title   string `json:"title"`
	Filters *struct {
		Items []struct {
			ID     string         `json:"id"`
			Title  string         `json:"title"`
			Active bool           `json:"active"`
			Args   map[string]any `json:"args"`
			Edit   *struct {
				Tool  string         `json:"tool"`
				Group string         `json:"group"`
				Args  map[string]any `json:"args"`
			} `json:"edit"`
			Delete *struct {
				Tool  string         `json:"tool"`
				Group string         `json:"group"`
				Args  map[string]any `json:"args"`
			} `json:"delete"`
		} `json:"items"`
		Save *struct {
			Tool  string         `json:"tool"`
			Group string         `json:"group"`
			Args  map[string]any `json:"args"`
		} `json:"save"`
	} `json:"filters"`
	Columns []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Cards []struct {
			ID       string `json:"id"`
			Key      string `json:"key"`
			Title    string `json:"title"`
			Assignee string `json:"assignee"`
		} `json:"cards"`
	} `json:"columns"`
}

func decodeBoardResult(t *testing.T, res *sdk.CallResult) boardRespView {
	t.Helper()
	raw, err := json.Marshal(res.Structured)
	if err != nil {
		t.Fatalf("marshal board structured result: %v", err)
	}
	var out boardRespView
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal board result: %v", err)
	}
	return out
}

func collectCardIDs(b boardRespView) []string {
	var ids []string
	for _, col := range b.Columns {
		for _, c := range col.Cards {
			ids = append(ids, c.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

func collectColumnIDs(b boardRespView) []string {
	ids := make([]string, len(b.Columns))
	for i, col := range b.Columns {
		ids[i] = col.ID
	}
	return ids
}

func newInProcessTestApp(t *testing.T, fake *fakeYGServer, taskTTL time.Duration) (*yougilePlugin, string, func(*time.Time)) {
	t.Helper()
	stateDir := t.TempDir()
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, secretAPIKey), []byte(testAPIKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvStateDir, stateDir)
	t.Setenv(sdk.EnvSecretsDir, secretsDir)
	t.Setenv(envAPIBase, fake.apiURL())
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	cli := newYGClient()
	cli.now = func() time.Time { return now }
	app := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, cli, taskTTL)
	return app, stateDir, func(next *time.Time) {
		now = *next
	}
}

func callSaveFilter(t *testing.T, app *yougilePlugin, args map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.actionSaveFilter(context.Background(), raw)
	if err != nil {
		t.Fatalf("actionSaveFilter(%v) failed: %v", args, err)
	}
	m, ok := res.Structured.(map[string]any)
	if !ok || m["ok"] != true {
		t.Fatalf("unexpected save_filter structured result: %+v", res.Structured)
	}
	id, _ := m["filterId"].(string)
	if id == "" {
		t.Fatalf("empty filterId from save_filter: %+v", m)
	}
	return id
}

func callViewBoard(t *testing.T, app *yougilePlugin, filterID string) boardRespView {
	t.Helper()
	var raw json.RawMessage
	if filterID != "" {
		var err error
		raw, err = json.Marshal(map[string]any{"filter": filterID})
		if err != nil {
			t.Fatal(err)
		}
	}
	res, err := app.viewBoard(context.Background(), raw)
	if err != nil {
		t.Fatalf("viewBoard(%q) failed: %v", filterID, err)
	}
	return decodeBoardResult(t, res)
}

func TestYouGileFilterSourcesAndRequestCounts(t *testing.T) {
	fake := newFakeYGServer(t)
	fake.users = append(fake.users, ygUser{ID: testCarolID, Email: "carol@acme.test", RealName: "Carol Dev"})
	fake.tasks = append(fake.tasks,
		ygTask{ID: "task-b1", Title: "Bob only 1", ColumnID: testColTodo, IDTaskProject: "APP-201", Assigned: []string{testOtherID}},
		ygTask{ID: "task-bc", Title: "Bob and Carol", ColumnID: testColProg, IDTaskProject: "APP-202", Assigned: []string{testOtherID, testCarolID}},
		ygTask{ID: "task-c1", Title: "Carol only", ColumnID: testColBack, IDTaskProject: "APP-203", Assigned: []string{testCarolID}},
		ygTask{ID: "task-unassigned", Title: "Nobody assigned", ColumnID: testColTodo, IDTaskProject: "APP-204"},
	)

	app, _, _ := newInProcessTestApp(t, fake, 60*time.Second)

	// Warm metadata + me source (all).
	bAll := callViewBoard(t, app, filterIDAll)
	if got := fake.count("/api-v2/task-list"); got != 1 {
		t.Fatalf("me filter expected 1 task-list request, got %d", got)
	}
	t.Logf("request_count me_cold=%d total_cold=%d", fake.count("/api-v2/task-list"), fake.totalRequests())

	// Repeat within TTL: 0 requests.
	fake.resetCounts()
	_ = callViewBoard(t, app, "")
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("repeat within TTL expected 0 requests, got %d", got)
	}
	t.Logf("request_count repeat_ttl=%d", fake.totalRequests())

	// Switch between two filters sharing the "me" source: 0 requests.
	meHideDone := callSaveFilter(t, app, map[string]any{
		"name":          "My open",
		"assignees":     []string{"me"},
		"hideCompleted": true,
	})
	fake.resetCounts()
	bMeOpen := callViewBoard(t, app, meHideDone)
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("switch same-source (me) expected 0 requests, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bMeOpen), []string{"task-1", "task-2"}) {
		t.Fatalf("My open cards = %v, want [task-1 task-2]", collectCardIDs(bMeOpen))
	}
	t.Logf("request_count switch_same_source_me=%d", fake.totalRequests())
	_ = bAll

	// Two specific assignees: 2 task-list requests, deduplicated merge.
	twoPeopleA := callSaveFilter(t, app, map[string]any{
		"name":      "Bob and Carol A",
		"assignees": []string{testOtherID, testCarolID},
	})
	twoPeopleB := callSaveFilter(t, app, map[string]any{
		"name":      "Bob and Carol B",
		"assignees": []string{testCarolID, testOtherID},
		"text":      "bob",
	})
	fake.resetCounts()
	bTwoA := callViewBoard(t, app, twoPeopleA)
	if got := fake.count("/api-v2/task-list"); got != 2 {
		t.Fatalf("two assignees expected 2 task-list requests, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bTwoA), []string{"task-1", "task-b1", "task-bc", "task-c1"}) {
		t.Fatalf("two assignees cards = %v (must be deduplicated)", collectCardIDs(bTwoA))
	}
	t.Logf("request_count two_assignees=%d", fake.count("/api-v2/task-list"))

	// Switch to second filter with the same two assignees: 0 requests.
	fake.resetCounts()
	bTwoB := callViewBoard(t, app, twoPeopleB)
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("switch same-source (two assignees) expected 0 requests, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bTwoB), []string{"task-b1", "task-bc"}) {
		t.Fatalf("Bob and Carol B cards = %v, want [task-b1 task-bc]", collectCardIDs(bTwoB))
	}
	t.Logf("request_count switch_same_source_two=%d", fake.totalRequests())

	// Any assignee with 3 visible columns (out of 4): 3 task-list requests.
	anyThreeA := callSaveFilter(t, app, map[string]any{
		"name":      "Any 3 cols A",
		"assignees": []string{},
		"columns":   []string{testColBack, testColTodo, testColProg},
	})
	anyThreeB := callSaveFilter(t, app, map[string]any{
		"name":      "Any 3 cols B",
		"assignees": []string{},
		"columns":   []string{testColBack, testColTodo, testColProg},
		"text":      "nobody",
	})
	fake.resetCounts()
	bAnyA := callViewBoard(t, app, anyThreeA)
	if got := fake.count("/api-v2/task-list"); got != 3 {
		t.Fatalf("any assignee with 3 visible columns expected 3 task-list requests, got %d", got)
	}
	if !slices.Equal(collectColumnIDs(bAnyA), []string{testColBack, testColTodo, testColProg}) {
		t.Fatalf("visible columns = %v, hidden col-done must be omitted", collectColumnIDs(bAnyA))
	}
	if !slices.Contains(collectCardIDs(bAnyA), "task-unassigned") {
		t.Fatalf("expected unassigned task in any-assignee filter, got %v", collectCardIDs(bAnyA))
	}
	t.Logf("request_count any_3_visible_cols=%d", fake.count("/api-v2/task-list"))

	// Switch to second filter with the same 3 columns source: 0 requests.
	fake.resetCounts()
	bAnyB := callViewBoard(t, app, anyThreeB)
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("switch same-source (3 columns) expected 0 requests, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bAnyB), []string{"task-unassigned"}) {
		t.Fatalf("Any 3 cols B cards = %v, want [task-unassigned]", collectCardIDs(bAnyB))
	}
	t.Logf("request_count switch_same_source_cols=%d", fake.totalRequests())

	// Paginated me query: 6 tasks assigned to viewer (including archived, deleted, and other board) with maxPageSize=2 -> 3 task-list requests.
	fakePaged := newFakeYGServer(t)
	fakePaged.setMaxPageSize(2)
	appPaged, _, _ := newInProcessTestApp(t, fakePaged, 60*time.Second)
	bPaged := callViewBoard(t, appPaged, filterIDAll)
	if got := fakePaged.count("/api-v2/task-list"); got != 3 {
		t.Fatalf("paginated me query expected 3 task-list requests, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bPaged), []string{"task-1", "task-2", "task-3"}) {
		t.Fatalf("paginated cards = %v, want [task-1 task-2 task-3]", collectCardIDs(bPaged))
	}
	t.Logf("request_count me_paginated_max2=%d", fakePaged.count("/api-v2/task-list"))
}

func TestYouGileFilterCriteria(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	cols := []ygColumn{
		{ID: testColBack, Title: "Backlog"},
		{ID: testColTodo, Title: "To do"},
		{ID: testColProg, Title: "In progress"},
		{ID: testColDone, Title: "Done"},
	}
	catalog := map[string]stickerMeta{
		"s-prio": {
			Name: "Priority",
			States: map[string]stickerStateMeta{
				"p-high": {Name: "High"},
				"p-med":  {Name: "Medium"},
				"p-low":  {Name: "Low"},
			},
		},
		"s-type": {
			Name: "Type",
			States: map[string]stickerStateMeta{
				"t-bug":  {Name: "Bug"},
				"t-feat": {Name: "Feature"},
			},
		},
	}
	tasks := []ygTask{
		{
			ID:            "t-overdue",
			Title:         "Fix checkout \u0410lert",
			ColumnID:      testColProg,
			IDTaskProject: "SER-1088",
			Assigned:      []string{testViewerID},
			Deadline:      &ygDeadline{Deadline: now.Add(-1 * time.Hour).UnixMilli()},
			Stickers:      map[string]string{"s-prio": "p-high", "s-type": "t-bug"},
		},
		{
			ID:            "t-done-overdue",
			Title:         "Old done task",
			ColumnID:      testColDone,
			IDTaskProject: "SER-1089",
			Assigned:      []string{testViewerID},
			Completed:     true,
			Deadline:      &ygDeadline{Deadline: now.Add(-24 * time.Hour).UnixMilli()},
			Stickers:      map[string]string{"s-prio": "p-high", "s-type": "t-feat"},
		},
		{
			ID:           "t-exact-7d",
			Title:        "Seven day boundary",
			ColumnID:     testColTodo,
			IDTaskCommon: "CMN-77",
			Assigned:     []string{testOtherID},
			Deadline:     &ygDeadline{Deadline: now.Add(7 * 24 * time.Hour).UnixMilli()},
			Stickers:     map[string]string{"s-prio": "p-med", "s-type": "t-bug"},
		},
		{
			ID:            "t-over-7d",
			Title:         "Past seven days",
			ColumnID:      testColTodo,
			IDTaskProject: "SER-1091",
			Assigned:      []string{testOtherID},
			Deadline:      &ygDeadline{Deadline: now.Add(7*24*time.Hour + time.Second).UnixMilli()},
			Stickers:      map[string]string{"s-prio": "p-low", "s-type": "t-bug"},
		},
		{
			ID:            "t-no-deadline",
			Title:         "Unassigned empty sticker",
			ColumnID:      testColBack,
			IDTaskProject: "SER-1092",
			Stickers:      map[string]string{"s-prio": "empty", "s-type": "-"},
		},
		{
			ID:            "t-archived",
			Title:         "SER-1088 archived",
			ColumnID:      testColProg,
			IDTaskProject: "SER-1093",
			Assigned:      []string{testViewerID},
			Archived:      true,
			Stickers:      map[string]string{"s-prio": "p-high", "s-type": "t-bug"},
		},
		{
			ID:            "t-deleted",
			Title:         "SER-1088 deleted",
			ColumnID:      testColProg,
			IDTaskProject: "SER-1094",
			Assigned:      []string{testViewerID},
			Deleted:       true,
			Stickers:      map[string]string{"s-prio": "p-high", "s-type": "t-bug"},
		},
	}

	cases := []struct {
		name     string
		filter   boardFilter
		wantCols []string
		wantIDs  []string
	}{
		{
			name:     "default all behavior excludes archived and deleted",
			filter:   allBoardFilter(),
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-done-overdue", "t-overdue"},
		},
		{
			name:     "columns subset skips disappeared id",
			filter:   boardFilter{Columns: []string{testColProg, "gone-col"}, Assignees: []string{}},
			wantCols: []string{testColProg},
			wantIDs:  []string{"t-overdue"},
		},
		{
			name:     "all disappeared columns fall back to all columns",
			filter:   boardFilter{Columns: []string{"gone-1", "gone-2"}, Assignees: []string{}},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-done-overdue", "t-exact-7d", "t-no-deadline", "t-over-7d", "t-overdue"},
		},
		{
			name:     "assignees empty includes unassigned",
			filter:   boardFilter{Assignees: []string{}},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-done-overdue", "t-exact-7d", "t-no-deadline", "t-over-7d", "t-overdue"},
		},
		{
			name:     "assignees specific user",
			filter:   boardFilter{Assignees: []string{testOtherID}},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-exact-7d", "t-over-7d"},
		},
		{
			name:     "stickers OR within sticker and AND across stickers",
			filter:   boardFilter{Assignees: []string{}, Stickers: []string{"p-high", "p-med", "t-bug"}},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-exact-7d", "t-overdue"},
		},
		{
			name:     "stickers empty and dash do not match",
			filter:   boardFilter{Assignees: []string{}, Stickers: []string{"empty"}},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  nil,
		},
		{
			name:     "hideCompleted excludes completed",
			filter:   boardFilter{Assignees: []string{"me"}, HideCompleted: true},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-overdue"},
		},
		{
			name:     "deadline overdue excludes completed",
			filter:   boardFilter{Assignees: []string{}, Deadline: deadlineOverdue},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-overdue"},
		},
		{
			name:     "deadline week includes overdue and exact 7 days",
			filter:   boardFilter{Assignees: []string{}, Deadline: deadlineWeek},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-done-overdue", "t-exact-7d", "t-overdue"},
		},
		{
			name:     "deadline none matches only tasks without deadline",
			filter:   boardFilter{Assignees: []string{}, Deadline: deadlineNone},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-no-deadline"},
		},
		{
			name:     "text matches project key case-insensitively",
			filter:   boardFilter{Assignees: []string{}, Text: "ser-1088"},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-overdue"},
		},
		{
			name:     "text matches common key case-insensitively",
			filter:   boardFilter{Assignees: []string{}, Text: "cmn-77"},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-exact-7d"},
		},
		{
			name:     "text matches unicode title case-insensitively",
			filter:   boardFilter{Assignees: []string{}, Text: "\u0430lert"},
			wantCols: []string{testColBack, testColTodo, testColProg, testColDone},
			wantIDs:  []string{"t-overdue"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vis := resolveVisibleColumns(cols, tc.filter.Columns)
			gotCols := make([]string, len(vis))
			colSet := make(map[string]bool, len(vis))
			for i, c := range vis {
				gotCols[i] = c.ID
				colSet[c.ID] = true
			}
			if !slices.Equal(gotCols, tc.wantCols) {
				t.Fatalf("visible columns = %v, want %v", gotCols, tc.wantCols)
			}
			assignees := resolveAssignees(tc.filter.Assignees, testViewerID)
			groups := compileStickerGroups(tc.filter.Stickers, catalog, tasks)
			var gotIDs []string
			for _, task := range tasks {
				if !colSet[task.ColumnID] {
					continue
				}
				if matchesBoardFilter(task, tc.filter, assignees, groups, now) {
					gotIDs = append(gotIDs, task.ID)
				}
			}
			slices.Sort(gotIDs)
			if !slices.Equal(gotIDs, tc.wantIDs) {
				t.Fatalf("matched tasks = %v, want %v", gotIDs, tc.wantIDs)
			}
		})
	}
}

func TestYouGileFilterStorageAndLifecycle(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)
	m, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatal(err)
	}

	fake := newFakeYGServer(t)
	app, stateDir, _ := newInProcessTestApp(t, fake, 60*time.Second)
	ctx := context.Background()
	filtersPath := filepath.Join(stateDir, filtersFileName)

	// Corrupt filters.json degrades to all without failing.
	if err := os.WriteFile(filtersPath, []byte("{broken json"), 0o600); err != nil {
		t.Fatal(err)
	}
	bCorrupt := callViewBoard(t, app, "")
	if bCorrupt.Filters == nil || len(bCorrupt.Filters.Items) != 1 || bCorrupt.Filters.Items[0].ID != filterIDAll || !bCorrupt.Filters.Items[0].Active {
		t.Fatalf("corrupt filters.json should fall back to active all, got %+v", bCorrupt.Filters)
	}

	// Wrong version also degrades to all.
	if err := os.WriteFile(filtersPath, []byte(`{"version":99,"active":"f_old","filters":[{"id":"f_old","name":"Old"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bWrongVer := callViewBoard(t, app, "")
	if bWrongVer.Filters == nil || len(bWrongVer.Filters.Items) != 1 || !bWrongVer.Filters.Items[0].Active {
		t.Fatalf("wrong version filters.json should fall back to all, got %+v", bWrongVer.Filters)
	}

	// Save a filter omitting assignees -> defaults to ["me"], becomes active, written atomically.
	firstID := callSaveFilter(t, app, map[string]any{
		"name":          strings.Repeat("\u0410", 40),
		"columns":       []string{testColProg},
		"hideCompleted": true,
		"deadline":      deadlineWeek,
		"text":          "board",
	})
	info1, err := os.Stat(filtersPath)
	if err != nil {
		t.Fatal(err)
	}
	ino1 := info1.Sys().(*syscall.Stat_t).Ino

	entries, err := os.ReadDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".filters-") {
			t.Fatalf("leftover temp file in state dir: %s", e.Name())
		}
	}

	// Validate board payload with filters against board schema and manifest cross-refs.
	resBoard, err := app.viewBoard(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	rawBoard, _ := json.Marshal(resBoard.Structured)
	if err := plugin.ValidateViewForManifest(m, plugin.KindBoard, rawBoard); err != nil {
		t.Fatalf("board.filters failed schema/manifest validation: %v\n%s", err, rawBoard)
	}
	b1 := decodeBoardResult(t, resBoard)
	if b1.Filters.Items[0].ID != filterIDAll || b1.Filters.Items[0].Edit != nil || b1.Filters.Items[0].Delete != nil {
		t.Fatalf("built-in all pill must be first without edit/delete: %+v", b1.Filters.Items[0])
	}
	if b1.Filters.Items[1].ID != firstID || !b1.Filters.Items[1].Active || b1.Filters.Items[1].Edit == nil || b1.Filters.Items[1].Delete == nil {
		t.Fatalf("saved filter pill missing active/edit/delete: %+v", b1.Filters.Items[1])
	}
	if b1.Filters.Items[1].Edit.Group != "lifecycle" || b1.Filters.Items[1].Delete.Group != "lifecycle" || b1.Filters.Save.Group != "lifecycle" {
		t.Fatalf("filter actions must use group lifecycle: %+v", b1.Filters)
	}
	savedAssignees := b1.Filters.Items[1].Edit.Args["assignees"].([]any)
	if len(savedAssignees) != 1 || savedAssignees[0] != "me" {
		t.Fatalf("omitted assignees should default to [me], got %v", savedAssignees)
	}

	// Updating rewrites atomically via a new temp file + rename (new inode) and explicit [] persists.
	callSaveFilter(t, app, map[string]any{
		"id":        firstID,
		"name":      "Renamed",
		"assignees": []string{},
		"columns":   []string{testColTodo},
	})
	info2, err := os.Stat(filtersPath)
	if err != nil {
		t.Fatal(err)
	}
	if info2.Sys().(*syscall.Stat_t).Ino == ino1 {
		t.Fatalf("expected atomic rename to replace filters.json inode (old=%d)", ino1)
	}

	// Switch active via view_board and confirm persistence across restarts (both to all and back to firstID).
	_ = callViewBoard(t, app, filterIDAll)
	appAfterAll := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, newYGClient(), 60*time.Second)
	bAll := callViewBoard(t, appAfterAll, "")
	if bAll.Filters.Items[0].ID != filterIDAll || !bAll.Filters.Items[0].Active {
		t.Fatalf("switching active to all via view_board did not persist across restart: %+v", bAll.Filters.Items)
	}
	_ = callViewBoard(t, appAfterAll, firstID)
	appRestart := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, newYGClient(), 60*time.Second)
	bRestart := callViewBoard(t, appRestart, "")
	if bRestart.Filters.Items[1].ID != firstID || !bRestart.Filters.Items[1].Active || bRestart.Filters.Items[1].Title != "Renamed" {
		t.Fatalf("active filter did not persist across restart: %+v", bRestart.Filters.Items)
	}
	if got := len(bRestart.Filters.Items[1].Edit.Args["assignees"].([]any)); got != 0 {
		t.Fatalf("explicit empty assignees should persist as [], got %v", bRestart.Filters.Items[1].Edit.Args["assignees"])
	}

	// Unknown filter ID falls back to all and persists active=all.
	bUnknown := callViewBoard(t, appRestart, "f_doesnotexist")
	if !bUnknown.Filters.Items[0].Active {
		t.Fatalf("unknown filter id must fall back to all, got %+v", bUnknown.Filters.Items)
	}
	bUnknownPersist := callViewBoard(t, appRestart, "")
	if !bUnknownPersist.Filters.Items[0].Active {
		t.Fatalf("unknown filter fallback to all did not persist: %+v", bUnknownPersist.Filters.Items)
	}

	// Chip is unaffected even when a restrictive custom filter is active.
	_ = callViewBoard(t, appRestart, firstID)
	chipRes, err := appRestart.viewChip(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	chipRaw, _ := json.Marshal(chipRes.Structured)
	if !strings.Contains(string(chipRaw), `"value":"2"`) || !strings.Contains(string(chipRaw), `"tone":"bad"`) {
		t.Fatalf("view_chip must ignore active board filter, got %s", chipRaw)
	}

	// 41-rune name fails; empty name fails; updating "all" fails.
	for _, bad := range []map[string]any{
		{"name": strings.Repeat("\u0410", 41)},
		{"name": "   "},
		{"id": filterIDAll, "name": "Nope"},
		{"id": "f_missing", "name": "Nope"},
	} {
		raw, _ := json.Marshal(bad)
		if _, err := appRestart.actionSaveFilter(ctx, raw); err == nil {
			t.Fatalf("expected save_filter(%v) to fail", bad)
		}
	}

	// Fill up to 20 filters; 21st fails; updating an existing filter at cap succeeds.
	for i := 2; i <= maxSavedFilters; i++ {
		callSaveFilter(t, appRestart, map[string]any{"name": strings.Repeat("F", 1) + string(rune('A'+(i%26)))})
	}
	rawOver, _ := json.Marshal(map[string]any{"name": "Filter 21"})
	if _, err := appRestart.actionSaveFilter(ctx, rawOver); err == nil {
		t.Fatal("expected 21st saved filter to fail")
	}
	callSaveFilter(t, appRestart, map[string]any{"id": firstID, "name": "Still editable"})

	// Delete "all" fails; delete active switches back to all.
	rawDelAll, _ := json.Marshal(map[string]any{"id": filterIDAll})
	if _, err := appRestart.actionDeleteFilter(ctx, rawDelAll); err == nil {
		t.Fatal("deleting built-in all filter must fail")
	}
	rawDelActive, _ := json.Marshal(map[string]any{"id": firstID})
	if _, err := appRestart.actionDeleteFilter(ctx, rawDelActive); err != nil {
		t.Fatalf("delete active filter failed: %v", err)
	}
	bAfterDel := callViewBoard(t, appRestart, "")
	if bAfterDel.Filters.Items[0].ID != filterIDAll || !bAfterDel.Filters.Items[0].Active {
		t.Fatalf("deleting active filter must activate all, got %+v", bAfterDel.Filters.Items[0])
	}
	if len(bAfterDel.Filters.Items)-1 != maxSavedFilters-1 {
		t.Fatalf("expected %d saved filters after delete, got %d", maxSavedFilters-1, len(bAfterDel.Filters.Items)-1)
	}
}

func TestYouGileToolsListNoNetwork(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "server")
	buildReproducible(t, bin)
	pluginDir := copyPluginDir(t, bin)
	fake := newFakeYGServer(t)
	ctx := context.Background()

	// Cold start with a saved filter and zero cache: tools/list must not touch the network.
	stateDir := t.TempDir()
	secretsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(secretsDir, secretAPIKey), []byte(testAPIKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	savedJSON := `{"version":1,"active":"f_1","filters":[{"id":"f_1","name":"Cached","columns":["col-x"],"assignees":["usr-x","` + testViewerID + `"],"stickers":["stk-x"],"hideCompleted":false,"deadline":"any","text":""}]}`
	if err := os.WriteFile(filepath.Join(stateDir, filtersFileName), []byte(savedJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sdk.EnvStateDir, stateDir)
	t.Setenv(sdk.EnvSecretsDir, secretsDir)
	t.Setenv(envAPIBase, fake.apiURL())

	fake.setForbidRequests(t)
	appCold := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, newYGClient(), 60*time.Second)
	coldSchema := appCold.saveFilterSchema(ctx)
	props := coldSchema["properties"].(map[string]any)
	colOneOf := props["columns"].(map[string]any)["items"].(map[string]any)["oneOf"].([]map[string]any)
	if len(colOneOf) != 1 || colOneOf[0]["const"] != "col-x" || colOneOf[0]["title"] != "col-x" {
		t.Fatalf("expected uncached column title to equal id, got %+v", colOneOf)
	}
	assigneeOneOf := props["assignees"].(map[string]any)["items"].(map[string]any)["oneOf"].([]map[string]any)
	if len(assigneeOneOf) != 3 || assigneeOneOf[0]["const"] != "me" || assigneeOneOf[0]["title"] != "Me" || assigneeOneOf[1]["title"] != "usr-x" {
		t.Fatalf("expected me/Me plus uncached assignee fallback, got %+v", assigneeOneOf)
	}
	stickerOneOf := props["stickers"].(map[string]any)["items"].(map[string]any)["oneOf"].([]map[string]any)
	if len(stickerOneOf) != 1 || stickerOneOf[0]["title"] != "stk-x" {
		t.Fatalf("expected uncached sticker fallback to id, got %+v", stickerOneOf)
	}

	// Warm metadata via view_board, then restart a new process sharing stateDir and call ListTools with network forbidden.
	fake.setForbidRequests(nil)
	_ = callViewBoard(t, appCold, filterIDAll)

	ctxFile := filepath.Join(t.TempDir(), "context.json")
	if err := os.WriteFile(ctxFile, []byte(`{"contourId":1,"contourName":"acme","settings":{"board":"`+testBoardID+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := plugin.Start(ctx, plugin.ClientOptions{
		Dir:            pluginDir,
		Command:        []string{"bin/server"},
		RequestTimeout: 10 * time.Second,
		ExtraEnv: []string{
			"AACP_PLUGIN_ID=yougile",
			"AACP_PLUGIN_INSTANCE=yougile_acme",
			"AACP_PLUGIN_CONTOUR=acme",
			"AACP_PLUGIN_STATE_DIR=" + stateDir,
			"AACP_PLUGIN_SECRETS_DIR=" + secretsDir,
			"AACP_PLUGIN_CONTEXT_FILE=" + ctxFile,
			envAPIBase + "=" + fake.apiURL(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	fake.resetCounts()
	fake.setForbidRequests(t)
	tools, err := c.ListTools(ctx)
	fake.setForbidRequests(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if tool.Name == "save_filter" {
			tp := tool.InputSchema["properties"].(map[string]any)
			ao := tp["assignees"].(map[string]any)["items"].(map[string]any)["oneOf"].([]any)
			firstAssignee := ao[0].(map[string]any)
			if firstAssignee["const"] != "me" || firstAssignee["title"] != "Me" {
				t.Fatalf("expected first assignee option to be me/Me, got %+v", firstAssignee)
			}
			foundOther := false
			for _, item := range ao {
				m := item.(map[string]any)
				if m["const"] == testViewerID || m["title"] == "Alice Example" {
					t.Fatalf("current viewer must not appear in persisted save_filter assignees options: %+v", ao)
				}
				if m["const"] == testOtherID && m["title"] == "Bob Reviewer" {
					foundOther = true
				}
			}
			if !foundOther {
				t.Fatalf("expected Bob Reviewer in persisted assignees options, got %+v", ao)
			}
			so := tp["stickers"].(map[string]any)["items"].(map[string]any)["oneOf"].([]any)
			foundLabel := false
			for _, item := range so {
				m := item.(map[string]any)
				if m["const"] == "state-high" && m["title"] == "Priority: High" {
					foundLabel = true
				}
			}
			if !foundLabel {
				t.Fatalf("expected persisted sticker label 'Priority: High' without network, got %+v", so)
			}
		}
	}
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("expected 0 HTTP requests during tools/list, got %d", got)
	}
}

func TestYouGileFilter429Stale(t *testing.T) {
	fake := newFakeYGServer(t)
	app, _, advance := newInProcessTestApp(t, fake, 40*time.Millisecond)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	anyColID := callSaveFilter(t, app, map[string]any{
		"name":      "Any todo",
		"assignees": []string{},
		"columns":   []string{testColTodo},
	})
	b1 := callViewBoard(t, app, anyColID)
	if len(b1.Columns) != 1 || len(b1.Columns[0].Cards) != 1 {
		t.Fatalf("unexpected initial filtered board: %+v", b1)
	}
	time.Sleep(60 * time.Millisecond)
	fake.resetCounts()
	fake.set429(true, "60")

	bStale := callViewBoard(t, app, anyColID)
	if !strings.Contains(strings.ToLower(bStale.Title), "stale") {
		t.Fatalf("expected stale marker on 429 for column source, got %q", bStale.Title)
	}
	if len(bStale.Columns) != 1 || len(bStale.Columns[0].Cards) != 1 {
		t.Fatalf("expected cached card in stale response, got %+v", bStale.Columns)
	}

	// During Retry-After cooldown, zero requests.
	fake.resetCounts()
	next := now.Add(10 * time.Second)
	advance(&next)
	_ = callViewBoard(t, app, anyColID)
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("expected 0 requests during Retry-After cooldown, got %d", got)
	}
}
