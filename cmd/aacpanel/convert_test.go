package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
	"aacpanel/internal/taskreg"
)

func TestConvertCycleAllThreeTransitionsPG(t *testing.T) {
	ctx := t.Context()
	sc := newAgyScene(t)

	// Bind a Codex account and an Agy account to work-app alongside its bound
	// Claude account, and configure distinct models for all three agents on the map.
	codexAgent := schema.AgentCodex
	cxName := "cx1"
	cxAcc, _, err := sc.srv.db.CreateAccount(ctx, sc.workContour, store.AccountEdit{Agent: &codexAgent, Name: &cxName})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentCodex, cxAcc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentAgy, sc.workAgy1.ID); err != nil {
		t.Fatal(err)
	}
	launch := json.RawMessage(`{"agent":"claude","model":"opus","codexModel":"gpt-5.5","agyModel":"gemini-4-pro","intent":"brand new project prompt"}`)
	if _, err := sc.srv.db.UpdateProject(ctx, sc.workProject, store.ProjectEdit{Launch: launch}); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.SwitchTaskWriter(ctx, sc.workProject, sc.workDir, taskreg.Snapshot{}); err != nil {
		t.Fatal(err)
	}

	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		fromAgent   string
		toAgent     string
		liveName    string
		liveTitle   string
		wantSession string
		oldConv     string
		newConv     string
		viaMCP      bool
		wantAccount action.AccountRef
		wantModelK  string
		wantModelV  string
	}{
		{
			name:        "Claude to Codex",
			fromAgent:   "",
			toAgent:     schema.AgentCodex,
			liveName:    "work-app",
			wantSession: "work-app",
			oldConv:     "10000000-0000-4000-8000-000000000001",
			newConv:     "20000000-0000-4000-8000-000000000001",
			wantAccount: action.AccountRef{Contour: "work", Agent: schema.AgentCodex, Name: "cx1"},
			wantModelK:  "codexModel",
			wantModelV:  "gpt-5.5",
		},
		{
			name:        "Codex to Gemini",
			fromAgent:   schema.AgentCodex,
			toAgent:     schema.AgentAgy,
			liveName:    "codex-00000002",
			liveTitle:   "work-app",
			wantSession: "work-app",
			oldConv:     "10000000-0000-4000-8000-000000000002",
			newConv:     "20000000-0000-4000-8000-000000000002",
			viaMCP:      true,
			wantAccount: action.AccountRef{Contour: "work", Agent: schema.AgentAgy, Name: "g1"},
			wantModelK:  "agyModel",
			wantModelV:  "gemini-4-pro",
		},
		{
			name:        "Gemini to Claude",
			fromAgent:   schema.AgentAgy,
			toAgent:     schema.AgentClaude,
			liveName:    "work-app",
			wantSession: "work-app",
			oldConv:     "10000000-0000-4000-8000-000000000003",
			newConv:     "20000000-0000-4000-8000-000000000003",
			wantAccount: action.AccountRef{Contour: "work", Agent: schema.AgentClaude, Name: "cl1"},
			wantModelK:  "model",
			wantModelV:  "opus",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, "DELETE FROM session_converts; DELETE FROM session_restarts; DELETE FROM session_finalizations; DELETE FROM session_pauses"); err != nil {
				t.Fatal(err)
			}
			// Seed a sleeping child owned by oldConv to confirm PassPauseOwners runs on SessionConvert.
			hostID, err := sc.srv.db.HostID(ctx, sc.srv.hostName)
			if err != nil {
				t.Fatal(err)
			}
			childConv := "99999999-9999-4999-8999-" + tc.oldConv[len(tc.oldConv)-12:]
			if err := sc.srv.db.PutSessionPause(ctx, hostID, store.SessionPause{
				LivingSession: store.LivingSession{
					Conversation: childConv, Session: "helper", CWD: sc.workDir,
					OpenedBy: tc.oldConv, Parent: tc.liveName, ParentConversation: tc.oldConv,
				},
				Snapshot:  json.RawMessage(`{}`),
				CommandAt: time.Now(),
			}); err != nil {
				t.Fatal(err)
			}

			sc.fake.resp = action.Response{OK: true, Detail: "sent"}

			now := time.Now().Truncate(time.Millisecond)
			started := now.Add(-10 * time.Minute)
			row := restartSession{
				LiveSession: host.LiveSession{
					Name:      tc.liveName,
					Title:     tc.liveTitle,
					SessionID: tc.oldConv,
					CWD:       sc.workDir,
					Agent:     tc.fromAgent,
					Transport: "stream",
					Parent:    &host.SessionRef{Session: "lead"},
					StartedAt: started.UTC().Format(time.RFC3339Nano),
				},
				Status:   "idle",
				StatusAt: now.Add(-time.Minute).UnixMilli(),
			}
			restartSnapshot(t, sc.srv, row, now)

			// Step 1: queue conversion (from UI by target, or from MCP by conversation).
			var body string
			if tc.viaMCP {
				body = `{"kind":"session.convert","target":"","params":{"agent":"` + tc.toAgent + `","conversation":"` + tc.oldConv + `"}}`
			} else {
				body = `{"kind":"session.convert","target":"` + tc.liveName + `","params":{"agent":"` + tc.toAgent + `"}}`
			}
			if w := post(t, sc.srv, body); w.Code != http.StatusOK {
				t.Fatalf("prepareConvert: %d %s", w.Code, w.Body.String())
			}

			// First tick sends the save-handoff command.
			if err := sc.srv.restartOnce(ctx, now); err != nil {
				t.Fatal(err)
			}
			cmdReq := asked(t, sc.fake, action.SessionSend)
			if cmdReq.Target != tc.liveName || !strings.Contains(cmdReq.Text, `from="`+action.PanelSessionConvert+`"`) || !strings.Contains(cmdReq.Text, "handoff_write") {
				t.Fatalf("unexpected save command: %+v", cmdReq)
			}

			// hostSnapshot reports finish="convert" during saving.
			snapRaw, err := sc.srv.hostSnapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(snapRaw), `"finish":"convert"`) {
				t.Errorf("hostSnapshot did not report finish=convert: %s", snapRaw)
			}

			// Session writes a handoff and calls session_ready.
			h, err := sc.srv.db.WriteHandoff(ctx, sc.workProject, taskreg.Actor{
				Conversation: tc.oldConv, Name: tc.liveName,
			}, sc.workDir, taskreg.HandoffInput{
				Title:    "Handoff for " + tc.name,
				Markdown: "All work saved.",
				Next:     "Continue testing.",
			})
			if err != nil {
				t.Fatal(err)
			}
			if rw := readyConversationPost(t, sc.srv, true, tc.oldConv, ""); rw.Code != http.StatusOK {
				t.Fatalf("session.ready: %d %s", rw.Code, rw.Body.String())
			}

			// Next tick after readiness sends action.SessionConvert with target agent,
			// target account + model from the map, preserved name/parent, and handoff intent.
			sc.fake.resp = action.Response{
				OK:        true,
				Detail:    "converted",
				Session:   tc.wantSession,
				Ownership: &action.OwnerTransfer{From: tc.oldConv, Conversation: tc.newConv, Name: tc.wantSession},
			}
			after := time.Now().Add(2 * time.Second)
			row.StatusAt = after.Add(-time.Second).UnixMilli()
			restartSnapshot(t, sc.srv, row, after)
			if err := sc.srv.restartOnce(ctx, after); err != nil {
				t.Fatal(err)
			}
			convReq := asked(t, sc.fake, action.SessionConvert)
			if convReq.Target != tc.liveName || convReq.Conversation != tc.oldConv || convReq.Project == nil {
				t.Fatalf("SessionConvert request mismatch: %+v", convReq)
			}
			if convReq.Project.Session != tc.wantSession || convReq.Project.Path != sc.workDir || convReq.Project.Parent != "lead" {
				t.Errorf("SessionConvert project identity mismatch: %+v", convReq.Project)
			}
			if !on(convReq.Project, tc.wantAccount) {
				t.Errorf("SessionConvert account = %+v, want %+v", convReq.Project.Account, tc.wantAccount)
			}
			var gotLaunch map[string]any
			if err := json.Unmarshal(convReq.Project.Launch, &gotLaunch); err != nil {
				t.Fatal(err)
			}
			if gotLaunch["agent"] != tc.toAgent || gotLaunch[tc.wantModelK] != tc.wantModelV {
				t.Errorf("SessionConvert launch agent/model = %v", gotLaunch)
			}
			wantIntent := taskreg.HandoffIntent(h.Title, h.Key)
			if gotLaunch["intent"] != wantIntent {
				t.Errorf("SessionConvert intent = %q, want %q", gotLaunch["intent"], wantIntent)
			}

			// Sleeping child's opener transferred via PassPauseOwners.
			pauses, err := sc.srv.db.SessionPauses(ctx, hostID)
			if err != nil {
				t.Fatal(err)
			}
			foundChild := false
			for _, p := range pauses {
				if p.Conversation == childConv {
					foundChild = true
					if p.OpenedBy != tc.newConv || p.Parent != tc.wantSession {
						t.Errorf("sleeping child opener = %s/%s, want %s/%s", p.OpenedBy, p.Parent, tc.newConv, tc.wantSession)
					}
				}
			}
			if !foundChild {
				t.Errorf("sleeping child %s missing after conversion", childConv)
			}

			// Conversion record cleared and further ticks do nothing.
			if remaining, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(remaining) != 0 {
				t.Errorf("ConvertTargets not cleared: %+v %v", remaining, err)
			}
			if err := sc.srv.restartOnce(ctx, after.Add(2*time.Second)); err != nil {
				t.Fatal(err)
			}
			noRestartRequest(t, sc.fake)
		})
	}
}

