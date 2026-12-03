package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/chat"
	"aacpanel/internal/store"
)

// The map takes a contour with no configuration directory of its own, as the
// installer sends one for codex and agy, beside a contour that has one; it
// lists it with none, and the directory is set and given up again.
func TestTheMapTakesAContourWithoutConfigDirPG(t *testing.T) {
	srv, root := profilesServer(t)
	mux := profilesMux(srv)
	profilePost(t, mux, "/api/profiles", `{"name":"personal","configDir":"`+filepath.Join(root, ".claude")+`"}`)
	work := idOf(t, profilePost(t, mux, "/api/profiles",
		`{"name":"work","configDir":"","launch":{"transport":"stream"}}`), "profile")

	listed := map[string]string{}
	for _, item := range treeOf(t, profileGet(t, mux, "/api/profiles")) {
		p := item.(map[string]any)
		listed[p["name"].(string)], _ = p["configDir"].(string)
	}
	if dir, ok := listed["work"]; !ok || dir != "" {
		t.Errorf("the map lists %v", listed)
	}

	path := "/api/profiles/" + strconv.Itoa(work)
	dir := filepath.Join(root, ".claude-work")
	if got := profilePatch(t, mux, path, `{"configDir":"`+dir+`"}`)["profile"].(map[string]any)["configDir"]; got != dir {
		t.Errorf("the contour took the directory as %v", got)
	}
	if got := profilePatch(t, mux, path, `{"configDir":""}`)["profile"].(map[string]any)["configDir"]; got != "" {
		t.Errorf("the contour gave up its directory as %v", got)
	}
	if code, body := profileCode(t, mux, http.MethodPatch, path, `{"configDir":"work/.claude"}`); code != http.StatusBadRequest {
		t.Errorf("a relative directory gave %d %s, meant 400", code, body)
	}
}

