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
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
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
			if err := srv.db.KeepLiving(t.Context(), hostID, "boot-reset", now, []store.LivingSession{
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

			row := restartSession{
				LiveSession: host.LiveSession{
					Name:      sessName,
					SessionID: oldSID,
					CWD:       dir,
					Agent:     tc.agent,
					Transport: tc.transport,
					StartedAt: started.Format(time.RFC3339Nano),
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
			if saveReq.Kind != action.SessionSend || !strings.Contains(saveReq.Text, "reset this session's context") {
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
			if tc.wantHook {
				if resetReq.Text != "Run the verification suite" {
					t.Errorf("claude reset intent = %q, want clean ready intent (hook delivers handoff)", resetReq.Text)
				}
			} else {
				if !strings.Contains(resetReq.Text, "handoff_read key="+h.Key) || !strings.Contains(resetReq.Text, "Run the verification suite") {
					t.Errorf("non-hook agent reset intent = %q, want handoff key %s + ready intent", resetReq.Text, h.Key)
				}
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
	if err := srv.db.KeepLiving(t.Context(), hostID, "boot-clear", now, []store.LivingSession{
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

func TestResetAndRestartPreparationMutuallyRefuseAndRespectPauseMuPG(t *testing.T) {
	srv, _, dir := restartServer(t)
	now := time.Now().UTC().Truncate(time.Second)
	row := restartSession{
		LiveSession: host.LiveSession{
			Name:      "aacpanel-2",
			SessionID: switchSID,
			CWD:       dir,
			Agent:     schema.AgentClaude,
			Transport: "stream",
			StartedAt: now.Add(-time.Minute).Format(time.RFC3339Nano),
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

	// 1. Holding pauseMu blocks prepareSession for session.reset until released,
	// preventing an automatic cap restart in restartOnce from racing with it.
	srv.pauseMu.Lock()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- postAction(action.SessionReset, map[string]any{})
	}()
	select {
	case rec := <-done:
		srv.pauseMu.Unlock()
		t.Fatalf("prepareSession ran while pauseMu was held: status=%d body=%s", rec.Code, rec.Body.String())
	case <-time.After(150 * time.Millisecond):
	}
	srv.pauseMu.Unlock()
	rec := <-done
	if rec.Code != http.StatusOK {
		t.Fatalf("POST session.reset after pauseMu release = %d %s", rec.Code, rec.Body.String())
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
	if rec := postAction(action.SessionRestart, map[string]any{"prepare": true}); rec.Code != http.StatusOK {
		t.Fatalf("POST session.restart prepare = %d %s", rec.Code, rec.Body.String())
	}
	if rec := postAction(action.SessionReset, map[string]any{}); rec.Code == http.StatusOK {
		t.Fatalf("reset preparation succeeded while restart was pending: %s", rec.Body.String())
	}
	cycles, err = srv.db.RestartCycles(t.Context())
	if err != nil || len(cycles) != 1 || cycles[0].Finish != store.PrepareRestart || cycles[0].Done {
		t.Fatalf("cycle after refused reset = %+v %v", cycles, err)
	}
}
