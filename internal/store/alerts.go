package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// Alert is an alert for reading.
type Alert struct {
	ID        int64           `json:"id"`
	RuleID    int64           `json:"ruleId"`
	RuleKey   string          `json:"ruleKey"`
	Rule      string          `json:"rule"`
	Subject   string          `json:"subject"`
	Severity  string          `json:"severity"`
	OpenedAt  int64           `json:"openedAt"`
	ClosedAt  *int64          `json:"closedAt"`
	AckedAt   *int64          `json:"ackedAt"`
	LastSeen  int64           `json:"lastSeen"`
	Value     *float64        `json:"value"`
	Worst     *float64        `json:"worst"`
	Payload   json.RawMessage `json:"payload"`
	Suggested *Suggestion     `json:"suggested"`
}

// Suggestion is a suggested action pulled out of the payload.
type Suggestion struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
}

type AlertsReq struct {
	Limit  int
	Before int64
}

const alertColumns = `
	a.id, r.id, r.key, r.name, a.subject, a.severity,
	a.opened_at, a.closed_at, a.acknowledged_at, a.last_seen,
	a.value, a.worst, a.payload`

// Alerts lists unseen open alerts, seen open alerts and closed alerts, each
// by its latest event and id, newest first. Acknowledging an alert leaves the
// work still needing attention above it. Before names the last alert shown;
// its state and event tuple carries paging across the same group boundaries.
func (s *Store) Alerts(ctx context.Context, req AlertsReq) (out []Alert, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	limit := req.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}

	// GREATEST skips the NULLs, and opened_at is never NULL.
	rows, err := pool.Query(ctx, `
		SELECT `+alertColumns+`
		FROM alerts a
		JOIN rules r ON r.id = a.rule_id
		WHERE $2 = 0 OR (a.closed_at IS NULL, a.closed_at IS NULL AND a.acknowledged_at IS NULL,
			GREATEST(a.opened_at, a.closed_at, a.acknowledged_at), a.id) < (
			SELECT c.closed_at IS NULL, c.closed_at IS NULL AND c.acknowledged_at IS NULL,
				GREATEST(c.opened_at, c.closed_at, c.acknowledged_at), c.id
			FROM alerts c WHERE c.id = $2)
		ORDER BY (a.closed_at IS NULL) DESC, (a.closed_at IS NULL AND a.acknowledged_at IS NULL) DESC,
			GREATEST(a.opened_at, a.closed_at, a.acknowledged_at) DESC, a.id DESC
		LIMIT $1`, limit, req.Before)
	if err != nil {
		return nil, err
	}
	return collectAlerts(rows)
}

// OpenAlerts returns every open alert without a page cap, using the same
// payload decoding as Alerts so watchers see display names and suggestions.
func (s *Store) OpenAlerts(ctx context.Context) (out []Alert, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT `+alertColumns+`
		FROM alerts a
		JOIN rules r ON r.id = a.rule_id
		WHERE a.closed_at IS NULL
		ORDER BY (a.acknowledged_at IS NULL) DESC,
			GREATEST(a.opened_at, a.acknowledged_at) DESC, a.id DESC`)
	if err != nil {
		return nil, err
	}
	return collectAlerts(rows)
}

func collectAlerts(rows pgx.Rows) ([]Alert, error) {
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Alert, error) {
		var a Alert
		var opened, lastSeen time.Time
		var closed, acked *time.Time
		if err := r.Scan(&a.ID, &a.RuleID, &a.RuleKey, &a.Rule, &a.Subject, &a.Severity,
			&opened, &closed, &acked, &lastSeen, &a.Value, &a.Worst, &a.Payload); err != nil {
			return a, err
		}
		a.OpenedAt, a.LastSeen = opened.Unix(), lastSeen.Unix()
		if closed != nil {
			ts := closed.Unix()
			a.ClosedAt = &ts
		}
		if acked != nil {
			ts := acked.Unix()
			a.AckedAt = &ts
		}
		a.Suggested = suggestionFrom(a.Payload)
		// A rotating object may have an identity more specific than its name:
		// certificates deduplicate by fingerprint, while the person sees a domain.
		var labels struct {
			SubjectName string `json:"subjectName"`
		}
		if json.Unmarshal(a.Payload, &labels) == nil && labels.SubjectName != "" {
			a.Subject = labels.SubjectName
		}
		return a, nil
	})
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []Alert{}
	}
	return list, nil
}

// AlertCount is how many alerts stand open, over all of them at once.
type AlertCount struct {
	Open   int `json:"open"`
	Unread int `json:"unread"`
}

// AlertCounts counts the open alerts and the ones among them nobody has
// acknowledged. The badge asks for the count instead of counting a page of
// alerts: an alert buried under fresher events falls off the page, and it must
// not fall out of the badge with it.
func (s *Store) AlertCounts(ctx context.Context) (out AlertCount, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return AlertCount{}, err
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE acknowledged_at IS NULL)
		FROM alerts
		WHERE closed_at IS NULL`).Scan(&out.Open, &out.Unread); err != nil {
		return AlertCount{}, err
	}
	return out, nil
}

func suggestionFrom(payload json.RawMessage) *Suggestion {
	if len(payload) == 0 {
		return nil
	}
	var body struct {
		Suggest *Suggestion `json:"suggest"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil
	}
	return body.Suggest
}

// Ack marks an alert as seen.
func (s *Store) Ack(ctx context.Context, id int64) (ok bool, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return false, err
	}
	tag, err := pool.Exec(ctx, `
		UPDATE alerts SET acknowledged_at = now()
		WHERE id = $1 AND closed_at IS NULL AND acknowledged_at IS NULL`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
