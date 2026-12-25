package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/act"
	"aacpanel/internal/action"
	"aacpanel/internal/host"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

func seedLivingRow(t *testing.T, s *Server, boot string, row store.LivingSession) {
	t.Helper()
	hostID, err := s.db.HostID(t.Context(), s.hostName)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := s.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM session_living WHERE host_id=$1 AND boot_id=$2`, hostID, boot)
		_, _ = pool.Exec(context.Background(), `DELETE FROM session_boots WHERE host_id=$1 AND boot_id=$2`, hostID, boot)
	})
	if _, err := s.db.KeepLiving(t.Context(), hostID, boot, time.Now().UTC(), []store.LivingSession{row}); err != nil {
		t.Fatal(err)
	}
}

func seedTwoProjects(t *testing.T, s *Server) (alphaID, betaID int) {
	t.Helper()
	pool, err := s.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	var profileID, groupID int
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profiles(name, config_dir, prefix) VALUES ($1, $2, '/srv/proj') RETURNING id`,
		t.Name(), "/home/u/.claude-"+strings.ToLower(t.Name())).Scan(&profileID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profile_groups(profile_id, name) VALUES ($1, 'work') RETURNING id`, profileID).Scan(&groupID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profile_projects(group_id, name, path, session_name) VALUES ($1, 'alpha', '/srv/proj/alpha', 'sentinel') RETURNING id`,
		groupID).Scan(&alphaID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO profile_projects(group_id, name, path, session_name) VALUES ($1, 'beta', '/srv/proj/beta', 'sentinel') RETURNING id`,
		groupID).Scan(&betaID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM profile_projects WHERE id IN ($1, $2)`, alphaID, betaID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM profile_groups WHERE id=$1`, groupID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM profiles WHERE id=$1`, profileID)
	})
	return alphaID, betaID
}

func TestActGetEndpointReadsAnyActByIDPG(t *testing.T) {
	s, _ := newChainServer(t)
	id := createChain(t, s, personrequest.Step{Who: "you", Text: "Confirm deployment"})

	w := httptest.NewRecorder()
	s.routes(s.localGate()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/acts/"+id, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/acts/{id}: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Act act.Record `json:"act"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Act.ID != id || !got.Act.Chain() || got.Act.Title != "Release" {
		t.Fatalf("unexpected act: %+v", got.Act)
	}

	w = httptest.NewRecorder()
	s.routes(s.localGate()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/acts/not-a-valid-id", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status: %d", w.Code)
	}

	w = httptest.NewRecorder()
	s.routes(s.localGate()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/acts/"+strings.Repeat("0", 32), nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing id status: %d", w.Code)
	}
}

