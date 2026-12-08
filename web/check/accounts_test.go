package check

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

type accountRow struct {
	Name  string   `json:"name"`
	Live  string   `json:"live"`
	Tone  string   `json:"tone"`
	Binds string   `json:"binds"`
	Pct   []string `json:"pct"`
	Notes []string `json:"notes"`
	None  string   `json:"none"`
	Door  bool     `json:"door"`
}

type sentRequest struct {
	Method string         `json:"method"`
	URL    string         `json:"url"`
	Body   map[string]any `json:"body"`
}

type accountsShot struct {
	Menu0, Menu1, MenuPages []string
	Head                    string
	Summary, Groups         []string
	Rows                    []accountRow
	Card                    struct {
		Title, Binds, Signed, Bound, Pace, Order string
		Notes                                    []string
	}
	Signin struct {
		Sent  []sentRequest
		Terms []map[string]any
		Sheet bool
	}
	Pool, Order, Deleted []sentRequest
	DeleteSheet          struct{ Title, Effect string }
	Gone                 string
	After                []string
	SheetAfter           bool
	CodexBinds           string
	Own                  struct {
		Rows, Controls int
		Opened         bool
	}

	Sessions1, Home1, Home0, Sessions0 []string
	Rail1, Rail0                       []string
	Page                               struct {
		Rows   []string
		Column bool
		Card   string
	}
}

// The rows of the accounts count the sessions on their homes and do not name
// them. Each group starts with the subscription of the personal contour, named
// by the contour, with the sessions of the agent on its own homes, which opens
// nothing; Gemini's is the host's sign-in with its quota.
func checkAccountRows(t *testing.T, rows []accountRow) {
	t.Helper()
	want := []accountRow{
		{Name: "mine", Live: "2 sessions", Tone: "out", Binds: "own sign-in", Pct: []string{"52%", "64%"},
			Notes: []string{"runs out in ~1 h · resets in 2 h", "resets in 4 d"}},
		{Name: "evirma-1", Live: "1 session", Tone: "out", Binds: "Evirma", Pct: []string{"60%", "71%"}, Door: true,
			Notes: []string{"runs out in ~2 h 15 min · resets in 3 h 10 min", "lasts until reset · resets in 2 d"}},
		{Name: "evirma-2", Live: "2 sessions", Tone: "fine", Binds: "Evirma", Pct: []string{"85%", "48%"}, Door: true,
			Notes: []string{"lasts until reset · resets in 20 min", "resets in 5 d"}},
		{Name: "algo", Live: "no sessions", Binds: "Algo · signed out", None: "no limits read from its home yet", Door: true},
		{Name: "mine", Live: "1 session", Tone: "fine", Binds: "own sign-in", Pct: []string{"40%"},
			Notes: []string{"lasts until reset · resets in 3 d"}},
		{Name: "evirma", Live: "1 session", Tone: "tight", Binds: "Evirma", Pct: []string{"64%", "30%"}, Door: true,
			Notes: []string{"tight: ~96% at reset · resets in 2 h", "resets in 5 d"}},
		{Name: "mine", Live: "1 session", Binds: "host sign-in", Pct: []string{"13%", "30%"},
			Notes: []string{"resets in 5 h", "resets in 6 d"}},
	}
	if len(rows) != len(want) {
		t.Fatalf("the rows are %+v", rows)
	}
	for i, w := range want {
		got := rows[i]
		if got.Pct == nil {
			got.Pct = []string{}
		}
		if w.Pct == nil {
			w.Pct = []string{}
		}
		if got.Notes == nil {
			got.Notes = []string{}
		}
		if w.Notes == nil {
			w.Notes = []string{}
		}
		if !reflect.DeepEqual(got, w) {
			t.Errorf("row %d reads %+v, meant %+v", i, got, w)
		}
	}
}

func checkOwnRows(t *testing.T, got accountsShot) {
	t.Helper()
	if o := got.Own; o.Rows != 3 || o.Controls != 0 || o.Opened {
		t.Errorf("the rows of the personal contour are %d, hold %d controls and opened a card: %v — they are no accounts of the map",
			o.Rows, o.Controls, o.Opened)
	}
}

