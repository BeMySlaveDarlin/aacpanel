package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// PanelPrefs returns the stored panel display preferences, or an empty object
// when none have been saved yet.
func (s *Store) PanelPrefs(ctx context.Context) (raw json.RawMessage, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	err = pool.QueryRow(ctx, `SELECT prefs FROM panel_prefs WHERE id = 1`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return json.RawMessage(`{}`), nil
	}
	return raw, err
}

// SavePanelPrefs stores the panel display preferences whole.
func (s *Store) SavePanelPrefs(ctx context.Context, raw json.RawMessage) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO panel_prefs (id, prefs, updated_at) VALUES (1, $1, now())
		ON CONFLICT (id) DO UPDATE SET prefs = EXCLUDED.prefs, updated_at = now()`, raw)
	return err
}
