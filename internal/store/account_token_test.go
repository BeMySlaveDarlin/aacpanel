package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The map puts a claude account on its token by the print of the token, for a
// year unless a term is given; the term changes on its own and only after the
// put; the token goes off the map either leaving the account on a token with
// none or taking it back to the sign-in of its home. What the account runs on
// does not change by an edit alone, a codex account runs on no token, and the
// journal says each change by the print.
func TestAnAccountRunsOnItsTokenPG(t *testing.T) {
	m := newAccountMap(t)
	ctx := t.Context()
	night := m.account(t, m.work.ID, "claude", "night")
	codex := m.account(t, m.work.ID, "codex", "night")
	if night.Auth != AuthHome || night.Token != nil {
		t.Fatalf("a new account runs on %q with %+v", night.Auth, night.Token)
	}

	before := time.Now().Add(-time.Second)
	on, err := m.s.PutAccountToken(ctx, night.ID, "0a1b2c3d", nil)
	if err != nil {
		t.Fatal(err)
	}
	year := before.Add(TokenLife)
	if on.Auth != AuthToken || on.Token == nil || on.Token.Print != "0a1b2c3d" || on.Token.At < before.Unix() ||
		on.Token.Until < year.Unix() || on.Token.Until > year.Add(time.Minute).Unix() {
		t.Fatalf("the account on its token reads %q %+v", on.Auth, on.Token)
	}

	until := time.Now().Add(30 * 24 * time.Hour).Unix()
	moved, err := m.s.UpdateAccount(ctx, night.ID, AccountEdit{TokenUntil: &until})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Token == nil || moved.Token.Until != until || moved.Token.Print != "0a1b2c3d" {
		t.Errorf("the term moved to %+v", moved.Token)
	}
	early := on.Token.At - 1
	_, err = m.s.UpdateAccount(ctx, night.ID, AccountEdit{TokenUntil: &early})
	badRequestSaying(t, err, "after it was put")
	past := time.Now().Add(-time.Hour)
	_, err = m.s.PutAccountToken(ctx, night.ID, "0a1b2c3d", &past)
	badRequestSaying(t, err, "time to come")
	token := AuthToken
	_, err = m.s.UpdateAccount(ctx, night.ID, AccountEdit{Auth: &token})
	badRequestSaying(t, err, "with its token on the host")
	_, err = m.s.PutAccountToken(ctx, codex.ID, "0a1b2c3d", nil)
	badRequestSaying(t, err, "only an account of claude")
	if _, err := m.s.PutAccountToken(ctx, 1<<30, "0a1b2c3d", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("a token of no account gave %v", err)
	}

	claude, codexAgent, dawn, both := "claude", "codex", "dawn", "both"
	made, _, err := m.s.CreateAccount(ctx, m.work.ID, AccountEdit{Agent: &claude, Name: &dawn, Auth: &token})
	if err != nil {
		t.Fatal(err)
	}
	if made.Auth != AuthToken || made.Token != nil {
		t.Errorf("an account made on a token runs on %q with %+v: on a token with none", made.Auth, made.Token)
	}
	_, _, err = m.s.CreateAccount(ctx, m.work.ID, AccountEdit{Agent: &codexAgent, Name: &dawn, Auth: &token})
	badRequestSaying(t, err, "only an account of claude")
	_, _, err = m.s.CreateAccount(ctx, m.work.ID, AccountEdit{Agent: &claude, Name: &both, Auth: &both})
	badRequestSaying(t, err, "not on \"both\"")

	none, err := m.s.DropAccountToken(ctx, night.ID, AuthToken)
	if err != nil {
		t.Fatal(err)
	}
	if none.Auth != AuthToken || none.Token != nil {
		t.Errorf("an account whose token went off reads %q %+v: on a token, with none", none.Auth, none.Token)
	}
	_, err = m.s.UpdateAccount(ctx, night.ID, AccountEdit{TokenUntil: &until})
	badRequestSaying(t, err, "holds no token")
	start, ok, err := m.s.AccountFor(ctx, m.app.ID, "claude")
	if err != nil || ok {
		t.Fatalf("an unbound project starts on %+v, %v", start, err)
	}
	m.bind(t, "project", m.app.ID, "claude", night.ID)
	if start, ok, err := m.s.AccountFor(ctx, m.app.ID, "claude"); err != nil || !ok || start.Auth != AuthToken {
		t.Errorf("a start on the account names %q, %v: the host stands it while the map says token", start.Auth, err)
	}

	if _, err := m.s.PutAccountToken(ctx, night.ID, "4e5f6a7b", nil); err != nil {
		t.Fatal(err)
	}
	home, err := m.s.DropAccountToken(ctx, night.ID, AuthHome)
	if err != nil {
		t.Fatal(err)
	}
	if home.Auth != AuthHome || home.Token != nil {
		t.Errorf("an account back on its home reads %q %+v", home.Auth, home.Token)
	}
	_, err = m.s.DropAccountToken(ctx, codex.ID, AuthHome)
	badRequestSaying(t, err, "runs on no token")

	// The database holds the same rules for whoever writes past the store.
	pool, err := m.s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	for what, sql := range map[string]string{
		"a codex account on a token": `UPDATE accounts SET auth = 'token' WHERE agent = 'codex'`,
		"a token of an account on its home": `UPDATE accounts SET token_print = 'x', token_at = now(), token_until = now()
			WHERE agent = 'claude'`,
		"a print without its dates": `UPDATE accounts SET auth = 'token', token_print = 'x' WHERE agent = 'claude'`,
	} {
		if _, err := pool.Exec(ctx, sql); err == nil {
			t.Errorf("the database takes %s", what)
		}
	}

	journal, err := m.s.Journal(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for i := len(journal) - 1; i >= 0; i-- {
		e := journal[i]
		if e.Entity != journalAccount || e.Op != OpUpdate {
			continue
		}
		for _, c := range e.Changes {
			if c.Key == "auth" || c.Key == "token" {
				said = append(said, fmt.Sprintf("%s %v>%v", c.Key, c.From, c.To))
			}
		}
	}
	want := "auth home>token, token <nil>>0a1b2c3d, token 0a1b2c3d><nil>, token <nil>>4e5f6a7b, auth token>home, token 4e5f6a7b><nil>"
	if strings.Join(said, ", ") != want {
		t.Errorf("the journal says\n%s\nwant\n%s", strings.Join(said, ", "), want)
	}
}
