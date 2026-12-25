package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
	"aacpanel/internal/stream"
	"aacpanel/internal/taskreg"
)

func TestComposeResetMessageUsesHookForClaudeAndInlineHandoffForOthers(t *testing.T) {
	h := &taskreg.Handoff{Key: "h-42", Title: "Reset wiring"}

	// Claude has the SessionStart task-context hook: keep explicit or configured intent clean.
	if got := composeResetMessage(ResetContextInput{
		Agent: schema.AgentClaude, HasHook: true, ReadyIntent: "Run full check", ConfiguredIntent: "Default", Handoff: h,
	}); got != "Run full check" {
		t.Errorf("claude with ready intent = %q", got)
	}
	if got := composeResetMessage(ResetContextInput{
		Agent: schema.AgentClaude, HasHook: true, ConfiguredIntent: "Continue work", Handoff: h,
	}); got != "Continue work" {
		t.Errorf("claude with configured intent = %q", got)
	}
	if got := composeResetMessage(ResetContextInput{
		Agent: schema.AgentClaude, HasHook: true, Handoff: h,
	}); !strings.Contains(got, "handoff_read key=h-42") {
		t.Errorf("claude with handoff fallback = %q", got)
	}

	// Codex and Gemini have no SessionStart task-context hook: handoff pointer arrives in the first message.
	if got := composeResetMessage(ResetContextInput{
		Agent: schema.AgentCodex, HasHook: false, ReadyIntent: "Run full check", Handoff: h,
	}); !strings.Contains(got, "handoff_read key=h-42") || !strings.Contains(got, "Run full check") {
		t.Errorf("codex with handoff + ready intent = %q", got)
	}
	// Do not duplicate the handoff pointer if the intent already names its key.
	if got := composeResetMessage(ResetContextInput{
		Agent: schema.AgentAgy, HasHook: false, ReadyIntent: "Read handoff_read key=h-42 next", Handoff: h,
	}); got != "Read handoff_read key=h-42 next" {
		t.Errorf("agy with key already in intent = %q", got)
	}
	if got := composeResetMessage(ResetContextInput{
		Agent: schema.AgentAgy, HasHook: false, ConfiguredIntent: "Configured msg", Handoff: h,
	}); !strings.Contains(got, "handoff_read key=h-42") || !strings.Contains(got, "Configured msg") {
		t.Errorf("agy with handoff + configured = %q", got)
	}
}

// A reset cycle signs its command, its reminders and the first message of the
// fresh context as a reset, by the kind of the cycle rather than by who began
// it; a restart cycle, by the cap or by hand, stays a context restart.
func TestResetOpeningIsSignedLikeItsCycleAndNothingStaysNothing(t *testing.T) {
	now := time.Now()
	idle := restartSession{Status: "idle"}
	for _, c := range []store.RestartCycle{
		{Finish: store.PrepareReset, Manual: true, CommandAt: now},
		{Finish: store.PrepareReset, CommandAt: now},
	} {
		const words = "Continue from the handoff, then run the suite."
		want := action.PanelMessage("session reset", words)
		if got := resetOpening(c, words); got != want {
			t.Errorf("manual=%v: opening = %q, want %q", c.Manual, got, want)
		}
		command := nextRestart(c, idle, now, now)
		if !strings.HasPrefix(command.Text, `<panel-message from="session reset">`) {
			t.Errorf("manual=%v: the command of the cycle is signed otherwise: %q", c.Manual, command.Text)
		}
		for _, empty := range []string{"", " \n"} {
			if got := resetOpening(c, empty); got != empty {
				t.Errorf("manual=%v: an opening with nothing to say became %q", c.Manual, got)
			}
		}
	}
	for _, c := range []store.RestartCycle{
		{Finish: store.PrepareRestart, Manual: true, CommandAt: now},
		{CommandAt: now},
	} {
		if got := preparationOrigin(c); got != "context restart" {
			t.Errorf("restart cycle %+v is signed %q, want context restart", c, got)
		}
		if command := nextRestart(c, idle, now, now); !strings.HasPrefix(command.Text, `<panel-message from="context restart">`) {
			t.Errorf("the command of restart cycle %+v is signed otherwise: %q", c, command.Text)
		}
	}
}

