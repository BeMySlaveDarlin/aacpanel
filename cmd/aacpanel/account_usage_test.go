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

// Codex threads record spans on their codex account under their shown name
// (title, else project session), parent-driven codex exec runs record unnamed
// spans so they group under runs, legacy codex-<tail> spans upgrade to the
// project session, and an unmoved codex thread whose fallback configDir points
// to a claude account is never billed to that claude account.
func TestCodexUsageSpansAndShownNamesPG(t *testing.T) {
	sc := newBoundScene(t)
	ctx := t.Context()
	cxAgent, cxName := "codex", "cx1"
	cxAccount, _, err := sc.srv.db.CreateAccount(ctx, sc.contour, store.AccountEdit{Agent: &cxAgent, Name: &cxName})
	if err != nil {
		t.Fatal(err)
	}
	const (
		cxTitled   = "11111111-1111-4111-8111-11111111aaaa"
		cxUntitled = "22222222-2222-4222-8222-22222222bbbb"
		cxExec     = "33333333-3333-4333-8333-33333333cccc"
		cxLegacy   = "44444444-4444-4444-8444-44444444dddd"
		cxUnmoved  = "55555555-5555-4555-8555-55555555eeee"
	)
	cxHome := "/home/u/.aacpanel/contours/work/codex/accounts/cx1"
	clHome := "/home/u/.aacpanel/contours/work/claude/accounts/one"
	now := time.Now()
	sc.srv.host = hostWith(t, `{"bootId":"cx-census","sessionsAt":`+strconv.FormatInt(now.Unix(), 10)+
		`,"sessions":[`+
		`{"session":"codex-1111aaaa","title":"codex-refactor","sessionId":"`+cxTitled+`","cwd":"`+sc.dir+`","agent":"codex","codexHome":"`+cxHome+`","configDir":"`+cxHome+`"},`+
		`{"session":"codex-2222bbbb","sessionId":"`+cxUntitled+`","cwd":"`+sc.dir+`","agent":"codex","codexHome":"`+cxHome+`","configDir":"`+cxHome+`"},`+
		`{"session":"codex-5555eeee","sessionId":"`+cxUnmoved+`","cwd":"`+sc.dir+`","agent":"codex","codexHome":"/home/u/.codex","configDir":"`+clHome+`"}`+
		`],"accountRuns":[{"sessionId":"`+cxExec+`","configDir":"`+cxHome+`"}]}`)
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM usage_sessions WHERE session_id IN ('` + cxTitled + `','` + cxUntitled + `','` + cxExec + `','` + cxLegacy + `')`,
			`DELETE FROM session_living WHERE boot_id = 'cx-census'`,
			`DELETE FROM session_boots WHERE boot_id = 'cx-census'`,
		} {
			if _, err := pool.Exec(context.Background(), q); err != nil {
				t.Error(err)
			}
		}
	})
	if err := sc.srv.keepLiving(ctx, now); err != nil {
		t.Fatal(err)
	}

	// Verify the unmoved codex thread did NOT leak onto claude account one.
	clNamed, err := sc.srv.db.AccountSessions(ctx, sc.account.ID, []string{cxUnmoved})
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := clNamed[cxUnmoved]; leaked {
		t.Fatalf("unmoved codex thread with claude fallback configDir was billed to claude account: %+v", clNamed)
	}

	// Seed a legacy pre-upgrade span carrying the internal codex-<tail> name.
	if err := sc.srv.db.KeepAccountSpans(ctx, now.Add(-time.Minute), now,
		[]store.AccountSeen{{Conversation: cxLegacy, Session: "codex-4444dddd", AccountID: cxAccount.ID}}); err != nil {
		t.Fatal(err)
	}
	for _, one := range []struct {
		id string
		in int64
	}{{cxTitled, 400}, {cxUntitled, 300}, {cxExec, 200}, {cxLegacy, 100}} {
		if _, err := pool.Exec(ctx, `INSERT INTO usage_sessions (session_id, contour, agent, cwd) VALUES ($1, 'work', 'codex', $2)`,
			one.id, sc.dir); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO usage_1h (session_id, bucket, model, answers, input_tokens)
			VALUES ($1, date_trunc('hour', now()), 'gpt-5.4', 1, $2)`, one.id, one.in); err != nil {
			t.Fatal(err)
		}
	}

	ask := func(query string) map[string]store.UsageSlice {
		t.Helper()
		w := httptest.NewRecorder()
		sc.srv.apiUsageBreakdown(w, httptest.NewRequest(http.MethodGet, "/api/usage/breakdown?"+query, nil))
		var got struct {
			Rows []store.UsageSlice `json:"rows"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("breakdown %s: %d %s", query, w.Code, w.Body.String())
		}
		out := map[string]store.UsageSlice{}
		for _, r := range got.Rows {
			out[r.Key] = r
		}
		return out
	}

	// Filtered by codex account: shown names, unnamed run, and upgraded legacy span.
	byAcc := ask("by=session&period=1d&account=" + strconv.Itoa(cxAccount.ID))
	if byAcc[cxTitled].Name != "codex-refactor" || byAcc[cxTitled].Agent != "codex" {
		t.Errorf("titled codex row = %+v, want name codex-refactor agent codex", byAcc[cxTitled])
	}
	if byAcc[cxUntitled].Name != "aacpanel" {
		t.Errorf("untitled codex row = %+v, want project session aacpanel", byAcc[cxUntitled])
	}
	if byAcc[cxExec].Name != "" || byAcc[cxExec].Input != 200 {
		t.Errorf("codex exec run = %+v, want empty name and 200 tokens", byAcc[cxExec])
	}
	if byAcc[cxLegacy].Name != "aacpanel" {
		t.Errorf("legacy codex-<tail> row = %+v, want upgraded project session aacpanel", byAcc[cxLegacy])
	}

	// Unfiltered by=session after the threads are no longer live still resolves shown names.
	sc.srv.host = hostWith(t, `{"bootId":"cx-census","sessionsAt":`+strconv.FormatInt(now.Unix(), 10)+`,"sessions":[]}`)
	byAll := ask("by=session&period=1d")
	if byAll[cxTitled].Name != "codex-refactor" {
		t.Errorf("unfiltered closed titled codex row = %+v, want codex-refactor from span", byAll[cxTitled])
	}
	if byAll[cxLegacy].Name != "aacpanel" {
		t.Errorf("unfiltered closed legacy codex row = %+v, want project session aacpanel", byAll[cxLegacy])
	}
}

func TestAgyUsageSpansAndShownNamesPG(t *testing.T) {
	sc := newBoundScene(t)
	ctx := t.Context()
	gAgent, gName := "agy", "g1"
	gAccount, _, err := sc.srv.db.CreateAccount(ctx, sc.contour, store.AccountEdit{Agent: &gAgent, Name: &gName})
	if err != nil {
		t.Fatal(err)
	}
	const (
		agyTitled   = "77777777-7777-4777-8777-77777777aaaa"
		agyUntitled = "88888888-8888-4888-8888-88888888bbbb"
		agyNamed    = "99999999-9999-4999-8999-99999999cccc"
	)
	gHome := "/home/u/.aacpanel/contours/work/agy/accounts/g1"
	now := time.Now()
	sc.srv.host = hostWith(t, `{"bootId":"agy-census","sessionsAt":`+strconv.FormatInt(now.Unix(), 10)+
		`,"sessions":[`+
		`{"session":"agy-7777aaaa","title":"gemini-plan","sessionId":"`+agyTitled+`","cwd":"`+sc.dir+`","agent":"agy","agyHome":"`+gHome+`"},`+
		`{"session":"agy-8888bbbb","sessionId":"`+agyUntitled+`","cwd":"`+sc.dir+`","agent":"agy","agyHome":"`+gHome+`"},`+
		`{"session":"gemini-custom","sessionId":"`+agyNamed+`","cwd":"`+sc.dir+`","agent":"agy","agyHome":"`+gHome+`"}`+
		`]}`)
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM usage_sessions WHERE session_id IN ('` + agyTitled + `','` + agyUntitled + `','` + agyNamed + `')`,
			`DELETE FROM session_living WHERE boot_id = 'agy-census'`,
			`DELETE FROM session_boots WHERE boot_id = 'agy-census'`,
		} {
			if _, err := pool.Exec(context.Background(), q); err != nil {
				t.Error(err)
			}
		}
	})
	if err := sc.srv.keepLiving(ctx, now); err != nil {
		t.Fatal(err)
	}
	for _, one := range []struct {
		id string
		in int64
	}{{agyTitled, 300}, {agyUntitled, 200}, {agyNamed, 100}} {
		if _, err := pool.Exec(ctx, `INSERT INTO usage_sessions (session_id, contour, agent, cwd) VALUES ($1, 'work', 'agy', $2)`,
			one.id, sc.dir); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO usage_1h (session_id, bucket, model, answers, input_tokens)
			VALUES ($1, date_trunc('hour', now()), 'gemini-4-neon', 1, $2)`, one.id, one.in); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(query string) map[string]store.UsageSlice {
		t.Helper()
		w := httptest.NewRecorder()
		sc.srv.apiUsageBreakdown(w, httptest.NewRequest(http.MethodGet, "/api/usage/breakdown?"+query, nil))
		var got struct {
			Rows []store.UsageSlice `json:"rows"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("breakdown %s: %d %s", query, w.Code, w.Body.String())
		}
		out := map[string]store.UsageSlice{}
		for _, r := range got.Rows {
			out[r.Key] = r
		}
		return out
	}
	byAcc := ask("by=session&period=1d&account=" + strconv.Itoa(gAccount.ID))
	if byAcc[agyTitled].Name != "gemini-plan" || byAcc[agyTitled].Agent != "agy" {
		t.Errorf("titled agy row = %+v, want gemini-plan agent agy", byAcc[agyTitled])
	}
	if byAcc[agyUntitled].Name != "aacpanel" {
		t.Errorf("untitled agy row = %+v, want project session aacpanel", byAcc[agyUntitled])
	}
	if byAcc[agyNamed].Name != "gemini-custom" {
		t.Errorf("named agy row = %+v, want gemini-custom", byAcc[agyNamed])
	}

	sc.srv.host = hostWith(t, `{"bootId":"agy-census","sessionsAt":`+strconv.FormatInt(now.Unix(), 10)+`,"sessions":[]}`)
	byAll := ask("by=session&period=1d")
	if byAll[agyTitled].Name != "gemini-plan" || byAll[agyUntitled].Name != "aacpanel" || byAll[agyNamed].Name != "gemini-custom" {
		t.Errorf("unfiltered closed agy rows = titled:%q untitled:%q named:%q",
			byAll[agyTitled].Name, byAll[agyUntitled].Name, byAll[agyNamed].Name)
	}
}
