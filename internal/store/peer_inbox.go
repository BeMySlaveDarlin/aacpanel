package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// PeerInboxMessage is one queued letter waiting in an external peer's inbox.
type PeerInboxMessage struct {
	ID      int64      `json:"id"`
	From    string     `json:"from"`
	Contour string     `json:"contour"`
	Project string     `json:"project"`
	At      time.Time  `json:"at"`
	Subject string     `json:"subject"`
	Text    string     `json:"text"`
	Claim   string     `json:"claim"`
	Expects string     `json:"expects"`
	Due     *time.Time `json:"due"`
	Re      string     `json:"re"`
	Outcome string     `json:"outcome"`
}

// PeerInboxEntry carries the fields written when queueing a letter for a peer.
type PeerInboxEntry struct {
	Peer      string
	From      string
	Contour   string
	Project   string
	Subject   string
	Text      string
	Claim     string
	Expects   string
	Due       *time.Time
	Re        string
	Outcome   string
	MessageID string
	// RecordContact, when true, upserts (Peer, From) into peer_contacts in the
	// same transaction so the peer can reply after acknowledging the inbox.
	RecordContact bool
	// ContactAt sets the timestamp stored in peer_contacts when RecordContact
	// is true; zero uses the current UTC time.
	ContactAt time.Time
}

// EnqueuePeerInbox stores a letter in the named peer's durable inbox. When
// MessageID is set and that (peer, message_id) pair was already delivered,
// it returns 0, nil so claim reminders stay idempotent without dropping real
// letters that share no message_id.
func (s *Store) EnqueuePeerInbox(ctx context.Context, entry PeerInboxEntry) (id int64, err error) {
	defer func() { err = Unavailable(err) }()
	peer := strings.TrimSpace(entry.Peer)
	from := strings.TrimSpace(entry.From)
	if peer == "" || from == "" || strings.TrimSpace(entry.Text) == "" {
		return 0, badRequest("peer, sender, and message text are required")
	}
	pool, err := s.Pool()
	if err != nil {
		return 0, err
	}
	var msgID *string
	if entry.MessageID != "" {
		msgID = &entry.MessageID
	}
	const insertInboxSQL = `
		INSERT INTO peer_inbox (
			peer, from_name, contour, project, subject, body,
			claim_id, expects, due_at, re_id, outcome, message_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (peer, message_id) WHERE message_id IS NOT NULL DO NOTHING
		RETURNING id
	`
	if !entry.RecordContact {
		err = pool.QueryRow(ctx, insertInboxSQL,
			peer, from, entry.Contour, entry.Project, entry.Subject, entry.Text,
			entry.Claim, entry.Expects, entry.Due, entry.Re, entry.Outcome, msgID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		return id, nil
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	err = tx.QueryRow(ctx, insertInboxSQL,
		peer, from, entry.Contour, entry.Project, entry.Subject, entry.Text,
		entry.Claim, entry.Expects, entry.Due, entry.Re, entry.Outcome, msgID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	at := entry.ContactAt
	if at.IsZero() {
		at = time.Now().UTC()
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO peer_contacts (peer, session_name, last_message_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (peer, session_name) DO UPDATE
		SET last_message_at = GREATEST(peer_contacts.last_message_at, EXCLUDED.last_message_at)
	`, peer, from, at); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return id, nil
}

// PeerInbox lists up to limit unacknowledged messages queued for peer in FIFO
// arrival order. An empty inbox returns a non-nil empty slice.
func (s *Store) PeerInbox(ctx context.Context, peer string, limit int) (msgs []PeerInboxMessage, err error) {
	defer func() { err = Unavailable(err) }()
	peer = strings.TrimSpace(peer)
	if peer == "" {
		return nil, badRequest("peer name is required")
	}
	if limit <= 0 {
		limit = 100
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT id, from_name, contour, project, created_at, subject, body,
		       claim_id, expects, due_at, re_id, outcome
		FROM peer_inbox
		WHERE peer = $1
		ORDER BY id ASC
		LIMIT $2
	`, peer, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	msgs = make([]PeerInboxMessage, 0)
	for rows.Next() {
		var m PeerInboxMessage
		if err := rows.Scan(&m.ID, &m.From, &m.Contour, &m.Project, &m.At, &m.Subject, &m.Text,
			&m.Claim, &m.Expects, &m.Due, &m.Re, &m.Outcome); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return msgs, nil
}

// AckPeerInbox deletes acknowledged messages belonging to peer and ignores IDs
// that do not exist or belong to another peer.
func (s *Store) AckPeerInbox(ctx context.Context, peer string, ids []int64) (deleted int64, err error) {
	defer func() { err = Unavailable(err) }()
	peer = strings.TrimSpace(peer)
	if peer == "" {
		return 0, badRequest("peer name is required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return 0, err
	}
	tag, err := pool.Exec(ctx, `DELETE FROM peer_inbox WHERE peer = $1 AND id = ANY($2)`, peer, ids)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// PeerContacts returns the set of session names that have written to peer after
// since, independent of whether their inbox letters were acknowledged.
func (s *Store) PeerContacts(ctx context.Context, peer string, since time.Time) (contacts map[string]bool, err error) {
	defer func() { err = Unavailable(err) }()
	peer = strings.TrimSpace(peer)
	if peer == "" {
		return nil, badRequest("peer name is required")
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT session_name
		FROM peer_contacts
		WHERE peer = $1 AND last_message_at > $2
	`, peer, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	contacts = make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		contacts[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return contacts, nil
}
