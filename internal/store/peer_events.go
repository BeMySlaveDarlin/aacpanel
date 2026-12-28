package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

const peerEventsKeep = 24 * time.Hour

// PeerEventSource holds the sanitized source metadata stored in peer_events.
type PeerEventSource struct {
	Contour  string   `json:"contour,omitempty"`
	Contours []string `json:"contours,omitempty"`
	Stack    string   `json:"stack,omitempty"`
	Service  string   `json:"service,omitempty"`
	Name     string   `json:"name,omitempty"`
}

// PeerEventMessage is the sanitized push notification payload written to peer_events.
type PeerEventMessage struct {
	Title    string           `json:"title"`
	Body     string           `json:"body"`
	Tag      string           `json:"tag"`
	Kind     string           `json:"kind"`
	Severity string           `json:"severity"`
	Back     bool             `json:"back,omitempty"`
	Session  string           `json:"session,omitempty"`
	Source   *PeerEventSource `json:"source,omitempty"`
}

// PeerEventRow is one row read back from peer_events.
type PeerEventRow struct {
	ID      int64
	At      time.Time
	Message PeerEventMessage
}

// HasActivePeerKey reports whether at least one non-revoked peer key exists.
func (s *Store) HasActivePeerKey(ctx context.Context) (ok bool, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return false, err
	}
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM peer_keys WHERE revoked_at IS NULL)`).Scan(&ok); err != nil {
		return false, fmt.Errorf("checking active peer keys: %w", err)
	}
	return ok, nil
}

// RecordPeerEvent appends message to peer_events only when an active peer key
// exists, and prunes rows older than 24 hours on insert.
func (s *Store) RecordPeerEvent(ctx context.Context, message json.RawMessage) (id int64, inserted bool, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return 0, false, err
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO peer_events (message)
		SELECT $1::jsonb
		 WHERE EXISTS (SELECT 1 FROM peer_keys WHERE revoked_at IS NULL)
		RETURNING id`, message).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("recording peer event: %w", err)
	}
	if _, perr := pool.Exec(ctx,
		`DELETE FROM peer_events WHERE at < now() - make_interval(secs => $1)`,
		peerEventsKeep.Seconds()); perr != nil {
		log.Printf("peer outbox: pruning old events: %v", perr)
	}
	return id, true, nil
}

// PeerEventsHead returns the highest event id currently stored, or 0 when empty.
func (s *Store) PeerEventsHead(ctx context.Context) (head int64, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return 0, err
	}
	if err := pool.QueryRow(ctx, `SELECT COALESCE(MAX(id), 0) FROM peer_events`).Scan(&head); err != nil {
		return 0, fmt.Errorf("reading peer events head: %w", err)
	}
	return head, nil
}

// ListPeerEventsAfter returns up to limit events with id > after along with the
// current head. When after >= head (including after a recreated DB) no rows are returned.
func (s *Store) ListPeerEventsAfter(ctx context.Context, after int64, limit int) (head int64, out []PeerEventRow, err error) {
	defer func() { err = Unavailable(err) }()
	pool, err := s.Pool()
	if err != nil {
		return 0, nil, err
	}
	if err := pool.QueryRow(ctx, `SELECT COALESCE(MAX(id), 0) FROM peer_events`).Scan(&head); err != nil {
		return 0, nil, fmt.Errorf("reading peer events head: %w", err)
	}
	out = []PeerEventRow{}
	if after >= head || limit <= 0 {
		return head, out, nil
	}
	rows, err := pool.Query(ctx, `
		SELECT id, at, message
		  FROM peer_events
		 WHERE id > $1
		 ORDER BY id ASC
		 LIMIT $2`, after, limit)
	if err != nil {
		return 0, nil, fmt.Errorf("listing peer events: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var row PeerEventRow
		var raw []byte
		if err := rows.Scan(&row.ID, &row.At, &raw); err != nil {
			return 0, nil, fmt.Errorf("listing peer events: %w", err)
		}
		if err := json.Unmarshal(raw, &row.Message); err != nil {
			log.Printf("peer events: skipping malformed row %d: %v", row.ID, err)
			continue
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return 0, nil, fmt.Errorf("listing peer events: %w", err)
	}
	return head, out, nil
}