func TestImmediateResetSendsItsOpeningAsThePanelsPG(t *testing.T) {
	for _, tc := range []struct{ name, params, want string }{
		{"intent", `{"prepare":false,"intent":"Carry on with the migration"}`,
			action.PanelMessage("session reset", "Carry on with the migration")},
		{"clean", `{"prepare":false,"clean":true}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, fake, dir := restartServer(t)
			restartSnapshot(t, srv, restartSession{LiveSession: host.LiveSession{
				Name: "aacpanel-2", SessionID: switchSID, CWD: dir, Agent: schema.AgentClaude,
				Transport: "stream", HolderProtocol: stream.ResetSince,
			}, Status: "idle"}, time.Now())
			if w := post(t, srv, `{"kind":"session.reset","target":"aacpanel-2","params":`+tc.params+`}`); w.Code != http.StatusOK {
				t.Fatalf("reset: %d %s", w.Code, w.Body.String())
			}
			if req := preparationRequest(t, fake); req.Kind != action.SessionReset || req.Text != tc.want {
				t.Fatalf("reset sent %+v, want the text %q", req, tc.want)
			}
		})
	}
}

func TestSessionResetSaveReadyCycleAndConversationMovePG(t *testing.T) {
	cases := []struct {
		name      string
		agent     string
		transport string
		wantHook  bool
	}{
		{"claude-stream", schema.AgentClaude, "stream", true},
		{"claude-tmux", schema.AgentClaude, "tmux", true},
		{"codex-stream", schema.AgentCodex, "stream", false},
		{"agy-stream", schema.AgentAgy, "stream", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const oldSID = switchSID
			const newSID = "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
			const childSID = "88888888-9999-4aaa-8bbb-cccccccccccc"
			const pausedChildSID = "99999999-aaaa-4bbb-8ccc-dddddddddddd"

			srv, fake, dir := restartServer(t)
			profiles, err := srv.db.Profiles(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			project := profiles[0].Groups[0].Projects[0]
			if _, err := srv.db.SwitchTaskWriter(t.Context(), project.ID, dir, taskreg.Snapshot{}); err != nil {
				t.Fatal(err)
			}
			if _, err := srv.db.UpdateProfile(t.Context(), profiles[0].ID, store.ProfileEdit{LaunchSet: map[string]any{
				"restartIntent": "Configured fallback intent",
			}}); err != nil {
				t.Fatal(err)
			}

			sessName := "aacpanel-2"
			newSessName := sessName
			if tc.agent == schema.AgentCodex {
				sessName = "codex-0000abcd"
				newSessName = "codex-bbbbbbbb"
			}
			srv.hostName = t.Name()

			hostID, err := srv.db.HostID(t.Context(), srv.hostName)
			if err != nil {
				t.Fatal(err)
			}
			pool, err := srv.db.Pool()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx := context.Background()
				_, _ = pool.Exec(ctx, `DELETE FROM session_living WHERE host_id=$1`, hostID)
				_, _ = pool.Exec(ctx, `DELETE FROM session_pauses WHERE host_id=$1`, hostID)
				_, _ = pool.Exec(ctx, `DELETE FROM session_starts WHERE host_id=$1`, hostID)
				_, _ = pool.Exec(ctx, `DELETE FROM parent_questions WHERE conversation IN ($1,$2,$3) OR parent IN ($1,$2)`, oldSID, newSID, childSID)
				_, _ = pool.Exec(ctx, `DELETE FROM session_restarts WHERE conversation IN ($1,$2)`, oldSID, newSID)
			})
			if tc.agent == schema.AgentClaude {
				if err := srv.db.KeepSessionStart(t.Context(), hostID, sessName, store.SessionStart{Model: "opus", Effort: "high"}); err != nil {
					t.Fatal(err)
				}
			}

			now := time.Now().UTC().Truncate(time.Second)
			started := now.Add(-5 * time.Minute)
			if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-reset", now, []store.LivingSession{
				{Conversation: oldSID, Session: sessName, ProjectID: project.ID, Project: project.Name, CWD: dir, Transport: tc.transport, Agent: tc.agent},
				{Conversation: childSID, Session: "helper", ProjectID: project.ID, Project: project.Name, CWD: dir, Transport: "stream", Parent: sessName, ParentConversation: oldSID},
			}); err != nil {
				t.Fatal(err)
			}
			if err := srv.db.PutSessionPause(t.Context(), hostID, store.SessionPause{
				LivingSession: store.LivingSession{
					Conversation:       pausedChildSID,
					Session:            "sleeping-helper",
					ProjectID:          project.ID,
					Project:            project.Name,
					CWD:                dir,
					Transport:          "stream",
					Parent:             sessName,
					ParentConversation: oldSID,
					OpenedBy:           oldSID,
				},
				Snapshot:  json.RawMessage(`{"name":"sleeping-helper"}`),
				Sleeping:  true,
				CommandAt: started,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `
				INSERT INTO parent_questions (conversation, question, parent, due, answered)
				VALUES ($1, 'q-1', $2, $3, false)`,
				childSID, oldSID, now.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}

			holderProto := 0
			if tc.transport == "stream" {
				if tc.agent == schema.AgentAgy {
					holderProto = agy.ResetSince
				} else if tc.agent == "" || tc.agent == schema.AgentClaude {
					holderProto = stream.ResetSince
				}
			}
			row := restartSession{
				LiveSession: host.LiveSession{
					Name:           sessName,
					SessionID:      oldSID,
					CWD:            dir,
					Agent:          tc.agent,
					Transport:      tc.transport,
					HolderProtocol: holderProto,
					StartedAt:      started.Format(time.RFC3339Nano),
				},
				Status: "idle",
			}
			restartSnapshot(t, srv, row, now)

			// 1. Trigger session.reset via HTTP action endpoint (queues preparation cycle).
			body, _ := json.Marshal(map[string]any{"kind": string(action.SessionReset), "target": sessName, "params": map[string]any{}})
			reqHTTP := httptest.NewRequest(http.MethodPost, "/api/actions", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			srv.apiRunAction(false).ServeHTTP(rec, reqHTTP)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST session.reset = %d %s", rec.Code, rec.Body.String())
			}

			// 2. First tick sends the reset save prompt.
			if err := srv.restartOnce(t.Context(), now); err != nil {
				t.Fatal(err)
			}
			saveReq := restartRequest(t, fake)
			if saveReq.Kind != action.SessionSend || !strings.Contains(saveReq.Text, "reset this session's context") ||
				!strings.HasPrefix(saveReq.Text, `<panel-message from="session reset">`) {
				t.Fatalf("save prompt = %+v", saveReq)
			}

			// Verify restartPhase shows saving with finish="reset".
			cycles, err := srv.db.RestartCycles(t.Context())
			if err != nil || len(cycles) != 1 || cycles[0].Finish != store.PrepareReset {
				t.Fatalf("cycles after command = %+v %v", cycles, err)
			}
			phase := restartPhaseOf(cycles[0])
			if phase == nil || phase.Phase != "saving" || phase.Finish != store.PrepareReset {
				t.Fatalf("restartPhase = %+v", phase)
			}

			// 3. Agent writes a handoff and calls session_ready with its next-step intent.
			h := writeRestartHandoff(t, srv, project, oldSID, "Saved before reset", started.Add(time.Minute))
			if w := readyConversationPost(t, srv, true, oldSID, "Run the verification suite"); w.Code != http.StatusOK {
				t.Fatalf("session_ready = %d %s", w.Code, w.Body.String())
			}

			cycles, err = srv.db.RestartCycles(t.Context())
			if err != nil || len(cycles) != 1 || cycles[0].ReadyAt == nil {
				t.Fatalf("ready cycle = %+v %v", cycles, err)
			}
			afterReady := cycles[0].ReadyAt.Add(2 * time.Second)
			restartSnapshot(t, srv, row, afterReady)

			// 4. Switch fake executor to return OwnerTransfer on SessionReset, then tick.
			resetClient, resetFake := startFakeExec(t, action.Response{
				OK:        true,
				Detail:    "context reset",
				Session:   newSessName,
				Ownership: &action.OwnerTransfer{From: oldSID, Name: newSessName, Conversation: newSID},
			})
			srv.exec = resetClient
			if err := srv.restartOnce(t.Context(), afterReady); err != nil {
				t.Fatal(err)
			}
			var resetReq action.Request
			for {
				r := restartRequest(t, resetFake)
				if r.Ask == action.AskIntent {
					continue
				}
				resetReq = r
				break
			}
			if resetReq.Kind != action.SessionReset || resetReq.Conversation != oldSID || resetReq.Target != sessName {
				t.Fatalf("dispatched reset = %+v", resetReq)
			}
			// The panel composed the first message of the fresh context, so it
			// goes in the envelope of the cycle's other messages and the feed
			// draws it as the panel's, not as a bubble of the person.
			if tc.wantHook {
				if want := action.PanelMessage("session reset", "Run the verification suite"); resetReq.Text != want {
					t.Errorf("claude reset intent = %q, want the ready intent alone (the hook delivers the handoff) as %q", resetReq.Text, want)
				}
			} else {
				if !strings.HasPrefix(resetReq.Text, `<panel-message from="session reset">`) || !action.IsPanelMessage(resetReq.Text) ||
					!strings.Contains(resetReq.Text, "handoff_read key="+h.Key) || !strings.Contains(resetReq.Text, "Run the verification suite") {
					t.Errorf("non-hook agent reset intent = %q, want handoff key %s + ready intent in the panel's envelope", resetReq.Text, h.Key)
				}
			}
			var device string
			if err := pool.QueryRow(t.Context(), `SELECT device_name FROM actions WHERE kind='session.reset'
				AND params->>'conversation'=$1 ORDER BY id DESC LIMIT 1`, oldSID).Scan(&device); err != nil || device != "session reset" {
				t.Errorf("the journal signs the reset %q (%v), want session reset", device, err)
			}

			// 5. Verify DB state moved from oldSID to newSID via OwnerTransfer:
			// living row, visual child, paused child (session_pauses), and parent_questions.
			var oldLive, newLive bool
			var movedSession, childParent, childParentConv, qParent string
			if err := pool.QueryRow(t.Context(), `SELECT live FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, oldSID).Scan(&oldLive); err != nil {
				t.Fatal(err)
			}
			if oldLive {
				t.Error("old conversation stayed live in session_living")
			}
			if err := pool.QueryRow(t.Context(), `SELECT live, session FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, newSID).Scan(&newLive, &movedSession); err != nil {
				t.Fatal(err)
			}
			if !newLive || movedSession != newSessName {
				t.Errorf("new session_living = (live=%v, session=%q), want (true, %q)", newLive, movedSession, newSessName)
			}
			if err := pool.QueryRow(t.Context(), `SELECT parent, parent_conversation FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, childSID).Scan(&childParent, &childParentConv); err != nil {
				t.Fatal(err)
			}
			if childParent != newSessName || childParentConv != newSID {
				t.Errorf("visual child parent = (%q, %q), want (%q, %q)", childParent, childParentConv, newSessName, newSID)
			}
			pauses, err := srv.db.SessionPauses(t.Context(), hostID)
			if err != nil {
				t.Fatal(err)
			}
			if len(pauses) != 1 || pauses[0].OpenedBy != newSID || pauses[0].ParentConversation != newSID || pauses[0].Parent != newSessName {
				t.Errorf("paused child after reset = %+v, want openedBy=%s parentConv=%s parent=%s", pauses, newSID, newSID, newSessName)
			}
			if err := pool.QueryRow(t.Context(), `SELECT parent FROM parent_questions WHERE question='q-1'`).Scan(&qParent); err != nil {
				t.Fatal(err)
			}
			if qParent != newSID {
				t.Errorf("parent_questions parent = %q, want %q", qParent, newSID)
			}
			if tc.agent == schema.AgentClaude {
				kept, err := srv.db.SessionStartOf(t.Context(), hostID, sessName)
				if err != nil || kept.Model != "opus" || kept.Effort != "high" {
					t.Errorf("session_starts did not survive reset: %+v %v", kept, err)
				}
			}
			// A subsequent tick must not re-reset!
			if err := srv.restartOnce(t.Context(), afterReady.Add(2*time.Second)); err != nil {
				t.Fatal(err)
			}
			noRestartRequest(t, resetFake)
		})
	}
}

