package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"aacpanel/internal/testdb"
)

func TestPeerPanelIdentityAndAppRolePG(t *testing.T) {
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
	id1, err := s.PanelID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(id1) != 36 {
		t.Fatalf("expected UUID panel_id, got %q", id1)
	}

	s2, err := New(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.Open(ctx); err != nil {
		t.Fatal(err)
	}
	id2, err := s2.PanelID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id1 != id2 {
		t.Fatalf("panel_id changed across reopen: %q vs %q", id1, id2)
	}

	owner, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	password := ensureAppRole(t, ctx, owner)
	app, err := pgx.Connect(ctx, appDSN(t, dsn, password))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(ctx)

	var got string
	if err := app.QueryRow(ctx, `SELECT panel_id::text FROM panel_identity WHERE id = 1`).Scan(&got); err != nil {
		t.Fatalf("monitor_app must read panel_identity: %v", err)
	}
	if got != id1 {
		t.Fatalf("monitor_app read %q, want %q", got, id1)
	}
	for _, sql := range []string{
		`UPDATE panel_identity SET panel_id = gen_random_uuid() WHERE id = 1`,
		`DELETE FROM panel_identity WHERE id = 1`,
		`INSERT INTO panel_identity (id, panel_id) VALUES (1, gen_random_uuid())`,
	} {
		if _, err := app.Exec(ctx, sql); err == nil {
			t.Fatalf("monitor_app mutated panel_identity via %s", sql)
		} else if !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("unexpected error for %s: %v", sql, err)
		}
	}
}

func TestPeerKeysCRUDAndScopePG(t *testing.T) {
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

	sum := sha256.Sum256([]byte("store-test-peer-key-1"))
	if _, err := s.CreatePeerKey(ctx, "bad-scope", "admin", sum[:]); err == nil {
		t.Fatal("unsupported scope was accepted")
	}
	created, err := s.CreatePeerKey(ctx, "main-panel", "", sum[:])
	if err != nil {
		t.Fatal(err)
	}
	if created.Scope != PeerScopeConversations || created.Name != "main-panel" {
		t.Fatalf("unexpected created key: %+v", created)
	}
	list, err := s.ListPeerKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var found *PeerKey
	for i := range list {
		if list[i].ID == created.ID {
			found = &list[i]
		}
	}
	if found == nil || found.Hash != nil {
		t.Fatalf("expected listed key without hash, got %+v", found)
	}
	active, err := s.PeerKeyActive(ctx, created.ID)
	if err != nil || !active {
		t.Fatalf("expected key active, got active=%v err=%v", active, err)
	}
	if err := s.TouchPeerKey(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	activeKeys, err := s.ActivePeerKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var sawActive bool
	for _, k := range activeKeys {
		if k.ID == created.ID && bytes.Equal(k.Hash, sum[:]) && k.LastSeen != nil {
			sawActive = true
		}
	}
	if !sawActive {
		t.Fatalf("expected key %d with hash and last_seen in ActivePeerKeys", created.ID)
	}
	if err := s.RevokePeerKey(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokePeerKey(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke expected ErrNotFound, got %v", err)
	}
	if active, err := s.PeerKeyActive(ctx, created.ID); err != nil || active {
		t.Fatalf("expected revoked key inactive, got active=%v err=%v", active, err)
	}
}

func TestPeerOperationsLifecyclePG(t *testing.T) {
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

	h1 := sha256.Sum256([]byte("op-key-1"))
	h2 := sha256.Sum256([]byte("op-key-2"))
	k1, err := s.CreatePeerKey(ctx, "k1", PeerScopeConversations, h1[:])
	if err != nil {
		t.Fatal(err)
	}
	k2, err := s.CreatePeerKey(ctx, "k2", PeerScopeConversations, h2[:])
	if err != nil {
		t.Fatal(err)
	}

	opDone := "11111111-1111-4111-8111-111111111111"
	opRun := "22222222-2222-4222-8222-222222222222"
	bodySum := sha256.Sum256([]byte(`{"kind":"session.send"}`))

	op, created, err := s.BeginPeerOperation(ctx, k1.ID, opDone, bodySum[:])
	if err != nil || !created || op.State != PeerOpRunning {
		t.Fatalf("begin opDone: op=%+v created=%v err=%v", op, created, err)
	}
	// Same operation id under another key stays independent.
	if _, created, err := s.BeginPeerOperation(ctx, k2.ID, opDone, bodySum[:]); err != nil || !created {
		t.Fatalf("same op id on second key should succeed: created=%v err=%v", created, err)
	}
	if _, created, err := s.BeginPeerOperation(ctx, k1.ID, opDone, bodySum[:]); err != nil || created {
		t.Fatalf("duplicate begin should return created=false: created=%v err=%v", created, err)
	}
	if err := s.FinishPeerOperation(ctx, k1.ID, opDone, 200, "application/json", []byte(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, created, err := s.BeginPeerOperation(ctx, k1.ID, opRun, bodySum[:]); err != nil || !created {
		t.Fatalf("begin opRun: created=%v err=%v", created, err)
	}

	// Reopening the store simulates a service restart: running becomes unknown, done stays done.
	s2, err := New(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.Open(ctx); err != nil {
		t.Fatal(err)
	}
	gotRun, created, err := s2.BeginPeerOperation(ctx, k1.ID, opRun, bodySum[:])
	if err != nil || created || gotRun.State != PeerOpUnknown {
		t.Fatalf("expected running op to become unknown after reopen, got op=%+v created=%v err=%v", gotRun, created, err)
	}
	gotDone, created, err := s2.BeginPeerOperation(ctx, k1.ID, opDone, bodySum[:])
	if err != nil || created || gotDone.State != PeerOpDone || gotDone.StatusCode != 200 || string(gotDone.ResponseBody) != `{"ok":true}` {
		t.Fatalf("done op altered after reopen: op=%+v created=%v err=%v", gotDone, created, err)
	}

	pool, err := s2.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE peer_operations SET created_at = now() - interval '8 days' WHERE key_id = $1 AND operation_id = $2::uuid`,
		k1.ID, opDone); err != nil {
		t.Fatal(err)
	}
	pruned, err := s2.PrunePeerOperations(ctx, PeerOperationsKeep)
	if err != nil {
		t.Fatal(err)
	}
	if pruned < 1 {
		t.Fatalf("expected at least 1 pruned row, got %d", pruned)
	}
	if _, created, err := s2.BeginPeerOperation(ctx, k1.ID, opDone, bodySum[:]); err != nil || !created {
		t.Fatalf("pruned op should be gone, got created=%v err=%v", created, err)
	}
}
