package check

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// agy's quota on the screens: a Gemini account lists under its own group with
// the mark of Gemini and its windows; its card says the sign-in of the host
// and offers no sign-in of its home, where a claude account keeps its Sign in;
// the quota of a contour's row and a group of Gemini accounts wear the mark
// of Gemini, and their old numbers say where they come from.
func TestTheGeminiQuotaOnTheScreens(t *testing.T) {
	type card struct {
		Name, Signed, Why string
		SignIn            bool
		Pct               []string
	}
	var got struct {
		Groups []string
		Rows   []struct {
			Name   string
			Pct    []string
			Gemini bool
		}
		Cards                    []card
		OwnGroups, AccountGroups []string
		Marks, Notes, Added      []string
	}
	runFixture(t, "agyquota.html", &got)

	if !slices.Equal(got.Groups, []string{"Claude1", "Gemini3"}) {
		t.Errorf("the groups read %v", got.Groups)
	}
	if len(got.Rows) != 4 || got.Rows[1].Name != "gem" || !slices.Equal(got.Rows[1].Pct, []string{"60%", "25%"}) || !got.Rows[1].Gemini {
		t.Errorf("the Gemini account reads %+v, meant gem with 60%% and 25%% under the mark of Gemini", got.Rows)
	}
	why := "agy signs in once on the host, not in the home of an account: every Gemini account runs on that sign-in"
	want := []card{
		{Name: "gem", Signed: "signed in on the host", Why: why, Pct: []string{"60%", "25%"}},
		{Name: "gem-out", Signed: "signed out on the host", Why: why},
		{Name: "gem-new", Signed: "not read on the host yet", Why: why},
		{Name: "lab-1", Signed: "signed out", SignIn: true},
	}
	for i := range got.Cards {
		if len(got.Cards[i].Pct) == 0 {
			got.Cards[i].Pct = nil
		}
	}
	if !reflect.DeepEqual(got.Cards, want) {
		t.Errorf("the cards read %+v, meant %+v", got.Cards, want)
	}

	if !slices.Equal(got.OwnGroups, []string{"claude:Claude, 5 hours|Claude, 7 days", "gemini:Gemini, 5 hours|Gemini, 7 days"}) {
		t.Errorf("the groups of a contour's row read %v", got.OwnGroups)
	}
	// An account shows every window it has, the five hours beside the week,
	// as a contour without accounts does.
	if !slices.Equal(got.AccountGroups, []string{"agy:Gemini · gem, 5 hours|Gemini · gem, 7 days"}) {
		t.Errorf("the groups of the accounts read %v", got.AccountGroups)
	}
	if !slices.Equal(got.Marks, []string{"claude:false", "gemini:true", "agy:true"}) {
		t.Errorf("the marks of the groups read %v, meant Gemini's on the quota of agy alone", got.Marks)
	}
	if len(got.Added) != 2 || strings.Contains(got.Added[0], "Sign in") || !strings.Contains(got.Added[0], "sign-in of agy on the host") ||
		!strings.Contains(got.Added[1], "Sign in on its card") {
		t.Errorf("adding an account says %q", got.Added)
	}
	for _, who := range []string{"gemini", "agy"} {
		note := who + "'s numbers are from 1 h ago: the executor reads them from agy on the host, while agy is signed in there"
		if !slices.ContainsFunc(got.Notes, func(n string) bool { return strings.TrimSpace(n) == note }) {
			t.Errorf("the notes read %v, missing %q", got.Notes, note)
		}
	}
}
