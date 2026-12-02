package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	"aacpanel/internal/store"
)

// An account of the map is signed in through a terminal of the panel: the
// executor is asked by the names of the account, with a terminal the service
// names and the answer gives back for the screen to open; an account not on
// the map is not found, and a host whose panel has no root of its own says
// what to run.
func TestAnAccountIsSignedInThroughATerminalPG(t *testing.T) {
	mux, fake, contour, _, _ := accountMux(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	account := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", `{"agent":"codex","name":"one"}`), "account")
	path := "/api/accounts/" + strconv.Itoa(account) + "/login"

	fake.resp = action.Response{OK: true, Detail: "terminal started"}
	got := profilePost(t, mux, path, "")
	req := asked(t, fake, action.AccountLogin)
	if req.Target != "one" || req.Account == nil || *req.Account != (action.AccountRef{Contour: "work", Agent: "codex"}) ||
		!action.TermID(req.Terminal) {
		t.Errorf("the executor was asked to sign in %+v", req)
	}
	if got["id"] != req.Terminal {
		t.Errorf("the answer names the terminal %v, the executor was given %s", got["id"], req.Terminal)
	}
	if code, _ := profileCode(t, mux, http.MethodPost, "/api/accounts/"+strconv.Itoa(account+100)+"/login", ""); code != http.StatusNotFound {
		t.Errorf("a sign-in of an account not on the map gave %d", code)
	}
	fake.resp = action.Failed("", action.ErrNoLayout, 0)
	if code, body := profileCode(t, mux, http.MethodPost, path, ""); code != http.StatusConflict || !strings.Contains(body, "./install.sh migrate") {
		t.Errorf("a sign-in on a host without the root gave %d %s", code, body)
	}
}

// An account of the map says whether its home is signed in, and who, as the
// collector read it, found by the contour, the agent and the account; an
// account the collector read nothing for says nothing either way.
func TestAnAccountOfTheMapSaysItsSignInPG(t *testing.T) {
	srv, root := profilesServer(t)
	srv.exec, _ = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	mux := profilesMux(srv)
	contour := idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"`+root+`"}`), "profile")
	for _, made := range []string{`{"agent":"claude","name":"one"}`, `{"agent":"codex","name":"one"}`, `{"agent":"claude","name":"two"}`} {
		profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", made)
	}
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"signIns":[
		{"profile":"work","agent":"claude","account":"one","signedIn":true,"who":"someone@example.invalid"},
		{"profile":"work","agent":"codex","account":"one","signedIn":false,"who":""},
		{"profile":"acme","agent":"claude","account":"two","signedIn":true,"who":"other@example.invalid"}
	]}`))
	said := map[string]string{}
	for _, a := range contourOf(t, profileGet(t, mux, "/api/profiles"))["accounts"].([]any) {
		account := a.(map[string]any)
		signed, has := account["signedIn"]
		said[account["agent"].(string)+"/"+account["name"].(string)] = fmt.Sprintf("%v %v %v", has, signed, account["who"])
	}
	for name, want := range map[string]string{
		"claude/one": "true true someone@example.invalid",
		"codex/one":  "true false <nil>",
		"claude/two": "false <nil> <nil>",
	} {
		if said[name] != want {
			t.Errorf("account %s says %q of its sign-in, want %q", name, said[name], want)
		}
	}
}

// The models of codex of a contour bound to an account of codex are asked of
// that account, by its name; a contour bound to none names none.
func TestTheModelsOfCodexAreAskedOfTheBoundAccountPG(t *testing.T) {
	srv, root := profilesServer(t)
	var fake *fakeExec
	srv.exec, fake = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	mux := profilesMux(srv)
	contour := idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"`+root+`"}`), "profile")
	account := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", `{"agent":"codex","name":"cx"}`), "account")
	models := func() action.Request {
		t.Helper()
		w := httptest.NewRecorder()
		srv.apiCodexModels(w, httptest.NewRequest(http.MethodGet, "/api/codex/models?contour=work", nil))
		for {
			select {
			case req := <-fake.got:
				if req.Ask == action.AskCodexModels {
					return req
				}
			default:
				t.Fatalf("the models of codex were not asked: %d %s", w.Code, w.Body.String())
			}
		}
	}
	if req := models(); req.Contour != "work" || req.Account != nil {
		t.Errorf("a contour bound to no account asked %+v", req)
	}
	profilePut(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/bindings/codex", fmt.Sprintf(`{"account":%d}`, account))
	if req := models(); req.Contour != "work" || req.Account == nil ||
		*req.Account != (action.AccountRef{Contour: "work", Agent: "codex", Name: "cx"}) {
		t.Errorf("a contour bound to cx asked %+v", req)
	}
}

// The key a contour's pushes are quieted by is its configuration directory,
// as it stands, and for a contour with none its id: never empty, and the
// same whatever the contour is called. A session on an account of a contour
// carries its contour's key, and the choice of pushes offers the key.
func TestAContourWithNoDirectoryHasAKeyToQuiet(t *testing.T) {
	work := store.Profile{ID: 7, Name: "work", ConfigDir: "/home/u/.claude-work/"}
	lab := store.Profile{ID: 9, Name: "lab"}
	if got := quietKey(work); got != "/home/u/.claude-work/" {
		t.Errorf("the key of a contour with its directory became %q", got)
	}
	renamed := lab
	renamed.Name = "office"
	if got := quietKey(lab); got == "" || got != quietKey(renamed) || got != "contour:9" {
		t.Errorf("the key of a contour with no directory is %q, renamed %q", got, quietKey(renamed))
	}
	places := &mapPlaces{list: []store.Profile{work, lab}}
	if key := places.contourKey("/home/u/.aacpanel/contours/lab/claude/accounts/one"); key != "contour:9" {
		t.Errorf("a session on an account of lab is quieted by %q", key)
	}
	prefs := notify.Prefs{Limits: []string{"contour:9"}, Sessions: []string{"contour:9"}}
	limit := notify.Message{Kind: notify.KindLimit, Source: notify.Source{Contour: "contour:9"}}
	done := notify.Message{Kind: notify.KindDone, Source: notify.Source{Contour: "contour:9", Place: "/srv/proj/site"}}
	if prefs.Allows(limit) || prefs.Allows(done) {
		t.Error("a contour with no directory quieted still pushes")
	}
}

// The choice of pushes names every contour by the key its pushes carry: the
// directory of a contour with one, byte for byte.
func TestTheChoiceOfPushesNamesAContourByItsKeyPG(t *testing.T) {
	srv, root := profilesServer(t)
	mux := profilesMux(srv)
	dir := root
	work := idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"`+dir+`"}`), "profile")
	_, got := pushCall(t, srv.apiPushPrefs, http.MethodGet, "")
	list, _ := got["sources"].(map[string]any)["contours"].([]any)
	byName := map[string]map[string]any{}
	for _, c := range list {
		row := c.(map[string]any)
		byName[row["name"].(string)] = row
	}
	if row := byName["work"]; row == nil || row["key"] != dir || row["configDir"] != dir {
		t.Errorf("contour work %d is offered as %v", work, row)
	}
}
