package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ConvertTarget records a pending agent conversion riding on top of a
// session_restarts save-ready cycle. Keeping it in its own table leaves the
// restart schema untouched while surviving service restarts.
type ConvertTarget struct {
	Conversation string
	TargetAgent  string
	Anyway       bool
	CreatedAt    time.Time
}

// BeginConvert opens (or keeps idempotent) a save-ready cycle paired with a
// target agent conversion. If another active preparation is already running
// for the conversation, it refuses without modifying the cycle.
func (s *Store) BeginConvert(ctx context.Context, conversation, session, targetAgent string, anyway bool, now time.Time) error {
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var done bool
	var existing bool
	err = tx.QueryRow(ctx, `SELECT done FROM session_restarts WHERE conversation=$1 FOR UPDATE`, conversation).Scan(&done)
	switch {
	case err == nil:
		existing = true
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return err
	}

	if existing && !done {
		var curTarget string
		err = tx.QueryRow(ctx, `SELECT target_agent FROM session_converts WHERE conversation=$1 FOR UPDATE`, conversation).Scan(&curTarget)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && curTarget != targetAgent) {
			return fmt.Errorf("the conversation is already preparing for another action")
		}
		if err != nil {
			return err
		}
	}

	if _, err := tx.Exec(ctx, `INSERT INTO session_restarts (conversation, session, commanded_at, manual, finish)
		VALUES ($1,$2,$3,true,$4) ON CONFLICT (conversation) DO UPDATE SET
		session=$2, manual=true, finish=$4,
		commanded_at=CASE WHEN session_restarts.done THEN $3 ELSE session_restarts.commanded_at END,
		commanded=CASE WHEN session_restarts.done THEN false ELSE session_restarts.commanded END,
		reminded_at=CASE WHEN session_restarts.done THEN NULL ELSE session_restarts.reminded_at END,
		ready_at=CASE WHEN session_restarts.done THEN NULL ELSE session_restarts.ready_at END,
		intent=CASE WHEN session_restarts.done THEN '' ELSE session_restarts.intent END,
		attempted_at=CASE WHEN session_restarts.done THEN NULL ELSE session_restarts.attempted_at END,
		attempts=CASE WHEN session_restarts.done THEN 0 ELSE session_restarts.attempts END,
		cwd=CASE WHEN session_restarts.done THEN '' ELSE session_restarts.cwd END,
		parent=CASE WHEN session_restarts.done THEN '' ELSE session_restarts.parent END,
		recovered_session=CASE WHEN session_restarts.done THEN '' ELSE session_restarts.recovered_session END,
		done=false`, conversation, session, now, PrepareRestart); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `INSERT INTO session_converts (conversation, target_agent, anyway, created_at)
		VALUES ($1,$2,$3,$4) ON CONFLICT (conversation) DO UPDATE SET
		target_agent=$2,
		anyway=CASE WHEN $5 THEN $3 ELSE (session_converts.anyway OR $3) END,
		created_at=CASE WHEN $5 THEN $4 ELSE session_converts.created_at END`,
		conversation, targetAgent, anyway, now, !existing || done); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ConvertTargets returns all pending agent conversions keyed by conversation id.
func (s *Store) ConvertTargets(ctx context.Context) (map[string]ConvertTarget, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `SELECT conversation, target_agent, anyway, created_at FROM session_converts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ConvertTarget{}
	for rows.Next() {
		var t ConvertTarget
		if err := rows.Scan(&t.Conversation, &t.TargetAgent, &t.Anyway, &t.CreatedAt); err != nil {
			return nil, err
		}
		out[t.Conversation] = t
	}
	return out, rows.Err()
}

// ClearConvert removes the conversion target once the conversion finishes or
// its conversation closes without converting.
func (s *Store) ClearConvert(ctx context.Context, conversation string) error {
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `DELETE FROM session_converts WHERE conversation=$1`, conversation)
	return err
}

// PruneConverts drops stale conversion rows whose conversations are no longer live.
func (s *Store) PruneConverts(ctx context.Context, live []string, before time.Time) error {
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `DELETE FROM session_converts
		WHERE created_at < $1 AND NOT (conversation = ANY($2))`, before, live)
	return err
}