func TestClearCommandTransfersServiceConversationStatePG(t *testing.T) {
	const oldSID = switchSID
	const newSID = "99999999-aaaa-4bbb-8ccc-dddddddddddd"

	srv, _, dir := restartServer(t)
	if srv.hostName == "" {
		srv.hostName = "test-host"
	}
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM session_living WHERE host_id=$1`, hostID)
	})
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-clear", now, []store.LivingSession{
		{Conversation: oldSID, Session: "aacpanel-2", CWD: dir, Transport: "stream"},
	}); err != nil {
		t.Fatal(err)
	}
	row := restartSession{
		LiveSession: host.LiveSession{Name: "aacpanel-2", SessionID: oldSID, CWD: dir, Transport: "stream"},
		Status:      "idle",
	}
	restartSnapshot(t, srv, row, now)

	client, _ := startFakeExec(t, action.Response{
		OK:        true,
		Detail:    "cleared",
		Ownership: &action.OwnerTransfer{From: oldSID, Name: "aacpanel-2", Conversation: newSID},
	})
	srv.exec = client

	body, _ := json.Marshal(map[string]any{
		"kind":   string(action.SessionCommand),
		"target": "aacpanel-2",
		"params": map[string]any{"command": "clear"},
	})
	reqHTTP := httptest.NewRequest(http.MethodPost, "/api/actions", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	srv.apiRunAction(false).ServeHTTP(rec, reqHTTP)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /clear = %d %s", rec.Code, rec.Body.String())
	}
	var oldLive, newLive bool
	if err := pool.QueryRow(t.Context(), `SELECT live FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, oldSID).Scan(&oldLive); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT live FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, newSID).Scan(&newLive); err != nil {
		t.Fatal(err)
	}
	if oldLive || !newLive {
		t.Fatalf("/clear did not migrate session_living: oldLive=%v newLive=%v", oldLive, newLive)
	}
}

