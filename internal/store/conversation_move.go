package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// The reasons a session goes on in another conversation, as session_switches
// keeps them and the feed names them.
const (
	SwitchRestart = "restart"
	SwitchReset   = "reset"
	SwitchConvert = "convert"
	SwitchMove    = "move"
	SwitchClear   = "clear"
)

// PreviousConversation is the conversation another one took over from: when it
// was replaced and by what, the reason empty where nobody recorded it.
type PreviousConversation struct {
	Conversation string
	At           time.Time
	Reason       string
}

// Previous finds the conversation this one took over from, nil where it began
// by itself.
func (s *Store) Previous(ctx context.Context, host int, conversation string) (*PreviousConversation, error) {
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	var p PreviousConversation
	err = pool.QueryRow(ctx, `
		SELECT from_conversation, switched_at, reason FROM session_switches
		WHERE host_id = $1 AND to_conversation = $2
		ORDER BY switched_at DESC LIMIT 1`, host, conversation).Scan(&p.Conversation, &p.At, &p.Reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the conversation before %s: %w", conversation, Unavailable(err))
	}
	return &p, nil
}

// recordSwitch keeps the pair of a handover and reports whether it changed
// anything. A healed pair knows no reason, and the census can heal a switch
// while the reply of its action is still on the way: the action then adds the
// reason to the pair it finds.
func recordSwitch(ctx context.Context, tx pgx.Tx, host int, from, to, reason string, at time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO session_switches (host_id, from_conversation, to_conversation, switched_at, reason)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (host_id, from_conversation, to_conversation) DO UPDATE SET reason = excluded.reason
		WHERE session_switches.reason = '' AND excluded.reason <> ''`,
		host, from, to, at, reason)
	if err != nil {
		return false, fmt.Errorf("recording switch %s -> %s: %w", from, to, err)
	}
	return tag.RowsAffected() > 0, nil
}

// MoveConversation transfers live, conversation-keyed service state from an old
// conversation to its in-process replacement after a context reset or /clear:
//   - live census rows (session_living) move to the new conversation while
//     leaving the old row archived (live = false) so history lookups still know
//     which project it belonged to; live child rows follow parent_conversation;
//   - unanswered delegated questions (parent_questions) follow the reset
//     session as parent, while unanswered questions raised by the reset child
//     itself are closed because /clear wiped their AskUserQuestion;
//   - open ask acts raised by the cleared context are withdrawn, while open
//     or failed requests of the person (do, secret), chains with an
//     undelivered summary notice, unseen calls, and open claims follow into
//     the new conversation;
//   - active close, finalize and convert preparation cycles (session_restarts,
//     plus session_converts for convert) move to the new conversation, while an
//     active restart/reset cycle on the old conversation is marked done so it
//     does not re-trigger on the fresh context;
//   - seen marks (session_seen) carry over when the new conversation has none;
//   - the switch is recorded persistently in session_switches with its reason,
//     so census healing does not replay the transfer after a service restart.
func (s *Store) MoveConversation(ctx context.Context, host int, from, to, session, reason string, at time.Time) error {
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

	if err := moveConversationTx(ctx, tx, host, from, to, session, at); err != nil {
		return err
	}
	if _, err := recordSwitch(ctx, tx, host, from, to, reason, at); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MoveActs transfers live act state from a replaced conversation to its
// replacement after a restart or conversion: open ask acts are withdrawn under
// reason, while open or failed requests (do, secret), chains with an
// undelivered summary notice, unseen calls, and open claims follow to the new
// conversation and session name. The pair is recorded with them. Healing never
// waits for such a pair: it repairs a switch inside one process, and the
// conversation a restart or a conversion ends in was started by a new one.
func (s *Store) MoveActs(ctx context.Context, host int, from, to, session, reason string, at time.Time) error {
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

	if err := moveActsTx(ctx, tx, from, to, session, reason, at); err != nil {
		return err
	}
	if _, err := recordSwitch(ctx, tx, host, from, to, reason, at); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func moveActsTx(ctx context.Context, tx pgx.Tx, from, to, session, askReason string, at time.Time) error {
	// Open ask acts belong to the replaced context's AskUserQuestion and are
	// withdrawn rather than moved. Open or failed requests of the person (do,
	// secret), chains with an undelivered summary notice, unseen calls, and
	// open claims follow the session into its replacement conversation.
	if _, err := tx.Exec(ctx, `
		UPDATE acts SET state = 'withdrawn', closed_at = $2, answered_by = $3
		WHERE conversation = $1 AND kind = 'ask' AND state IN ('open', 'failed')`,
		from, at, askReason); err != nil {
		return fmt.Errorf("withdrawing ask acts for replaced conversation %s: %w", from, err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE acts SET conversation = $2,
		    session = CASE WHEN $3 <> '' THEN $3 ELSE session END
		WHERE conversation = $1
		  AND kind IN ('do', 'secret', 'call', 'claim')
		  AND (state IN ('open', 'failed') OR (kind = 'do' AND notice IS NOT NULL))`,
		from, to, session); err != nil {
		return fmt.Errorf("moving open acts from %s to %s: %w", from, to, err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE acts SET peer_conversation = $2,
		    peer = CASE WHEN $3 <> '' THEN $3 ELSE peer END,
		    peer_seen_at = greatest(coalesce(peer_seen_at, created_at), $4)
		WHERE peer_conversation = $1 AND kind = 'claim' AND state = 'open'`,
		from, to, session, at); err != nil {
		return fmt.Errorf("moving open claims for peer %s to %s: %w", from, to, err)
	}
	return nil
}

// HealConversationSwitch idempotently repairs pauses and conversation-keyed
// rows when a live holder reports SwitchedFrom after a late or interrupted
// reset whose executor reply did not reach doAction. Handled switches persist
// in session_switches across service restarts, and from is never touched if it
// already ran again after the switch.
func (s *Store) HealConversationSwitch(ctx context.Context, host int, from, to, session string, switchedAt, at time.Time) (bool, error) {
	if from == "" || to == "" || from == to {
		return false, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return false, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.Background())

	recordedAt := at
	if !switchedAt.IsZero() {
		recordedAt = switchedAt
	}
	fresh, err := recordSwitch(ctx, tx, host, from, to, "", recordedAt)
	if err != nil {
		return false, err
	}
	if !fresh {
		return false, tx.Commit(ctx)
	}

	ranAfter, err := conversationRanAfterSwitch(ctx, tx, host, from, to, switchedAt)
	if err != nil {
		return false, err
	}
	if ranAfter {
		return false, tx.Commit(ctx)
	}

	if _, err := tx.Exec(ctx, passPauseOwnersSQL, host, from, to, session, at); err != nil {
		return false, fmt.Errorf("moving paused children from %s to %s: %w", from, to, err)
	}
	if err := moveConversationTx(ctx, tx, host, from, to, session, at); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func conversationRanAfterSwitch(ctx context.Context, tx pgx.Tx, host int, from, to string, switchedAt time.Time) (bool, error) {
	var ran bool
	if !switchedAt.IsZero() {
		err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM session_living WHERE host_id = $1 AND conversation = $2 AND seen_at > $3
			) OR EXISTS (
				SELECT 1 FROM session_restarts WHERE conversation = $2 AND commanded_at > $3
			) OR EXISTS (
				SELECT 1 FROM acts WHERE conversation = $2 AND created_at > $3
			)`, host, from, switchedAt).Scan(&ran)
		return ran, err
	}
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM session_living f
			WHERE f.host_id = $1 AND f.conversation = $2
			  AND f.seen_at >= (SELECT min(t.seen_at) FROM session_living t WHERE t.host_id = $1 AND t.conversation = $3)
		)`, host, from, to).Scan(&ran)
	return ran, err
}

func moveConversationTx(ctx context.Context, tx pgx.Tx, host int, from, to, session string, at time.Time) error {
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

	if err := moveActsTx(ctx, tx, from, to, session, "reset", at); err != nil {
		return err
	}

	// An active close, finalize or convert cycle follows the live session; an
	// active restart or reset cycle on the old conversation has achieved its clear.
	if _, err := tx.Exec(ctx, `
		UPDATE session_restarts r
		SET conversation = $2,
		    session = CASE WHEN $3 <> '' THEN $3 ELSE r.session END
		WHERE r.conversation = $1 AND NOT r.done AND r.finish IN ('close', 'finalize', 'convert')
		  AND NOT EXISTS (SELECT 1 FROM session_restarts existing WHERE existing.conversation = $2)`,
		from, to, session); err != nil {
		return fmt.Errorf("moving preparation cycle from %s to %s: %w", from, to, err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE session_converts c
		SET conversation = $2
		WHERE c.conversation = $1
		  AND EXISTS (
			SELECT 1 FROM session_restarts r
			WHERE r.conversation = $2 AND NOT r.done AND r.finish = 'convert'
		  )
		  AND NOT EXISTS (SELECT 1 FROM session_converts existing WHERE existing.conversation = $2)`,
		from, to); err != nil {
		return fmt.Errorf("moving conversion target from %s to %s: %w", from, to, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM session_converts WHERE conversation = $1`, from); err != nil {
		return fmt.Errorf("dropping previous conversion target %s: %w", from, err)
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
	return nil
}
