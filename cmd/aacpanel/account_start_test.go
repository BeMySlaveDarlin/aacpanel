package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/chat"
	"aacpanel/internal/store"
)

// pickedScene is the bound scene with a second claude account, two, and a
// codex account, cx, in contour work, and a contour of its own, far, with a
// claude account of the same kind elsewhere.
type pickedScene struct {
	boundScene
	two store.Account
}

var accountTwo = action.AccountRef{Contour: "work", Agent: "claude", Name: "two"}

func newPickedScene(t *testing.T) pickedScene {
	t.Helper()
	sc := pickedScene{boundScene: newBoundScene(t)}
	ctx := t.Context()
	claude, codex, two, cx := "claude", "codex", "two", "cx"
	var err error
	if sc.two, _, err = sc.srv.db.CreateAccount(ctx, sc.contour, store.AccountEdit{Agent: &claude, Name: &two}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = sc.srv.db.CreateAccount(ctx, sc.contour, store.AccountEdit{Agent: &codex, Name: &cx}); err != nil {
		t.Fatal(err)
	}
	far, farDir, lone := "far", filepath.Join(t.TempDir(), ".claude-far"), "lone"
	other, err := sc.srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &far, ConfigDir: &farDir})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = sc.srv.db.CreateAccount(ctx, other.ID, store.AccountEdit{Agent: &claude, Name: &lone}); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.UpdateProfile(ctx, sc.contour, store.ProfileEdit{LaunchSet: map[string]any{
		"restartIntent": "Carry on",
	}}); err != nil {
		t.Fatal(err)
	}
	sc.srv.chat = chat.New(startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: boundConversation, CWD: sc.dir, Name: "aacpanel"}}}}).path)
	return sc
}

func (sc pickedScene) open(t *testing.T, params string) *httptest.ResponseRecorder {
	t.Helper()
	return post(t, sc.srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(sc.project)+params+`}}`)
}

// journaled is the params of the newest line of the journal.
func journaled(t *testing.T, srv *Server) map[string]any {
	t.Helper()
	list, err := srv.db.Actions(t.Context(), store.ActionsReq{Limit: 1})
	if err != nil || len(list) == 0 {
		t.Fatalf("the journal holds nothing: %v", err)
	}
	return list[0].Params
}

func on(p *action.Project, a action.AccountRef) bool {
	return p != nil && p.Account != nil && *p.Account == a && p.ConfigDir == "" && p.Contour == ""
}

