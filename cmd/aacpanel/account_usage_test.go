package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"aacpanel/internal/store"
)

// censusOn has the census of the scene see the sessions given, under a boot
// of its own the test takes away again with what it wrote of the usage: the
// database is the package's.
func censusOn(t *testing.T, sc boundScene, sessions string) {
	t.Helper()
	sc.srv.host = hostWith(t, `{"bootId":"census","sessionsAt":`+strconv.FormatInt(time.Now().Unix(), 10)+
		`,"sessions":[`+sessions+`]}`)
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM usage_sessions WHERE session_id = '` + boundConversation + `'`,
			`DELETE FROM session_living WHERE boot_id = 'census'`, `DELETE FROM session_boots WHERE boot_id = 'census'`} {
			if _, err := pool.Exec(context.Background(), q); err != nil {
				t.Error(err)
			}
		}
	})
	if err := sc.srv.keepLiving(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
}

// The census of the live sessions records the conversations it finds on the
// home of an account of the map, by the account and the name of the session,
// and none on a contour's own directory: the usage of an account is told by
// these spans, the transcripts of its contour's accounts lying in one place.
func TestTheCensusRecordsTheConversationsOnAccountsPG(t *testing.T) {
	sc := newBoundScene(t)
	ctx := t.Context()
	const off = "66666666-6666-4666-8666-666666666666"
	censusOn(t, sc, `{"session":"aacpanel","sessionId":"`+boundConversation+`","cwd":"`+sc.dir+
		`","configDir":"/home/u/.aacpanel/contours/work/claude/accounts/one"},{"session":"lab","sessionId":"`+off+
		`","cwd":"`+sc.dir+`","configDir":"`+sc.conf+`"}`)
	named, err := sc.srv.db.AccountSessions(ctx, sc.account.ID, []string{boundConversation, off})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := named[boundConversation]; !ok || got.Name != "aacpanel" {
		t.Errorf("the conversation on account one reads %+v (%v)", got, ok)
	}
	if got, ok := named[off]; ok {
		t.Errorf("a conversation on the contour's own directory is on account one: %+v", got)
	}
}

// Usage takes the account by its id, and its breakdown by conversation names
// the session each ran under on the account: the card of the account lists
// what it spent by session names.
func TestUsageNamesTheSessionsOfAnAccountPG(t *testing.T) {
	sc := newBoundScene(t)
	ctx := t.Context()
	censusOn(t, sc, `{"session":"aacpanel","sessionId":"`+boundConversation+`","cwd":"`+sc.dir+
		`","configDir":"/home/u/.aacpanel/contours/work/claude/accounts/one"}`)
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO usage_sessions (session_id, contour, cwd) VALUES ($1, 'work', $2)`,
		boundConversation, sc.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO usage_1h (session_id, bucket, model, answers, input_tokens)
		VALUES ($1, date_trunc('hour', now()), 'claude-opus-5', 1, 70)`, boundConversation); err != nil {
		t.Fatal(err)
	}
	ask := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		sc.srv.apiUsageBreakdown(w, httptest.NewRequest(http.MethodGet, "/api/usage/breakdown?"+query, nil))
		return w
	}
	w := ask("by=session&period=1d&account=" + strconv.Itoa(sc.account.ID))
	var got struct {
		Rows []store.UsageSlice `json:"rows"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("the breakdown of account one: %d %s", w.Code, w.Body.String())
	}
	if len(got.Rows) != 1 || got.Rows[0].Name != "aacpanel" || got.Rows[0].Input != 70 || got.Rows[0].Project != sc.dir {
		t.Errorf("account one spent %+v, meant 70 tokens of session aacpanel of project %s", got.Rows, sc.dir)
	}
	if w := ask("by=session&period=1d&account=one"); w.Code != http.StatusBadRequest {
		t.Errorf("an account named otherwise than by its id went with %d %s", w.Code, w.Body.String())
	}
}
