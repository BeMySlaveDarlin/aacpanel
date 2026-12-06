package rules

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const tokenSource = "account.token_days"

// tokens measures the days left to the term of the token of every claude
// account on its token, as the map keeps it, by the account: a token put
// anew moves the term of the account away, and the alert closes.
func (e *Engine) tokens(ctx context.Context, pool *pgxpool.Pool, rule Rule, now time.Time) ([]measurement, error) {
	rows, err := pool.Query(ctx, `
		SELECT p.name, a.name, a.token_until
		FROM accounts a JOIN profiles p ON p.id = a.profile_id
		WHERE a.auth = 'token' AND a.token_print <> ''
		ORDER BY p.name, a.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []measurement
	for rows.Next() {
		var contour, account string
		var until time.Time
		if err := rows.Scan(&contour, &account, &until); err != nil {
			return nil, err
		}
		name := contour + "/" + account
		if rule.Target != nil && *rule.Target != "" && *rule.Target != name {
			continue
		}
		days := until.Sub(now).Hours() / 24
		out = append(out, measurement{subject: name, subjectName: name,
			last: days, held: rule.Match(days), recovered: !rule.Match(days)})
	}
	return out, rows.Err()
}
