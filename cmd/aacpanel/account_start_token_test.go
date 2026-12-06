package main

import (
	"net/http"
	"testing"

	"aacpanel/internal/action"
)

// A start on an account the map has on its token says so to the executor —
// an open on the account picked and every start of the session after, a
// restart among them — so a host that lost the token stands the session
// rather than start it on the sign-in of the home; an account on its home
// says nothing of it.
func TestAStartOnAnAccountOnItsTokenSaysSoPG(t *testing.T) {
	sc := newPickedScene(t)
	ctx := t.Context()
	if _, err := sc.srv.db.PutAccountToken(ctx, sc.two.ID, "0a1b2c3d", nil); err != nil {
		t.Fatal(err)
	}
	onToken := accountTwo
	onToken.Auth = action.AuthToken

	if w := sc.open(t, `,"account":"two"`); w.Code != http.StatusOK {
		t.Fatalf("open on two: %d %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionOpen); !on(got.Project, onToken) {
		t.Errorf("the open went as %+v, meant on account two on its token", got.Project.Account)
	}
	way, err := sc.srv.restartPlan(ctx, "aacpanel", nil)
	if err != nil || !on(way.Project, onToken) {
		t.Errorf("a restart goes as %+v, %v", way.Project, err)
	}

	if w := sc.open(t, ``); w.Code != http.StatusOK {
		t.Fatalf("open on the bound account: %d %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionOpen); got.Project.Account == nil || got.Project.Account.Auth != "" {
		t.Errorf("a start on an account on its home went as %+v", got.Project.Account)
	}
}
