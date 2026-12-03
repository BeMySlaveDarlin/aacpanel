package check

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

type accountBind struct {
	Agent   string   `json:"agent"`
	Options []string `json:"options"`
	Pressed string   `json:"pressed"`
	Help    string   `json:"help"`
}

const inheritsNothing = "inherits nothing: the sessions start on the contour's own directory"

func checkBinds(t *testing.T, what string, got []accountBind, claude, claudeHelp, codex, codexHelp string) {
	t.Helper()
	want := []accountBind{
		{Agent: "claude", Options: []string{"inherit", "evirma-1", "evirma-2"}, Pressed: claude, Help: claudeHelp},
		{Agent: "codex", Options: []string{"inherit", "evirma"}, Pressed: codex, Help: codexHelp},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: the bindings read %+v, meant %+v", what, got, want)
	}
}

// The accounts on the pages of the map: the contour's page lists them and adds
// one, a name the host would refuse told before it goes and the host's
// refusal shown in its words; every page binds an agent to an account, on its
// own level, or inherits, saying what and from where; on a root of another
// layout no page reads otherwise for the accounts in the map.
func TestTheAccountsOnTheMap(t *testing.T) {
	var got struct {
		Accounts, AccountsAfter                    []string
		ContourBinds, ContourAfter                 []accountBind
		ContourSent, GroupSent, ProjectSent, Added []string
		ContourSheet                               bool
		BadName                                    struct {
			Help  string
			Sent  []string
			Sheet bool
		}
		CodexAlone                                         []string
		AddSheet, Refused                                  string
		GroupBinds, GroupAfter, ProjectBinds, ProjectAfter []accountBind
		Flat                                               map[string]struct {
			Same   bool
			Binds  int
			Add    bool
			Length int
		}
	}
	runFixture(t, "accountsmap.html", &got)

	if !slices.Equal(got.Accounts, []string{
		"Claude · evirma-1 = ops@evirma.example", "Claude · evirma-2 = signed out · office", "Codex · evirma = signed in",
	}) {
		t.Errorf("the contour lists its accounts as %v", got.Accounts)
	}

	checkBinds(t, "the contour", got.ContourBinds, "evirma-1", "bound here", "inherit", inheritsNothing)
	if !slices.Equal(got.ContourSent, []string{
		`PUT /api/profiles/7/bindings/codex {"account":23}`, "DELETE /api/profiles/7/bindings/claude",
	}) || got.ContourSheet {
		t.Errorf("binding on the contour sent %v, a sheet asked: %v", got.ContourSent, got.ContourSheet)
	}
	checkBinds(t, "the contour after", got.ContourAfter, "inherit", inheritsNothing, "evirma", "bound here")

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
	if !slices.Equal(got.Added, []string{add, add}) || !slices.Contains(got.AccountsAfter, "Codex · lab-1") {
		t.Errorf("adding sent %v, and the contour lists %v", got.Added, got.AccountsAfter)
	}

	checkBinds(t, "the group", got.GroupBinds, "evirma-2", "bound here, over evirma-1 of the contour Evirma", "inherit", inheritsNothing)
	if !slices.Equal(got.GroupSent, []string{"DELETE /api/groups/4/bindings/claude"}) {
		t.Errorf("inherit on the group sent %v", got.GroupSent)
	}
	checkBinds(t, "the group after", got.GroupAfter, "inherit", "inherits evirma-1 from the contour Evirma", "inherit", inheritsNothing)

	checkBinds(t, "the project", got.ProjectBinds, "inherit", "inherits evirma-2 from the group parsers", "inherit", inheritsNothing)
	if !slices.Equal(got.ProjectSent, []string{`PUT /api/projects/41/bindings/claude {"account":21}`}) {
		t.Errorf("binding the project sent %v", got.ProjectSent)
	}
	checkBinds(t, "the project after", got.ProjectAfter, "evirma-1", "bound here, over evirma-2 of the group parsers", "inherit", inheritsNothing)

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