func TestConvertRefusesMissingAccountOrUnavailableTargetPG(t *testing.T) {
	ctx := t.Context()
	sc := newAgyScene(t)
	now := time.Now().Truncate(time.Second)

	// Contour "work" has cl1 bound for claude, NO agy bound, and NO codex bound / NO codexHome.
	snapJSON := func(agents, contoursJSON string, row restartSession) string {
		s, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		return `{"at":` + jsonInt(now.Unix()) + `,"sessionsAt":` + jsonInt(now.Unix()) +
			`,"host":{"agents":` + agents + `},"profiles":` + contoursJSON + `,"sessions":[` + string(s) + `]}`
	}

	claudeRow := restartSession{
		LiveSession: host.LiveSession{Name: "work-app", SessionID: agyConvWork, CWD: sc.workDir, Transport: "stream"},
		Status:      "idle",
	}
	contoursNoCodex := `[{"name":"work","configDir":` + jsonStr(t, filepath.Join(sc.root, "home", ".claude-work")) + `,"codexHome":""}]`
	sc.srv.host = host.NewReader(snapshotWith(t, snapJSON(`["claude","codex","agy"]`, contoursNoCodex, claudeRow)))

	// 1. No bound agy account on working contour.
	w := post(t, sc.srv, `{"kind":"session.convert","target":"work-app","params":{"agent":"agy"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no agy account bound") {
		t.Errorf("expected refusal for missing agy account, got %d %s", w.Code, w.Body.String())
	}

	// 2. No codex home or bound codex account on working contour.
	w = post(t, sc.srv, `{"kind":"session.convert","target":"work-app","params":{"agent":"codex"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no codex account or home") {
		t.Errorf("expected refusal for missing codex home/account, got %d %s", w.Code, w.Body.String())
	}

	// 3. Same agent refused.
	w = post(t, sc.srv, `{"kind":"session.convert","target":"work-app","params":{"agent":"claude"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "already runs claude") {
		t.Errorf("expected same-agent refusal, got %d %s", w.Code, w.Body.String())
	}

	// 4. Target agent not served/installed on host.
	sc.srv.host = host.NewReader(snapshotWith(t, snapJSON(`["claude"]`, contoursNoCodex, claudeRow)))
	w = post(t, sc.srv, `{"kind":"session.convert","target":"work-app","params":{"agent":"codex"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not among the agents") {
		t.Errorf("expected unserved-agent refusal, got %d %s", w.Code, w.Body.String())
	}

	// 5. Session outside the map refused.
	unmapped := restartSession{
		LiveSession: host.LiveSession{Name: "stray", SessionID: agyConvExtra, CWD: filepath.Join(sc.root, "unmapped"), Transport: "stream"},
		Status:      "idle",
	}
	sc.srv.host = host.NewReader(snapshotWith(t, snapJSON(`["claude","codex","agy"]`, contoursNoCodex, unmapped)))
	w = post(t, sc.srv, `{"kind":"session.convert","target":"stray","params":{"agent":"codex"}}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not in a project of the map") {
		t.Errorf("expected unmapped refusal, got %d %s", w.Code, w.Body.String())
	}

	// Verify nothing was queued in session_converts.
	if targets, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(targets) != 0 {
		t.Errorf("refused conversions queued rows: %+v %v", targets, err)
	}
}

func TestConvertFinishIsolationAndStaleRowPruningPG(t *testing.T) {
	ctx := t.Context()
	sc := newAgyScene(t)
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentAgy, sc.workAgy1.ID); err != nil {
		t.Fatal(err)
	}
	launch := json.RawMessage(`{"agent":"claude","autoRestart":true,"contextCap":60}`)
	if _, err := sc.srv.db.UpdateProject(ctx, sc.workProject, store.ProjectEdit{Launch: launch}); err != nil {
		t.Fatal(err)
	}
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM session_converts; DELETE FROM session_restarts; DELETE FROM session_finalizations"); err != nil {
		t.Fatal(err)
	}

	const conv = "30000000-0000-4000-8000-000000000001"
	now := time.Now().Truncate(time.Millisecond)
	pct := 62.0
	known := true
	row := restartSession{
		LiveSession: host.LiveSession{
			Name:      "work-app",
			SessionID: conv,
			CWD:       sc.workDir,
			Transport: "stream",
		},
		Status:     "idle",
		StatusAt:   now.Add(-time.Minute).UnixMilli(),
		Pct:        &pct,
		Limit:      200000,
		LimitKnown: &known,
	}
	restartSnapshot(t, sc.srv, row, now)

	// Queue conversion to Gemini.
	if w := post(t, sc.srv, `{"kind":"session.convert","target":"work-app","params":{"agent":"agy"}}`); w.Code != http.StatusOK {
		t.Fatalf("prepareConvert: %d %s", w.Code, w.Body.String())
	}
	// A manual prepared restart while conversion is pending must be refused.
	if w := post(t, sc.srv, `{"kind":"session.restart","target":"work-app","params":{"prepare":true}}`); w.Code == http.StatusOK {
		t.Fatalf("prepared restart was allowed during pending conversion: %d %s", w.Code, w.Body.String())
	}

	// Simulate a stale session_converts row whose cycle already finished long
	// ago (past restartResumed): restartOnce must prune the stale row and NOT
	// keep the live conversation out of restartGuard.
	oldTime := now.Add(-restartResumed - time.Minute)
	if err := sc.srv.db.KeepRestartCycle(ctx, store.RestartCycle{
		Conversation: conv, Session: "work-app", CommandAt: oldTime, Commanded: true,
		Manual: true, Finish: store.PrepareConvert, Done: true,
	}); err != nil {
		t.Fatal(err)
	}
	sc.fake.resp = action.Response{OK: true, Detail: "sent"}
	if err := sc.srv.restartOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	if targets, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(targets) != 0 {
		t.Fatalf("stale convert row was not pruned: %+v %v", targets, err)
	}
	// Because the stale done convert row did not block restartGuard, the cap
	// restart command fired on the live conversation.
	req := asked(t, sc.fake, action.SessionSend)
	if !strings.Contains(req.Text, `from="`+action.PanelContextRestart+`"`) {
		t.Fatalf("expected cap restart command after stale done convert row, got %+v", req)
	}

	// ClearConvert errors must propagate from restartOnce rather than being
	// silently discarded.
	const clearErrConv = "30000000-0000-4000-8000-000000000099"
	if _, err := pool.Exec(ctx, "DELETE FROM session_converts; DELETE FROM session_restarts"); err != nil {
		t.Fatal(err)
	}
	if err := sc.srv.db.BeginConvert(ctx, clearErrConv, "work-app", schema.AgentAgy, false, now); err != nil {
		t.Fatal(err)
	}
	readyAt := now.Add(time.Second)
	if err := sc.srv.db.KeepRestartCycle(ctx, store.RestartCycle{
		Conversation: clearErrConv, Session: "work-app", CommandAt: now, Commanded: true,
		ReadyAt: &readyAt, Manual: true, Finish: store.PrepareConvert,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP TRIGGER IF EXISTS block_convert_clear ON session_converts; DROP FUNCTION IF EXISTS block_convert_clear_fn()")
	})
	if _, err := pool.Exec(ctx, `
		CREATE OR REPLACE FUNCTION block_convert_clear_fn() RETURNS trigger AS $$
		BEGIN
			IF OLD.conversation = '`+clearErrConv+`' THEN
				RAISE EXCEPTION 'blocked clear convert';
			END IF;
			RETURN OLD;
		END;
		$$ LANGUAGE plpgsql;
		DROP TRIGGER IF EXISTS block_convert_clear ON session_converts;
		CREATE TRIGGER block_convert_clear BEFORE DELETE ON session_converts
			FOR EACH ROW EXECUTE FUNCTION block_convert_clear_fn();
	`); err != nil {
		t.Fatal(err)
	}
	errRow := restartSession{
		LiveSession: host.LiveSession{Name: "work-app", SessionID: clearErrConv, CWD: sc.workDir, Transport: "stream"},
		Status:      "idle",
		StatusAt:    now.Add(2 * time.Second).UnixMilli(),
	}
	sc.fake.resp = action.Response{OK: true, Detail: "converted", Session: "work-app"}
	restartSnapshot(t, sc.srv, errRow, now.Add(3*time.Second))
	if err := sc.srv.restartOnce(ctx, now.Add(3*time.Second)); err == nil || !strings.Contains(err.Error(), "blocked clear convert") {
		t.Fatalf("expected ClearConvert error to propagate, got %v", err)
	}
}

func TestConvertPrepareSerializesWithPauseMuPG(t *testing.T) {
	ctx := t.Context()
	sc := newAgyScene(t)
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentAgy, sc.workAgy1.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	row := restartSession{
		LiveSession: host.LiveSession{Name: "work-app", SessionID: agyConvWork, CWD: sc.workDir, Transport: "stream"},
		Status:      "idle",
	}
	restartSnapshot(t, sc.srv, row, now)

	sc.srv.pauseMu.Lock()
	done := make(chan int, 1)
	go func() {
		w := post(t, sc.srv, `{"kind":"session.convert","target":"work-app","params":{"agent":"agy"}}`)
		done <- w.Code
	}()
	select {
	case code := <-done:
		sc.srv.pauseMu.Unlock()
		t.Fatalf("prepareConvert completed (%d) while pauseMu was held", code)
	case <-time.After(100 * time.Millisecond):
	}
	sc.srv.pauseMu.Unlock()
	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Fatalf("prepareConvert after unlock: status %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("prepareConvert did not finish after pauseMu unlocked")
	}
}

func TestConvertFailedCloseRetriesUntilOldSessionGonePG(t *testing.T) {
	prevRetry := convertCloseRetry
	convertCloseRetry = 5 * time.Second
	t.Cleanup(func() { convertCloseRetry = prevRetry })

	ctx := t.Context()
	sc := newAgyScene(t)
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentAgy, sc.workAgy1.ID); err != nil {
		t.Fatal(err)
	}
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}

	writeTwo := func(t *testing.T, at time.Time, rows ...restartSession) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"at":         at.Unix(),
			"sessionsAt": at.Unix(),
			"host":       map[string]any{"agents": []string{schema.AgentClaude, schema.AgentCodex, schema.AgentAgy}},
			"sessions":   rows,
		})
		if err != nil {
			t.Fatal(err)
		}
		sc.srv.host = host.NewReader(snapshotWith(t, string(raw)))
	}

	t.Run("close fails once then retry kill succeeds", func(t *testing.T) {
		if _, err := pool.Exec(ctx, "DELETE FROM session_converts; DELETE FROM session_restarts; DELETE FROM session_pauses"); err != nil {
			t.Fatal(err)
		}
		const oldConv = "40000000-0000-4000-8000-000000000001"
		const newConv = "50000000-0000-4000-8000-000000000001"
		now := time.Now().Truncate(time.Millisecond)
		oldRow := restartSession{
			LiveSession: host.LiveSession{Name: "work-app", SessionID: oldConv, CWD: sc.workDir, Transport: "stream"},
			Status:      "idle",
			StatusAt:    now.Add(-time.Minute).UnixMilli(),
		}
		newRow := restartSession{
			LiveSession: host.LiveSession{Name: "work-app", SessionID: newConv, CWD: sc.workDir, Agent: schema.AgentAgy, Transport: "stream"},
			Status:      "idle",
			StatusAt:    now.UnixMilli(),
		}
		writeTwo(t, now, oldRow)

		if err := sc.srv.db.BeginConvert(ctx, oldConv, "work-app", schema.AgentAgy, false, now); err != nil {
			t.Fatal(err)
		}
		readyAt := now.Add(time.Second)
		if err := sc.srv.db.KeepRestartCycle(ctx, store.RestartCycle{
			Conversation: oldConv, Session: "work-app", CommandAt: now, Commanded: true,
			ReadyAt: &readyAt, Manual: true, Finish: store.PrepareConvert,
		}); err != nil {
			t.Fatal(err)
		}

		// First attempt: replacement starts under "work-app", but closing old session fails.
		sc.fake.resp = action.Response{
			OK:        false,
			Error:     "replacement work-app (agy) started, but old session work-app could not be closed",
			Session:   "work-app",
			Ownership: &action.OwnerTransfer{From: oldConv, Conversation: newConv, Name: "work-app"},
		}
		t1 := now.Add(2 * time.Second)
		writeTwo(t, t1, oldRow)
		if err := sc.srv.restartOnce(ctx, t1); err != nil {
			t.Fatal(err)
		}
		_ = asked(t, sc.fake, action.SessionConvert)

		// Cycle must NOT be done while old session is still alive, and old session
		// must NOT be flagged restarting so the person can still close/kill it.
		cycles, err := sc.srv.db.RestartCycles(ctx)
		if err != nil || len(cycles) != 1 || cycles[0].Done || cycles[0].RecoveredSession != "work-app" {
			t.Fatalf("after failed close, cycles = %+v (%v); want Done=false RecoveredSession=work-app", cycles, err)
		}
		if targets, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(targets) != 1 {
			t.Fatalf("ConvertTargets should stay populated until old session is gone: %+v %v", targets, err)
		}
		snapRaw, err := sc.srv.hostSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(snapRaw), `"restarting":true`) {
			t.Errorf("stuck old session should not be flagged restarting=true: %s", snapRaw)
		}

		// Next retry tick after cooldown sends SessionKill for oldConv and finishes once it succeeds.
		sc.fake.resp = action.Response{OK: true, Detail: "session work-app killed"}
		t2 := t1.Add(convertCloseRetry + time.Second)
		writeTwo(t, t2, oldRow, newRow)
		if err := sc.srv.restartOnce(ctx, t2); err != nil {
			t.Fatal(err)
		}
		killReq := asked(t, sc.fake, action.SessionKill)
		if killReq.Target != "work-app" || killReq.Conversation != oldConv {
			t.Fatalf("retry kill request = %+v, want Target=work-app Conversation=%s", killReq, oldConv)
		}
		cycles, err = sc.srv.db.RestartCycles(ctx)
		if err != nil || len(cycles) != 1 || !cycles[0].Done {
			t.Fatalf("after retry kill succeeded, cycles = %+v (%v); want Done=true", cycles, err)
		}
		if targets, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(targets) != 0 {
			t.Fatalf("ConvertTargets not cleared after retry kill succeeded: %+v %v", targets, err)
		}
	})

	t.Run("panel kill before attempt limit removes old session and finishes cycle", func(t *testing.T) {
		if _, err := pool.Exec(ctx, "DELETE FROM session_converts; DELETE FROM session_restarts; DELETE FROM session_pauses"); err != nil {
			t.Fatal(err)
		}
		const oldConv = "40000000-0000-4000-8000-000000000002"
		const newConv = "50000000-0000-4000-8000-000000000002"
		now := time.Now().Truncate(time.Millisecond)
		oldRow := restartSession{
			LiveSession: host.LiveSession{Name: "work-app", SessionID: oldConv, CWD: sc.workDir, Transport: "stream"},
			Status:      "idle",
			StatusAt:    now.Add(-time.Minute).UnixMilli(),
		}
		newRow := restartSession{
			LiveSession: host.LiveSession{Name: "work-app", SessionID: newConv, CWD: sc.workDir, Agent: schema.AgentAgy, Transport: "stream"},
			Status:      "idle",
			StatusAt:    now.UnixMilli(),
		}

		if err := sc.srv.db.BeginConvert(ctx, oldConv, "work-app", schema.AgentAgy, false, now); err != nil {
			t.Fatal(err)
		}
		readyAt := now.Add(time.Second)
		if err := sc.srv.db.KeepRestartCycle(ctx, store.RestartCycle{
			Conversation: oldConv, Session: "work-app", CommandAt: now, Commanded: true,
			ReadyAt: &readyAt, Manual: true, Finish: store.PrepareConvert,
		}); err != nil {
			t.Fatal(err)
		}

		// Initial conversion fails to close old session.
		sc.fake.resp = action.Response{OK: false, Error: "close failed", Session: "work-app"}
		cur := now.Add(2 * time.Second)
		writeTwo(t, cur, oldRow)
		if err := sc.srv.restartOnce(ctx, cur); err != nil {
			t.Fatal(err)
		}
		_ = asked(t, sc.fake, action.SessionConvert)

		// One failed kill retry leaves the cycle open while within budget.
		sc.fake.resp = action.Response{OK: false, Error: "agent survived KILL"}
		cur = cur.Add(convertCloseRetry + time.Second)
		writeTwo(t, cur, oldRow, newRow)
		if err := sc.srv.restartOnce(ctx, cur); err != nil {
			t.Fatal(err)
		}
		if req := asked(t, sc.fake, action.SessionKill); req.Conversation != oldConv {
			t.Fatalf("retry sent %+v, want Conversation=%s", req, oldConv)
		}
		cycles, err := sc.srv.db.RestartCycles(ctx)
		if err != nil || len(cycles) != 1 || cycles[0].Done {
			t.Fatalf("cycle finished before budget spent: %+v (%v)", cycles, err)
		}
		if targets, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(targets) != 1 {
			t.Fatalf("ConvertTargets dropped while old session still alive: %+v %v", targets, err)
		}

		// Person kills the stuck old session from the panel by conversation.
		sc.fake.resp = action.Response{OK: true, Detail: "session work-app killed"}
		w := post(t, sc.srv, `{"kind":"session.kill","target":"work-app","params":{"conversation":"`+oldConv+`"}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("panel kill of stuck old session: %d %s", w.Code, w.Body.String())
		}
		panelKill := asked(t, sc.fake, action.SessionKill)
		if panelKill.Target != "work-app" || panelKill.Conversation != oldConv {
			t.Fatalf("panel kill forwarded %+v, want work-app/%s", panelKill, oldConv)
		}

		// Once old session leaves the snapshot, next tick completes the cycle.
		cur = cur.Add(time.Second)
		writeTwo(t, cur, newRow)
		if err := sc.srv.restartOnce(ctx, cur); err != nil {
			t.Fatal(err)
		}
		cycles, err = sc.srv.db.RestartCycles(ctx)
		if err != nil || len(cycles) != 1 || !cycles[0].Done {
			t.Fatalf("cycle did not finish once old session disappeared: %+v (%v)", cycles, err)
		}
		if targets, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(targets) != 0 {
			t.Fatalf("ConvertTargets not cleared once old session disappeared: %+v %v", targets, err)
		}
	})

	t.Run("kill retries stop at attempt limit with failure note and leave replacement untouched", func(t *testing.T) {
		if _, err := pool.Exec(ctx, "DELETE FROM session_converts; DELETE FROM session_restarts; DELETE FROM session_pauses"); err != nil {
			t.Fatal(err)
		}
		const oldConv = "40000000-0000-4000-8000-000000000003"
		const newConv = "50000000-0000-4000-8000-000000000003"
		now := time.Now().Truncate(time.Millisecond)
		oldRow := restartSession{
			LiveSession: host.LiveSession{Name: "work-app", SessionID: oldConv, CWD: sc.workDir, Transport: "stream"},
			Status:      "idle",
			StatusAt:    now.Add(-time.Minute).UnixMilli(),
		}
		newRow := restartSession{
			LiveSession: host.LiveSession{Name: "work-app", SessionID: newConv, CWD: sc.workDir, Agent: schema.AgentAgy, Transport: "stream"},
			Status:      "idle",
			StatusAt:    now.UnixMilli(),
		}

		if err := sc.srv.db.BeginConvert(ctx, oldConv, "work-app", schema.AgentAgy, false, now); err != nil {
			t.Fatal(err)
		}
		readyAt := now.Add(time.Second)
		if err := sc.srv.db.KeepRestartCycle(ctx, store.RestartCycle{
			Conversation: oldConv, Session: "work-app", CommandAt: now, Commanded: true,
			ReadyAt: &readyAt, Manual: true, Finish: store.PrepareConvert,
		}); err != nil {
			t.Fatal(err)
		}

		// Initial conversion starts replacement "work-app" but fails to close old session (attempt 1).
		sc.fake.resp = action.Response{OK: false, Error: "close failed", Session: "work-app"}
		cur := now.Add(2 * time.Second)
		writeTwo(t, cur, oldRow)
		if err := sc.srv.restartOnce(ctx, cur); err != nil {
			t.Fatal(err)
		}
		_ = asked(t, sc.fake, action.SessionConvert)

		// Remaining attempts (restartAttempts - 1) retry SessionKill against oldConv only.
		sc.fake.resp = action.Response{OK: false, Error: "agent survived KILL"}
		for i := 2; i <= restartAttempts; i++ {
			cur = cur.Add(convertCloseRetry + time.Second)
			writeTwo(t, cur, oldRow, newRow)
			if err := sc.srv.restartOnce(ctx, cur); err != nil {
				t.Fatal(err)
			}
			req := asked(t, sc.fake, action.SessionKill)
			if req.Target != "work-app" || req.Conversation != oldConv {
				t.Fatalf("attempt %d sent %+v, want Target=work-app Conversation=%s", i, req, oldConv)
			}
		}

		// Budget spent: cycle is finished, convert target cleared, and further ticks send nothing.
		cycles, err := sc.srv.db.RestartCycles(ctx)
		if err != nil || len(cycles) != 1 || !cycles[0].Done || cycles[0].Attempts != restartAttempts || cycles[0].AttemptedAt != nil {
			t.Fatalf("after budget spent, cycles = %+v (%v); want Done=true Attempts=%d AttemptedAt=nil", cycles, err, restartAttempts)
		}
		if targets, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(targets) != 0 {
			t.Fatalf("ConvertTargets not cleared after attempt limit: %+v %v", targets, err)
		}
		for range 2 {
			cur = cur.Add(convertCloseRetry + time.Second)
			writeTwo(t, cur, oldRow, newRow)
			if err := sc.srv.restartOnce(ctx, cur); err != nil {
				t.Fatal(err)
			}
			noRestartRequest(t, sc.fake)
		}

		// Action journal carries a clear failure note visible to the person,
		// and no action ever targeted the replacement conversation.
		journal, err := sc.srv.db.Actions(ctx, store.ActionsReq{Limit: 10})
		if err != nil || len(journal) == 0 {
			t.Fatalf("journal after abandoned convert close: %+v (%v)", journal, err)
		}
		latest := journal[0]
		if latest.Kind != string(action.SessionConvert) || latest.Target != "work-app" ||
			latest.DeviceName != action.PanelSessionConvert || latest.Result != store.ActionFailed {
			t.Fatalf("latest journal row = %+v, want failed session.convert note", latest)
		}
		if !strings.Contains(latest.Error, "did not stop after 3 attempts") ||
			!strings.Contains(latest.Error, "agent survived KILL") ||
			!strings.Contains(latest.Error, "replacement work-app stays open") {
			t.Errorf("failure note lacks expected context: %q", latest.Error)
		}
		for _, row := range journal {
			if row.Params["conversation"] == newConv {
				t.Errorf("replacement conversation %s was unexpectedly targeted by journaled action: %+v", newConv, row)
			}
		}
	})
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func jsonStr(t *testing.T, v string) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type convertChildExec struct {
	mu       sync.Mutex
	children map[string]struct{ owner, conv string }
	requests []action.Request
}

func (e *convertChildExec) Execute(_ context.Context, req action.Request) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests = append(e.requests, req)
	return "sent", nil
}

func (e *convertChildExec) CheckChild(_ context.Context, target, caller string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, ok := e.children[target]
	if !ok {
		return "", fmt.Errorf("there is no session %q", target)
	}
	if entry.owner == "" || entry.owner != caller {
		return "", fmt.Errorf("session %s was not opened by the calling session: only its own child can be closed, answered or converted", target)
	}
	return entry.conv, nil
}

func (e *convertChildExec) sent() []action.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]action.Request{}, e.requests...)
}

