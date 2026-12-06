package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/action"
	"aacpanel/internal/store"
)

// fakeToken is shaped like a token of claude setup-token and is nobody's.
const fakeToken = "fake-oat-Token_0123456789abcdefABCDEF-one"

// tokenCount is how many times the token is found anywhere in the database:
// every row of every table, read as text.
func tokenCount(t *testing.T, srv *Server, token string) int {
	t.Helper()
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(t.Context(), `SELECT quote_ident(table_name) FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	if len(tables) < 10 {
		t.Fatalf("the dump of the database reads %d tables", len(tables))
	}
	total := 0
	for _, table := range tables {
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM `+table+` AS r WHERE strpos(r::text, $1) > 0`, token).Scan(&n); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		total += n
	}
	return total
}

func accountIn(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	a, ok := body["account"].(map[string]any)
	if !ok {
		t.Fatalf("the answer holds no account: %v", body)
	}
	return a
}

// The token of an account crosses the service on its way to the executor and
// stays nowhere: not in the map, its journal, the journal of actions, the
// answers or the log — the map keeps its print and its term. A token of no
// shape is refused before the executor hears of it and never quoted; the
// token goes off leaving the account on a token, or with the account back on
// the sign-in of its home, the executor first each time.
func TestATokenCrossesTheServiceAndStaysNowherePG(t *testing.T) {
	srv, root := profilesServer(t)
	var fake *fakeExec
	srv.exec, fake = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	mux := profilesMux(srv)
	said := &bytes.Buffer{}
	was := log.Writer()
	log.SetOutput(said)
	t.Cleanup(func() { log.SetOutput(was) })

	contour := idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"`+root+`"}`), "profile")
	one := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", `{"agent":"claude","name":"one"}`), "account")
	cx := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", `{"agent":"codex","name":"cx"}`), "account")
	path := "/api/accounts/" + strconv.Itoa(one) + "/token"
	var answers []string
	call := func(method, at, body string) (int, string) {
		t.Helper()
		code, out := profileCode(t, mux, method, at, body)
		answers = append(answers, out)
		return code, out
	}

	code, out := call(http.MethodPut, path, `{"token":"  `+fakeToken+`\n"}`)
	if code != http.StatusOK {
		t.Fatalf("the put gave %d %s", code, out)
	}
	req := asked(t, fake, action.AccountToken)
	if req.Target != "one" || req.Secret == nil || req.Secret.Text != fakeToken ||
		*req.Account != (action.AccountRef{Contour: "work", Agent: "claude"}) {
		t.Errorf("the executor was asked to put %s of %+v, the token right: %v", req.Target, req.Account,
			req.Secret != nil && req.Secret.Text == fakeToken)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatal(err)
	}
	put := accountIn(t, body)
	token, _ := put["token"].(map[string]any)
	if put["auth"] != "token" || token == nil || token["print"] != accounttoken.Print(fakeToken) {
		t.Errorf("the account came back as %v", put)
	}
	year := time.Now().Add(store.TokenLife).Unix()
	if until, _ := token["until"].(float64); int64(until) < year-60 || int64(until) > year+60 {
		t.Errorf("the token is good until %v, meant a year from now", token["until"])
	}

	for _, bad := range []string{
		`{"token":"` + accounttoken.Env + `=` + fakeToken + `"}`,
		`{"token":"export ` + fakeToken + `"}`,
		`{"token":""}`,
		`{"token":"` + fakeToken + `","until":1}`,
	} {
		code, out := call(http.MethodPut, path, bad)
		if code != http.StatusBadRequest {
			t.Errorf("a put of %d bytes gave %d %s", len(bad), code, out)
		}
	}
	if code, out := call(http.MethodPut, "/api/accounts/"+strconv.Itoa(cx)+"/token", `{"token":"`+fakeToken+`"}`); code != http.StatusBadRequest {
		t.Errorf("a token of a codex account gave %d %s", code, out)
	}
	notAsked(t, fake, action.AccountToken)

	until := time.Now().Add(40 * 24 * time.Hour).Unix()
	if code, out := call(http.MethodPatch, "/api/accounts/"+strconv.Itoa(one), `{"tokenUntil":`+strconv.FormatInt(until, 10)+`}`); code != http.StatusOK ||
		!strings.Contains(out, `"until":`+strconv.FormatInt(until, 10)) {
		t.Errorf("the term moved as %d %s", code, out)
	}

	// Refused by the host, the token leaves the map as it was.
	fake.failures = map[action.Kind]string{action.AccountToken: "the host keeps no token today"}
	if code, _ := call(http.MethodPut, path, `{"token":"`+fakeToken+`-two"}`); code == http.StatusOK {
		t.Error("a put the host refused went on the map")
	}
	asked(t, fake, action.AccountToken)
	fake.failures = nil

	if code, out := call(http.MethodDelete, path, ""); code != http.StatusOK || !strings.Contains(out, `"auth":"token"`) ||
		strings.Contains(out, `"print"`) {
		t.Errorf("the take-off gave %d %s: on a token still, with none", code, out)
	}
	if req := asked(t, fake, action.AccountUntoken); req.Account.Auth != action.AuthToken || req.Secret != nil {
		t.Errorf("the executor was asked to take it off as %+v", req.Account)
	}

	if code, out := call(http.MethodPatch, "/api/accounts/"+strconv.Itoa(one), `{"auth":"token"}`); code != http.StatusBadRequest {
		t.Errorf("a token named by an edit gave %d %s", code, out)
	}
	if code, out := call(http.MethodPatch, "/api/accounts/"+strconv.Itoa(one), `{"auth":"home"}`); code != http.StatusOK ||
		!strings.Contains(out, `"auth":"home"`) {
		t.Errorf("the way back to the home gave %d %s", code, out)
	}
	if req := asked(t, fake, action.AccountUntoken); req.Account.Auth != action.AuthHome {
		t.Errorf("the executor was asked to go back as %+v", req.Account)
	}
	if code, out := call(http.MethodDelete, path, ""); code != http.StatusConflict {
		t.Errorf("a take-off of an account on its home gave %d %s", code, out)
	}
	notAsked(t, fake, action.AccountUntoken)

	if n := tokenCount(t, srv, fakeToken); n != 0 {
		t.Errorf("the database holds the token in %d rows", n)
	}
	if n := tokenCount(t, srv, accounttoken.Print(fakeToken)); n == 0 {
		t.Error("the dump finds not even the print: it looks in the wrong place")
	}
	for _, out := range append(answers, said.String()) {
		if n := strings.Count(out, fakeToken); n != 0 {
			t.Errorf("an answer or the log holds the token %d times", n)
		}
	}
}

// An account on its token is signed in by its token alone, as the last probe
// on the token the map knows tried it: the sign-in its home holds names
// nobody, a probe of an older token says nothing yet, and a probe since the
// put that found no token says it is signed out.
func TestAnAccountOnItsTokenIsSignedInByItsToken(t *testing.T) {
	put := &store.AccountToken{Print: "0a1b2c3d", At: 1000, Until: 9000}
	yes, no := true, false
	for _, c := range []struct {
		name  string
		token *store.AccountToken
		probe tokenSignIn
		want  *bool
		err   string
	}{
		{"no token", nil, tokenSignIn{Print: "0a1b2c3d", At: 2000, SignedIn: true}, &no, ""},
		{"not tried yet", put, tokenSignIn{}, nil, ""},
		{"an older token tried", put, tokenSignIn{Print: "ffffffff", At: 900, SignedIn: true}, nil, ""},
		{"taken", put, tokenSignIn{Print: "0a1b2c3d", At: 2000, SignedIn: true}, &yes, ""},
		{"refused", put, tokenSignIn{Print: "0a1b2c3d", At: 2000, Error: "401"}, &no, "401"},
		{"none to try since the put", put, tokenSignIn{At: 2000, Error: "missing"}, &no, "missing"},
		{"none to try before the put", put, tokenSignIn{At: 900, Error: "missing"}, nil, ""},
	} {
		a := store.Account{Auth: store.AuthToken, Token: c.token, Who: "home@example.org"}
		tokenSignedIn(&a, c.probe)
		if a.Who != "" {
			t.Errorf("%s: the account names %q", c.name, a.Who)
		}
		if (a.SignedIn == nil) != (c.want == nil) || a.SignedIn != nil && *a.SignedIn != *c.want {
			t.Errorf("%s: signed in reads %v", c.name, a.SignedIn)
		}
		if c.err != "" && (a.Probe == nil || a.Probe.Error != c.err) {
			t.Errorf("%s: the probe reads %+v", c.name, a.Probe)
		}
	}
}

// The map reads the probes on tokens from the snapshot of the host, and an
// account on its token takes its sign-in from them and not from its home.
func TestTheMapReadsTheProbesOfTokens(t *testing.T) {
	srv := &Server{host: hostWith(t, `{"at":1,
		"signIns":[{"profile":"work","agent":"claude","account":"night","signedIn":true,"who":"home@example.org"},
			{"profile":"work","agent":"claude","account":"day","signedIn":true,"who":"day@example.org"}],
		"tokenSignIns":[{"profile":"work","account":"night","at":2000,"print":"0a1b2c3d","signedIn":false,"error":"401"}]}`)}
	list := []store.Profile{{Name: "work", Accounts: []store.Account{
		{Agent: "claude", Name: "night", Auth: store.AuthToken, Token: &store.AccountToken{Print: "0a1b2c3d", At: 1000, Until: 9000}},
		{Agent: "claude", Name: "day", Auth: store.AuthHome},
	}}}
	srv.fillMap(list)
	night, day := list[0].Accounts[0], list[0].Accounts[1]
	if night.SignedIn == nil || *night.SignedIn || night.Who != "" || night.Probe == nil || night.Probe.Error != "401" {
		t.Errorf("the account on its token reads signed in %v as %q, probe %+v", night.SignedIn, night.Who, night.Probe)
	}
	if day.SignedIn == nil || !*day.SignedIn || day.Who != "day@example.org" || day.Probe != nil {
		t.Errorf("the account on its home reads signed in %v as %q", day.SignedIn, day.Who)
	}
}

// A claude account made on a token goes on the map on a token with none, and
// the executor is asked to make its home so: its sessions stand until the
// token is put. A codex account is made on no token, and the executor never
// hears of it.
func TestAnAccountMadeOnATokenHoldsNonePG(t *testing.T) {
	srv, root := profilesServer(t)
	var fake *fakeExec
	srv.exec, fake = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	mux := profilesMux(srv)
	contour := strconv.Itoa(idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"`+root+`"}`), "profile"))

	code, out := profileCode(t, mux, http.MethodPost, "/api/profiles/"+contour+"/accounts", `{"agent":"claude","name":"dawn","auth":"token"}`)
	if code != http.StatusOK {
		t.Fatalf("the make gave %d %s", code, out)
	}
	if req := asked(t, fake, action.AccountMake); req.Target != "dawn" || req.Account.Auth != action.AuthToken {
		t.Errorf("the executor was asked to make %s as %+v", req.Target, req.Account)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatal(err)
	}
	if a := accountIn(t, body); a["auth"] != "token" || a["token"] != nil {
		t.Errorf("the account came back as %v: on a token with none", a)
	}

	profilePost(t, mux, "/api/profiles/"+contour+"/accounts", `{"agent":"claude","name":"day"}`)
	if req := asked(t, fake, action.AccountMake); req.Account.Auth != "" {
		t.Errorf("an account of its home was made as %+v", req.Account)
	}
	if code, out := profileCode(t, mux, http.MethodPost, "/api/profiles/"+contour+"/accounts",
		`{"agent":"codex","name":"cx","auth":"token"}`); code != http.StatusBadRequest {
		t.Errorf("a codex account on a token gave %d %s", code, out)
	}
	notAsked(t, fake, action.AccountMake)
}
