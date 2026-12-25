package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestProbesEdgeCasesAndMidnightPartitionPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "SELECT ensure_partitions('7 days')"); err != nil {
		t.Fatal(err)
	}

	cleanup := func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM probes WHERE name LIKE 'edge-probe:%'")
	}
	cleanup()
	t.Cleanup(cleanup)

	insertProbe := func(name string, enabled bool) int {
		t.Helper()
		var id int
		if err := pool.QueryRow(ctx, `INSERT INTO probes (name, kind, target, interval_sec, timeout_sec, enabled)
			VALUES ($1, 'tcp', 'edge.example:443', 60, 5, $2) RETURNING id`, name, enabled).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertRes := func(probeID int, ts time.Time, ok bool, outcome string, lat *int, errMsg *string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO probe_results (ts, probe_id, ok, latency_ms, outcome, error)
			VALUES ($1, $2, $3, $4, $5, $6)`, ts, probeID, ok, lat, outcome, errMsg); err != nil {
			t.Fatal(err)
		}
	}

	disabledWithRows := insertProbe("edge-probe: disabled-rows", false)
	disabledEmpty := insertProbe("edge-probe: disabled-empty", false)
	oldOnly := insertProbe("edge-probe: old-only", true)
	nullFields := insertProbe("edge-probe: null-fields", true)
	skew := insertProbe("edge-probe: skew", true)
	boundary := insertProbe("edge-probe: boundary", true)

	now := time.Now().UTC().Truncate(time.Second)
	tomorrow := now.Truncate(24 * time.Hour).Add(24 * time.Hour)
	lat := 42
	errText := "timed out"

	insertRes(disabledWithRows, now.Add(-2*time.Minute), true, "ok", &lat, nil)
	insertRes(oldOnly, now.Add(-25*time.Hour), true, "ok", &lat, nil)
	insertRes(nullFields, now.Add(-3*time.Minute), true, "ok", &lat, nil)
	insertRes(nullFields, now.Add(-2*time.Minute), false, "timeout", nil, &errText)
	insertRes(nullFields, now.Add(-1*time.Minute), false, "network", nil, nil)

	// Future rows sitting in tomorrow's UTC partition.
	insertRes(skew, tomorrow.Add(-20*time.Second), true, "ok", &lat, nil)
	insertRes(skew, tomorrow.Add(15*time.Second), false, "timeout", nil, &errText)
	insertRes(skew, tomorrow.Add(2*time.Minute), false, "status", nil, &errText)

	// Recovery on the 24h boundary and a recent streak.
	insertRes(boundary, now.Add(-23*time.Hour-55*time.Minute), true, "ok", &lat, nil)
	insertRes(boundary, now.Add(-2*time.Minute), false, "network", nil, &errText)
	insertRes(boundary, now.Add(-1*time.Minute), false, "timeout", nil, &errText)

	byID := func(t *testing.T, at time.Time) map[int]ProbeState {
		t.Helper()
		list, err := s.probesAt(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		out := make(map[int]ProbeState, len(list))
		for _, p := range list {
			out[p.ID] = p
		}
		return out
	}

	gotNow := byID(t, now)
	for _, id := range []int{disabledWithRows, disabledEmpty, oldOnly, nullFields, skew, boundary} {
		if _, ok := gotNow[id]; !ok {
			t.Fatalf("probe %d missing from Probes()", id)
		}
	}
	if p := gotNow[disabledWithRows]; p.Enabled || p.Last == nil || !p.Last.OK {
		t.Errorf("disabled probe with rows = %+v", p)
	}
	if p := gotNow[disabledEmpty]; p.Enabled || p.Last != nil || p.FailStreak != 0 || p.LastOK != nil {
		t.Errorf("disabled empty probe = %+v", p)
	}
	if p := gotNow[oldOnly]; p.Last != nil || p.LastOK != nil || p.FailStreak != 0 {
		t.Errorf("probe with only >24h rows = %+v, want empty state", p)
	}
	if p := gotNow[nullFields]; p.Last == nil || p.Last.Outcome != "network" || p.Last.LatencyMS != nil || p.Last.Error != nil || p.FailStreak != 2 || p.LastOK == nil {
		t.Errorf("probe with nullable fields = %+v (last=%+v)", p, p.Last)
	}
	if p := gotNow[boundary]; p.FailStreak != 2 || p.LastOK == nil {
		t.Errorf("boundary probe = %+v, want failStreak=2 and lastOk set", p)
	}
	// If tomorrow is more than a minute away, future rows must not appear in Probes().
	if tomorrow.Sub(now) > 2*time.Minute {
		if p := gotNow[skew]; p.Last != nil {
			t.Errorf("Probes() leaked future tomorrow row: %+v", p.Last)
		}
	}

	// Just before UTC midnight: tomorrow+15s is within the 1m skew guard, tomorrow+2m is excluded.
	beforeMid := byID(t, tomorrow.Add(-30*time.Second))
	if p := beforeMid[skew]; p.Last == nil || p.Last.Outcome != "timeout" || p.FailStreak != 1 || p.LastOK == nil {
		t.Errorf("before midnight skew probe = %+v (last=%+v), want timeout within skew window", p, p.Last)
	}
	// Just after UTC midnight: reads across both today's and tomorrow's partitions.
	afterMid := byID(t, tomorrow.Add(30*time.Second))
	if p := afterMid[skew]; p.Last == nil || p.Last.Outcome != "timeout" || p.FailStreak != 1 || p.LastOK == nil {
		t.Errorf("after midnight skew probe = %+v (last=%+v), want timeout with lastOk from previous day", p, p.Last)
	}

	// Partition beyond tomorrow+1m must be pruned from EXPLAIN.
	dayAfter := "probe_results_" + tomorrow.Add(24*time.Hour).Format("20060102")
	rows, err := pool.Query(ctx, `EXPLAIN SELECT 1 FROM probe_results r WHERE r.ts >= $1 AND r.ts <= $2`,
		pgx.QueryExecModeExec, now.Add(-24*time.Hour), now.Add(probeClockSkew))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if strings.Contains(plan.String(), dayAfter) {
		t.Errorf("EXPLAIN did not prune future partition %s:\n%s", dayAfter, plan.String())
	}
}
