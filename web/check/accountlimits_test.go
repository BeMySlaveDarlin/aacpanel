package check

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

type accountColumn struct {
	Name  string `json:"name"`
	Pct   string `json:"pct"`
	Cap   string `json:"cap"`
	Label string `json:"label"`
	Tone  string `json:"tone"`
	Share string `json:"share"`
}

type accountChip struct {
	Name string `json:"name"`
	Mark string `json:"mark"`
	Pct  string `json:"pct"`
	Left string `json:"left"`
	Tone string `json:"tone"`
}

type sessionLabel struct {
	Session string `json:"session"`
	Account string `json:"account"`
	Tone    string `json:"tone"`
	Pill    string `json:"pill"`
}

type accountLimitsShot struct {
	Columns []struct {
		Agent string          `json:"agent"`
		Cols  []accountColumn `json:"cols"`
	}
	Chips []struct {
		Agent string        `json:"agent"`
		Chips []accountChip `json:"chips"`
	}
	PersonalColumns     []any
	Build, BuildContour []string
	Bubble              struct {
		Head              string
		Pct, Notes, Lines []string
	}
	Opened, Before0                                     string
	Footer, Closed, Left0, ChipPanel                    bool
	FootContour, ChipOpened, ChipSwitched, ChipReopened string
	ChipSection, AwaySection                            []string
	FromAway                                            struct {
		Section []string
		Back    []string
		Opened  string
		Panel   bool
	}
	ChipFirst, ChipSwitch, ChipAway              chipPress
	Labels, LabelsBare, Labels0                  []sessionLabel
	Personal1, PersonalBare, EvirmaBare, Evirma0 string
}

// checkOneBuild holds the plate of a contour with accounts to the build of
// the plate the contours have: a class the plate of a contour without
// accounts does not wear is a second plate drawn beside the first.
func checkOneBuild(t *testing.T, build, contour []string) {
	t.Helper()
	if len(build) == 0 || len(contour) == 0 {
		t.Fatalf("the plates wear the classes %v and, without accounts, %v", build, contour)
	}
	for _, c := range build {
		if !slices.Contains(contour, c) {
			t.Errorf("the plate of a contour with accounts wears %q, which the plate of a contour without them does not (%v): a plate of its own", c, contour)
		}
	}
}

// labelsBySession reads the labels of the cards by the name of the session:
// the order of the cards is the column's business.
func labelsBySession(list []sessionLabel) map[string]sessionLabel {
	out := map[string]sessionLabel{}
	for _, l := range list {
		out[l.Session] = l
	}
	return out
}

// A session on the home of an account names the account with the dot of its
// forecast in place of the contour's pill; a session on no account's home
// keeps the pill of its contour and names no account.
func checkSessionLabels(t *testing.T, got []sessionLabel) {
	t.Helper()
	want := map[string]sessionLabel{
		"wb-parser":    {Session: "wb-parser", Account: "evirma-1", Tone: "out"},
		"ozon":         {Session: "ozon", Account: "evirma-2", Tone: "tight"},
		"infra":        {Session: "infra", Account: "evirma-2", Tone: "tight"},
		"parser-tests": {Session: "parser-tests", Pill: "Evirma"},
	}
	if have := labelsBySession(got); !reflect.DeepEqual(have, want) {
		t.Errorf("the cards say whose subscription they spend as %+v, meant %+v", have, want)
	}
}

// Without accounts the cards keep the pill of their contour, as before.
func checkNoLabels(t *testing.T, what string, got, bare []sessionLabel) {
	t.Helper()
	if len(got) == 0 || !reflect.DeepEqual(labelsBySession(got), labelsBySession(bare)) {
		t.Errorf("%s the cards read %+v, and with no account anywhere %+v", what, got, bare)
	}
	for _, l := range got {
		if l.Account != "" || l.Pill == "" {
			t.Errorf("%s the card of %s reads %+v", what, l.Session, l)
		}
	}
}

