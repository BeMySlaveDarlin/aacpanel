package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"aacpanel/deploy/migrations"
	"aacpanel/internal/notify"
)

func TestPushPrefsDeviceMigrationCopiesSharedChoicePG(t *testing.T) {
	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	mig, err := migrations.FS.ReadFile("103_push_prefs_device.sql")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("copies shared prefs and plugin defaults and cascades delete", func(t *testing.T) {
		tx, err := pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(t.Context())

		if _, err := tx.Exec(t.Context(), `
			CREATE SCHEMA test_mig_103_full;
			SET LOCAL search_path TO test_mig_103_full;
			CREATE TABLE devices (id integer PRIMARY KEY);
			CREATE TABLE push_prefs (
				id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
				prefs jsonb NOT NULL DEFAULT '{}'::jsonb,
				updated_at timestamptz NOT NULL DEFAULT now()
			);
			CREATE TABLE plugin_instances (
				id text PRIMARY KEY,
				push_prefs jsonb NOT NULL DEFAULT '{}'::jsonb
			);
			INSERT INTO devices (id) VALUES (10), (20);
			INSERT INTO push_prefs (id, prefs, updated_at)
				VALUES (1, '{"off":["gone"],"stacks":["shop"]}'::jsonb, '2026-01-02T03:04:05Z');
			INSERT INTO plugin_instances (id, push_prefs) VALUES
				('inst1', '{"ci_failed":false}'::jsonb),
				('inst_empty', '{}'::jsonb);
		`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(t.Context(), string(mig)); err != nil {
			t.Fatal(err)
		}

		for _, devID := range []int{10, 20} {
			var raw json.RawMessage
			if err := tx.QueryRow(t.Context(), `SELECT prefs FROM push_prefs_device WHERE device_id = $1`, devID).Scan(&raw); err != nil {
				t.Fatalf("device %d missing after migration: %v", devID, err)
			}
			var got notify.Prefs
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			want := notify.Prefs{
				Off:     []string{"gone"},
				Stacks:  []string{"shop"},
				Plugins: map[string]map[string]bool{"inst1": {"ci_failed": false}},
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("device %d migrated prefs = %+v, want %+v", devID, got, want)
			}
		}

		if _, err := tx.Exec(t.Context(), `DELETE FROM devices WHERE id = 10`); err != nil {
			t.Fatal(err)
		}
		var left int
		if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM push_prefs_device`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left != 1 {
			t.Fatalf("expected cascade delete to leave 1 row, got %d", left)
		}
	})

	t.Run("empty shared prefs and no plugin defaults yield empty objects", func(t *testing.T) {
		tx, err := pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(t.Context())

		if _, err := tx.Exec(t.Context(), `
			CREATE SCHEMA test_mig_103_empty;
			SET LOCAL search_path TO test_mig_103_empty;
			CREATE TABLE devices (id integer PRIMARY KEY);
			CREATE TABLE push_prefs (
				id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
				prefs jsonb NOT NULL DEFAULT '{}'::jsonb,
				updated_at timestamptz NOT NULL DEFAULT now()
			);
			CREATE TABLE plugin_instances (
				id text PRIMARY KEY,
				push_prefs jsonb NOT NULL DEFAULT '{}'::jsonb
			);
			INSERT INTO devices (id) VALUES (30);
		`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(t.Context(), string(mig)); err != nil {
			t.Fatal(err)
		}
		var raw string
		if err := tx.QueryRow(t.Context(), `SELECT prefs::text FROM push_prefs_device WHERE device_id = 30`).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if raw != "{}" {
			t.Fatalf("empty migration produced %s, want {}", raw)
		}
	})
}

func TestPushPrefsDeviceStoreAndFallbackPG(t *testing.T) {
	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	var hadBase bool
	var prevBase json.RawMessage
	if err := pool.QueryRow(ctx, `SELECT prefs FROM push_prefs WHERE id = 1`).Scan(&prevBase); err == nil {
		hadBase = true
	}
	t.Cleanup(func() {
		bg := context.Background()
		if hadBase {
			_, _ = pool.Exec(bg, `INSERT INTO push_prefs (id, prefs, updated_at) VALUES (1, $1, now())
				ON CONFLICT (id) DO UPDATE SET prefs = EXCLUDED.prefs, updated_at = now()`, prevBase)
		} else {
			_, _ = pool.Exec(bg, `DELETE FROM push_prefs WHERE id = 1`)
		}
	})

	makeDev := func(name string) int64 {
		t.Helper()
		var id int64
		tag := fmt.Sprintf("%s-%d", name, time.Now().UnixNano())
		if err := pool.QueryRow(ctx, `INSERT INTO devices (name, credential_id, public_key) VALUES ($1, $2, $3) RETURNING id`,
			name, []byte("cred-"+tag), []byte("key-"+tag)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM devices WHERE id = $1`, id) })
		return id
	}
	dev1 := makeDev("phone-store-test")
	dev2 := makeDev("laptop-store-test")

	p256dh := make([]byte, 65)
	authKey := make([]byte, 16)
	for _, id := range []int64{dev1, dev2} {
		if _, err := pool.Exec(ctx, `INSERT INTO push_subscriptions (device_id, endpoint, p256dh, auth)
			VALUES ($1, $2, $3, $4)`, id, fmt.Sprintf("https://push.example.net/%d", id), p256dh, authKey); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.SavePushPrefs(ctx, json.RawMessage(`{"off":["gone"],"stacks":["shop"]}`)); err != nil {
		t.Fatal(err)
	}

	// Both devices have no rows yet and inherit the shared default.
	raw1, err := s.DevicePushPrefs(ctx, dev1)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw1) != `{"off": ["gone"], "stacks": ["shop"]}` && string(raw1) != `{"off":["gone"],"stacks":["shop"]}` {
		t.Fatalf("dev1 fallback = %s", raw1)
	}
	batch, err := s.DevicePushPrefsBatch(ctx, []int64{dev1, dev2})
	if err != nil || len(batch) != 2 {
		t.Fatalf("batch = (%v, %v)", batch, err)
	}
	subMap, err := s.SubscribedPushPrefs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := subMap[dev1]; !ok {
		t.Fatalf("dev1 missing from SubscribedPushPrefs: %v", subMap)
	}
	if _, ok := subMap[dev2]; !ok {
		t.Fatalf("dev2 missing from SubscribedPushPrefs: %v", subMap)
	}

	// Saving dev1 creates only dev1's row.
	if err := s.SaveDevicePushPrefs(ctx, dev1, json.RawMessage(`{"off":["done"]}`)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM push_prefs_device WHERE device_id = ANY($1::int[])`, []int64{dev1, dev2}).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected 1 device row, got %d", count)
	}

	// Updating the shared default affects dev2 (no row yet) but not dev1.
	if err := s.SavePushPrefs(ctx, json.RawMessage(`{"off":["probe"],"stacks":["web"]}`)); err != nil {
		t.Fatal(err)
	}
	src := s.PushPrefsStore()
	loaded, err := src.PrefsForDevices(ctx, []int64{dev1, dev2})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded[dev1].Off, []string{"done"}) {
		t.Fatalf("dev1 changed with shared default: %+v", loaded[dev1])
	}
	if !reflect.DeepEqual(loaded[dev2].Off, []string{"probe"}) || !reflect.DeepEqual(loaded[dev2].Stacks, []string{"web"}) {
		t.Fatalf("dev2 did not follow shared default: %+v", loaded[dev2])
	}

	// SaveCheckQuestions updates only checkQuestions on the shared row.
	if err := s.SaveCheckQuestions(ctx, false); err != nil {
		t.Fatal(err)
	}
	baseRaw, err := s.PushPrefs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var base notify.Prefs
	if err := json.Unmarshal(baseRaw, &base); err != nil {
		t.Fatal(err)
	}
	if base.ClassifyQuestions() || !reflect.DeepEqual(base.Off, []string{"probe"}) || !reflect.DeepEqual(base.Stacks, []string{"web"}) {
		t.Fatalf("SaveCheckQuestions clobbered shared prefs: %+v", base)
	}

	// Deleting dev1 cascades to push_prefs_device.
	if _, err := pool.Exec(ctx, `DELETE FROM devices WHERE id = $1`, dev1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM push_prefs_device WHERE device_id = $1`, dev1).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("deleting dev1 left %d row(s) in push_prefs_device", count)
	}
}
