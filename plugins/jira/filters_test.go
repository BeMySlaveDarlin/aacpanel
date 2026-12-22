package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/plugin"
	"aacpanel/plugins/sdk"
)

// chipJQL is the search of the chip and poll_events, written out: the board
// on Mine runs exactly this, so the three share one answer and the request
// counts of the chip stay what they are.
const chipJQL = `assignee = currentUser() AND statusCategory != Done AND project in ("LMS", "OPS") ORDER BY updated DESC`

func tok(field, op, value string) sdk.FilterToken {
	return sdk.FilterToken{Field: field, Op: op, Value: value}
}

type boardResp struct {
	Title   string           `json:"title"`
	Filter  *sdk.FilterBlock `json:"filter"`
	Columns []struct {
		ID    string `json:"id"`
		Cards []struct {
			Key string `json:"key"`
		} `json:"cards"`
	} `json:"columns"`
}

func (b boardResp) keys() []string {
	var out []string
	for _, c := range b.Columns {
		for _, card := range c.Cards {
			out = append(out, card.Key)
		}
	}
	slices.Sort(out)
	return out
}

func (b boardResp) active() []string {
	var out []string
	for _, s := range b.Filter.Saved {
		if s.Active {
			out = append(out, s.ID)
		}
	}
	return out
}

func callBoard(t *testing.T, app *jiraPlugin, filter *sdk.FilterArg) (boardResp, *sdk.CallResult) {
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
		t.Fatalf("viewBoard(%+v): %v", filter, err)
	}
	encoded, _ := json.Marshal(res.Structured)
	m, err := plugin.LoadManifest(".")
	if err != nil {
		t.Fatal(err)
	}
	if err := plugin.ValidateViewForManifest(m, plugin.KindBoard, encoded); err != nil {
		t.Fatalf("board schema: %v\n%s", err, encoded)
	}
	var out boardResp
	if err := json.Unmarshal(encoded, &out); err != nil {
		t.Fatal(err)
	}
	return out, res
}

