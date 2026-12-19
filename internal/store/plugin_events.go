package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// RecordPluginEvent records a plugin event key for one instance and reports
// whether it was unseen before. Existing keys are ignored so repeated polls
// never push the same event twice.
func (s *Store) RecordPluginEvent(ctx context.Context, instanceID, eventID, eventKey, title string, pushed bool) (inserted bool, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return false, err
	}
	tag, err := pool.Exec(ctx, `
		INSERT INTO plugin_events_seen (instance_id, event_id, event_key, title, pushed)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (instance_id, event_key) DO NOTHING`,
		instanceID, eventID, eventKey, title, pushed)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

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

// SavePluginPollCursor stores the latest poll cursor and timestamp for an instance.
func (s *Store) SavePluginPollCursor(ctx context.Context, instanceID, cursor string, polledAt time.Time) (err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO plugin_poll_state (instance_id, cursor, polled_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (instance_id) DO UPDATE SET cursor = excluded.cursor, polled_at = excluded.polled_at`,
		instanceID, cursor, polledAt.UTC())
	return err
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
