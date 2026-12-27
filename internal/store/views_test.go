package store

import (
	"context"
	"testing"
	"time"
)

func TestSessionViewGoesStalePG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}

	var device int64
	err = pool.QueryRow(ctx, `
		INSERT INTO devices (name, credential_id, public_key)
		VALUES ('view probe', $1, $2) RETURNING id`,
		[]byte("cred-view"), []byte("key-view")).Scan(&device)
	if err != nil {
		t.Fatalf("the device for the probe: %v", err)
	}
	defer pool.Exec(ctx, `DELETE FROM devices WHERE id = $1`, device)

	views := s.SessionViews()
	if err := views.Mark(ctx, device, "aacpanel"); err != nil {
		t.Fatalf("the mark: %v", err)
	}

	if got := watchers(t, ctx, views, "aacpanel"); len(got) != 1 || got[0] != device {
		t.Fatalf("the fresh mark is not visible: %v", got)
	}
	if got := watchers(t, ctx, views, "refactor"); len(got) != 0 {
		t.Fatalf("a mark about one session answered for another: %v", got)
	}

	if _, err := pool.Exec(ctx,
		`UPDATE session_views SET seen_at = now() - interval '5 minutes' WHERE device_id = $1`, device); err != nil {
		t.Fatalf("ageing the mark: %v", err)
	}
	if got := watchers(t, ctx, views, "aacpanel"); len(got) != 0 {
		t.Fatalf("a stale mark still silences the notifications: %v", got)
	}

	if err := views.Mark(ctx, device, "aacpanel"); err != nil {
		t.Fatalf("the repeated mark: %v", err)
	}
	if got := watchers(t, ctx, views, "aacpanel"); len(got) != 1 {
		t.Fatalf("%d marks after the repeat, wanted one: %v", len(got), got)
	}

	if err := views.Forget(ctx, device); err != nil {
		t.Fatalf("removing the mark: %v", err)
	}
	if got := watchers(t, ctx, views, "aacpanel"); len(got) != 0 {
		t.Fatalf("the removed mark is still there: %v", got)
	}
}

func TestSessionViewLeavesWithTheDevicePG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}

	var device int64
	err = pool.QueryRow(ctx, `
		INSERT INTO devices (name, credential_id, public_key)
		VALUES ('revocation probe', $1, $2) RETURNING id`,
		[]byte("cred-gone"), []byte("key-gone")).Scan(&device)
	if err != nil {
		t.Fatalf("the device for the probe: %v", err)
	}

	views := s.SessionViews()
	if err := views.Mark(ctx, device, "aacpanel"); err != nil {
		t.Fatalf("the mark: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM devices WHERE id = $1`, device); err != nil {
		t.Fatalf("deleting the device: %v", err)
	}
	if got := watchers(t, ctx, views, "aacpanel"); len(got) != 0 {
		t.Fatalf("the mark outlived the device: %v", got)
	}
}

func watchers(t *testing.T, ctx context.Context, views *SessionViews, session string) []int64 {
	t.Helper()
	got, err := views.Watching(ctx, session, time.Minute)
	if err != nil {
		t.Fatalf("who is watching %q: %v", session, err)
	}
	return got
}

func TestPeerSessionViewLifecyclePG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}

	hash := make([]byte, 32)
	hash[0] = 0x51
	key, err := s.CreatePeerKey(ctx, "view probe", PeerScopeConversations, hash)
	if err != nil {
		t.Fatalf("creating peer key: %v", err)
	}
	defer pool.Exec(context.Background(), `DELETE FROM peer_keys WHERE id = $1`, key.ID)

	views := s.SessionViews()
	if err := views.MarkPeer(ctx, key.ID, "alpha"); err != nil {
		t.Fatalf("marking peer view: %v", err)
	}
	if got := watchers(t, ctx, views, "alpha"); len(got) != 0 {
		t.Fatalf("peer view leaked into device Watching list: %v", got)
	}
	peerSeen, err := views.WatchingPeer(ctx, "alpha", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(peerSeen) != 1 || peerSeen[0] != key.ID {
		t.Fatalf("WatchingPeer returned %v, want [%d]", peerSeen, key.ID)
	}
	any, err := views.AnyWatching(ctx, "alpha", time.Minute)
	if err != nil || !any {
		t.Fatalf("AnyWatching returned %v (%v), want true", any, err)
	}
	other, err := views.AnyWatching(ctx, "beta", time.Minute)
	if err != nil || other {
		t.Fatalf("AnyWatching(beta) returned %v (%v), want false", other, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE peer_session_views SET seen_at = now() - interval '5 minutes' WHERE key_id = $1`, key.ID); err != nil {
		t.Fatalf("ageing peer view: %v", err)
	}
	if any, err := views.AnyWatching(ctx, "alpha", time.Minute); err != nil || any {
		t.Fatalf("stale peer view stayed visible: %v (%v)", any, err)
	}

	if err := views.MarkPeer(ctx, key.ID, "alpha"); err != nil {
		t.Fatalf("re-marking peer view: %v", err)
	}
	if err := views.ForgetPeer(ctx, key.ID); err != nil {
		t.Fatalf("forgetting peer view: %v", err)
	}
	if peerSeen, err := views.WatchingPeer(ctx, "alpha", time.Minute); err != nil || len(peerSeen) != 0 {
		t.Fatalf("forgotten peer view stayed visible: %v (%v)", peerSeen, err)
	}

	if err := views.MarkPeer(ctx, key.ID, "alpha"); err != nil {
		t.Fatalf("marking peer view before revoke: %v", err)
	}
	if err := s.RevokePeerKey(ctx, key.ID); err != nil {
		t.Fatalf("revoking peer key: %v", err)
	}
	if any, err := views.AnyWatching(ctx, "alpha", time.Minute); err != nil || any {
		t.Fatalf("revoked peer key view stayed active: %v (%v)", any, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM peer_keys WHERE id = $1`, key.ID); err != nil {
		t.Fatalf("deleting peer key: %v", err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM peer_session_views WHERE key_id = $1`, key.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("peer_session_views row outlived peer_keys delete: count=%d err=%v", left, err)
	}
}
