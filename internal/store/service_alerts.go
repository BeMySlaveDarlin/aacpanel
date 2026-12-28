package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrRateLimited reports that a source exceeded its hourly alert quota.
var ErrRateLimited = errors.New("rate limit exceeded")

// ServiceAlert is a host service alert stored for the Alerts screen.
type ServiceAlert struct {
	ID      int64  `json:"id"`
	Source  string `json:"source"`
	Level   string `json:"level"`
	Body    string `json:"body"`
	Link    string `json:"link,omitempty"`
	At      int64  `json:"at"`
	AckedAt *int64 `json:"ackedAt"`
}

// ServiceAlertInput carries a validated service alert to persist.
type ServiceAlertInput struct {
	Source string
	Level  string
	Body   string
	Link   string
}

// RecordServiceAlert inserts an alert under a per-source lock enforcing
// maxPerHour within the last hour, and prunes acknowledged rows older than
// 30 days without touching unacknowledged ones.
func (s *Store) RecordServiceAlert(ctx context.Context, in ServiceAlertInput, maxPerHour int) (id int64, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return 0, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(context.Background())

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('service_alert:' || $1))`, in.Source); err != nil {
		return 0, err
	}
	if maxPerHour > 0 {
		var count int
		if err := tx.QueryRow(ctx, `
			SELECT count(*)
			  FROM service_alerts
			 WHERE source = $1 AND at > now() - interval '1 hour'`, in.Source).Scan(&count); err != nil {
			return 0, err
		}
		if count >= maxPerHour {
			return 0, ErrRateLimited
		}
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO service_alerts (source, level, body, link)
		VALUES ($1, $2, $3, $4)
		RETURNING id`, in.Source, in.Level, in.Body, in.Link).Scan(&id); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM service_alerts
		 WHERE acknowledged_at IS NOT NULL
		   AND acknowledged_at < now() - interval '30 days'`); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return id, nil
}

// ServiceAlerts returns every unacknowledged alert plus alerts acknowledged
// within the last 7 days, unread first then newest first, capped at 200 rows.
func (s *Store) ServiceAlerts(ctx context.Context) (out []ServiceAlert, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT id, source, level, body, link, at, acknowledged_at
		  FROM service_alerts
		 WHERE acknowledged_at IS NULL OR acknowledged_at >= now() - interval '7 days'
		 ORDER BY (acknowledged_at IS NULL) DESC, at DESC, id DESC
		 LIMIT 200`)
	if err != nil {
		return nil, err
	}
	out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ServiceAlert, error) {
		var a ServiceAlert
		var at time.Time
		var acked *time.Time
		if err := r.Scan(&a.ID, &a.Source, &a.Level, &a.Body, &a.Link, &at, &acked); err != nil {
			return a, err
		}
		a.At = at.Unix()
		if acked != nil {
			ts := acked.Unix()
			a.AckedAt = &ts
		}
		return a, nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []ServiceAlert{}
	}
	return out, nil
}

// ServiceAlertUnread counts all unacknowledged service alerts.
func (s *Store) ServiceAlertUnread(ctx context.Context) (n int, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return 0, err
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM service_alerts WHERE acknowledged_at IS NULL`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// AckServiceAlert marks a service alert as seen.
func (s *Store) AckServiceAlert(ctx context.Context, id int64) (ok bool, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return false, err
	}
	tag, err := pool.Exec(ctx, `
		UPDATE service_alerts SET acknowledged_at = now()
		 WHERE id = $1 AND acknowledged_at IS NULL`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
