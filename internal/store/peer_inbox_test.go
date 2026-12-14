package store

import (
	"testing"
	"time"
)

func TestPeerInboxEnqueueListAckAndIsolationPG(t *testing.T) {
	s, _ := profileStore(t)
	ctx := t.Context()

	empty, err := s.PeerInbox(ctx, "nobody", 50)
	if err != nil {
		t.Fatalf("PeerInbox(empty): %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("PeerInbox(empty) = %#v, want non-nil empty slice", empty)
	}

	due := time.Now().Add(15 * time.Minute).UTC().Truncate(time.Microsecond)
	id1, err := s.EnqueuePeerInbox(ctx, PeerInboxEntry{
		Peer:      "bot",
		From:      "worker",
		Contour:   "work",
		Project:   "app",
		Subject:   "Need review",
		Text:      "Check this claim",
		Claim:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Expects:   "done",
		Due:       &due,
		MessageID: "dedup-1",
	})
	if err != nil || id1 == 0 {
		t.Fatalf("EnqueuePeerInbox #1 = (%d, %v)", id1, err)
	}

	// Same message ID for the same peer is idempotent and yields id 0.
	dupID, err := s.EnqueuePeerInbox(ctx, PeerInboxEntry{
		Peer:      "bot",
		From:      "worker",
		Text:      "Duplicate reminder",
		MessageID: "dedup-1",
	})
	if err != nil || dupID != 0 {
		t.Fatalf("EnqueuePeerInbox duplicate = (%d, %v), want (0, nil)", dupID, err)
	}

	id2, err := s.EnqueuePeerInbox(ctx, PeerInboxEntry{
		Peer:    "bot",
		From:    "lead",
		Text:    "Plain follow-up",
		Re:      "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Outcome: "done",
	})
	if err != nil || id2 <= id1 {
		t.Fatalf("EnqueuePeerInbox #2 = (%d, %v), want > %d", id2, err, id1)
	}

	otherID, err := s.EnqueuePeerInbox(ctx, PeerInboxEntry{
		Peer:      "other",
		From:      "worker",
		Text:      "Different peer, same message id is allowed",
		MessageID: "dedup-1",
	})
	if err != nil || otherID == 0 {
		t.Fatalf("EnqueuePeerInbox(other) = (%d, %v)", otherID, err)
	}

	msgs, err := s.PeerInbox(ctx, "bot", 10)
	if err != nil {
		t.Fatalf("PeerInbox(bot): %v", err)
	}
	if len(msgs) != 2 || msgs[0].ID != id1 || msgs[1].ID != id2 {
		t.Fatalf("PeerInbox(bot) IDs = %#v, want [%d, %d]", msgs, id1, id2)
	}
	if msgs[0].Contour != "work" || msgs[0].Project != "app" || msgs[0].Subject != "Need review" ||
		msgs[0].Claim != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || msgs[0].Expects != "done" ||
		msgs[0].Due == nil || !msgs[0].Due.Equal(due) {
		t.Fatalf("first message fields mismatch: %#v", msgs[0])
	}
	if msgs[1].Re != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" || msgs[1].Outcome != "done" || msgs[1].Due != nil {
		t.Fatalf("second message fields mismatch: %#v", msgs[1])
	}

	// Acking another peer's message ID as "bot" removes nothing.
	deleted, err := s.AckPeerInbox(ctx, "bot", []int64{otherID})
	if err != nil || deleted != 0 {
		t.Fatalf("AckPeerInbox(cross-peer) = (%d, %v), want (0, nil)", deleted, err)
	}
	otherMsgs, err := s.PeerInbox(ctx, "other", 10)
	if err != nil || len(otherMsgs) != 1 {
		t.Fatalf("PeerInbox(other) after cross-peer ack = (%#v, %v)", otherMsgs, err)
	}

	// Partial ack deletes only id1 and leaves id2 for subsequent reads.
	deleted, err = s.AckPeerInbox(ctx, "bot", []int64{id1})
	if err != nil || deleted != 1 {
		t.Fatalf("AckPeerInbox(id1) = (%d, %v), want (1, nil)", deleted, err)
	}
	remaining, err := s.PeerInbox(ctx, "bot", 10)
	if err != nil {
		t.Fatalf("PeerInbox(remaining): %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != id2 {
		t.Fatalf("remaining messages = %#v, want [%d]", remaining, id2)
	}
}
