package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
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
		{"a resume asked for", action.Request{Kind: action.SessionResume, Target: "lab"}, false, false},
		{"a codex thread resumed", action.Request{Kind: action.SessionResume, Target: "lab", Agent: action.ResumeCodex}, false, true},
		{"a codex thread opened", action.Request{Kind: action.SessionOpen, Target: "lab",
			Project: &action.Project{Launch: json.RawMessage(`{"agent":"codex"}`)}}, false, true},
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
			if err != nil || (got == given) != c.kept {
				t.Errorf("the name holds %+v (%v), kept %v was meant", got, err, c.kept)
			}
		})
	}
}
