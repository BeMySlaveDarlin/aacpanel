package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/auth"
	"aacpanel/internal/chat"
	"aacpanel/internal/checklist"
	"aacpanel/internal/contours"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

const (
	agyConvPersonal = "aaaa1111-1111-4111-8111-111111111111"
	agyConvWork     = "bbbb2222-2222-4222-8222-222222222222"
	agyConvExtra    = "cccc3333-3333-4333-8333-333333333333"
	agyConvOutside  = "dddd4444-4444-4444-8444-444444444444"
)

// agyScene sets up a real test database with both the personal contour and a
// working contour ("work") that keeps a Claude configDir so every test proves
// agy never falls back to Claude's configDir or ~/.gemini.
type agyScene struct {
	srv             *Server
	fake            *fakeExec
	root            string
	personalDir     string
	workDir         string
	personalContour int
	workContour     int
	personalProject int
	workProject     int
	workAgy1        store.Account
	workAgy2        store.Account
	workClaude      store.Account
}

func newAgyScene(t *testing.T) agyScene {
	t.Helper()
	srv, root := profilesServer(t)
	ctx := t.Context()

	personalConf := filepath.Join(root, "home", ".claude")
	workConf := filepath.Join(root, "home", ".claude-work")
	personalDir := filepath.Join(root, "personal-app")
	workDir := filepath.Join(root, "work-app")

	pName, wName := contours.Personal, "work"
	personalProfile, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &pName, ConfigDir: &personalConf})
	if err != nil {
		t.Fatal(err)
	}
	workProfile, err := srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &wName, ConfigDir: &workConf})
	if err != nil {
		t.Fatal(err)
	}
	gName := "Services"
	pg, err := srv.db.CreateGroup(ctx, personalProfile.ID, store.GroupEdit{Name: &gName})
	if err != nil {
		t.Fatal(err)
	}
	wg, err := srv.db.CreateGroup(ctx, workProfile.ID, store.GroupEdit{Name: &gName})
	if err != nil {
		t.Fatal(err)
	}
	agyLaunch := json.RawMessage(`{"agent":"` + schema.AgentAgy + `"}`)
	ppName, wpName := "personal-app", "work-app"
	pp, err := srv.db.CreateProject(ctx, pg.ID, store.ProjectEdit{
		Name:   &ppName,
		Path:   &personalDir,
		Launch: agyLaunch,
	})
	if err != nil {
		t.Fatal(err)
	}
	wp, err := srv.db.CreateProject(ctx, wg.ID, store.ProjectEdit{
		Name:   &wpName,
		Path:   &workDir,
		Launch: agyLaunch,
	})
	if err != nil {
		t.Fatal(err)
	}
	claudeAgent, agyAgent := schema.AgentClaude, schema.AgentAgy
	cName, g1Name, g2Name := "cl1", "g1", "g2"
	clAcc, _, err := srv.db.CreateAccount(ctx, workProfile.ID, store.AccountEdit{Agent: &claudeAgent, Name: &cName})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.Bind(ctx, store.BindProject, wp.ID, schema.AgentClaude, clAcc.ID); err != nil {
		t.Fatal(err)
	}
	g1, _, err := srv.db.CreateAccount(ctx, workProfile.ID, store.AccountEdit{Agent: &agyAgent, Name: &g1Name})
	if err != nil {
		t.Fatal(err)
	}
	g2, _, err := srv.db.CreateAccount(ctx, workProfile.ID, store.AccountEdit{Agent: &agyAgent, Name: &g2Name})
	if err != nil {
		t.Fatal(err)
	}

	client, fake := startFakeExec(t, action.Response{OK: true, Detail: "ok"})
	srv.exec, srv.auth = client, &auth.Service{}
	srv.host = hostWith(t, `{"at":1,"sessions":[]}`)

	return agyScene{
		srv:             srv,
		fake:            fake,
		root:            root,
		personalDir:     personalDir,
		workDir:         workDir,
		personalContour: personalProfile.ID,
		workContour:     workProfile.ID,
		personalProject: pp.ID,
		workProject:     wp.ID,
		workAgy1:        g1,
		workAgy2:        g2,
		workClaude:      clAcc,
	}
}

func (sc agyScene) bindWorkAgy(t *testing.T, accountID int) {
	t.Helper()
	if _, err := sc.srv.db.Bind(t.Context(), store.BindProject, sc.workProject, schema.AgentAgy, accountID); err != nil {
		t.Fatal(err)
	}
}

func (sc agyScene) unbindWorkAgy(t *testing.T) {
	t.Helper()
	if err := sc.srv.db.Unbind(t.Context(), store.BindProject, sc.workProject, schema.AgentAgy); err != nil {
		t.Fatal(err)
	}
}

func findProjectNode(t *testing.T, list []profileNode, id int) projectNode {
	t.Helper()
	for _, c := range list {
		for _, g := range c.Groups {
			for _, p := range g.Projects {
				if p.ID == id {
					return p
				}
			}
		}
	}
	t.Fatalf("project %d not found in profileMap", id)
	return projectNode{}
}

