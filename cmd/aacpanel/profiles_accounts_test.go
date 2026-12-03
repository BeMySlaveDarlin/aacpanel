package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
)

const homeOnHost = "/home/u/.aacpanel/contours/work/claude/accounts/one"

// accountMux is the map's routes with an executor that answers every request
// with resp, and a working contour with a group and a project in it.
func accountMux(t *testing.T, resp action.Response) (mux *http.ServeMux, fake *fakeExec, contour, group, project int) {
	t.Helper()
	srv, root := profilesServer(t)
	srv.exec, fake = startFakeExec(t, resp)
	mux = profilesMux(srv)
	contour = idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"`+root+`"}`), "profile")
	group = idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/groups", `{"name":"Services"}`), "group")
	project = idOf(t, profilePost(t, mux, "/api/groups/"+strconv.Itoa(group)+"/projects",
		`{"name":"aacpanel","path":"`+root+`/aacpanel"}`), "project")
	return mux, fake, contour, group, project
}

// asked is the next request of the kind the executor was asked.
func asked(t *testing.T, fake *fakeExec, kind action.Kind) action.Request {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case req := <-fake.got:
			if req.Kind == kind {
				return req
			}
		case <-deadline:
			t.Fatalf("the executor was never asked %s", kind)
		}
	}
}

func notAsked(t *testing.T, fake *fakeExec, kind action.Kind) {
	t.Helper()
	for {
		select {
		case req := <-fake.got:
			if req.Kind == kind {
				t.Errorf("the executor was asked %s %+v", kind, req)
			}
		default:
			return
		}
	}
}

func contourOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	return treeOf(t, body)[0].(map[string]any)
}

// The routes of the accounts: an account is made with its home, which the
// executor makes from the names alone; it changes its pool and place but not
// its name; it is bound and unbound on the contour, the group and the
// project; and deleting it leaves its home on the host and names it.
func TestAccountRoutesPG(t *testing.T) {
	mux, fake, contour, group, project := accountMux(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})

	made := profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", `{"agent":"claude","name":"one","pool":"office"}`)
	account := idOf(t, made, "account")
	if req := asked(t, fake, action.AccountMake); req.Target != "one" || req.Account == nil ||
		*req.Account != (action.AccountRef{Contour: "work", Agent: "claude"}) {
		t.Errorf("the executor was asked to make %+v", req)
	}
	if dir := made["home"].(map[string]any)["dir"]; dir != homeOnHost {
		t.Errorf("the answer names the home %v", dir)
	}
	accounts := contourOf(t, made)["accounts"].([]any)
	if len(accounts) != 1 || accounts[0].(map[string]any)["pool"] != "office" {
		t.Errorf("the map holds the accounts %v", accounts)
	}

	path := "/api/accounts/" + strconv.Itoa(account)
	if got := profilePatch(t, mux, path, `{"pool":"lab","sort":3}`)["account"].(map[string]any); got["pool"] != "lab" || got["sort"] != float64(3) {
		t.Errorf("the account became %v", got)
	}
	if code, body := profileCode(t, mux, http.MethodPatch, path, `{"name":"uno"}`); code != http.StatusBadRequest || !strings.Contains(body, "not changed") {
		t.Errorf("a rename gave %d %s", code, body)
	}

	bind := fmt.Sprintf(`{"account":%d}`, account)
	for _, at := range []string{"/api/profiles/" + strconv.Itoa(contour), "/api/groups/" + strconv.Itoa(group), "/api/projects/" + strconv.Itoa(project)} {
		profilePut(t, mux, at+"/bindings/claude", bind)
	}
	tree := contourOf(t, profileGet(t, mux, "/api/profiles"))
	g := tree["groups"].([]any)[0].(map[string]any)
	p := g["projects"].([]any)[0].(map[string]any)
	for name, bindings := range map[string]any{"contour": tree["bindings"], "group": g["bindings"], "project": p["bindings"]} {
		if bindings.(map[string]any)["claude"] != float64(account) {
			t.Errorf("the %s reads bindings %v", name, bindings)
		}
	}
	if code, body := profileCode(t, mux, http.MethodPut, "/api/projects/"+strconv.Itoa(project)+"/bindings/codex", bind); code != http.StatusBadRequest {
		t.Errorf("binding codex to an account of claude gave %d %s", code, body)
	}
	if code, _ := profileCode(t, mux, http.MethodDelete, "/api/projects/"+strconv.Itoa(project)+"/bindings/claude", ""); code != http.StatusOK {
		t.Errorf("unbinding the project gave %d", code)
	}
	p = contourOf(t, profileGet(t, mux, "/api/profiles"))["groups"].([]any)[0].(map[string]any)["projects"].([]any)[0].(map[string]any)
	if len(p["bindings"].(map[string]any)) != 0 {
		t.Errorf("the unbound project reads %v", p["bindings"])
	}

	code, body := profileCode(t, mux, http.MethodDelete, path, "")
	if code != http.StatusOK || !strings.Contains(body, homeOnHost) {
		t.Fatalf("deleting the account gave %d %s, which does not name its home", code, body)
	}
	if req := asked(t, fake, action.AccountDrop); req.Target != "one" {
		t.Errorf("the executor was asked to look at %+v", req)
	}
	notAsked(t, fake, action.AccountMake)
	tree = contourOf(t, profileGet(t, mux, "/api/profiles"))
	if len(tree["accounts"].([]any)) != 0 || len(tree["bindings"].(map[string]any)) != 0 {
		t.Errorf("the deleted account stays in the map: %v %v", tree["accounts"], tree["bindings"])
	}
	if code, _ := profileCode(t, mux, http.MethodDelete, path, ""); code != http.StatusNotFound {
		t.Errorf("deleting it again gave %d", code)
	}
}

// An account is not bound at a contour whose home of the agent the host keeps
// as its own, by the contour, a group or a project of it: the answer names the
// home and the command that moves it in. The old place of a moved home the
// host lists still, a home of codex in the panel's root and a contour the host
// lists no home of take the binding.
func TestABindingWaitsForTheMoveOfTheHomePG(t *testing.T) {
	srv, root := profilesServer(t)
	srv.exec, _ = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	mux := profilesMux(srv)
	contour := idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"`+root+`"}`), "profile")
	group := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/groups", `{"name":"Services"}`), "group")
	project := idOf(t, profilePost(t, mux, "/api/groups/"+strconv.Itoa(group)+"/projects",
		`{"name":"aacpanel","path":"`+root+`/aacpanel"}`), "project")
	account := map[string]int{}
	for agent, name := range map[string]string{"claude": "one", "codex": "cx"} {
		account[agent] = idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts",
			`{"agent":"`+agent+`","name":"`+name+`"}`), "account")
	}
	hostSays := func(profiles string) {
		srv.host = host.NewReader(snapshotWith(t, `{"at":1,"profiles":[`+profiles+`]}`))
	}
	levels := []string{"/api/profiles/" + strconv.Itoa(contour), "/api/groups/" + strconv.Itoa(group), "/api/projects/" + strconv.Itoa(project)}
	bind := func(agent string) (codes []int, said []string) {
		for _, at := range levels {
			code, body := profileCode(t, mux, http.MethodPut, at+"/bindings/"+agent, fmt.Sprintf(`{"account":%d}`, account[agent]))
			codes, said = append(codes, code), append(said, body)
		}
		return codes, said
	}

	hostSays(`{"name":"claude-work","configDir":"` + root + `","codexHome":"/home/u/.codex-work"}`)
	for agent, home := range map[string]string{"claude": root, "codex": "/home/u/.codex-work"} {
		codes, said := bind(agent)
		for i, code := range codes {
			if code != http.StatusConflict || !strings.Contains(said[i], "./install.sh contour apply "+home) {
				t.Errorf("%s of %s with its home the host's own gave %d %s", agent, levels[i], code, said[i])
			}
		}
	}

	for _, profiles := range []string{
		`{"name":"claude-work","configDir":"` + root + `","moved":true,"codexHome":"/home/u/.aacpanel/contours/work/codex/accounts/cx"}`,
		`{"name":"personal","configDir":"/home/u/.claude"}`,
	} {
		hostSays(profiles)
		for _, agent := range []string{"claude", "codex"} {
			if codes, said := bind(agent); !slices.Equal(codes, []int{http.StatusOK, http.StatusOK, http.StatusOK}) {
				t.Errorf("%s with the host saying %s gave %v %v", agent, profiles, codes, said)
			}
		}
	}
}

