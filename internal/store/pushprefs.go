package store

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"github.com/jackc/pgx/v5"

	"aacpanel/internal/notify"
)

// PushPrefs returns the stored choice of pushes, or an empty object when
// nothing was ever chosen.
func (s *Store) PushPrefs(ctx context.Context) (raw json.RawMessage, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	err = pool.QueryRow(ctx, `SELECT prefs FROM push_prefs WHERE id = 1`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return json.RawMessage(`{}`), nil
	}
	return raw, err
}

// SavePushPrefs stores the panel-wide default choice of pushes whole.
func (s *Store) SavePushPrefs(ctx context.Context, raw json.RawMessage) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO push_prefs (id, prefs, updated_at) VALUES (1, $1, now())
		ON CONFLICT (id) DO UPDATE SET prefs = EXCLUDED.prefs, updated_at = now()`, raw)
	return err
}

// DevicePushPrefs returns the stored push choice for one device, falling back
// to the panel-wide default row or an empty object when neither exists.
func (s *Store) DevicePushPrefs(ctx context.Context, device int64) (raw json.RawMessage, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	err = pool.QueryRow(ctx, `
		SELECT COALESCE(
			(SELECT prefs FROM push_prefs_device WHERE device_id = $1),
			(SELECT prefs FROM push_prefs WHERE id = 1),
			'{}'::jsonb
		)`, device).Scan(&raw)
	return raw, err
}

// SaveDevicePushPrefs stores the push choice for one device whole.
func (s *Store) SaveDevicePushPrefs(ctx context.Context, device int64, raw json.RawMessage) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO push_prefs_device (device_id, prefs, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (device_id) DO UPDATE SET prefs = EXCLUDED.prefs, updated_at = now()`, device, raw)
	return err
}

// SaveCheckQuestions updates only checkQuestions on the panel-wide default row
// so turn classification stays shared without altering the starting push filters.
func (s *Store) SaveCheckQuestions(ctx context.Context, on bool) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO push_prefs (id, prefs, updated_at)
		VALUES (1, jsonb_build_object('checkQuestions', $1::boolean), now())
		ON CONFLICT (id) DO UPDATE
		   SET prefs = jsonb_set(push_prefs.prefs, '{checkQuestions}', to_jsonb($1::boolean), true),
		       updated_at = now()`, on)
	return err
}

// DevicePushPrefsBatch returns the effective push choice for each requested
// device in one query, falling back to the panel-wide default row.
func (s *Store) DevicePushPrefsBatch(ctx context.Context, devices []int64) (out map[int64]json.RawMessage, err error) {
	defer func() { err = Unavailable(err) }()

	out = make(map[int64]json.RawMessage, len(devices))
	if len(devices) == 0 {
		return out, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT DISTINCT d.device_id,
		       COALESCE(pd.prefs, base.prefs, '{}'::jsonb)
		  FROM unnest($1::bigint[]) AS d(device_id)
		  LEFT JOIN push_prefs_device pd ON pd.device_id = d.device_id
		  LEFT JOIN push_prefs base ON base.id = 1`, devices)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw json.RawMessage
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		out[id] = raw
	}
	return out, rows.Err()
}

// SubscribedPushPrefs returns the effective push choice for every active
// subscribed device in one query.
func (s *Store) SubscribedPushPrefs(ctx context.Context) (out map[int64]json.RawMessage, err error) {
	defer func() { err = Unavailable(err) }()

	out = map[int64]json.RawMessage{}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT s.device_id,
		       COALESCE(pd.prefs, base.prefs, '{}'::jsonb)
		  FROM push_subscriptions s
		  JOIN devices dev ON dev.id = s.device_id AND dev.revoked_at IS NULL
		  LEFT JOIN push_prefs_device pd ON pd.device_id = s.device_id
		  LEFT JOIN push_prefs base ON base.id = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw json.RawMessage
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		out[id] = raw
	}
	return out, rows.Err()
}

// DeviceName returns the registered name of an active device, or empty when absent.
func (s *Store) DeviceName(ctx context.Context, device int64) (name string, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return "", err
	}
	err = pool.QueryRow(ctx, `SELECT name FROM devices WHERE id = $1 AND revoked_at IS NULL`, device).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// PushPrefsSource loads per-device push choices for notify.Sender.
type PushPrefsSource struct{ s *Store }

// PushPrefsStore returns the per-device push choice adapter.
func (s *Store) PushPrefsStore() *PushPrefsSource {
	if s == nil {
		return nil
	}
	return &PushPrefsSource{s: s}
}

// PrefsForDevices returns cleaned push choices for every requested device in one query.
func (p *PushPrefsSource) PrefsForDevices(ctx context.Context, devices []int64) (map[int64]notify.Prefs, error) {
	if p == nil || p.s == nil {
		return nil, ErrUnavailable
	}
	raws, err := p.s.DevicePushPrefsBatch(ctx, devices)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]notify.Prefs, len(raws))
	for id, raw := range raws {
		var prefs notify.Prefs
		if err := json.Unmarshal(raw, &prefs); err != nil {
			log.Printf("notify: the choice of pushes for device %d does not parse, every push goes: %v", id, err)
			out[id] = notify.Prefs{}
			continue
		}
		out[id] = prefs.Clean()
	}
	return out, nil
}

// PushRule is a rule as the choice of pushes lists it.
type PushRule struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
}

// PushRules lists the rules for the choice of pushes, in the order they were made.
func (s *Store) PushRules(ctx context.Context) (out []PushRule, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT id, name, key, enabled FROM rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (PushRule, error) {
		var p PushRule
		err := r.Scan(&p.ID, &p.Name, &p.Key, &p.Enabled)
		return p, err
	})
	if out == nil {
		out = []PushRule{}
	}
	return out, err
}

func purgePushPrefsPrefixTx(ctx context.Context, tx pgx.Tx, prefix string) error {
	clean := func(raw json.RawMessage) (json.RawMessage, bool) {
		var p notify.Prefs
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, false
		}
		next, changed := p.DropPrefix(prefix)
		if !changed {
			return nil, false
		}
		out, err := json.Marshal(next)
		if err != nil {
			return nil, false
		}
		return out, true
	}

	var baseRaw json.RawMessage
	err := tx.QueryRow(ctx, `SELECT prefs FROM push_prefs WHERE id = 1 FOR UPDATE`).Scan(&baseRaw)
	if err == nil {
		if next, changed := clean(baseRaw); changed {
			if _, err := tx.Exec(ctx, `UPDATE push_prefs SET prefs = $1, updated_at = now() WHERE id = 1`, next); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	rows, err := tx.Query(ctx, `SELECT device_id, prefs FROM push_prefs_device FOR UPDATE`)
	if err != nil {
		return err
	}
	type devUpdate struct {
		id  int64
		raw json.RawMessage
	}
	var updates []devUpdate
	for rows.Next() {
		var id int64
		var raw json.RawMessage
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		if next, changed := clean(raw); changed {
			updates = append(updates, devUpdate{id: id, raw: next})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, u := range updates {
		if _, err := tx.Exec(ctx, `UPDATE push_prefs_device SET prefs = $2, updated_at = now() WHERE device_id = $1`, u.id, u.raw); err != nil {
			return err
		}
	}
	return nil
}
