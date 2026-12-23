package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/checklist"
	"aacpanel/internal/codex"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
)

func TestACodexRestartKeepsItsPlaceAndClosesAfterTheCallingTurn(t *testing.T) {
	for _, parent := range []string{"", "lead"} {
		t.Run("parent="+parent, func(t *testing.T) {
			srv, e, p := onCodexContour(t)
			newTmuxStub(t, nil, "")
			p.Parent = parent
			// An idle status does not mean an ended turn: the daemon can
			// acknowledge turn/start before publishing the active status.
			srv.Lag()
			_, name, err := open(t, e, p, `{"agent":"codex","codexModel":"gpt-old","codexEffort":"high","codexPermissionMode":"ask","intent":"work"}`)
			if err != nil {
				t.Fatal(err)
			}
			old := e.codex.Find(name)[0]
			if err := old.Link.Rename(t.Context(), old.ID, "cve fix"); err != nil {
				t.Fatal(err)
			}
			owner := stream.SessionOwner{Name: "report-recipient", Conversation: streamSID}
			if err := stream.KeepOwner(old.ID, owner); err != nil {
				t.Fatal(err)
			}
			childID, err := old.Link.Start(t.Context(), codex.Begin{CWD: p.Path, Hold: true, Name: "child", Parent: name,
				Owner: stream.SessionOwner{Name: name, Conversation: old.ID}})
			if err != nil {
				t.Fatal(err)
			}
			procFS(t,
				fakeProc{pid: 5001, comm: "claude", start: "5555", args: []string{"claude", "-n", "claude-child"}},
				fakeProc{pid: 5002, comm: "claude", start: "5556", args: []string{"claude", "-n", "detached"}})
			sessionFiles(t, fakeSession{pid: 5001, name: "claude-child", start: "5555"},
				fakeSession{pid: 5002, name: "detached", start: "5556"})
			// The executor cannot read a session's environment: the thread's
			// Claude children are known by the opening records of their processes.
			for _, pid := range []int{5001, 5002} {
				key, err := processOwnerKey(pid)
				if err == nil {
					err = stream.KeepOwner(key, stream.SessionOwner{Name: name, Conversation: old.ID})
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := e.sessionDetach("detached"); err != nil {
				t.Fatal(err)
			}
			cwd := p.Path
			p.Path, p.ConfigDir, p.Parent = t.TempDir(), "/another/home", "stale-parent"
			p.Launch = json.RawMessage(`{"agent":"codex","codexModel":"gpt-map","codexEffort":"low","codexPermissionMode":"acceptEdits","codexTransport":"tmux","intent":"map message"}`)
			r := action.Request{Kind: action.SessionRestart, Target: name, Project: p, Conversation: old.ID,
				Agent: action.ResumeCodex, Text: "Read the saved handoff"}
			detail, ownership, err := e.Restart(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			starts := srv.Calls("thread/start")
			if len(starts) != 3 {
				t.Fatalf("restart started %d threads, wanted three including old and child", len(starts))
			}
			start := paramsOf(t, starts[2])
			config := start["config"].(map[string]any)
			if start["cwd"] != cwd || start["model"] != "gpt-old" || start["sandbox"] != "read-only" ||
				start["approvalPolicy"] != "on-request" || start["approvalsReviewer"] != "auto_review" || config["model_reasoning_effort"] != "high" ||
				config["mcp_servers.aacpanel.command"] != panelTools {
				t.Fatalf("the replacement lost the live settings: %v", start)
			}
			turns := srv.Calls("turn/start")
			if len(turns) != 2 || !strings.Contains(string(turns[1]), r.Text) {
				t.Fatalf("the first message was not the restart text: %s", turns)
			}
			newID := paramsOf(t, turns[1])["threadId"].(string)
			replacement := e.codex.Find(codex.SessionName(newID))
			if len(replacement) != 1 || replacement[0].Link != old.Link || !heldMark(t, newID) {
				t.Fatalf("the replacement is not held by the old home: %+v", replacement)
			}
			if ownership == nil || ownership.From != old.ID || ownership.Name != codex.SessionName(newID) || ownership.Conversation != newID {
				t.Fatalf("the Codex ownership transfer was not returned: %+v", ownership)
			}
			settings, err := old.Link.RestartSettings(newID)
			if err != nil || settings.Name != "cve fix" {
				t.Fatalf("the replacement is not called as the old thread was: %+v, %v", settings, err)
			}
			if settings.Parent != parent || stream.OwnerOf(newID) != owner {
				t.Fatalf("the replacement lost its parent or opener: %+v, %+v, %v", settings, stream.OwnerOf(newID), err)
			}
			child, err := old.Link.RestartSettings(childID)
			if err != nil || child.Parent != replacement[0].Name ||
				stream.OwnerOf(childID) != (stream.SessionOwner{Name: replacement[0].Name, Conversation: newID}) {
				t.Fatalf("the child did not follow the replacement: %+v, %+v, %v", child, stream.OwnerOf(childID), err)
			}
			if got := keptParent(5001, name); got != replacement[0].Name {
				t.Fatalf("the Claude child still stands under %s", got)
			}
			if got := keptParent(5002, name); got != "" {
				t.Fatalf("a detached Claude session was moved under %s", got)
			}
			// A read-only replacement writes nowhere, so it has no roots to lose.
			if !strings.Contains(detail, "after this turn") || strings.Contains(detail, rootsNotCarried) ||
				!srv.Subscribed(old.ID) || !heldMark(t, old.ID) || len(srv.Calls("turn/interrupt")) != 0 {
				t.Fatalf("the calling turn was cut off or a read-only replacement spoke of roots: %s", detail)
			}
			if _, err := e.Execute(t.Context(), r); err == nil || len(srv.Calls("thread/start")) != 3 {
				t.Fatalf("a repeated restart started another replacement: %v", err)
			}
			srv.Complete(old.ID, "completed", "")
			waitFor(t, "the old thread to close after its turn", func() bool { return len(e.codex.Find(name)) == 0 })
			if srv.Subscribed(old.ID) || heldMark(t, old.ID) || len(srv.Calls("turn/interrupt")) != 0 {
				t.Fatal("the old thread was not let go without interrupting its turn")
			}
		})
	}
}

func TestACodexRestartFailureLeavesTheOldThreadAndChildrenAlone(t *testing.T) {
	for _, method := range []string{"thread/start", "turn/start"} {
		t.Run(method, func(t *testing.T) {
			srv, e, p := onCodexContour(t)
			newTmuxStub(t, nil, "")
			_, name, err := open(t, e, p, `{"agent":"codex","intent":"work"}`)
			if err != nil {
				t.Fatal(err)
			}
			old := e.codex.Find(name)[0]
			childID, err := old.Link.Start(t.Context(), codex.Begin{CWD: p.Path, Parent: name, Hold: true})
			if err != nil {
				t.Fatal(err)
			}
			srv.Refuse(method)
			_, err = e.Execute(t.Context(), action.Request{Kind: action.SessionRestart, Target: name, Project: p, Text: "continue"})
			if err == nil || !strings.Contains(err.Error(), "stays open") || !strings.Contains(err.Error(), method) {
				t.Fatalf("the startup failure has no cause: %v", err)
			}
			child, err := old.Link.RestartSettings(childID)
			if err != nil || child.Parent != name || len(e.codex.Find(name)) != 1 || old.Link.Closing(old.ID) ||
				!srv.Subscribed(old.ID) || !heldMark(t, old.ID) || len(srv.Calls("turn/interrupt")) != 0 {
				t.Fatalf("a failed restart touched the old thread or child: %+v, %v", child, err)
			}
			for _, raw := range srv.Calls("thread/unsubscribe") {
				id := paramsOf(t, raw)["threadId"].(string)
				if id == old.ID || heldMark(t, id) {
					t.Fatalf("the wrong thread was released: %s", raw)
				}
			}
		})
	}
}

func TestACodexRestartRefusesAnotherConversation(t *testing.T) {
	srv, e, p := onCodexContour(t)
	newTmuxStub(t, nil, "")
	_, name, err := open(t, e, p, `{"agent":"codex"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []action.Request{
		{Kind: action.SessionRestart, Target: name, Project: p, Conversation: streamSID},
		{Kind: action.SessionRestart, Target: name, Project: p, Resume: streamSID},
	} {
		if _, err := e.Execute(context.Background(), r); err == nil {
			t.Fatalf("a foreign conversation or resume was accepted: %+v", r)
		}
	}
	if len(srv.Calls("thread/start")) != 1 || len(srv.Calls("thread/unsubscribe")) != 0 {
		t.Fatal("a refused restart changed threads")
	}
}

func TestACodexRestartContinuesTheSameThread(t *testing.T) {
	for _, parent := range []string{"", "lead"} {
		t.Run("parent="+parent, func(t *testing.T) {
			srv, e, p := onCodexContour(t)
			newTmuxStub(t, nil, "")
			p.Parent = parent
			_, name, err := open(t, e, p, `{"agent":"codex","codexModel":"gpt-test","codexEffort":"high","codexPermissionMode":"ask","intent":"work"}`)
			if err != nil {
				t.Fatal(err)
			}
			old := e.codex.Find(name)[0]
			srv.Set(old.ID, "idle")
			owner := stream.SessionOwner{Name: "report-recipient", Conversation: streamSID}
			if err := stream.KeepOwner(old.ID, owner); err != nil {
				t.Fatal(err)
			}
			cwd := p.Path
			p.Path, p.Parent = t.TempDir(), "stale-parent"
			detail, ownership, err := e.Restart(t.Context(), action.Request{Kind: action.SessionRestart, Target: name,
				Agent: action.ResumeCodex, Project: p, Conversation: old.ID, Resume: old.ID})
			if err != nil {
				t.Fatal(err)
			}
			if ownership != nil || !strings.Contains(detail, "same thread") || len(srv.Calls("thread/start")) != 1 ||
				len(srv.Calls("thread/archive")) != 1 || len(srv.Calls("thread/unarchive")) != 1 ||
				len(srv.Calls("turn/start")) != 1 || srv.Archived(old.ID) || !srv.Subscribed(old.ID) || !heldMark(t, old.ID) {
				t.Fatalf("continue did not reload the same thread without a message: %s, ownership %+v", detail, ownership)
			}
			resumes := srv.Calls("thread/resume")
			if len(resumes) < 2 || paramsOf(t, resumes[len(resumes)-1])["threadId"] != old.ID || srv.Loads(old.ID) != 1 {
				t.Fatalf("the same thread was not loaded again: %s", resumes)
			}
			settings, err := old.Link.RestartSettings(old.ID)
			if err != nil || settings.CWD != cwd || settings.Parent != parent || settings.Model != "gpt-test" ||
				settings.Effort != "high" || settings.Sandbox != "read-only" || stream.OwnerOf(old.ID) != owner {
				t.Fatalf("the resumed thread lost its place, settings or report recipient: %+v, %v", settings, err)
			}
			if _, err := old.Link.Send(t.Context(), old.ID, codex.Message{Text: "Continue the saved work"}); err != nil {
				t.Fatal(err)
			}
			turns := srv.Calls("turn/start")
			if len(turns) != 2 || paramsOf(t, turns[1])["threadId"] != old.ID {
				t.Fatalf("the resumed thread did not accept a new turn: %s", turns)
			}
		})
	}
}

func TestACleanCodexRestartInterruptsTheOldTurnWithoutAFirstMessage(t *testing.T) {
	srv, e, p := onCodexContour(t)
	newTmuxStub(t, nil, "")
	p.Parent = "lead"
	srv.Lag()
	_, name, err := open(t, e, p, `{"agent":"codex","intent":"work"}`)
	if err != nil {
		t.Fatal(err)
	}
	old := e.codex.Find(name)[0]
	detail, _, err := e.Restart(t.Context(), action.Request{Kind: action.SessionRestart, Target: name,
		Project: p, Clean: true})
	if err != nil {
		t.Fatal(err)
	}
	starts, turns, stops := srv.Calls("thread/start"), srv.Calls("turn/start"), srv.Calls("turn/interrupt")
	if len(starts) != 2 || len(turns) != 1 || len(stops) != 1 || paramsOf(t, stops[0])["threadId"] != old.ID ||
		srv.Subscribed(old.ID) || heldMark(t, old.ID) || !strings.Contains(detail, "the old thread was closed") {
		t.Fatalf("clean restart did not stop the old turn and start an empty thread: %s", detail)
	}
	newID := "019a2000-0000-7000-8000-0000beef0002"
	settings, err := old.Link.RestartSettings(newID)
	if err != nil || settings.CWD != p.Path || settings.Parent != p.Parent {
		t.Fatalf("the clean replacement lost its directory or parent: %+v %v", settings, err)
	}
}

func TestAForcedCodexContextRestartEndsTheOldTurn(t *testing.T) {
	srv, e, p := onCodexContour(t)
	newTmuxStub(t, nil, "")
	_, name, err := open(t, e, p, `{"agent":"codex","intent":"work"}`)
	if err != nil {
		t.Fatal(err)
	}
	old := e.codex.Find(name)[0]
	detail, _, err := e.Restart(t.Context(), action.Request{Kind: action.SessionRestart, Target: name,
		Project: p, Conversation: old.ID, AutoRestart: true, Anyway: true, Text: "Read the handoff"})
	if err != nil {
		t.Fatal(err)
	}
	stops := srv.Calls("turn/interrupt")
	if len(stops) != 1 || paramsOf(t, stops[0])["threadId"] != old.ID || srv.Subscribed(old.ID) || heldMark(t, old.ID) ||
		len(e.codex.Find(name)) != 0 || !strings.Contains(detail, "the old thread was closed") {
		t.Fatalf("the forced restart left the old turn alive: %s, interrupts %s", detail, stops)
	}
	starts, turns := srv.Calls("thread/start"), srv.Calls("turn/start")
	if len(starts) != 2 || len(turns) != 2 || !strings.Contains(string(turns[1]), "Read the handoff") ||
		paramsOf(t, turns[1])["threadId"] == old.ID {
		t.Fatalf("the forced restart did not start a fresh thread with its handoff: starts %s, turns %s", starts, turns)
	}
}

func TestACodexRestartUsesTheMapMessageOrWaits(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		clean         bool
	}{{"map message", "Read the handoff", false}, {"empty", "", false}, {"clean", "Read the handoff", true}} {
		t.Run(tc.name, func(t *testing.T) {
			srv, e, p := onCodexContour(t)
			newTmuxStub(t, nil, "")
			_, name, err := open(t, e, p, `{"agent":"codex"}`)
			if err != nil {
				t.Fatal(err)
			}
			p.Launch, err = json.Marshal(map[string]any{"intent": tc.message})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.Execute(t.Context(), action.Request{Kind: action.SessionRestart, Target: name, Project: p, Clean: tc.clean}); err != nil {
				t.Fatal(err)
			}
			turns := srv.Calls("turn/start")
			if tc.message != "" && !tc.clean {
				if len(turns) != 1 || !strings.Contains(string(turns[0]), tc.message) {
					t.Fatalf("the map's message did not arrive: %s", turns)
				}
			} else if len(turns) != 0 {
				t.Fatalf("an empty restart started a turn: %s", turns)
			}
			names := srv.Calls("thread/name/set")
			if len(names) != 2 || paramsOf(t, names[1])["threadId"] == paramsOf(t, names[0])["threadId"] ||
				paramsOf(t, names[1])["name"] != "shop" {
				t.Fatal("the replacement was not materialized for follow-ups")
			}
			waitFor(t, "the idle old thread to close", func() bool { return len(e.codex.Find(name)) == 0 })
		})
	}
}

func TestACodexRestartFallsBackToTheMapForUnknownSettings(t *testing.T) {
	srv, e := onCodex(t, nil)
	newTmuxStub(t, nil, "")
	p := &action.Project{Path: "/map/root", Launch: json.RawMessage(`{"codexModel":"gpt-map","codexEffort":"high","codexPermissionMode":"ask","panelTools":false}`)}
	if _, err := e.Execute(t.Context(), action.Request{Kind: action.SessionRestart, Target: codexName, Project: p}); err != nil {
		t.Fatal(err)
	}
	starts := srv.Calls("thread/start")
	if len(starts) != 1 {
		t.Fatalf("the replacement did not start: %s", starts)
	}
	got := paramsOf(t, starts[0])
	config := got["config"].(map[string]any)
	if got["cwd"] != "/srv/proj" || got["model"] != "gpt-test" || got["sandbox"] != "read-only" ||
		got["approvalPolicy"] != "on-request" || got["approvalsReviewer"] != "user" || config["model_reasoning_effort"] != "high" ||
		config["mcp_servers.aacpanel.command"] != nil {
		t.Fatalf("unknown settings did not fall back to the map: %v", got)
	}
}

func TestACodexRestartMovesItsRoleAndMessagesAndSelectsTheFirstWords(t *testing.T) {
	for _, tc := range []struct {
		name, text, saved, want, from string
		clean                         bool
	}{
		// Signed as the launcher signs the first words of claude and Gemini
		// after a restart.
		{"saved before map", "", "Read the saved handoff", "Read the saved handoff", "session restart", false},
		{"caller before saved", "The next step", "Read the saved handoff", "The next step", "the session's note", false},
		{"map without override", "", "", "Read the map handoff", "session restart", false},
		{"clean", "The next step", "Read the saved handoff", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, e, p := onCodexContour(t)
			newTmuxStub(t, nil, "")
			_, name, err := open(t, e, p, `{"agent":"codex"}`)
			if err != nil {
				t.Fatal(err)
			}
			old := e.codex.Find(name)[0]
			place := mcp.Place{ConfigDir: old.Link.Home(), Dir: p.Path}
			if _, err := role.Keep(role.Dir(), place, name, "the db split", role.ByOpener("lead"), time.Now()); err != nil {
				t.Fatal(err)
			}
			values := sessionintent.Values{sessionintent.First: "Read the queue", sessionintent.Restart: tc.saved}
			if err := sessionintent.Keep(sessionintent.Dir(), place, name, values); err != nil {
				t.Fatal(err)
			}
			// Neither the map's directory nor its Claude home is the thread's key.
			p.Path, p.ConfigDir = t.TempDir(), "/another/claude/home"
			p.Launch = json.RawMessage(`{"agent":"codex","intent":"Read the map handoff"}`)
			if _, err := e.Execute(t.Context(), action.Request{Kind: action.SessionRestart, Target: name, Project: p, Text: tc.text, Clean: tc.clean}); err != nil {
				t.Fatal(err)
			}
			starts := srv.Calls("thread/start")
			if len(starts) != 2 {
				t.Fatalf("restart started %d threads", len(starts))
			}
			// The fake daemon numbers new threads in start order.
			newName := "codex-beef0002"
			got := role.Read(role.Dir(), place, newName)
			if got == nil || got.Role != "the db split" || got.By != role.ByOpener("lead") || role.Read(role.Dir(), place, name) != nil {
				t.Fatalf("the role did not move from %s to %s: %+v", name, newName, got)
			}
			moved, err := sessionintent.Read(sessionintent.Dir(), place, newName)
			if err != nil || moved[sessionintent.First] != values[sessionintent.First] || moved[sessionintent.Restart] != tc.saved {
				t.Fatalf("the messages did not move: %v, %v", moved, err)
			}
			left, err := sessionintent.Read(sessionintent.Dir(), place, name)
			if err != nil || len(left) != 0 {
				t.Fatalf("the old name kept messages: %v, %v", left, err)
			}
			turns := srv.Calls("turn/start")
			if tc.want == "" {
				if len(turns) != 0 {
					t.Fatalf("a clean restart sent a message: %s", turns)
				}
			} else if len(turns) != 1 || turnText(t, turns[0]) != action.PanelMessage(tc.from, tc.want) {
				t.Fatalf("the restart did not send %q from %q: %s", tc.want, tc.from, turns)
			}
		})
	}
}

func TestACodexRestartReadsSavedMessagesOnlyWhenTheyChooseItsFirstWords(t *testing.T) {
	for _, tc := range []struct {
		text  string
		clean bool
	}{{"The next step", false}, {"", true}, {"", false}} {
		t.Run(fmt.Sprintf("text=%s/clean=%v", tc.text, tc.clean), func(t *testing.T) {
			srv, e, p := onCodexContour(t)
			newTmuxStub(t, nil, "")
			_, name, err := open(t, e, p, `{"agent":"codex"}`)
			if err != nil {
				t.Fatal(err)
			}
			th := e.codex.Find(name)[0]
			place := mcp.Place{ConfigDir: th.Link.Home(), Dir: p.Path}
			if err := sessionintent.Keep(sessionintent.Dir(), place, name, sessionintent.Values{sessionintent.Restart: "saved"}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sessionintent.Dir(), role.File(place, name)), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			detail, err := e.Execute(t.Context(), action.Request{Kind: action.SessionRestart, Target: name, Project: p, Text: tc.text, Clean: tc.clean})
			if tc.text == "" && !tc.clean {
				if err == nil || len(srv.Calls("thread/start")) != 1 {
					t.Fatalf("unreadable messages silently changed the restart: %s, %v", detail, err)
				}
				return
			}
			if err != nil || !strings.Contains(detail, "messages stayed under the old name") {
				t.Fatalf("an unused override blocked the restart or its failed move was hidden: %s, %v", detail, err)
			}
			turns := srv.Calls("turn/start")
			if tc.clean {
				if len(turns) != 0 {
					t.Fatalf("a clean restart sent %s", turns)
				}
			} else if len(turns) != 1 || !strings.Contains(string(turns[0]), tc.text) {
				t.Fatalf("the caller's text was lost: %s", turns)
			}
		})
	}
}

func TestACodexRestartContinuesInterruptedTurnAndSkipsWaiting(t *testing.T) {
	t.Run("mid-turn with active step", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		newTmuxStub(t, nil, "")
		_, name, err := open(t, e, p, `{"agent":"codex","intent":"work"}`)
		if err != nil {
			t.Fatal(err)
		}
		old := e.codex.Find(name)[0]
		if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{
			Place:     mcp.Place{ConfigDir: old.Link.Home(), Dir: p.Path},
			Name:      name,
			SessionID: old.ID,
			Codex:     true,
		}, []checklist.Item{{Text: "ship migration", Status: checklist.Active}}, "", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.Restart(t.Context(), action.Request{
			Kind: action.SessionRestart, Target: name,
			Agent: action.ResumeCodex, Project: p, Conversation: old.ID, Resume: old.ID,
		}); err != nil {
			t.Fatal(err)
		}
		turns := srv.Calls("turn/start")
		if len(turns) != 2 {
			t.Fatalf("turns = %d, want 2 (%s)", len(turns), turns)
		}
		var body struct {
			Input []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(turns[1], &body); err != nil || len(body.Input) == 0 {
			t.Fatalf("unmarshal second turn %s: %v", turns[1], err)
		}
		got := body.Input[0].Text
		for _, want := range []string{
			`<panel-message from="session restart">`,
			"interrupted mid-turn by a panel restart",
			"Active checklist step: ship migration.",
			"Check the state and continue from where you stopped.",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("second turn missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("waiting on approval", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		newTmuxStub(t, nil, "")
		_, name, err := open(t, e, p, `{"agent":"codex","intent":"work"}`)
		if err != nil {
			t.Fatal(err)
		}
		old := e.codex.Find(name)[0]
		srv.Set(old.ID, "active", "waitingOnApproval")
		if _, _, err := e.Restart(t.Context(), action.Request{
			Kind: action.SessionRestart, Target: name,
			Agent: action.ResumeCodex, Project: p, Conversation: old.ID, Resume: old.ID,
		}); err != nil {
			t.Fatal(err)
		}
		if turns := srv.Calls("turn/start"); len(turns) != 1 {
			t.Fatalf("waiting reload started unexpected continuation turn: %s", turns)
		}
	})

	// The session's words for the thread it goes on with are the panel's to
	// deliver, signed as claude's are on a restart that continues.
	t.Run("the session's words", func(t *testing.T) {
		srv, e, p := onCodexContour(t)
		newTmuxStub(t, nil, "")
		_, name, err := open(t, e, p, `{"agent":"codex","intent":"work"}`)
		if err != nil {
			t.Fatal(err)
		}
		old := e.codex.Find(name)[0]
		srv.Set(old.ID, "idle")
		if _, _, err := e.Restart(t.Context(), action.Request{
			Kind: action.SessionRestart, Target: name, Text: "Carry on with step two",
			Agent: action.ResumeCodex, Project: p, Conversation: old.ID, Resume: old.ID,
		}); err != nil {
			t.Fatal(err)
		}
		turns := srv.Calls("turn/start")
		if want := action.PanelMessage(action.PanelSessionNote, "Carry on with step two"); len(turns) != 2 || turnText(t, turns[1]) != want {
			t.Fatalf("the continued thread got %s, want %q", turns, want)
		}
	})
}
