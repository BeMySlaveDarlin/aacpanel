package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/chat"
	"aacpanel/internal/notify"
	"aacpanel/internal/store"
)

const boundConversation = "77777777-7777-4777-8777-777777777777"

// boundScene is contour work with project aacpanel whose claude starts on
// account one, bound on the project, a live session of the project in the
// snapshot, and an executor that answers every request.
type boundScene struct {
	srv                *Server
	fake               *fakeExec
	conf, dir          string
	contour, project   int
	group              int
	account            store.Account
	snapshotWithAgents func(agent string)
}

func newBoundScene(t *testing.T) boundScene {
	t.Helper()
	srv, root := profilesServer(t)
	sc := boundScene{srv: srv, conf: filepath.Join(root, "home", ".claude-work"), dir: filepath.Join(root, "aacpanel")}
	sc.snapshotWithAgents = func(agent string) {
		srv.host = hostWith(t, `{"at":1,"sessions":[{"session":"aacpanel","sessionId":"`+boundConversation+
			`","cwd":"`+sc.dir+`","transport":"stream","agent":"`+agent+`"}]}`)
	}
	sc.snapshotWithAgents("")
	name, group, project := "work", "Services", "aacpanel"
	profile, err := srv.db.CreateProfile(t.Context(), store.ProfileEdit{Name: &name, ConfigDir: &sc.conf})
	if err != nil {
		t.Fatal(err)
	}
	g, err := srv.db.CreateGroup(t.Context(), profile.ID, store.GroupEdit{Name: &group})
	if err != nil {
		t.Fatal(err)
	}
	p, err := srv.db.CreateProject(t.Context(), g.ID, store.ProjectEdit{Name: &project, Path: &sc.dir})
	if err != nil {
		t.Fatal(err)
	}
	agent, one := "claude", "one"
	if sc.account, _, err = srv.db.CreateAccount(t.Context(), profile.ID, store.AccountEdit{Agent: &agent, Name: &one}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.Bind(t.Context(), store.BindProject, p.ID, "claude", sc.account.ID); err != nil {
		t.Fatal(err)
	}
	sc.contour, sc.project, sc.group = profile.ID, p.ID, g.ID
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "started"})
	srv.exec, srv.auth, sc.fake = client, &auth.Service{}, fake
	return sc
}

var accountOne = action.AccountRef{Contour: "work", Agent: "claude", Name: "one"}

// onAccount tells whether a session would start on account one alone, with no
// path of the service's.
func onAccount(p *action.Project) bool {
	return p != nil && p.Account != nil && *p.Account == accountOne && p.ConfigDir == ""
}