// The page of a contour on a phone: the plate the contours have, a column for
// every window of every account in place of the contour's own windows, the
// five hours beside the week, ▲ over the one forecast past the top, the
// account's mark before the time to the reset where the agent has several;
// an account nothing was read from has no column. A tap opens the
// bubble of the account and the bubble its card in the page of the accounts.
// A contour with no accounts, and any contour on a root not laid out for
// accounts, reads as it would with no account anywhere.
func TestTheAccountColumnsOfAContour(t *testing.T) {
	var got accountLimitsShot
	runFixture(t, "accountlimits.html", &got)

	claude := []accountColumn{
		{Name: "Claude · evirma-1", Pct: "60%", Cap: "▲", Label: "ev1 3h", Tone: "crit", Share: "60"},
		{Name: "Claude · evirma-1", Pct: "71%", Label: "ev1 1d", Tone: "ok", Share: "71"},
		{Name: "Claude · evirma-2", Pct: "20%", Label: "ev2 3h", Tone: "ok", Share: "20"},
		{Name: "Claude · evirma-2", Pct: "80%", Label: "ev2 5d", Tone: "warn", Share: "80"},
	}
	codex := []accountColumn{
		{Name: "Codex · evirma", Pct: "41%", Label: "2h", Tone: "ok", Share: "41"},
		{Name: "Codex · evirma", Pct: "35%", Label: "6d", Tone: "ok", Share: "35"},
	}
	if len(got.Columns) != 2 || got.Columns[0].Agent != "claude" || got.Columns[1].Agent != "codex" ||
		!reflect.DeepEqual(got.Columns[0].Cols, claude) || !reflect.DeepEqual(got.Columns[1].Cols, codex) {
		t.Errorf("the columns of Evirma read %+v", got.Columns)
	}
	checkOneBuild(t, got.Build, got.BuildContour)
	checkSessionLabels(t, got.Labels)

	b := got.Bubble
	if b.Head != "Claude · evirma-1" || !slices.Equal(b.Pct, []string{"60% used", "71% used"}) ||
		!slices.Equal(b.Notes, []string{"runs out in ~2 h 15 min", "lasts until reset"}) ||
		!slices.Equal(b.Lines, []string{"1 session now: wb-parser", "Updated 1 min ago"}) {
		t.Errorf("the bubble of evirma-1 reads %+v", b)
	}
	if got.Opened != "Claude · evirma-1" {
		t.Errorf("the bubble of evirma-1 opened the card of %q in the page of the accounts", got.Opened)
	}
	if got.Left0 {
		t.Error("the page of the accounts stays open on a root that left their layout, with no door back to it")
	}

	if len(got.PersonalColumns) == 0 || got.Personal1 == "" || got.Personal1 != got.PersonalBare ||
		strings.Contains(got.Personal1, "evirma") {
		t.Errorf("the page of personal, a contour with no accounts, reads %q with columns %v; with no account anywhere %q",
			got.Personal1, got.PersonalColumns, got.PersonalBare)
	}
	if got.Evirma0 != got.EvirmaBare || !strings.Contains(got.Evirma0, "10%") || strings.Contains(got.Evirma0, "evirma") {
		t.Errorf("on layout 0 the page of Evirma reads %q; with no account anywhere %q", got.Evirma0, got.EvirmaBare)
	}
	checkNoLabels(t, "on layout 0", got.Labels0, got.LabelsBare)
}

// chipPress is what a press on a chip of the status line left open: the
// bubble it names, the card of the accounts and whether their page is open.
type chipPress struct {
	Bubble, Card string
	Page         bool
}

