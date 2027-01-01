package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"aacpanel/deploy/migrations"
)

func TestMoveConversationMigratesLiveStateAndRetiresOldPG(t *testing.T) {
	s := requestStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	hostID, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	const oldID = "11111111-1111-4111-8111-111111111111"
	const newID = "22222222-2222-4222-8222-222222222222"
	const childID = "33333333-3333-4333-8333-333333333333"
	const peerID = "44444444-4444-4444-8444-444444444444"
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM session_living WHERE host_id = $1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM parent_questions WHERE conversation IN ($1,$2,$3) OR parent IN ($1,$2)`, oldID, newID, childID)
		_, _ = pool.Exec(ctx, `DELETE FROM acts WHERE conversation IN ($1,$2,$3) OR peer_conversation IN ($1,$2)`, oldID, newID, peerID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_restarts WHERE conversation IN ($1,$2,$3)`, oldID, newID, childID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_seen WHERE conversation IN ($1,$2)`, oldID, newID)
	})

	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := s.KeepLiving(t.Context(), hostID, "boot-1", now, []LivingSession{
		{Conversation: oldID, Session: "lab", ProjectID: 42, Project: "Lab", Contour: "personal", CWD: "/srv/lab", Transport: "stream"},
		{Conversation: childID, Session: "child", ProjectID: 42, Project: "Lab", Contour: "personal", CWD: "/srv/lab", Transport: "stream", Parent: "lab", ParentConversation: oldID},
	}); err != nil {
		t.Fatal(err)
	}

	// Unanswered delegated questions both as parent and as child, plus an answered one that must stay on oldID.
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO parent_questions (conversation, question, parent, due, answered)
		VALUES ($1, 'q-child', $2, $4, false),
		       ($2, 'q-own',   $3, $4, false),
		       ($2, 'q-done',  $3, $4, true)`,
		childID, oldID, peerID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Acts on oldID across kinds and states:
	// - ask: dead question of the cleared context -> withdrawn by reset, stays on oldID
	// - do (open, failed chain, closed chain with undelivered notice), secret (open),
	//   call (open), claim (open owner & peer) -> move to newID and lab-renamed
	// - closed acts without pending notice -> stay on oldID as history
	const (
		actCallID        = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1"
		actDoneID        = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa2"
		actClaimPeerID   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa3"
		actAskID         = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa4"
		actDoID          = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa5"
		actSecretID      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa6"
		actClaimOwnID    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa7"
		actDoFailedID    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa8"
		actDoNoticeID    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa9"
		actDoClosedID    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa10"
		actSecretDoneID  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa11"
		actClaimClosedID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa12"
	)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, step, outputs, notice, created_at, closed_at)
		VALUES ($1,  $10, 'lab', 'call',   'open',     'Need input',   '{}',                                  NULL, NULL,                         NULL,                                        $11, NULL),
		       ($2,  $10, 'lab', 'call',   'answered', 'Old done',     '{}',                                  NULL, NULL,                         NULL,                                        $11, $11),
		       ($3,  $10, 'lab', 'ask',    'open',     'Which way?',   '{}',                                  NULL, NULL,                         NULL,                                        $11, NULL),
		       ($4,  $10, 'lab', 'do',     'open',     'Run deploy',   '{"steps":[{"who":"you","text":"A"}]}', 1,   '[null]',                     NULL,                                        $11, NULL),
		       ($5,  $10, 'lab', 'secret', 'open',     'API token',    '{"name":"api.key"}',                  NULL, NULL,                         NULL,                                        $11, NULL),
		       ($6,  $10, 'lab', 'do',     'failed',   'Failed step',  '{"steps":[{"who":"you","text":"B"}]}', 1,   '[{"state":"failed"}]',       NULL,                                        $11, NULL),
		       ($7,  $10, 'lab', 'do',     'answered', 'Queued reply', '{"steps":[{"who":"you","text":"C"}]}', 1,   '[{"state":"done"}]',         '{"id":"n1","text":"The chain is done."}',   $11, $11),
		       ($8,  $10, 'lab', 'do',     'answered', 'Done chain',   '{"steps":[{"who":"you","text":"D"}]}', 1,   '[{"state":"done"}]',         NULL,                                        $11, $11),
		       ($9,  $10, 'lab', 'secret', 'answered', 'Old token',    '{"name":"old.key"}',                  NULL, NULL,                         NULL,                                        $11, $11)`,
		actCallID, actDoneID, actAskID, actDoID, actSecretID, actDoFailedID, actDoNoticeID, actDoClosedID, actSecretDoneID, oldID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, peer, peer_conversation, created_at, closed_at)
		VALUES ($1, $5, 'peer', 'claim', 'open',     'Check',      '{}', 'lab',  $4, $6, NULL),
		       ($2, $4, 'lab',  'claim', 'open',     'Verify fix', '{}', 'peer', $5, $6, NULL),
		       ($3, $4, 'lab',  'claim', 'answered', 'Old claim',  '{}', 'peer', $5, $6, $6)`,
		actClaimPeerID, actClaimOwnID, actClaimClosedID, oldID, peerID, now); err != nil {
		t.Fatal(err)
	}

	// Active reset cycle on oldID must finish (not move as active), while an active
	// close cycle on childID moves when childID moves.
	if err := s.BeginPreparation(t.Context(), oldID, "lab", PrepareReset, now); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginPreparation(t.Context(), childID, "child", PrepareClose, now); err != nil {
		t.Fatal(err)
	}

	// Seen mark on oldID should copy to newID.
	if _, err := pool.Exec(t.Context(), `INSERT INTO session_seen (conversation, seen_at) VALUES ($1, $2)`, oldID, now); err != nil {
		t.Fatal(err)
	}

	movedAt := now.Add(5 * time.Second)
	if err := s.MoveConversation(t.Context(), hostID, oldID, newID, "lab-renamed", SwitchReset, movedAt); err != nil {
		t.Fatal(err)
	}

	// 1. session_living: newID live with updated session name, oldID archived (live=false), child points to newID.
	var oldLive, newLive bool
	var newSession, childParent, childParentConv string
	if err := pool.QueryRow(t.Context(), `SELECT live FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, oldID).Scan(&oldLive); err != nil {
		t.Fatal(err)
	}
	if oldLive {
		t.Error("old session_living row stayed live=true")
	}
	if err := pool.QueryRow(t.Context(), `SELECT live, session FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, newID).Scan(&newLive, &newSession); err != nil {
		t.Fatal(err)
	}
	if !newLive || newSession != "lab-renamed" {
		t.Errorf("new session_living = (live=%v, session=%q)", newLive, newSession)
	}
	if err := pool.QueryRow(t.Context(), `SELECT parent, parent_conversation FROM session_living WHERE host_id=$1 AND conversation=$2`, hostID, childID).Scan(&childParent, &childParentConv); err != nil {
		t.Fatal(err)
	}
	if childParent != "lab-renamed" || childParentConv != newID {
		t.Errorf("child parent = (%q, %q), want (lab-renamed, %s)", childParent, childParentConv, newID)
	}

	// 2. parent_questions: unanswered child question of this parent moves to newID;
	// unanswered question raised by this reset child itself is closed (answered=true) on oldID;
	// already-answered question stays on oldID.
	var qChildParent, qOwnConv, qDoneConv string
	var qOwnAnswered bool
	if err := pool.QueryRow(t.Context(), `SELECT parent FROM parent_questions WHERE question='q-child'`).Scan(&qChildParent); err != nil {
		t.Fatal(err)
	}
	if qChildParent != newID {
		t.Errorf("q-child parent = %q, want %q", qChildParent, newID)
	}
	if err := pool.QueryRow(t.Context(), `SELECT conversation, answered FROM parent_questions WHERE question='q-own'`).Scan(&qOwnConv, &qOwnAnswered); err != nil {
		t.Fatal(err)
	}
	if qOwnConv != oldID || !qOwnAnswered {
		t.Errorf("q-own = (conversation=%q, answered=%v), want (%q, true) closed by reset", qOwnConv, qOwnAnswered, oldID)
	}
	if err := pool.QueryRow(t.Context(), `SELECT conversation FROM parent_questions WHERE question='q-done'`).Scan(&qDoneConv); err != nil {
		t.Fatal(err)
	}
	if qDoneConv != oldID {
		t.Errorf("answered question moved to %q, want %q", qDoneConv, oldID)
	}

	// 3. acts:
	// - ask: withdrawn by reset on oldID
	// - do (open, failed, closed with queued notice), secret (open), call (open),
	//   claim (open owner and peer): moved to newID / lab-renamed
	// - closed acts without queued notice: stayed on oldID
	var askConv, askState, askBy string
	var askClosed *time.Time
	if err := pool.QueryRow(t.Context(), `SELECT conversation, state, closed_at, answered_by FROM acts WHERE id=$1`, actAskID).Scan(&askConv, &askState, &askClosed, &askBy); err != nil {
		t.Fatal(err)
	}
	if askConv != oldID || askState != "withdrawn" || askClosed == nil || askBy != "reset" {
		t.Errorf("ask act = (conv=%q state=%q closed=%v by=%q), want (%q, withdrawn, non-nil, reset)", askConv, askState, askClosed, askBy, oldID)
	}
	for label, id := range map[string]string{
		"open do":     actDoID,
		"failed do":   actDoFailedID,
		"notice do":   actDoNoticeID,
		"open secret": actSecretID,
		"open call":   actCallID,
		"own claim":   actClaimOwnID,
	} {
		var conv, sess string
		if err := pool.QueryRow(t.Context(), `SELECT conversation, session FROM acts WHERE id=$1`, id).Scan(&conv, &sess); err != nil {
			t.Fatal(err)
		}
		if conv != newID || sess != "lab-renamed" {
			t.Errorf("%s act = (%q, %q), want (%q, lab-renamed)", label, conv, sess, newID)
		}
	}
	for label, id := range map[string]string{
		"done call":    actDoneID,
		"closed do":    actDoClosedID,
		"done secret":  actSecretDoneID,
		"closed claim": actClaimClosedID,
	} {
		var conv string
		if err := pool.QueryRow(t.Context(), `SELECT conversation FROM acts WHERE id=$1`, id).Scan(&conv); err != nil {
			t.Fatal(err)
		}
		if conv != oldID {
			t.Errorf("%s act moved to %q, want %q", label, conv, oldID)
		}
	}
	var claimPeer, claimPeerConv string
	if err := pool.QueryRow(t.Context(), `SELECT peer, peer_conversation FROM acts WHERE id=$1`, actClaimPeerID).Scan(&claimPeer, &claimPeerConv); err != nil {
		t.Fatal(err)
	}
	if claimPeer != "lab-renamed" || claimPeerConv != newID {
		t.Errorf("open claim peer = (%q, %q), want (lab-renamed, %q)", claimPeer, claimPeerConv, newID)
	}

	// 4. session_restarts: active reset cycle on oldID is marked done (not pending on newID).
	var resetDone bool
	var resetFinish string
	if err := pool.QueryRow(t.Context(), `SELECT done, finish FROM session_restarts WHERE conversation=$1`, oldID).Scan(&resetDone, &resetFinish); err != nil {
		t.Fatal(err)
	}
	if !resetDone || resetFinish != PrepareReset {
		t.Errorf("reset cycle = (done=%v, finish=%q), want (true, %q)", resetDone, resetFinish, PrepareReset)
	}
	var pendingOnNew int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM session_restarts WHERE conversation=$1`, newID).Scan(&pendingOnNew); err != nil {
		t.Fatal(err)
	}
	if pendingOnNew != 0 {
		t.Errorf("reset cycle leaked onto new conversation (%d rows)", pendingOnNew)
	}

	// Active close cycle DOES move when childID resets to a new conversation.
	const childNewID = "55555555-5555-4555-8555-555555555555"
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM session_restarts WHERE conversation=$1`, childNewID)
	})
	if err := s.MoveConversation(t.Context(), hostID, childID, childNewID, "child", SwitchReset, movedAt); err != nil {
		t.Fatal(err)
	}
	var closeFinish string
	var closeDone bool
	if err := pool.QueryRow(t.Context(), `SELECT finish, done FROM session_restarts WHERE conversation=$1`, childNewID).Scan(&closeFinish, &closeDone); err != nil {
		t.Fatal(err)
	}
	if closeFinish != PrepareClose || closeDone {
		t.Errorf("moved close cycle = (finish=%q, done=%v), want (close, false)", closeFinish, closeDone)
	}

	// 5. session_seen: copied to newID.
	var seenCount int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM session_seen WHERE conversation=$1`, newID).Scan(&seenCount); err != nil {
		t.Fatal(err)
	}
	if seenCount != 1 {
		t.Errorf("seen mark was not copied to %s", newID)
	}
}

func TestMoveAndHealConversationMoveActiveConvertCyclePG(t *testing.T) {
	s := requestStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	hostID, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	const (
		convA = "aaaaaaaa-1111-4111-8111-111111111111"
		convB = "bbbbbbbb-2222-4222-8222-222222222222"
		convC = "cccccccc-3333-4333-8333-333333333333"
		convD = "dddddddd-4444-4444-8444-444444444444"
		convE = "eeeeeeee-5555-4555-8555-555555555555"
		convF = "ffffffff-6666-4666-8666-666666666666"
	)
	all := []string{convA, convB, convC, convD, convE, convF}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM session_switches WHERE host_id = $1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_living WHERE host_id = $1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_converts WHERE conversation = ANY($1)`, all)
		_, _ = pool.Exec(ctx, `DELETE FROM session_restarts WHERE conversation = ANY($1)`, all)
	})

	now := time.Now().UTC().Truncate(time.Microsecond)
	movedAt := now.Add(time.Minute)

	// 1. MoveConversation: active convert cycle and session_converts row follow A -> B.
	if err := s.BeginConvert(t.Context(), convA, "shop", "codex", true, now); err != nil {
		t.Fatalf("BeginConvert(A): %v", err)
	}
	if err := s.MoveConversation(t.Context(), hostID, convA, convB, "shop-renamed", SwitchReset, movedAt); err != nil {
		t.Fatalf("MoveConversation(A->B): %v", err)
	}
	var session, finish string
	var done bool
	if err := pool.QueryRow(t.Context(), `SELECT session, finish, done FROM session_restarts WHERE conversation=$1`, convB).Scan(&session, &finish, &done); err != nil {
		t.Fatalf("moved convert cycle missing on B: %v", err)
	}
	if session != "shop-renamed" || finish != PrepareConvert || done {
		t.Errorf("B cycle = (session=%q, finish=%q, done=%v), want (shop-renamed, %q, false)", session, finish, done, PrepareConvert)
	}
	var leftoverA int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM session_restarts WHERE conversation=$1`, convA).Scan(&leftoverA); err != nil {
		t.Fatal(err)
	}
	if leftoverA != 0 {
		t.Errorf("session_restarts left %d row(s) on A", leftoverA)
	}
	converts, err := s.ConvertTargets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := converts[convA]; ok {
		t.Errorf("session_converts still has row on A: %+v", converts[convA])
	}
	gotB, ok := converts[convB]
	if !ok {
		t.Fatalf("session_converts missing row on B: %+v", converts)
	}
	if gotB.TargetAgent != "codex" || !gotB.Anyway {
		t.Errorf("B session_converts = %+v, want target_agent=codex anyway=true", gotB)
	}

	// 2. Collision: if target already has a session_converts row, keep target's row,
	// drop source's row, and do not fail the move.
	if err := s.BeginConvert(t.Context(), convC, "shop", "codex", true, now); err != nil {
		t.Fatalf("BeginConvert(C): %v", err)
	}
	if err := s.BeginConvert(t.Context(), convD, "shop", "agy", false, now); err != nil {
		t.Fatalf("BeginConvert(D): %v", err)
	}
	if err := s.MoveConversation(t.Context(), hostID, convC, convD, "shop", SwitchReset, movedAt); err != nil {
		t.Fatalf("MoveConversation(C->D) on existing target convert failed: %v", err)
	}
	converts, err = s.ConvertTargets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := converts[convC]; ok {
		t.Errorf("source session_converts on C was not deleted: %+v", converts[convC])
	}
	gotD, ok := converts[convD]
	if !ok || gotD.TargetAgent != "agy" || gotD.Anyway {
		t.Errorf("existing target session_converts on D = (%+v, %v), want agy anyway=false", gotD, ok)
	}

	// 3. HealConversationSwitch: active convert cycle and session_converts row follow E -> F.
	if _, err := s.KeepLiving(t.Context(), hostID, "boot-heal", now, []LivingSession{
		{Conversation: convE, Session: "billing", ProjectID: 42, Project: "Lab", Contour: "personal", CWD: "/srv/lab", Transport: "stream"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginConvert(t.Context(), convE, "billing", "agy", true, now); err != nil {
		t.Fatalf("BeginConvert(E): %v", err)
	}
	switchedAt := now.Add(30 * time.Second)
	healed, err := s.HealConversationSwitch(t.Context(), hostID, convE, convF, "billing", switchedAt, movedAt)
	if err != nil || !healed {
		t.Fatalf("HealConversationSwitch(E->F) = (%v, %v), want (true, nil)", healed, err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT session, finish, done FROM session_restarts WHERE conversation=$1`, convF).Scan(&session, &finish, &done); err != nil {
		t.Fatalf("healed convert cycle missing on F: %v", err)
	}
	if session != "billing" || finish != PrepareConvert || done {
		t.Errorf("F cycle = (session=%q, finish=%q, done=%v), want (billing, %q, false)", session, finish, done, PrepareConvert)
	}
	var leftoverE int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM session_restarts WHERE conversation=$1`, convE).Scan(&leftoverE); err != nil {
		t.Fatal(err)
	}
	if leftoverE != 0 {
		t.Errorf("session_restarts left %d row(s) on E after heal", leftoverE)
	}
	converts, err = s.ConvertTargets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := converts[convE]; ok {
		t.Errorf("session_converts still has row on E after heal: %+v", converts[convE])
	}
	gotF, ok := converts[convF]
	if !ok {
		t.Fatalf("session_converts missing row on F after heal: %+v", converts)
	}
	if gotF.TargetAgent != "agy" || !gotF.Anyway {
		t.Errorf("F session_converts = %+v, want target_agent=agy anyway=true", gotF)
	}
}

func TestMoveActsAndHealTransferOpenRequestsChainsAndClaimsPG(t *testing.T) {
	s := requestStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	hostID, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	const (
		convFrom   = "10101010-1111-4111-8111-111111111111"
		convTo     = "20202020-2222-4222-8222-222222222222"
		convHealed = "30303030-3333-4333-8333-333333333333"
		convPeer   = "40404040-4444-4444-8444-444444444444"
	)
	allConvs := []string{convFrom, convTo, convHealed, convPeer}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM session_switches WHERE host_id = $1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM session_living WHERE host_id = $1`, hostID)
		_, _ = pool.Exec(ctx, `DELETE FROM acts WHERE conversation = ANY($1) OR peer_conversation = ANY($1)`, allConvs)
	})

	now := time.Now().UTC().Truncate(time.Microsecond)
	const (
		openChainID   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb1"
		failedChainID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb2"
		noticeChainID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb3"
		closedChainID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb4"
		openSecretID  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb5"
		doneSecretID  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb6"
		openCallID    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb7"
		openAskID     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb8"
		ownClaimID    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb9"
		peerClaimID   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbb10"
		doneClaimID   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbb11"
	)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, step, outputs, notice, created_at, closed_at)
		VALUES ($1, $9, 'lead', 'do',     'open',     'Open chain',   '{"steps":[{"who":"you","text":"A"}]}', 1, '[null]',               NULL,                                      $10, NULL),
		       ($2, $9, 'lead', 'do',     'failed',   'Failed chain', '{"steps":[{"who":"you","text":"B"}]}', 1, '[{"state":"failed"}]', NULL,                                      $10, NULL),
		       ($3, $9, 'lead', 'do',     'answered', 'Notice chain', '{"steps":[{"who":"you","text":"C"}]}', 1, '[{"state":"done"}]',   '{"id":"n2","text":"The chain is done."}', $10, $10),
		       ($4, $9, 'lead', 'do',     'answered', 'Closed chain', '{"steps":[{"who":"you","text":"D"}]}', 1, '[{"state":"done"}]',   NULL,                                      $10, $10),
		       ($5, $9, 'lead', 'secret', 'open',     'Need secret',  '{"name":"deploy.key"}',                NULL, NULL,               NULL,                                      $10, NULL),
		       ($6, $9, 'lead', 'secret', 'answered', 'Old secret',   '{"name":"old.key"}',                   NULL, NULL,               NULL,                                      $10, $10),
		       ($7, $9, 'lead', 'call',   'open',     'Called you',   '{}',                                   NULL, NULL,               NULL,                                      $10, NULL),
		       ($8, $9, 'lead', 'ask',    'open',     'Old ask',      '{}',                                   NULL, NULL,               NULL,                                      $10, NULL)`,
		openChainID, failedChainID, noticeChainID, closedChainID, openSecretID, doneSecretID, openCallID, openAskID, convFrom, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, peer, peer_conversation, created_at, closed_at)
		VALUES ($1, $4, 'lead', 'claim', 'open',     'Own open',  '{}', 'peer', $5, $6, NULL),
		       ($2, $5, 'peer', 'claim', 'open',     'Peer open', '{}', 'lead', $4, $6, NULL),
		       ($3, $4, 'lead', 'claim', 'answered', 'Own done',  '{}', 'peer', $5, $6, $6)`,
		ownClaimID, peerClaimID, doneClaimID, convFrom, convPeer, now); err != nil {
		t.Fatal(err)
	}

	// 1. MoveActs (convert path with session rename).
	convertedAt := now.Add(10 * time.Second)
	if err := s.MoveActs(t.Context(), hostID, convFrom, convTo, "codex-beef0001", SwitchConvert, convertedAt); err != nil {
		t.Fatalf("MoveActs: %v", err)
	}
	for label, id := range map[string]string{
		"open chain":   openChainID,
		"failed chain": failedChainID,
		"notice chain": noticeChainID,
		"open secret":  openSecretID,
		"open call":    openCallID,
		"own claim":    ownClaimID,
	} {
		var conv, sess string
		if err := pool.QueryRow(t.Context(), `SELECT conversation, session FROM acts WHERE id=$1`, id).Scan(&conv, &sess); err != nil {
			t.Fatal(err)
		}
		if conv != convTo || sess != "codex-beef0001" {
			t.Errorf("after MoveActs, %s = (%q, %q), want (%q, codex-beef0001)", label, conv, sess, convTo)
		}
	}
	var peer, peerConv string
	if err := pool.QueryRow(t.Context(), `SELECT peer, peer_conversation FROM acts WHERE id=$1`, peerClaimID).Scan(&peer, &peerConv); err != nil {
		t.Fatal(err)
	}
	if peer != "codex-beef0001" || peerConv != convTo {
		t.Errorf("after MoveActs, peer claim = (%q, %q), want (codex-beef0001, %q)", peer, peerConv, convTo)
	}
	for label, id := range map[string]string{"closed chain": closedChainID, "done secret": doneSecretID, "done claim": doneClaimID} {
		var conv string
		if err := pool.QueryRow(t.Context(), `SELECT conversation FROM acts WHERE id=$1`, id).Scan(&conv); err != nil {
			t.Fatal(err)
		}
		if conv != convFrom {
			t.Errorf("after MoveActs, %s moved to %q, want %q", label, conv, convFrom)
		}
	}
	var askConv, askState, askBy string
	if err := pool.QueryRow(t.Context(), `SELECT conversation, state, answered_by FROM acts WHERE id=$1`, openAskID).Scan(&askConv, &askState, &askBy); err != nil {
		t.Fatal(err)
	}
	if askConv != convFrom || askState != "withdrawn" || askBy != "convert" {
		t.Errorf("after MoveActs, ask = (%q, %q, %q), want (%q, withdrawn, convert)", askConv, askState, askBy, convFrom)
	}

	// 2. HealConversationSwitch transfers those same live acts onward to convHealed.
	if _, err := s.KeepLiving(t.Context(), hostID, "boot-heal-acts", convertedAt, []LivingSession{
		{Conversation: convTo, Session: "codex-beef0001", ProjectID: 42, Project: "Lab", Contour: "personal", CWD: "/srv/lab", Transport: "stream"},
	}); err != nil {
		t.Fatal(err)
	}
	healedAt := convertedAt.Add(10 * time.Second)
	healed, err := s.HealConversationSwitch(t.Context(), hostID, convTo, convHealed, "lead-healed", healedAt, healedAt.Add(time.Second))
	if err != nil || !healed {
		t.Fatalf("HealConversationSwitch = (%v, %v), want (true, nil)", healed, err)
	}
	for label, id := range map[string]string{
		"open chain":   openChainID,
		"failed chain": failedChainID,
		"notice chain": noticeChainID,
		"open secret":  openSecretID,
		"open call":    openCallID,
		"own claim":    ownClaimID,
	} {
		var conv, sess string
		if err := pool.QueryRow(t.Context(), `SELECT conversation, session FROM acts WHERE id=$1`, id).Scan(&conv, &sess); err != nil {
			t.Fatal(err)
		}
		if conv != convHealed || sess != "lead-healed" {
			t.Errorf("after heal, %s = (%q, %q), want (%q, lead-healed)", label, conv, sess, convHealed)
		}
	}
	if err := pool.QueryRow(t.Context(), `SELECT peer, peer_conversation FROM acts WHERE id=$1`, peerClaimID).Scan(&peer, &peerConv); err != nil {
		t.Fatal(err)
	}
	if peer != "lead-healed" || peerConv != convHealed {
		t.Errorf("after heal, peer claim = (%q, %q), want (lead-healed, %q)", peer, peerConv, convHealed)
	}
}