func TestPausedSaveAndCloseDoesNotDeadlockAndPrepareSkipsPauseMuPG(t *testing.T) {
	srv, _, dir := restartServer(t)
	srv.hostName = t.Name()
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM session_pauses WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM session_restarts WHERE conversation=$1`, switchSID)
	})

	now := time.Now().UTC().Truncate(time.Second)
	row := restartSession{
		LiveSession: host.LiveSession{
			Name:           "aacpanel-2",
			SessionID:      switchSID,
			CWD:            dir,
			Agent:          schema.AgentClaude,
			Transport:      "stream",
			HolderProtocol: stream.ResetSince,
			StartedAt:      now.Add(-time.Minute).Format(time.RFC3339Nano),
		},
		Status: "idle",
	}
	restartSnapshot(t, srv, row, now)

	// Put the live stream session in session_pauses (paused, not sleeping yet):
	// pausedAction acquires pauseMu and calls runAction -> prepareSession for
	// session.close(prepare:true). Taking pauseMu inside prepareSession would deadlock.
	if err := srv.db.PutSessionPause(t.Context(), hostID, store.SessionPause{
		LivingSession: store.LivingSession{
			Conversation: switchSID,
			Session:      "aacpanel-2",
			CWD:          dir,
			Transport:    "stream",
		},
		Snapshot:  json.RawMessage(`{"session":"aacpanel-2"}`),
		Sleeping:  false,
		CommandAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	post := func(kind action.Kind, params map[string]any) <-chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			body, _ := json.Marshal(map[string]any{"kind": string(kind), "target": "aacpanel-2", "params": params})
			req := httptest.NewRequest(http.MethodPost, "/api/actions", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			srv.apiRunAction(false).ServeHTTP(rec, req)
			done <- rec
		}()
		return done
	}

	select {
	case rec := <-post(action.SessionClose, map[string]any{"prepare": true}):
		if rec.Code != http.StatusOK {
			t.Fatalf("paused Save and close = %d %s", rec.Code, rec.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("paused Save and close deadlocked on pauseMu")
	}

	// Mark close cycle done, then hold pauseMu (simulating a long restartOnce delivery)
	// and prove prepareSession for session.reset still responds immediately without 504.
	if _, err := pool.Exec(t.Context(), `UPDATE session_restarts SET done=true WHERE conversation=$1`, switchSID); err != nil {
		t.Fatal(err)
	}
	srv.pauseMu.Lock()
	resetCh := post(action.SessionReset, map[string]any{})
	select {
	case rec := <-resetCh:
		srv.pauseMu.Unlock()
		if rec.Code != http.StatusOK {
			t.Fatalf("prepareSession while pauseMu held = %d %s", rec.Code, rec.Body.String())
		}
	case <-time.After(2 * time.Second):
		srv.pauseMu.Unlock()
		t.Fatal("prepareSession blocked behind pauseMu")
	}
}

func TestResetAndRestartPreparationMutuallyRefuseAndBlockCapRestartRacePG(t *testing.T) {
	srv, _, dir := restartServer(t)
	now := time.Now().UTC().Truncate(time.Second)
	row := restartSession{
		LiveSession: host.LiveSession{
			Name:           "aacpanel-2",
			SessionID:      switchSID,
			CWD:            dir,
			Agent:          schema.AgentClaude,
			Transport:      "stream",
			HolderProtocol: stream.ResetSince,
			StartedAt:      now.Add(-time.Minute).Format(time.RFC3339Nano),
		},
		Status: "idle",
	}
	restartSnapshot(t, srv, row, now)

	postAction := func(kind action.Kind, params map[string]any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"kind": string(kind), "target": "aacpanel-2", "params": params})
		req := httptest.NewRequest(http.MethodPost, "/api/actions", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		srv.apiRunAction(false).ServeHTTP(rec, req)
		return rec
	}

	if rec := postAction(action.SessionReset, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("POST session.reset = %d %s", rec.Code, rec.Body.String())
	}

	// 1. Atomic DB mutual exclusion: a concurrent cap restart in restartOnce must
	// not overwrite or start on top of the active manual reset preparation.
	started, err := srv.db.BeginCapRestart(t.Context(), store.RestartCycle{
		Conversation: switchSID,
		Session:      "aacpanel-2",
		CommandAt:    now,
		Finish:       store.PrepareRestart,
	})
	if err != nil {
		t.Fatal(err)
	}
	if started {
		t.Fatal("BeginCapRestart overwrote an active manual reset preparation")
	}

	// 2. While a reset is pending, prepared restart is refused and finish stays "reset".
	if rec := postAction(action.SessionRestart, map[string]any{"prepare": true}); rec.Code == http.StatusOK {
		t.Fatalf("restart preparation succeeded while reset was pending: %s", rec.Body.String())
	}
	cycles, err := srv.db.RestartCycles(t.Context())
	if err != nil || len(cycles) != 1 || cycles[0].Finish != store.PrepareReset || cycles[0].Done {
		t.Fatalf("cycle after refused restart = %+v %v", cycles, err)
	}

	// 3. Reverse direction: when a prepared restart is pending, reset preparation is refused.
	cycles[0].Done = true
	if err := srv.db.KeepRestartCycle(t.Context(), cycles[0]); err != nil {
		t.Fatal(err)
	}
	// Once done, BeginCapRestart can claim the conversation again.
	started, err = srv.db.BeginCapRestart(t.Context(), store.RestartCycle{
		Conversation: switchSID,
		Session:      "aacpanel-2",
		CommandAt:    now.Add(time.Second),
		Finish:       store.PrepareRestart,
	})
	if err != nil || !started {
		t.Fatalf("BeginCapRestart on done row = (%v, %v), want (true, nil)", started, err)
	}
	// While that automatic cap restart is active, a manual reset preparation is refused.
	if rec := postAction(action.SessionReset, map[string]any{}); rec.Code == http.StatusOK {
		t.Fatalf("reset preparation succeeded while cap restart was pending: %s", rec.Body.String())
	}
	cycles, err = srv.db.RestartCycles(t.Context())
	if err != nil || len(cycles) != 1 || cycles[0].Finish != store.PrepareRestart || cycles[0].Done {
		t.Fatalf("cycle after refused reset = %+v %v", cycles, err)
	}
}

func TestResetAndConvertPreparationMutuallyExclusivePG(t *testing.T) {
	ctx := t.Context()
	sc := newAgyScene(t)
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentAgy, sc.workAgy1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.UpdateProject(ctx, sc.workProject, store.ProjectEdit{Launch: json.RawMessage(`{"agent":"claude"}`)}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	row := restartSession{
		LiveSession: host.LiveSession{
			Name:           "work-app",
			SessionID:      agyConvWork,
			CWD:            sc.workDir,
			Transport:      "stream",
			HolderProtocol: stream.ResetSince,
			StartedAt:      now.Add(-time.Minute).Format(time.RFC3339Nano),
		},
		Status: "idle",
	}
	restartSnapshot(t, sc.srv, row, now)

	postAction := func(kind action.Kind, params map[string]any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"kind": string(kind), "target": "work-app", "params": params})
		req := httptest.NewRequest(http.MethodPost, "/api/actions", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		sc.srv.apiRunAction(false).ServeHTTP(rec, req)
		return rec
	}

	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	clean := func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM session_converts WHERE conversation = $1`, agyConvWork)
		_, _ = pool.Exec(bg, `DELETE FROM session_restarts WHERE conversation = $1`, agyConvWork)
	}
	clean()
	t.Cleanup(clean)

	cycleFor := func(conv string) store.RestartCycle {
		t.Helper()
		cycles, err := sc.srv.db.RestartCycles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cycles {
			if c.Conversation == conv {
				return c
			}
		}
		t.Fatalf("no restart cycle for %s in %+v", conv, cycles)
		return store.RestartCycle{}
	}

	// 1. Convert active -> reset preparation refused, and BeginCapRestart cannot overwrite it.
	if rec := postAction(action.SessionConvert, map[string]any{"agent": schema.AgentAgy}); rec.Code != http.StatusOK {
		t.Fatalf("POST session.convert = %d %s", rec.Code, rec.Body.String())
	}
	if rec := postAction(action.SessionReset, map[string]any{}); rec.Code != http.StatusInternalServerError {
		t.Fatalf("POST session.reset while convert active = %d %q, want 500 from preparation refusal", rec.Code, rec.Body.String())
	}
	var resetErr string
	if err := pool.QueryRow(ctx, `SELECT error FROM actions WHERE kind = $1 ORDER BY id DESC LIMIT 1`, string(action.SessionReset)).Scan(&resetErr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resetErr, "already preparing for another action") {
		t.Fatalf("journaled reset error = %q, want already preparing for another action", resetErr)
	}
	started, err := sc.srv.db.BeginCapRestart(ctx, store.RestartCycle{
		Conversation: agyConvWork,
		Session:      "work-app",
		CommandAt:    now.Add(time.Second),
		Finish:       store.PrepareRestart,
	})
	if err != nil {
		t.Fatal(err)
	}
	if started {
		t.Fatal("BeginCapRestart overwrote an active convert cycle")
	}
	c := cycleFor(agyConvWork)
	if c.Finish != store.PrepareConvert || c.Done {
		t.Fatalf("cycle after refused reset and cap restart = %+v", c)
	}
	converts, err := sc.srv.db.ConvertTargets(ctx)
	if err != nil || converts[agyConvWork].TargetAgent != schema.AgentAgy {
		t.Fatalf("session_converts after refused reset = %+v %v", converts, err)
	}

	// 2. Finish convert, start reset -> convert preparation refused.
	c.Done = true
	if err := sc.srv.db.KeepRestartCycle(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := sc.srv.db.ClearConvert(ctx, agyConvWork); err != nil {
		t.Fatal(err)
	}
	if rec := postAction(action.SessionReset, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("POST session.reset = %d %s", rec.Code, rec.Body.String())
	}
	if rec := postAction(action.SessionConvert, map[string]any{"agent": schema.AgentAgy}); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already preparing for another action") {
		t.Fatalf("POST session.convert while reset active = %d %q, want 409 for active preparation", rec.Code, rec.Body.String())
	}
	c = cycleFor(agyConvWork)
	if c.Finish != store.PrepareReset || c.Done {
		t.Fatalf("cycle after refused convert = %+v", c)
	}
	converts, err = sc.srv.db.ConvertTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := converts[agyConvWork]; exists {
		t.Fatalf("refused convert left session_converts row for %s: %+v", agyConvWork, converts[agyConvWork])
	}
}