// The status line of a desk: there with no alert, it names the contour of the
// column and has, in the chips the contours have, a chip for every window of
// every account — its share and the time to its reset, the mark where the
// agent has several. A chip opens the bubble of its account and nothing else;
// the bubble opens the Accounts page focused on its account's card, switching
// an open page to another account, reopening after closing, and returning to
// the previous section on Back. A contour with no accounts, and a root not
// laid out for accounts, keep the line as it was.
func TestTheAccountChipsOfTheStatusLine(t *testing.T) {
	var got accountLimitsShot
	runWideFixture(t, "accountlimits.html", &got)

	if !got.Footer || got.FootContour != "Evirma" {
		t.Errorf("with no alert the status line is there: %v, naming %q", got.Footer, got.FootContour)
	}
	claude := []accountChip{
		{Name: "Claude · evirma-1", Mark: "ev1", Pct: "60%", Left: "3h", Tone: "crit"},
		{Name: "Claude · evirma-1", Mark: "ev1", Pct: "71%", Left: "1d", Tone: "ok"},
		{Name: "Claude · evirma-2", Mark: "ev2", Pct: "20%", Left: "3h", Tone: "ok"},
		{Name: "Claude · evirma-2", Mark: "ev2", Pct: "80%", Left: "5d", Tone: "warn"},
	}
	codex := []accountChip{
		{Name: "Codex · evirma", Pct: "41%", Left: "2h", Tone: "ok"},
		{Name: "Codex · evirma", Pct: "35%", Left: "6d", Tone: "ok"},
	}
	if len(got.Chips) != 2 || got.Chips[0].Agent != "claude" || got.Chips[1].Agent != "codex" ||
		!reflect.DeepEqual(got.Chips[0].Chips, claude) || !reflect.DeepEqual(got.Chips[1].Chips, codex) {
		t.Errorf("the chips of Evirma read %+v", got.Chips)
	}
	checkOneBuild(t, got.Build, got.BuildContour)
	checkSessionLabels(t, got.Labels)

	for _, c := range []struct {
		what string
		got  chipPress
		want chipPress
	}{
		{"on the sessions", got.ChipFirst, chipPress{Bubble: "Claude · evirma-2"}},
		{"over the open card of evirma-2", got.ChipSwitch, chipPress{Bubble: "Claude · evirma-1", Card: "Claude · evirma-2", Page: true}},
		{"from the containers", got.ChipAway, chipPress{Bubble: "Codex · evirma"}},
	} {
		if c.got != c.want {
			t.Errorf("a chip pressed %s left %+v open, want only the bubble of its account: %+v", c.what, c.got, c.want)
		}
	}
	if !slices.Equal(got.ChipSection, []string{"Accounts"}) || got.ChipPanel ||
		got.ChipOpened != "Claude · evirma-2" || got.ChipSwitched != "Claude · evirma-1" || got.ChipReopened != "Claude · evirma-1" {
		t.Errorf("the chips opened section %v (panel %v): evirma-2 -> %q, evirma-1 -> %q, reopen -> %q",
			got.ChipSection, got.ChipPanel, got.ChipOpened, got.ChipSwitched, got.ChipReopened)
	}
	if got.Before0 != "Claude · evirma-1" || got.Left0 {
		t.Errorf("the page of the accounts, open on %q, stays open on a root that left their layout: %v", got.Before0, got.Left0)
	}
	if !got.Closed || !slices.Equal(got.AwaySection, []string{"Containers"}) ||
		!slices.Equal(got.FromAway.Section, []string{"Accounts"}) || got.FromAway.Panel ||
		got.FromAway.Opened != "Codex · evirma" || !slices.Equal(got.FromAway.Back, []string{"Containers"}) {
		t.Errorf("from the containers a chip of codex's account led to %v (panel %v), opening %q, back -> %v (closed %v)",
			got.FromAway.Section, got.FromAway.Panel, got.FromAway.Opened, got.FromAway.Back, got.Closed)
	}

	if got.Personal1 == "" || got.Personal1 != got.PersonalBare || strings.Contains(got.Personal1, "evirma") {
		t.Errorf("the line of personal, a contour with no accounts, reads %q; with no account anywhere %q", got.Personal1, got.PersonalBare)
	}
	if got.Evirma0 != got.EvirmaBare || !strings.Contains(got.Evirma0, "10%") || strings.Contains(got.Evirma0, "evirma") {
		t.Errorf("on layout 0 the line of Evirma reads %q; with no account anywhere %q", got.Evirma0, got.EvirmaBare)
	}
	checkNoLabels(t, "on layout 0", got.Labels0, got.LabelsBare)
}