type convertNoChildCheckExec struct{}

func (convertNoChildCheckExec) Execute(context.Context, action.Request) (string, error) {
	return "ok", nil
}

func startConvertExecServer(t *testing.T, ex action.Executor) *action.Client {
	t.Helper()
	server := action.NewServer(socketPath(t, "conv-child.sock"), ex, time.Second)
	ln, err := server.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); server.Run(ctx, ln) }()
	t.Cleanup(func() { cancel(); <-done })
	return action.NewClient(ln.Addr().String(), time.Second)
}

func TestConvertChildOwnershipAndTargetResolutionPG(t *testing.T) {
	ctx := t.Context()
	sc := newAgyScene(t)

	codexAgent := schema.AgentCodex
	cxName := "cx1"
	cxAcc, _, err := sc.srv.db.CreateAccount(ctx, sc.workContour, store.AccountEdit{Agent: &codexAgent, Name: &cxName})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentCodex, cxAcc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentAgy, sc.workAgy1.ID); err != nil {
		t.Fatal(err)
	}
	pool, err := sc.srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM session_converts; DELETE FROM session_restarts; DELETE FROM session_finalizations"); err != nil {
		t.Fatal(err)
	}

	const (
		leadConv         = "10000000-0000-4000-8000-00000000a001"
		otherParentConv  = "10000000-0000-4000-8000-00000000a002"
		childConv        = "20000000-0000-4000-8000-00000000b001"
		foreignChildConv = "20000000-0000-4000-8000-00000000b002"
		personConv       = "20000000-0000-4000-8000-00000000b003"
		codexChildConv   = "20000000-0000-4000-8000-00000000b004"
	)
	now := time.Now().Truncate(time.Millisecond)
	rows := []restartSession{
		{LiveSession: host.LiveSession{Name: "lead", SessionID: leadConv, CWD: sc.workDir, Transport: "stream"}, Status: "idle", StatusAt: now.Add(-time.Minute).UnixMilli()},
		{LiveSession: host.LiveSession{Name: "other-parent", SessionID: otherParentConv, CWD: sc.workDir, Transport: "stream"}, Status: "idle", StatusAt: now.Add(-time.Minute).UnixMilli()},
		{LiveSession: host.LiveSession{Name: "worker", SessionID: childConv, CWD: sc.workDir, Transport: "stream", Parent: &host.SessionRef{Session: "lead"}}, Status: "idle", StatusAt: now.Add(-time.Minute).UnixMilli()},
		// Snapshot intentionally shows parent="lead" on foreign-child and person-session
		// to prove ownership is enforced by the host opening record, not the snapshot.
		{LiveSession: host.LiveSession{Name: "foreign-child", SessionID: foreignChildConv, CWD: sc.workDir, Transport: "stream", Parent: &host.SessionRef{Session: "lead"}}, Status: "idle", StatusAt: now.Add(-time.Minute).UnixMilli()},
		{LiveSession: host.LiveSession{Name: "person-session", SessionID: personConv, CWD: sc.workDir, Transport: "stream", Parent: &host.SessionRef{Session: "lead"}}, Status: "idle", StatusAt: now.Add(-time.Minute).UnixMilli()},
		{LiveSession: host.LiveSession{Name: "codex-0000b004", Title: "cx-worker", Agent: schema.AgentCodex, SessionID: codexChildConv, CWD: sc.workDir, Transport: "stream", Parent: &host.SessionRef{Session: "lead"}}, Status: "idle", StatusAt: now.Add(-time.Minute).UnixMilli()},
	}
	rawSnap, err := json.Marshal(map[string]any{
		"at":         now.Unix(),
		"sessionsAt": now.Unix(),
		"host":       map[string]any{"agents": []string{schema.AgentClaude, schema.AgentCodex, schema.AgentAgy}},
		"sessions":   rows,
	})
	if err != nil {
		t.Fatal(err)
	}
	sc.srv.host = host.NewReader(snapshotWith(t, string(rawSnap)))

	// 1. Executor without ChildAsker: service must refuse any caller-scoped conversion,
	// never falling back to converting target by name.
	sc.srv.exec = startConvertExecServer(t, convertNoChildCheckExec{})
	w := post(t, sc.srv, `{"kind":"session.convert","target":"worker","params":{"agent":"agy","caller":"`+leadConv+`"}}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "child ownership") {
		t.Fatalf("executor without ChildAsker = %d %q, want 403", w.Code, w.Body.String())
	}
	// Stub returning OK without confirming a child conversation must also be refused.
	stubClient, _ := startFakeExec(t, action.Response{OK: true})
	sc.srv.exec = stubClient
	w = post(t, sc.srv, `{"kind":"session.convert","target":"worker","params":{"agent":"agy","caller":"`+leadConv+`"}}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "did not confirm") {
		t.Fatalf("unconfirmed CheckChild response = %d %q, want 403", w.Code, w.Body.String())
	}
	if targets, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(targets) != 0 {
		t.Fatalf("unverified caller queued convert targets: %+v %v", targets, err)
	}

	// 2. Real ChildAsker on the executor: refuse foreign child, non-child, unknown name, and malformed callers.
	checker := &convertChildExec{
		children: map[string]struct{ owner, conv string }{
			"worker":         {owner: leadConv, conv: childConv},
			"foreign-child":  {owner: otherParentConv, conv: foreignChildConv},
			"person-session": {owner: "", conv: personConv},
			"cx-worker":      {owner: leadConv, conv: codexChildConv},
			"codex-0000b004": {owner: leadConv, conv: codexChildConv},
		},
	}
	sc.srv.exec = startConvertExecServer(t, checker)

	refusals := []struct {
		name string
		body string
		code int
		says string
	}{
		{"foreign child", `{"kind":"session.convert","target":"foreign-child","params":{"agent":"agy","caller":"` + leadConv + `"}}`, http.StatusForbidden, "not opened by the calling session"},
		{"person session", `{"kind":"session.convert","target":"person-session","params":{"agent":"agy","caller":"` + leadConv + `"}}`, http.StatusForbidden, "not opened by the calling session"},
		{"unknown name", `{"kind":"session.convert","target":"no-such-child","params":{"agent":"agy","caller":"` + leadConv + `"}}`, http.StatusForbidden, "no session"},
		{"empty caller", `{"kind":"session.convert","target":"worker","params":{"agent":"agy","caller":""}}`, http.StatusBadRequest, "caller conversation"},
		{"null caller", `{"kind":"session.convert","target":"worker","params":{"agent":"agy","caller":null}}`, http.StatusBadRequest, "caller conversation"},
		{"bad caller uuid", `{"kind":"session.convert","target":"worker","params":{"agent":"agy","caller":"not-a-uuid"}}`, http.StatusBadRequest, "uuid"},
		{"missing target", `{"kind":"session.convert","target":"","params":{"agent":"agy","caller":"` + leadConv + `"}}`, http.StatusBadRequest, "target name"},
		{"mismatched conversation", `{"kind":"session.convert","target":"worker","params":{"agent":"agy","caller":"` + leadConv + `","conversation":"` + otherParentConv + `"}}`, http.StatusBadRequest, "different conversation"},
	}
	for _, tc := range refusals {
		w := post(t, sc.srv, tc.body)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.says) {
			t.Errorf("%s: got %d %q, want %d containing %q", tc.name, w.Code, w.Body.String(), tc.code, tc.says)
		}
	}
	if targets, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(targets) != 0 {
		t.Fatalf("refused child conversions queued rows: %+v %v", targets, err)
	}

	// 3. Own child accepted: queues the CHILD's conversation (never the caller's),
	// even when conversation=caller is carried alongside caller.
	w = post(t, sc.srv, `{"kind":"session.convert","target":"worker","params":{"agent":"agy","caller":"`+leadConv+`","conversation":"`+leadConv+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("own child convert = %d %s", w.Code, w.Body.String())
	}
	targets, err := sc.srv.db.ConvertTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasCaller := targets[leadConv]; hasCaller {
		t.Fatalf("caller conversation %s was queued instead of child: %+v", leadConv, targets)
	}
	if got, ok := targets[childConv]; !ok || got.TargetAgent != schema.AgentAgy {
		t.Fatalf("child conversation %s not queued for agy: %+v", childConv, targets)
	}
	// Next restartOnce tick sends the save-handoff prompt to "worker", not "lead".
	if err := sc.srv.restartOnce(ctx, now); err != nil {
		t.Fatal(err)
	}
	sent := checker.sent()
	if len(sent) != 1 || sent[0].Kind != action.SessionSend || sent[0].Target != "worker" {
		t.Fatalf("child convert save command went to %+v, want SessionSend to worker", sent)
	}

	// 4. Codex child addressed by title resolves to its thread conversation via CheckChild.
	w = post(t, sc.srv, `{"kind":"session.convert","target":"cx-worker","params":{"agent":"claude","caller":"`+leadConv+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("codex child convert by title = %d %s", w.Code, w.Body.String())
	}
	targets, err = sc.srv.db.ConvertTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := targets[codexChildConv]; !ok || got.TargetAgent != schema.AgentClaude {
		t.Fatalf("codex child conversation %s not queued for claude: %+v", codexChildConv, targets)
	}

	// 5. Self-conversion without caller still queues caller's own conversation unchanged.
	w = post(t, sc.srv, `{"kind":"session.convert","target":"","params":{"agent":"codex","conversation":"`+leadConv+`"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("self convert = %d %s", w.Code, w.Body.String())
	}
	targets, err = sc.srv.db.ConvertTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := targets[leadConv]; !ok || got.TargetAgent != schema.AgentCodex {
		t.Fatalf("self convert did not queue caller %s for codex: %+v", leadConv, targets)
	}

	// 6. Verify error guard against an executor returning caller itself.
	selfLoop := &convertChildExec{
		children: map[string]struct{ owner, conv string }{
			"lead": {owner: leadConv, conv: leadConv},
		},
	}
	sc.srv.exec = startConvertExecServer(t, selfLoop)
	w = post(t, sc.srv, `{"kind":"session.convert","target":"lead","params":{"agent":"agy","caller":"`+leadConv+`"}}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("self-loop CheckChild was not refused: %d %s", w.Code, w.Body.String())
	}
}
