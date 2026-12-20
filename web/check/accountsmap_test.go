package check

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

type accountRowState struct {
	Agent   string   `json:"agent"`
	Options []string `json:"options"`
	Pressed string   `json:"pressed"`
	Own     bool     `json:"own"`
	Reset   string   `json:"reset"`
	From    string   `json:"from"`
}

// The accounts on the pages of the map: the contour lists and adds them;
// contour, group and project bind accounts inside the unified settings draft
// so a single Save sends both bindings and launch parameters; on layout 0 no
// account UI appears.
func TestTheAccountsOnTheMap(t *testing.T) {
	var got struct {
		Accounts, AccountsAfter                    []string
		ContourBinds, ContourAfter                 []accountRowState
		ContourWhen                                string
		ContourSent, GroupSent, ProjectSent, Added []string
		ContourSheet                               bool
		BadName                                    struct {
			Help  string
			Sent  []string
			Sheet bool
		}
		CodexAlone                                         []string
		AddSheet, Refused                                  string
		GroupBinds, GroupAfter, ProjectBinds, ProjectAfter []accountRowState
		Flat                                               map[string]struct {
			Same   bool
			Differ string
			Binds  int
			Add    bool
			Length int
		}
	}
	runFixture(t, "accountsmap.html", &got)

	if !slices.Equal(got.Accounts, []string{
		"claude · evirma-1 = ops@evirma.example",
		"claude · evirma-2 = signed out · office",
		"codex · evirma = signed in",
		"agy · gemini-1 = signed in",
	}) {
		t.Errorf("the contour lists its accounts as %v", got.Accounts)
	}

	wantContourBefore := []accountRowState{
		{Agent: "claude", Options: []string{"evirma-1", "evirma-2"}, Pressed: "evirma-1", Own: true, Reset: "Contour home"},
		{Agent: "codex", Options: []string{"evirma"}, Pressed: "", Own: false, From: "Contour home"},
		{Agent: "agy", Options: []string{"gemini-1"}, Pressed: "", Own: false, From: "Contour home"},
	}
	if !reflect.DeepEqual(got.ContourBinds, wantContourBefore) {
		t.Errorf("contour binds before = %+v, want %+v", got.ContourBinds, wantContourBefore)
	}
	if got.ContourWhen != "Live & next start" {
		t.Errorf("contour unified Save timing = %q, want Live & next start", got.ContourWhen)
	}
	if len(got.ContourSent) != 1 || got.ContourSheet ||
		!strings.HasPrefix(got.ContourSent[0], "PATCH /api/profiles/7 ") ||
		!strings.Contains(got.ContourSent[0], `"effort":"max"`) ||
		!strings.Contains(got.ContourSent[0], `"claude":null`) ||
		!strings.Contains(got.ContourSent[0], `"codex":23`) {
		t.Errorf("contour unified Save sent %v (sheet=%v)", got.ContourSent, got.ContourSheet)
	}
	wantContourAfter := []accountRowState{
		{Agent: "claude", Options: []string{"evirma-1", "evirma-2"}, Pressed: "", Own: false, From: "Contour home"},
		{Agent: "codex", Options: []string{"evirma"}, Pressed: "evirma", Own: true, Reset: "Contour home"},
		{Agent: "agy", Options: []string{"gemini-1"}, Pressed: "", Own: false, From: "Contour home"},
	}
	if !reflect.DeepEqual(got.ContourAfter, wantContourAfter) {
		t.Errorf("contour binds after = %+v, want %+v", got.ContourAfter, wantContourAfter)
	}

	if !strings.Contains(got.BadName.Help, `holds "/"`) || len(got.BadName.Sent) != 0 || got.BadName.Sheet {
		t.Errorf("a name with a slash: %+v — it is told before anything goes", got.BadName)
	}
	if got.AddSheet != `Add Codex account "lab-1" to Evirma?` {
		t.Errorf("the sheet of a new account reads %q", got.AddSheet)
	}
	const refusal = "the root of the panel on this host is not laid out for accounts: the installer lays it out"
	if got.Refused != refusal {
		t.Errorf("the refusal of the host reads %q, meant its own words", got.Refused)
	}
	add := `POST /api/profiles/7/accounts {"agent":"codex","name":"lab-1","pool":"lab"}`
	if !slices.Equal(got.Added, []string{add, add}) || !slices.Contains(got.AccountsAfter, "codex · lab-1") {
		t.Errorf("adding sent %v, and the contour lists %v", got.Added, got.AccountsAfter)
	}

	wantGroupBefore := []accountRowState{
		{Agent: "claude", Options: []string{"evirma-1", "evirma-2"}, Pressed: "evirma-2", Own: true, Reset: "evirma-1"},
		{Agent: "codex", Options: []string{"evirma"}, Pressed: "", Own: false, From: "Contour home"},
		{Agent: "agy", Options: []string{"gemini-1"}, Pressed: "gemini-1", Own: true, Reset: "Contour home"},
	}
	if !reflect.DeepEqual(got.GroupBinds, wantGroupBefore) {
		t.Errorf("group binds before = %+v, want %+v", got.GroupBinds, wantGroupBefore)
	}
	if len(got.GroupSent) != 1 || !strings.HasPrefix(got.GroupSent[0], "PATCH /api/groups/4 ") ||
		!strings.Contains(got.GroupSent[0], `"claude":null`) || !strings.Contains(got.GroupSent[0], `"contextCap":70`) {
		t.Errorf("group unified Save sent %v", got.GroupSent)
	}
	wantGroupAfter := []accountRowState{
		{Agent: "claude", Options: []string{"evirma-1", "evirma-2"}, Pressed: "evirma-1", Own: false},
		{Agent: "codex", Options: []string{"evirma"}, Pressed: "", Own: false, From: "Contour home"},
		{Agent: "agy", Options: []string{"gemini-1"}, Pressed: "gemini-1", Own: true, Reset: "Contour home"},
	}
	if !reflect.DeepEqual(got.GroupAfter, wantGroupAfter) {
		t.Errorf("group binds after = %+v, want %+v", got.GroupAfter, wantGroupAfter)
	}

	wantProjectBefore := []accountRowState{
		{Agent: "claude", Options: []string{"evirma-1", "evirma-2"}, Pressed: "evirma-2", Own: false, From: "parsers"},
		{Agent: "codex", Options: []string{"evirma"}, Pressed: "", Own: false, From: "Contour home"},
		{Agent: "agy", Options: []string{"gemini-1"}, Pressed: "gemini-1", Own: false, From: "parsers"},
	}
	if !reflect.DeepEqual(got.ProjectBinds, wantProjectBefore) {
		t.Errorf("project binds before = %+v, want %+v", got.ProjectBinds, wantProjectBefore)
	}
	if len(got.ProjectSent) != 1 || !strings.HasPrefix(got.ProjectSent[0], "PATCH /api/projects/41 ") ||
		!strings.Contains(got.ProjectSent[0], `"claude":21`) || !strings.Contains(got.ProjectSent[0], `"autoRestart":true`) {
		t.Errorf("project unified Save sent %v", got.ProjectSent)
	}
	wantProjectAfter := []accountRowState{
		{Agent: "claude", Options: []string{"evirma-1", "evirma-2"}, Pressed: "evirma-1", Own: true, Reset: "evirma-2"},
		{Agent: "codex", Options: []string{"evirma"}, Pressed: "", Own: false, From: "Contour home"},
		{Agent: "agy", Options: []string{"gemini-1"}, Pressed: "gemini-1", Own: false, From: "parsers"},
	}
	if !reflect.DeepEqual(got.ProjectAfter, wantProjectAfter) {
		t.Errorf("project binds after = %+v, want %+v", got.ProjectAfter, wantProjectAfter)
	}

	if !slices.Equal(got.CodexAlone, []string{"Codex=true"}) {
		t.Errorf("on a host serving codex alone a new account offers %v", got.CodexAlone)
	}

	for _, page := range []string{"contour", "group", "project"} {
		flat, ok := got.Flat[page]
		if !ok || !flat.Same || flat.Binds != 0 || flat.Add || flat.Length == 0 {
			t.Errorf("on layout 0 the page of a %s reads %+v — the same with accounts in the map as without", page, flat)
		}
	}
}