func TestResetPreparationRefusesOldHolderProtocolBeforeSaveCyclePG(t *testing.T) {
	cases := []struct {
		name  string
		agent string
		proto int
		want  string
	}{
		{"claude protocol 2", schema.AgentClaude, 2, "older stream holder"},
		{"claude protocol missing", schema.AgentClaude, 0, "older stream holder"},
		{"agy protocol 1", schema.AgentAgy, 1, "older Gemini holder"},
		{"agy protocol missing", schema.AgentAgy, 0, "older Gemini holder"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, dir := restartServer(t)
			now := time.Now().UTC().Truncate(time.Second)
			row := restartSession{
				LiveSession: host.LiveSession{
					Name:           "aacpanel-2",
					SessionID:      switchSID,
					CWD:            dir,
					Agent:          tc.agent,
					Transport:      "stream",
					HolderProtocol: tc.proto,
					StartedAt:      now.Add(-time.Minute).Format(time.RFC3339Nano),
				},
				Status: "idle",
			}
			restartSnapshot(t, srv, row, now)

			body, _ := json.Marshal(map[string]any{"kind": string(action.SessionReset), "target": "aacpanel-2", "params": map[string]any{}})
			req := httptest.NewRequest(http.MethodPost, "/api/actions", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			srv.apiRunAction(false).ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("POST session.reset = %d %q, want 409 containing %q", rec.Code, rec.Body.String(), tc.want)
			}
			cycles, err := srv.db.RestartCycles(t.Context())
			if err != nil || len(cycles) != 0 {
				t.Fatalf("refused old-holder reset still queued a save cycle: %+v %v", cycles, err)
			}
		})
	}
}

