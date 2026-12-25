package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ProbeState is a probe together with its latest result.
type ProbeState struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Target     string `json:"target"`
	Runner     string `json:"runner"`
	Enabled    bool   `json:"enabled"`
	Interval   int    `json:"intervalSec"`
	Last       *Check `json:"last"`
	FailStreak int    `json:"failStreak"`
	LastOK     *int64 `json:"lastOk"`
}

// Check is one probe result.
type Check struct {
	TS        int64   `json:"ts"`
	OK        bool    `json:"ok"`
	Outcome   string  `json:"outcome"`
	LatencyMS *int    `json:"latencyMs"`
	Error     *string `json:"error"`
}

// probeClockSkew tolerates minor drift between sample writers and the reader
// while still letting Postgres prune future empty partitions.
const probeClockSkew = time.Minute

// Probes returns the state of every probe.
func (s *Store) Probes(ctx context.Context) (out []ProbeState, err error) {
	return s.probesAt(ctx, time.Now())
}

func (s *Store) probesAt(ctx context.Context, now time.Time) (out []ProbeState, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}

	// Execute with explicit bounds so future empty partitions are pruned on every run.
	rows, err := pool.Query(ctx, `
		WITH recent AS (
			SELECT r.probe_id, r.ts, r.ok, r.outcome, r.latency_ms, r.error,
			       row_number() OVER (PARTITION BY r.probe_id ORDER BY r.ts DESC) AS rn,
			       sum(CASE WHEN r.ok THEN 1 ELSE 0 END)
			           OVER (PARTITION BY r.probe_id ORDER BY r.ts DESC) AS ok_after
			FROM probe_results r
			WHERE r.ts >= $1 AND r.ts <= $2
		),
		summary AS (
			SELECT probe_id,
			       max(ts) FILTER (WHERE rn = 1) AS ts,
			       bool_or(ok) FILTER (WHERE rn = 1) AS ok,
			       max(outcome) FILTER (WHERE rn = 1) AS outcome,
			       max(latency_ms) FILTER (WHERE rn = 1) AS latency_ms,
			       max(error) FILTER (WHERE rn = 1) AS error,
			       count(*) FILTER (WHERE NOT ok AND ok_after = 0) AS fail_streak,
			       max(ts) FILTER (WHERE ok) AS last_ok
			FROM recent
			GROUP BY probe_id
		)
		SELECT p.id, p.name, p.kind, p.target, p.runner, p.enabled, p.interval_sec,
		       s.ts, s.ok, s.outcome, s.latency_ms, s.error,
		       coalesce(s.fail_streak, 0), s.last_ok
		FROM probes p
		LEFT JOIN summary s ON s.probe_id = p.id
		ORDER BY p.runner, p.name`,
		pgx.QueryExecModeExec, now.Add(-24*time.Hour), now.Add(probeClockSkew))
	if err != nil {
		return nil, err
	}

	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ProbeState, error) {
		var p ProbeState
		var ts *time.Time
		var ok *bool
		var outcome *string
		var latency *int
		var errText *string
		var lastOK *time.Time
		if err := r.Scan(&p.ID, &p.Name, &p.Kind, &p.Target, &p.Runner, &p.Enabled, &p.Interval,
			&ts, &ok, &outcome, &latency, &errText, &p.FailStreak, &lastOK); err != nil {
			return p, err
		}
		if lastOK != nil {
			u := lastOK.Unix()
			p.LastOK = &u
		}
		if ts != nil && ok != nil && outcome != nil {
			p.Last = &Check{TS: ts.Unix(), OK: *ok, Outcome: *outcome, LatencyMS: latency, Error: errText}
		}
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []ProbeState{}
	}
	return list, nil
}
