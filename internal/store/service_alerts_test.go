package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestServiceAlertsPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	clean := func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM service_alerts`)
	}
	clean()
	t.Cleanup(clean)

	id1, err := s.RecordServiceAlert(ctx, ServiceAlertInput{
		Source: "nightly-backup", Level: "warning", Body: "first", Link: "https://status.example/1",
	}, 60)
	if err != nil {
		t.Fatal(err)
	}
	id2, err := s.RecordServiceAlert(ctx, ServiceAlertInput{
		Source: "nightly-backup", Level: "critical", Body: "second\nline two",
	}, 60)
	if err != nil {
		t.Fatal(err)
	}
	// Acked 10 days ago: excluded from the 7-day read window, not yet pruned.
	var oldAckID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO service_alerts (source, level, body, at, acknowledged_at)
		VALUES ('old-read', 'warning', 'ten days', now() - interval '10 days', now() - interval '10 days')
		RETURNING id`).Scan(&oldAckID); err != nil {
		t.Fatal(err)
	}
	// Acked 35 days ago: pruned on the next insert.
	var staleAckID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO service_alerts (source, level, body, at, acknowledged_at)
		VALUES ('stale-read', 'warning', 'thirty-five days', now() - interval '35 days', now() - interval '35 days')
		RETURNING id`).Scan(&staleAckID); err != nil {
		t.Fatal(err)
	}
	// Unacked 40 days ago: never pruned and always returned.
	var oldUnreadID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO service_alerts (source, level, body, at)
		VALUES ('old-unread', 'critical', 'forty days', now() - interval '40 days')
		RETURNING id`).Scan(&oldUnreadID); err != nil {
		t.Fatal(err)
	}

	if ok, err := s.AckServiceAlert(ctx, id2); err != nil || !ok {
		t.Fatalf("first ack = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := s.AckServiceAlert(ctx, id2); err != nil || ok {
		t.Fatalf("second ack = (%v, %v), want (false, nil)", ok, err)
	}
	if _, err := s.RecordServiceAlert(ctx, ServiceAlertInput{
		Source: "prune-trigger", Level: "warning", Body: "fresh",
	}, 60); err != nil {
		t.Fatal(err)
	}

	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM service_alerts WHERE id = $1`, staleAckID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("35-day acknowledged alert survived pruning: count=%d err=%v", left, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM service_alerts WHERE id = $1`, oldUnreadID).Scan(&left); err != nil || left != 1 {
		t.Fatalf("40-day unacknowledged alert was pruned: count=%d err=%v", left, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM service_alerts WHERE id = $1`, oldAckID).Scan(&left); err != nil || left != 1 {
		t.Fatalf("10-day acknowledged alert was pruned early: count=%d err=%v", left, err)
	}

	list, err := s.ServiceAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 {
		t.Fatalf("ServiceAlerts returned %d rows, want 4: %+v", len(list), list)
	}
	if list[0].Source != "prune-trigger" || list[1].ID != id1 || list[2].ID != oldUnreadID || list[3].ID != id2 {
		t.Errorf("unexpected order: %+v", list)
	}
	if list[3].AckedAt == nil {
		t.Error("expected ackedAt on acknowledged alert")
	}
	unread, err := s.ServiceAlertUnread(ctx)
	if err != nil || unread != 3 {
		t.Fatalf("ServiceAlertUnread = (%d, %v), want (3, nil)", unread, err)
	}

	// Enforce the 60-per-hour quota per source without blocking other sources.
	for i := range 60 {
		if _, err := s.RecordServiceAlert(ctx, ServiceAlertInput{
			Source: "quota-src", Level: "warning", Body: strings.Repeat("x", 1),
		}, 60); err != nil {
			t.Fatalf("insert %d failed: %v", i+1, err)
		}
	}
	if _, err := s.RecordServiceAlert(ctx, ServiceAlertInput{
		Source: "quota-src", Level: "warning", Body: "over limit",
	}, 60); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("61st alert gave %v, want ErrRateLimited", err)
	}
	if _, err := s.RecordServiceAlert(ctx, ServiceAlertInput{
		Source: "other-src", Level: "warning", Body: "allowed",
	}, 60); err != nil {
		t.Fatalf("other source was blocked: %v", err)
	}

	// Cap ServiceAlerts at 200 rows.
	for range 150 {
		if _, err := pool.Exec(ctx, `INSERT INTO service_alerts (source, level, body) VALUES ('bulk', 'warning', 'row')`); err != nil {
			t.Fatal(err)
		}
	}
	capped, err := s.ServiceAlerts(ctx)
	if err != nil || len(capped) != 200 {
		t.Fatalf("capped ServiceAlerts len=%d err=%v, want 200", len(capped), err)
	}
}
