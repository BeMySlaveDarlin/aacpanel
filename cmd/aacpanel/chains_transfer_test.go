package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/action"
	"aacpanel/internal/host"
	"aacpanel/internal/notify"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
	"aacpanel/internal/stream"
)

type seededTransferActs struct {
	openChainID   string
	failedChainID string
	noticeChainID string
	closedChainID string
	openSecretID  string
	openCallID    string
	openAskID     string
	ownClaimID    string
	peerClaimID   string
}

func seedTransferActs(t *testing.T, srv *Server, conv, sess, peerConv, prefix string, now time.Time) seededTransferActs {
	t.Helper()
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	mk := func(n int) string {
		return fmt.Sprintf("%s%030x", prefix, n)
	}
	ids := seededTransferActs{
		openChainID:   mk(1),
		failedChainID: mk(2),
		noticeChainID: mk(3),
		closedChainID: mk(4),
		openSecretID:  mk(5),
		openCallID:    mk(6),
		openAskID:     mk(7),
		ownClaimID:    mk(8),
		peerClaimID:   mk(9),
	}
	all := []string{
		ids.openChainID, ids.failedChainID, ids.noticeChainID, ids.closedChainID,
		ids.openSecretID, ids.openCallID, ids.openAskID, ids.ownClaimID, ids.peerClaimID,
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM acts WHERE id = ANY($1)`, all)
	})
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, step, outputs, notice, created_at, closed_at)
		VALUES ($1, $8, $9, 'do',     'open',     'Open chain',   '{"steps":[{"who":"you","text":"Approve"},{"who":"agent","text":"Ship"}]}', 1, '[null,null]',             NULL,                                      $10, NULL),
		       ($2, $8, $9, 'do',     'failed',   'Failed chain', '{"steps":[{"who":"you","text":"Login","command":"login"}]}',               1, '[{"state":"failed"}]',    NULL,                                      $10, NULL),
		       ($3, $8, $9, 'do',     'answered', 'Notice chain', '{"steps":[{"who":"you","text":"Approve"}]}',                               1, '[{"state":"done"}]',      '{"id":"n-1","text":"The chain is done."}', $10, $10),
		       ($4, $8, $9, 'do',     'answered', 'Closed chain', '{"steps":[{"who":"you","text":"Approve"}]}',                               1, '[{"state":"done"}]',      NULL,                                      $10, $10),
		       ($5, $8, $9, 'secret', 'open',     'Deploy key',   '{"name":"deploy.key"}',                                                    NULL, NULL,                   NULL,                                      $10, NULL),
		       ($6, $8, $9, 'call',   'open',     'Called you',   '{}',                                                                       NULL, NULL,                   NULL,                                      $10, NULL),
		       ($7, $8, $9, 'ask',    'open',     'Old question', '{}',                                                                       NULL, NULL,                   NULL,                                      $10, NULL)`,
		ids.openChainID, ids.failedChainID, ids.noticeChainID, ids.closedChainID,
		ids.openSecretID, ids.openCallID, ids.openAskID, conv, sess, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, peer, peer_conversation, created_at)
		VALUES ($1, $3, $4,     'claim', 'open', 'Own claim',  '{"expects":"done","due":null}', 'peer', $5, $6),
		       ($2, $5, 'peer', 'claim', 'open', 'Peer claim', '{"expects":"done","due":null}', $4,     $3, $6)`,
		ids.ownClaimID, ids.peerClaimID, conv, sess, peerConv, now); err != nil {
		t.Fatal(err)
	}
	return ids
}

func assertTransferActs(t *testing.T, srv *Server, ids seededTransferActs, oldConv, newConv, newName, wantAskBy string) {
	t.Helper()
	pool, err := srv.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	for label, id := range map[string]string{
		"open chain":   ids.openChainID,
		"failed chain": ids.failedChainID,
		"notice chain": ids.noticeChainID,
		"open secret":  ids.openSecretID,
		"open call":    ids.openCallID,
		"own claim":    ids.ownClaimID,
	} {
		var conv, sess string
		if err := pool.QueryRow(t.Context(), `SELECT conversation, session FROM acts WHERE id=$1`, id).Scan(&conv, &sess); err != nil {
			t.Fatal(err)
		}
		if conv != newConv || sess != newName {
			t.Errorf("%s = (%q, %q), want (%q, %q)", label, conv, sess, newConv, newName)
		}
	}
	var peer, peerConv string
	if err := pool.QueryRow(t.Context(), `SELECT peer, peer_conversation FROM acts WHERE id=$1`, ids.peerClaimID).Scan(&peer, &peerConv); err != nil {
		t.Fatal(err)
	}
	if peer != newName || peerConv != newConv {
		t.Errorf("peer claim = (%q, %q), want (%q, %q)", peer, peerConv, newName, newConv)
	}
	var closedConv string
	if err := pool.QueryRow(t.Context(), `SELECT conversation FROM acts WHERE id=$1`, ids.closedChainID).Scan(&closedConv); err != nil {
		t.Fatal(err)
	}
	if closedConv != oldConv {
		t.Errorf("closed chain without notice moved to %q, want %q", closedConv, oldConv)
	}
	var askConv, askState, askBy string
	var askClosed *time.Time
	if err := pool.QueryRow(t.Context(), `SELECT conversation, state, closed_at, answered_by FROM acts WHERE id=$1`, ids.openAskID).Scan(&askConv, &askState, &askClosed, &askBy); err != nil {
		t.Fatal(err)
	}
	if askConv != oldConv || askState != "withdrawn" || askClosed == nil || askBy != wantAskBy {
		t.Errorf("ask act = (conv=%q state=%q closed=%v by=%q), want (%q, withdrawn, non-nil, %q)", askConv, askState, askClosed, askBy, oldConv, wantAskBy)
	}

	// GET /api/acts on the new conversation surfaces the moved acts.
	w := httptest.NewRecorder()
	srv.apiActs(w, httptest.NewRequest(http.MethodGet, "/api/acts?session="+newConv, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/acts = %d %s", w.Code, w.Body.String())
	}
	var listed struct {
		Acts []act.Record `json:"acts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, row := range listed.Acts {
		seen[row.ID] = true
	}
	for label, id := range map[string]string{
		"open chain":   ids.openChainID,
		"failed chain": ids.failedChainID,
		"notice chain": ids.noticeChainID,
		"open secret":  ids.openSecretID,
		"open call":    ids.openCallID,
		"own claim":    ids.ownClaimID,
		"peer claim":   ids.peerClaimID,
	} {
		if !seen[id] {
			t.Errorf("GET /api/acts?session=%s missing %s (%s)", newConv, label, id)
		}
	}
	if seen[ids.closedChainID] || seen[ids.openAskID] {
		t.Errorf("GET /api/acts?session=%s leaked closed chain or withdrawn ask", newConv)
	}
}

