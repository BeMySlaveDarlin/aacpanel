package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/chat"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

// startedWith opens a session of the switch stand's project that the executor
// brings up under the name of its live one, with the options of codex given,
// and returns the launch the executor was handed.
func startedWith(t *testing.T, srv *Server, fake *fakeExec, dir, options string) map[string]any {
	t.Helper()
	fake.resp.Session = "aacpanel-2"
	defer func() { fake.resp.Session = "" }()
	if w := post(t, srv, `{"kind":"session.open","params":{"path":"`+dir+`"`+options+`}}`); w.Code != http.StatusOK {
		t.Fatalf("open with %q: %d %s", options, w.Code, w.Body.String())
	}
	return launchOfOne(t, fake, action.SessionOpen)
}

// launchOfOne is the launch of the one action of the kind the executor got.
func launchOfOne(t *testing.T, fake *fakeExec, kind action.Kind) map[string]any {
	t.Helper()
	actions := restartActions(t, fake)
	if len(actions) != 1 || actions[0].Kind != kind || actions[0].Project == nil {
		t.Fatalf("the executor did not get one %s with its project: %+v", kind, actions)
	}
	var launch map[string]any
	if err := json.Unmarshal(actions[0].Project.Launch, &launch); err != nil {
		t.Fatal(err)
	}
	return launch
}