// Every handover leaves its pair with what made it, and the conversation
// before another is read from the pair.
func TestPreviousConversationIsReadFromItsHandoverPG(t *testing.T) {
	s := requestStore(t)
	hostID, err := s.HostID(t.Context(), t.Name())
	if err != nil {
		t.Fatal(err)
	}
	otherHost, err := s.HostID(t.Context(), t.Name()+"-other")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	want := func(host int, conversation, from, reason string, at time.Time) {
		t.Helper()
		got, err := s.Previous(t.Context(), host, conversation)
		if err != nil {
			t.Fatal(err)
		}
		if from == "" {
			if got != nil {
				t.Errorf("before %s stands %+v, want nothing", conversation, got)
			}
			return
		}
		if got == nil || got.Conversation != from || got.Reason != reason || !got.At.Equal(at) {
			t.Errorf("before %s stands %+v, want %s by %q at %v", conversation, got, from, reason, at)
		}
	}

	if err := s.MoveActs(t.Context(), hostID, "prev-a", "prev-b", "lab", SwitchRestart, now); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveActs(t.Context(), hostID, "prev-b", "prev-c", "lab", SwitchConvert, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveConversation(t.Context(), hostID, "prev-c", "prev-d", "lab", SwitchMove, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	want(hostID, "prev-b", "prev-a", SwitchRestart, now)
	want(hostID, "prev-c", "prev-b", SwitchConvert, now.Add(time.Minute))
	want(hostID, "prev-d", "prev-c", SwitchMove, now.Add(2*time.Minute))
	want(hostID, "prev-a", "", "", now)
	want(otherHost, "prev-b", "", "", now)

	// The census saw the switch before the reply of the reset came: the pair
	// healed without a reason takes the reason of the action, and keeps it when
	// the census comes round again.
	switched := now.Add(3 * time.Minute)
	if healed, err := s.HealConversationSwitch(t.Context(), hostID, "prev-d", "prev-e", "lab", switched, switched); err != nil || !healed {
		t.Fatalf("heal = (%v, %v), want (true, nil)", healed, err)
	}
	want(hostID, "prev-e", "prev-d", "", switched)
	if err := s.MoveConversation(t.Context(), hostID, "prev-d", "prev-e", "lab", SwitchReset, switched.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if healed, err := s.HealConversationSwitch(t.Context(), hostID, "prev-d", "prev-e", "lab", switched, switched.Add(5*time.Second)); err != nil || healed {
		t.Fatalf("heal of a pair already moved = (%v, %v), want (false, nil)", healed, err)
	}
	want(hostID, "prev-e", "prev-d", SwitchReset, switched)
}

// The migration finds the pairs of restarts made before they were recorded,
// and finds none where what followed a conversation is not known for its
// replacement.
func TestRestartsAlreadyDoneGetTheirPairPG(t *testing.T) {
	s := requestStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	for _, table := range []string{"session_switches", "session_restarts", "session_living"} {
		if _, err := tx.Exec(t.Context(), `CREATE TEMP TABLE `+table+` (LIKE `+table+` INCLUDING ALL) ON COMMIT DROP`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(t.Context(), `ALTER TABLE session_switches DROP COLUMN reason`); err != nil {
		t.Fatal(err)
	}

	day := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	hour := func(h float64) time.Time { return day.Add(time.Duration(h * float64(time.Hour))) }
	for _, row := range []struct {
		boot, conversation, session, cwd string
		seen                             float64
	}{
		// Two restarts in a row, the first conversation seen over two boots:
		// only where it was seen last says what followed it.
		{"one", "chain-1", "lab", "/srv/lab", 1},
		{"one", "chain-0", "lab", "/srv/lab", 2},
		{"two", "chain-1", "lab", "/srv/lab", 3},
		{"two", "chain-2", "lab", "/srv/lab", 5},
		{"two", "chain-3", "lab", "/srv/lab", 9},
		// The same name in another place, and another name in the same one.
		{"two", "chain-elsewhere", "lab", "/srv/other", 3.5},
		{"two", "chain-neighbour", "lab-2", "/srv/lab", 3.6},
		// Nobody restarted it: the next one is a start of its own.
		{"two", "plain-1", "plain", "/srv/plain", 3},
		{"two", "plain-2", "plain", "/srv/plain", 4},
		// Closed with its cycle open, and restarted no more.
		{"two", "closed-1", "closed", "/srv/closed", 3},
		{"two", "closed-2", "closed", "/srv/closed", 4},
		// Called off by the person.
		{"two", "off-1", "off", "/srv/off", 3},
		{"two", "off-2", "off", "/srv/off", 4},
		// Restarted, and resumed from the archive much later.
		{"two", "resumed-1", "resumed", "/srv/resumed", 8},
		{"two", "resumed-2", "resumed", "/srv/resumed", 9},
		// Wrapped up rather than restarted.
		{"two", "wrapped-1", "wrapped", "/srv/wrapped", 3},
		{"two", "wrapped-2", "wrapped", "/srv/wrapped", 4},
		// Its pair is known already.
		{"two", "known-1", "known", "/srv/known", 3},
		{"two", "known-2", "known", "/srv/known", 4},
	} {
		if _, err := tx.Exec(t.Context(), `
			INSERT INTO session_living (host_id, boot_id, conversation, session, cwd, agent, outside, seen_at)
			VALUES (1, $1, $2, $3, $4, 'claude', false, $5)`,
			row.boot, row.conversation, row.session, row.cwd, hour(row.seen)); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		conversation, finish string
		commanded            float64
		attempts             int
		off                  bool
	}{
		{"chain-1", PrepareRestart, 2.9, 1, false},
		{"chain-2", PrepareReset, 4.9, 2, false},
		{"closed-1", PrepareRestart, 2.9, 0, false},
		{"off-1", PrepareRestart, 2.9, 1, true},
		{"resumed-1", PrepareRestart, 2.9, 1, false},
		{"wrapped-1", PrepareFinalize, 2.9, 1, false},
		{"known-1", PrepareReset, 2.9, 1, false},
	} {
		if _, err := tx.Exec(t.Context(), `
			INSERT INTO session_restarts (conversation, session, commanded_at, done, finish, attempts, cancelled_at)
			VALUES ($1, '', $2, true, $3, $4, CASE WHEN $5 THEN $2::timestamptz END)`,
			row.conversation, hour(row.commanded), row.finish, row.attempts, row.off); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(t.Context(), `
		INSERT INTO session_switches (host_id, from_conversation, to_conversation, switched_at)
		VALUES (1, 'known-1', 'known-0', $1)`, hour(3)); err != nil {
		t.Fatal(err)
	}

	migration, err := migrations.FS.ReadFile("113_previous_conversation.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), string(migration)); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(t.Context(), `
		SELECT from_conversation || ' > ' || to_conversation || ' ' || reason FROM session_switches ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"chain-1 > chain-2 restart", "chain-2 > chain-3 reset", "known-1 > known-0 "}
	if !slices.Equal(got, want) {
		t.Errorf("the pairs are %q, want %q", got, want)
	}
}