func TestAgyProfileMapAndOpenPG(t *testing.T) {
	sc := newAgyScene(t)
	ctx := t.Context()

	// Before binding an agy account on the working contour, profileMap reports
	// agent="agy" on both projects, agyOff empty on personal, and agyOff set on work.
	profiles, err := sc.srv.db.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sc.srv.fillMap(profiles)
	tree := profileMap(profiles, filepath.Join(sc.root, "home"))
	pNode := findProjectNode(t, tree, sc.personalProject)
	wNode := findProjectNode(t, tree, sc.workProject)
	if pNode.Agent != schema.AgentAgy || wNode.Agent != schema.AgentAgy {
		t.Fatalf("agentOf: personal=%q work=%q, want %q", pNode.Agent, wNode.Agent, schema.AgentAgy)
	}
	if pNode.AgyOff != "" {
		t.Errorf("personal contour should allow agy without an account, got agyOff=%q", pNode.AgyOff)
	}
	if wNode.AgyOff == "" {
		t.Errorf("working contour without bound agy account should populate agyOff")
	}

	// Opening on personal contour starts agy by contour name with empty ConfigDir (never Claude's).
	w := post(t, sc.srv, `{"kind":"session.open","target":"personal-app","params":{"project":`+strconv.Itoa(sc.personalProject)+`}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("personal open: %d %s", w.Code, w.Body.String())
	}
	got := asked(t, sc.fake, action.SessionOpen)
	if got.Project == nil || action.LaunchAgent(got.Project.Launch) != schema.AgentAgy ||
		got.Project.Account != nil || got.Project.ConfigDir != "" || got.Project.Contour != contours.Personal {
		t.Fatalf("personal agy open sent wrong project: %+v", got.Project)
	}
	if kept, err := sc.srv.keptStart(ctx, "personal-app"); err != nil || kept != (store.SessionStart{}) {
		t.Errorf("agy open without overrides should not write session_starts: %+v %v", kept, err)
	}

	// Working contour without a bound agy account MUST refuse start even though
	// it has a Claude ConfigDir and a bound Claude account (no ~/.gemini fallback).
	w = post(t, sc.srv, `{"kind":"session.open","target":"work-app","params":{"project":`+strconv.Itoa(sc.workProject)+`}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no agy account") {
		t.Fatalf("unbound work agy open: %d %q, want 400 naming missing agy account", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionOpen)

	// Explicitly picking an agy account on the working contour succeeds even before binding.
	w = post(t, sc.srv, `{"kind":"session.open","target":"work-app","params":{"project":`+strconv.Itoa(sc.workProject)+`,"account":"g2"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("explicit agy account open: %d %s", w.Code, w.Body.String())
	}
	got = asked(t, sc.fake, action.SessionOpen)
	wantG2 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g2"}
	if !on(got.Project, wantG2) {
		t.Fatalf("explicit agy account open sent %+v, want %+v", got.Project, wantG2)
	}

	// Picking a Claude account for an agy open is refused.
	w = post(t, sc.srv, `{"kind":"session.open","target":"work-app","params":{"project":`+strconv.Itoa(sc.workProject)+`,"account":"cl1"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not a agy account") {
		t.Fatalf("claude account for agy open: %d %q", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionOpen)

	// Bind g1 to workProject: profileMap clears agyOff and reports Bound["agy"] == g1.ID.
	sc.bindWorkAgy(t, sc.workAgy1.ID)
	profiles, err = sc.srv.db.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wNode = findProjectNode(t, profileMap(profiles, filepath.Join(sc.root, "home")), sc.workProject)
	if wNode.AgyOff != "" || wNode.Bound[schema.AgentAgy] != sc.workAgy1.ID {
		t.Fatalf("bound work project node: agyOff=%q bound=%v", wNode.AgyOff, wNode.Bound)
	}

	// Normal open on bound working project starts on g1 with helper model/effort options.
	w = post(t, sc.srv, `{"kind":"session.open","target":"work-app","params":{"project":`+strconv.Itoa(sc.workProject)+
		`,"codex":{"model":"gemini-4-neon-low","effort":"low"}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("bound work agy open: %d %s", w.Code, w.Body.String())
	}
	got = asked(t, sc.fake, action.SessionOpen)
	wantG1 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g1"}
	if !on(got.Project, wantG1) || got.Project.Codex == nil || got.Project.Codex.Model != "gemini-4-neon-low" || got.Project.Codex.Effort != "low" {
		t.Fatalf("bound agy open with options: %+v", got.Project)
	}

	// Invalid agy helper option (sandbox is Codex-only) is refused by CheckAgyStart.
	w = post(t, sc.srv, `{"kind":"session.open","target":"work-app","params":{"project":`+strconv.Itoa(sc.workProject)+
		`,"codex":{"sandbox":"read-only"}}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("sandbox option for agy: %d %s, want 400", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionOpen)

	// When the host snapshot leaves agy out of served agents, open is refused.
	sc.srv.host = hostWith(t, `{"at":1,"host":{"agents":["claude","codex"]},"sessions":[]}`)
	w = post(t, sc.srv, `{"kind":"session.open","target":"work-app","params":{"project":`+strconv.Itoa(sc.workProject)+`}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not among the agents this host serves") {
		t.Fatalf("unserved agy open: %d %q", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionOpen)
}

func TestAgyResumePG(t *testing.T) {
	sc := newAgyScene(t)
	unmappedDir := filepath.Join(sc.root, "unmapped-work")
	sc.srv.chat = chat.New(startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: agyConvPersonal, Agent: schema.AgentAgy, CWD: sc.personalDir, Name: "personal-app", Profile: contours.Personal},
		{SessionID: agyConvWork, Agent: schema.AgentAgy, CWD: sc.workDir, Name: "work-app", Profile: "work"},
		{SessionID: agyConvExtra, Agent: schema.AgentAgy, CWD: unmappedDir, Name: "extra", Profile: "work"},
	}}}).path)

	// Personal contour resumes with Project.Contour == "personal" and nil Account.
	w := post(t, sc.srv, `{"kind":"session.resume","target":"personal-app","params":{"agent":"agy","session":"`+agyConvPersonal+`","contour":"`+contours.Personal+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("personal resume: %d %s", w.Code, w.Body.String())
	}
	got := asked(t, sc.fake, action.SessionResume)
	if got.Agent != action.ResumeAgy || got.Resume != agyConvPersonal || got.Contour != contours.Personal ||
		got.Account != nil || got.Project == nil || got.Project.Contour != contours.Personal || got.Project.ConfigDir != "" {
		t.Fatalf("personal resume request: %+v project=%+v", got, got.Project)
	}

	// Working contour without bound agy account refuses resume (no ~/.gemini fallback).
	w = post(t, sc.srv, `{"kind":"session.resume","target":"work-app","params":{"agent":"agy","session":"`+agyConvWork+`","contour":"work"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no agy account") {
		t.Fatalf("unbound work resume: %d %q, want 400", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionResume)

	// Unknown explicit account on working contour is refused.
	w = post(t, sc.srv, `{"kind":"session.resume","target":"work-app","params":{"agent":"agy","session":"`+agyConvWork+`","contour":"work","account":"ghost"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not an agy account") {
		t.Fatalf("ghost account resume: %d %q", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionResume)

	// Bind g1 on workProject -> mapped resume places Account on req.Project and leaves req.Account nil.
	sc.bindWorkAgy(t, sc.workAgy1.ID)
	w = post(t, sc.srv, `{"kind":"session.resume","target":"work-app","params":{"agent":"agy","session":"`+agyConvWork+`","contour":"work"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("bound work resume: %d %s", w.Code, w.Body.String())
	}
	got = asked(t, sc.fake, action.SessionResume)
	wantG1 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g1"}
	if got.Agent != action.ResumeAgy || got.Account != nil || !on(got.Project, wantG1) {
		t.Fatalf("bound work resume sent %+v project=%+v", got, got.Project)
	}

	// Unmapped conversation in working contour with explicit account g2 places Account on req.Account (Project nil).
	w = post(t, sc.srv, `{"kind":"session.resume","target":"extra","params":{"agent":"agy","session":"`+agyConvExtra+`","contour":"work","account":"g2"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("unmapped work resume: %d %s", w.Code, w.Body.String())
	}
	got = asked(t, sc.fake, action.SessionResume)
	wantG2 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g2"}
	if got.Project != nil || got.Account == nil || *got.Account != wantG2 || got.ResumeAt == nil || got.ResumeAt.Path != unmappedDir {
		t.Fatalf("unmapped work resume sent %+v account=%+v at=%+v", got, got.Account, got.ResumeAt)
	}

	// Unmapped working-contour conversation WITHOUT an explicit or contour-bound
	// agy account is refused (never falls back to ~/.gemini).
	w = post(t, sc.srv, `{"kind":"session.resume","target":"extra","params":{"agent":"agy","session":"`+agyConvExtra+`","contour":"work"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no agy account") {
		t.Fatalf("unmapped unbound work resume: %d %q, want 400", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionResume)

	// Archive rows belonging to another agent (empty = claude) are ignored by agy resume lookup.
	const claudeOnlyConv = "eeee5555-5555-4555-8555-555555555555"
	sc.srv.chat = chat.New(startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: claudeOnlyConv, Agent: "", CWD: sc.personalDir, Name: "personal-app", Profile: contours.Personal},
		{SessionID: agyConvPersonal, Agent: schema.AgentAgy, CWD: sc.personalDir, Name: "personal-app", Profile: contours.Personal},
		{SessionID: agyConvWork, Agent: schema.AgentAgy, CWD: sc.workDir, Name: "work-app", Profile: "work"},
	}}}).path)
	w = post(t, sc.srv, `{"kind":"session.resume","target":"","params":{"agent":"agy","session":"`+claudeOnlyConv+`"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "needs its contour") {
		t.Fatalf("agy resume picked up claude archive row: %d %q", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionResume)

	// Resuming an already-live agy conversation returns 409 Conflict.
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[{"session":"work-app","sessionId":"`+agyConvWork+`","cwd":"`+sc.workDir+`","agent":"agy","transport":"stream"}]}`)
	w = post(t, sc.srv, `{"kind":"session.resume","target":"work-app","params":{"agent":"agy","session":"`+agyConvWork+`","contour":"work"}}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "runs in live session") {
		t.Fatalf("live conversation resume: %d %q, want 409", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionResume)

	// Unserved agy refuses resume.
	sc.srv.host = hostWith(t, `{"at":1,"host":{"agents":["claude"]},"sessions":[]}`)
	w = post(t, sc.srv, `{"kind":"session.resume","target":"personal-app","params":{"agent":"agy","session":"`+agyConvPersonal+`","contour":"`+contours.Personal+`"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not among the agents this host serves") {
		t.Fatalf("unserved agy resume: %d %q", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionResume)

	// Subagent archive row (even with empty cwd) refuses at the service with the root id.
	const agySubConv = "ffff6666-6666-4666-8666-666666666666"
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[]}`)
	sc.srv.chat = chat.New(startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: agySubConv, Agent: schema.AgentAgy, CWD: "", Name: "sub", Profile: "work",
			Subagent: true, SubagentName: "investigator", SubagentOf: agyConvWork},
	}}}).path)
	for _, body := range []string{
		`{"kind":"session.resume","target":"","params":{"agent":"agy","session":"` + agySubConv + `"}}`,
		`{"kind":"session.resume","target":"","params":{"session":"` + agySubConv + `"}}`,
	} {
		w = post(t, sc.srv, body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "investigator") || !strings.Contains(w.Body.String(), agyConvWork) {
			t.Fatalf("subagent resume %s: %d %q, want 400 naming investigator and root %s", body, w.Code, w.Body.String(), agyConvWork)
		}
	}
	notAsked(t, sc.fake, action.SessionResume)
}

func TestAgyReviveRefusesSubagentPG(t *testing.T) {
	s := newReviveScene(t)
	ctx := t.Context()
	profiles, err := s.srv.db.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pName := contours.Personal
	if _, err := s.srv.db.UpdateProfile(ctx, profiles[0].ID, store.ProfileEdit{Name: &pName}); err != nil {
		t.Fatal(err)
	}
	const subConv = "eeee7777-7777-4777-8777-777777777777"
	subErr := (&agy.SubagentError{Conversation: subConv, AgentName: "investigator", Root: agyConvPersonal}).Error()
	s.exec.failures = map[action.Kind]string{action.SessionResume: subErr}

	rows := []store.LivingSession{
		{Conversation: subConv, Session: "gem-sub", CWD: s.dir, Contour: contours.Personal, ConfigDir: "/home/u/.gemini", ProjectID: s.project.ID, Agent: schema.AgentAgy, Transport: "stream"},
	}
	total, raised, failed := s.r.recover(ctx, rows)
	s.drain()
	if total != 1 || raised != 0 || len(failed) != 1 || !strings.Contains(failed[0], agyConvPersonal) {
		t.Fatalf("subagent revive: total=%d raised=%d failed=%v, want failure naming root %s", total, raised, failed, agyConvPersonal)
	}
}

// TestAgyHelperResumesInParentsProjectUnderParentPG verifies the scenario where
// an agy helper opened from a session of the same project resumes with the
// project/target name equal to its live parent's name — both inside a mapped
// project (Project.Parent) and off the map (Request.Parent).
func TestAgyHelperResumesInParentsProjectUnderParentPG(t *testing.T) {
	sc := newAgyScene(t)
	ctx := t.Context()
	sc.bindWorkAgy(t, sc.workAgy1.ID)

	const (
		parentConvMapped   = "1111aaaa-1111-4111-8111-111111111111"
		helperConvMapped   = "2222bbbb-2222-4222-8222-222222222222"
		parentConvUnmapped = "3333cccc-3333-4333-8333-333333333333"
		helperConvUnmapped = "4444dddd-4444-4444-8444-444444444444"
	)
	unmappedDir := filepath.Join(sc.root, "extra")
	workAgyHome := filepath.Join(sc.root, ".aacpanel", "contours", "work", "agy", "accounts", "g1")

	hostID, err := sc.srv.db.HostID(ctx, sc.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.KeepLiving(ctx, hostID, "boot-1", time.Now(), []store.LivingSession{
		{
			Conversation: helperConvMapped, Session: "work-app", CWD: sc.workDir,
			Contour: "work", ConfigDir: workAgyHome, ProjectID: sc.workProject,
			Agent: schema.AgentAgy, Transport: "stream",
			Parent: "work-app", ParentConversation: parentConvMapped,
		},
		{
			Conversation: helperConvUnmapped, Session: "extra", CWD: unmappedDir,
			Contour: "work", ConfigDir: workAgyHome,
			Agent: schema.AgentAgy, Transport: "stream",
			Parent: "extra", ParentConversation: parentConvUnmapped,
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Both parent sessions are currently live under the project/base names.
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[`+
		`{"session":"work-app","sessionId":"`+parentConvMapped+`","cwd":"`+sc.workDir+`","profile":"work","agent":"agy","transport":"stream"},`+
		`{"session":"extra","sessionId":"`+parentConvUnmapped+`","cwd":"`+unmappedDir+`","profile":"work","agent":"agy","transport":"stream"}`+
		`]}`)

	// 1. Mapped helper whose target/project name equals its live parent's name.
	sc.fake.resp = action.Response{OK: true, Detail: "resumed", Session: "work-app-2"}
	w := post(t, sc.srv, `{"kind":"session.resume","target":"work-app","params":{"agent":"agy","session":"`+helperConvMapped+`","contour":"work"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("mapped helper resume in parent's project: %d %s", w.Code, w.Body.String())
	}
	got := asked(t, sc.fake, action.SessionResume)
	wantG1 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g1"}
	if got.Agent != action.ResumeAgy || got.Target != "work-app" || got.Project == nil ||
		got.Project.Session != "work-app" || got.Project.Parent != "work-app" || !on(got.Project, wantG1) {
		t.Fatalf("mapped helper resume request = %+v project=%+v", got, got.Project)
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["session"] != "work-app-2" {
		t.Errorf("mapped helper HTTP response session = %v, want work-app-2", out["session"])
	}

	// 2. Unmapped helper whose target equals its live parent's name (Parent travels on req.Parent).
	sc.fake.resp = action.Response{OK: true, Detail: "resumed", Session: "extra-2"}
	w = post(t, sc.srv, `{"kind":"session.resume","target":"extra","params":{"agent":"agy","session":"`+helperConvUnmapped+`","contour":"work","account":"g2"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("unmapped helper resume in parent's dir: %d %s", w.Code, w.Body.String())
	}
	got = asked(t, sc.fake, action.SessionResume)
	wantG2 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g2"}
	if got.Agent != action.ResumeAgy || got.Project != nil || got.Target != "extra" || got.Parent != "extra" ||
		got.Account == nil || *got.Account != wantG2 {
		t.Fatalf("unmapped helper resume request = %+v account=%+v", got, got.Account)
	}
	out = nil
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["session"] != "extra-2" {
		t.Errorf("unmapped helper HTTP response session = %v, want extra-2", out["session"])
	}
}

func TestAgyModelsRoutingAndGuardsPG(t *testing.T) {
	sc := newAgyScene(t)
	sc.bindWorkAgy(t, sc.workAgy1.ID)

	// GET /api/agy/models returns Gemini/Orchestrator models with non-nil efforts slices.
	sc.fake.resp = action.Response{
		OK: true,
		AgyModels: []action.CodexModel{
			{Model: "gemini-4-pro", Name: "Gemini 4 Pro", Efforts: []string{"low", "medium", "high"}},
			{Model: "orchestrator", Name: "Orchestrator"},
		},
	}
	w := httptest.NewRecorder()
	sc.srv.apiAgyModels(w, httptest.NewRequest(http.MethodGet, "/api/agy/models", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("apiAgyModels: %d %s", w.Code, w.Body.String())
	}
	var agyModelsResp struct {
		State  string `json:"state"`
		Models []struct {
			Model   string   `json:"model"`
			Efforts []string `json:"efforts"`
		} `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &agyModelsResp); err != nil {
		t.Fatal(err)
	}
	if agyModelsResp.State != "ok" || len(agyModelsResp.Models) != 2 || agyModelsResp.Models[1].Efforts == nil {
		t.Fatalf("apiAgyModels payload: %s", w.Body.String())
	}
	if req := <-sc.fake.got; req.Ask != action.AskAgyModels {
		t.Fatalf("apiAgyModels asked %+v, want %s", req, action.AskAgyModels)
	}

	// GET /api/session/models omits Claude's catalog when the session is agy.
	sc.srv.host = hostWith(t, `{"at":1,"models":{"models":[{"id":"claude-opus-4-6"}]},"sessions":[]}`)
	sc.fake.resp = action.Response{
		OK:     true,
		Models: &action.Models{Agent: schema.AgentAgy, Transport: "stream", Picked: "gemini-4-pro"},
	}
	w = httptest.NewRecorder()
	sc.srv.apiSessionModels(w, httptest.NewRequest(http.MethodGet, "/api/session/models?name=gem", nil))
	var sessModels map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &sessModels); err != nil {
		t.Fatal(err)
	}
	if sessModels["state"] != "ok" {
		t.Fatalf("apiSessionModels state: %v", sessModels)
	}
	if _, hasCatalog := sessModels["catalog"]; hasCatalog {
		t.Errorf("apiSessionModels for agy leaked Claude catalog: %v", sessModels["catalog"])
	}
	<-sc.fake.got

	// Live held agy + outside agy + live claude sender in snapshot.
	sc.fake.resp = action.Response{OK: true, Detail: "ok"}
	agyHome := filepath.Join(sc.root, ".aacpanel", "contours", "work", "agy", "accounts", "g1")
	snapJSON := `{"at":1,"sessions":[` +
		`{"session":"agy-22222222","title":"work-gem","sessionId":"` + agyConvWork + `","cwd":"` + sc.workDir + `","profile":"work","agent":"agy","transport":"stream","agyHome":"` + agyHome + `","configDir":"` + agyHome + `","status":"idle"},` +
		`{"session":"agy-44444444","sessionId":"` + agyConvOutside + `","cwd":"` + sc.workDir + `","profile":"work","agent":"agy","outside":true,"agyHome":"` + agyHome + `","status":"idle"},` +
		`{"session":"caller","sessionId":"` + agyConvPersonal + `","cwd":"` + sc.personalDir + `","transport":"stream","status":"idle"}` +
		`]}`
	sc.srv.host = hostWith(t, snapJSON)

	// Held agy accepts set, command, file, answer, dismiss, permit, rename, close (even addressed by Title).
	pngData := base64.StdEncoding.EncodeToString([]byte("hello"))
	for _, tc := range []struct {
		kind action.Kind
		body string
	}{
		{action.SessionSet, `{"kind":"session.set","target":"work-gem","params":{"model":"gemini-4-pro","effort":"high"}}`},
		{action.SessionSet, `{"kind":"session.set","target":"work-gem","params":{"mode":"acceptEdits"}}`},
		{action.SessionCommand, `{"kind":"session.command","target":"work-gem","params":{"command":"compact"}}`},
		{action.SessionFile, `{"kind":"session.file","target":"work-gem","params":{"text":"check","files":[{"name":"a.txt","data":"` + pngData + `"}]}}`},
		{action.SessionAnswer, `{"kind":"session.answer","target":"work-gem","params":{"ask":"ask-1","picks":[[1]]}}`},
		{action.SessionDismiss, `{"kind":"session.dismiss","target":"work-gem","params":{"ask":"ask-1"}}`},
		{action.SessionPermit, `{"kind":"session.permit","target":"work-gem","params":{"option":1,"dialog":"fp-1"}}`},
		{action.SessionRename, `{"kind":"session.rename","target":"work-gem","params":{"name":"gem-renamed"}}`},
		{action.SessionClose, `{"kind":"session.close","target":"work-gem"}`},
	} {
		w := post(t, sc.srv, tc.body)
		if w.Code != http.StatusOK {
			t.Fatalf("%s on held agy: %d %s", tc.kind, w.Code, w.Body.String())
		}
		got := asked(t, sc.fake, tc.kind)
		if got.Target != "work-gem" {
			t.Errorf("%s routed target=%q, want work-gem", tc.kind, got.Target)
		}
	}

	// Outside agy accepts ONLY a human session.close from the panel (no caller,
	// no self-close conversation, no prepare), forwarding its full conversation
	// UUID and ResumeAgy so the executor verifies the process.
	w = post(t, sc.srv, `{"kind":"session.close","target":"agy-44444444"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("human close on outside agy: %d %s", w.Code, w.Body.String())
	}
	gotClose := asked(t, sc.fake, action.SessionClose)
	if gotClose.Target != "agy-44444444" || gotClose.Conversation != agyConvOutside || gotClose.Agent != action.ResumeAgy || gotClose.Caller != "" {
		t.Fatalf("outside agy close request = %+v, want target=agy-44444444 conv=%s agent=agy", gotClose, agyConvOutside)
	}

	// Outside agy refuses every other action — including MCP child close
	// (caller), MCP self-close (conversation), and prepared close — with 409
	// Conflict and never calls the executor.
	for _, body := range []string{
		`{"kind":"session.send","target":"agy-44444444","params":{"text":"hi"}}`,
		`{"kind":"session.stop","target":"agy-44444444"}`,
		`{"kind":"session.set","target":"agy-44444444","params":{"mode":"plan"}}`,
		`{"kind":"session.restart","target":"agy-44444444"}`,
		`{"kind":"session.close","target":"agy-44444444","params":{"caller":"` + agyConvPersonal + `"}}`,
		`{"kind":"session.close","target":"","params":{"conversation":"` + agyConvOutside + `"}}`,
		`{"kind":"session.close","target":"agy-44444444","params":{"prepare":true}}`,
	} {
		w := post(t, sc.srv, body)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "outside the panel") {
			t.Errorf("outside agy %s: %d %q, want 409", body, w.Code, w.Body.String())
		}
	}
	notAsked(t, sc.fake, action.SessionSend)
	notAsked(t, sc.fake, action.SessionClose)

	// switchPlan supports agy in both directions (stream -> console and tmux -> stream).
	if way, err := sc.srv.switchPlan(t.Context(), "work-gem"); err != nil || way.To != action.SwitchConsole {
		t.Errorf("switchPlan on stream agy: %+v, %v — want To=%q", way, err, action.SwitchConsole)
	}
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[`+
		`{"session":"work-gem-tmux","sessionId":"`+agyConvWork+`","cwd":"`+sc.workDir+`","profile":"work","agent":"agy","transport":"tmux","agyHome":"`+agyHome+`","status":"idle"},`+
		`{"session":"agy-44444444","sessionId":"`+agyConvOutside+`","cwd":"`+sc.workDir+`","profile":"work","agent":"agy","outside":true,"agyHome":"`+agyHome+`","status":"idle"}`+
		`]}`)
	if way, err := sc.srv.switchPlan(t.Context(), "work-gem-tmux"); err != nil || way.To != action.SwitchStream {
		t.Errorf("switchPlan on tmux agy: %+v, %v — want To=%q", way, err, action.SwitchStream)
	}
	if _, err := sc.srv.switchPlan(t.Context(), "agy-44444444"); err == nil {
		t.Errorf("switchPlan on outside agy unexpectedly succeeded")
	}
	sc.srv.host = hostWith(t, snapJSON)

	// Claims refuse outside agy as both recipient and sender.
	w = post(t, sc.srv, `{"kind":"session.letter","target":"agy-44444444","params":{"from":"`+agyConvPersonal+`","text":"please check","expects":"reply"}}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "session agy-44444444 is outside the panel") {
		t.Errorf("claim to outside agy: %d %q, want 409 from claimRecipient", w.Code, w.Body.String())
	}
	w = post(t, sc.srv, `{"kind":"session.letter","target":"caller","params":{"from":"`+agyConvOutside+`","text":"please check","expects":"reply"}}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "no live sender") {
		t.Errorf("claim from outside agy: %d %q, want 409", w.Code, w.Body.String())
	}

	// apiTurn classifies held agy sessions and ignores outside agy sessions.
	if pool, err := sc.srv.db.Pool(); err == nil {
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), "DELETE FROM text_questions WHERE conversation=$1", agyConvWork)
		})
	}
	turnReq := httptest.NewRequest(http.MethodPost, "/api/turn", strings.NewReader(
		`{"conversation":"`+agyConvWork+`","session":"agy-22222222","message":"11111111-1111-4111-8111-111111111111","text":"Should I deploy this now?"}`))
	tw := httptest.NewRecorder()
	sc.srv.apiTurn(tw, turnReq)
	if tw.Code != http.StatusOK || !strings.Contains(tw.Body.String(), `"block":false`) {
		t.Fatalf("apiTurn for agy: %d %s", tw.Code, tw.Body.String())
	}
	var gotTurn action.Request
	select {
	case gotTurn = <-sc.fake.got:
	default:
	}
	if gotTurn.Ask != action.AskQuestion || gotTurn.Target != "agy-22222222" || gotTurn.Conversation != agyConvWork {
		t.Fatalf("apiTurn for held agy sent %+v", gotTurn)
	}
	outTurnReq := httptest.NewRequest(http.MethodPost, "/api/turn", strings.NewReader(
		`{"conversation":"`+agyConvOutside+`","session":"agy-44444444","message":"22222222-2222-4222-8222-222222222222","text":"Should I deploy this now?"}`))
	otw := httptest.NewRecorder()
	sc.srv.apiTurn(otw, outTurnReq)
	if otw.Code != http.StatusOK || !strings.Contains(otw.Body.String(), `"block":false`) {
		t.Fatalf("apiTurn for outside agy: %d %s", otw.Code, otw.Body.String())
	}
	select {
	case req := <-sc.fake.got:
		t.Fatalf("apiTurn for outside agy contacted executor: %+v", req)
	default:
	}

	// sessionsGuarded stamps cap & autoRestart on held stream agy, skips tmux agy.
	if _, err := sc.srv.db.UpdateProfile(t.Context(), sc.workContour, store.ProfileEdit{LaunchSet: map[string]any{
		"contextCap": 75, "autoRestart": true,
	}}); err != nil {
		t.Fatal(err)
	}
	profiles, err := sc.srv.db.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	guardIn := `{"sessions":[` +
		`{"session":"gem-stream","cwd":"` + sc.workDir + `","agent":"agy","transport":"stream"},` +
		`{"session":"gem-tmux","cwd":"` + sc.workDir + `","agent":"agy","transport":"tmux"}` +
		`]}`
	var guarded struct {
		Sessions []struct {
			Session     string `json:"session"`
			Cap         int    `json:"cap"`
			AutoRestart bool   `json:"autoRestart"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(sessionsGuarded([]byte(guardIn), profiles), &guarded); err != nil {
		t.Fatal(err)
	}
	if guarded.Sessions[0].Cap != 75 || !guarded.Sessions[0].AutoRestart {
		t.Errorf("stream agy not guarded: %+v", guarded.Sessions[0])
	}
	if guarded.Sessions[1].Cap != 0 || guarded.Sessions[1].AutoRestart {
		t.Errorf("tmux agy should skip guard: %+v", guarded.Sessions[1])
	}

	// watcher.readSnapshot resolves Shown for agy title and agy-<hex> fallback,
	// leaving human-readable panel names intact.
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[`+
		`{"session":"agy-11111111","title":"Planner","sessionId":"`+agyConvWork+`","cwd":"`+sc.workDir+`","agent":"agy"},`+
		`{"session":"agy-22222222","sessionId":"`+agyConvOutside+`","cwd":"`+sc.workDir+`","agent":"agy"},`+
		`{"session":"my-gem","sessionId":"`+agyConvExtra+`","cwd":"`+sc.workDir+`","agent":"agy"}`+
		`]}`)
	watcher := newWatcher(sc.srv, nil)
	var world notify.World
	watcher.readSnapshot(t.Context(), &world)
	if len(world.Sessions) != 3 {
		t.Fatalf("watcher read %d sessions, want 3", len(world.Sessions))
	}
	if world.Sessions[0].Shown != "Planner" || world.Sessions[1].Shown != "work-app" || world.Sessions[2].Shown != "" {
		t.Errorf("watcher Shown = [%q, %q, %q], want [Planner, work-app, \"\"]",
			world.Sessions[0].Shown, world.Sessions[1].Shown, world.Sessions[2].Shown)
	}
}

func TestAgyRestartCycleManualPrepareAndRecoveryPG(t *testing.T) {
	sc := newAgyScene(t)
	ctx := t.Context()
	sc.bindWorkAgy(t, sc.workAgy1.ID)
	if _, err := sc.srv.db.UpdateProfile(ctx, sc.workContour, store.ProfileEdit{LaunchSet: map[string]any{
		"autoRestart": true, "contextCap": 80, "restartIntent": "Project fallback",
	}}); err != nil {
		t.Fatal(err)
	}
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM session_restarts; DELETE FROM session_finalizations"); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Truncate(time.Millisecond)
	pct, known := 79.0, true
	agyHome := filepath.Join(sc.root, ".aacpanel", "contours", "work", "agy", "accounts", "g1")
	row := restartSession{
		LiveSession: host.LiveSession{Name: "work-app", SessionID: agyConvWork, CWD: sc.workDir, Agent: schema.AgentAgy, Transport: "stream", AgyHome: agyHome},
		Status:      "idle", StatusAt: now.Add(-time.Minute).UnixMilli(), Pct: &pct, Limit: 1000000, LimitKnown: &known,
	}
	restartSnapshot(t, sc.srv, row, now)

	// apiRestartPolicy reports automatic: true when panelTools is enabled and work has bound agy.
	pw := httptest.NewRecorder()
	sc.srv.apiRestartPolicy(pw, httptest.NewRequest(http.MethodGet, "/api/session/restart-policy?conversation="+agyConvWork, nil))
	if pw.Code != http.StatusOK || !strings.Contains(pw.Body.String(), `"automatic":true`) {
		t.Fatalf("apiRestartPolicy for agy: %d %s", pw.Code, pw.Body.String())
	}

	// hostSnapshot marks prepareAvailable: true for held agy on stream.
	snapRaw, err := sc.srv.hostSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(snapRaw), `"prepareAvailable":true`) {
		t.Errorf("hostSnapshot omitted prepareAvailable for held agy: %s", snapRaw)
	}

	// Full auto-restart cycle: restartOnce -> command -> session.ready -> restartOnce -> SessionRestart(Agent: "agy").
	if err := sc.srv.restartOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	if req := asked(t, sc.fake, action.SessionSend); req.Text != restartMessage(restartCommand) {
		t.Fatalf("restart command: %+v", req)
	}
	if rw := readyConversationPost(t, sc.srv, true, agyConvWork, "Continue from agy handoff"); rw.Code != http.StatusOK {
		t.Fatalf("session.ready: %d %s", rw.Code, rw.Body.String())
	}
	row.StatusAt = now.Add(10 * time.Second).UnixMilli()
	restartSnapshot(t, sc.srv, row, now.Add(11*time.Second))
	if err := sc.srv.restartOnce(ctx, now.Add(11*time.Second)); err != nil {
		t.Fatal(err)
	}
	req := asked(t, sc.fake, action.SessionRestart)
	wantG1 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g1"}
	if req.Agent != action.ResumeAgy || !req.AutoRestart ||
		req.Conversation != agyConvWork || req.Text != "Continue from agy handoff" || !on(req.Project, wantG1) {
		t.Fatalf("auto-restart request for agy: %+v project=%+v", req, req.Project)
	}

	// agy {at, window} limitHit triggers immediate forced restart without grace wait.
	if _, err := pool.Exec(ctx, "DELETE FROM session_restarts"); err != nil {
		t.Fatal(err)
	}
	hitTime := now.Add(20 * time.Second)
	rawHit := `{"at":` + strconv.FormatInt(hitTime.Unix(), 10) + `,"sessionsAt":` + strconv.FormatInt(hitTime.Unix(), 10) +
		`,"sessions":[{"session":"work-app","sessionId":"` + agyConvExtra + `","cwd":"` + sc.workDir +
		`","agent":"agy","transport":"stream","status":"idle","statusUpdatedAt":` + strconv.FormatInt(hitTime.Add(-time.Second).UnixMilli(), 10) +
		`,"pct":80,"limit":1000000,"limitKnown":true,"limitHit":{"at":"` + hitTime.Add(time.Second).UTC().Format(time.RFC3339) + `","window":""}}]}`
	sc.srv.host = host.NewReader(snapshotWith(t, rawHit))
	if err := sc.srv.db.KeepRestartCycle(ctx, store.RestartCycle{
		Conversation: agyConvExtra, Session: "work-app", Commanded: true, CommandAt: hitTime,
	}); err != nil {
		t.Fatal(err)
	}
	if err := sc.srv.restartOnce(ctx, hitTime.Add(2*time.Second)); err != nil {
		t.Fatalf("restartOnce with agy limitHit failed: %v", err)
	}
	if req := asked(t, sc.fake, action.SessionRestart); req.Agent != action.ResumeAgy || !req.Anyway {
		t.Fatalf("limitHit forced restart for agy: %+v", req)
	}

	// Manual prepare restart and save-before-close both succeed for held agy.
	if _, err := pool.Exec(ctx, "DELETE FROM session_restarts"); err != nil {
		t.Fatal(err)
	}
	restartSnapshot(t, sc.srv, row, now)
	if w := post(t, sc.srv, `{"kind":"session.restart","target":"work-app","params":{"prepare":true}}`); w.Code != http.StatusOK {
		t.Fatalf("manual prepare restart for agy: %d %s", w.Code, w.Body.String())
	}
	if _, err := pool.Exec(ctx, "DELETE FROM session_restarts"); err != nil {
		t.Fatal(err)
	}
	if w := post(t, sc.srv, `{"kind":"session.close","target":"work-app","params":{"prepare":true}}`); w.Code != http.StatusOK {
		t.Fatalf("save-before-close for agy: %d %s", w.Code, w.Body.String())
	}

	// panelTools: false disables automatic restart and prepareAvailable for agy.
	if _, err := sc.srv.db.UpdateProject(ctx, sc.workProject, store.ProjectEdit{LaunchSet: map[string]any{"panelTools": false}}); err != nil {
		t.Fatal(err)
	}
	pw = httptest.NewRecorder()
	sc.srv.apiRestartPolicy(pw, httptest.NewRequest(http.MethodGet, "/api/session/restart-policy?conversation="+agyConvWork, nil))
	if pw.Code != http.StatusOK || !strings.Contains(pw.Body.String(), `"automatic":false`) {
		t.Fatalf("panelTools=false restart policy: %d %s", pw.Code, pw.Body.String())
	}
	snapRaw, err = sc.srv.hostSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(snapRaw), `"prepareAvailable":true`) {
		t.Errorf("panelTools=false should omit prepareAvailable for agy")
	}
	if _, err := sc.srv.db.UpdateProject(ctx, sc.workProject, store.ProjectEdit{LaunchUnset: []string{"panelTools"}}); err != nil {
		t.Fatal(err)
	}

	// Restart recovery of a closed agy session recorded in session_living reopens it as agy on g1.
	hostID, err := sc.srv.db.HostID(ctx, sc.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.KeepLiving(ctx, hostID, "boot-1", now, []store.LivingSession{{
		Conversation: agyConvWork, Session: "work-app", CWD: sc.workDir, Contour: "work",
		ConfigDir: agyHome, ProjectID: sc.workProject, Agent: schema.AgentAgy, Transport: "stream",
	}}); err != nil {
		t.Fatal(err)
	}
	recProj, _, err := sc.srv.recoveryProject(ctx, store.RestartCycle{Conversation: agyConvWork, Session: "work-app", CWD: sc.workDir})
	if err != nil || action.LaunchAgent(recProj.Launch) != schema.AgentAgy || !on(recProj, wantG1) {
		t.Fatalf("recoveryProject for agy: %+v err=%v", recProj, err)
	}

	// Claude session in an agy project is refused by restartsClaude.
	claudeRow := restartSession{
		LiveSession: host.LiveSession{Name: "old-claude", SessionID: agyConvPersonal, CWD: sc.workDir, Transport: "stream"},
		Status:      "idle", Pct: &pct, Limit: 1000000, LimitKnown: &known,
	}
	restartSnapshot(t, sc.srv, claudeRow, now)
	if w := post(t, sc.srv, `{"kind":"session.restart","target":"old-claude"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "agent of project") {
		t.Fatalf("claude restart in agy project: %d %q, want 400", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionRestart)

	// Unbinding agy on working contour refuses session.restart (strict no ~/.gemini fallback)
	// and flips apiRestartPolicy to automatic: false.
	sc.unbindWorkAgy(t)
	restartSnapshot(t, sc.srv, row, now)
	if w := post(t, sc.srv, `{"kind":"session.restart","target":"work-app"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no agy account") {
		t.Fatalf("unbound work agy restart: %d %q, want 400", w.Code, w.Body.String())
	}
	notAsked(t, sc.fake, action.SessionRestart)
	pw = httptest.NewRecorder()
	sc.srv.apiRestartPolicy(pw, httptest.NewRequest(http.MethodGet, "/api/session/restart-policy?conversation="+agyConvWork, nil))
	if pw.Code != http.StatusOK || !strings.Contains(pw.Body.String(), `"automatic":false`) {
		t.Fatalf("unbound work restart policy: %d %s", pw.Code, pw.Body.String())
	}
	if _, _, err := sc.srv.recoveryProject(ctx, store.RestartCycle{Conversation: agyConvWork, Session: "work-app", CWD: sc.workDir}); err == nil || !strings.Contains(err.Error(), "no agy account") {
		t.Fatalf("unbound work recoveryProject: %v, want refusal", err)
	}
}

func TestAgyPauseSleepFreezeThawAndWakePG(t *testing.T) {
	s := newReviveScene(t)
	ctx := t.Context()

	// Add a working contour with an agy project and bound agy account g1.
	wName, gName, pName := "work", "Work", "gem-work"
	workConf := filepath.Join(filepath.Dir(s.dir), ".claude-work")
	workDir := filepath.Join(filepath.Dir(s.dir), "gem-work")
	wp, err := s.srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &wName, ConfigDir: &workConf})
	if err != nil {
		t.Fatal(err)
	}
	wg, err := s.srv.db.CreateGroup(ctx, wp.ID, store.GroupEdit{Name: &gName})
	if err != nil {
		t.Fatal(err)
	}
	agyLaunch := json.RawMessage(`{"agent":"` + schema.AgentAgy + `"}`)
	proj, err := s.srv.db.CreateProject(ctx, wg.ID, store.ProjectEdit{
		Name: &pName, Path: &workDir, Launch: agyLaunch,
	})
	if err != nil {
		t.Fatal(err)
	}
	agyAgent, g1Name := schema.AgentAgy, "g1"
	g1, _, err := s.srv.db.CreateAccount(ctx, wp.ID, store.AccountEdit{Agent: &agyAgent, Name: &g1Name})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.srv.db.Bind(ctx, store.BindProject, proj.ID, schema.AgentAgy, g1.ID); err != nil {
		t.Fatal(err)
	}

	agyHome := "/home/u/.aacpanel/contours/work/agy/accounts/g1"
	s.snap.Sessions = []livingRow{{
		LiveSession: host.LiveSession{Name: "gem-work", SessionID: agyConvWork, CWD: workDir, Agent: schema.AgentAgy, Transport: "stream", AgyHome: agyHome},
		Profile:     "work", ConfigDir: agyHome, Status: "idle", StatusAt: time.Now().Add(-time.Minute).UnixMilli(),
	}}
	s.publish()

	// Pause the agy session: panel sends SleepMessage and saves Agent="agy" and agyHome in session_pauses.
	sendPause(t, s.srv, action.Pause{Project: proj.ID, Session: "gem-work", NoEnd: true}, 1)
	s.drain()
	pauses, err := s.srv.sessionPauses(ctx)
	if err != nil || len(pauses) != 1 {
		t.Fatalf("saved agy pause: %+v %v", pauses, err)
	}
	if pauses[0].Agent != schema.AgentAgy || pauses[0].ConfigDir != agyHome || pauses[0].Contour != "work" {
		t.Fatalf("session_pauses lost agy identity/home: %+v", pauses[0].LivingSession)
	}
	if strings.Contains(s.requests[0].Text, "alarm_set") {
		t.Fatalf("agy should use panel sleep, not process alarm_set: %q", s.requests[0].Text)
	}

	// After turn finishes, pauseOnce freezes the stream agy holder.
	finishPausedTurn(t, s, pauses[0])
	if err := s.srv.pauseOnce(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.drain()
	last := s.requests[len(s.requests)-1]
	if last.Kind != action.SessionFreeze || last.Conversation != agyConvWork || !s.frozen[agyConvWork] {
		t.Fatalf("pauseOnce did not freeze agy: %+v frozen=%v", last, s.frozen)
	}
	pauses, _ = s.srv.sessionPauses(ctx)
	pauses[0].CommandAt = time.Now().Add(-2 * time.Second)
	savePause(t, s, pauses[0])

	// Sending a letter to the frozen agy session thaws it, delivers the letter, and drops the pause.
	s.snap.At = time.Now().Unix()
	s.publish()
	lw := post(t, s.srv, `{"kind":"session.letter","target":"gem-work","params":{"from":"`+agyConvPersonal+`","text":"wake up"}}`)
	if lw.Code != http.StatusOK {
		t.Fatalf("letter to frozen agy: %d %s", lw.Code, lw.Body.String())
	}
	s.drain()
	if s.frozen[agyConvWork] {
		t.Errorf("letter did not thaw frozen agy")
	}
	sawThaw, sawLetter := false, false
	for _, r := range s.requests {
		if r.Kind == action.SessionThaw && r.Conversation == agyConvWork {
			sawThaw = true
		}
		if r.Kind == action.SessionLetter && r.Target == "gem-work" {
			sawLetter = true
		}
	}
	if !sawThaw || !sawLetter {
		t.Fatalf("expected thaw + letter, got requests: %+v", s.requests)
	}
	if rem, _ := s.srv.sessionPauses(ctx); len(rem) != 0 {
		t.Fatalf("letter did not drop pause: %+v", rem)
	}

	// Dead-while-sleeping wake fallback: holder disappears while sleeping -> silent agy resume on g1.
	sendPause(t, s.srv, action.Pause{Project: proj.ID, Session: "gem-work", NoEnd: true}, 1)
	s.drain()
	pauses, _ = s.srv.sessionPauses(ctx)
	finishPausedTurn(t, s, pauses[0])
	if err := s.srv.pauseOnce(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.drain()
	pauses, _ = s.srv.sessionPauses(ctx)
	pauses[0].CommandAt = time.Now().Add(-2 * time.Second)
	savePause(t, s, pauses[0])
	s.snap.Sessions = nil
	s.snap.At = time.Now().Unix()
	s.publish()

	if err := s.srv.wakePaused(ctx, agyConvWork); err != nil {
		t.Fatalf("wake dead sleeping agy: %v", err)
	}
	s.drain()
	var resumed *action.Request
	for i := len(s.requests) - 1; i >= 0; i-- {
		if s.requests[i].Kind == action.SessionResume {
			resumed = &s.requests[i]
			break
		}
	}
	wantG1 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g1"}
	if resumed == nil || resumed.Agent != action.ResumeAgy || !resumed.Silent ||
		resumed.Project == nil || action.LaunchAgent(resumed.Project.Launch) != schema.AgentAgy || !on(resumed.Project, wantG1) {
		t.Fatalf("wake fallback resume for agy: %+v project=%+v", resumed, func() *action.Project {
			if resumed == nil {
				return nil
			}
			return resumed.Project
		}())
	}
}

func TestAgyLivingAndReviveAfterRebootPG(t *testing.T) {
	s := newReviveScene(t)
	ctx := t.Context()

	// Ensure personal contour exists with Name == contours.Personal and a working contour with g1.
	profiles, err := s.srv.db.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pName := contours.Personal
	if _, err := s.srv.db.UpdateProfile(ctx, profiles[0].ID, store.ProfileEdit{Name: &pName}); err != nil {
		t.Fatal(err)
	}
	wName, gName, wpName := "work", "Work", "gem-work"
	workConf := filepath.Join(filepath.Dir(s.dir), ".claude-work")
	workDir := filepath.Join(filepath.Dir(s.dir), "gem-work")
	wp, err := s.srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &wName, ConfigDir: &workConf})
	if err != nil {
		t.Fatal(err)
	}
	wg, err := s.srv.db.CreateGroup(ctx, wp.ID, store.GroupEdit{Name: &gName})
	if err != nil {
		t.Fatal(err)
	}
	agyLaunch := json.RawMessage(`{"agent":"` + schema.AgentAgy + `"}`)
	wProj, err := s.srv.db.CreateProject(ctx, wg.ID, store.ProjectEdit{
		Name: &wpName, Path: &workDir, Launch: agyLaunch,
	})
	if err != nil {
		t.Fatal(err)
	}
	agyAgent, g1Name := schema.AgentAgy, "g1"
	g1, _, err := s.srv.db.CreateAccount(ctx, wp.ID, store.AccountEdit{Agent: &agyAgent, Name: &g1Name})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.srv.db.Bind(ctx, store.BindProject, wProj.ID, schema.AgentAgy, g1.ID); err != nil {
		t.Fatal(err)
	}

	// Second working contour with NO agy account bound to verify revive refuses it.
	noAgyName, noAgyProjName := "noagy", "noagy-app"
	noAgyConf := filepath.Join(filepath.Dir(s.dir), ".claude-noagy")
	noAgyDir := filepath.Join(filepath.Dir(s.dir), "noagy-app")
	np, err := s.srv.db.CreateProfile(ctx, store.ProfileEdit{Name: &noAgyName, ConfigDir: &noAgyConf})
	if err != nil {
		t.Fatal(err)
	}
	ng, err := s.srv.db.CreateGroup(ctx, np.ID, store.GroupEdit{Name: &gName})
	if err != nil {
		t.Fatal(err)
	}
	nProj, err := s.srv.db.CreateProject(ctx, ng.ID, store.ProjectEdit{
		Name: &noAgyProjName, Path: &noAgyDir, Launch: agyLaunch,
	})
	if err != nil {
		t.Fatal(err)
	}

	personalGemini := "/home/u/.gemini"
	workAgyHome := "/home/u/.aacpanel/contours/work/agy/accounts/g1"

	// keepLiving records Agent="agy", preserves agyHome (not Claude's profile.ConfigDir),
	// and tracks the working agy account in account_spans.
	s.snap = livingSnapshot{
		BootID: "old",
		At:     time.Now().Unix(),
		Sessions: []livingRow{
			{LiveSession: host.LiveSession{Name: "gem-personal", SessionID: agyConvPersonal, CWD: s.dir, Agent: schema.AgentAgy, Transport: "stream", AgyHome: personalGemini}, Profile: contours.Personal, ConfigDir: filepath.Join(filepath.Dir(s.dir), ".claude")},
			{LiveSession: host.LiveSession{Name: "gem-work", SessionID: agyConvWork, CWD: workDir, Agent: schema.AgentAgy, Transport: "stream", AgyHome: workAgyHome}, Profile: "work", ConfigDir: workAgyHome},
			{LiveSession: host.LiveSession{Name: "gem-outside", SessionID: agyConvOutside, CWD: s.dir, Agent: schema.AgentAgy, Outside: true, AgyHome: personalGemini}, Profile: contours.Personal},
		},
	}
	s.publish()
	if err := s.srv.keepLiving(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	hostID, err := s.srv.db.HostID(ctx, s.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	savedWork, err := s.srv.db.LivingConversation(ctx, hostID, agyConvWork)
	if err != nil || savedWork == nil || savedWork.Agent != schema.AgentAgy || savedWork.ConfigDir != workAgyHome {
		t.Fatalf("keepLiving work agy: %+v err=%v", savedWork, err)
	}
	savedPersonal, err := s.srv.db.LivingConversation(ctx, hostID, agyConvPersonal)
	if err != nil || savedPersonal == nil || savedPersonal.Agent != schema.AgentAgy || savedPersonal.ConfigDir != personalGemini {
		t.Fatalf("keepLiving personal agy: %+v err=%v", savedPersonal, err)
	}
	pool, err := s.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var spanCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM account_spans WHERE account_id = $1 AND conversation = $2`, g1.ID, agyConvWork).Scan(&spanCount); err != nil || spanCount != 1 {
		t.Errorf("account_spans for agy account: count=%d err=%v", spanCount, err)
	}

	// Reboot: new boot snapshot is empty. Include a third working row with no agy account.
	s.snap = livingSnapshot{BootID: "new", At: time.Now().Unix(), Sessions: []livingRow{}}
	s.publish()
	rows := []store.LivingSession{
		*savedPersonal,
		*savedWork,
		{Conversation: agyConvOutside, Session: "gem-outside", CWD: s.dir, Contour: contours.Personal, ConfigDir: personalGemini, ProjectID: s.project.ID, Agent: schema.AgentAgy, Outside: true},
		{Conversation: agyConvExtra, Session: "noagy-app", CWD: noAgyDir, Contour: "noagy", ProjectID: nProj.ID, Agent: schema.AgentAgy, Transport: "stream"},
	}
	total, raised, failed := s.r.recover(ctx, rows)
	s.drain()
	if total != 3 || raised != 2 || len(failed) != 1 || !strings.Contains(failed[0], "no agy account") {
		t.Fatalf("revive after reboot: total=%d raised=%d failed=%v", total, raised, failed)
	}
	byConv := map[string]action.Request{}
	for _, r := range s.requests {
		if r.Kind == action.SessionResume {
			byConv[r.Resume] = r
		}
	}
	pReq := byConv[agyConvPersonal]
	if pReq.Agent != action.ResumeAgy || !pReq.Silent || pReq.Project == nil || pReq.Project.Contour != contours.Personal || pReq.Project.ConfigDir != "" {
		t.Fatalf("personal agy revive request: %+v project=%+v", pReq, pReq.Project)
	}
	wReq := byConv[agyConvWork]
	wantG1 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g1"}
	if wReq.Agent != action.ResumeAgy || !wReq.Silent || !on(wReq.Project, wantG1) {
		t.Fatalf("work agy revive request: %+v project=%+v", wReq, wReq.Project)
	}

	// reviveAfterReboot: false on a contour skips personal agy even when unmapped (ProjectID == 0).
	if _, err := s.srv.db.UpdateProfile(ctx, profiles[0].ID, store.ProfileEdit{LaunchSet: map[string]any{"reviveAfterReboot": false}}); err != nil {
		t.Fatal(err)
	}
	unmappedPersonal := *savedPersonal
	unmappedPersonal.ProjectID = 0
	s.snap = livingSnapshot{BootID: "new", At: time.Now().Unix(), Sessions: []livingRow{}}
	s.publish()
	cands, err := s.r.candidates(ctx, []store.LivingSession{unmappedPersonal})
	if err != nil || len(cands) != 0 {
		t.Fatalf("reviveAfterReboot=false should skip agy contour session, got %+v err=%v", cands, err)
	}
}

func TestAgyChecklistIdlePG(t *testing.T) {
	// checklistChildWorking detects a busy agy child matched by conversation key
	// even when the collector populated OpenedKey with process-<pid>-<start>.
	children := []action.ChildSession{{Key: agyConvWork, Conversation: agyConvWork}}
	busyAgy := idleChecklistRow{
		LiveSession: host.LiveSession{SessionID: agyConvWork, Agent: schema.AgentAgy},
		OpenedKey:   "process-555-9999",
		Status:      "busy",
	}
	if !checklistChildWorking(children, []idleChecklistRow{busyAgy}) {
		t.Fatalf("checklistChildWorking missed busy agy child keyed by conversation")
	}

	// apiChecklistIdle runs ChecklistCurrent for held agy and skips outside agy.
	srv, exec := idleChecklistProbe(t)
	exec.steps = []checklist.Item{{Text: "finish task", Status: "active"}}
	exec.verdict = action.ChecklistVerdict{Current: true, Confidence: 0.9}
	srv.host = hostWith(t, `{"sessions":[`+
		`{"session":"sentinel","sessionId":"`+requestConversation+`","agent":"agy","transport":"stream","status":"idle"},`+
		`{"session":"ext-agy","sessionId":"`+agyConvOutside+`","agent":"agy","outside":true,"status":"idle"}`+
		`]}`)

	body := `{"conversation":"` + requestConversation + `","session":"sentinel","message":"11111111-1111-4111-8111-111111111111","span":"CALL Edit: main.go","checklist":[{"text":"finish task","status":"active"}]}`
	w := httptest.NewRecorder()
	srv.apiChecklistIdle(w, httptest.NewRequest(http.MethodPost, "/api/checklist/idle", strings.NewReader(body)))
	if w.Code != http.StatusOK || exec.calls.Load() != 1 || !strings.Contains(w.Body.String(), `"block":false`) {
		t.Fatalf("held agy checklist idle: %d %s calls=%d", w.Code, w.Body.String(), exec.calls.Load())
	}

	outBody := `{"conversation":"` + agyConvOutside + `","session":"ext-agy","message":"22222222-2222-4222-8222-222222222222","span":"CALL Edit: main.go","checklist":[{"text":"finish task","status":"active"}]}`
	w = httptest.NewRecorder()
	srv.apiChecklistIdle(w, httptest.NewRequest(http.MethodPost, "/api/checklist/idle", strings.NewReader(outBody)))
	if w.Code != http.StatusOK || exec.calls.Load() != 1 || !strings.Contains(w.Body.String(), `"block":false`) {
		t.Fatalf("outside agy checklist idle should skip review: %d %s calls=%d", w.Code, w.Body.String(), exec.calls.Load())
	}
}