func TestKeepLivingHealsSwitchedFromConversationIdempotentlyPG(t *testing.T) {
	const oldSID = switchSID
	const newSID = "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
	const pausedChildSID = "99999999-aaaa-4bbb-8ccc-dddddddddddd"

	srv, _, dir := restartServer(t)
	srv.hostName = t.Name()
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM session_living WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_pauses WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_restarts WHERE conversation IN ($1,$2)`, oldSID, newSID)
	})

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-heal", now.Add(-time.Minute), []store.LivingSession{
		{Conversation: oldSID, Session: "aacpanel-2", CWD: dir, Transport: "stream"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.PutSessionPause(t.Context(), hostID, store.SessionPause{
		LivingSession: store.LivingSession{
			Conversation:       pausedChildSID,
			Session:            "sleeping-child",
			CWD:                dir,
			Transport:          "stream",
			Parent:             "aacpanel-2",
			ParentConversation: oldSID,
			OpenedBy:           oldSID,
		},
		Snapshot:  json.RawMessage(`{"session":"sleeping-child"}`),
		Sleeping:  true,
		CommandAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.BeginPreparation(t.Context(), oldSID, "aacpanel-2", store.PrepareReset, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Host snapshot shows the holder switched to newSID with SwitchedFrom=oldSID
	// (e.g. after a late switch whose executor reply timed out).
	raw, err := json.Marshal(map[string]any{
		"bootId":     "boot-heal",
		"at":         now.Unix(),
		"sessionsAt": now.Unix(),
		"sessions": []map[string]any{{
			"session":        "aacpanel-2",
			"sessionId":      newSID,
			"switchedFrom":   oldSID,
			"cwd":            dir,
			"transport":      "stream",
			"holderProtocol": stream.ResetSince,
			"status":         "idle",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.host = host.NewReader(snapshotWith(t, string(raw)))

	if err := srv.keepLiving(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	// Second tick is an idempotent no-op.
	if err := srv.keepLiving(t.Context(), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	var oldLive, newLive bool
	if err := pool.QueryRow(t.Context(), `SELECT live FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, oldSID).Scan(&oldLive); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT live FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, newSID).Scan(&newLive); err != nil {
		t.Fatal(err)
	}
	if oldLive || !newLive {
		t.Errorf("session_living not healed: oldLive=%v newLive=%v", oldLive, newLive)
	}
	pauses, err := srv.db.SessionPauses(t.Context(), hostID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pauses) != 1 || pauses[0].OpenedBy != newSID || pauses[0].ParentConversation != newSID {
		t.Errorf("paused child not healed: %+v, want openedBy/parentConv=%s", pauses, newSID)
	}
	var resetDone bool
	if err := pool.QueryRow(t.Context(), `SELECT done FROM session_restarts WHERE conversation=$1`, oldSID).Scan(&resetDone); err != nil {
		t.Fatal(err)
	}
	if !resetDone {
		t.Error("old reset cycle was not closed during switchedFrom healing")
	}
}