func TestPersonClosesPastConversationActsOfSameSessionPG(t *testing.T) {
	const (
		oldConv  = "10000000-0000-4000-8000-000000000001"
		newConv  = "10000000-0000-4000-8000-000000000002"
		peerConv = "10000000-0000-4000-8000-000000000003"
	)
	s, exec := newChainServer(t)
	s.hostName = t.Name()
	alphaID, _ := seedTwoProjects(t, s)
	seedLivingRow(t, s, "boot-past-human", store.LivingSession{
		Conversation: oldConv, Session: "sentinel", ProjectID: alphaID, CWD: "/srv/proj/alpha", Transport: "stream",
	})

	pool, err := s.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	blocking := true
	chainAnswer, err := s.db.CreateAct(t.Context(), oldConv, "sentinel", act.Input{
		Kind: "do", Title: "Approve release", Blocking: &blocking,
		Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Approve"}, {Who: "agent", Text: "Verify"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	chainToCancel, err := s.db.CreateAct(t.Context(), oldConv, "sentinel", act.Input{
		Kind: "do", Title: "Restart proxy", Blocking: &blocking,
		Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Restart"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := s.db.CreateAct(t.Context(), oldConv, "sentinel", act.Input{
		Kind: "do", Title: "Check router", Blocking: &blocking, Body: act.Body{Steps: "Check lights"},
	})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := s.db.CreateAct(t.Context(), oldConv, "sentinel", act.Input{
		Kind: "secret", Title: "API key", Blocking: &blocking, Body: act.Body{Name: "api.env"},
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.db.CreateClaim(t.Context(), oldConv, "sentinel", "peer", peerConv, "Check logs", act.ClaimInput{Expects: "done"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM acts WHERE id = ANY($1)`,
			[]string{chainAnswer.ID, chainToCancel.ID, legacy.ID, secret.ID, claim.ID})
	})

	// Only newConv (after restart) and peerConv are live; oldConv is gone.
	snap, _ := json.Marshal(map[string]any{
		"at": time.Now().Unix(), "sessionsAt": time.Now().Unix(),
		"sessions": []map[string]any{
			{"session": "sentinel", "sessionId": newConv, "cwd": "/srv/proj/alpha", "transport": "stream"},
			{"session": "peer", "sessionId": peerConv, "cwd": "/srv/proj/beta", "transport": "stream"},
		},
	})
	s.host = host.NewReader(snapshotWith(t, string(snap)))

	// 1. Answer chain step -> delivered to live sentinel.
	if w := chainPress(t, s, "session.send", chainAnswer.ID, 1, "done"); w.Code != http.StatusOK {
		t.Fatalf("answer past chain: %d %s", w.Code, w.Body.String())
	}
	// 2. Cancel chain -> delivered to live sentinel.
	if w := chainCancel(t, s, "sentinel", chainToCancel.ID, "Not needed"); w.Code != http.StatusOK {
		t.Fatalf("cancel past chain: %d %s", w.Code, w.Body.String())
	}
	// 3. Answer legacy request -> delivered to live sentinel.
	if w := post(t, s, `{"kind":"session.send","target":"sentinel","params":{"act":"`+legacy.ID+`","answer":"cant","note":"Unavailable"}}`); w.Code != http.StatusOK {
		t.Fatalf("answer past legacy request: %d %s", w.Code, w.Body.String())
	}
	// 4. Decline secret -> delivered to live sentinel.
	if w := post(t, s, `{"kind":"session.send","target":"sentinel","params":{"act":"`+secret.ID+`","answer":"decline","note":"No key"}}`); w.Code != http.StatusOK {
		t.Fatalf("decline past secret: %d %s", w.Code, w.Body.String())
	}
	// 5. Withdraw claim (even with a different target name) -> succeeds and notifies peer & sentinel.
	if w := post(t, s, `{"kind":"act.withdraw","target":"other-screen","params":{"act":"`+claim.ID+`"}}`); w.Code != http.StatusOK {
		t.Fatalf("withdraw past claim: %d %s", w.Code, w.Body.String())
	}

	sends := exec.captured(action.SessionSend)
	if len(sends) != 4 {
		t.Fatalf("expected 4 sends to live sentinel, got %d: %+v", len(sends), sends)
	}
	for i, send := range sends {
		if send.Target != "sentinel" {
			t.Errorf("send %d went to %q, want sentinel", i, send.Target)
		}
	}
	letters := exec.captured(action.SessionLetter)
	if len(letters) != 2 {
		t.Fatalf("expected 2 claim withdrawal letters, got %d: %+v", len(letters), letters)
	}
	for _, id := range []string{chainToCancel.ID, legacy.ID, secret.ID, claim.ID} {
		row, ok, err := s.db.ActByID(t.Context(), id)
		if err != nil || !ok || row.Open() {
			t.Errorf("act %s not closed: %+v %v %v", id, row, ok, err)
		}
	}
}

func TestSessionOperatesPastConversationActsSameProjectPG(t *testing.T) {
	const (
		oldConv      = "20000000-0000-4000-8000-000000000001"
		newConv      = "20000000-0000-4000-8000-000000000002"
		otherName    = "20000000-0000-4000-8000-000000000003"
		otherProject = "20000000-0000-4000-8000-000000000004"
		codexConv    = "20000000-0000-4000-8000-000000000005"
		peerConv     = "20000000-0000-4000-8000-000000000006"
	)
	s, exec := newChainServer(t)
	s.hostName = t.Name()
	alphaID, _ := seedTwoProjects(t, s)
	seedLivingRow(t, s, "boot-past-session", store.LivingSession{
		Conversation: oldConv, Session: "sentinel", ProjectID: alphaID, CWD: "/srv/proj/alpha", Transport: "stream",
	})

	pool, err := s.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	blocking := true
	withdrawChain, err := s.db.CreateAct(t.Context(), oldConv, "sentinel", act.Input{
		Kind: "do", Title: "Old chain", Blocking: &blocking,
		Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Run"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	codexWithdrawChain, err := s.db.CreateAct(t.Context(), oldConv, "sentinel", act.Input{
		Kind: "do", Title: "Converted chain", Blocking: &blocking,
		Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Check"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reopenChain, err := s.db.CreateAct(t.Context(), oldConv, "sentinel", act.Input{
		Kind: "do", Title: "Failed chain", Blocking: &blocking,
		Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Login", Command: "login"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE acts SET state='failed', outputs='[{"state":"failed"}]' WHERE id=$1`, reopenChain.ID); err != nil {
		t.Fatal(err)
	}
	agentStepChain, err := s.db.CreateAct(t.Context(), oldConv, "sentinel", act.Input{
		Kind: "do", Title: "Agent step chain", Blocking: &blocking,
		Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Prepare"}, {Who: "agent", Text: "Inspect"}, {Who: "you", Text: "Approve"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE acts SET step=2, outputs='[{"state":"done"},null,null]' WHERE id=$1`, agentStepChain.ID); err != nil {
		t.Fatal(err)
	}
	oldSecret, err := s.db.CreateAct(t.Context(), oldConv, "sentinel", act.Input{
		Kind: "secret", Title: "Token", Blocking: &blocking, Body: act.Body{Name: "tok.env"},
	})
	if err != nil {
		t.Fatal(err)
	}
	inClaim, err := s.db.CreateClaim(t.Context(), peerConv, "peer", "sentinel", oldConv, "Verify", act.ClaimInput{Expects: "done"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM acts WHERE id = ANY($1)`,
			[]string{withdrawChain.ID, codexWithdrawChain.ID, reopenChain.ID, agentStepChain.ID, oldSecret.ID, inClaim.ID})
	})

	snap, _ := json.Marshal(map[string]any{
		"at": time.Now().Unix(), "sessionsAt": time.Now().Unix(),
		"sessions": []map[string]any{
			{"session": "sentinel", "sessionId": newConv, "cwd": "/srv/proj/alpha", "transport": "stream"},
			{"session": "other", "sessionId": otherName, "cwd": "/srv/proj/alpha", "transport": "stream"},
			{"session": "sentinel", "sessionId": otherProject, "cwd": "/srv/proj/beta", "transport": "stream"},
			{"session": "codex-00001234", "title": "sentinel", "agent": schema.AgentCodex, "sessionId": codexConv, "cwd": "/srv/proj/alpha", "transport": "stream"},
			{"session": "peer", "sessionId": peerConv, "cwd": "/srv/proj/beta", "transport": "stream"},
		},
	})
	s.host = host.NewReader(snapshotWith(t, string(snap)))

	// Different session name in the same project -> refused.
	for _, body := range []map[string]any{
		{"conversation": otherName, "id": withdrawChain.ID, "withdraw": true},
		{"conversation": otherName, "id": reopenChain.ID, "reopen": 1},
		{"conversation": otherName, "id": agentStepChain.ID, "step": 2, "outcome": "done"},
		{"conversation": otherName, "id": oldSecret.ID, "withdraw": true},
	} {
		if w := chainAPI(t, s, body); w.Code != http.StatusConflict {
			t.Fatalf("different session name accepted %v: %d %s", body, w.Code, w.Body.String())
		}
	}
	if w := claimPost(t, s, "", map[string]any{"from": otherName, "re": inClaim.ID, "outcome": "done", "text": "Done"}); w.Code != http.StatusConflict {
		t.Fatalf("different session name answered claim: %d %s", w.Code, w.Body.String())
	}

	// Same session name in a different project -> refused.
	for _, body := range []map[string]any{
		{"conversation": otherProject, "id": withdrawChain.ID, "withdraw": true},
		{"conversation": otherProject, "id": reopenChain.ID, "reopen": 1},
		{"conversation": otherProject, "id": agentStepChain.ID, "step": 2, "outcome": "done"},
		{"conversation": otherProject, "id": oldSecret.ID, "withdraw": true},
	} {
		if w := chainAPI(t, s, body); w.Code != http.StatusConflict {
			t.Fatalf("different project accepted %v: %d %s", body, w.Code, w.Body.String())
		}
	}
	if w := claimPost(t, s, "", map[string]any{"from": otherProject, "re": inClaim.ID, "outcome": "done", "text": "Done"}); w.Code != http.StatusConflict {
		t.Fatalf("different project answered claim: %d %s", w.Code, w.Body.String())
	}

	// Same session name in the same project after restart -> all operations succeed.
	if w := chainAPI(t, s, map[string]any{"conversation": newConv, "id": withdrawChain.ID, "withdraw": true}); w.Code != http.StatusOK {
		t.Fatalf("same session withdraw chain: %d %s", w.Code, w.Body.String())
	}
	if row, ok, err := s.db.ActByID(t.Context(), withdrawChain.ID); err != nil || !ok || row.State != "withdrawn" {
		t.Fatalf("withdrawn chain state: %+v %v %v", row, ok, err)
	}
	if w := chainAPI(t, s, map[string]any{"conversation": newConv, "id": oldSecret.ID, "withdraw": true}); w.Code != http.StatusOK {
		t.Fatalf("same session withdraw secret: %d %s", w.Code, w.Body.String())
	}
	if row, ok, err := s.db.ActByID(t.Context(), oldSecret.ID); err != nil || !ok || row.State != "withdrawn" {
		t.Fatalf("withdrawn secret state: %+v %v %v", row, ok, err)
	}
	if w := chainAPI(t, s, map[string]any{"conversation": newConv, "id": reopenChain.ID, "reopen": 1}); w.Code != http.StatusOK {
		t.Fatalf("same session reopen chain: %d %s", w.Code, w.Body.String())
	}
	if row, ok, err := s.db.ActByID(t.Context(), reopenChain.ID); err != nil || !ok || row.State != "open" || row.Conversation != newConv {
		t.Fatalf("reopened chain did not adopt new conversation: %+v %v %v", row, ok, err)
	}
	if w := chainAPI(t, s, map[string]any{"conversation": newConv, "id": agentStepChain.ID, "step": 2, "outcome": "done", "note": "Checked"}); w.Code != http.StatusOK {
		t.Fatalf("same session agent step: %d %s", w.Code, w.Body.String())
	}
	if row, ok, err := s.db.ActByID(t.Context(), agentStepChain.ID); err != nil || !ok || *row.Step != 3 || row.Conversation != newConv {
		t.Fatalf("advanced chain: %+v %v %v", row, ok, err)
	}

	// Converted codex session keeping the title in the same project -> withdraws past chain.
	if w := chainAPI(t, s, map[string]any{"conversation": codexConv, "id": codexWithdrawChain.ID, "withdraw": true}); w.Code != http.StatusOK {
		t.Fatalf("converted session withdraw chain: %d %s", w.Code, w.Body.String())
	}

	// Same session name in the same project answers a past conversation's claim.
	if w := claimPost(t, s, "", map[string]any{"from": newConv, "re": inClaim.ID, "outcome": "done", "text": "Verified"}); w.Code != http.StatusOK {
		t.Fatalf("same session answer past claim: %d %s", w.Code, w.Body.String())
	}
	if letters := exec.captured(action.SessionLetter); len(letters) != 1 || letters[0].Target != "peer" {
		t.Fatalf("claim reply delivery: %+v", letters)
	}
}

func TestPersonClosesActsOfClosedSessionWithoutErrorPG(t *testing.T) {
	const (
		goneConv = "30000000-0000-4000-8000-000000000001"
		peerConv = "30000000-0000-4000-8000-000000000002"
	)
	s, exec := newChainServer(t)
	// Snapshot contains no live sessions at all: every act's session is closed.
	s.host = host.NewReader(snapshotWith(t, `{"sessions":[]}`))

	pool, err := s.db.Pool()
	if err != nil {
		t.Fatal(err)
	}
	blocking := true
	doneChain, err := s.db.CreateAct(t.Context(), goneConv, "closed-sess", act.Input{
		Kind: "do", Title: "Done chain", Blocking: &blocking,
		Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Confirm"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cantChain, err := s.db.CreateAct(t.Context(), goneConv, "closed-sess", act.Input{
		Kind: "do", Title: "Cant chain", Blocking: &blocking,
		Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Confirm"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelChainAct, err := s.db.CreateAct(t.Context(), goneConv, "closed-sess", act.Input{
		Kind: "do", Title: "Cancel chain", Blocking: &blocking,
		Body: act.Body{Chain: []personrequest.Step{{Who: "you", Text: "Step 1"}, {Who: "agent", Text: "Step 2"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Seed a stale undelivered notice on cancelChainAct to verify closing a dead session is not blocked by it.
	if _, err := pool.Exec(t.Context(), `UPDATE acts SET notice='{"id":"stale-1","text":"stale"}' WHERE id=$1`, cancelChainAct.ID); err != nil {
		t.Fatal(err)
	}
	legacy, err := s.db.CreateAct(t.Context(), goneConv, "closed-sess", act.Input{
		Kind: "do", Title: "Legacy task", Blocking: &blocking, Body: act.Body{Steps: "Reboot"},
	})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := s.db.CreateAct(t.Context(), goneConv, "closed-sess", act.Input{
		Kind: "secret", Title: "Token", Blocking: &blocking, Body: act.Body{Name: "closed.env"},
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.db.CreateClaim(t.Context(), goneConv, "closed-sess", "closed-peer", peerConv, "Follow up", act.ClaimInput{Expects: "done"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM acts WHERE id = ANY($1)`,
			[]string{doneChain.ID, cantChain.ID, cancelChainAct.ID, legacy.ID, secret.ID, claim.ID})
	})

	checkClosed := func(label string, w *httptest.ResponseRecorder, id, wantState string) {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", label, w.Code, w.Body.String())
		}
		var body struct {
			OK          bool   `json:"ok"`
			Undelivered bool   `json:"undelivered"`
			Detail      string `json:"detail"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || !body.OK || !body.Undelivered || body.Detail == "" {
			t.Fatalf("%s response: %s", label, w.Body.String())
		}
		row, ok, err := s.db.ActByID(t.Context(), id)
		if err != nil || !ok {
			t.Fatalf("%s lookup: %v %v", label, ok, err)
		}
		if row.State != wantState || row.Closed == nil || row.Answer == nil || !row.Answer.Undelivered || row.Notice != nil {
			t.Fatalf("%s stored row: %+v answer=%+v notice=%+v", label, row, row.Answer, row.Notice)
		}
	}

	checkClosed("chain done", post(t, s, `{"kind":"session.send","target":"closed-sess","params":{"act":"`+doneChain.ID+`","step":1,"answer":"done","note":"Done"}}`), doneChain.ID, "answered")
	checkClosed("chain cant", post(t, s, `{"kind":"session.send","target":"closed-sess","params":{"act":"`+cantChain.ID+`","step":1,"answer":"cant","note":"No access"}}`), cantChain.ID, "declined")
	checkClosed("chain cancel", chainCancel(t, s, "closed-sess", cancelChainAct.ID, "Obsolete"), cancelChainAct.ID, "withdrawn")
	checkClosed("legacy done", post(t, s, `{"kind":"session.send","target":"closed-sess","params":{"act":"`+legacy.ID+`","answer":"done","note":"Done"}}`), legacy.ID, "answered")
	checkClosed("secret decline", post(t, s, `{"kind":"session.send","target":"closed-sess","params":{"act":"`+secret.ID+`","answer":"decline","note":"No"}}`), secret.ID, "declined")
	checkClosed("claim withdraw", post(t, s, `{"kind":"act.withdraw","target":"closed-sess","params":{"act":"`+claim.ID+`"}}`), claim.ID, "withdrawn")

	if sends := exec.captured(action.SessionSend); len(sends) != 0 {
		t.Fatalf("closed session acts sent messages: %+v", sends)
	}
	if letters := exec.captured(action.SessionLetter); len(letters) != 0 {
		t.Fatalf("closed claim sent letters: %+v", letters)
	}
	active, err := s.db.ActiveChains(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range active {
		if row.ID == doneChain.ID || row.ID == cantChain.ID || row.ID == cancelChainAct.ID {
			t.Fatalf("closed undelivered chain stayed active for polling: %+v", row)
		}
	}
}