// A contour with no directory of its own starts a claude session of its
// projects on a bound account alone: with none, every start is refused with
// the reason and nothing reaches the executor, where an empty directory would
// be the personal home; the agent asked for decides, not the project's. codex
// with no account bound goes to the executor by the contour's name, never by
// an empty directory, and a codex thread restarted in the daemon that holds
// it needs no home. Its sessions are kept on the home they ran on, and its
// archive is asked for by its name.
func TestAContourWithoutConfigDirStartsOnlyOnItsAccountsPG(t *testing.T) {
	srv, root := profilesServer(t)
	ctx := t.Context()
	dir := filepath.Join(root, "aacpanel")
	live := func(agent string) {
		srv.host = hostWith(t, `{"at":1,"sessions":[{"session":"aacpanel","sessionId":"`+boundConversation+
			`","cwd":"`+dir+`","transport":"stream","agent":"`+agent+`"}]}`)
	}
	live("")
	name, none, group, project := "work", "", "Services", "aacpanel"
	profile, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &name, ConfigDir: &none})
	if err != nil {
		t.Fatal(err)
	}
	g, err := srv.db.CreateGroup(ctx, profile.ID, store.GroupEdit{Name: &group})
	if err != nil {
		t.Fatal(err)
	}
	p, err := srv.db.CreateProject(ctx, g.ID, store.ProjectEdit{Name: &project, Path: &dir})
	if err != nil {
		t.Fatal(err)
	}
	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "started"})
	srv.exec, srv.auth = client, &auth.Service{}
	const conversation = "88888888-8888-4888-8888-888888888888"
	srv.chat = chat.New(startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: conversation, CWD: dir, Name: "aacpanel"}}}}).path)
	open := func(agent string) (int, string) {
		t.Helper()
		params := `{"project":` + strconv.Itoa(p.ID) + `,"agent":"` + agent + `"}`
		w := post(t, srv, `{"kind":"session.open","target":"aacpanel","params":`+params+`}`)
		return w.Code, w.Body.String()
	}
	refused := func(err error, agent string) bool {
		return err != nil && strings.Contains(err.Error(), "contour work has no configuration directory of its own, and no "+
			agent+" account of it is bound")
	}

	byName := func(p *action.Project) bool {
		return p != nil && p.Account == nil && p.ConfigDir == "" && p.Contour == "work"
	}
	if code, said := open("claude"); code != http.StatusBadRequest || !strings.Contains(said, "no claude account of it is bound") {
		t.Errorf("a new claude session with no account went with %d %q", code, said)
	}
	w := post(t, srv, `{"kind":"session.resume","target":"aacpanel","params":{"session":"`+conversation+`"}}`)
	if w.Code != http.StatusBadRequest || !refused(errors.New(w.Body.String()), "claude") {
		t.Errorf("a resume with no account went with %d %q", w.Code, w.Body.String())
	}
	notAsked(t, fake, action.SessionOpen)
	notAsked(t, fake, action.SessionResume)
	if code, said := open("codex"); code != http.StatusOK {
		t.Errorf("a new codex session with no account went with %d %q", code, said)
	} else if got := asked(t, fake, action.SessionOpen); !byName(got.Project) {
		t.Errorf("a new codex session with no account went as %+v", got.Project)
	}
	// A wake goes on the home the conversation ran on, which it names.
	home := "/home/u/.aacpanel/contours/work/claude/accounts/one"
	wake := httptest.NewRequest(http.MethodPost, "/api/actions",
		strings.NewReader(`{"kind":"session.resume","target":"aacpanel","params":{"session":"`+conversation+`"}}`))
	wake = wake.WithContext(context.WithValue(wake.Context(), sleepResumeKey{},
		store.LivingSession{Conversation: conversation, Session: "aacpanel", CWD: dir, Contour: "work", ConfigDir: home}))
	woken := httptest.NewRecorder()
	if srv.runAction(woken, wake, true); woken.Code != http.StatusOK {
		t.Errorf("a wake on the home it ran on went with %d %q", woken.Code, woken.Body.String())
	} else if got := asked(t, fake, action.SessionResume); !onAccount(got.Project) {
		t.Errorf("a wake went as %+v", got.Project)
	}
	if way, err := srv.restartPlan(ctx, "aacpanel", nil); !refused(err, "claude") {
		t.Errorf("a restart with no account goes as %+v, %v", way.Project, err)
	}
	if way, err := srv.switchPlan(ctx, "aacpanel"); !refused(err, "claude") {
		t.Errorf("a move to tmux with no account goes as %+v, %v", way.Project, err)
	}
	if want, err := srv.summaryProject(ctx, profile.ID); !refused(err, "claude") {
		t.Errorf("a summary of tasks with no account goes as %+v, %v", want, err)
	}
	if want, _, err := srv.recoveryProject(ctx, store.RestartCycle{CWD: dir, Session: "aacpanel"}); !refused(err, "claude") {
		t.Errorf("the recovery of a restart cycle with no account goes as %+v, %v", want, err)
	}
	live("codex")
	if way, err := srv.restartPlan(ctx, "aacpanel", nil); err != nil || way.Project == nil {
		t.Errorf("a codex thread is restarted in its daemon with no home to pick, and went as %+v, %v", way.Project, err)
	}
	live("")

	agent, one := "claude", "one"
	account, _, err := srv.db.CreateAccount(ctx, profile.ID, store.AccountEdit{Agent: &agent, Name: &one})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.Bind(ctx, store.BindContour, profile.ID, agent, account.ID); err != nil {
		t.Fatal(err)
	}
	if code, said := open("claude"); code != http.StatusOK {
		t.Fatalf("a new session on the bound account: %d %s", code, said)
	}
	if got := asked(t, fake, action.SessionOpen); !onAccount(got.Project) {
		t.Errorf("a new session went as %+v", got.Project)
	}
	if code, said := open("codex"); code != http.StatusOK {
		t.Errorf("a new codex session with only claude bound went with %d %q", code, said)
	} else if got := asked(t, fake, action.SessionOpen); !byName(got.Project) {
		t.Errorf("a new codex session with only claude bound went as %+v", got.Project)
	}

	for ranOn, kept := range map[string]string{home: home, "/home/u/.claude-other/": "/home/u/.claude-other", "": ""} {
		if got := keptOn(ranOn, profile); got != kept {
			t.Errorf("a session that ran on %q is kept on %q, meant %q", ranOn, got, kept)
		}
	}

	picks, err := srv.contourPicks(ctx, []string{strconv.Itoa(profile.ID)})
	if err != nil || len(picks) != 1 || picks[0] != "work" {
		t.Errorf("the archive of the contour is asked for by %v, %v; meant its name", picks, err)
	}
	archive := startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{}})
	srv.chat = chat.New(archive.path)
	if _, err := srv.taskContext(ctx, profile.ID, nil, boundConversation); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-archive.got:
		if req.Archive == nil || req.Archive.Profile != "work" {
			t.Errorf("the names of the task's conversations were asked of %+v", req.Archive)
		}
	case <-time.After(5 * time.Second):
		t.Error("the archive was never asked for the names of the task's conversations")
	}
}