func TestKeepLivingHealIsPersistentAcrossRestartsAndSkipsLiveOrResumedSourcePG(t *testing.T) {
	const (
		oldSID        = switchSID
		newSID        = "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
		liveOldSID    = "11111111-aaaa-4111-8111-aaaaaaaaaaaa"
		liveNewSID    = "22222222-bbbb-4222-8222-bbbbbbbbbbbb"
		resumedOldSID = "33333333-cccc-4333-8333-cccccccccccc"
		resumedNewSID = "44444444-dddd-4444-8444-dddddddddddd"
		peerSID       = "55555555-eeee-4555-8555-eeeeeeeeeeee"
		pausedA       = "66666666-ffff-4666-8666-ffffffffffff"
		pausedAfter   = "66666666-ffff-4666-8666-fffffffffffe"
		actAskA       = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb1"
		actCallA      = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb2"
		actAskLive    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb3"
		actCallLive   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb4"
		actAskResumed = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb5"
		actCallResume = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb6"
	)

	srv, _, dir := restartServer(t)
	srv.hostName = t.Name()
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM session_switches WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_living WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_pauses WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM parent_questions WHERE conversation IN ($1,$2,$3,$4,$5,$6)`,
			oldSID, newSID, liveOldSID, liveNewSID, resumedOldSID, resumedNewSID)
		_, _ = pool.Exec(ctx, `DELETE FROM acts WHERE id IN ($1,$2,$3,$4,$5,$6)`,
			actAskA, actCallA, actAskLive, actCallLive, actAskResumed, actCallResume)
		_, _ = pool.Exec(ctx, `DELETE FROM session_restarts WHERE conversation IN ($1,$2,$3,$4,$5,$6)`,
			oldSID, newSID, liveOldSID, liveNewSID, resumedOldSID, resumedNewSID)
	})

	now := time.Now().UTC().Truncate(time.Second)
	switchedAt := now.Add(-time.Minute)

	// 1. Heal oldSID -> newSID once, recording the switch persistently in session_switches.
	// Also seed liveOldSID BEFORE switchedAt so only the live-in-snapshot check protects it.
	if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-persist", switchedAt.Add(-time.Minute), []store.LivingSession{
		{Conversation: oldSID, Session: "aacpanel-2", CWD: dir, Transport: "stream"},
		{Conversation: liveOldSID, Session: "live-a", CWD: dir, Transport: "stream"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.PutSessionPause(t.Context(), hostID, store.SessionPause{
		LivingSession: store.LivingSession{
			Conversation: pausedA, Session: "child-a", CWD: dir, Transport: "stream",
			Parent: "aacpanel-2", ParentConversation: oldSID, OpenedBy: oldSID,
		},
		Snapshot: json.RawMessage(`{"session":"child-a"}`), Sleeping: true, CommandAt: switchedAt.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	snapOf := func(at time.Time, rows []map[string]any) *host.Reader {
		raw, err := json.Marshal(map[string]any{
			"bootId": "boot-persist", "at": at.Unix(), "sessionsAt": at.Unix(), "sessions": rows,
		})
		if err != nil {
			t.Fatal(err)
		}
		return host.NewReader(snapshotWith(t, string(raw)))
	}
	srv.host = snapOf(now, []map[string]any{{
		"session": "aacpanel-2", "sessionId": newSID, "switchedFrom": oldSID,
		"switchedAt": switchedAt.Format(time.RFC3339Nano), "cwd": dir, "transport": "stream", "status": "idle",
	}})
	if err := srv.keepLiving(t.Context(), now); err != nil {
		t.Fatal(err)
	}

	// 2. Simulate service restart (brand-new Server with empty memory):
	// - oldSID is already healed in session_switches (no switchedAt on the replay
	//   snapshot so only persistent session_switches protects its acts/questions/pauses);
	// - liveOldSID has acts/living strictly BEFORE switchedAt (never healed), so only
	//   its presence as live in the same snapshot protects it;
	// - resumedOldSID is absent from the snapshot and never healed, but ran AFTER
	//   switchedAt, so only the ran-after-switch check protects it.
	freshSrv := &Server{db: srv.db, hostName: srv.hostName}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, created_at)
		VALUES ($1, $3, 'resumed-a', 'ask',  'open', 'Fresh ask',  '{}', $4),
		       ($2, $3, 'resumed-a', 'call', 'open', 'Fresh call', '{}', $4)`,
		actAskA, actCallA, oldSID, switchedAt.Add(-10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO parent_questions (conversation, question, parent, due, answered)
		VALUES ($1, 'q-fresh-a', $2, $3, false)`, oldSID, peerSID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.PutSessionPause(t.Context(), hostID, store.SessionPause{
		LivingSession: store.LivingSession{
			Conversation: pausedAfter, Session: "child-after", CWD: dir, Transport: "stream",
			Parent: "resumed-a", ParentConversation: oldSID, OpenedBy: oldSID,
		},
		Snapshot: json.RawMessage(`{"session":"child-after"}`), Sleeping: true, CommandAt: switchedAt.Add(-10 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-persist", now.Add(10*time.Second), []store.LivingSession{
		{Conversation: resumedOldSID, Session: "resumed-b", CWD: dir, Transport: "stream"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, created_at)
		VALUES ($1, $5, 'live-a',    'ask',  'open', 'Live ask',     '{}', $7),
		       ($2, $5, 'live-a',    'call', 'open', 'Live call',    '{}', $7),
		       ($3, $6, 'resumed-b', 'ask',  'open', 'Resumed ask',  '{}', $8),
		       ($4, $6, 'resumed-b', 'call', 'open', 'Resumed call', '{}', $8)`,
		actAskLive, actCallLive, actAskResumed, actCallResume, liveOldSID, resumedOldSID,
		switchedAt.Add(-30*time.Second), now.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO parent_questions (conversation, question, parent, due, answered)
		VALUES ($1, 'q-live-a', $2, $3, false)`, liveOldSID, peerSID, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}

	afterRestart := now.Add(20 * time.Second)
	freshSrv.host = snapOf(afterRestart, []map[string]any{
		{
			"session": "aacpanel-2", "sessionId": newSID, "switchedFrom": oldSID,
			"cwd": dir, "transport": "stream", "status": "idle",
		},
		{
			"session": "live-a", "sessionId": liveOldSID, "cwd": dir, "transport": "stream", "status": "idle",
		},
		{
			"session": "live-b", "sessionId": liveNewSID, "switchedFrom": liveOldSID,
			"switchedAt": switchedAt.Format(time.RFC3339Nano), "cwd": dir, "transport": "stream", "status": "idle",
		},
		{
			"session": "resumed-new", "sessionId": resumedNewSID, "switchedFrom": resumedOldSID,
			"switchedAt": switchedAt.Format(time.RFC3339Nano), "cwd": dir, "transport": "stream", "status": "idle",
		},
	})
	if err := freshSrv.keepLiving(t.Context(), afterRestart); err != nil {
		t.Fatal(err)
	}

	// Verify none of the three sources had their acts, questions, pauses or live state touched.
	for label, want := range map[string]struct {
		id    string
		conv  string
		state string
	}{
		"healed oldSID ask":  {actAskA, oldSID, "open"},
		"healed oldSID call": {actCallA, oldSID, "open"},
		"liveOldSID ask":     {actAskLive, liveOldSID, "open"},
		"liveOldSID call":    {actCallLive, liveOldSID, "open"},
		"resumedOldSID ask":  {actAskResumed, resumedOldSID, "open"},
		"resumedOldSID call": {actCallResume, resumedOldSID, "open"},
	} {
		var conv, state string
		if err := pool.QueryRow(t.Context(), `SELECT conversation, state FROM acts WHERE id=$1`, want.id).Scan(&conv, &state); err != nil {
			t.Fatalf("%s query: %v", label, err)
		}
		if conv != want.conv || state != want.state {
			t.Errorf("%s = (%q, %q), want (%q, %q)", label, conv, state, want.conv, want.state)
		}
	}
	for label, q := range map[string]string{"healed oldSID question": "q-fresh-a", "liveOldSID question": "q-live-a"} {
		var answered bool
		if err := pool.QueryRow(t.Context(), `SELECT answered FROM parent_questions WHERE question=$1`, q).Scan(&answered); err != nil {
			t.Fatal(err)
		}
		if answered {
			t.Errorf("%s was closed by replay/live heal", label)
		}
	}
	pauses, err := srv.db.SessionPauses(t.Context(), hostID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pauses {
		if p.Conversation == pausedAfter && (p.OpenedBy != oldSID || p.ParentConversation != oldSID) {
			t.Errorf("paused child created after heal was moved across restart: %+v", p)
		}
	}
	var liveOldAlive bool
	if err := pool.QueryRow(t.Context(), `SELECT live FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, liveOldSID).Scan(&liveOldAlive); err != nil {
		t.Fatal(err)
	}
	if !liveOldAlive {
		t.Error("liveOldSID present in the same snapshot was marked live=false")
	}
}

