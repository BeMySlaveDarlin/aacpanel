package store

import (
	"context"
	"fmt"
	"time"
)

// MoveConversation transfers live, conversation-keyed service state from an old
// conversation to its in-process replacement after a context reset or /clear:
//   - live census rows (session_living) move to the new conversation while
//     leaving the old row archived (live = false) so history lookups still know
//     which project it belonged to; live child rows follow parent_conversation;
//   - unanswered delegated questions (parent_questions) follow the reset
//     session as parent, while unanswered questions raised by the reset child
//     itself are closed because /clear wiped their AskUserQuestion;
//   - open ask acts raised by the cleared context are withdrawn, open calls
//     and claims follow into the new conversation, and open requests of the
//     person (do, secret) stay as they are on the old conversation;
//   - active close/finalize preparation cycles (session_restarts) move to the
//     new conversation, while an active restart/reset cycle on the old
//     conversation is marked done so it does not re-trigger on the fresh context;
//   - seen marks (session_seen) carry over when the new conversation has none.
func (s *Store) MoveConversation(ctx context.Context, host int, from, to, session string, at time.Time) error {
	if from == "" || to == "" || from == to {
		return nil
	}
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())

	// Copy active session_living rows for this host to the new conversation and
	// retire the old row so reboot revival never revives the cleared context.
	if _, err := tx.Exec(ctx, `
		INSERT INTO session_living
			(host_id, boot_id, conversation, session, project_id, project, contour, config_dir, cwd,
			 transport, agent, parent, parent_conversation, outside, pause, seen_at, live)
		SELECT host_id, boot_id, $3, CASE WHEN $4 <> '' THEN $4 ELSE session END,
		       project_id, project, contour, config_dir, cwd,
		       transport, agent, parent, parent_conversation, outside, pause, greatest(seen_at, $5), true
		FROM session_living
		WHERE host_id = $1 AND conversation = $2 AND live
		ON CONFLICT (host_id, boot_id, conversation) DO UPDATE SET
			session = excluded.session,
			project_id = excluded.project_id,
			project = excluded.project,
			contour = excluded.contour,
			config_dir = excluded.config_dir,
			cwd = excluded.cwd,
			transport = excluded.transport,
			agent = excluded.agent,
			parent = excluded.parent,
			parent_conversation = excluded.parent_conversation,
			outside = excluded.outside,
			pause = excluded.pause,
			seen_at = excluded.seen_at,
			live = true`,
		host, from, to, session, at); err != nil {
		return fmt.Errorf("moving live record from %s to %s: %w", from, to, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE session_living SET live = false WHERE host_id = $1 AND conversation = $2 AND live`, host, from); err != nil {
		return fmt.Errorf("retiring live record %s: %w", from, err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE session_living
		SET parent_conversation = $3,
		    parent = CASE WHEN $4 <> '' THEN $4 ELSE parent END
		WHERE host_id = $1 AND parent_conversation = $2 AND live`,
		host, from, to, session); err != nil {
		return fmt.Errorf("updating live child records from %s to %s: %w", from, to, err)
	}

	// Unanswered delegated questions follow when this session is the parent of
	// a still-live child; questions raised by this cleared conversation itself
	// were wiped by /clear and are closed rather than moved into the new context.
	if _, err := tx.Exec(ctx, `UPDATE parent_questions SET parent = $2 WHERE parent = $1 AND NOT answered`, from, to); err != nil {
		return fmt.Errorf("moving parent questions for parent %s: %w", from, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE parent_questions SET answered = true WHERE conversation = $1 AND NOT answered`, from); err != nil {
		return fmt.Errorf("closing parent questions for cleared conversation %s: %w", from, err)
	}

	// Open ask acts belong to the cleared context's AskUserQuestion and are
	// withdrawn by the reset. Open calls and claims follow into the fresh
	// conversation; open requests of the person (do, secret) stay as they are.
	if _, err := tx.Exec(ctx, `
		UPDATE acts SET state = 'withdrawn', closed_at = $2, answered_by = 'reset'
		WHERE conversation = $1 AND kind = 'ask' AND state IN ('open', 'failed')`,
		from, at); err != nil {
		return fmt.Errorf("withdrawing ask acts for cleared conversation %s: %w", from, err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE acts SET conversation = $2,
		    session = CASE WHEN $3 <> '' THEN $3 ELSE session END
		WHERE conversation = $1 AND kind IN ('call', 'claim') AND state IN ('open', 'failed')`,
		from, to, session); err != nil {
		return fmt.Errorf("moving open calls and claims from %s to %s: %w", from, to, err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE acts SET peer_conversation = $2,
		    peer = CASE WHEN $3 <> '' THEN $3 ELSE peer END
		WHERE peer_conversation = $1 AND kind = 'claim' AND state = 'open'`,
		from, to, session); err != nil {
		return fmt.Errorf("moving open claims for peer %s: %w", from, err)
	}

	// An active close or finalize cycle follows the live session; an active
	// restart or reset cycle on the old conversation has achieved its clear.
	if _, err := tx.Exec(ctx, `
		UPDATE session_restarts r
		SET conversation = $2,
		    session = CASE WHEN $3 <> '' THEN $3 ELSE r.session END
		WHERE r.conversation = $1 AND NOT r.done AND r.finish IN ('close', 'finalize')
		  AND NOT EXISTS (SELECT 1 FROM session_restarts existing WHERE existing.conversation = $2)`,
		from, to, session); err != nil {
		return fmt.Errorf("moving preparation cycle from %s to %s: %w", from, to, err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE session_restarts SET done = true, attempted_at = NULL
		WHERE conversation = $1 AND NOT done AND finish IN ('restart', 'reset')`,
		from); err != nil {
		return fmt.Errorf("finishing restart cycle %s: %w", from, err)
	}

	// Carry over the seen timestamp when the new conversation has not been seen yet.
	if _, err := tx.Exec(ctx, `
		INSERT INTO session_seen (conversation, seen_at)
		SELECT $2, seen_at FROM session_seen WHERE conversation = $1
		ON CONFLICT (conversation) DO NOTHING`,
		from, to); err != nil {
		return fmt.Errorf("moving seen mark from %s to %s: %w", from, to, err)
	}

	return tx.Commit(ctx)
}
