package store

import (
	"context"
	"testing"
	"time"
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
	if err := s.KeepLiving(t.Context(), hostID, "boot-1", now, []LivingSession{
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

	// Open acts on oldID across kinds:
	// - ask: dead question of the cleared context -> withdrawn by reset, stays on oldID
	// - do & secret: open requests of the person -> stay as they are on oldID
	// - call & claim (owner & peer): live session notifications/obligations -> move to newID
	const (
		actCallID      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1"
		actDoneID      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa2"
		actClaimPeerID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa3"
		actAskID       = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa4"
		actDoID        = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa5"
		actSecretID    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa6"
		actClaimOwnID  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa7"
	)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, created_at, closed_at)
		VALUES ($1, $6, 'lab', 'call',   'open',     'Need input', '{}', $7, NULL),
		       ($2, $6, 'lab', 'call',   'answered', 'Old done',   '{}', $7, $7),
		       ($3, $6, 'lab', 'ask',    'open',     'Which way?', '{}', $7, NULL),
		       ($4, $6, 'lab', 'do',     'open',     'Run deploy', '{}', $7, NULL),
		       ($5, $6, 'lab', 'secret', 'open',     'API token',  '{}', $7, NULL)`,
		actCallID, actDoneID, actAskID, actDoID, actSecretID, oldID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO acts (id, conversation, session, kind, state, title, body, peer, peer_conversation, created_at)
		VALUES ($1, $4, 'peer', 'claim', 'open', 'Check',      '{}', 'lab',  $3, $5),
		       ($2, $3, 'lab',  'claim', 'open', 'Verify fix', '{}', 'peer', $4, $5)`,
		actClaimPeerID, actClaimOwnID, oldID, peerID, now); err != nil {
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
	if err := s.MoveConversation(t.Context(), hostID, oldID, newID, "lab-renamed", movedAt); err != nil {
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
	// - do & secret: open requests of the person stay as they are on oldID
	// - call & claim (owner and peer): moved to newID
	// - done call: stayed on oldID
	var askConv, askState, askBy string
	var askClosed *time.Time
	if err := pool.QueryRow(t.Context(), `SELECT conversation, state, closed_at, answered_by FROM acts WHERE id=$1`, actAskID).Scan(&askConv, &askState, &askClosed, &askBy); err != nil {
		t.Fatal(err)
	}
	if askConv != oldID || askState != "withdrawn" || askClosed == nil || askBy != "reset" {
		t.Errorf("ask act = (conv=%q state=%q closed=%v by=%q), want (%q, withdrawn, non-nil, reset)", askConv, askState, askClosed, askBy, oldID)
	}
	for label, id := range map[string]string{"do": actDoID, "secret": actSecretID} {
		var conv, state string
		var closed *time.Time
		if err := pool.QueryRow(t.Context(), `SELECT conversation, state, closed_at FROM acts WHERE id=$1`, id).Scan(&conv, &state, &closed); err != nil {
			t.Fatal(err)
		}
		if conv != oldID || state != "open" || closed != nil {
			t.Errorf("%s act = (conv=%q state=%q closed=%v), want untouched open on %q", label, conv, state, closed, oldID)
		}
	}
	for label, id := range map[string]string{"call": actCallID, "own claim": actClaimOwnID} {
		var conv, sess string
		if err := pool.QueryRow(t.Context(), `SELECT conversation, session FROM acts WHERE id=$1`, id).Scan(&conv, &sess); err != nil {
			t.Fatal(err)
		}
		if conv != newID || sess != "lab-renamed" {
			t.Errorf("%s act = (%q, %q), want (%q, lab-renamed)", label, conv, sess, newID)
		}
	}
	var actDoneConv, claimPeer, claimPeerConv string
	if err := pool.QueryRow(t.Context(), `SELECT conversation FROM acts WHERE id=$1`, actDoneID).Scan(&actDoneConv); err != nil {
		t.Fatal(err)
	}
	if actDoneConv != oldID {
		t.Errorf("done act moved to %q", actDoneConv)
	}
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
	if err := s.MoveConversation(t.Context(), hostID, childID, childNewID, "child", movedAt); err != nil {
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
