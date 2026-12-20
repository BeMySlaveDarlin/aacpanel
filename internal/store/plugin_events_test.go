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

	inserted, err := s.RecordPluginEvent(ctx, inst1.ID, "ci_failed", "pr-1-fail", "PR 1 failed", true)
	if err != nil || !inserted {
		t.Fatalf("first insert = (%v, %v), want (true, nil)", inserted, err)
	}
	inserted, err = s.RecordPluginEvent(ctx, inst1.ID, "ci_failed", "pr-1-fail", "PR 1 failed", true)
	if err != nil || inserted {
		t.Fatalf("duplicate insert = (%v, %v), want (false, nil)", inserted, err)
	}
	inserted, err = s.RecordPluginEvent(ctx, inst1.ID, "ci_failed", "pr-2-fail", "PR 2 failed", false)
	if err != nil || !inserted {
		t.Fatalf("distinct key insert = (%v, %v), want (true, nil)", inserted, err)
	}
	inserted, err = s.RecordPluginEvent(ctx, inst2.ID, "ci_failed", "pr-1-fail", "PR 1 failed", true)
	if err != nil || !inserted {
		t.Fatalf("other instance same key = (%v, %v), want (true, nil)", inserted, err)
	}
	if cnt, err := s.PluginEventsSeenCount(ctx, inst1.ID); err != nil || cnt != 2 {
		t.Fatalf("seen count = (%d, %v), want (2, nil)", cnt, err)
	}

	if _, _, ok, err := s.PluginPollCursor(ctx, inst1.ID); err != nil || ok {
		t.Fatalf("missing cursor = (ok=%v, err=%v), want (false, nil)", ok, err)
	}
	t1 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	if err := s.SavePluginPollCursor(ctx, inst1.ID, "cur-1", t1); err != nil {
		t.Fatal(err)
	}
	cur, at, ok, err := s.PluginPollCursor(ctx, inst1.ID)
	if err != nil || !ok || cur != "cur-1" || !at.Equal(t1) {
		t.Fatalf("cursor = (%q, %v, %v, %v)", cur, at, ok, err)
	}
	t2 := t1.Add(time.Minute)
	if err := s.SavePluginPollCursor(ctx, inst1.ID, "cur-2", t2); err != nil {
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
