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

func TestPeerContactsPersistAcrossAckAndExpirePG(t *testing.T) {
	s, _ := profileStore(t)
	ctx := t.Context()
	peers := []string{"contact-bot", "contact-other"}
	t.Cleanup(func() {
		pool, _ := s.Pool()
		if pool != nil {
			_, _ = pool.Exec(ctx, `DELETE FROM peer_inbox WHERE peer = ANY($1)`, peers)
			_, _ = pool.Exec(ctx, `DELETE FROM peer_contacts WHERE peer = ANY($1)`, peers)
		}
	})

	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	msgID, err := s.EnqueuePeerInbox(ctx, PeerInboxEntry{
		Peer:          "contact-bot",
		From:          "workbot",
		Text:          "First contact",
		RecordContact: true,
		ContactAt:     t0,
	})
	if err != nil || msgID == 0 {
		t.Fatalf("EnqueuePeerInbox(workbot) = (%d, %v)", msgID, err)
	}
	panelID, err := s.EnqueuePeerInbox(ctx, PeerInboxEntry{
		Peer:          "contact-bot",
		From:          "panel",
		Text:          "Overdue reminder",
		MessageID:     "claim-1-rung-1",
		RecordContact: false,
	})
	if err != nil || panelID == 0 {
		t.Fatalf("EnqueuePeerInbox(panel) = (%d, %v)", panelID, err)
	}

	deleted, err := s.AckPeerInbox(ctx, "contact-bot", []int64{msgID, panelID})
	if err != nil || deleted != 2 {
		t.Fatalf("AckPeerInbox = (%d, %v), want 2", deleted, err)
	}
	inbox, err := s.PeerInbox(ctx, "contact-bot", 10)
	if err != nil || len(inbox) != 0 {
		t.Fatalf("PeerInbox after ack = (%#v, %v), want empty", inbox, err)
	}

	contacts, err := s.PeerContacts(ctx, "contact-bot", t0.Add(-time.Second))
	if err != nil {
		t.Fatalf("PeerContacts(active): %v", err)
	}
	if !contacts["workbot"] || contacts["panel"] || len(contacts) != 1 {
		t.Fatalf("PeerContacts(active) = %#v, want only workbot", contacts)
	}

	otherContacts, err := s.PeerContacts(ctx, "contact-other", t0.Add(-time.Second))
	if err != nil || len(otherContacts) != 0 {
		t.Fatalf("PeerContacts(other) = (%#v, %v), want empty", otherContacts, err)
	}

	for _, cutoff := range []time.Time{t0, t0.Add(time.Second)} {
		expired, err := s.PeerContacts(ctx, "contact-bot", cutoff)
		if err != nil {
			t.Fatalf("PeerContacts(cutoff=%v): %v", cutoff, err)
		}
		if len(expired) != 0 {
			t.Fatalf("PeerContacts(cutoff=%v) = %#v, want empty", cutoff, expired)
		}
	}

	// Refresh to t0+10d, then verify an older ContactAt does not move it backwards.
	newer := t0.Add(10 * 24 * time.Hour)
	if id, err := s.EnqueuePeerInbox(ctx, PeerInboxEntry{
		Peer:          "contact-bot",
		From:          "workbot",
		Text:          "Newer contact",
		RecordContact: true,
		ContactAt:     newer,
	}); err != nil || id == 0 {
		t.Fatalf("EnqueuePeerInbox(newer) = (%d, %v)", id, err)
	}
	if id, err := s.EnqueuePeerInbox(ctx, PeerInboxEntry{
		Peer:          "contact-bot",
		From:          "workbot",
		Text:          "Out-of-order contact",
		RecordContact: true,
		ContactAt:     t0,
	}); err != nil || id == 0 {
		t.Fatalf("EnqueuePeerInbox(older) = (%d, %v)", id, err)
	}
	refreshed, err := s.PeerContacts(ctx, "contact-bot", t0.Add(5*24*time.Hour))
	if err != nil || !refreshed["workbot"] {
		t.Fatalf("PeerContacts(refreshed) = (%#v, %v), want workbot", refreshed, err)
	}
}