// Every start of a session of a project picks its home at one point: a
// project whose claude the map binds to an account starts on the account, by
// its names and with no path — new, resume, a restart, a move between tmux
// and the stream, a summary of tasks, the recovery of a restart cycle; a
// codex thread and a project without a binding start on the contour's
// directory as before.
func TestEveryStartOfAProjectPicksItsHomeAtOnePointPG(t *testing.T) {
	sc := newBoundScene(t)
	ctx := t.Context()

	w := post(t, sc.srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(sc.project)+`}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("new: status %d, %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionOpen); !onAccount(got.Project) {
		t.Errorf("new went as %+v", got.Project)
	}
	if want, _, err := sc.srv.resumeProject(ctx, nil, sc.dir, "aacpanel", ""); err != nil || !onAccount(want) {
		t.Errorf("a resume goes as %+v, %v", want, err)
	}
	if want, _, _, err := sc.srv.recordedProject(ctx, sc.project, sc.dir); err != nil || !onAccount(want) {
		t.Errorf("a resume of a conversation recorded in the project goes as %+v, %v", want, err)
	}
	if way, err := sc.srv.restartPlan(ctx, "aacpanel", nil); err != nil || !onAccount(way.Project) {
		t.Errorf("a restart goes as %+v, %v", way.Project, err)
	}
	if way, err := sc.srv.switchPlan(ctx, "aacpanel"); err != nil || !onAccount(way.Project) {
		t.Errorf("a move to tmux goes as %+v, %v", way.Project, err)
	}
	if want, err := sc.srv.summaryProject(ctx, sc.contour); err != nil || !onAccount(want) {
		t.Errorf("a summary of tasks goes as %+v, %v", want, err)
	}
	if want, _, err := sc.srv.recoveryProject(ctx, store.RestartCycle{CWD: sc.dir, Session: "aacpanel"}); err != nil || !onAccount(want) {
		t.Errorf("the recovery of a restart cycle goes as %+v, %v", want, err)
	}

	onContour := func(p *action.Project) bool { return p != nil && p.Account == nil && p.ConfigDir == sc.conf }
	w = post(t, sc.srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(sc.project)+`,"agent":"codex"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("new codex: status %d, %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionOpen); !onContour(got.Project) {
		t.Errorf("a codex of the project went as %+v", got.Project)
	}
	sc.snapshotWithAgents("codex")
	if way, err := sc.srv.restartPlan(ctx, "aacpanel", nil); err != nil || !onContour(way.Project) {
		t.Errorf("a restart of a codex thread goes as %+v, %v", way.Project, err)
	}

	if err := sc.srv.db.Unbind(ctx, store.BindProject, sc.project, "claude"); err != nil {
		t.Fatal(err)
	}
	if want, _, err := sc.srv.resumeProject(ctx, nil, sc.dir, "aacpanel", ""); err != nil || !onContour(want) {
		t.Errorf("a project with no binding goes as %+v, %v", want, err)
	}
}

// A codex thread of a project starts on the account of codex the map binds
// in the project — its own binding, its group's or its contour's — by the
// account's names and with no path, and without one on the contour's
// directory as before. A thread of the project resumed from the archive in
// its contour goes on in the daemon of that account, one of another contour
// in its own; a codex thread is restarted in the daemon that holds it, with
// no account picked. A conversation of claude resumed in a project whose
// agent is codex goes on on claude's account, not codex's.
func TestACodexProjectStartsOnItsAccountPG(t *testing.T) {
	sc := newBoundScene(t)
	ctx := t.Context()
	agent, cx := "codex", "cx"
	account, _, err := sc.srv.db.CreateAccount(ctx, sc.contour, store.AccountEdit{Agent: &agent, Name: &cx})
	if err != nil {
		t.Fatal(err)
	}
	onCx := func(p *action.Project) bool {
		return p != nil && p.Account != nil && *p.Account == (action.AccountRef{Contour: "work", Agent: "codex", Name: "cx"}) &&
			p.ConfigDir == ""
	}
	onContour := func(p *action.Project) bool { return p != nil && p.Account == nil && p.ConfigDir == sc.conf }
	open := func() *action.Project {
		t.Helper()
		w := post(t, sc.srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(sc.project)+`,"agent":"codex"}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("new codex: status %d, %s", w.Code, w.Body.String())
		}
		return asked(t, sc.fake, action.SessionOpen).Project
	}
	for _, level := range []struct {
		kind string
		id   int
	}{{store.BindContour, sc.contour}, {store.BindGroup, sc.group}, {store.BindProject, sc.project}} {
		if _, err := sc.srv.db.Bind(ctx, level.kind, level.id, agent, account.ID); err != nil {
			t.Fatal(err)
		}
		if got := open(); !onCx(got) {
			t.Errorf("a codex of a project bound on its %s went as %+v", level.kind, got)
		}
		if err := sc.srv.db.Unbind(ctx, level.kind, level.id, agent); err != nil {
			t.Fatal(err)
		}
	}
	if got := open(); !onContour(got) {
		t.Errorf("a codex of a project bound to no codex account went as %+v", got)
	}

	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.project, agent, account.ID); err != nil {
		t.Fatal(err)
	}
	const thread, conversation = "019a2000-0000-7000-8000-00000000a1b2", "88888888-8888-4888-8888-888888888888"
	archive := startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: thread, Agent: "codex", CWD: sc.dir, Name: "aacpanel"},
		{SessionID: conversation, CWD: sc.dir, Name: "aacpanel"},
	}}})
	sc.srv.chat = chat.New(archive.path)
	resume := func(contour string) action.Request {
		t.Helper()
		w := post(t, sc.srv, `{"kind":"session.resume","target":"aacpanel","params":{"agent":"codex","contour":"`+
			contour+`","session":"`+thread+`"}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("resume of codex: status %d, %s", w.Code, w.Body.String())
		}
		return asked(t, sc.fake, action.SessionResume)
	}
	if got := resume("work"); got.Account == nil || *got.Account != (action.AccountRef{Contour: "work", Agent: "codex", Name: "cx"}) {
		t.Errorf("a thread of the project resumed as %+v", got.Account)
	}
	if got := resume("acme"); got.Account != nil {
		t.Errorf("a thread of another contour resumed on %+v", got.Account)
	}

	sc.snapshotWithAgents("codex")
	if way, err := sc.srv.restartPlan(ctx, "aacpanel", nil); err != nil || !onContour(way.Project) {
		t.Errorf("a restart of a codex thread goes as %+v, %v", way.Project, err)
	}

	if _, err := sc.srv.db.UpdateProject(ctx, sc.project, store.ProjectEdit{LaunchSet: map[string]any{"agent": "codex"}}); err != nil {
		t.Fatal(err)
	}
	if want, _, err := sc.srv.resumeProject(ctx, nil, sc.dir, "aacpanel", ""); err != nil || !onCx(want) {
		t.Fatalf("the scene's project does not start codex on its account: %+v, %v", want, err)
	}
	w := post(t, sc.srv, `{"kind":"session.resume","target":"aacpanel","params":{"session":"`+conversation+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("resume of claude: status %d, %s", w.Code, w.Body.String())
	}
	if got := asked(t, sc.fake, action.SessionResume); !onAccount(got.Project) || action.LaunchAgent(got.Project.Launch) != "claude" {
		t.Errorf("a conversation of claude in a codex project went as %+v", got.Project)
	}
	if way, err := sc.srv.switchPlan(ctx, "aacpanel"); err != nil || !onAccount(way.Project) {
		t.Errorf("a move of a claude session of a codex project goes as %+v, %v", way.Project, err)
	}
}

// A conversation put to sleep wakes on the home it ran on, by the names of
// its account, and else on the directory it ran with; a session of the
// contour is kept under the home of the account it runs on.
func TestASleepingConversationWakesOnTheHomeItRanOn(t *testing.T) {
	home := "/home/u/.aacpanel/contours/work/claude/accounts/one"
	work := store.Profile{Name: "work", ConfigDir: "/home/u/.claude-work"}
	want := &action.Project{ConfigDir: work.ConfigDir}
	if wokenOn(want, home, work); !onAccount(want) {
		t.Errorf("a conversation of an account wakes as %+v", want)
	}
	want = &action.Project{ConfigDir: work.ConfigDir}
	if wokenOn(want, work.ConfigDir+"/", work); want.Account != nil || want.ConfigDir != work.ConfigDir+"/" {
		t.Errorf("a conversation of a contour wakes as %+v", want)
	}
	if got := keptOn(home, work); got != home {
		t.Errorf("a session on an account of work is kept under %q", got)
	}
	if got := keptOn("/home/u/.aacpanel/contours/acme/claude/accounts/one", work); got != work.ConfigDir {
		t.Errorf("a session on an account of another contour is kept under %q", got)
	}
	if !ofContour(work, home+"/") || ofContour(work, "/home/u/.aacpanel/contours/acme/claude/accounts/one") {
		t.Error("a session on an account is not told by its contour")
	}
}

// A conversation put to sleep before its contour's home moved into the
// panel's root was kept under the contour's directory, now a link to the home
// of an account. It wakes on the account the contour's claude is bound to, as
// a start does, and not on the link, outside the binding; a conversation of
// another directory wakes on its own still. The map names the contour Office,
// the host's registry office.
func TestAConversationAsleepBeforeTheMoveWakesOnItsAccount(t *testing.T) {
	office := store.Profile{Name: "Office", ConfigDir: "/home/u/.claude-office"}
	bound := action.AccountRef{Contour: "Office", Agent: "claude", Name: "office"}
	keep := keptOn(office.ConfigDir, office)
	want := &action.Project{Account: &bound}
	if wokenOn(want, keep, office); want.Account == nil || *want.Account != bound || want.ConfigDir != "" {
		t.Errorf("a conversation asleep on the old place of Office wakes as %+v", want)
	}
	want = &action.Project{Account: &bound}
	if wokenOn(want, "/home/u/.claude", office); want.Account != nil || want.ConfigDir != "/home/u/.claude" {
		t.Errorf("a conversation asleep on another directory wakes as %+v", want)
	}
	want = &action.Project{ConfigDir: office.ConfigDir}
	if wokenOn(want, keep, office); want.Account != nil || want.ConfigDir != office.ConfigDir {
		t.Errorf("a conversation of a contour bound to no account wakes as %+v", want)
	}
}

// A wake of a conversation kept under the contour's directory goes to the
// executor on the account the project's claude is bound to, and on the
// directory once the binding is gone.
func TestAWakeFromTheContoursDirectoryGoesOnItsBoundAccountPG(t *testing.T) {
	sc := newBoundScene(t)
	const conversation = "88888888-8888-4888-8888-888888888888"
	sc.srv.chat = chat.New(startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: conversation, CWD: sc.dir, Name: "aacpanel"}}}}).path)
	wake := func() *action.Project {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/actions",
			strings.NewReader(`{"kind":"session.resume","target":"aacpanel","params":{"session":"`+conversation+`"}}`))
		r = r.WithContext(context.WithValue(r.Context(), sleepResumeKey{},
			store.LivingSession{Conversation: conversation, Session: "aacpanel", CWD: sc.dir, Contour: "work", ConfigDir: sc.conf}))
		w := httptest.NewRecorder()
		if sc.srv.runAction(w, r, true); w.Code != http.StatusOK {
			t.Fatalf("wake: status %d, %s", w.Code, w.Body.String())
		}
		return asked(t, sc.fake, action.SessionResume).Project
	}
	if got := wake(); !onAccount(got) {
		t.Errorf("a wake from the directory of a contour bound to account one went as %+v", got)
	}
	if err := sc.srv.db.Unbind(t.Context(), store.BindProject, sc.project, "claude"); err != nil {
		t.Fatal(err)
	}
	if got := wake(); got == nil || got.Account != nil || got.ConfigDir != sc.conf {
		t.Errorf("a wake from the directory of a contour bound to no account went as %+v", got)
	}
}

