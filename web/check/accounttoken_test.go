package check

import (
	"reflect"
	"strings"
	"testing"
)

// fixtureToken and fixtureOther are the tokens accounttoken.html pastes: shaped
// like a token of claude setup-token and nobody's.
const (
	fixtureToken = "fake-oat-Token_0123456789abcdefABCDEF-one"
	fixtureOther = "fake-oat-Token_0123456789abcdefABCDEF-two"
)

type tokenCard struct {
	Signed, Auth, Print, Left, Tone, Field string
	SignIn, Drop, Home                     bool
}

type tokenGate struct {
	Title, Sub, Day, At string
	Sent                []sentRequest
}

type accountTokenShot struct {
	Rows                                                            []struct{ Name, Sign, Tone string }
	Day, DayAfter, Night, NightAfter, Lost, LostAfter, Old, Refused tokenCard
	DayForm                                                         struct{ Field, Term string }
	DayPut, NightPut, NightDrop, LostHome                           tokenGate
	NightTerm                                                       struct {
		Sheet   bool
		Sent    []sentRequest
		Day, At string
	}
	TokenShown, OtherShown bool
}

// oneSent says a confirmation sent the one request meant, and nothing else.
func oneSent(t *testing.T, what string, got []sentRequest, method, url string, body map[string]any) {
	t.Helper()
	if len(got) != 1 || got[0].Method != method || got[0].URL != url || !reflect.DeepEqual(got[0].Body, body) {
		shown := make([]string, 0, len(got))
		for _, r := range got {
			shown = append(shown, r.Method+" "+r.URL)
		}
		t.Errorf("%s sent %v, meant %s %s with the body of the action alone", what, shown, method, url)
	}
}