func TestDirectClearCommandHoldsPauseMuThroughTransferPG(t *testing.T) {
	const oldSID = switchSID
	const newSID = "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
	const pausedChildSID = "99999999-aaaa-4bbb-8ccc-dddddddddddd"

	srv, _, dir := restartServer(t)
	srv.hostName = t.Name()
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM session_switches WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_living WHERE host_id=$1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_pauses WHERE host_id=$1`, hostID)
	})

	now := time.Now().UTC().Truncate(time.Second)
	if err := srv.db.PutSessionPause(t.Context(), hostID, store.SessionPause{
		LivingSession: store.LivingSession{
			Conversation: pausedChildSID, Session: "sleeping-child", CWD: dir, Transport: "stream",
			Parent: "aacpanel-2", ParentConversation: oldSID, OpenedBy: oldSID,
		},
		Snapshot: json.RawMessage(`{"session":"sleeping-child"}`), Sleeping: true, CommandAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	clearClient, clearFake := startFakeExec(t, action.Response{
		OK:        true,
		Detail:    "cleared",
		Ownership: &action.OwnerTransfer{From: oldSID, Name: "aacpanel-2", Conversation: newSID},
	})
	srv.exec = clearClient

	srv.pauseMu.Lock()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		body, _ := json.Marshal(map[string]any{
			"kind":   string(action.SessionCommand),
			"target": "aacpanel-2",
			"params": map[string]any{"command": "clear"},
		})
		req := httptest.NewRequest(http.MethodPost, "/api/actions", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		srv.apiRunAction(false).ServeHTTP(rec, req)
		done <- rec
	}()

	select {
	case req := <-clearFake.got:
		srv.pauseMu.Unlock()
		t.Fatalf("direct /clear reached executor while pauseMu was held: %+v", req)
	case <-time.After(100 * time.Millisecond):
	}

	srv.pauseMu.Unlock()
	select {
	case req := <-clearFake.got:
		if req.Kind != action.SessionCommand || req.Command == nil || req.Command.Name != "clear" {
			t.Fatalf("unexpected executor request: %+v", req)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("direct /clear never reached executor after pauseMu unlock")
	}
	select {
	case rec := <-done:
		if rec.Code != http.StatusOK {
			t.Fatalf("direct /clear HTTP = %d %s", rec.Code, rec.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("direct /clear HTTP handler did not return")
	}

	pauses, err := srv.db.SessionPauses(t.Context(), hostID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pauses) != 1 || pauses[0].OpenedBy != newSID || pauses[0].ParentConversation != newSID {
		t.Errorf("paused child did not move after direct /clear: %+v, want %s", pauses, newSID)
	}
}
