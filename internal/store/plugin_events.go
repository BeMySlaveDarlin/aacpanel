package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// PluginPollCursor returns the saved event poll cursor and last poll time for
// an instance. ok is false when the instance has not been polled yet.
func (s *Store) PluginPollCursor(ctx context.Context, instanceID string) (cursor string, polledAt time.Time, ok bool, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return "", time.Time{}, false, err
	}
	err = pool.QueryRow(ctx, `
		SELECT cursor, polled_at FROM plugin_poll_state WHERE instance_id = $1`,
		instanceID).Scan(&cursor, &polledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, err
	}
	return cursor, polledAt.UTC(), true, nil
}

// PluginEventRecord is one plugin event persisted together with a poll cursor.
type PluginEventRecord struct {
	EventID  string
	EventKey string
	Title    string
	Pushed   bool
}

// CommitPluginPoll inserts a batch of plugin events and advances the poll
// cursor in one transaction so a write failure never skips unseen events.
// Duplicate keys (already stored or repeated within events) return false in
// the corresponding slot of inserted.
func (s *Store) CommitPluginPoll(ctx context.Context, instanceID, cursor string, polledAt time.Time, events []PluginEventRecord) (inserted []bool, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	inserted = make([]bool, len(events))
	for i, ev := range events {
		tag, err := tx.Exec(ctx, `
			INSERT INTO plugin_events_seen (instance_id, event_id, event_key, title, pushed)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (instance_id, event_key) DO NOTHING`,
			instanceID, ev.EventID, ev.EventKey, ev.Title, ev.Pushed)
		if err != nil {
			return nil, err
		}
		inserted[i] = tag.RowsAffected() == 1
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO plugin_poll_state (instance_id, cursor, polled_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (instance_id) DO UPDATE SET cursor = excluded.cursor, polled_at = excluded.polled_at`,
		instanceID, cursor, polledAt.UTC()); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return inserted, nil
}

// PluginEventsSeenCount returns how many distinct event keys are recorded for an instance.
func (s *Store) PluginEventsSeenCount(ctx context.Context, instanceID string) (count int, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return 0, err
	}
	err = pool.QueryRow(ctx, `SELECT count(*) FROM plugin_events_seen WHERE instance_id = $1`, instanceID).Scan(&count)
	return count, err
}