// The claude accounts on their tokens on the Accounts page: a row says what
// stops the sessions of an account or soon will, and the card runs an account
// of its home on a token, moves its term, replaces it, takes it off and goes
// back to the sign-in of the home — each change through the gate but the term,
// and the token in the put alone.
func TestTheTokenOfAnAccountOnItsCard(t *testing.T) {
	var got accountTokenShot
	runFixture(t, "accounttoken.html", &got)

	rows := map[string][2]string{}
	for _, r := range got.Rows {
		rows[r.Name] = [2]string{r.Sign, r.Tone}
	}
	if r := rows["night"]; r[1] != "warn" || !strings.HasPrefix(r[0], "token until ") || !strings.HasSuffix(r[0], "· 10 days left") {
		t.Errorf("the row of a token in its last days reads %q in tone %q", r[0], r[1])
	}
	if r := rows["lost"]; r != [2]string{"no token", "crit"} {
		t.Errorf("the row of an account on a token with none reads %q", r)
	}
	if r := rows["old"]; r[1] != "crit" || !strings.HasPrefix(r[0], "token ran out on ") {
		t.Errorf("the row of a token past its term reads %q in tone %q", r[0], r[1])
	}
	if r := rows["refused"]; r != [2]string{"token refused", "crit"} {
		t.Errorf("the row of a token claude refused reads %q", r)
	}
	if r := rows["day"]; r != [2]string{"", ""} {
		t.Errorf("the row of an account signed in on its home reads %q", r)
	}

	if !got.Day.SignIn || got.Day.Auth != "home" || got.Day.Signed != "signed in as day@example.org" || got.Day.Drop {
		t.Errorf("the card of an account of its home reads %+v", got.Day)
	}
	if got.DayForm.Field != "password" || got.DayForm.Term == "" {
		t.Errorf("the form of a token reads %+v: the field hides what is pasted and the term is filled", got.DayForm)
	}
	if got.DayPut.Title != `Run account "day" on a token?` || got.DayPut.Sub != "the action is not journalled" {
		t.Errorf("the gate of the first put reads %q, %q", got.DayPut.Title, got.DayPut.Sub)
	}
	oneSent(t, "the first put", got.DayPut.Sent, "PUT", "/api/accounts/35/token", map[string]any{"token": fixtureToken})
	if got.DayAfter.Auth != "token" || got.DayAfter.Print != "print 9f8e7d6c" || got.DayAfter.SignIn ||
		got.DayAfter.Signed != "on its token, not tried yet" || !got.DayAfter.Drop || !got.DayAfter.Home {
		t.Errorf("the card after the put reads %+v", got.DayAfter)
	}
	if got.TokenShown || got.OtherShown {
		t.Errorf("a token stays on the screen after its put: first %v, second %v", got.TokenShown, got.OtherShown)
	}

	if got.Night.Tone != "warn" || !strings.HasSuffix(got.Night.Left, "· 10 days left") || got.Night.Print != "print 0a1b2c3d" ||
		got.Night.SignIn || got.Night.Signed != "signed in on its token" {
		t.Errorf("the card of a token in its last days reads %+v", got.Night)
	}
	if got.NightTerm.Sheet {
		t.Error("a move of the term asks on a sheet")
	}
	if len(got.NightTerm.Sent) == 1 {
		got.NightTerm.Sent[0].Body = map[string]any{"tokenUntil": "a time"}
	}
	oneSent(t, "the move of the term", got.NightTerm.Sent, "PATCH", "/api/accounts/31", map[string]any{"tokenUntil": "a time"})
	if got.NightTerm.At != got.NightTerm.Day+" 23:59:59" {
		t.Errorf("the term picked as %s went as %q: a token is good through its last day", got.NightTerm.Day, got.NightTerm.At)
	}
	if got.NightPut.Title != `Replace the token of account "night"?` {
		t.Errorf("the gate of a put over a token reads %q", got.NightPut.Title)
	}
	if got.NightPut.At != got.NightPut.Day+" 23:59:59" {
		t.Errorf("a put with the term picked as %s sent it as %q", got.NightPut.Day, got.NightPut.At)
	}
	if len(got.NightPut.Sent) == 1 {
		delete(got.NightPut.Sent[0].Body, "until")
	}
	oneSent(t, "the put over a token", got.NightPut.Sent, "PUT", "/api/accounts/31/token", map[string]any{"token": fixtureOther})
	if got.NightDrop.Title != `Take the token of account "night" off?` {
		t.Errorf("the gate of the take-off reads %q", got.NightDrop.Title)
	}
	oneSent(t, "the take-off", got.NightDrop.Sent, "DELETE", "/api/accounts/31/token", nil)
	if got.NightAfter.Auth != "token" || !strings.HasPrefix(got.NightAfter.Print, "none on the host") || got.NightAfter.Drop ||
		got.NightAfter.Field != "password" || got.NightAfter.Left != "" {
		t.Errorf("the card after the take-off reads %+v: on a token still, a form to put one", got.NightAfter)
	}

	if got.Lost.Signed != "no token on the host: its sessions do not start" || got.Lost.Drop || !got.Lost.Home || got.Lost.SignIn {
		t.Errorf("the card of an account on a token with none reads %+v", got.Lost)
	}
	if got.LostHome.Title != `Run account "lost" on the sign-in of its home?` {
		t.Errorf("the gate of the way home reads %q", got.LostHome.Title)
	}
	oneSent(t, "the way home", got.LostHome.Sent, "PATCH", "/api/accounts/32", map[string]any{"auth": "home"})
	if got.LostAfter.Auth != "home" || !got.LostAfter.SignIn || got.LostAfter.Print != "" {
		t.Errorf("the card back on the home reads %+v", got.LostAfter)
	}

	if got.Old.Tone != "crit" || !strings.HasSuffix(got.Old.Left, ": put a new one") {
		t.Errorf("the card of a token past its term reads %+v", got.Old)
	}
	if got.Refused.Signed != "claude refused the token: 401" || got.Refused.Tone != "" {
		t.Errorf("the card of a token claude refused reads %+v", got.Refused)
	}
}