// The card of an account signs it in through the terminal the service names,
// with no sheet; saves its pool trimmed and its place among the accounts of
// its agent in the contour; and deletes it through the gate's sheet, naming
// the bindings that go and then the directory its home stays in.
func checkAccountCard(t *testing.T, got accountsShot) {
	t.Helper()
	c := got.Card
	if c.Title != "Claude · evirma-1" || c.Binds != "Evirma · sessions now: wb-parser" ||
		c.Signed != "signed in as ops@evirma.example" || c.Bound != "contour Evirma" ||
		c.Order != "1 of 2 Claude accounts of Evirma" {
		t.Errorf("the card reads %+v", c)
	}
	if !strings.HasPrefix(c.Pace, "Pace: 5h 18%, 7d 0.4% an hour lately") || !strings.Contains(c.Pace, "Resets: 5h at ") {
		t.Errorf("the card's pace reads %q", c.Pace)
	}
	if len(c.Notes) != 2 || !strings.HasPrefix(c.Notes[0], "runs out in ~2 h 15 min") {
		t.Errorf("the card's forecast reads %v", c.Notes)
	}
	s := got.Signin
	if len(s.Sent) != 1 || s.Sent[0].Method != "POST" || s.Sent[0].URL != "/api/accounts/21/login" || s.Sheet {
		t.Errorf("Sign in sent %+v, a sheet asked first: %v", s.Sent, s.Sheet)
	}
	if len(s.Terms) != 1 || s.Terms[0]["id"] != "term-21" {
		t.Errorf("Sign in opened the terminals %v, meant the one the service named: term-21", s.Terms)
	}
	if len(got.Pool) != 1 || got.Pool[0].Method != "PATCH" || got.Pool[0].URL != "/api/accounts/21" ||
		!reflect.DeepEqual(got.Pool[0].Body, map[string]any{"pool": "lab"}) {
		t.Errorf("saving the pool sent %+v", got.Pool)
	}
	order := []sentRequest{
		{Method: "PATCH", URL: "/api/accounts/22", Body: map[string]any{"sort": float64(0)}},
		{Method: "PATCH", URL: "/api/accounts/21", Body: map[string]any{"sort": float64(1)}},
	}
	if !reflect.DeepEqual(got.Order, order) {
		t.Errorf("moving evirma-1 down sent %+v", got.Order)
	}
	if got.DeleteSheet.Title != `Delete account "evirma-1"?` || !strings.Contains(got.DeleteSheet.Effect, "with its bindings — contour Evirma") {
		t.Errorf("the sheet of the deletion reads %+v", got.DeleteSheet)
	}
	if len(got.Deleted) != 1 || got.Deleted[0].Method != "DELETE" || got.Deleted[0].URL != "/api/accounts/21" {
		t.Errorf("the deletion sent %+v", got.Deleted)
	}
	const home = "/home/u/.aacpanel/contours/Evirma/claude/accounts/evirma-1"
	if !strings.Contains(got.Gone, "Its home stays on the host: "+home) {
		t.Errorf("after the deletion the screen says %q — the directory left on the host is not named", got.Gone)
	}
	if !slices.Equal(got.After, []string{"mine", "evirma-2", "algo", "mine", "evirma", "mine"}) {
		t.Errorf("after the deletion the accounts are %v", got.After)
	}
	if got.CodexBinds != "Evirma · sessions now: ozon reviews" {
		t.Errorf("the card of the codex account reads %q — its session not by the title the orbit shows", got.CodexBinds)
	}
}

// The accounts on a phone: the host menu offers their page on a root laid out
// for accounts and keeps its doors shut on any other; the page lists them by
// agent with where each window is headed by the account's own limits and the
// count of the sessions on its home, the personal contour's own subscriptions
// among them in the head's count and the summary; the card in a sheet.
func TestTheAccountsPage(t *testing.T) {
	var got accountsShot
	runFixture(t, "accounts.html", &got)

	for _, tile := range got.Menu0 {
		if strings.HasPrefix(tile, "Accounts") || !strings.HasSuffix(tile, "[disabled]") {
			t.Errorf("on layout 0 the host menu offers %v — no door of the accounts opens there", got.Menu0)
			break
		}
	}
	if len(got.Menu0) != 3 {
		t.Errorf("on layout 0 the doors of the accounts read %v, meant Claude, Codex and the balancer as they were", got.Menu0)
	}
	if len(got.Menu1) != 2 || !strings.HasPrefix(got.Menu1[0], "Accounts") || strings.HasSuffix(got.Menu1[0], "[disabled]") ||
		!slices.Equal(got.MenuPages, []string{"accounts"}) {
		t.Errorf("on layout 1 the doors read %v and opened %v", got.Menu1, got.MenuPages)
	}

	if !strings.Contains(got.Head, "7 subscriptions on this machine") {
		t.Errorf("the head reads %q", got.Head)
	}
	if !slices.Equal(got.Summary, []string{"2 run out before reset", "1 tight", "2 last until reset"}) {
		t.Errorf("the summary reads %v", got.Summary)
	}
	if !slices.Equal(got.Groups, []string{"Claude4", "Codex2", "Gemini1"}) {
		t.Errorf("the groups read %v", got.Groups)
	}
	checkAccountRows(t, got.Rows)
	checkOwnRows(t, got)
	checkAccountCard(t, got)
	if got.SheetAfter {
		t.Error("the sheet of a deleted account stays open")
	}
}

// The accounts on a desk: the left rail offers their page on a root laid out
// for accounts alone, and the right stripe never duplicates it beside the
// sessions or on home; the page lists them over the whole width with the card
// in a sheet.
func TestTheAccountsOnDesktop(t *testing.T) {
	var got accountsShot
	runWideFixture(t, "accounts.html", &got)

	if !slices.Contains(got.Rail1, "Accounts") || slices.Contains(got.Rail0, "Accounts") || len(got.Rail0) == 0 {
		t.Errorf("the rail reads %v on layout 1 and %v on layout 0: the page of the accounts is offered on layout 1 alone",
			got.Rail1, got.Rail0)
	}
	if !slices.Equal(got.Page.Rows, []string{"mine", "evirma-1", "evirma-2", "algo", "mine", "evirma", "mine"}) ||
		got.Page.Column || got.Page.Card != "Claude · evirma-2" {
		t.Errorf("the page of the accounts lists %v (a column of sessions beside it: %v) and opened the card %q",
			got.Page.Rows, got.Page.Column, got.Page.Card)
	}

	if slices.Contains(got.Sessions1, "Accounts") || len(got.Sessions1) == 0 || slices.Contains(got.Home1, "Accounts") || len(got.Home1) != 0 {
		t.Errorf("on layout 1 the right stripe panels read %v beside the sessions and %v on home — Accounts must not stand in the right stripe",
			got.Sessions1, got.Home1)
	}
	if slices.Contains(got.Sessions0, "Accounts") || slices.Contains(got.Home0, "Accounts") || len(got.Sessions0) == 0 {
		t.Errorf("on layout 0 the panels read %v beside the sessions and %v on home", got.Sessions0, got.Home0)
	}
	checkAccountRows(t, got.Rows)
	checkOwnRows(t, got)
	checkAccountCard(t, got)
	if got.SheetAfter {
		t.Error("the sheet of a deleted account stays open")
	}
}
