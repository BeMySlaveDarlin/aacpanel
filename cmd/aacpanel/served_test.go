package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/auth"
	"aacpanel/internal/chat"
	"aacpanel/internal/store"
)

// The service refuses a start of an agent the host's snapshot leaves out of
// its agents before the executor is asked — New of either agent, a resume of
// a conversation of claude, a resume of a thread of codex — saying which and
// why. A snapshot that names no agents serves every one.
func TestAStartOfAnAgentTheHostDoesNotServeIsRefusedPG(t *testing.T) {
	srv, root := profilesServer(t)
	ctx := t.Context()
	dir := filepath.Join(root, "aacpanel")
	name, conf, group, project := "work", filepath.Join(root, ".claude-work"), "Services", "aacpanel"
	profile, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &name, ConfigDir: &conf})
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
	serves := func(agents string) { srv.host = hostWith(t, `{"at":1,"host":{"agents":`+agents+`}}`) }
	open := func(agent string) *httptest.ResponseRecorder {
		return post(t, srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(p.ID)+
			`,"agent":"`+agent+`"}}`)
	}
	refused := func(w *httptest.ResponseRecorder, agent string) bool {
		return w.Code == http.StatusBadRequest && strings.Contains(w.Body.String(), agent+" is not among the agents this host serves")
	}

	serves(`["codex"]`)
	if w := open("claude"); !refused(w, "claude") {
		t.Errorf("New of claude on a host serving codex alone went with %d %q", w.Code, w.Body.String())
	}
	if w := post(t, srv, `{"kind":"session.resume","target":"aacpanel","params":{"session":"`+conversation+`"}}`); !refused(w, "claude") {
		t.Errorf("a resume of claude on a host serving codex alone went with %d %q", w.Code, w.Body.String())
	}
	serves(`["claude"]`)
	if w := open("codex"); !refused(w, "codex") {
		t.Errorf("New of codex on a host serving claude alone went with %d %q", w.Code, w.Body.String())
	}
	thread := `{"kind":"session.resume","target":"codex-a1b2","params":{"agent":"codex",` +
		`"session":"019a2000-0000-7000-8000-00000000a1b2","contour":"work"}}`
	if w := post(t, srv, thread); !refused(w, "codex") {
		t.Errorf("a resume of codex on a host serving claude alone went with %d %q", w.Code, w.Body.String())
	}
	notAsked(t, fake, action.SessionOpen)
	notAsked(t, fake, action.SessionResume)

	serves(`null`)
	if w := open("claude"); w.Code != http.StatusOK {
		t.Errorf("New of claude on a host naming no agents went with %d %q", w.Code, w.Body.String())
	} else if got := asked(t, fake, action.SessionOpen); got.Project == nil {
		t.Errorf("New of claude went as %+v", got)
	}
}
