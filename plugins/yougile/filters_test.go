package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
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

var updateTestdata = flag.Bool("update", false, "rewrite the board filter examples in testdata")

type boardRespView struct {
	Title   string           `json:"title"`
	Filter  *sdk.FilterBlock `json:"filter"`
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

func tok(field, op, value string) sdk.FilterToken {
	return sdk.FilterToken{Field: field, Op: op, Value: value}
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

func activePills(b boardRespView) []string {
	var out []string
	for _, s := range b.Filter.Saved {
		if s.Active {
			out = append(out, s.ID)
		}
	}
	return out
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
	// The fake server dates its tasks from the real clock, so the plugin's
	// clock starts there too: a fixed date would turn "overdue" into "due"
	// as the calendar moves on.
	now := time.Now().UTC()
	cli := newYGClient()
	cli.now = func() time.Time { return now }
	app := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, cli, taskTTL)
	return app, stateDir, func(next *time.Time) {
		now = *next
	}
}

func callViewBoard(t *testing.T, app *yougilePlugin, filter *sdk.FilterArg) boardRespView {
	t.Helper()
	var raw json.RawMessage
	if filter != nil {
		var err error
		if raw, err = json.Marshal(map[string]any{"filter": filter}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := app.viewBoard(context.Background(), raw)
	if err != nil {
		t.Fatalf("viewBoard(%+v) failed: %v", filter, err)
	}
	return decodeBoardResult(t, res)
}

func applyTokens(t *testing.T, app *yougilePlugin, text string, tokens ...sdk.FilterToken) boardRespView {
	t.Helper()
	return callViewBoard(t, app, &sdk.FilterArg{Tokens: tokens, Text: text})
}

func callFilterAction(app *yougilePlugin, tool string, args map[string]any) (*sdk.CallResult, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	t := app.filters.SaveFilterTool(app.filterViewFor)
	if tool == sdk.DeleteFilterToolName {
		t = app.filters.DeleteFilterTool(app.filterViewFor)
	}
	return t.Call(context.Background(), raw)
}

func callSaveFilter(t *testing.T, app *yougilePlugin, args map[string]any) string {
	t.Helper()
	res, err := callFilterAction(app, sdk.SaveFilterToolName, args)
	if err != nil {
		t.Fatalf("save_filter(%v) failed: %v", args, err)
	}
	raw, _ := json.Marshal(res.Structured)
	var out struct {
		OK       bool   `json:"ok"`
		FilterID string `json:"filterId"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || !out.OK || out.FilterID == "" {
		t.Fatalf("unexpected save_filter result: %s (%v)", raw, err)
	}
	return out.FilterID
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

	// An empty store opens with Mine: one task list of the viewer, as before.
	bMine := callViewBoard(t, app, nil)
	if got := fake.count("/api-v2/task-list"); got != 1 {
		t.Fatalf("Mine expected 1 task-list request, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bMine), []string{"task-1", "task-2", "task-3"}) || !slices.Equal(activePills(bMine), []string{builtinMine}) {
		t.Fatalf("Mine cards = %v, active %v", collectCardIDs(bMine), activePills(bMine))
	}
	t.Logf("request_count mine_cold=%d total_cold=%d", fake.count("/api-v2/task-list"), fake.totalRequests())

	fake.resetCounts()
	_ = callViewBoard(t, app, nil)
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("repeat within TTL expected 0 requests, got %d", got)
	}

	// Another filter reading the viewer's list: 0 requests.
	fake.resetCounts()
	bMeOpen := applyTokens(t, app, "", tok(fieldAssignee, "=", sdk.FilterMe), tok(fieldCompleted, "=", "no"))
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("same source (me) expected 0 requests, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bMeOpen), []string{"task-1", "task-2"}) || len(activePills(bMeOpen)) != 0 {
		t.Fatalf("me + open cards = %v, active %v", collectCardIDs(bMeOpen), activePills(bMeOpen))
	}

	// Two people: two task lists, merged without duplicates.
	fake.resetCounts()
	bTwo := applyTokens(t, app, "", tok(fieldAssignee, "=", testOtherID), tok(fieldAssignee, "=", testCarolID))
	if got := fake.count("/api-v2/task-list"); got != 2 {
		t.Fatalf("two assignees expected 2 task-list requests, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bTwo), []string{"task-1", "task-b1", "task-bc", "task-c1"}) {
		t.Fatalf("two assignees cards = %v (must be deduplicated)", collectCardIDs(bTwo))
	}
	fake.resetCounts()
	bTwoText := applyTokens(t, app, "bob", tok(fieldAssignee, "=", testCarolID), tok(fieldAssignee, "=", testOtherID))
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("same two assignees expected 0 requests, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bTwoText), []string{"task-b1", "task-bc"}) {
		t.Fatalf("two assignees + text cards = %v", collectCardIDs(bTwoText))
	}

	// Any assignee in three columns: one list per visible column.
	cols := []sdk.FilterToken{tok(fieldColumn, "=", testColBack), tok(fieldColumn, "=", testColTodo), tok(fieldColumn, "=", testColProg)}
	fake.resetCounts()
	bCols := applyTokens(t, app, "", cols...)
	if got := fake.count("/api-v2/task-list"); got != 3 {
		t.Fatalf("three columns expected 3 task-list requests, got %d", got)
	}
	if !slices.Equal(collectColumnIDs(bCols), []string{testColBack, testColTodo, testColProg}) || !slices.Contains(collectCardIDs(bCols), "task-unassigned") {
		t.Fatalf("three columns: columns %v, cards %v", collectColumnIDs(bCols), collectCardIDs(bCols))
	}
	fake.resetCounts()
	bNobody := applyTokens(t, app, "nobody", cols...)
	if got := fake.totalRequests(); got != 0 || !slices.Equal(collectCardIDs(bNobody), []string{"task-unassigned"}) {
		t.Fatalf("same columns + text: %d requests, cards %v", got, collectCardIDs(bNobody))
	}
	fake.resetCounts()
	bUnassigned := applyTokens(t, app, "", append(slices.Clone(cols), tok(fieldAssignee, "=", sdk.FilterNone))...)
	if got := fake.totalRequests(); got != 0 || !slices.Equal(collectCardIDs(bUnassigned), []string{"task-unassigned"}) {
		t.Fatalf("nobody assigned reads the columns: %d requests, cards %v", got, collectCardIDs(bUnassigned))
	}

	// Back to Mine and to the same columns: everything is cached.
	fake.resetCounts()
	if b := callViewBoard(t, app, &sdk.FilterArg{Saved: builtinMine}); !slices.Equal(activePills(b), []string{builtinMine}) {
		t.Fatalf("saved mine active = %v", activePills(b))
	}
	_ = applyTokens(t, app, "", cols...)
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("switching back and forth within the TTL expected 0 requests, got %d", got)
	}

	// The board's base, no tokens: every task of every column.
	fakeBase := newFakeYGServer(t)
	appBase, _, _ := newInProcessTestApp(t, fakeBase, 60*time.Second)
	bBase := applyTokens(t, appBase, "")
	if got := fakeBase.count("/api-v2/task-list"); got != 4 {
		t.Fatalf("no tokens expected one task list per column (4), got %d", got)
	}
	if !slices.Equal(collectCardIDs(bBase), []string{"task-1", "task-2", "task-3"}) || len(activePills(bBase)) != 0 {
		t.Fatalf("no tokens: cards %v, active %v", collectCardIDs(bBase), activePills(bBase))
	}

	// Paginated viewer list: maxPageSize=2 over 6 tasks takes 3 requests.
	fakePaged := newFakeYGServer(t)
	fakePaged.setMaxPageSize(2)
	appPaged, _, _ := newInProcessTestApp(t, fakePaged, 60*time.Second)
	bPaged := callViewBoard(t, appPaged, nil)
	if got := fakePaged.count("/api-v2/task-list"); got != 3 {
		t.Fatalf("paginated me query expected 3 task-list requests, got %d", got)
	}
	if !slices.Equal(collectCardIDs(bPaged), []string{"task-1", "task-2", "task-3"}) {
		t.Fatalf("paginated cards = %v, want [task-1 task-2 task-3]", collectCardIDs(bPaged))
	}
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
		"s-prio": {Name: "Priority", States: map[string]stickerStateMeta{"p-high": {Name: "High"}, "p-med": {Name: "Medium"}, "p-low": {Name: "Low"}}},
		"s-type": {Name: "Type", States: map[string]stickerStateMeta{"t-bug": {Name: "Bug"}, "t-feat": {Name: "Feature"}}},
	}
	tasks := []ygTask{
		{ID: "t-overdue", Title: "Fix checkout \u0410lert", ColumnID: testColProg, IDTaskProject: "SER-1088", Assigned: []string{testViewerID},
			Deadline: &ygDeadline{Deadline: now.Add(-1 * time.Hour).UnixMilli()}, Stickers: map[string]string{"s-prio": "p-high", "s-type": "t-bug"}},
		{ID: "t-done-overdue", Title: "Old done task", ColumnID: testColDone, IDTaskProject: "SER-1089", Assigned: []string{testViewerID}, Completed: true,
			Deadline: &ygDeadline{Deadline: now.Add(-24 * time.Hour).UnixMilli()}, Stickers: map[string]string{"s-prio": "p-high", "s-type": "t-feat"}},
		{ID: "t-exact-7d", Title: "Seven day boundary", ColumnID: testColTodo, IDTaskCommon: "CMN-77", Assigned: []string{testOtherID},
			Deadline: &ygDeadline{Deadline: now.Add(7 * 24 * time.Hour).UnixMilli()}, Stickers: map[string]string{"s-prio": "p-med", "s-type": "t-bug"}},
		{ID: "t-over-7d", Title: "Past seven days", ColumnID: testColTodo, IDTaskProject: "SER-1091", Assigned: []string{testOtherID},
			Deadline: &ygDeadline{Deadline: now.Add(7*24*time.Hour + time.Second).UnixMilli()}, Stickers: map[string]string{"s-prio": "p-low", "s-type": "t-bug"}},
		{ID: "t-no-deadline", Title: "Unassigned empty sticker", ColumnID: testColBack, IDTaskProject: "SER-1092", Stickers: map[string]string{"s-prio": "empty", "s-type": "-"}},
		{ID: "t-archived", Title: "SER-1088 archived", ColumnID: testColProg, IDTaskProject: "SER-1093", Assigned: []string{testViewerID}, Archived: true,
			Stickers: map[string]string{"s-prio": "p-high", "s-type": "t-bug"}},
		{ID: "t-deleted", Title: "SER-1088 deleted", ColumnID: testColProg, IDTaskProject: "SER-1094", Assigned: []string{testViewerID}, Deleted: true,
			Stickers: map[string]string{"s-prio": "p-high", "s-type": "t-bug"}},
	}
	allCols := []string{testColBack, testColTodo, testColProg, testColDone}
	everyone := []string{"t-done-overdue", "t-exact-7d", "t-no-deadline", "t-over-7d", "t-overdue"}
	prio, typ := stickerFieldID("s-prio"), stickerFieldID("s-type")

	cases := []struct {
		name     string
		tokens   []sdk.FilterToken
		text     string
		wantCols []string
		wantIDs  []string
	}{
		{"no tokens: all but archived and deleted", nil, "", allCols, everyone},
		{"mine", []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterMe)}, "", allCols, []string{"t-done-overdue", "t-overdue"}},
		{"columns skip a vanished one", []sdk.FilterToken{tok(fieldColumn, "=", testColProg), tok(fieldColumn, "=", "gone-col")}, "", []string{testColProg}, []string{"t-overdue"}},
		{"only vanished columns show all", []sdk.FilterToken{tok(fieldColumn, "=", "gone-1"), tok(fieldColumn, "=", "gone-2")}, "", allCols, everyone},
		{"column is not", []sdk.FilterToken{tok(fieldColumn, "!=", testColDone)}, "", []string{testColBack, testColTodo, testColProg}, []string{"t-exact-7d", "t-no-deadline", "t-over-7d", "t-overdue"}},
		{"assignee", []sdk.FilterToken{tok(fieldAssignee, "=", testOtherID)}, "", allCols, []string{"t-exact-7d", "t-over-7d"}},
		{"assignee is not me", []sdk.FilterToken{tok(fieldAssignee, "!=", sdk.FilterMe)}, "", allCols, []string{"t-exact-7d", "t-no-deadline", "t-over-7d"}},
		{"nobody assigned", []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterNone)}, "", allCols, []string{"t-no-deadline"}},
		{"anybody assigned", []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterAny)}, "", allCols, []string{"t-done-overdue", "t-exact-7d", "t-over-7d", "t-overdue"}},
		{"stickers: or within, and across", []sdk.FilterToken{tok(prio, "=", "p-high"), tok(prio, "=", "p-med"), tok(typ, "=", "t-bug")}, "", allCols, []string{"t-exact-7d", "t-overdue"}},
		{"sticker is not", []sdk.FilterToken{tok(prio, "!=", "p-high")}, "", allCols, []string{"t-exact-7d", "t-no-deadline", "t-over-7d"}},
		{"sticker empty", []sdk.FilterToken{tok(prio, "=", sdk.FilterNone)}, "", allCols, []string{"t-no-deadline"}},
		{"sticker set", []sdk.FilterToken{tok(typ, "=", sdk.FilterAny)}, "", allCols, []string{"t-done-overdue", "t-exact-7d", "t-over-7d", "t-overdue"}},
		{"not completed", []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterMe), tok(fieldCompleted, "=", "no")}, "", allCols, []string{"t-overdue"}},
		{"completed", []sdk.FilterToken{tok(fieldCompleted, "=", "yes")}, "", allCols, []string{"t-done-overdue"}},
		{"overdue leaves completed out", []sdk.FilterToken{tok(fieldDue, "=", dueOverdue)}, "", allCols, []string{"t-overdue"}},
		{"next 7 days holds overdue and the boundary", []sdk.FilterToken{tok(fieldDue, "=", dueWeek)}, "", allCols, []string{"t-done-overdue", "t-exact-7d", "t-overdue"}},
		{"no due date", []sdk.FilterToken{tok(fieldDue, "=", sdk.FilterNone)}, "", allCols, []string{"t-no-deadline"}},
		{"any due date", []sdk.FilterToken{tok(fieldDue, "=", sdk.FilterAny)}, "", allCols, []string{"t-done-overdue", "t-exact-7d", "t-over-7d", "t-overdue"}},
		{"text in the project key", nil, "ser-1088", allCols, []string{"t-overdue"}},
		{"text in the common key", nil, "cmn-77", allCols, []string{"t-exact-7d"}},
		{"text in a unicode title", nil, "\u0430lert", allCols, []string{"t-overdue"}},
	}

	view := boardFilterView(cols, catalog)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set, err := sdk.NormalizeFilter(view.Fields, sdk.FilterSet{Tokens: tc.tokens, Text: tc.text})
			if err != nil {
				t.Fatal(err)
			}
			set = set.ResolveMe(testViewerID)
			vis := visibleColumns(cols, set)
			gotCols := make([]string, len(vis))
			for i, c := range vis {
				gotCols[i] = c.ID
			}
			if !slices.Equal(gotCols, tc.wantCols) {
				t.Fatalf("visible columns = %v, want %v", gotCols, tc.wantCols)
			}
			var gotIDs []string
			for _, task := range tasks {
				if slices.Contains(gotCols, task.ColumnID) && taskMatches(task, set, view.Fields, now) {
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
	bin := sharedServerBin(t)
	pluginDir := copyPluginDir(t, bin)
	m, err := plugin.LoadManifest(pluginDir)
	if err != nil {
		t.Fatal(err)
	}

	fake := newFakeYGServer(t)
	app, stateDir, _ := newInProcessTestApp(t, fake, 60*time.Second)
	ctx := context.Background()
	filtersPath := filepath.Join(stateDir, sdk.FilterFileName)

	// A broken filters.json opens Mine without failing.
	if err := os.WriteFile(filtersPath, []byte("{broken json"), 0o600); err != nil {
		t.Fatal(err)
	}
	bBroken := callViewBoard(t, app, nil)
	if len(bBroken.Filter.Saved) != 1 || bBroken.Filter.Saved[0].ID != builtinMine || !bBroken.Filter.Saved[0].Builtin || !bBroken.Filter.Saved[0].Active {
		t.Fatalf("broken filters.json should open Mine, got %+v", bBroken.Filter.Saved)
	}

	// The board's fields: people, columns, a field per sticker, due, completed.
	var fieldIDs []string
	for _, f := range bBroken.Filter.Fields {
		fieldIDs = append(fieldIDs, f.ID)
	}
	if want := []string{fieldAssignee, fieldColumn, stickerFieldID("sticker-prio"), stickerFieldID("sticker-sprint"), fieldDue, fieldCompleted}; !slices.Equal(fieldIDs, want) {
		t.Fatalf("filter fields = %v, want %v", fieldIDs, want)
	}

	firstID := callSaveFilter(t, app, map[string]any{
		"view":   boardViewID,
		"name":   strings.Repeat("\u0410", 40),
		"tokens": []sdk.FilterToken{tok(fieldColumn, "=", testColProg), tok(fieldCompleted, "=", "no"), tok(fieldDue, "=", dueWeek)},
		"text":   "board",
	})
	info1, err := os.Stat(filtersPath)
	if err != nil {
		t.Fatal(err)
	}
	ino1 := info1.Sys().(*syscall.Stat_t).Ino

	resBoard, err := app.viewBoard(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	rawBoard, _ := json.Marshal(resBoard.Structured)
	if err := plugin.ValidateViewForManifest(m, plugin.KindBoard, rawBoard); err != nil {
		t.Fatalf("board.filter failed schema/manifest validation: %v\n%s", err, rawBoard)
	}
	b1 := decodeBoardResult(t, resBoard)
	if !slices.Equal(activePills(b1), []string{firstID}) || b1.Filter.Saved[1].ID != firstID || b1.Filter.Saved[1].Builtin {
		t.Fatalf("saved filter not active after save: %+v", b1.Filter.Saved)
	}
	var labels []string
	for _, tk := range b1.Filter.Tokens {
		labels = append(labels, tk.Label)
	}
	if want := []string{"In progress", "Next 7 days", "No"}; !slices.Equal(labels, want) || b1.Filter.Text != "board" {
		t.Fatalf("applied chips = %v text %q, want %v", labels, b1.Filter.Text, want)
	}
	if !slices.Equal(collectColumnIDs(b1), []string{testColProg}) {
		t.Fatalf("saved filter columns = %v", collectColumnIDs(b1))
	}

	// Renaming rewrites the file through a temp file and a rename.
	callSaveFilter(t, app, map[string]any{"view": boardViewID, "id": firstID, "name": "Renamed", "tokens": []sdk.FilterToken{tok(fieldColumn, "=", testColTodo)}})
	info2, err := os.Stat(filtersPath)
	if err != nil {
		t.Fatal(err)
	}
	if info2.Sys().(*syscall.Stat_t).Ino == ino1 {
		t.Fatalf("expected atomic rename to replace filters.json inode (old=%d)", ino1)
	}

	// The active filter survives a restart, both Mine and the saved one.
	_ = callViewBoard(t, app, &sdk.FilterArg{Saved: builtinMine})
	appAfterMine := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, newYGClient(), 60*time.Second)
	if b := callViewBoard(t, appAfterMine, nil); !slices.Equal(activePills(b), []string{builtinMine}) {
		t.Fatalf("Mine did not stay active across a restart: %+v", b.Filter.Saved)
	}
	_ = callViewBoard(t, appAfterMine, &sdk.FilterArg{Saved: firstID})
	appRestart := newYouGilePlugin(&sdk.ContourContext{Settings: map[string]any{"board": testBoardID}}, newYGClient(), 60*time.Second)
	bRestart := callViewBoard(t, appRestart, nil)
	if !slices.Equal(activePills(bRestart), []string{firstID}) || bRestart.Filter.Saved[1].Title != "Renamed" || !slices.Equal(collectColumnIDs(bRestart), []string{testColTodo}) {
		t.Fatalf("saved filter did not stay active across a restart: %+v", bRestart.Filter.Saved)
	}

	// A saved id that is gone opens Mine.
	if b := callViewBoard(t, appRestart, &sdk.FilterArg{Saved: "f_doesnotexist"}); !slices.Equal(activePills(b), []string{builtinMine}) {
		t.Fatalf("unknown saved filter must open Mine, got %v", activePills(b))
	}

	// The chip ignores the board filter.
	_ = callViewBoard(t, appRestart, &sdk.FilterArg{Saved: firstID})
	chipRes, err := appRestart.viewChip(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	chipRaw, _ := json.Marshal(chipRes.Structured)
	if !strings.Contains(string(chipRaw), `"value":"2"`) || !strings.Contains(string(chipRaw), `"tone":"bad"`) {
		t.Fatalf("view_chip must ignore active board filter, got %s", chipRaw)
	}

	// A filter the board cannot apply fails the view instead of emptying it.
	for _, bad := range []*sdk.FilterArg{
		{Tokens: []sdk.FilterToken{tok("reviewer", "=", sdk.FilterMe)}},
		{Tokens: []sdk.FilterToken{tok(fieldDue, "!=", dueWeek)}},
		{Tokens: []sdk.FilterToken{tok(fieldColumn, "=", sdk.FilterMe)}},
	} {
		raw, _ := json.Marshal(map[string]any{"filter": bad})
		if _, err := appRestart.viewBoard(ctx, raw); !errors.Is(err, sdk.ErrBadFilter) {
			t.Fatalf("view_board(%+v) = %v, want bad_filter", bad, err)
		}
	}
	if _, err := appRestart.viewBoard(ctx, json.RawMessage(`{"filter":"all"}`)); err == nil {
		t.Fatal("the version 1 string argument must be refused")
	}

	// Built-ins stay; deleting the active filter opens Mine.
	if _, err := callFilterAction(appRestart, sdk.SaveFilterToolName, map[string]any{"view": boardViewID, "id": builtinMine, "name": "Nope"}); err == nil {
		t.Fatal("changing the built-in Mine succeeded")
	}
	if _, err := callFilterAction(appRestart, sdk.DeleteFilterToolName, map[string]any{"view": boardViewID, "id": builtinMine}); err == nil {
		t.Fatal("deleting the built-in Mine succeeded")
	}
	if _, err := callFilterAction(appRestart, sdk.SaveFilterToolName, map[string]any{"view": "task", "name": "Nope"}); !errors.Is(err, sdk.ErrBadFilter) {
		t.Fatalf("saving a filter of the task view = %v, want bad_filter", err)
	}
	if _, err := callFilterAction(appRestart, sdk.DeleteFilterToolName, map[string]any{"view": boardViewID, "id": firstID}); err != nil {
		t.Fatalf("delete active filter failed: %v", err)
	}
	bAfterDel := callViewBoard(t, appRestart, nil)
	if len(bAfterDel.Filter.Saved) != 1 || !slices.Equal(activePills(bAfterDel), []string{builtinMine}) {
		t.Fatalf("deleting the active filter must open Mine, got %+v", bAfterDel.Filter.Saved)
	}
}

// The production filters.json of version 1 holds one filter; it must come
// through as a saved board filter of tokens. The copy in testdata keeps the
// file as it was except for the ids of its two columns.
func TestYouGileFilterMigratesProductionV1(t *testing.T) {
	v1, err := os.ReadFile(filepath.Join("testdata", "filters-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeYGServer(t)
	app, stateDir, _ := newInProcessTestApp(t, fake, 60*time.Second)
	filtersPath := filepath.Join(stateDir, sdk.FilterFileName)
	if err := os.WriteFile(filtersPath, v1, 0o600); err != nil {
		t.Fatal(err)
	}
	var prod struct {
		Filters []struct {
			Columns []string `json:"columns"`
		} `json:"filters"`
	}
	if err := json.Unmarshal(v1, &prod); err != nil || len(prod.Filters) != 1 || len(prod.Filters[0].Columns) != 2 {
		t.Fatalf("testdata v1 file: %v", err)
	}
	columns := slices.Sorted(slices.Values(prod.Filters[0].Columns))

	b := callViewBoard(t, app, nil)
	if !slices.Equal(activePills(b), []string{builtinMine}) {
		t.Fatalf("v1 active \"all\" must open Mine, got %v", activePills(b))
	}
	if len(b.Filter.Saved) != 2 {
		t.Fatalf("migrated saved filters = %+v", b.Filter.Saved)
	}
	inWork := b.Filter.Saved[1]
	if inWork.ID != "f_2e47495d" || inWork.Title != "\u0412 \u0440\u0430\u0431\u043e\u0442\u0435" || inWork.Builtin || inWork.Text != "" {
		t.Fatalf("migrated filter = %+v", inWork)
	}
	var got []sdk.FilterToken
	for _, tk := range inWork.Tokens {
		got = append(got, tk.FilterToken)
	}
	want := []sdk.FilterToken{
		tok(fieldAssignee, "=", sdk.FilterMe),
		tok(fieldColumn, "=", columns[0]),
		tok(fieldColumn, "=", columns[1]),
		tok(fieldCompleted, "=", "no"),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("migrated tokens = %+v\nwant %+v", got, want)
	}

	raw, _ := os.ReadFile(filtersPath)
	var file sdk.FilterFile
	if err := json.Unmarshal(raw, &file); err != nil || file.Version != sdk.FilterFileVersion {
		t.Fatalf("filters.json after the first read = %s (%v)", raw, err)
	}

	// Applying it: the viewer's open tasks; its columns are not on the test
	// board, so all columns show.
	bInWork := callViewBoard(t, app, &sdk.FilterArg{Saved: "f_2e47495d"})
	if !slices.Equal(activePills(bInWork), []string{"f_2e47495d"}) || !slices.Equal(collectCardIDs(bInWork), []string{"task-1", "task-2"}) || len(bInWork.Columns) != 4 {
		t.Fatalf("migrated filter applied: active %v, cards %v, %d columns", activePills(bInWork), collectCardIDs(bInWork), len(bInWork.Columns))
	}
}

func TestYouGileFilterMigratesEveryV1Criterion(t *testing.T) {
	fake := newFakeYGServer(t)
	app, stateDir, _ := newInProcessTestApp(t, fake, 60*time.Second)
	// The sticker catalog is cached before the first read of the filters.
	_ = callViewBoard(t, app, &sdk.FilterArg{Saved: builtinMine})
	v1 := `{"version":1,"active":"f_b","filters":[
		{"id":"f_a","name":"Any","columns":[],"assignees":[],"stickers":[],"hideCompleted":false,"deadline":"none","text":""},
		{"id":"f_b","name":"Hot","columns":["` + testColProg + `"],"assignees":["me","` + testOtherID + `"],"stickers":["state-high","sprint-12","state-unknown"],"hideCompleted":false,"deadline":"overdue","text":" kanban "}
	]}`
	if err := os.WriteFile(filepath.Join(stateDir, sdk.FilterFileName), []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	b := callViewBoard(t, app, nil)
	if !slices.Equal(activePills(b), []string{"f_b"}) || len(b.Filter.Saved) != 3 {
		t.Fatalf("migrated active/saved = %v %+v", activePills(b), b.Filter.Saved)
	}
	tokensOf := func(s sdk.FilterBlockSaved) []sdk.FilterToken {
		var out []sdk.FilterToken
		for _, tk := range s.Tokens {
			out = append(out, tk.FilterToken)
		}
		return out
	}
	if got := tokensOf(b.Filter.Saved[1]); !slices.Equal(got, []sdk.FilterToken{tok(fieldDue, "=", sdk.FilterNone)}) {
		t.Fatalf("f_a tokens = %+v", got)
	}
	want := []sdk.FilterToken{
		tok(fieldAssignee, "=", sdk.FilterMe),
		tok(fieldAssignee, "=", testOtherID),
		tok(fieldColumn, "=", testColProg),
		tok(stickerFieldID("sticker-prio"), "=", "state-high"),
		tok(stickerFieldID("sticker-sprint"), "=", "sprint-12"),
		tok(fieldDue, "=", dueOverdue),
	}
	if got := tokensOf(b.Filter.Saved[2]); !slices.Equal(got, want) || b.Filter.Saved[2].Text != "kanban" {
		t.Fatalf("f_b tokens = %+v text %q\nwant %+v", got, b.Filter.Saved[2].Text, want)
	}
	if !slices.Equal(collectCardIDs(b), []string{"task-1"}) {
		t.Fatalf("f_b applied cards = %v", collectCardIDs(b))
	}
}

func TestYouGileFilterValues(t *testing.T) {
	fake := newFakeYGServer(t)
	fake.users = append(fake.users, ygUser{ID: testCarolID, Email: "carol@acme.test", RealName: "Carol Dev"})
	app, _, _ := newInProcessTestApp(t, fake, 60*time.Second)
	ctx := context.Background()

	values := func(field, query string) []string {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"view": boardViewID, "field": field, "query": query})
		res, err := app.filterValues(ctx, raw)
		if err != nil {
			t.Fatalf("filter_values(%s, %q): %v", field, query, err)
		}
		payload, _ := json.Marshal(res.Structured)
		if err := plugin.ValidateOptions(payload); err != nil {
			t.Fatalf("filter_values(%s) answer: %v\n%s", field, err, payload)
		}
		var out struct {
			Options []struct {
				Value string `json:"value"`
			} `json:"options"`
		}
		if err := json.Unmarshal(payload, &out); err != nil {
			t.Fatal(err)
		}
		var vals []string
		for _, o := range out.Options {
			vals = append(vals, o.Value)
		}
		return vals
	}

	// Cold: viewer, columns, both sticker lists, and people; warm: nothing.
	if got := values(fieldAssignee, ""); !slices.Equal(got, []string{sdk.FilterMe, testViewerID, testOtherID, testCarolID}) {
		t.Fatalf("people = %v", got)
	}
	if got := fake.totalRequests(); got != 5 {
		t.Fatalf("cold filter_values expected 5 requests, got %d", got)
	}
	fake.resetCounts()
	for _, tc := range []struct {
		field, query string
		want         []string
	}{
		{fieldAssignee, "rev", []string{testOtherID}},
		{fieldAssignee, "carol@", []string{testCarolID}},
		{fieldColumn, "", []string{testColBack, testColTodo, testColProg, testColDone}},
		{fieldColumn, "PROG", []string{testColProg}},
		{stickerFieldID("sticker-prio"), "", []string{"state-high", "state-med"}},
		{stickerFieldID("sticker-sprint"), "", []string{"sprint-12"}},
		{fieldDue, "", []string{dueOverdue, dueWeek}},
		{fieldCompleted, "", []string{"yes", "no"}},
	} {
		if got := values(tc.field, tc.query); !slices.Equal(got, tc.want) {
			t.Fatalf("filter_values(%s, %q) = %v, want %v", tc.field, tc.query, got, tc.want)
		}
	}
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("warm filter_values expected 0 requests, got %d", got)
	}

	for _, bad := range []map[string]any{
		{"view": boardViewID, "field": "reviewer"},
		{"view": "task", "field": fieldAssignee},
	} {
		raw, _ := json.Marshal(bad)
		if _, err := app.filterValues(ctx, raw); !errors.Is(err, sdk.ErrBadFilter) {
			t.Fatalf("filter_values(%v) = %v, want bad_filter", bad, err)
		}
	}
}

func TestYouGileFilter429Stale(t *testing.T) {
	fake := newFakeYGServer(t)
	app, _, advance := newInProcessTestApp(t, fake, 40*time.Millisecond)
	now := time.Now().UTC()

	todo := []sdk.FilterToken{tok(fieldColumn, "=", testColTodo)}
	b1 := applyTokens(t, app, "", todo...)
	if len(b1.Columns) != 1 || len(b1.Columns[0].Cards) != 1 {
		t.Fatalf("unexpected initial filtered board: %+v", b1)
	}
	time.Sleep(60 * time.Millisecond)
	fake.resetCounts()
	fake.set429(true, "60")

	bStale := callViewBoard(t, app, nil)
	if !strings.Contains(strings.ToLower(bStale.Title), "stale") {
		t.Fatalf("expected stale marker on 429 for column source, got %q", bStale.Title)
	}
	if len(bStale.Columns) != 1 || len(bStale.Columns[0].Cards) != 1 || bStale.Filter == nil || len(bStale.Filter.Tokens) != 1 {
		t.Fatalf("expected cached card and the filter in stale response, got %+v", bStale)
	}

	// During Retry-After cooldown, zero requests.
	fake.resetCounts()
	next := now.Add(10 * time.Second)
	advance(&next)
	_ = callViewBoard(t, app, nil)
	if got := fake.totalRequests(); got != 0 {
		t.Fatalf("expected 0 requests during Retry-After cooldown, got %d", got)
	}
}

// TestYouGileFilterTestdata keeps the examples in testdata equal to what the
// plugin answers: a board with token filters, saved filters, and recent
// searches, and the suggestions for its Assignee field. The panel's filter bar
// is built against these files. go test ./plugins/yougile -run
// TestYouGileFilterTestdata -update rewrites them.
func TestYouGileFilterTestdata(t *testing.T) {
	bin := sharedServerBin(t)
	m, err := plugin.LoadManifest(copyPluginDir(t, bin))
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeYGServer(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) *ygDeadline { return &ygDeadline{Deadline: now.Add(d).UnixMilli()} }
	fake.users = append(fake.users, ygUser{ID: testCarolID, Email: "carol@acme.test", RealName: "Carol Dev"})
	fake.tasks = []ygTask{
		{ID: "task-1", Title: "Build kanban board view", ColumnID: testColProg, IDTaskProject: "APP-101", Assigned: []string{testViewerID, testOtherID},
			Deadline: ms(-48 * time.Hour), Stickers: map[string]string{"sticker-prio": "state-high", "sticker-sprint": "sprint-12"}},
		{ID: "task-2", Title: "Document API contract", ColumnID: testColTodo, IDTaskProject: "APP-102", Assigned: []string{testViewerID},
			Deadline: ms(96 * time.Hour), Stickers: map[string]string{"sticker-prio": "state-high"}},
		{ID: "task-4", Title: "Fix login redirect", ColumnID: testColTodo, IDTaskProject: "APP-106", Assigned: []string{testOtherID},
			Stickers: map[string]string{"sticker-prio": "state-high"}},
		{ID: "task-5", Title: "Ship release notes", ColumnID: testColDone, IDTaskProject: "APP-107", Assigned: []string{testViewerID}, Completed: true,
			Stickers: map[string]string{"sticker-prio": "state-high"}},
		{ID: "task-6", Title: "Tidy fixtures", ColumnID: testColBack, IDTaskProject: "APP-108", Assigned: []string{testViewerID},
			Stickers: map[string]string{"sticker-prio": "state-med"}},
	}
	app, stateDir, setClock := newInProcessTestApp(t, fake, 60*time.Second)
	setClock(&now)
	prio := stickerFieldID("sticker-prio")
	store := sdk.FilterFile{Version: sdk.FilterFileVersion, Views: map[string]*sdk.FilterViewState{boardViewID: {
		Active: &sdk.ActiveFilter{Saved: "f_7c1d9e20"},
		Saved: []sdk.SavedFilter{
			{ID: "f_2e47495d", Name: "In work", Tokens: []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterMe), tok(fieldColumn, "=", testColTodo), tok(fieldColumn, "=", testColProg), tok(fieldCompleted, "=", "no")}, Text: ""},
			{ID: "f_7c1d9e20", Name: "Team high priority", Tokens: []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterMe), tok(fieldAssignee, "=", testOtherID), tok(prio, "=", "state-high"), tok(fieldCompleted, "=", "no")}, Text: ""},
		},
		Recent: []sdk.FilterSet{
			{Tokens: []sdk.FilterToken{tok(fieldAssignee, "=", testCarolID), tok(fieldDue, "=", dueOverdue)}, Text: ""},
			{Tokens: []sdk.FilterToken{tok(fieldColumn, "!=", testColDone)}, Text: "kanban"},
		},
	}}}
	raw, err := json.Marshal(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, sdk.FilterFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	board, err := app.viewBoard(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	boardJSON, _ := json.MarshalIndent(board.Structured, "", "  ")
	if err := plugin.ValidateViewForManifest(m, plugin.KindBoard, boardJSON); err != nil {
		t.Fatalf("example board fails the schema: %v", err)
	}
	values, err := app.filterValues(context.Background(), json.RawMessage(`{"view":"board","field":"assignee","query":""}`))
	if err != nil {
		t.Fatal(err)
	}
	valuesJSON, _ := json.MarshalIndent(values.Structured, "", "  ")
	if err := plugin.ValidateOptions(valuesJSON); err != nil {
		t.Fatalf("example filter values fail the schema: %v", err)
	}

	for name, got := range map[string][]byte{"board-filter.json": boardJSON, "filter-values.json": valuesJSON} {
		path := filepath.Join("testdata", name)
		got = append(got, '\n')
		if *updateTestdata {
			if err := os.WriteFile(path, got, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v — run go test ./plugins/yougile -run TestYouGileFilterTestdata -update to write it", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s no longer matches the plugin's answer — run go test ./plugins/yougile -run TestYouGileFilterTestdata -update and review the diff\n%s", path, got)
		}
	}
}
