package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/plugin"
	"aacpanel/plugins/sdk"
)

const agileBoardsPath = "/rest/agile/1.0/board"

func boardConfigPath(id string) string {
	return agileBoardsPath + "/" + id + "/configuration"
}

// Column orders of the flow newFlowServer sets up: the workflow's own, board
// 7's, and board 9's. In each, Done (10004) is last.
var (
	workflowOrder    = []string{"10006", "10005", "10007", "10002", "10001", "10003", "10004"}
	flowBoardOrder   = []string{"10005", "10006", "10003", "10002", "10007", "10001", "10004"}
	sprintBoardOrder = []string{"10002", "10006", "10005", "10007", "10001", "10003", "10004"}
)

func flowStatus(id, name, category string) jiraStatus {
	return jiraStatus{ID: id, Name: name, StatusCategory: jiraStatusCategory{Key: category, Name: category}}
}

func agileBoard(id int64, name, kind, project string) jiraBoard {
	b := jiraBoard{ID: id, Name: name, Type: kind}
	b.Location.ProjectKey = project
	return b
}

func agileConfig(columns ...[]jiraStatus) jiraBoardConfig {
	var cfg jiraBoardConfig
	for i, statuses := range columns {
		cfg.ColumnConfig.Columns = append(cfg.ColumnConfig.Columns, jiraBoardColumn{Name: fmt.Sprintf("Column %d", i+1), Statuses: statuses})
	}
	return cfg
}

// newFlowServer is the fake with LMS on a team flow whose workflow lists Ready
// For Development before Backlog and Tested before In Progress. Board 7, the
// first board of LMS, has the columns Backlog | Ready For Development | In
// Review, In Progress | Done | Tested, and To Do on none of them. Board 9 is a
// second LMS board, board 11 the OPS one; board 7's filter names OPS too.
func newFlowServer(t *testing.T) *fakeJiraServer {
	t.Helper()
	f := newFakeJiraServer(t)
	backlog := flowStatus("10005", "Backlog", "new")
	ready := flowStatus("10006", "Ready For Development", "new")
	tested := flowStatus("10007", "Tested", "indeterminate")
	todo, prog, review, done := statusTodo(), statusInProgress(), statusReview(), statusDone()
	f.projStatuses["LMS"] = []jiraProjectIssueTypeStatuses{
		{ID: "it1", Name: "Task", Statuses: []jiraStatus{ready, backlog, tested, prog, todo, review, done}},
	}
	flow := agileBoard(7, "LMS flow", "kanban", "LMS")
	sprint := agileBoard(9, "LMS sprint", "scrum", "LMS")
	ops := agileBoard(11, "Ops desk", "kanban", "OPS")
	f.boards = map[string][]jiraBoard{
		"LMS": {flow, sprint},
		"OPS": {ops, flow},
		"":    {flow, sprint, ops},
	}
	f.boardConfigs = map[string]jiraBoardConfig{
		"7":  agileConfig([]jiraStatus{backlog}, []jiraStatus{ready}, []jiraStatus{review, prog}, []jiraStatus{done}, []jiraStatus{tested}),
		"9":  agileConfig([]jiraStatus{prog}, []jiraStatus{ready, backlog}, []jiraStatus{done}),
		"11": agileConfig([]jiraStatus{todo}, []jiraStatus{review}, []jiraStatus{done}),
	}
	return f
}

func (f *fakeJiraServer) agileCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for path, c := range f.pathCalls {
		if strings.HasPrefix(path, "/rest/agile/") {
			n += c
		}
	}
	return n
}

func columnIDs(b boardResp) []string {
	out := make([]string, len(b.Columns))
	for i, c := range b.Columns {
		out[i] = c.ID
	}
	return out
}

func cardsIn(b boardResp, columnID string) []string {
	var out []string
	for _, c := range b.Columns {
		if c.ID != columnID {
			continue
		}
		for _, card := range c.Cards {
			out = append(out, card.Key)
		}
	}
	return out
}

func flowSettings() map[string]any {
	return map[string]any{"baseUrl": testBaseURL, "email": testEmail, "projects": []string{"LMS", "OPS"}}
}

