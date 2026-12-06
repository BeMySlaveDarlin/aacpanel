package rules

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/store"
	"aacpanel/internal/testdb"
)

// The term of the token of an account raises an alert as it comes within the
// threshold, once while it stays there, names the account and not the print,
// closes when another token is put, and a rule aimed at another account
// leaves it alone.
func TestATokenRunningOutRaisesAnAlertOncePG(t *testing.T) {
	dsn := testdb.DSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, err := store.New(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Open(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	name, dir := "token-rule", filepath.Join(t.TempDir(), ".claude-token-rule")
	contour, err := s.CreateProfile(ctx, store.ProfileEdit{Name: &name, ConfigDir: &dir})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM profiles WHERE id = $1", contour.ID)
	claude, night := "claude", "night"
	account, _, err := s.CreateAccount(ctx, contour.ID, store.AccountEdit{Agent: &claude, Name: &night})
	if err != nil {
		t.Fatal(err)
	}

	var id, aimed int
	if err := pool.QueryRow(ctx, `INSERT INTO rules (key, name, subject, op, threshold, for_sec, severity)
		VALUES ('test.token', 'test: token', 'account.token_days', '<=', 14, 10, 'warning') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO rules (key, name, subject, target, op, threshold, for_sec, severity)
		VALUES ('test.token.other', 'test: token of another', 'account.token_days', 'token-rule/day', '<=', 14, 10, 'warning')
		RETURNING id`).Scan(&aimed); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM rules WHERE id IN ($1, $2)", id, aimed)
	alerts := func(rule int) (open, all int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE closed_at IS NULL), count(*) FROM alerts WHERE rule_id = $1`,
			rule).Scan(&open, &all); err != nil {
			t.Fatal(err)
		}
		return open, all
	}
	e := NewEngine(s, "TOKEN-TEST")
	pass := func(open, all int) {
		t.Helper()
		if _, err := e.Once(ctx); err != nil {
			t.Fatal(err)
		}
		if gotOpen, gotAll := alerts(id); gotOpen != open || gotAll != all {
			t.Fatalf("the alerts of the token: %d open of %d, want %d of %d", gotOpen, gotAll, open, all)
		}
		if _, all := alerts(aimed); all != 0 {
			t.Fatal("a rule aimed at another account raised an alert")
		}
	}
	until := func(days int) *time.Time {
		at := time.Now().Add(time.Duration(days) * 24 * time.Hour)
		return &at
	}

	pass(0, 0)
	if _, err := s.PutAccountToken(ctx, account.ID, "0a1b2c3d", until(15)); err != nil {
		t.Fatal(err)
	}
	pass(0, 0)
	near := until(13).Unix()
	if _, err := s.UpdateAccount(ctx, account.ID, store.AccountEdit{TokenUntil: &near}); err != nil {
		t.Fatal(err)
	}
	pass(1, 1)
	pass(1, 1)
	list, err := s.Alerts(ctx, store.AlertsReq{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if strings.Contains(a.Subject, "token-rule") && (a.Subject != "token-rule/night" || strings.Contains(a.Subject, "0a1b2c3d")) {
			t.Errorf("the alert names %q", a.Subject)
		}
	}

	if _, err := s.PutAccountToken(ctx, account.ID, "4e5f6a7b", until(365)); err != nil {
		t.Fatal(err)
	}
	pass(0, 1)
	if _, err := s.DropAccountToken(ctx, account.ID, store.AuthToken); err != nil {
		t.Fatal(err)
	}
	pass(0, 1)
}