// A contour whose claude home moved into the panel's root and left host.env
// has no row in the snapshot, while the host lists its codex home still,
// standing alone under the name of the directory or the one the installer
// gives the contour: an account of codex is not bound at the contour, a group
// or a project of it until that home moves too. A lone home of that name in
// the panel's root, and a claude contour of that name with a directory of its
// own, take the binding.
func TestABindingOfCodexWaitsForItsHomeAfterClaudeMovedPG(t *testing.T) {
	srv, root := profilesServer(t)
	srv.exec, _ = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	mux := profilesMux(srv)
	contour := idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"/home/u/.claude-work"}`), "profile")
	group := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/groups", `{"name":"Services"}`), "group")
	project := idOf(t, profilePost(t, mux, "/api/groups/"+strconv.Itoa(group)+"/projects",
		`{"name":"aacpanel","path":"`+root+`/aacpanel"}`), "project")
	account := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts",
		`{"agent":"codex","name":"cx"}`), "account")
	levels := []string{"/api/profiles/" + strconv.Itoa(contour), "/api/groups/" + strconv.Itoa(group), "/api/projects/" + strconv.Itoa(project)}
	personal := `{"name":"personal","configDir":"/home/u/.claude","codexHome":"/home/u/.codex"},`
	for profiles, kept := range map[string]string{
		`{"name":"claude-work","codexHome":"/home/u/.codex-profiles/claude-work"}`:                      "/home/u/.codex-profiles/claude-work",
		`{"name":"work","codexHome":"/home/u/.codex-profiles/work"}`:                                    "/home/u/.codex-profiles/work",
		`{"name":"work","codexHome":"/home/u/.aacpanel/contours/work/codex/accounts/cx"}`:               "",
		`{"name":"claude-work","configDir":"/home/u/.claude-other","codexHome":"/home/u/.codex-other"}`: "",
	} {
		srv.host = host.NewReader(snapshotWith(t, `{"at":1,"profiles":[`+personal+profiles+`]}`))
		for _, at := range levels {
			code, body := profileCode(t, mux, http.MethodPut, at+"/bindings/codex", fmt.Sprintf(`{"account":%d}`, account))
			refused := code == http.StatusConflict && strings.Contains(body, "./install.sh contour apply "+kept)
			if kept != "" && !refused || kept == "" && code != http.StatusOK {
				t.Errorf("codex at %s with the host saying %s gave %d %s", at, profiles, code, body)
			}
		}
	}
}

// A contour with no directory of its own keeps no claude home, whatever the
// host's contour of its name holds: its claude account is bound.
func TestAContourWithoutADirectoryKeepsNoClaudeHomePG(t *testing.T) {
	srv, _ := profilesServer(t)
	srv.exec, _ = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	mux := profilesMux(srv)
	contour := idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":""}`), "profile")
	account := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", `{"agent":"claude","name":"one"}`), "account")
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"profiles":[{"name":"work","configDir":"/home/u/.claude-work"}]}`))
	if code, body := profileCode(t, mux, http.MethodPut, "/api/profiles/"+strconv.Itoa(contour)+"/bindings/claude",
		fmt.Sprintf(`{"account":%d}`, account)); code != http.StatusOK {
		t.Errorf("the claude account of a contour without a directory was refused: %d %s", code, body)
	}
}

// A host whose panel has no root of its own refuses the home, and the account
// does not stay in the map: the answer says what to run.
func TestAnAccountNeedsThePanelRootPG(t *testing.T) {
	mux, fake, contour, _, _ := accountMux(t, action.Response{OK: true})
	fake.resp = action.Failed("", action.ErrNoLayout, 0)

	code, body := profileCode(t, mux, http.MethodPost, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", `{"agent":"claude","name":"one"}`)
	if code != http.StatusConflict || !strings.Contains(body, "./install.sh migrate") {
		t.Errorf("an account on a host without the root gave %d %s", code, body)
	}
	if accounts := contourOf(t, profileGet(t, mux, "/api/profiles"))["accounts"].([]any); len(accounts) != 0 {
		t.Errorf("the refused account stays in the map: %v", accounts)
	}
}

// An account the executor cannot say the home of is deleted all the same,
// and the answer says why it names no home.
func TestAnAccountGoesWithoutTheExecutorPG(t *testing.T) {
	mux, fake, contour, _, _ := accountMux(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	account := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", `{"agent":"codex","name":"one"}`), "account")
	fake.failures = map[action.Kind]string{action.AccountDrop: "the executor is restarting"}

	code, body := profileCode(t, mux, http.MethodDelete, "/api/accounts/"+strconv.Itoa(account), "")
	if code != http.StatusOK || !strings.Contains(body, "homeError") || !strings.Contains(body, "restarting") {
		t.Errorf("deleting without the executor gave %d %s", code, body)
	}
}

// A home the executor does not let go — a codex daemon on it holds threads —
// keeps its account on the map, and the refusal names the threads.
func TestAnAccountWhoseHomeIsAtWorkStaysPG(t *testing.T) {
	mux, fake, contour, _, _ := accountMux(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	account := idOf(t, profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", `{"agent":"codex","name":"one"}`), "account")
	fake.failures = map[action.Kind]string{action.AccountDrop: "the home of the account is at work: the codex daemon of " +
		homeOnHost + " holds the threads 3f2a9c01: close them first"}
	fake.codes = map[action.Kind]string{action.AccountDrop: action.HomeBusy}

	code, body := profileCode(t, mux, http.MethodDelete, "/api/accounts/"+strconv.Itoa(account), "")
	if code != http.StatusConflict || !strings.Contains(body, "3f2a9c01") {
		t.Errorf("deleting an account whose home is at work gave %d %s", code, body)
	}
	if accounts := contourOf(t, profileGet(t, mux, "/api/profiles"))["accounts"].([]any); len(accounts) != 1 {
		t.Errorf("the account whose home is at work left the map: %v", accounts)
	}
}

// The homes of accounts go with the map: no press of a screen makes, reads,
// guards or signs in one past it.
func TestAccountHomesAreNoBrowserAction(t *testing.T) {
	srv := &Server{}
	for _, kind := range []action.Kind{action.AccountMake, action.AccountDrop, action.AccountGuard, action.AccountLogin} {
		w := httptest.NewRecorder()
		srv.runAction(w, httptest.NewRequest(http.MethodPost, "/api/actions",
			strings.NewReader(`{"kind":"`+string(kind)+`","target":"one"}`)), false)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s from a screen gave %d %s", kind, w.Code, w.Body.String())
		}
	}
}

// An account of the map carries its row of the limits, found by the contour,
// the agent and the account as the collector names its home; an account the
// collector read nothing for has none, and neither the map nor the snapshot
// of the host carries the address of a home.
func TestAnAccountOfTheMapCarriesItsLimitsPG(t *testing.T) {
	srv, root := profilesServer(t)
	srv.exec, _ = startFakeExec(t, action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}})
	mux := profilesMux(srv)
	contour := idOf(t, profilePost(t, mux, "/api/profiles", `{"name":"work","configDir":"`+root+`"}`), "profile")
	for _, made := range []string{`{"agent":"claude","name":"one"}`, `{"agent":"codex","name":"one"}`, `{"agent":"claude","name":"two"}`} {
		profilePost(t, mux, "/api/profiles/"+strconv.Itoa(contour)+"/accounts", made)
	}
	codexHome := "/home/u/.aacpanel/contours/work/codex/accounts/one"
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"limits":{"contours":[],"accounts":[
		{"profile":"work","agent":"claude","account":"one","configDir":"`+homeOnHost+`","at":5,"fiveHour":{"pct":61,"resetsAt":9}},
		{"profile":"work","agent":"codex","account":"one","configDir":"`+codexHome+`","codexHome":"`+codexHome+`","windows":[{"pct":44,"windowMins":10080}]},
		{"profile":"acme","agent":"claude","account":"two","configDir":"/home/u/.aacpanel/contours/acme/claude/accounts/two","fiveHour":{"pct":3}}
	]}}`))

	limits := map[string]any{}
	for _, a := range contourOf(t, profileGet(t, mux, "/api/profiles"))["accounts"].([]any) {
		account := a.(map[string]any)
		limits[account["agent"].(string)+"/"+account["name"].(string)] = account["limits"]
	}
	claude, _ := limits["claude/one"].(map[string]any)
	if claude == nil || claude["fiveHour"].(map[string]any)["pct"] != float64(61) || claude["at"] != float64(5) {
		t.Errorf("claude's account one carries %v", limits["claude/one"])
	}
	codex, _ := limits["codex/one"].(map[string]any)
	if windows, _ := codex["windows"].([]any); len(windows) != 1 || windows[0].(map[string]any)["pct"] != float64(44) {
		t.Errorf("codex's account one carries %v: the limits of claude's account of its name, or none", limits["codex/one"])
	}
	if got, has := limits["claude/two"]; !has || got != nil {
		t.Errorf("an account the collector read nothing for carries %v — the limits of another contour's of its name", got)
	}

	rows, _ := hostLimits(t, srv)["accounts"].([]any)
	if len(rows) != 3 || rows[0].(map[string]any)["contour"] != float64(contour) {
		t.Errorf("the rows of the accounts in the snapshot are %v, the first of contour %d", rows, contour)
	}
	if body := hostBody(t, srv) + fmt.Sprint(limits); strings.Contains(body, "/home/u/.aacpanel") {
		t.Errorf("the address of a home on the host reaches the screens: %s", body)
	}
}
