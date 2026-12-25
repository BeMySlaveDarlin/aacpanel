package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// AccountSeen is a conversation the census found running on the home of an
// account of the map, under the name of its session.
type AccountSeen struct {
	Conversation string
	Session      string
	AccountID    int
}

// KeepAccountSpans records that each conversation ran on its account from at
// to until, the census's moment and one census period past it. While a
// conversation stays on the same account under the same session name inside
// the same UTC hour, until advances at most once a minute; repeated and late
// snapshots write nothing. A conversation found on another account starts a
// span there, and the one it left keeps the hours it ran on the old account,
// so the old account is still told what that conversation spent of its window.
func (s *Store) KeepAccountSpans(ctx context.Context, at, until time.Time, seen []AccountSeen) error {
	if len(seen) == 0 {
		return nil
	}
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	batch := &pgx.Batch{}
	for _, row := range seen {
		// Subtract one microsecond before truncating to UTC hour so an exact
		// boundary like 10:00:00 stays in hour 09:00, matching usageq.go's
		// strict a.until > u.bucket check. Guard INSERT against latest rather
		// than grown so a throttled update never inserts a duplicate span.
		batch.Queue(`
			WITH latest AS (
				SELECT since, until, account_id, session
				  FROM account_spans
				 WHERE conversation = $1
				 ORDER BY until DESC, since DESC
				 LIMIT 1
			), grown AS (
				UPDATE account_spans s
				   SET until = $5, session = $2
				  FROM latest l
				 WHERE s.conversation = $1
				   AND s.since = l.since
				   AND l.account_id = $3
				   AND $5 > l.until
				   AND (
				       s.session <> $2
				       OR $5 - l.until >= interval '1 minute'
				       OR date_trunc('hour', $5 - interval '1 microsecond', 'UTC')
				          > date_trunc('hour', l.until - interval '1 microsecond', 'UTC')
				   )
				RETURNING 1
			)
			INSERT INTO account_spans (conversation, session, account_id, since, until)
			SELECT $1, $2, $3, $4, $5
			 WHERE NOT EXISTS (SELECT 1 FROM latest)
			    OR EXISTS (SELECT 1 FROM latest l WHERE l.account_id <> $3 AND $5 > l.until)
			ON CONFLICT (conversation, since) DO NOTHING`,
			row.Conversation, row.Session, row.AccountID, at.UTC(), until.UTC())
	}
	if err := pool.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("the spans of the accounts were not kept: %w", Unavailable(err))
	}
	return nil
}

// AccountSession is what the spans say of a conversation of an account: the
// session it ran under there, and the account the session runs on now where
// that is another one, with the time it went there.
type AccountSession struct {
	Name    string
	MovedTo string
	MovedAt time.Time
}

// AccountSessions tells the conversations of an account their sessions: the
// name each last ran under on the account, and where the session under that
// name went since, by the latest span of any conversation of the name. A
// conversation never seen on the account is not in the answer.
func (s *Store) AccountSessions(ctx context.Context, account int, conversations []string) (map[string]AccountSession, error) {
	out := map[string]AccountSession{}
	if len(conversations) == 0 {
		return out, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT c.conversation, own.session, coalesce(moved.name, ''), moved.since
		  FROM unnest($2::text[]) c(conversation)
		  JOIN accounts self ON self.id = $1
		  JOIN LATERAL (
		       SELECT session FROM account_spans
		        WHERE conversation = c.conversation AND account_id = $1
		        ORDER BY until DESC LIMIT 1
		  ) own ON true
		  LEFT JOIN LATERAL (
		       SELECT a.name, s.since, s.account_id
		         FROM account_spans s JOIN accounts a ON a.id = s.account_id
		        WHERE own.session <> '' AND s.session = own.session
		          AND a.agent = self.agent
		        ORDER BY s.until DESC LIMIT 1
		  ) moved ON moved.account_id <> $1`, account, conversations)
	if err != nil {
		return nil, fmt.Errorf("the sessions of the account: %w", Unavailable(err))
	}
	defer rows.Close()
	for rows.Next() {
		var conversation string
		var row AccountSession
		var at *time.Time
		if err := rows.Scan(&conversation, &row.Name, &row.MovedTo, &at); err != nil {
			return nil, fmt.Errorf("the sessions of the account: %w", Unavailable(err))
		}
		if at != nil {
			row.MovedAt = *at
		}
		out[conversation] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("the sessions of the account: %w", Unavailable(err))
	}
	return out, nil
}

// LatestConversationSessions returns the latest non-empty session name recorded
// in account_spans for each conversation, across accounts.
func (s *Store) LatestConversationSessions(ctx context.Context, conversations []string) (map[string]string, error) {
	out := map[string]string{}
	if len(conversations) == 0 {
		return out, nil
	}
	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT c.conversation, last.session
		  FROM unnest($1::text[]) c(conversation)
		  JOIN LATERAL (
		       SELECT session FROM account_spans
		        WHERE conversation = c.conversation AND session <> ''
		        ORDER BY until DESC LIMIT 1
		  ) last ON true`, conversations)
	if err != nil {
		return nil, fmt.Errorf("conversation session names: %w", Unavailable(err))
	}
	defer rows.Close()
	for rows.Next() {
		var conv, name string
		if err := rows.Scan(&conv, &name); err != nil {
			return nil, fmt.Errorf("conversation session names: %w", Unavailable(err))
		}
		out[conv] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("conversation session names: %w", Unavailable(err))
	}
	return out, nil
}
