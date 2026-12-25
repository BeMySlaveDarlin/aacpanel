package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPluginEventsDedupAndCursorPG(t *testing.T) {
	ctx := context.Background()
	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM plugins WHERE id = 'evplug'; DELETE FROM profiles WHERE name IN ('evacme', 'evbeta')`)
	})

	strp := func(v string) *string { return &v }
	acme, err := s.CreateProfile(ctx, ProfileEdit{Name: strp("evacme"), ConfigDir: strp("/home/u/.claude-evacme")})
	if err != nil {
		t.Fatal(err)
	}
	beta, err := s.CreateProfile(ctx, ProfileEdit{Name: strp("evbeta"), ConfigDir: strp("/home/u/.claude-evbeta")})
	if err != nil {
		t.Fatal(err)
	}

	manifest := json.RawMessage(`{"apiVersion":1,"id":"evplug","name":"EvPlug","version":"0.1.0","server":{"command":["bin/server"]},"events":[{"id":"ci_failed","title":"CI failed","push":true}],"poll":{"everyMin":1}}`)
	ver, err := s.InstallPluginVersion(ctx, PluginInstallParams{
		PluginID: "evplug", Name: "EvPlug", SourcePath: "/srv/plugins/evplug",
		Hash: strings.Repeat("e", 64), Version: "0.1.0", APIVersion: 1, Manifest: manifest, Icons: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ApprovePluginVersion(ctx, ver.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	inst1, err := s.CreatePluginInstance(ctx, "evplug", acme.ID, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	inst2, err := s.CreatePluginInstance(ctx, "evplug", beta.ID, nil, true)
	if err != nil {
		t.Fatal(err)
	}

	if _, _, ok, err := s.PluginPollCursor(ctx, inst1.ID); err != nil || ok {
		t.Fatalf("missing cursor = (ok=%v, err=%v), want (false, nil)", ok, err)
	}
	t1 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	inserted, err := s.CommitPluginPoll(ctx, inst1.ID, "cur-1", t1, []PluginEventRecord{
		{EventID: "ci_failed", EventKey: "pr-1-fail", Title: "PR 1 failed", Pushed: true},
	})
	if err != nil || len(inserted) != 1 || !inserted[0] {
		t.Fatalf("first insert = (%v, %v), want ([true], nil)", inserted, err)
	}
	inserted, err = s.CommitPluginPoll(ctx, inst1.ID, "cur-1", t1, []PluginEventRecord{
		{EventID: "ci_failed", EventKey: "pr-1-fail", Title: "PR 1 failed", Pushed: true},
	})
	if err != nil || len(inserted) != 1 || inserted[0] {
		t.Fatalf("duplicate insert = (%v, %v), want ([false], nil)", inserted, err)
	}
	inserted, err = s.CommitPluginPoll(ctx, inst1.ID, "cur-1", t1, []PluginEventRecord{
		{EventID: "ci_failed", EventKey: "pr-2-fail", Title: "PR 2 failed", Pushed: false},
	})
	if err != nil || len(inserted) != 1 || !inserted[0] {
		t.Fatalf("distinct key insert = (%v, %v), want ([true], nil)", inserted, err)
	}
	inserted, err = s.CommitPluginPoll(ctx, inst2.ID, "cur-1", t1, []PluginEventRecord{
		{EventID: "ci_failed", EventKey: "pr-1-fail", Title: "PR 1 failed", Pushed: true},
	})
	if err != nil || len(inserted) != 1 || !inserted[0] {
		t.Fatalf("other instance same key = (%v, %v), want ([true], nil)", inserted, err)
	}
	if cnt, err := s.PluginEventsSeenCount(ctx, inst1.ID); err != nil || cnt != 2 {
		t.Fatalf("seen count = (%d, %v), want (2, nil)", cnt, err)
	}

	cur, at, ok, err := s.PluginPollCursor(ctx, inst1.ID)
	if err != nil || !ok || cur != "cur-1" || !at.Equal(t1) {
		t.Fatalf("cursor = (%q, %v, %v, %v)", cur, at, ok, err)
	}
	t2 := t1.Add(time.Minute)
	if _, err := s.CommitPluginPoll(ctx, inst1.ID, "cur-2", t2, nil); err != nil {
		t.Fatal(err)
	}
	cur, at, ok, err = s.PluginPollCursor(ctx, inst1.ID)
	if err != nil || !ok || cur != "cur-2" || !at.Equal(t2) {
		t.Fatalf("updated cursor = (%q, %v, %v, %v)", cur, at, ok, err)
	}

	if err := s.DeletePluginInstance(ctx, inst1.ID); err != nil {
		t.Fatal(err)
	}
	if cnt, err := s.PluginEventsSeenCount(ctx, inst1.ID); err != nil || cnt != 0 {
		t.Fatalf("expected seen events cascaded, got (%d, %v)", cnt, err)
	}
	if _, _, ok, err := s.PluginPollCursor(ctx, inst1.ID); err != nil || ok {
		t.Fatalf("expected poll state cascaded, got (ok=%v, err=%v)", ok, err)
	}
}

func TestCommitPluginPollAtomicRollbackAndDedupPG(t *testing.T) {
	ctx := context.Background()
	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS fail_boom_event ON plugin_events_seen; DROP FUNCTION IF EXISTS fail_boom_event(); DELETE FROM plugins WHERE id = 'txplug'; DELETE FROM profiles WHERE name = 'txacme'`)
	})

	name := "txacme"
	dir := "/home/u/.claude-txacme"
	acme, err := s.CreateProfile(ctx, ProfileEdit{Name: &name, ConfigDir: &dir})
	if err != nil {
		t.Fatal(err)
	}
	manifest := json.RawMessage(`{"apiVersion":1,"id":"txplug","name":"TxPlug","version":"0.1.0","server":{"command":["bin/server"]},"events":[{"id":"ci_failed","title":"CI failed","push":true}],"poll":{"everyMin":1}}`)
	ver, err := s.InstallPluginVersion(ctx, PluginInstallParams{
		PluginID: "txplug", Name: "TxPlug", SourcePath: "/srv/plugins/txplug",
		Hash: strings.Repeat("f", 64), Version: "0.1.0", APIVersion: 1, Manifest: manifest, Icons: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ApprovePluginVersion(ctx, ver.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	inst, err := s.CreatePluginInstance(ctx, "txplug", acme.ID, nil, true)
	if err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	if _, err := s.CommitPluginPoll(ctx, inst.ID, "cur-0", t0, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, `
		CREATE OR REPLACE FUNCTION fail_boom_event() RETURNS trigger AS $$
		BEGIN
			IF NEW.event_key = 'boom' THEN
				RAISE EXCEPTION 'simulated event write failure';
			END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql;
		CREATE TRIGGER fail_boom_event BEFORE INSERT ON plugin_events_seen
		FOR EACH ROW EXECUTE FUNCTION fail_boom_event();
	`); err != nil {
		t.Fatal(err)
	}

	batch := []PluginEventRecord{
		{EventID: "ci_failed", EventKey: "ok-1", Title: "OK 1", Pushed: true},
		{EventID: "ci_failed", EventKey: "boom", Title: "Boom", Pushed: true},
	}
	if _, err := s.CommitPluginPoll(ctx, inst.ID, "cur-1", t0.Add(time.Minute), batch); err == nil {
		t.Fatal("expected CommitPluginPoll to fail on trigger error")
	}
	if cnt, err := s.PluginEventsSeenCount(ctx, inst.ID); err != nil || cnt != 0 {
		t.Fatalf("partial event leaked after rollback: count=(%d, %v), want (0, nil)", cnt, err)
	}
	if cur, _, ok, err := s.PluginPollCursor(ctx, inst.ID); err != nil || !ok || cur != "cur-0" {
		t.Fatalf("cursor moved despite failed commit: (%q, %v, %v), want cur-0", cur, ok, err)
	}

	if _, err := pool.Exec(ctx, `DROP TRIGGER fail_boom_event ON plugin_events_seen; DROP FUNCTION fail_boom_event();`); err != nil {
		t.Fatal(err)
	}
	inserted, err := s.CommitPluginPoll(ctx, inst.ID, "cur-1", t0.Add(time.Minute), batch)
	if err != nil {
		t.Fatalf("retry CommitPluginPoll: %v", err)
	}
	if len(inserted) != 2 || !inserted[0] || !inserted[1] {
		t.Fatalf("retry inserted = %v, want [true true]", inserted)
	}
	if cur, _, ok, err := s.PluginPollCursor(ctx, inst.ID); err != nil || !ok || cur != "cur-1" {
		t.Fatalf("cursor after retry = (%q, %v, %v), want cur-1", cur, ok, err)
	}

	// Replaying an existing key and duplicating a new key within the same batch
	// inserts only the single unseen key.
	dupBatch := []PluginEventRecord{
		{EventID: "ci_failed", EventKey: "ok-1", Title: "OK 1", Pushed: true},
		{EventID: "ci_failed", EventKey: "ok-3", Title: "OK 3", Pushed: true},
		{EventID: "ci_failed", EventKey: "ok-3", Title: "OK 3", Pushed: true},
	}
	inserted, err = s.CommitPluginPoll(ctx, inst.ID, "cur-2", t0.Add(2*time.Minute), dupBatch)
	if err != nil {
		t.Fatalf("dupBatch CommitPluginPoll: %v", err)
	}
	if len(inserted) != 3 || inserted[0] || !inserted[1] || inserted[2] {
		t.Fatalf("dupBatch inserted = %v, want [false true false]", inserted)
	}
	if cnt, err := s.PluginEventsSeenCount(ctx, inst.ID); err != nil || cnt != 3 {
		t.Fatalf("seen count = (%d, %v), want (3, nil)", cnt, err)
	}
}
