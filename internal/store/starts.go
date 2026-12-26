package store

import (
	"context"

	"github.com/jackc/pgx/v5"

	"aacpanel/internal/schema"
)

// SessionStart is what a session was opened with over its project's launch,
// for itself alone; see the migrations of session_starts. Agent scopes the
// override so one agent's start is never laid over another. Account and
// AccountContour name the account of a working contour the session was
// opened on over its binding, both empty where it took the binding's.
type SessionStart struct {
	Agent          string
	Model          string
	Effort         string
	AccountContour string
	Account        string
}

// Empty reports whether the start holds no override over the project's map.
func (s SessionStart) Empty() bool {
	return s.Model == "" && s.Effort == "" && s.Account == ""
}

// KeepSessionStart records the start of the session under a name, replacing
// whatever the name held. An empty start drops the row: the session under the
// name starts as the map says.
func (s *Store) KeepSessionStart(ctx context.Context, host int, session string, start SessionStart) error {
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	if start.Empty() {
		_, err = pool.Exec(ctx, `DELETE FROM session_starts WHERE host_id=$1 AND session=$2`, host, session)
		return err
	}
	agent := start.Agent
	if agent == "" {
		agent = schema.AgentClaude
	}
	_, err = pool.Exec(ctx, `INSERT INTO session_starts (host_id,session,agent,model,effort,account_contour,account,kept_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,now())
		ON CONFLICT (host_id,session) DO UPDATE SET agent=excluded.agent, model=excluded.model, effort=excluded.effort,
			account_contour=excluded.account_contour, account=excluded.account, kept_at=excluded.kept_at`,
		host, session, agent, start.Model, start.Effort, start.AccountContour, start.Account)
	return err
}

// SessionStartOf returns the start recorded under a name, empty when there is
// none.
func (s *Store) SessionStartOf(ctx context.Context, host int, session string) (SessionStart, error) {
	pool, err := s.Pool()
	if err != nil {
		return SessionStart{}, err
	}
	var start SessionStart
	err = pool.QueryRow(ctx, `SELECT agent,model,effort,account_contour,account FROM session_starts WHERE host_id=$1 AND session=$2`,
		host, session).Scan(&start.Agent, &start.Model, &start.Effort, &start.AccountContour, &start.Account)
	if err == pgx.ErrNoRows {
		return SessionStart{}, nil
	}
	return start, err
}

// MoveSessionStart transfers a saved start when a session comes back under a
// new address, such as a Codex thread replacement.
func (s *Store) MoveSessionStart(ctx context.Context, host int, from, to string) error {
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
	defer tx.Rollback(ctx)
	var start SessionStart
	err = tx.QueryRow(ctx, `DELETE FROM session_starts WHERE host_id=$1 AND session=$2
		RETURNING agent,model,effort,account_contour,account`, host, from).
		Scan(&start.Agent, &start.Model, &start.Effort, &start.AccountContour, &start.Account)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO session_starts (host_id,session,agent,model,effort,account_contour,account,kept_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,now())
		ON CONFLICT (host_id,session) DO UPDATE SET agent=excluded.agent, model=excluded.model, effort=excluded.effort,
			account_contour=excluded.account_contour, account=excluded.account, kept_at=excluded.kept_at`,
		host, to, start.Agent, start.Model, start.Effort, start.AccountContour, start.Account); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
