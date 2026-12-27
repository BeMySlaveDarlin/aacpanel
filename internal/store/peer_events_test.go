package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"aacpanel/internal/testdb"
)

func TestPeerEventsOutboxLifecyclePG(t *testing.T) {
	dsn := testdb.DSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	s, err := New(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Open(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM peer_events; DELETE FROM peer_keys;`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM peer_events; DELETE FROM peer_keys;`)
	})

	raw, _ := json.Marshal(PeerEventMessage{
		Title: "Question", Body: "Pick one", Tag: "ask:s1:1", Kind: "ask", Severity: "critical",
	})

	// Without an active peer key nothing is recorded.
	if _, inserted, err := s.RecordPeerEvent(ctx, raw); err != nil || inserted {
		t.Fatalf("without key: inserted=%v err=%v", inserted, err)
	}

	sum := sha256.Sum256([]byte("peer-events-test-key"))
	key, err := s.CreatePeerKey(ctx, "main", PeerScopeConversations, sum[:])
	if err != nil {
		t.Fatal(err)
	}

	// Insert one stale (>24h) row and verify the next insert prunes it.
	var staleID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO peer_events (at, message) VALUES (now() - interval '25 hours', $1::jsonb) RETURNING id`, raw).Scan(&staleID); err != nil {
		t.Fatal(err)
	}

	firstID, inserted, err := s.RecordPeerEvent(ctx, raw)
	if err != nil || !inserted || firstID <= staleID {
		t.Fatalf("first insert: id=%d inserted=%v err=%v", firstID, inserted, err)
	}
	var staleLeft int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM peer_events WHERE id = $1`, staleID).Scan(&staleLeft); err != nil {
		t.Fatal(err)
	}
	if staleLeft != 0 {
		t.Fatalf("expected stale event pruned on insert, found %d", staleLeft)
	}

	// Insert 105 more events and confirm batch cap is 100.
	for i := range 105 {
		msg, _ := json.Marshal(PeerEventMessage{
			Title: fmt.Sprintf("ev-%d", i), Body: "b", Tag: fmt.Sprintf("done:s:%d", i), Kind: "done", Severity: "info",
		})
		if _, ok, err := s.RecordPeerEvent(ctx, msg); err != nil || !ok {
			t.Fatalf("insert %d failed: ok=%v err=%v", i, ok, err)
		}
	}
	head, err := s.PeerEventsHead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotHead, rows, err := s.ListPeerEventsAfter(ctx, firstID-1, 100)
	if err != nil {
		t.Fatal(err)
	}
	if gotHead != head || len(rows) != 100 || rows[0].ID != firstID {
		t.Fatalf("batch read wrong: head=%d/%d len=%d first=%d", gotHead, head, len(rows), rows[0].ID)
	}
	// after == head and after > head return head with empty slice.
	if h, r, err := s.ListPeerEventsAfter(ctx, head, 100); err != nil || h != head || len(r) != 0 {
		t.Fatalf("after==head wrong: h=%d len=%d err=%v", h, len(r), err)
	}
	if h, r, err := s.ListPeerEventsAfter(ctx, head+500, 100); err != nil || h != head || len(r) != 0 {
		t.Fatalf("after>head wrong: h=%d len=%d err=%v", h, len(r), err)
	}

	// Revoking the sole key stops further recording.
	if err := s.RevokePeerKey(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, inserted, err := s.RecordPeerEvent(ctx, raw); err != nil || inserted {
		t.Fatalf("after revoke: inserted=%v err=%v", inserted, err)
	}
}
