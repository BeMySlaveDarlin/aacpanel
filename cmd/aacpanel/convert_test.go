package main

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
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
			wantIntent := handoffIntent(h.Title, h.Key)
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
