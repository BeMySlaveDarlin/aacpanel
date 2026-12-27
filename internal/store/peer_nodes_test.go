package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/testdb"
)

func TestPeerNodesCRUDAndConflictsPG(t *testing.T) {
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

	const secretKey = "super-secret-peer-node-key"
	const panelA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const panelB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

	created, err := s.CreatePeerNode(ctx, PeerNode{
		Name:     "eu-node",
		Address:  "https://eu.example.com",
		Key:      secretKey,
		PanelID:  panelA,
		Protocol: 1,
		Scope:    PeerScopeConversations,
		Build:    "1.2.3",
		Capabilities: PeerNodeCapabilities{
			Actions: []string{"session.send"},
			Routes:  []string{"GET /peer/v1/host"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !created.HasKey || created.Status != PeerNodeOnline || created.LastSeen == nil {
		t.Fatalf("unexpected created node: %+v", created)
	}
	raw, err := json.Marshal(created)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secretKey) || !strings.Contains(string(raw), `"hasKey":true`) {
		t.Fatalf("JSON must omit key and include hasKey:true, got %s", raw)
	}

	if _, err := s.CreatePeerNode(ctx, PeerNode{
		Name: "dup-panel", Address: "https://eu2.example.com", Key: "k2", PanelID: panelA, Protocol: 1,
	}); !errors.Is(err, ErrPeerNodeConflict) {
		t.Fatalf("duplicate panel_id expected ErrPeerNodeConflict, got %v", err)
	}
	if _, err := s.CreatePeerNode(ctx, PeerNode{
		Name: "dup-addr", Address: "https://eu.example.com", Key: "k2", PanelID: panelB, Protocol: 1,
	}); !errors.Is(err, ErrPeerNodeConflict) {
		t.Fatalf("duplicate address expected ErrPeerNodeConflict, got %v", err)
	}

	found, ok, err := s.PeerNodeByPanelID(ctx, panelA)
	if err != nil || !ok || found.ID != created.ID {
		t.Fatalf("PeerNodeByPanelID failed: ok=%v id=%d err=%v", ok, found.ID, err)
	}

	seenBefore := *created.LastSeen
	offline, err := s.SetPeerNodeState(ctx, created.ID, PeerNodeOffline, "dial timeout")
	if err != nil {
		t.Fatal(err)
	}
	if offline.Status != PeerNodeOffline || offline.LastError != "dial timeout" || offline.LastSeen == nil || !offline.LastSeen.Equal(seenBefore) {
		t.Fatalf("SetPeerNodeState(offline) unexpected result: %+v", offline)
	}
	revoked, err := s.SetPeerNodeState(ctx, created.ID, PeerNodeRevoked, "rejected")
	if err != nil {
		t.Fatal(err)
	}
	if revoked.Status != PeerNodeRevoked || revoked.LastSeen == nil || !revoked.LastSeen.Equal(seenBefore) {
		t.Fatalf("SetPeerNodeState(revoked) unexpected result: %+v", revoked)
	}

	time.Sleep(5 * time.Millisecond)
	online, err := s.UpdatePeerNodeOnline(ctx, created.ID, 1, PeerScopeConversations, "1.2.4", PeerNodeCapabilities{Actions: []string{"session.send", "session.stop"}})
	if err != nil {
		t.Fatal(err)
	}
	if online.Status != PeerNodeOnline || online.LastError != "" || online.Build != "1.2.4" || !online.LastSeen.After(seenBefore) {
		t.Fatalf("UpdatePeerNodeOnline unexpected result: %+v", online)
	}

	list, err := s.ListPeerNodes(ctx)
	if err != nil || len(list) != 1 || !list[0].HasKey {
		t.Fatalf("ListPeerNodes unexpected result: len=%d err=%v", len(list), err)
	}
	if err := s.DeletePeerNode(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePeerNode(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete expected ErrNotFound, got %v", err)
	}
}