// assertPrevious checks that a handover left its pair: the conversation before
// the new one is the old one, with what replaced it.
func assertPrevious(t *testing.T, srv *Server, oldConv, newConv, reason string) {
	t.Helper()
	hostID, err := srv.db.HostID(t.Context(), srv.hostName)
	if err != nil {
		t.Fatal(err)
	}
	got, err := srv.db.Previous(t.Context(), hostID, newConv)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Conversation != oldConv || got.Reason != reason || got.At.IsZero() {
		t.Errorf("before %s stands %+v, want %s by %q", newConv, got, oldConv, reason)
	}
}

func TestActsFollowSwitchesPG(t *testing.T) {
	const peerConv = "44444444-4444-4444-8444-444444444444"
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("panel restart", func(t *testing.T) {
		srv, _, dir := restartServer(t)
		srv.hostName = t.Name()
		oldConv := switchSID
		newConv := "11111111-1111-4111-8111-000000000001"
		row := restartSession{LiveSession: host.LiveSession{Name: "aacpanel-2", SessionID: oldConv, CWD: dir, Transport: "stream"}, Status: "idle"}
		restartSnapshot(t, srv, row, now)
		ids := seedTransferActs(t, srv, oldConv, "aacpanel-2", peerConv, "a1", now)

		client, _ := startFakeExec(t, action.Response{
			OK: true, Detail: "restarted",
			Ownership: &action.OwnerTransfer{From: oldConv, Conversation: newConv, Name: "aacpanel-2"},
		})
		srv.exec = client
		w := post(t, srv, `{"kind":"session.restart","target":"aacpanel-2","params":{"clean":true}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("panel restart = %d %s", w.Code, w.Body.String())
		}
		assertTransferActs(t, srv, ids, oldConv, newConv, "aacpanel-2", "restart")
		assertPrevious(t, srv, oldConv, newConv, store.SwitchRestart)
	})

	t.Run("session_restart tool", func(t *testing.T) {
		srv, _, dir := restartServer(t)
		srv.hostName = t.Name()
		profiles, err := srv.db.Profiles(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := srv.db.UpdateProfile(t.Context(), profiles[0].ID, store.ProfileEdit{LaunchSet: map[string]any{"restartIntent": "Continue"}}); err != nil {
			t.Fatal(err)
		}
		oldConv := switchSID
		newConv := "11111111-1111-4111-8111-000000000002"
		row := restartSession{LiveSession: host.LiveSession{Name: "aacpanel-2", SessionID: oldConv, CWD: dir, Transport: "stream"}, Status: "idle"}
		restartSnapshot(t, srv, row, now)
		ids := seedTransferActs(t, srv, oldConv, "aacpanel-2", peerConv, "a2", now)

		client, _ := startFakeExec(t, action.Response{
			OK: true, Detail: "restarted",
			Ownership: &action.OwnerTransfer{From: oldConv, Conversation: newConv, Name: "aacpanel-2"},
		})
		srv.exec = client
		w := post(t, srv, `{"kind":"session.restart","target":"","params":{"conversation":"`+oldConv+`"}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("session_restart = %d %s", w.Code, w.Body.String())
		}
		assertTransferActs(t, srv, ids, oldConv, newConv, "aacpanel-2", "restart")
		assertPrevious(t, srv, oldConv, newConv, store.SwitchRestart)
	})

	t.Run("cap restart", func(t *testing.T) {
		srv, fake, dir := restartServer(t)
		srv.hostName = t.Name()
		profiles, err := srv.db.Profiles(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := srv.db.UpdateProfile(t.Context(), profiles[0].ID, store.ProfileEdit{LaunchSet: map[string]any{
			"autoRestart": true, "contextCap": 80, "restartIntent": "Continue",
		}}); err != nil {
			t.Fatal(err)
		}
		oldConv := switchSID
		newConv := "11111111-1111-4111-8111-000000000003"
		pct, known := 79.0, true
		row := restartSession{
			LiveSession: host.LiveSession{Name: "aacpanel-2", SessionID: oldConv, CWD: dir, Transport: "stream"},
			Status:      "idle", StatusAt: now.Add(-time.Minute).UnixMilli(), Pct: &pct, Limit: 1000000, LimitKnown: &known,
		}
		restartSnapshot(t, srv, row, now)
		ids := seedTransferActs(t, srv, oldConv, "aacpanel-2", peerConv, "a3", now)

		if err := srv.restartOnce(t.Context(), now); err != nil {
			t.Fatal(err)
		}
		<-fake.got
		if w := readyConversationPost(t, srv, true, oldConv, "Pick up chain"); w.Code != http.StatusOK {
			t.Fatalf("session_ready = %d %s", w.Code, w.Body.String())
		}
		cycles, err := srv.db.RestartCycles(t.Context())
		if err != nil || len(cycles) != 1 || cycles[0].ReadyAt == nil {
			t.Fatalf("cycles = %+v %v", cycles, err)
		}
		after := cycles[0].ReadyAt.Add(2 * time.Second)
		restartSnapshot(t, srv, row, after)
		client, _ := startFakeExec(t, action.Response{
			OK: true, Detail: "restarted",
			Ownership: &action.OwnerTransfer{From: oldConv, Conversation: newConv, Name: "aacpanel-2"},
		})
		srv.exec = client
		if err := srv.restartOnce(t.Context(), after); err != nil {
			t.Fatal(err)
		}
		assertTransferActs(t, srv, ids, oldConv, newConv, "aacpanel-2", "restart")
		assertPrevious(t, srv, oldConv, newConv, store.SwitchRestart)
	})

	t.Run("restart recovery", func(t *testing.T) {
		srv, _, dir := restartServer(t)
		srv.hostName = t.Name()
		oldConv := switchSID
		newConv := "11111111-1111-4111-8111-000000000004"
		attempt := now.Add(-restartGrace)
		c := store.RestartCycle{
			Conversation: oldConv, Session: "aacpanel-2", CommandAt: attempt.Add(-time.Minute),
			Commanded: true, Attempts: 1, AttemptedAt: &attempt, CWD: dir,
		}
		if err := srv.db.KeepRestartCycle(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		ids := seedTransferActs(t, srv, oldConv, "aacpanel-2", peerConv, "a4", now)

		client, fake := startFakeExec(t, action.Response{
			OK: true, Session: "aacpanel-2",
			Ownership: &action.OwnerTransfer{From: oldConv, Conversation: newConv, Name: "aacpanel-2"},
		})
		srv.exec = client
		recoverySnapshot(t, srv, now)
		if err := srv.restartOnce(t.Context(), now); err != nil {
			t.Fatal(err)
		}
		if req := restartRequest(t, fake); req.Kind != action.SessionOpen || req.Conversation != oldConv {
			t.Fatalf("recovery request = %+v", req)
		}
		assertTransferActs(t, srv, ids, oldConv, newConv, "aacpanel-2", "restart")
		assertPrevious(t, srv, oldConv, newConv, store.SwitchRestart)
	})

	t.Run("convert", func(t *testing.T) {
		ctx := t.Context()
		sc := newAgyScene(t)
		codexAgent := schema.AgentCodex
		cxName := "cx-tr"
		cxAcc, _, err := sc.srv.db.CreateAccount(ctx, sc.workContour, store.AccountEdit{Agent: &codexAgent, Name: &cxName})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentCodex, cxAcc.ID); err != nil {
			t.Fatal(err)
		}
		pool, err := sc.srv.db.Pool()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "DELETE FROM session_converts; DELETE FROM session_restarts; DELETE FROM session_finalizations"); err != nil {
			t.Fatal(err)
		}
		oldConv := "11111111-1111-4111-8111-000000000005"
		newConv := "22222222-2222-4222-8222-000000000005"
		newName := "codex-00000005"
		row := restartSession{
			LiveSession: host.LiveSession{Name: "work-app", SessionID: oldConv, CWD: sc.workDir, Transport: "stream"},
			Status:      "idle", StatusAt: now.Add(-time.Minute).UnixMilli(),
		}
		restartSnapshot(t, sc.srv, row, now)
		ids := seedTransferActs(t, sc.srv, oldConv, "work-app", peerConv, "a5", now)

		sc.fake.resp = action.Response{OK: true, Detail: "sent"}
		if w := post(t, sc.srv, `{"kind":"session.convert","target":"work-app","params":{"agent":"codex"}}`); w.Code != http.StatusOK {
			t.Fatalf("prepareConvert = %d %s", w.Code, w.Body.String())
		}
		if err := sc.srv.restartOnce(ctx, now); err != nil {
			t.Fatal(err)
		}
		_ = asked(t, sc.fake, action.SessionSend)
		if w := readyConversationPost(t, sc.srv, true, oldConv, "Continue"); w.Code != http.StatusOK {
			t.Fatalf("session_ready = %d %s", w.Code, w.Body.String())
		}
		sc.fake.resp = action.Response{
			OK: true, Detail: "converted", Session: newName,
			Ownership: &action.OwnerTransfer{From: oldConv, Conversation: newConv, Name: newName},
		}
		after := time.Now().Add(2 * time.Second)
		row.StatusAt = after.Add(-time.Second).UnixMilli()
		restartSnapshot(t, sc.srv, row, after)
		if err := sc.srv.restartOnce(ctx, after); err != nil {
			t.Fatal(err)
		}
		_ = asked(t, sc.fake, action.SessionConvert)
		assertTransferActs(t, sc.srv, ids, oldConv, newConv, newName, "convert")
		assertPrevious(t, sc.srv, oldConv, newConv, store.SwitchConvert)
		// Conversion cycle must finish cleanly without leaking onto newConv.
		if remaining, err := sc.srv.db.ConvertTargets(ctx); err != nil || len(remaining) != 0 {
			t.Errorf("ConvertTargets not cleared: %+v %v", remaining, err)
		}
		var leaked int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM session_restarts WHERE conversation=$1`, newConv).Scan(&leaked); err != nil {
			t.Fatal(err)
		}
		if leaked != 0 {
			t.Errorf("convert leaked %d cycle row(s) onto %s", leaked, newConv)
		}
	})

	t.Run("reset", func(t *testing.T) {
		srv, fake, dir := restartServer(t)
		srv.hostName = t.Name()
		oldConv := switchSID
		newConv := "11111111-1111-4111-8111-000000000006"
		row := restartSession{
			LiveSession: host.LiveSession{Name: "aacpanel-2", SessionID: oldConv, CWD: dir, Transport: "stream", HolderProtocol: stream.ResetSince},
			Status:      "idle", StatusAt: now.Add(-time.Minute).UnixMilli(),
		}
		restartSnapshot(t, srv, row, now)
		ids := seedTransferActs(t, srv, oldConv, "aacpanel-2", peerConv, "a6", now)

		if w := post(t, srv, `{"kind":"session.reset","target":"aacpanel-2","params":{"prepare":true}}`); w.Code != http.StatusOK {
			t.Fatalf("prepareReset = %d %s", w.Code, w.Body.String())
		}
		if err := srv.restartOnce(t.Context(), now); err != nil {
			t.Fatal(err)
		}
		<-fake.got
		if w := readyConversationPost(t, srv, true, oldConv, "Go on"); w.Code != http.StatusOK {
			t.Fatalf("session_ready = %d %s", w.Code, w.Body.String())
		}
		cycles, err := srv.db.RestartCycles(t.Context())
		if err != nil || len(cycles) != 1 || cycles[0].ReadyAt == nil {
			t.Fatalf("cycles = %+v %v", cycles, err)
		}
		after := cycles[0].ReadyAt.Add(2 * time.Second)
		restartSnapshot(t, srv, row, after)
		client, _ := startFakeExec(t, action.Response{
			OK: true, Detail: "reset",
			Ownership: &action.OwnerTransfer{From: oldConv, Conversation: newConv, Name: "aacpanel-2"},
		})
		srv.exec = client
		if err := srv.restartOnce(t.Context(), after); err != nil {
			t.Fatal(err)
		}
		assertTransferActs(t, srv, ids, oldConv, newConv, "aacpanel-2", "reset")
		assertPrevious(t, srv, oldConv, newConv, store.SwitchReset)
	})

	t.Run("move", func(t *testing.T) {
		ctx := t.Context()
		sc := newAgyScene(t)
		if _, err := sc.srv.db.Bind(ctx, store.BindProject, sc.workProject, schema.AgentAgy, sc.workAgy1.ID); err != nil {
			t.Fatal(err)
		}
		workWT := filepath.Join(sc.root, "work-app-wt-acts")
		initTestWorktree(t, sc.workDir, workWT)
		oldConv := "11111111-1111-4111-8111-000000000007"
		newConv := "22222222-2222-4222-8222-000000000007"
		g1Home := filepath.Join("/var/lib/aacpanel/contours", "work", schema.AgentAgy, "accounts", "g1")
		ex := &moveTestExec{nextConv: newConv}
		sc.srv.exec = startConvertExecServer(t, ex)

		rawSnap, err := json.Marshal(map[string]any{
			"at":     now.Unix(),
			"bootId": "boot-move-acts",
			"sessions": []host.LiveSession{{
				Name: "worker", SessionID: oldConv, CWD: sc.workDir,
				Agent: schema.AgentAgy, AgyHome: g1Home, Transport: "stream",
			}},
			"projects": map[string]any{"dirs": []map[string]any{{"path": workWT, "worktreeOf": sc.workDir}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		sc.srv.host = host.NewReader(snapshotWith(t, string(rawSnap)))
		ids := seedTransferActs(t, sc.srv, oldConv, "worker", peerConv, "a7", now)

		body, _ := json.Marshal(map[string]any{
			"kind": action.SessionMove, "target": "",
			"params": map[string]any{"conversation": oldConv, "dir": workWT, "intent": "Continue in worktree"},
		})
		if w := post(t, sc.srv, string(body)); w.Code != http.StatusOK {
			t.Fatalf("session.move = %d %s", w.Code, w.Body.String())
		}
		assertTransferActs(t, sc.srv, ids, oldConv, newConv, "worker", "reset")
		assertPrevious(t, sc.srv, oldConv, newConv, store.SwitchMove)
	})

	t.Run("clear", func(t *testing.T) {
		srv, _, dir := restartServer(t)
		srv.hostName = t.Name()
		oldConv := switchSID
		newConv := "11111111-1111-4111-8111-000000000008"
		row := restartSession{LiveSession: host.LiveSession{Name: "aacpanel-2", SessionID: oldConv, CWD: dir, Transport: "stream"}, Status: "idle"}
		restartSnapshot(t, srv, row, now)
		ids := seedTransferActs(t, srv, oldConv, "aacpanel-2", peerConv, "a8", now)

		client, _ := startFakeExec(t, action.Response{
			OK: true, Detail: "cleared",
			Ownership: &action.OwnerTransfer{From: oldConv, Conversation: newConv, Name: "aacpanel-2"},
		})
		srv.exec = client
		body, _ := json.Marshal(map[string]any{
			"kind": string(action.SessionCommand), "target": "aacpanel-2", "params": map[string]any{"command": "clear"},
		})
		rec := httptest.NewRecorder()
		srv.apiRunAction(false).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/actions", bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("/clear = %d %s", rec.Code, rec.Body.String())
		}
		assertTransferActs(t, srv, ids, oldConv, newConv, "aacpanel-2", "reset")
		assertPrevious(t, srv, oldConv, newConv, store.SwitchClear)
	})

	t.Run("heal", func(t *testing.T) {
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
			_, _ = pool.Exec(context.Background(), `DELETE FROM session_switches WHERE host_id=$1`, hostID)
			_, _ = pool.Exec(context.Background(), `DELETE FROM session_living WHERE host_id=$1`, hostID)
		})
		oldConv := switchSID
		newConv := "11111111-1111-4111-8111-000000000009"
		if _, err := srv.db.KeepLiving(t.Context(), hostID, "boot-heal-acts", now.Add(-time.Minute), []store.LivingSession{
			{Conversation: oldConv, Session: "aacpanel-2", CWD: dir, Transport: "stream"},
		}); err != nil {
			t.Fatal(err)
		}
		ids := seedTransferActs(t, srv, oldConv, "aacpanel-2", peerConv, "a9", now.Add(-30*time.Second))

		raw, err := json.Marshal(map[string]any{
			"bootId": "boot-heal-acts", "at": now.Unix(), "sessionsAt": now.Unix(),
			"sessions": []map[string]any{{
				"session": "aacpanel-2", "sessionId": newConv, "switchedFrom": oldConv,
				"switchedAt": now.Add(-10 * time.Second).Format(time.RFC3339Nano),
				"cwd":        dir, "transport": "stream", "holderProtocol": stream.ResetSince, "status": "idle",
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		srv.host = host.NewReader(snapshotWith(t, string(raw)))
		if err := srv.keepLiving(t.Context(), now); err != nil {
			t.Fatal(err)
		}
		assertTransferActs(t, srv, ids, oldConv, newConv, "aacpanel-2", "reset")
		assertPrevious(t, srv, oldConv, newConv, "")
	})
}

func TestMovedActsServeNewSessionPG(t *testing.T) {
	const (
		oldConv  = "567f4d24-cd5f-48fa-bdc1-04c89d203494"
		newConv  = "667f4d24-cd5f-48fa-bdc1-04c89d203495"
		peerConv = "767f4d24-cd5f-48fa-bdc1-04c89d203496"
		oldName  = "sentinel"
		newName  = "codex-beef0009"
		newCWD   = "/srv/proj/shop/.worktrees/next"
	)

	s, exec := newChainServer(t)
	s.hostName = t.Name()
	pool, err := s.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	hostID, err := s.db.HostID(t.Context(), s.hostName)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)

	// Start with oldConv live as sentinel and peerConv live as peer.
	setSnapshot := func(rows ...map[string]any) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"at": now.Unix(), "sessionsAt": now.Unix(), "sessions": rows})
		if err != nil {
			t.Fatal(err)
		}
		s.host = host.NewReader(snapshotWith(t, string(raw)))
	}
	oldRow := map[string]any{"session": oldName, "sessionId": oldConv, "cwd": "/srv/proj/shop/.worktrees/fix", "transport": "stream"}
	newRow := map[string]any{"session": newName, "sessionId": newConv, "cwd": newCWD, "transport": "stream"}
	peerRow := map[string]any{"session": "peer", "sessionId": peerConv, "cwd": "/srv/proj/peer", "transport": "stream"}
	setSnapshot(oldRow, peerRow)

	// 1. Create a failed chain, an open 3-step chain (with a scheduled command on step 3),
	// a chain with an undelivered notice on a closed step, two open secret acts, and two open claims.
	failedID := createChain(t, s, personrequest.Step{Who: "you", Text: "Login", Command: "login"}, personrequest.Step{Who: "agent", Text: "Verify"})
	if w := chainPress(t, s, "act.run", failedID, 1, ""); w.Code != http.StatusOK {
		t.Fatalf("run failed chain: %d %s", w.Code, w.Body.String())
	}
	exec.setExit(true, 2, "denied")
	chainPoll(t, s, failedID)

	windowFrom := now.Add(2 * time.Minute).Format(time.RFC3339)
	flowID := createChain(t, s,
		personrequest.Step{Who: "you", Text: "Approve"},
		personrequest.Step{Who: "agent", Text: "Prepare"},
		personrequest.Step{Who: "you", Text: "Deploy", Command: "deploy", From: windowFrom},
	)
	withdrawID := createChain(t, s, personrequest.Step{Who: "you", Text: "Extra step"})

	// Closed chain whose completion notice could not be delivered before the switch.
	exec.refuse = true
	queuedNoticeID := createChain(t, s, personrequest.Step{Who: "you", Text: "Confirm"})
	if w := chainPress(t, s, "session.send", queuedNoticeID, 1, "done"); w.Code != http.StatusOK {
		t.Fatalf("answer queued-notice chain: %d %s", w.Code, w.Body.String())
	}
	exec.refuse = false

	secretSaveID := newSecretAct(t, s, "deploy.env")
	secretWithdrawID := newSecretAct(t, s, "extra.env")

	ownClaim, err := s.db.CreateClaim(t.Context(), oldConv, oldName, "peer", peerConv, "Finish review", act.ClaimInput{Expects: "done"})
	if err != nil {
		t.Fatal(err)
	}
	peerClaim, err := s.db.CreateClaim(t.Context(), peerConv, "peer", oldName, oldConv, "Check build", act.ClaimInput{Expects: "done"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM acts WHERE id IN ($1,$2)`, ownClaim.ID, peerClaim.ID)
	})

	// Move acts via Store.MoveActs (the convert/restart path) with a renamed replacement.
	if err := s.db.MoveActs(t.Context(), hostID, oldConv, newConv, newName, store.SwitchConvert, now); err != nil {
		t.Fatal(err)
	}

	// Keep oldConv briefly alive alongside newConv so we can verify oldConv is actively refused.
	setSnapshot(oldRow, newRow, peerRow)

	// 2. operateChain: old conversation with a different name is refused with 409; new conversation succeeds.
	for _, body := range []map[string]any{
		{"conversation": oldConv, "id": failedID, "reopen": 1},
		{"conversation": oldConv, "id": withdrawID, "withdraw": true},
		{"conversation": oldConv, "id": secretWithdrawID, "withdraw": true},
	} {
		if w := chainAPI(t, s, body); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "another session or project") {
			t.Fatalf("old conversation accepted for %v: %d %s", body, w.Code, w.Body.String())
		}
	}
	if w := chainAPI(t, s, map[string]any{"conversation": newConv, "id": failedID, "reopen": 1}); w.Code != http.StatusOK {
		t.Fatalf("new conversation reopen failed: %d %s", w.Code, w.Body.String())
	}
	if w := chainAPI(t, s, map[string]any{"conversation": newConv, "id": withdrawID, "withdraw": true}); w.Code != http.StatusOK {
		t.Fatalf("new conversation withdraw chain failed: %d %s", w.Code, w.Body.String())
	}
	if w := chainAPI(t, s, map[string]any{"conversation": newConv, "id": secretWithdrawID, "withdraw": true}); w.Code != http.StatusOK {
		t.Fatalf("new conversation withdraw secret failed: %d %s", w.Code, w.Body.String())
	}

	// Retire oldRow from the live snapshot; only newRow and peerRow remain live.
	setSnapshot(newRow, peerRow)

	// Person cancels the reopened chain from the card targeting newName -> wakes newName.
	sendsBefore := len(exec.captured(action.SessionSend))
	cancelBody, _ := json.Marshal(map[string]any{"kind": "act.cancel", "target": newName, "params": map[string]any{"act": failedID, "note": "No longer needed"}})
	if w := post(t, s, string(cancelBody)); w.Code != http.StatusOK {
		t.Fatalf("act.cancel on moved chain failed: %d %s", w.Code, w.Body.String())
	}
	sends := exec.captured(action.SessionSend)
	if len(sends) != sendsBefore+1 || sends[len(sends)-1].Target != newName || !strings.Contains(sends[len(sends)-1].Text, "No longer needed") {
		t.Fatalf("act.cancel did not wake %s: %+v", newName, sends)
	}

	// 3. Human answer on the card: even when the request names the old session, the reply routes to newName.
	sendsBefore = len(exec.captured(action.SessionSend))
	oldPress, _ := json.Marshal(map[string]any{"kind": "session.send", "target": oldName, "params": map[string]any{"act": flowID, "step": 1, "answer": "done"}})
	if w := post(t, s, string(oldPress)); w.Code != http.StatusOK {
		t.Fatalf("human answer on moved chain failed: %d %s", w.Code, w.Body.String())
	}
	sends = exec.captured(action.SessionSend)
	if len(sends) != sendsBefore+1 || sends[len(sends)-1].Target != newName || !strings.Contains(sends[len(sends)-1].Text, "Step 2 is yours") {
		t.Fatalf("step 1 answer did not wake %s: %+v", newName, sends)
	}

	// 4. New session reports agent step 2, window push finds newConv/newName, command runs in newCWD,
	// and step 3 completion wakes newName.
	if w := chainAPI(t, s, map[string]any{"conversation": newConv, "id": flowID, "step": 2, "outcome": "done", "note": "Ready"}); w.Code != http.StatusOK {
		t.Fatalf("new conversation step 2 report failed: %d %s", w.Code, w.Body.String())
	}
	ps := &pushStore{taken: make(chan time.Time, 4)}
	s.push = notify.New(ps, "")
	pushCtx, cancelPush := context.WithCancel(t.Context())
	pushDone := make(chan struct{})
	go func() { defer close(pushDone); s.push.Run(pushCtx) }()
	t.Cleanup(func() { cancelPush(); <-pushDone })
	if err := s.pushChainWindow(t.Context(), flowID, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	taken(t, ps, time.Second, "command window push for new session")

	// Start step 3 (after window opened) — must use newCWD from LiveSessionOf(newConv).
	if _, err := pool.Exec(t.Context(), `UPDATE acts SET body=jsonb_set(body,'{steps,2,from}',to_jsonb($2::text)) WHERE id=$1`,
		flowID, now.Add(-time.Minute).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	runStep3, _ := json.Marshal(map[string]any{"kind": "act.run", "target": newName, "params": map[string]any{"act": flowID, "step": 3}})
	if w := post(t, s, string(runStep3)); w.Code != http.StatusOK {
		t.Fatalf("act.run step 3 failed: %d %s", w.Code, w.Body.String())
	}
	starts := exec.captured(action.TermStart)
	if last := starts[len(starts)-1]; last.Place != newCWD || last.TermCommand != "deploy" {
		t.Fatalf("step 3 started in %+v, want place=%s", last, newCWD)
	}
	exec.setExit(true, 0, "deployed ok")
	sendsBefore = len(exec.captured(action.SessionSend))
	chainPoll(t, s, flowID)
	sends = exec.captured(action.SessionSend)
	if len(sends) != sendsBefore+1 || sends[len(sends)-1].Target != newName || !strings.Contains(sends[len(sends)-1].Text, "The chain is done.") {
		t.Fatalf("step 3 completion did not wake %s: %+v", newName, sends)
	}

	// 5. Previously queued notice on closed chain delivers to newName on pollChain.
	sendsBefore = len(exec.captured(action.SessionSend))
	chainPoll(t, s, queuedNoticeID)
	sends = exec.captured(action.SessionSend)
	if len(sends) != sendsBefore+1 || sends[len(sends)-1].Target != newName || !strings.Contains(sends[len(sends)-1].Text, "The chain is done.") {
		t.Fatalf("queued notice did not reach %s: %+v", newName, sends)
	}

	// 6. Secret save on moved act targeting newName succeeds.
	saveSecret, _ := json.Marshal(map[string]any{
		"kind": "secret.put", "target": newName,
		"params": map[string]any{"act": secretSaveID, "name": "deploy.env", "text": "KEY=val"},
	})
	secretClient, secretFake := startFakeExec(t, action.Response{OK: true, SecretPath: "/srv/secrets/deploy.env"})
	origExec := s.exec
	s.exec = secretClient
	if w := post(t, s, string(saveSecret)); w.Code != http.StatusOK {
		t.Fatalf("secret.put on moved act failed: %d %s", w.Code, w.Body.String())
	}
	if req := <-secretFake.got; req.Target != newName || req.Secret == nil || req.Secret.Act != secretSaveID {
		t.Fatalf("secret.put sent to %+v", req)
	}
	s.exec = origExec

	// 7. Claims after rename: peer replies to ownClaim without naming to -> reaches newName;
	// newName replies to peerClaim -> reaches peer.
	letterBefore := len(exec.captured(action.SessionLetter))
	peerReply, _ := json.Marshal(map[string]any{
		"kind": action.SessionLetter, "target": "",
		"params": map[string]any{"from": peerConv, "text": "Done", "re": ownClaim.ID, "outcome": "done"},
	})
	if w := post(t, s, string(peerReply)); w.Code != http.StatusOK {
		t.Fatalf("peer reply to moved claim failed: %d %s", w.Code, w.Body.String())
	}
	letters := exec.captured(action.SessionLetter)
	if len(letters) != letterBefore+1 || letters[len(letters)-1].Target != newName {
		t.Fatalf("claim reply letter went to %+v, want target=%s", letters, newName)
	}

	newReply, _ := json.Marshal(map[string]any{
		"kind": action.SessionLetter, "target": "",
		"params": map[string]any{"from": newConv, "text": "Build green", "re": peerClaim.ID, "outcome": "done"},
	})
	if w := post(t, s, string(newReply)); w.Code != http.StatusOK {
		t.Fatalf("new session reply to moved incoming claim failed: %d %s", w.Code, w.Body.String())
	}
	letters = exec.captured(action.SessionLetter)
	if len(letters) != letterBefore+2 || letters[len(letters)-1].Target != "peer" {
		t.Fatalf("incoming claim reply went to %+v, want target=peer", letters)
	}
}