// A new session opened on an account of its contour other than the bound one
// starts there, by the account's names, the journal names the account, and
// every start the panel makes of the session under its name after — a
// restart, a move between the stream and tmux, the reopening of a restart
// cycle, a revive after a reboot and a wake — starts it there again.
func TestAnOpenOnAnAccountStartsThereAndKeepsItPG(t *testing.T) {
	sc := newPickedScene(t)
	ctx := t.Context()
	if w := sc.open(t, `,"account":"two"`); w.Code != http.StatusOK {
		t.Fatalf("open on two: %d %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionOpen); !on(got.Project, accountTwo) {
		t.Errorf("the open went as %+v, meant on account two", got.Project)
	}
	if journal := journaled(t, sc.srv); journal["account"] != "two" {
		t.Errorf("the journal of the open holds %v: it does not name the account the session started on", journal)
	}

	way, err := sc.srv.restartPlan(ctx, "aacpanel", nil)
	if err != nil || !on(way.Project, accountTwo) || way.AccountGone != "" {
		t.Errorf("a restart goes as %+v (%q), %v", way.Project, way.AccountGone, err)
	}
	if w := post(t, sc.srv, `{"kind":"session.restart","params":{"conversation":"`+boundConversation+`"}}`); w.Code != http.StatusOK {
		t.Fatalf("restart: %d %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionRestart); !on(got.Project, accountTwo) {
		t.Errorf("the restart went as %+v", got.Project)
	}
	if move, err := sc.srv.switchPlan(ctx, "aacpanel"); err != nil || !on(move.Project, accountTwo) {
		t.Errorf("a move to tmux goes as %+v, %v", move.Project, err)
	}
	if want, gone, err := sc.srv.recoveryProject(ctx, store.RestartCycle{CWD: sc.dir, Session: "aacpanel"}); err != nil ||
		!on(want, accountTwo) || gone != "" {
		t.Errorf("the reopening of a restart cycle goes as %+v (%q), %v", want, gone, err)
	}

	// The session is gone from the host for a revive and a wake.
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[]}`)
	if err := sc.srv.automaticAction(ctx, string(action.SessionResume), "aacpanel",
		map[string]any{"session": boundConversation}); err != nil {
		t.Fatalf("revive: %v", err)
	}
	if got := asked(t, sc.fake, action.SessionResume); !on(got.Project, accountTwo) {
		t.Errorf("a revive after a reboot went as %+v", got.Project)
	}

	home := "/home/u/.aacpanel/contours/work/claude/accounts/two"
	wake := httptest.NewRequest(http.MethodPost, "/api/actions",
		strings.NewReader(`{"kind":"session.resume","target":"aacpanel","params":{"session":"`+boundConversation+`"}}`))
	ctxWake := context.WithValue(wake.Context(), sleepResumeKey{},
		store.LivingSession{Conversation: boundConversation, Session: "aacpanel", CWD: sc.dir, Contour: "work", ConfigDir: home})
	wake = wake.WithContext(context.WithValue(ctxWake, automaticActionKey{}, "session wake"))
	woken := httptest.NewRecorder()
	if sc.srv.runAction(woken, wake, true); woken.Code != http.StatusOK {
		t.Fatalf("wake: %d %s", woken.Code, woken.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionResume); !on(got.Project, accountTwo) {
		t.Errorf("a wake went as %+v", got.Project)
	}
}

// An open names an account of the agent that starts, in the contour its
// project is of: any other is refused with the reason and nothing reaches the
// executor, where starting on the binding instead would spend an account
// nobody picked. A codex account goes with codex, a resume takes none, and a
// session outside the map has no accounts to pick from.
func TestAnOpenOnAForeignAccountIsRefusedPG(t *testing.T) {
	sc := newPickedScene(t)
	for _, c := range []struct{ name, params, said string }{
		{"an account the map does not hold", `,"account":"ghost"`, `account "ghost" is not a claude account of contour work`},
		{"an account of another contour", `,"account":"lone"`, `account "lone" is not a claude account of contour work`},
		{"an account of the other agent", `,"account":"cx"`, `account "cx" is not a claude account of contour work`},
		{"claude's account for codex", `,"agent":"codex","account":"two"`, `account "two" is not a codex account of contour work`},
		{"an empty name", `,"account":""`, "account must name an account"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := sc.open(t, c.params)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.said) {
				t.Errorf("went with %d %q, meant 400 with %q", w.Code, w.Body.String(), c.said)
			}
			notAsked(t, sc.fake, action.SessionOpen)
		})
	}
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[]}`)
	w := post(t, sc.srv, `{"kind":"session.resume","target":"aacpanel","params":{"session":"`+boundConversation+
		`","path":"`+sc.dir+`","account":"two"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "for a new session alone") {
		t.Errorf("a resume naming an account went with %d %q", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionResume)
	w = post(t, sc.srv, `{"kind":"session.open","target":"loose","params":{"account":"two"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "only for a session of a project of the map") {
		t.Errorf("an open outside the map naming an account went with %d %q", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionOpen)

	if w := sc.open(t, `,"agent":"codex","account":"cx"`); w.Code != http.StatusOK {
		t.Fatalf("codex on cx: %d %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionOpen); !on(got.Project, action.AccountRef{Contour: "work", Agent: "codex", Name: "cx"}) {
		t.Errorf("codex went as %+v, meant on account cx", got.Project)
	}
}

// A session opened on the account its project is bound to took nothing of its
// own: the journal does not name it, the name keeps no account, and the
// session follows the binding when it moves.
func TestAnOpenOnTheBoundAccountKeepsNothingPG(t *testing.T) {
	sc := newPickedScene(t)
	ctx := t.Context()
	if w := sc.open(t, `,"account":"one"`); w.Code != http.StatusOK {
		t.Fatalf("open on one: %d %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionOpen); !onAccount(got.Project) {
		t.Errorf("the open went as %+v, meant on account one", got.Project)
	}
	if journal := journaled(t, sc.srv); journal["account"] != nil {
		t.Errorf("the journal names account %v the binding gave anyway", journal["account"])
	}
	host, err := sc.srv.db.HostID(ctx, sc.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	if kept, err := sc.srv.db.SessionStartOf(ctx, host, "aacpanel"); err != nil || kept != (store.SessionStart{}) {
		t.Errorf("the name keeps %+v (%v) for a session that took the binding", kept, err)
	}
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.project, "claude", sc.two.ID); err != nil {
		t.Fatal(err)
	}
	if way, err := sc.srv.restartPlan(ctx, "aacpanel", nil); err != nil || !on(way.Project, accountTwo) {
		t.Errorf("a restart after the binding moved goes as %+v, %v", way.Project, err)
	}
}

// The account a session was opened on that the map no longer holds in the
// contour of its project — deleted, or the project gone to another contour —
// is not laid over the binding in silence: the restart starts on the binding,
// and the journal of the restart says why.
func TestAnAccountGoneFromTheMapIsNotKeptInSilencePG(t *testing.T) {
	sc := newPickedScene(t)
	ctx := t.Context()
	if w := sc.open(t, `,"account":"two"`); w.Code != http.StatusOK {
		t.Fatalf("open on two: %d %s", w.Code, w.Body.String())
	}
	asked(t, sc.fake, action.SessionOpen)
	if _, _, err := sc.srv.db.DeleteAccount(ctx, sc.two.ID); err != nil {
		t.Fatal(err)
	}
	if w := post(t, sc.srv, `{"kind":"session.restart","params":{"conversation":"`+boundConversation+`"}}`); w.Code != http.StatusOK {
		t.Fatalf("restart: %d %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionRestart); !onAccount(got.Project) {
		t.Errorf("the restart went as %+v, meant on the binding's account one", got.Project)
	}
	gone, _ := journaled(t, sc.srv)["accountGone"].(string)
	if !strings.Contains(gone, "account two of contour work") || !strings.Contains(gone, "starts on the account the map binds") {
		t.Errorf("the journal of the restart says %q of the account it did not start on", gone)
	}

	host, err := sc.srv.db.HostID(ctx, sc.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	if err := sc.srv.db.KeepSessionStart(ctx, host, "aacpanel", store.SessionStart{AccountContour: "far", Account: "one"}); err != nil {
		t.Fatal(err)
	}
	way, err := sc.srv.restartPlan(ctx, "aacpanel", nil)
	if err != nil || !onAccount(way.Project) || !strings.Contains(way.AccountGone, "account one of contour far") {
		t.Errorf("a start kept on an account of another contour goes as %+v (%q), %v", way.Project, way.AccountGone, err)
	}
}

// The map of the snapshot says of each project the account each agent starts
// on by its bindings — its own, else its group's, else its contour's — which
// the sheet of New takes first among the accounts of the contour.
func TestTheMapSaysTheBoundAccountOfAProjectPG(t *testing.T) {
	sc := newPickedScene(t)
	ctx := t.Context()
	bound := func() map[string]int {
		t.Helper()
		list, err := sc.srv.db.Profiles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, contour := range profileMap(list, "") {
			for _, g := range contour.Groups {
				for _, p := range g.Projects {
					if p.ID == sc.project {
						return p.Bound
					}
				}
			}
		}
		t.Fatal("the project is not on the map of the snapshot")
		return nil
	}
	if got := bound(); len(got) != 1 || got["claude"] != sc.account.ID {
		t.Errorf("the project is bound to %v, meant claude to account one alone", got)
	}
	list, err := sc.srv.db.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var cx int
	for _, p := range list {
		for _, a := range p.Accounts {
			if a.Name == "cx" {
				cx = a.ID
			}
		}
	}
	if _, err := sc.srv.db.Bind(ctx, store.BindGroup, sc.group, "codex", cx); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.Bind(ctx, store.BindContour, sc.contour, "claude", sc.two.ID); err != nil {
		t.Fatal(err)
	}
	if got := bound(); got["claude"] != sc.account.ID || got["codex"] != cx {
		t.Errorf("the project is bound to %v, meant claude to its own one and codex to its group's cx", got)
	}
}

// The map of the snapshot says of a project of a contour with no directory of
// its own why claude cannot start there while no claude account is bound to
// it — the reason the start would be refused with — and nothing once one is
// bound.
func TestTheMapSaysWhyClaudeCannotStartPG(t *testing.T) {
	srv, root := profilesServer(t)
	ctx := t.Context()
	none, dir, name, group, project := "", filepath.Join(root, "aacpanel"), "work", "Services", "aacpanel"
	work, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &name, ConfigDir: &none})
	if err != nil {
		t.Fatal(err)
	}
	g, err := srv.db.CreateGroup(ctx, work.ID, store.GroupEdit{Name: &group})
	if err != nil {
		t.Fatal(err)
	}
	p, err := srv.db.CreateProject(ctx, g.ID, store.ProjectEdit{Name: &project, Path: &dir})
	if err != nil {
		t.Fatal(err)
	}
	off := func() map[string]string {
		t.Helper()
		list, err := srv.db.Profiles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, contour := range profileMap(list, "") {
			for _, g := range contour.Groups {
				for _, pr := range g.Projects {
					out[contour.Profile+"/"+pr.Name] = pr.ClaudeOff
				}
			}
		}
		return out
	}
	const why = "contour work has no configuration directory of its own, and no claude account of it is bound to the project — bind one"
	if got := off()["work/aacpanel"]; got != why {
		t.Errorf("a project of a contour with no directory and no claude account bound says %q", got)
	}
	claude, one := "claude", "one"
	a, _, err := srv.db.CreateAccount(ctx, work.ID, store.AccountEdit{Agent: &claude, Name: &one})
	if err != nil {
		t.Fatal(err)
	}
	if got := off()["work/aacpanel"]; got != why {
		t.Errorf("an account of the contour bound to nothing let claude start: %q", got)
	}
	if _, err := srv.db.Bind(ctx, store.BindProject, p.ID, "claude", a.ID); err != nil {
		t.Fatal(err)
	}
	if got := off()["work/aacpanel"]; got != "" {
		t.Errorf("a project with a claude account bound says %q", got)
	}
}
