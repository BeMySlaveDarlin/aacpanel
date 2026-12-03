package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// SessionStart is what a session was opened with over its project's launch,
// for itself alone; see the migrations of session_starts. Account and
// AccountContour name the account of a working contour the session was
// opened on over its binding, both empty where it took the binding's.
type SessionStart struct {
	Model          string
	Effort         string
	AccountContour string
	Account        string
}

// KeepSessionStart records the start of the session under a name, replacing
// whatever the name held. An empty start drops the row: the session under the
// name starts as the map says.
func (s *Store) KeepSessionStart(ctx context.Context, host int, session string, start SessionStart) error {
	pool, err := s.Pool()
	if err != nil {
		return err
	}
	if start == (SessionStart{}) {
		_, err = pool.Exec(ctx, `DELETE FROM session_starts WHERE host_id=$1 AND session=$2`, host, session)
		return err
	}
	_, err = pool.Exec(ctx, `INSERT INTO session_starts (host_id,session,model,effort,account_contour,account,kept_at)
		VALUES ($1,$2,$3,$4,$5,$6,now())
		ON CONFLICT (host_id,session) DO UPDATE SET model=excluded.model, effort=excluded.effort,
			account_contour=excluded.account_contour, account=excluded.account, kept_at=excluded.kept_at`,
		host, session, start.Model, start.Effort, start.AccountContour, start.Account)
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
	err = pool.QueryRow(ctx, `SELECT model,effort,account_contour,account FROM session_starts WHERE host_id=$1 AND session=$2`,
		host, session).Scan(&start.Model, &start.Effort, &start.AccountContour, &start.Account)
	if err == pgx.ErrNoRows {
		return SessionStart{}, nil
	}
	return start, err
}