// guardsJournaled are the lines the guard of the homes left in the journal.
func guardsJournaled(t *testing.T, srv *Server) []store.Action {
	t.Helper()
	rows, err := srv.db.Actions(t.Context(), store.ActionsReq{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Action
	for _, row := range rows {
		if row.Kind == string(action.AccountGuard) {
			out = append(out, row)
		}
	}
	return out
}

// The service has the home of every account of the map guarded: a home that
// drifted apart is a line of the journal naming what came back and where a
// copy is kept, and a push of its own kind; a home in line is nothing; a home
// that is not there is a line and no push, once until it is back and once
// more after a start of the service; a kind the person turned off does not
// push.
func TestTheServiceGuardsTheHomesOfTheAccountsPG(t *testing.T) {
	sc := newBoundScene(t)
	srv, fake := sc.srv, sc.fake
	queue := &pushStore{taken: make(chan time.Time, 16)}
	srv.push = notify.New(queue, "")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); srv.push.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	guard := func(home action.AccountHome) {
		t.Helper()
		home.Dir = homeOnHost
		fake.resp = action.Response{OK: true, Account: &home}
		srv.guardHomes(t.Context(), "")
		req := asked(t, fake, action.AccountGuard)
		if req.Target != "one" || req.Account == nil || *req.Account != (action.AccountRef{Contour: "work", Agent: "claude"}) {
			t.Errorf("the executor was asked to guard %+v", req)
		}
		notAsked(t, fake, action.AccountGuard)
	}

	guard(action.AccountHome{Linked: []string{"plugins"}})
	if got := guardsJournaled(t, srv); len(got) != 0 {
		t.Errorf("a home in line was journaled: %+v", got)
	}
	nothingTaken(t, queue, 100*time.Millisecond, "for a home in line")

	kept := "/home/u/.aacpanel/contours/work/claude/detached/one"
	guard(action.AccountHome{Returned: []string{"settings.json"}, Detached: []string{"settings.json"}, Kept: kept})
	got := guardsJournaled(t, srv)
	if len(got) != 1 || got[0].Target != "one" || got[0].Result != store.ActionOK || got[0].Params["kept"] != kept ||
		!slices.Equal(stringsOf(got[0].Params["returned"]), []string{"settings.json"}) {
		t.Fatalf("a drifted home was journaled as %+v", got)
	}
	taken(t, queue, time.Second, "the push of a drifted home")

	guard(action.AccountHome{Missing: true})
	if got := guardsJournaled(t, srv); len(got) != 2 || got[0].Params["missing"] != true {
		t.Errorf("a missing home was journaled as %+v", got)
	}
	nothingTaken(t, queue, 100*time.Millisecond, "for a missing home")
	guard(action.AccountHome{Missing: true})
	if got := guardsJournaled(t, srv); len(got) != 2 {
		t.Errorf("a home still missing was journaled again: %+v", got)
	}
	srv.missingHomes = missingHomes{}
	guard(action.AccountHome{Missing: true})
	guard(action.AccountHome{Missing: true})
	if got := guardsJournaled(t, srv); len(got) != 3 {
		t.Errorf("a service started again said a missing home %d times, want once", len(got)-2)
	}
	guard(action.AccountHome{})
	guard(action.AccountHome{Missing: true})
	if got := guardsJournaled(t, srv); len(got) != 4 || got[0].Params["missing"] != true {
		t.Errorf("a home gone again after it was back was not journaled: %+v", got)
	}

	if _, err := srv.savePushPrefs(t.Context(), notify.Prefs{Off: []string{notify.KindAccount}}); err != nil {
		t.Fatal(err)
	}
	guard(action.AccountHome{Returned: []string{"history.jsonl"}})
	if got := guardsJournaled(t, srv); len(got) != 5 {
		t.Errorf("a drifted home with its pushes off was not journaled: %+v", got)
	}
	nothingTaken(t, queue, 100*time.Millisecond, "of a kind turned off")

	// A start on the account guards the home as well, and says it alike.
	fake.resp = action.Response{OK: true, Detail: "started",
		Account: &action.AccountHome{Dir: homeOnHost, Returned: []string{"settings.json"}}}
	w := post(t, srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(sc.project)+`}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("new: status %d, %s", w.Code, w.Body.String())
	}
	asked(t, fake, action.SessionOpen)
	if got := guardsJournaled(t, srv); len(got) != 6 || got[0].Target != "one" {
		t.Errorf("the drift a start found was journaled as %+v", got)
	}
}

// The guard of the service takes codex's accounts too: codex makes plugins/
// a directory of its own in the home of an account, and the drift the guard
// brings back is said like claude's.
func TestTheServiceGuardsTheHomesOfCodexAccountsPG(t *testing.T) {
	sc := newBoundScene(t)
	if err := sc.srv.db.Unbind(t.Context(), store.BindProject, sc.project, "claude"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sc.srv.db.DeleteAccount(t.Context(), sc.account.ID); err != nil {
		t.Fatal(err)
	}
	agent, cx := "codex", "cx"
	if _, _, err := sc.srv.db.CreateAccount(t.Context(), sc.contour, store.AccountEdit{Agent: &agent, Name: &cx}); err != nil {
		t.Fatal(err)
	}
	sc.fake.resp = action.Response{OK: true, Account: &action.AccountHome{Dir: "/home/u/.aacpanel/contours/work/codex/accounts/cx",
		Linked: []string{"plugins"}, Returned: []string{"plugins/cache/fresh"}}}
	sc.srv.guardHomes(t.Context(), "")
	req := asked(t, sc.fake, action.AccountGuard)
	if req.Target != "cx" || req.Account == nil || *req.Account != (action.AccountRef{Contour: "work", Agent: "codex"}) {
		t.Errorf("the executor was asked to guard %+v", req)
	}
	var got []store.Action
	for _, row := range guardsJournaled(t, sc.srv) {
		if row.Target == "cx" {
			got = append(got, row)
		}
	}
	if len(got) != 1 || got[0].Params["agent"] != "codex" ||
		!slices.Equal(stringsOf(got[0].Params["returned"]), []string{"plugins/cache/fresh"}) {
		t.Errorf("the drift of a codex home was journaled as %+v", got)
	}
}

// The service starts before its database is up, after a migrate apply among
// others: the guard comes again in a few seconds then, not at its round of a
// quarter of an hour, and once the map is read it keeps that round.
func TestTheGuardOfTheHomesWaitsForTheDatabaseBrieflyPG(t *testing.T) {
	sc := newBoundScene(t)
	up := sc.srv.db
	down, err := store.New("postgres://aacp@127.0.0.1:1/none?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	sc.srv.db = down
	if _, next := sc.srv.guardHomes(t.Context(), ""); next != homesRetry {
		t.Errorf("with the database down the guard comes again in %s, want %s", next, homesRetry)
	}
	notAsked(t, sc.fake, action.AccountGuard)
	sc.srv.db = up
	sc.fake.resp = action.Response{OK: true, Account: &action.AccountHome{Dir: homeOnHost}}
	if _, next := sc.srv.guardHomes(t.Context(), ""); next != homesEvery {
		t.Errorf("with the map read the guard comes again in %s, want %s", next, homesEvery)
	}
	asked(t, sc.fake, action.AccountGuard)
}

// A session on the home of an account names the account of the map, by the
// contour, the agent and the name its home's path carries, and the path stays
// behind: an account of another agent of the same name is not it, and a home
// the map has no account for names none.
func TestASessionOnAnAccountNamesItsAccount(t *testing.T) {
	list := []store.Profile{{ID: 7, Name: "work", ConfigDir: "/home/u/.claude-work", Accounts: []store.Account{
		{ID: 21, Agent: "claude", Name: "one"}, {ID: 22, Agent: "codex", Name: "cx"}, {ID: 23, Agent: "claude", Name: "cx"},
	}}, {ID: 8, Name: "acme", Accounts: []store.Account{{ID: 31, Agent: "claude", Name: "one"}}}}
	root := "/home/u/.aacpanel/contours/"
	out := sessionsByContour([]byte(`{"sessions":[`+
		`{"session":"a","configDir":"`+root+`work/claude/accounts/one"},`+
		`{"session":"b","agent":"codex","configDir":"`+root+`work/codex/accounts/cx"},`+
		`{"session":"c","configDir":"`+root+`acme/claude/accounts/one"},`+
		`{"session":"d","configDir":"`+root+`work/claude/accounts/gone"},`+
		`{"session":"e","configDir":"/home/u/.claude-work"},{"session":"f"}]}`), list)
	var snap struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(out, &snap); err != nil {
		t.Fatal(err)
	}
	var got []any
	for _, row := range snap.Sessions {
		got = append(got, row["accountId"])
		if _, ok := row["configDir"]; ok {
			t.Errorf("session %v carries the address of its home", row["session"])
		}
	}
	if !slices.Equal(got, []any{float64(21), float64(22), float64(31), nil, nil, nil}) {
		t.Errorf("the sessions name the accounts %v", got)
	}
}

// The row of the limits of an account's home names the account of the map as
// a session on the home does, and the snapshot's map lists the accounts of a
// contour with their agent, name and place: the screens draw an account's
// limits and name the account of a session by these alone.
func TestTheSnapshotNamesTheAccountsOfALimitRow(t *testing.T) {
	list := []store.Profile{{ID: 7, Name: "work", ConfigDir: "/home/u/.claude-work",
		Groups:   []store.ProfileGroup{{ID: 1, Name: "g", Projects: []store.ProfileProject{{ID: 2, GroupID: 1, Name: "p", Path: "/srv/p"}}}},
		Accounts: []store.Account{{ID: 21, Agent: "claude", Name: "one", Sort: 1}, {ID: 22, Agent: "codex", Name: "cx"}}}}
	root := "/home/u/.aacpanel/contours/"
	out := limitsByContour([]byte(`{"limits":{"contours":[],"accounts":[`+
		`{"profile":"work","agent":"claude","account":"one","configDir":"`+root+`work/claude/accounts/one","fiveHour":{"pct":5}},`+
		`{"profile":"work","agent":"codex","account":"cx","configDir":"`+root+`work/codex/accounts/cx","codexHome":"`+root+`work/codex/accounts/cx"},`+
		`{"profile":"work","agent":"claude","account":"gone","configDir":"`+root+`work/claude/accounts/gone"}]}}`), list)
	var snap struct {
		Limits struct {
			Accounts []map[string]any `json:"accounts"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(out, &snap); err != nil {
		t.Fatal(err)
	}
	var got []any
	for _, row := range snap.Limits.Accounts {
		got = append(got, row["accountId"])
	}
	if !slices.Equal(got, []any{float64(21), float64(22), nil}) {
		t.Errorf("the rows of the limits name the accounts %v", got)
	}

	tree := profileMap(list, "/home/u")
	want := []accountNode{{ID: 21, Agent: "claude", Name: "one", Sort: 1}, {ID: 22, Agent: "codex", Name: "cx"}}
	if len(tree) != 1 || !slices.Equal(tree[0].Accounts, want) {
		t.Errorf("the snapshot's map lists the accounts %+v", tree)
	}
}

func stringsOf(v any) []string {
	raw, _ := json.Marshal(v)
	var out []string
	_ = json.Unmarshal(raw, &out)
	return out
}

// A session on the home of an account is of the account's contour: its row
// of the snapshot carries the contour, and the person's choice of pushes
// knows it by the contour's key.
func TestASessionOnAnAccountIsOfItsContour(t *testing.T) {
	list := []store.Profile{{ID: 7, Name: "work", ConfigDir: "/home/u/.claude-work"}, {ID: 8, Name: "acme", ConfigDir: "/home/u/.claude-acme"}}
	home := "/home/u/.aacpanel/contours/work/claude/accounts/one"
	codex := "/home/u/.aacpanel/contours/work/codex/accounts/cx"
	out := sessionsByContour([]byte(`{"sessions":[{"session":"a","configDir":"`+home+`"},`+
		`{"session":"b","configDir":"/home/u/.claude-acme"},{"session":"c","configDir":"/srv/elsewhere"},`+
		`{"session":"codex-0000a1b2","agent":"codex","configDir":"`+codex+`"}]}`), list)
	var snap struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(out, &snap); err != nil {
		t.Fatal(err)
	}
	var got []any
	for _, row := range snap.Sessions {
		got = append(got, row["contour"])
	}
	if !slices.Equal(got, []any{float64(7), float64(8), nil, float64(7)}) {
		t.Errorf("the rows are of contours %v", got)
	}
	if !ofContour(list[0], codex) || ofContour(list[1], codex) {
		t.Error("a codex thread on an account is not told by its contour")
	}
	places := &mapPlaces{list: list}
	if key := places.contourKey(home); key != "/home/u/.claude-work" {
		t.Errorf("a session on an account of work is quieted by %q", key)
	}
}