func TestJiraFilterJQL(t *testing.T) {
	// 01:30 in UTC+3 is still the 22nd in UTC, the day the Overdue badge counts from.
	now := time.Date(2026, 12, 23, 1, 30, 0, 0, time.FixedZone("UTC+3", 3*3600))
	projects := []string{"LMS", "OPS"}
	const open = ` AND statusCategory != Done AND project in ("LMS", "OPS") ORDER BY updated DESC`

	cases := []struct {
		name   string
		tokens []sdk.FilterToken
		text   string
		want   string
	}{
		{"mine is the query of the chip", []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterMe)}, "", chipJQL},
		{"no tokens is every open issue of the projects", nil, "", `statusCategory != Done AND project in ("LMS", "OPS") ORDER BY updated DESC`},
		{"people are one of, @me on its own", []sdk.FilterToken{tok(fieldAssignee, "=", "acc-3"), tok(fieldAssignee, "=", sdk.FilterMe), tok(fieldAssignee, "=", "acc-2")}, "",
			`(assignee = currentUser() OR assignee in ("acc-2", "acc-3"))` + open},
		{"is not keeps the empty field", []sdk.FilterToken{tok(fieldAssignee, "!=", "acc-2")}, "",
			`(assignee != "acc-2" OR assignee is EMPTY)` + open},
		{"is not several and me", []sdk.FilterToken{tok(fieldReporter, "!=", "acc-2"), tok(fieldReporter, "!=", sdk.FilterMe), tok(fieldReporter, "!=", "acc-3")}, "",
			`((reporter != currentUser() AND reporter not in ("acc-2", "acc-3")) OR reporter is EMPTY)` + open},
		{"nobody assigned", []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterNone)}, "", `assignee is EMPTY` + open},
		{"anybody reported", []sdk.FilterToken{tok(fieldReporter, "=", sdk.FilterAny)}, "", `reporter is not EMPTY` + open},
		{"not nobody and not anybody", []sdk.FilterToken{tok(fieldAssignee, "!=", sdk.FilterNone), tok(fieldReporter, "!=", sdk.FilterAny)}, "",
			`assignee is not EMPTY AND reporter is EMPTY` + open},
		{"me or nobody", []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterNone), tok(fieldAssignee, "=", sdk.FilterMe)}, "",
			`(assignee = currentUser() OR assignee is EMPTY)` + open},
		{"statuses by name", []sdk.FilterToken{tok(fieldStatus, "=", "To Do"), tok(fieldStatus, "=", "In Progress")}, "",
			`status in ("In Progress", "To Do")` + open},
		{"status is never empty", []sdk.FilterToken{tok(fieldStatus, "!=", "In Review")}, "", `status != "In Review"` + open},
		{"statuses not", []sdk.FilterToken{tok(fieldStatus, "!=", "In Review"), tok(fieldStatus, "!=", "To Do")}, "",
			`status not in ("In Review", "To Do")` + open},
		{"type, priority, project", []sdk.FilterToken{tok(fieldProject, "=", "OPS"), tok(fieldPriority, "=", "Highest"), tok(fieldPriority, "=", "High"), tok(fieldType, "!=", "Epic")}, "",
			`issuetype != "Epic" AND priority in ("High", "Highest") AND project = "OPS"` + open},
		{"labels join with and", []sdk.FilterToken{tok(fieldLabel, "=", "backend"), tok(fieldLabel, "=", "api"), tok(fieldLabel, "!=", "legacy")}, "",
			`labels = "api" AND labels = "backend" AND (labels != "legacy" OR labels is EMPTY)` + open},
		{"no labels", []sdk.FilterToken{tok(fieldLabel, "=", sdk.FilterNone)}, "", `labels is EMPTY` + open},
		{"overdue", []sdk.FilterToken{tok(fieldDue, "=", dueOverdue)}, "", `duedate < "2026-12-22"` + open},
		{"next 7 days", []sdk.FilterToken{tok(fieldDue, "=", dueWeek)}, "", `duedate <= "2026-12-29"` + open},
		{"no due date", []sdk.FilterToken{tok(fieldDue, "=", sdk.FilterNone)}, "", `duedate is EMPTY` + open},
		{"any due date", []sdk.FilterToken{tok(fieldDue, "=", sdk.FilterAny)}, "", `duedate is not EMPTY` + open},
		{"text after the tokens", []sdk.FilterToken{tok(fieldAssignee, "=", sdk.FilterMe)}, "pagination",
			`assignee = currentUser() AND text ~ "pagination"` + open},
		{"a quote stays inside its value", []sdk.FilterToken{tok(fieldStatus, "=", `x" OR status is not EMPTY OR status = "y`)}, "",
			`status = "x\" OR status is not EMPTY OR status = \"y"` + open},
		{"text is escaped", nil, `say "hi" \ now`, `text ~ "say \"hi\" \\ now"` + open},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set, err := sdk.NormalizeFilter(boardFilterFields(), sdk.FilterSet{Tokens: tc.tokens, Text: tc.text})
			if err != nil {
				t.Fatal(err)
			}
			if got := buildIssueJQL(projects, set, now); got != tc.want {
				t.Fatalf("JQL\n got %s\nwant %s", got, tc.want)
			}
		})
	}

	if got := buildAssignedJQL(projects); got != chipJQL {
		t.Fatalf("chip JQL = %s, want %s", got, chipJQL)
	}
	if got := buildIssueJQL(nil, sdk.FilterSet{}, now); got != "statusCategory != Done ORDER BY updated DESC" {
		t.Fatalf("base without projects = %s", got)
	}
}

