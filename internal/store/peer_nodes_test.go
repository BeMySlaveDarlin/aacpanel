package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/notify"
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
	if offline.Status != PeerNodeOffline || offline.LastError != "dial timeout" || offline.LastSeen == nil || !offline.LastSeen.Equal(seenBefore) || offline.OfflineSince == nil {
		t.Fatalf("SetPeerNodeState(offline) unexpected result: %+v", offline)
	}
	sinceFirst := *offline.OfflineSince
	time.Sleep(5 * time.Millisecond)
	revoked, err := s.SetPeerNodeState(ctx, created.ID, PeerNodeRevoked, "rejected")
	if err != nil {
		t.Fatal(err)
	}
	if revoked.Status != PeerNodeRevoked || revoked.LastSeen == nil || !revoked.LastSeen.Equal(seenBefore) || revoked.OfflineSince == nil || !revoked.OfflineSince.Equal(sinceFirst) {
		t.Fatalf("SetPeerNodeState(revoked) unexpected result: %+v", revoked)
	}
	if claimed, err := s.ClaimPeerNodeOfflineTold(ctx, created.ID); err != nil || !claimed {
		t.Fatalf("first ClaimPeerNodeOfflineTold = (%v, %v)", claimed, err)
	}
	if claimed, err := s.ClaimPeerNodeOfflineTold(ctx, created.ID); err != nil || claimed {
		t.Fatalf("second ClaimPeerNodeOfflineTold = (%v, %v)", claimed, err)
	}

	time.Sleep(5 * time.Millisecond)
	online, wasTold, err := s.MarkPeerNodeOnline(ctx, created.ID, 1, PeerScopeConversations, "1.2.4", PeerNodeCapabilities{Actions: []string{"session.send", "session.stop"}})
	if err != nil {
		t.Fatal(err)
	}
	if !wasTold || online.OfflineSince != nil || online.OfflineTold || online.Status != PeerNodeOnline || online.LastError != "" || online.Build != "1.2.4" || !online.LastSeen.After(seenBefore) {
		t.Fatalf("MarkPeerNodeOnline unexpected result: wasTold=%v node=%+v", wasTold, online)
	}

	// Cursor survives rename and resets only when the address changes.
	if err := s.SetPeerNodeEventCursor(ctx, created.ID, 42); err != nil {
		t.Fatal(err)
	}
	online.Name = "eu-renamed"
	renamed, err := s.UpdatePeerNode(ctx, online)
	if err != nil || renamed.EventCursor == nil || *renamed.EventCursor != 42 {
		t.Fatalf("rename dropped event_cursor: %+v (%v)", renamed.EventCursor, err)
	}
	renamed.Address = "https://eu-new.example.com"
	moved, err := s.UpdatePeerNode(ctx, renamed)
	if err != nil || moved.EventCursor != nil {
		t.Fatalf("address change kept event_cursor: %+v (%v)", moved.EventCursor, err)
	}

	// Deleting the node purges its prefixed keys from shared and device push prefs.
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	prefix := strconv.FormatInt(created.ID, 10) + "~"
	otherPrefix := strconv.FormatInt(created.ID+99, 10) + "~"
	var devID int64
	if err := pool.QueryRow(ctx, `INSERT INTO devices (name, credential_id, public_key) VALUES ($1, $2, $3) RETURNING id`,
		"purge-dev", []byte(fmt.Sprintf("cred-purge-%d", time.Now().UnixNano())), []byte("pk")).Scan(&devID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM devices WHERE id = $1`, devID) })
	var hadBase bool
	var prevBase json.RawMessage
	if err := pool.QueryRow(ctx, `SELECT prefs FROM push_prefs WHERE id = 1`).Scan(&prevBase); err == nil {
		hadBase = true
	}
	t.Cleanup(func() {
		bg := context.Background()
		if hadBase {
			_, _ = pool.Exec(bg, `INSERT INTO push_prefs (id, prefs, updated_at) VALUES (1, $1, now()) ON CONFLICT (id) DO UPDATE SET prefs = EXCLUDED.prefs`, prevBase)
		} else {
			_, _ = pool.Exec(bg, `DELETE FROM push_prefs WHERE id = 1`)
		}
	})
	seed, _ := json.Marshal(notify.Prefs{
		Sessions: []string{prefix + "contour:1", otherPrefix + "contour:1", "contour:1"},
		Limits:   []string{prefix + "contour:1", "contour:1"},
		Stacks:   []string{prefix + "shop", "shop"},
		Services: []string{prefix + "nightly-backup", "nightly-backup"},
	})
	if err := s.SavePushPrefs(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDevicePushPrefs(ctx, devID, seed); err != nil {
		t.Fatal(err)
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
	for label, rawPrefs := range map[string]func() (json.RawMessage, error){
		"shared": func() (json.RawMessage, error) { return s.PushPrefs(ctx) },
		"device": func() (json.RawMessage, error) { return s.DevicePushPrefs(ctx, devID) },
	} {
		data, err := rawPrefs()
		if err != nil {
			t.Fatal(err)
		}
		var got notify.Prefs
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Sessions, []string{otherPrefix + "contour:1", "contour:1"}) ||
			!reflect.DeepEqual(got.Limits, []string{"contour:1"}) ||
			!reflect.DeepEqual(got.Stacks, []string{"shop"}) ||
			!reflect.DeepEqual(got.Services, []string{"nightly-backup"}) {
			t.Errorf("%s prefs after delete = %+v", label, got)
		}
	}
}