func TestJiraBoardColumnsFollowAgileBoard(t *testing.T) {
	fake := newFlowServer(t)
	stateDir := t.TempDir()
	app, _ := newInProcessApp(t, fake, flowSettings(), stateDir)
	ctx := context.Background()

	// The chip and poll_events never ask the agile API, not even cold.
	if _, err := app.viewChip(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pollEvents(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if n := fake.agileCalls(); n != 0 {
		t.Fatalf("chip and poll_events made %d agile requests", n)
	}

	b, _ := callBoard(t, app, nil)
	if got := columnIDs(b); !slices.Equal(got, flowBoardOrder) {
		t.Fatalf("columns = %v, want board 7's order %v", got, flowBoardOrder)
	}
	if !slices.Equal(cardsIn(b, "10002"), []string{"LMS-101"}) || !slices.Equal(cardsIn(b, "10001"), []string{"OPS-202"}) {
		t.Fatalf("cards moved with the columns: %+v", b.Columns)
	}
	// No board setting: the first board the agile API returns for the first
	// project, one board list request and one configuration request.
	fake.mu.Lock()
	queries := slices.Clone(fake.boardQueries)
	fake.mu.Unlock()
	if len(queries) != 1 || queries[0].Get("projectKeyOrId") != "LMS" || queries[0].Get("maxResults") != "1" {
		t.Fatalf("board list requests = %v", queries)
	}
	if fake.calls(boardConfigPath("7")) != 1 || fake.agileCalls() != 2 {
		t.Fatalf("expected board 7's configuration once and 2 agile requests, got %d and %d", fake.calls(boardConfigPath("7")), fake.agileCalls())
	}

	// Within the TTL the order is held: another filter, the chip, and
	// poll_events ask the agile API nothing.
	if b, _ = callBoard(t, app, &sdk.FilterArg{Tokens: []sdk.FilterToken{tok(fieldStatus, "=", "To Do")}}); !slices.Equal(columnIDs(b), flowBoardOrder) {
		t.Fatalf("filtered board columns = %v", columnIDs(b))
	}
	before := fake.total()
	if _, err := app.viewChip(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if fake.total() != before {
		t.Fatalf("chip after the board expected 0 requests, got %d", fake.total()-before)
	}
	if _, err := app.pollEvents(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if n := fake.agileCalls(); n != 2 {
		t.Fatalf("within the TTL expected no more agile requests, got %d in all", n)
	}

	// A restarted plugin within the TTL reads the order from state.json.
	again, _ := newInProcessApp(t, fake, flowSettings(), stateDir)
	if b, _ = callBoard(t, again, nil); !slices.Equal(columnIDs(b), flowBoardOrder) || fake.agileCalls() != 2 {
		t.Fatalf("after a restart: columns %v, %d agile requests in all", columnIDs(b), fake.agileCalls())
	}
}

func TestJiraBoardSettingPicksBoard(t *testing.T) {
	fake := newFlowServer(t)
	settings := flowSettings()
	settings["board"] = "9"
	app, _ := newInProcessApp(t, fake, settings, "")

	b, _ := callBoard(t, app, nil)
	if got := columnIDs(b); !slices.Equal(got, sprintBoardOrder) {
		t.Fatalf("columns = %v, want board 9's order %v", got, sprintBoardOrder)
	}
	if fake.calls(agileBoardsPath) != 0 || fake.calls(boardConfigPath("9")) != 1 || fake.calls(boardConfigPath("7")) != 0 {
		t.Fatalf("a chosen board needs no board list: list %d, board 9 %d, board 7 %d",
			fake.calls(agileBoardsPath), fake.calls(boardConfigPath("9")), fake.calls(boardConfigPath("7")))
	}
}

func TestJiraBoardWithoutAgileBoardKeepsWorkflowOrder(t *testing.T) {
	cases := []struct {
		name     string
		settings func(map[string]any)
		fake     func(*fakeJiraServer)
		asks     bool
	}{
		{name: "no Jira Software", fake: func(f *fakeJiraServer) { f.agileStatus = http.StatusForbidden }, asks: true},
		{name: "no board in the project", fake: func(f *fakeJiraServer) { f.boards = nil }, asks: true},
		{name: "chosen board gone", settings: func(s map[string]any) { s["board"] = "404" }, asks: true},
		{name: "no projects and no board", settings: func(s map[string]any) { delete(s, "projects") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFlowServer(t)
			if tc.fake != nil {
				tc.fake(fake)
			}
			settings := flowSettings()
			if tc.settings != nil {
				tc.settings(settings)
			}
			app, _ := newInProcessApp(t, fake, settings, "")

			b, res := callBoard(t, app, nil)
			if got := columnIDs(b); !slices.Equal(got, workflowOrder) {
				t.Fatalf("columns = %v, want the workflow order %v", got, workflowOrder)
			}
			if strings.Contains(res.Summary, "stale") || strings.Contains(b.Title, "stale") {
				t.Fatalf("a board without an agile order is not stale: %q", res.Summary)
			}
			asked := fake.agileCalls()
			if (asked > 0) != tc.asks {
				t.Fatalf("agile requests = %d, want some: %v", asked, tc.asks)
			}
			// The failure is held for the TTL like a found order.
			_, _ = callBoard(t, app, &sdk.FilterArg{Tokens: []sdk.FilterToken{tok(fieldStatus, "=", "To Do")}})
			if fake.agileCalls() != asked {
				t.Fatalf("a second board view asked the agile API again: %d then %d", asked, fake.agileCalls())
			}
		})
	}
}

func TestJiraBoardOrderUnderRateLimit(t *testing.T) {
	fake := newFlowServer(t)
	stateDir := t.TempDir()
	app, _ := newInProcessApp(t, fake, flowSettings(), stateDir)
	if b, _ := callBoard(t, app, nil); !slices.Equal(columnIDs(b), flowBoardOrder) {
		t.Fatalf("columns = %v", columnIDs(b))
	}

	// After the TTL a restarted plugin asks again; a 429 serves the order
	// state.json holds and starts the cooldown.
	again, setNow := newInProcessApp(t, fake, flowSettings(), stateDir)
	later := time.Date(2026, 12, 22, 10, 11, 0, 0, time.UTC)
	setNow(&later)
	fake.mu.Lock()
	fake.agileStatus = http.StatusTooManyRequests
	fake.mu.Unlock()
	asked := fake.agileCalls()
	b, _ := callBoard(t, again, nil)
	if !slices.Equal(columnIDs(b), flowBoardOrder) {
		t.Fatalf("rate-limited columns = %v, want the last known order %v", columnIDs(b), flowBoardOrder)
	}
	if fake.agileCalls() != asked+1 {
		t.Fatalf("expected one agile request hitting the 429, got %d", fake.agileCalls()-asked)
	}
	before := fake.total()
	if b, _ = callBoard(t, again, nil); fake.total() != before || !slices.Equal(columnIDs(b), flowBoardOrder) {
		t.Fatalf("after the 429: %d requests, columns %v", fake.total()-before, columnIDs(b))
	}
}

type boardOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Group string `json:"group"`
	Hint  string `json:"hint"`
}

func callListBoards(t *testing.T, app *jiraPlugin) []boardOption {
	t.Helper()
	res, err := app.listBoards(context.Background(), nil)
	if err != nil {
		t.Fatalf("list_boards: %v", err)
	}
	encoded, _ := json.Marshal(res.Structured)
	if err := plugin.ValidateOptions(encoded); err != nil {
		t.Fatalf("list_boards schema: %v\n%s", err, encoded)
	}
	var out struct {
		Options []boardOption `json:"options"`
	}
	if err := json.Unmarshal(encoded, &out); err != nil {
		t.Fatal(err)
	}
	return out.Options
}

func TestJiraListBoards(t *testing.T) {
	fake := newFlowServer(t)
	app, _ := newInProcessApp(t, fake, flowSettings(), "")

	// Boards of the configured projects in the agile API's order, grouped by
	// project; board 7 is listed once, under LMS.
	want := []boardOption{
		{Value: "7", Label: "LMS flow", Group: "LMS", Hint: "kanban"},
		{Value: "9", Label: "LMS sprint", Group: "LMS", Hint: "scrum"},
		{Value: "11", Label: "Ops desk", Group: "OPS", Hint: "kanban"},
	}
	if got := callListBoards(t, app); !slices.Equal(got, want) {
		t.Fatalf("boards = %+v, want %+v", got, want)
	}
	fake.mu.Lock()
	var asked []string
	for _, q := range fake.boardQueries {
		asked = append(asked, q.Get("projectKeyOrId"))
	}
	fake.mu.Unlock()
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"LMS", "OPS"}) {
		t.Fatalf("board lists asked for %v", asked)
	}

	// Without projects every visible board is listed, grouped by its project.
	all, _ := newInProcessApp(t, fake, map[string]any{"baseUrl": testBaseURL, "email": testEmail}, "")
	if got := callListBoards(t, all); !slices.Equal(got, want) {
		t.Fatalf("boards without projects = %+v, want %+v", got, want)
	}

	// Without Jira Software the settings screen gets the agile API's answer.
	fake.mu.Lock()
	fake.agileStatus = http.StatusForbidden
	fake.mu.Unlock()
	if _, err := app.listBoards(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("list_boards without Jira Software: %v", err)
	}
}