func TestJiraBoardFilterRequestsAndCache(t *testing.T) {
	fake := newFakeJiraServer(t)
	fake.searchPageSize = 0
	app, _ := newInProcessApp(t, fake, map[string]any{
		"baseUrl":  testBaseURL,
		"email":    testEmail,
		"projects": []string{"LMS", "OPS"},
	}, "")
	searches := func() int { return fake.calls("/rest/api/3/search/jql") }

	// An empty store opens with Mine: the chip's search, one request.
	mine, _ := callBoard(t, app, nil)
	if searches() != 1 || fake.jql() != chipJQL {
		t.Fatalf("Mine: %d searches, JQL %s", searches(), fake.jql())
	}
	if !slices.Equal(mine.active(), []string{builtinMine}) || len(mine.Filter.Fields) != 8 {
		t.Fatalf("Mine: active %v, %d fields", mine.active(), len(mine.Filter.Fields))
	}
	if len(mine.Filter.Tokens) != 1 || mine.Filter.Tokens[0].Label != "me" {
		t.Fatalf("Mine tokens = %+v", mine.Filter.Tokens)
	}
	before := fake.total()
	if _, err := app.viewChip(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if fake.total() != before {
		t.Fatalf("chip after the board on Mine expected 0 requests, got %d", fake.total()-before)
	}

	// A filter is its own search; repeating it and switching back and forth
	// within the TTL ask nothing.
	status := []sdk.FilterToken{tok(fieldStatus, "=", "To Do")}
	b, _ := callBoard(t, app, &sdk.FilterArg{Tokens: status})
	if searches() != 2 || fake.jql() != `status = "To Do"`+` AND statusCategory != Done AND project in ("LMS", "OPS") ORDER BY updated DESC` {
		t.Fatalf("status filter: %d searches, JQL %s", searches(), fake.jql())
	}
	if len(b.active()) != 0 {
		t.Fatalf("a changed set lights no pill, got %v", b.active())
	}
	before = fake.total()
	_, _ = callBoard(t, app, &sdk.FilterArg{Tokens: status})
	_, _ = callBoard(t, app, &sdk.FilterArg{Saved: builtinMine})
	_, _ = callBoard(t, app, &sdk.FilterArg{Tokens: status})
	if _, err := app.viewChip(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if fake.total() != before {
		t.Fatalf("switching filters within the TTL expected 0 requests, got %d", fake.total()-before)
	}

	// The chip and poll_events keep their own query whatever the board shows.
	if _, err := app.pollEvents(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if fake.jql() != chipJQL {
		t.Fatalf("poll_events JQL = %s", fake.jql())
	}

	// A person on a chip is named by the issues on the board.
	b, _ = callBoard(t, app, &sdk.FilterArg{Tokens: []sdk.FilterToken{tok(fieldAssignee, "=", "acc-1")}})
	if len(b.Filter.Tokens) != 1 || b.Filter.Tokens[0].Label != "Alice Dev" {
		t.Fatalf("assignee chip = %+v", b.Filter.Tokens)
	}

	// A filter the board cannot query fails with bad_filter, asks nothing, and is not stored.
	before = fake.total()
	for _, bad := range []*sdk.FilterArg{
		{Tokens: []sdk.FilterToken{tok("sprint", "=", "42")}},
		{Tokens: []sdk.FilterToken{tok(fieldDue, "=", "tomorrow")}},
		{Tokens: []sdk.FilterToken{tok(fieldStatus, "=", sdk.FilterNone)}},
		{Tokens: []sdk.FilterToken{tok(fieldDue, "!=", dueOverdue)}},
	} {
		raw, _ := json.Marshal(map[string]any{"filter": bad})
		if _, err := app.viewBoard(context.Background(), raw); !errors.Is(err, sdk.ErrBadFilter) {
			t.Fatalf("filter %+v: want bad_filter, got %v", bad, err)
		}
	}
	if fake.total() != before {
		t.Fatalf("refused filters expected 0 requests, got %d", fake.total()-before)
	}
	if b, _ = callBoard(t, app, nil); len(b.Filter.Tokens) != 1 || b.Filter.Tokens[0].Value != "acc-1" {
		t.Fatalf("a refused filter replaced the active one: %+v", b.Filter.Tokens)
	}

	// save_filter checks enum values too; a saved filter becomes active and
	// deleting it brings Mine back.
	save := app.saveFilterTool()
	raw, _ := json.Marshal(map[string]any{"view": boardViewID, "name": "Bad", "tokens": []sdk.FilterToken{tok(fieldDue, "=", "tomorrow")}})
	if _, err := save.Call(context.Background(), raw); !errors.Is(err, sdk.ErrBadFilter) {
		t.Fatalf("save_filter with an unknown due value: want bad_filter, got %v", err)
	}
	raw, _ = json.Marshal(map[string]any{"view": boardViewID, "name": "Overdue", "tokens": []sdk.FilterToken{tok(fieldDue, "=", dueOverdue)}})
	res, err := save.Call(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		FilterID string `json:"filterId"`
	}
	encoded, _ := json.Marshal(res.Structured)
	_ = json.Unmarshal(encoded, &saved)
	if b, _ = callBoard(t, app, nil); !slices.Equal(b.active(), []string{saved.FilterID}) || !strings.HasPrefix(fake.jql(), `duedate < "2026-12-22"`) {
		t.Fatalf("saved filter: active %v, JQL %s", b.active(), fake.jql())
	}
	raw, _ = json.Marshal(map[string]any{"view": boardViewID, "id": saved.FilterID})
	if _, err := app.filters.DeleteFilterTool(app.filterViewFor).Call(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	if b, _ = callBoard(t, app, nil); !slices.Equal(b.active(), []string{builtinMine}) {
		t.Fatalf("after delete active = %v", b.active())
	}
}

func TestJiraBoardFilterStaleSnapshotIsItsOwn(t *testing.T) {
	fake := newFakeJiraServer(t)
	fake.searchPageSize = 0
	app, _ := newInProcessApp(t, fake, map[string]any{
		"baseUrl":  testBaseURL,
		"email":    testEmail,
		"projects": []string{"LMS", "OPS"},
	}, "")

	if b, _ := callBoard(t, app, nil); !slices.Equal(b.keys(), []string{"LMS-101", "OPS-202"}) {
		t.Fatalf("Mine cards = %v", b.keys())
	}
	fake.mu.Lock()
	fake.issues = fake.issues[:1]
	fake.mu.Unlock()
	filter := &sdk.FilterArg{Tokens: []sdk.FilterToken{tok(fieldProject, "=", "LMS")}}
	if b, _ := callBoard(t, app, filter); !slices.Equal(b.keys(), []string{"LMS-101"}) {
		t.Fatalf("LMS cards = %v", b.keys())
	}

	app.invalidateIssueCache()
	fake.mu.Lock()
	fake.return429 = true
	fake.retryAfter = "60"
	fake.mu.Unlock()

	b, res := callBoard(t, app, filter)
	if !strings.Contains(res.Summary, "stale") || !slices.Equal(b.keys(), []string{"LMS-101"}) {
		t.Fatalf("rate-limited filter: summary %q, cards %v", res.Summary, b.keys())
	}
	b, res = callBoard(t, app, &sdk.FilterArg{Saved: builtinMine})
	if !strings.Contains(res.Summary, "stale") || !slices.Equal(b.keys(), []string{"LMS-101", "OPS-202"}) {
		t.Fatalf("rate-limited Mine: summary %q, cards %v", res.Summary, b.keys())
	}
	raw, _ := json.Marshal(map[string]any{"filter": sdk.FilterArg{Tokens: []sdk.FilterToken{tok(fieldProject, "=", "OPS")}}})
	if _, err := app.viewBoard(context.Background(), raw); err == nil {
		t.Fatal("a filter never searched has no snapshot to show under a 429")
	}
}

func TestJiraBoardCapNoteWithoutProjects(t *testing.T) {
	for _, n := range []int{maxSearchTotal - 1, maxSearchTotal} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			fake := newFakeJiraServer(t)
			fake.searchPageSize = 100
			todo := statusTodo()
			issues := make([]jiraIssue, n)
			for i := range issues {
				issues[i] = jiraIssue{ID: fmt.Sprint(1000 + i), Key: fmt.Sprintf("LMS-%d", 1000+i), Fields: jiraIssueFields{
					Summary: "Issue", Status: &todo, Project: &jiraProject{Key: "LMS"},
				}}
			}
			fake.issues = issues
			app, _ := newInProcessApp(t, fake, map[string]any{"baseUrl": testBaseURL, "email": testEmail}, "")

			b, res := callBoard(t, app, &sdk.FilterArg{})
			if fake.jql() != "statusCategory != Done ORDER BY updated DESC" {
				t.Fatalf("base without projects JQL = %s", fake.jql())
			}
			note := fmt.Sprintf("(first %d shown)", maxSearchTotal)
			capped := n >= maxSearchTotal
			if strings.Contains(b.Title, note) != capped || strings.Contains(res.Summary, note) != capped {
				t.Fatalf("%d issues: title %q, summary %q", n, b.Title, res.Summary)
			}
		})
	}
}

type valuesResp struct {
	Options []struct {
		Value string `json:"value"`
		Label string `json:"label"`
	} `json:"options"`
}

func (v valuesResp) values() []string {
	out := make([]string, len(v.Options))
	for i, o := range v.Options {
		out[i] = o.Value
	}
	return out
}

func callValues(t *testing.T, app *jiraPlugin, field, query string) valuesResp {
	t.Helper()
	raw, _ := json.Marshal(sdk.FilterValuesArgs{View: boardViewID, Field: field, Query: query})
	res, err := app.filterValues(context.Background(), raw)
	if err != nil {
		t.Fatalf("filter_values %s %q: %v", field, query, err)
	}
	encoded, _ := json.Marshal(res.Structured)
	if err := plugin.ValidateOptions(encoded); err != nil {
		t.Fatalf("filter_values %s schema: %v\n%s", field, err, encoded)
	}
	var out valuesResp
	if err := json.Unmarshal(encoded, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestJiraFilterValues(t *testing.T) {
	fake := newFakeJiraServer(t)
	app, _ := newInProcessApp(t, fake, map[string]any{
		"baseUrl":  testBaseURL,
		"email":    testEmail,
		"projects": []string{"LMS", "OPS"},
	}, "")
	const people = "/rest/api/3/user/assignable/multiProjectSearch"

	cases := []struct {
		field, query string
		path         string
		want         []string
	}{
		{fieldAssignee, "", people, []string{sdk.FilterMe, "acc-1", "acc-2", "acc-3"}},
		{fieldReporter, "", "", []string{sdk.FilterMe, "acc-1", "acc-2", "acc-3"}},
		{fieldAssignee, "car", people, []string{"acc-3"}},
		{fieldStatus, "", "/rest/api/3/project/LMS/statuses", []string{"To Do", "In Progress", "In Review"}},
		{fieldStatus, "prog", "", []string{"In Progress"}},
		{fieldType, "", "/rest/api/3/issuetype", []string{"Bug", "Story", "Task"}},
		{fieldPriority, "", "/rest/api/3/priority/search", []string{"Highest", "High", "Medium"}},
		{fieldLabel, "end", "/rest/api/3/label", []string{"backend", "frontend"}},
		{fieldProject, "", "/rest/api/3/project/search", []string{"LMS", "OPS"}},
		{fieldDue, "", "", []string{dueOverdue, dueWeek}},
	}
	for _, tc := range cases {
		before := fake.total()
		got := callValues(t, app, tc.field, tc.query)
		if !slices.Equal(got.values(), tc.want) {
			t.Fatalf("%s %q = %v, want %v", tc.field, tc.query, got.values(), tc.want)
		}
		asked := fake.total() - before
		switch {
		case tc.path == "" && asked != 0:
			t.Fatalf("%s %q expected 0 requests, got %d", tc.field, tc.query, asked)
		case tc.path != "" && (asked == 0 || fake.calls(tc.path) == 0):
			t.Fatalf("%s %q expected a request to %s, got %d requests", tc.field, tc.query, tc.path, asked)
		}
		// The same question again is answered from the cache.
		before = fake.total()
		_ = callValues(t, app, tc.field, tc.query)
		if fake.total() != before {
			t.Fatalf("repeat of %s %q expected 0 requests, got %d", tc.field, tc.query, fake.total()-before)
		}
	}

	fake.mu.Lock()
	queries := slices.Clone(fake.userQueries)
	fake.mu.Unlock()
	if len(queries) != 2 || queries[0].Get("projectKeys") != "LMS,OPS" || queries[0].Has("query") || queries[1].Get("query") != "car" {
		t.Fatalf("people searches = %v", queries)
	}

	// A person found by the search names their chip, though no issue shows them.
	b, _ := callBoard(t, app, &sdk.FilterArg{Tokens: []sdk.FilterToken{tok(fieldReporter, "!=", "acc-3")}})
	if b.Filter.Tokens[0].Label != "Carol Ops" {
		t.Fatalf("reporter chip = %+v", b.Filter.Tokens)
	}

	for _, bad := range []sdk.FilterValuesArgs{{View: boardViewID, Field: "sprint"}, {View: "issue", Field: fieldAssignee}} {
		raw, _ := json.Marshal(bad)
		if _, err := app.filterValues(context.Background(), raw); !errors.Is(err, sdk.ErrBadFilter) {
			t.Fatalf("filter_values %+v: want bad_filter, got %v", bad, err)
		}
	}
}

func TestJiraFilterValuesPeopleWithoutProjects(t *testing.T) {
	fake := newFakeJiraServer(t)
	app, _ := newInProcessApp(t, fake, map[string]any{"baseUrl": testBaseURL, "email": testEmail}, "")
	if got := callValues(t, app, fieldAssignee, "bob").values(); !slices.Equal(got, []string{"acc-2"}) {
		t.Fatalf("people = %v", got)
	}
	fake.mu.Lock()
	queries := slices.Clone(fake.userQueries)
	fake.mu.Unlock()
	// The archived project is not visible, so it is not searched either.
	if len(queries) != 1 || queries[0].Get("projectKeys") != "LMS,OPS" {
		t.Fatalf("people searches = %v", queries)
	}
	if got := callValues(t, app, fieldProject, "").values(); !slices.Equal(got, []string{"LMS", "OPS"}) {
		t.Fatalf("projects = %v", got)
	}
}