// A Claude session opened with a model and an effort of its own comes back
// with them from every start the panel makes of it under its name: a restart
// by the session, the context cycle's restart of the conversation that took
// its place, and a move between the stream and tmux. A session opened under
// the name without them comes back as the map says.
func TestASessionKeepsItsStartThroughRestartsAndMovesPG(t *testing.T) {
	srv, fake, dir := switchServer(t, "stream", "stream")
	list, err := srv.db.Profiles(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("the map: %v, %v", list, err)
	}
	if _, err := srv.db.UpdateProfile(t.Context(), list[0].ID, store.ProfileEdit{LaunchSet: map[string]any{
		"restartIntent": "Carry on",
	}}); err != nil {
		t.Fatal(err)
	}
	if launch := startedWith(t, srv, fake, dir, `,"codex":{"model":"sonnet","effort":"max"}`); launch["model"] != "sonnet" {
		t.Fatalf("the open did not take its start: %v", launch)
	}
	given := func(t *testing.T, launch map[string]any, what string) {
		t.Helper()
		if launch["model"] != "sonnet" || launch["effort"] != "max" {
			t.Errorf("%s came back with %v: the model and the effort of its start were meant", what, launch)
		}
	}

	if w := post(t, srv, `{"kind":"session.restart","params":{"conversation":"`+switchSID+`"}}`); w.Code != http.StatusOK {
		t.Fatalf("restart: %d %s", w.Code, w.Body.String())
	}
	launch := launchOfOne(t, fake, action.SessionRestart)
	given(t, launch, "the restart")
	if launch["intent"] != "Carry on" || launch["transport"] != "stream" {
		t.Errorf("the restart lost the rest of the map's launch: %v", launch)
	}

	const next = "99999999-9999-4999-8999-999999999999"
	srv.host = host.NewReader(snapshotWith(t, `{"at":1,"sessions":[{"session":"aacpanel-2","sessionId":"`+next+
		`","cwd":"`+dir+`","transport":"stream"}]}`))
	if err := srv.restartAction(t.Context(), store.RestartCycle{Session: "aacpanel-2", Conversation: next},
		restartStep{Kind: action.SessionRestart}); err != nil {
		t.Fatal(err)
	}
	given(t, launchOfOne(t, fake, action.SessionRestart), "the context cycle's restart of the next conversation")

	if w := post(t, srv, `{"kind":"session.switch","target":"aacpanel-2","params":{"to":"console","force":true}}`); w.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", w.Code, w.Body.String())
	}
	given(t, launchOfOne(t, fake, action.SessionSwitch), "the move to tmux")

	recovered, _, err := srv.recoveryProject(t.Context(), store.RestartCycle{Session: "aacpanel-2", Conversation: next, CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	var reopened map[string]any
	if err := json.Unmarshal(recovered.Launch, &reopened); err != nil {
		t.Fatal(err)
	}
	given(t, reopened, "the context cycle's reopening after a restart that closed the session")

	startedWith(t, srv, fake, dir, ``)
	if w := post(t, srv, `{"kind":"session.restart","params":{"conversation":"`+next+`"}}`); w.Code != http.StatusOK {
		t.Fatalf("restart without a start: %d %s", w.Code, w.Body.String())
	}
	if launch := launchOfOne(t, fake, action.SessionRestart); launch["model"] != "opus" || launch["effort"] != "high" {
		t.Errorf("a session opened under the name without a start came back with %v: the map's was meant", launch)
	}
}

// A wake brings back the session that slept, and with it the start the name
// keeps for it.
func TestAWakeKeepsTheStartOfTheSessionPG(t *testing.T) {
	s, p := pausedScene(t, true)
	host, err := s.srv.db.HostID(t.Context(), s.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.srv.db.KeepSessionStart(t.Context(), host, p.Session, store.SessionStart{Model: "sonnet", Effort: "max"}); err != nil {
		t.Fatal(err)
	}
	s.snap.Sessions[0].Transport = "tmux"
	finishPausedTurn(t, s, p)
	if err := s.srv.pauseOnce(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	s.drain()
	s.publish()
	rows, _ := s.srv.sessionPauses(t.Context())
	p = rows[0]
	p.CommandAt = time.Now().Add(-2 * time.Second)
	savePause(t, s, p)
	before := len(s.requests)
	if err := s.srv.wakePaused(t.Context(), p.Conversation); err != nil {
		t.Fatal(err)
	}
	s.drain()
	if len(s.requests) != before+1 || s.requests[before].Kind != action.SessionResume || s.requests[before].Project == nil {
		t.Fatalf("the wake did not resume the session from its project: %+v", s.requests[before:])
	}
	var launch map[string]any
	if err := json.Unmarshal(s.requests[before].Project.Launch, &launch); err != nil {
		t.Fatal(err)
	}
	if launch["model"] != "sonnet" || launch["effort"] != "max" {
		t.Errorf("the session woke with %v: the model and the effort of its start were meant", launch)
	}
}

// The name's start is the session's that took it: a resume someone asks for
// brings another session under the name and drops it, while an automatic one
// brings the same session back and keeps it. A codex thread has nothing kept.
func TestTheStartOfANameFollowsTheSessionUnderItPG(t *testing.T) {
	srv, _, _ := switchServer(t, "stream", "stream")
	host, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	given := store.SessionStart{Model: "sonnet", Effort: "max"}
	for _, c := range []struct {
		name      string
		req       action.Request
		automatic bool
		kept      bool
	}{
		{"a wake", action.Request{Kind: action.SessionResume, Target: "lab"}, true, true},
		{"an automatic codex resume", action.Request{Kind: action.SessionResume, Target: "lab", Agent: action.ResumeCodex}, true, true},
		{"an automatic agy resume", action.Request{Kind: action.SessionResume, Target: "lab", Agent: action.ResumeAgy}, true, true},
		{"a resume asked for", action.Request{Kind: action.SessionResume, Target: "lab"}, false, false},
		{"a codex thread resumed manually", action.Request{Kind: action.SessionResume, Target: "lab", Agent: action.ResumeCodex}, false, false},
		{"a codex thread opened without a start", action.Request{Kind: action.SessionOpen, Target: "lab",
			Project: &action.Project{Launch: json.RawMessage(`{"agent":"codex"}`)}}, false, false},
		{"a session opened without a start", action.Request{Kind: action.SessionOpen, Target: "lab",
			Project: &action.Project{Launch: json.RawMessage(`{"model":"opus"}`)}}, false, false},
		{"a close", action.Request{Kind: action.SessionClose, Target: "lab"}, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := srv.db.KeepSessionStart(t.Context(), host, "lab", given); err != nil {
				t.Fatal(err)
			}
			if err := srv.keepStart(t.Context(), c.req, action.Response{OK: true}, map[string]any{}, c.automatic); err != nil {
				t.Fatal(err)
			}
			got, err := srv.db.SessionStartOf(t.Context(), host, "lab")
			if err != nil || (!got.Empty() && got.Model == given.Model && got.Effort == given.Effort) != c.kept {
				t.Errorf("the name holds %+v (%v), kept %v was meant", got, err, c.kept)
			}
		})
	}
}

func TestCodexAndAgySavedStartsPG(t *testing.T) {
	ctx := t.Context()
	sc := newPickedScene(t)
	codexAgent, cxTwo := schema.AgentCodex, "cx2"
	agyAgent, gOne, gTwo := schema.AgentAgy, "g1", "g2"
	cx1Acc, cx2Acc, err := store.Account{}, store.Account{}, error(nil)
	if cx2Acc, _, err = sc.srv.db.CreateAccount(ctx, sc.contour, store.AccountEdit{Agent: &codexAgent, Name: &cxTwo}); err != nil {
		t.Fatal(err)
	}
	g1Acc, _, err := sc.srv.db.CreateAccount(ctx, sc.contour, store.AccountEdit{Agent: &agyAgent, Name: &gOne})
	if err != nil {
		t.Fatal(err)
	}
	g2Acc, _, err := sc.srv.db.CreateAccount(ctx, sc.contour, store.AccountEdit{Agent: &agyAgent, Name: &gTwo})
	if err != nil {
		t.Fatal(err)
	}
	list, err := sc.srv.db.Profiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		for _, a := range p.Accounts {
			if a.Agent == schema.AgentCodex && a.Name == "cx" {
				cx1Acc = a
			}
		}
	}
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.project, schema.AgentCodex, cx1Acc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.project, schema.AgentAgy, g1Acc.ID); err != nil {
		t.Fatal(err)
	}
	hostID, err := sc.srv.db.HostID(ctx, sc.srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	const codexConv = "019a2000-0000-7000-8000-00000000c0d3"
	const agyConv = "44444444-4444-4444-8444-444444444444"
	sc.srv.chat = chat.New(startAgent(t, map[string]any{"ok": true, "archive": chat.ArchivePage{Rows: []chat.ArchiveRow{
		{SessionID: codexConv, Agent: schema.AgentCodex, CWD: sc.dir, Name: "codex-0000c0d3", Profile: "work"},
		{SessionID: agyConv, Agent: schema.AgentAgy, CWD: sc.dir, Name: "gem-1", Profile: "work"},
	}}}).path)

	// Open Codex on non-bound cx2 with model/effort.
	sc.fake.resp.Session = "codex-0000c0d3"
	if w := post(t, sc.srv, `{"kind":"session.open","target":"aacpanel","params":{"project":`+strconv.Itoa(sc.project)+
		`,"agent":"codex","account":"cx2","codex":{"model":"gpt-5.4-codex","effort":"high"}}}`); w.Code != http.StatusOK {
		t.Fatalf("codex open: %d %s", w.Code, w.Body.String())
	}
	asked(t, sc.fake, action.SessionOpen)
	kept, err := sc.srv.db.SessionStartOf(ctx, hostID, "codex-0000c0d3")
	if err != nil || kept.Agent != schema.AgentCodex || kept.Account != "cx2" || kept.Model != "gpt-5.4-codex" || kept.Effort != "high" {
		t.Fatalf("codex saved start: %+v %v", kept, err)
	}

	// Restart, cap restart, and reboot revival all carry Codex saved start.
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[{"session":"codex-0000c0d3","sessionId":"`+codexConv+`","cwd":"`+sc.dir+`","agent":"codex","transport":"stream"}]}`)
	wantCX2 := action.AccountRef{Contour: "work", Agent: schema.AgentCodex, Name: "cx2"}
	if way, err := sc.srv.restartPlan(ctx, "codex-0000c0d3", nil); err != nil || !on(way.Project, wantCX2) {
		t.Fatalf("codex restartPlan: %+v %v", way.Project, err)
	}
	sc.fake.resp.Session = "codex-0000c0d4"
	if err := sc.srv.restartAction(ctx, store.RestartCycle{Session: "codex-0000c0d3", Conversation: codexConv}, restartStep{Kind: action.SessionRestart}); err != nil {
		t.Fatal(err)
	}
	req := asked(t, sc.fake, action.SessionRestart)
	var cxLaunch map[string]any
	if err := json.Unmarshal(req.Project.Launch, &cxLaunch); err != nil || !on(req.Project, wantCX2) ||
		cxLaunch["codexModel"] != "gpt-5.4-codex" || cxLaunch["codexEffort"] != "high" {
		t.Fatalf("codex cap restart: %+v %+v", req.Project, cxLaunch)
	}
	if moved, err := sc.srv.db.SessionStartOf(ctx, hostID, "codex-0000c0d4"); err != nil || moved.Account != "cx2" {
		t.Fatalf("codex start did not follow replacement address: %+v %v", moved, err)
	}
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[]}`)
	if err := sc.srv.automaticAction(ctx, string(action.SessionResume), "codex-0000c0d4",
		map[string]any{"agent": action.ResumeCodex, "contour": "work", "session": codexConv}); err != nil {
		t.Fatalf("codex revive: %v", err)
	}
	revReq := asked(t, sc.fake, action.SessionResume)
	if revReq.Account == nil || *revReq.Account != wantCX2 || revReq.Codex == nil ||
		revReq.Codex.Model != "gpt-5.4-codex" || revReq.Codex.Effort != "high" {
		t.Fatalf("codex revive lost saved start: %+v", revReq)
	}

	// Deleting cx2 falls back to bound cx and records accountGone.
	if _, _, err := sc.srv.db.DeleteAccount(ctx, cx2Acc.ID); err != nil {
		t.Fatal(err)
	}
	if err := sc.srv.automaticAction(ctx, string(action.SessionResume), "codex-0000c0d4",
		map[string]any{"agent": action.ResumeCodex, "contour": "work", "session": codexConv}); err != nil {
		t.Fatalf("codex revive after account delete: %v", err)
	}
	revReq = asked(t, sc.fake, action.SessionResume)
	if revReq.Account == nil || revReq.Account.Name != "cx" {
		t.Fatalf("codex revive after delete did not fall back to cx: %+v", revReq.Account)
	}
	if gone, _ := journaled(t, sc.srv)["accountGone"].(string); !strings.Contains(gone, "account cx2 of contour work") {
		t.Fatalf("codex revive missed accountGone note: %q", gone)
	}

	// Open Gemini on non-bound g2 with model/effort.
	sc.fake.resp.Session = "gem-1"
	if w := post(t, sc.srv, `{"kind":"session.open","target":"gem-1","params":{"project":`+strconv.Itoa(sc.project)+
		`,"agent":"agy","account":"g2","codex":{"model":"gemini-4-neon-low","effort":"low"}}}`); w.Code != http.StatusOK {
		t.Fatalf("agy open: %d %s", w.Code, w.Body.String())
	}
	asked(t, sc.fake, action.SessionOpen)
	kept, err = sc.srv.db.SessionStartOf(ctx, hostID, "gem-1")
	if err != nil || kept.Agent != schema.AgentAgy || kept.Account != "g2" || kept.Model != "gemini-4-neon-low" || kept.Effort != "low" {
		t.Fatalf("agy saved start: %+v %v", kept, err)
	}
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[{"session":"gem-1","sessionId":"`+agyConv+`","cwd":"`+sc.dir+`","agent":"agy","transport":"stream"}]}`)
	wantG2 := action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g2"}
	if err := sc.srv.restartAction(ctx, store.RestartCycle{Session: "gem-1", Conversation: agyConv}, restartStep{Kind: action.SessionRestart}); err != nil {
		t.Fatal(err)
	}
	agReq := asked(t, sc.fake, action.SessionRestart)
	var agLaunch map[string]any
	if err := json.Unmarshal(agReq.Project.Launch, &agLaunch); err != nil || !on(agReq.Project, wantG2) ||
		agLaunch["agyModel"] != "gemini-4-neon-low" || agLaunch["agyEffort"] != "low" {
		t.Fatalf("agy cap restart: %+v %+v", agReq.Project, agLaunch)
	}
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[]}`)
	if err := sc.srv.automaticAction(ctx, string(action.SessionResume), "gem-1",
		map[string]any{"agent": action.ResumeAgy, "contour": "work", "session": agyConv, "name": "gem-1", "account": "g2"}); err != nil {
		t.Fatalf("agy revive: %v", err)
	}
	agRev := asked(t, sc.fake, action.SessionResume)
	var agRevLaunch map[string]any
	if err := json.Unmarshal(agRev.Project.Launch, &agRevLaunch); err != nil || !on(agRev.Project, wantG2) ||
		agRevLaunch["agyModel"] != "gemini-4-neon-low" || agRevLaunch["agyEffort"] != "low" {
		t.Fatalf("agy revive: %+v %+v", agRev.Project, agRevLaunch)
	}

	// Gemini wake brings back the saved model and effort on the account home it ran on.
	wakeReq := httptest.NewRequest(http.MethodPost, "/api/actions",
		strings.NewReader(`{"kind":"session.resume","target":"gem-1","params":{"agent":"`+action.ResumeAgy+`","contour":"work","session":"`+agyConv+`","name":"gem-1","account":"g2"}}`))
	wakeCtx := context.WithValue(wakeReq.Context(), sleepResumeKey{}, store.LivingSession{
		Conversation: agyConv, Session: "gem-1", CWD: sc.dir, Contour: "work", Agent: schema.AgentAgy,
		ConfigDir: "/home/u/.aacpanel/contours/work/agy/accounts/g2",
	})
	wakeReq = wakeReq.WithContext(context.WithValue(wakeCtx, automaticActionKey{}, "session wake"))
	wakeRec := httptest.NewRecorder()
	if sc.srv.runAction(wakeRec, wakeReq, true); wakeRec.Code != http.StatusOK {
		t.Fatalf("agy wake: %d %s", wakeRec.Code, wakeRec.Body.String())
	}
	agWake := asked(t, sc.fake, action.SessionResume)
	var agWakeLaunch map[string]any
	if err := json.Unmarshal(agWake.Project.Launch, &agWakeLaunch); err != nil || !on(agWake.Project, wantG2) ||
		agWakeLaunch["agyModel"] != "gemini-4-neon-low" || agWakeLaunch["agyEffort"] != "low" {
		t.Fatalf("agy wake: %+v %+v", agWake.Project, agWakeLaunch)
	}

	// Cross-agent isolation: Claude startOver ignores Gemini's row with zero accountGone
	// and no leaked model/effort keys, and deleting g2 falls back to bound g1 with accountGone.
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[{"session":"gem-1","sessionId":"`+agyConv+`","cwd":"`+sc.dir+`","transport":"stream"}]}`)
	clWay, err := sc.srv.restartPlan(ctx, "gem-1", nil)
	if err != nil || clWay.AccountGone != "" || !onAccount(clWay.Project) {
		t.Fatalf("claude restartPlan bled Gemini start: %+v gone=%q err=%v", clWay.Project, clWay.AccountGone, err)
	}
	var clLaunch map[string]any
	if err := json.Unmarshal(clWay.Project.Launch, &clLaunch); err != nil || clLaunch["model"] != nil || clLaunch["agyModel"] != nil {
		t.Fatalf("claude restartPlan leaked Gemini launch keys: %+v %v", clLaunch, err)
	}
	if _, _, err := sc.srv.db.DeleteAccount(ctx, g2Acc.ID); err != nil {
		t.Fatal(err)
	}
	sc.srv.host = hostWith(t, `{"at":1,"sessions":[]}`)
	if err := sc.srv.automaticAction(ctx, string(action.SessionResume), "gem-1",
		map[string]any{"agent": action.ResumeAgy, "contour": "work", "session": agyConv, "name": "gem-1", "account": "g2"}); err != nil {
		t.Fatalf("agy revive after delete: %v", err)
	}
	agRev = asked(t, sc.fake, action.SessionResume)
	if !on(agRev.Project, action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g1"}) {
		t.Fatalf("agy revive after delete did not fall back to g1: %+v", agRev.Project)
	}
	if gone, _ := journaled(t, sc.srv)["accountGone"].(string); !strings.Contains(gone, "account g2 of contour work") {
		t.Fatalf("agy revive missed accountGone note: %q", gone)
	}
	// Conversion clears the saved start row.
	sc.srv.syncSessionStart(ctx, action.Request{Kind: action.SessionConvert, Target: "gem-1"}, action.Response{OK: true, Session: "gem-1"})
	if cleared, err := sc.srv.db.SessionStartOf(ctx, hostID, "gem-1"); err != nil || !cleared.Empty() {
		t.Fatalf("conversion did not clear session_starts: %+v %v", cleared, err)
	}
}
