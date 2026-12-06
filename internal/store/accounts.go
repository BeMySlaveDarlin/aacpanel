package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/contours"
)

// Account is a sign-in of an agent in a working contour. Its home lies on the
// host under the panel's root by the contour's name, the agent and its own
// name, which is why neither of the two names changes while it is there.
type Account struct {
	ID        int    `json:"id"`
	ProfileID int    `json:"profileId"`
	Agent     string `json:"agent"`
	Name      string `json:"name"`
	// Pool is the label of the office the account belongs to; empty is none.
	Pool      string `json:"pool"`
	Sort      int    `json:"sort"`
	CreatedAt int64  `json:"createdAt"`
	// Auth is what a claude account runs on: AuthHome, the sign-in of its
	// home, or AuthToken, the token claude setup-token printed, which the
	// host keeps and the map does not. Token is the token the host keeps,
	// nil where it keeps none: its sessions do not start then.
	Auth  string        `json:"auth"`
	Token *AccountToken `json:"token,omitempty"`

	// Limits is the account's row of the subscription limits as the collector
	// last read them in its home on the host, absent where it read none; the
	// map does not keep it.
	Limits json.RawMessage `json:"limits,omitempty"`
	// SignedIn says whether the home of the account holds a sign-in of its
	// agent, and Who names who signed in where the agent keeps that beside
	// the sign-in, as the collector last read the home; absent where it read
	// none. The map does not keep them.
	SignedIn *bool  `json:"signedIn,omitempty"`
	Who      string `json:"who,omitempty"`
	// Probe is how the last probe of the limits went on the token of an
	// account on its token, as the collector last read it: SignedIn says
	// whether claude took the token. The map does not keep it.
	Probe *TokenProbe `json:"tokenProbe,omitempty"`
}

// The kinds of sign-in of an account.
const (
	AuthHome  = accounttoken.Home
	AuthToken = accounttoken.Token
)

// AccountToken is what the map keeps of the token of an account: its print,
// when it was put and until when it is good, in Unix seconds.
type AccountToken struct {
	Print string `json:"print"`
	At    int64  `json:"at"`
	Until int64  `json:"until"`
}

// TokenProbe is when the last probe on the token of an account ran and why
// claude did not take the token, where it did not.
type TokenProbe struct {
	At    int64  `json:"at"`
	Error string `json:"error,omitempty"`
}

// TokenLife is how long a token is good for unless said otherwise: the year
// a token of claude setup-token lives.
const TokenLife = 365 * 24 * time.Hour

// AccountEdit holds the fields of an account that can be set: all of them
// when it is created, the pool and the place after.
type AccountEdit struct {
	Agent *string `json:"agent"`
	Name  *string `json:"name"`
	Pool  *string `json:"pool"`
	Sort  *int    `json:"sort"`
	// Auth takes an account back to the sign-in of its home, or makes a new
	// claude account on a token with none yet: the token is put by a call of
	// its own, never set here. TokenUntil is until when the
	// token the account holds is good, in Unix seconds.
	Auth       *string `json:"auth"`
	TokenUntil *int64  `json:"tokenUntil"`
}

// The levels of the map an account is bound on.
const (
	BindContour = "contour"
	BindGroup   = "group"
	BindProject = "project"
)

// bindColumn is the column of account_bindings naming the entry of a level.
var bindColumn = map[string]string{BindContour: "profile_id", BindGroup: "group_id", BindProject: "project_id"}

// AccountBinding says which account the sessions of an agent start on, for
// a contour, a group or a project.
type AccountBinding struct {
	ID        int    `json:"id"`
	Agent     string `json:"agent"`
	AccountID int    `json:"accountId"`
	Level     string `json:"level"`
	TargetID  int    `json:"targetId"`
}

const poolMax = 200

const accountCols = `id, profile_id, agent, name, pool, sort, created_at, auth, token_print, token_at, token_until`

func scanAccount(r pgx.CollectableRow) (Account, error) {
	var a Account
	var created time.Time
	var print string
	var at, until *time.Time
	err := r.Scan(&a.ID, &a.ProfileID, &a.Agent, &a.Name, &a.Pool, &a.Sort, &created, &a.Auth, &print, &at, &until)
	a.CreatedAt = created.Unix()
	if err == nil && print != "" && at != nil && until != nil {
		a.Token = &AccountToken{Print: print, At: at.Unix(), Until: until.Unix()}
	}
	return a, err
}

// accountFields are what the journal keeps of an account: of its token the
// print and the term, never the token, which the map does not hold.
func accountFields(a Account) map[string]any {
	fields := map[string]any{"name": a.Name, "agent": a.Agent, "pool": a.Pool, "contour": float64(a.ProfileID),
		"auth": a.Auth}
	if a.Token != nil {
		fields["token"] = a.Token.Print
		fields["tokenUntil"] = time.Unix(a.Token.Until, 0).UTC().Format(time.DateOnly)
	}
	return fields
}

func bindingFields(b AccountBinding) map[string]any {
	return map[string]any{"agent": b.Agent, "account": float64(b.AccountID), b.Level: float64(b.TargetID)}
}

func checkAgent(agent string) error {
	if !contourhome.Known(agent) {
		return badRequest("agent %q has no accounts of working contours", agent)
	}
	return nil
}

func checkPool(pool *string) (*string, error) {
	if pool == nil {
		return nil, nil
	}
	v := strings.TrimSpace(*pool)
	if len([]rune(v)) > poolMax {
		return nil, badRequest("the pool is longer than %d characters", poolMax)
	}
	return &v, nil
}

// CreateAccount adds an account to a contour and returns it with the
// contour's name, which its home lies under. The personal contour has none,
// and a contour whose name is no directory has nowhere to keep them.
func (s *Store) CreateAccount(ctx context.Context, profileID int, e AccountEdit) (a Account, contour string, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return a, "", err
	}
	if e.Agent == nil {
		return a, "", badRequest("the agent of the account is not set")
	}
	if err := checkAgent(*e.Agent); err != nil {
		return a, "", err
	}
	if e.Name == nil {
		return a, "", badRequest("the account name is not set")
	}
	if err := contourhome.Name(*e.Name); err != nil {
		return a, "", badRequest("%v", err)
	}
	label, err := checkPool(e.Pool)
	if err != nil {
		return a, "", err
	}
	if label == nil {
		label = new(string)
	}
	auth := AuthHome
	if e.Auth != nil {
		auth = *e.Auth
	}
	switch {
	case auth != AuthHome && auth != AuthToken:
		return a, "", badRequest("an account runs on the sign-in of its home or on a token, not on %q", auth)
	case auth == AuthToken && *e.Agent != accounttoken.Agent:
		return a, "", badRequest("only an account of %s runs on a token, not one of %s", accounttoken.Agent, *e.Agent)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return a, "", err
	}
	defer tx.Rollback(ctx)

	if err := tx.QueryRow(ctx, `SELECT name FROM profiles WHERE id = $1 FOR SHARE`, profileID).Scan(&contour); err != nil {
		return a, "", missing(err, "there is no profile %d", profileID)
	}
	if contour == contours.Personal {
		return a, "", badRequest("the personal contour has no accounts: its agents keep their sign-in in their own homes")
	}
	if err := contourhome.Name(contour); err != nil {
		return a, "", badRequest("contour %q holds no accounts under this name — %v", contour, err)
	}
	a, err = scanAccount(rowOnly{tx.QueryRow(ctx, `
		INSERT INTO accounts (profile_id, agent, name, pool, sort, auth)
		VALUES ($1, $2, $3, $4, COALESCE($5, (SELECT COALESCE(MAX(sort), -1) + 1 FROM accounts WHERE profile_id = $1 AND agent = $2)), $6)
		RETURNING `+accountCols, profileID, *e.Agent, *e.Name, *label, e.Sort, auth)})
	if err != nil {
		return a, "", accountNameTaken(err)
	}
	if _, err := journal(ctx, tx, journalRow{entity: journalAccount, id: a.ID, name: a.Name, op: OpCreate,
		changes: changesOf(nil, normalized(accountFields(a)))}); err != nil {
		return Account{}, "", err
	}
	return a, contour, tx.Commit(ctx)
}

// UpdateAccount changes the pool and the place of an account. Its name is
// the name of its home, which the live sessions of the account hold as their
// own: it is not changed.
func (s *Store) UpdateAccount(ctx context.Context, id int, e AccountEdit) (a Account, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return a, err
	}
	if e.Name != nil || e.Agent != nil {
		return a, badRequest("the name and the agent of an account are those of its home on the host, " +
			"where its live sessions run: they are not changed — add another account instead")
	}
	if e.Auth != nil {
		return a, badRequest("what an account runs on changes with its token on the host, not with the map alone")
	}
	label, err := checkPool(e.Pool)
	if err != nil {
		return a, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return a, err
	}
	defer tx.Rollback(ctx)

	before, err := scanAccount(rowOnly{tx.QueryRow(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = $1 FOR UPDATE`, id)})
	if err != nil {
		return a, missing(err, "there is no account %d", id)
	}
	var until *time.Time
	if e.TokenUntil != nil {
		if before.Token == nil {
			return a, badRequest("account %q holds no token to set the term of", before.Name)
		}
		t := time.Unix(*e.TokenUntil, 0)
		if !t.After(time.Unix(before.Token.At, 0)) {
			return a, badRequest("the token of account %q is good until after it was put, not before", before.Name)
		}
		until = &t
	}
	a, err = scanAccount(rowOnly{tx.QueryRow(ctx, `
		UPDATE accounts SET pool = COALESCE($2, pool), sort = COALESCE($3, sort), token_until = COALESCE($4, token_until)
		WHERE id = $1 RETURNING `+accountCols, id, label, e.Sort, until)})
	if err != nil {
		return a, err
	}
	if changes := changesOf(normalized(accountFields(before)), normalized(accountFields(a))); len(changes) > 0 {
		if _, err := journal(ctx, tx, journalRow{entity: journalAccount, id: a.ID, name: a.Name, op: OpUpdate,
			changes: changes}); err != nil {
			return Account{}, err
		}
	}
	return a, tx.Commit(ctx)
}

// PutAccountToken puts on the map that the claude account runs on a token
// the host has just taken: the print of the token, put now and good until
// the term given, or for TokenLife where none is. A token put again starts
// its term again.
func (s *Store) PutAccountToken(ctx context.Context, id int, print string, until *time.Time) (Account, error) {
	if print == "" {
		return Account{}, badRequest("a token is told by its print, and none was given")
	}
	return s.changeAccount(ctx, id, func(tx pgx.Tx, before Account) (Account, error) {
		if before.Agent != accounttoken.Agent {
			return Account{}, badRequest("account %q signs %s in: only an account of %s runs on a token",
				before.Name, before.Agent, accounttoken.Agent)
		}
		now := time.Now()
		if until == nil {
			term := now.Add(TokenLife)
			until = &term
		}
		if !until.After(now) {
			return Account{}, badRequest("the token of account %q is good until a time to come, not a past one", before.Name)
		}
		return scanAccount(rowOnly{tx.QueryRow(ctx, `
			UPDATE accounts SET auth = 'token', token_print = $2, token_at = $3, token_until = $4
			WHERE id = $1 RETURNING `+accountCols, id, print, now, *until)})
	})
}

// DropAccountToken puts on the map that the host keeps no token of the
// account any more: on its token still, with none to start on, or back on the
// sign-in of its home.
func (s *Store) DropAccountToken(ctx context.Context, id int, auth string) (Account, error) {
	if auth != AuthHome && auth != AuthToken {
		return Account{}, badRequest("an account runs on the sign-in of its home or on a token, not on %q", auth)
	}
	return s.changeAccount(ctx, id, func(tx pgx.Tx, before Account) (Account, error) {
		if before.Agent != accounttoken.Agent {
			return Account{}, badRequest("account %q signs %s in and runs on no token", before.Name, before.Agent)
		}
		return scanAccount(rowOnly{tx.QueryRow(ctx, `
			UPDATE accounts SET auth = $2, token_print = '', token_at = NULL, token_until = NULL
			WHERE id = $1 RETURNING `+accountCols, id, auth)})
	})
}

// changeAccount changes an account under a lock of its row and journals what
// changed.
func (s *Store) changeAccount(ctx context.Context, id int, change func(pgx.Tx, Account) (Account, error)) (a Account, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return a, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return a, err
	}
	defer tx.Rollback(ctx)

	before, err := scanAccount(rowOnly{tx.QueryRow(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = $1 FOR UPDATE`, id)})
	if err != nil {
		return a, missing(err, "there is no account %d", id)
	}
	if a, err = change(tx, before); err != nil {
		return Account{}, err
	}
	if changes := changesOf(normalized(accountFields(before)), normalized(accountFields(a))); len(changes) > 0 {
		if _, err := journal(ctx, tx, journalRow{entity: journalAccount, id: a.ID, name: a.Name, op: OpUpdate,
			changes: changes}); err != nil {
			return Account{}, err
		}
	}
	return a, tx.Commit(ctx)
}

// DeleteAccount takes an account and its bindings out of the map and returns
// it, with its contour's name: its home on the host stays, sign-in and all,
// for the caller to name.
func (s *Store) DeleteAccount(ctx context.Context, id int) (a Account, contour string, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return a, "", err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return a, "", err
	}
	defer tx.Rollback(ctx)

	a, err = scanAccount(rowOnly{tx.QueryRow(ctx, `DELETE FROM accounts WHERE id = $1 RETURNING `+accountCols, id)})
	if err != nil {
		return a, "", missing(err, "there is no account %d", id)
	}
	if err := tx.QueryRow(ctx, `SELECT name FROM profiles WHERE id = $1`, a.ProfileID).Scan(&contour); err != nil {
		return a, "", err
	}
	if _, err := journal(ctx, tx, journalRow{entity: journalAccount, id: a.ID, name: a.Name, op: OpDelete,
		changes: changesOf(normalized(accountFields(a)), nil)}); err != nil {
		return Account{}, "", err
	}
	return a, contour, tx.Commit(ctx)
}

// Bind has the sessions of the account's agent start on the account for an
// entry of the map: a contour, a group or a project of the account's own
// contour. It replaces the account the entry had for the agent.
func (s *Store) Bind(ctx context.Context, level string, targetID int, agent string, accountID int) (b AccountBinding, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return b, err
	}
	column, ok := bindColumn[level]
	if !ok {
		return b, badRequest("an account is bound to a contour, a group or a project, not to %q", level)
	}
	if err := checkAgent(agent); err != nil {
		return b, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return b, err
	}
	defer tx.Rollback(ctx)

	contour, err := contourOf(ctx, tx, level, targetID)
	if err != nil {
		return b, err
	}
	account, err := scanAccount(rowOnly{tx.QueryRow(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = $1 FOR SHARE`, accountID)})
	if err != nil {
		return b, missing(err, "there is no account %d", accountID)
	}
	if account.Agent != agent {
		return b, badRequest("account %q signs %s in, not %s", account.Name, account.Agent, agent)
	}
	if account.ProfileID != contour {
		return b, badRequest("account %q is of another contour: a %s starts its sessions on an account of its own contour",
			account.Name, level)
	}

	b = AccountBinding{Agent: agent, AccountID: accountID, Level: level, TargetID: targetID}
	var was int
	err = tx.QueryRow(ctx, `SELECT id, account_id FROM account_bindings WHERE `+column+` = $1 AND agent = $2 FOR UPDATE`,
		targetID, agent).Scan(&b.ID, &was)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		err = tx.QueryRow(ctx, `INSERT INTO account_bindings (agent, account_id, `+column+`) VALUES ($1, $2, $3) RETURNING id`,
			agent, accountID, targetID).Scan(&b.ID)
		if err != nil {
			return b, bindingTaken(err)
		}
		_, err = journal(ctx, tx, journalRow{entity: journalBinding, id: b.ID, name: account.Name, op: OpCreate,
			changes: changesOf(nil, normalized(bindingFields(b)))})
	case err != nil:
		return b, err
	case was == accountID:
		return b, nil
	default:
		if _, err := tx.Exec(ctx, `UPDATE account_bindings SET account_id = $2 WHERE id = $1`, b.ID, accountID); err != nil {
			return b, err
		}
		before := b
		before.AccountID = was
		_, err = journal(ctx, tx, journalRow{entity: journalBinding, id: b.ID, name: account.Name, op: OpUpdate,
			changes: changesOf(normalized(bindingFields(before)), normalized(bindingFields(b)))})
	}
	if err != nil {
		return AccountBinding{}, err
	}
	return b, tx.Commit(ctx)
}

// applyBindings updates account bindings for a contour, group or project inside
// an open update transaction. A nil or zero account ID removes the binding if
// one exists; a positive ID binds the agent to that account of the same contour.
func applyBindings(ctx context.Context, tx pgx.Tx, level string, targetID int, bindings map[string]*int) error {
	if len(bindings) == 0 {
		return nil
	}
	column, ok := bindColumn[level]
	if !ok {
		return badRequest("an account is bound to a contour, a group or a project, not to %q", level)
	}
	agents := make([]string, 0, len(bindings))
	for agent := range bindings {
		agents = append(agents, agent)
	}
	slices.Sort(agents)
	contour, err := contourOf(ctx, tx, level, targetID)
	if err != nil {
		return err
	}
	for _, agent := range agents {
		if err := checkAgent(agent); err != nil {
			return err
		}
		accountID := 0
		if ptr := bindings[agent]; ptr != nil {
			accountID = *ptr
		}
		if accountID < 0 {
			return badRequest("there is no account %d", accountID)
		}
		if accountID == 0 {
			b := AccountBinding{Agent: agent, Level: level, TargetID: targetID}
			var name string
			err := tx.QueryRow(ctx, `
				DELETE FROM account_bindings b USING accounts a
				WHERE b.`+column+` = $1 AND b.agent = $2 AND a.id = b.account_id
				RETURNING b.id, b.account_id, a.name`, targetID, agent).Scan(&b.ID, &b.AccountID, &name)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if _, err := journal(ctx, tx, journalRow{entity: journalBinding, id: b.ID, name: name, op: OpDelete,
				changes: changesOf(normalized(bindingFields(b)), nil)}); err != nil {
				return err
			}
			continue
		}
		account, err := scanAccount(rowOnly{tx.QueryRow(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = $1 FOR SHARE`, accountID)})
		if err != nil {
			return missing(err, "there is no account %d", accountID)
		}
		if account.Agent != agent {
			return badRequest("account %q signs %s in, not %s", account.Name, account.Agent, agent)
		}
		if account.ProfileID != contour {
			return badRequest("account %q is of another contour: a %s starts its sessions on an account of its own contour",
				account.Name, level)
		}
		b := AccountBinding{Agent: agent, AccountID: accountID, Level: level, TargetID: targetID}
		var was int
		err = tx.QueryRow(ctx, `SELECT id, account_id FROM account_bindings WHERE `+column+` = $1 AND agent = $2 FOR UPDATE`,
			targetID, agent).Scan(&b.ID, &was)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			err = tx.QueryRow(ctx, `INSERT INTO account_bindings (agent, account_id, `+column+`) VALUES ($1, $2, $3) RETURNING id`,
				agent, accountID, targetID).Scan(&b.ID)
			if err != nil {
				return bindingTaken(err)
			}
			_, err = journal(ctx, tx, journalRow{entity: journalBinding, id: b.ID, name: account.Name, op: OpCreate,
				changes: changesOf(nil, normalized(bindingFields(b)))})
		case err != nil:
			return err
		case was == accountID:
			continue
		default:
			if _, err := tx.Exec(ctx, `UPDATE account_bindings SET account_id = $2 WHERE id = $1`, b.ID, accountID); err != nil {
				return err
			}
			before := b
			before.AccountID = was
			_, err = journal(ctx, tx, journalRow{entity: journalBinding, id: b.ID, name: account.Name, op: OpUpdate,
				changes: changesOf(normalized(bindingFields(before)), normalized(bindingFields(b)))})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Unbind takes the account of the agent off an entry of the map: its
// sessions then start on what the level above says.
func (s *Store) Unbind(ctx context.Context, level string, targetID int, agent string) (err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return err
	}
	column, ok := bindColumn[level]
	if !ok {
		return badRequest("an account is bound to a contour, a group or a project, not to %q", level)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	b := AccountBinding{Agent: agent, Level: level, TargetID: targetID}
	var name string
	err = tx.QueryRow(ctx, `
		DELETE FROM account_bindings b USING accounts a
		WHERE b.`+column+` = $1 AND b.agent = $2 AND a.id = b.account_id
		RETURNING b.id, b.account_id, a.name`, targetID, agent).Scan(&b.ID, &b.AccountID, &name)
	if err != nil {
		return missing(err, "%s %d has no account of %s", level, targetID, agent)
	}
	if _, err := journal(ctx, tx, journalRow{entity: journalBinding, id: b.ID, name: name, op: OpDelete,
		changes: changesOf(normalized(bindingFields(b)), nil)}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// contourOf is the contour of an entry of the map, the entry held until the
// transaction ends: a group or a project moving meanwhile would take its
// binding to another contour.
func contourOf(ctx context.Context, tx pgx.Tx, level string, id int) (int, error) {
	var contour int
	var err error
	switch level {
	case BindContour:
		err = tx.QueryRow(ctx, `SELECT id FROM profiles WHERE id = $1 FOR SHARE`, id).Scan(&contour)
	case BindGroup:
		err = tx.QueryRow(ctx, `SELECT profile_id FROM profile_groups WHERE id = $1 FOR SHARE`, id).Scan(&contour)
	default:
		err = tx.QueryRow(ctx, `
			SELECT g.profile_id FROM profile_projects p JOIN profile_groups g ON g.id = p.group_id
			WHERE p.id = $1 FOR SHARE OF p, g`, id).Scan(&contour)
	}
	return contour, missing(err, "there is no %s %d", level, id)
}

// AccountFor is the account the sessions of the agent in the project start
// on: the project's own binding, else its group's, else its contour's. No
// binding is no account and no error — the session starts as the contour
// says, on its configuration directory.
func (s *Store) AccountFor(ctx context.Context, projectID int, agent string) (a Account, ok bool, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return a, false, err
	}
	if err := checkAgent(agent); err != nil {
		return a, false, err
	}
	var id, profile, sort *int
	var name, label, of, auth *string
	var created *time.Time
	err = pool.QueryRow(ctx, `
		SELECT a.id, a.profile_id, a.agent, a.name, a.pool, a.sort, a.created_at, a.auth
		FROM profile_projects p
		JOIN profile_groups g ON g.id = p.group_id
		LEFT JOIN LATERAL (
			SELECT a.* FROM account_bindings b
			JOIN accounts a ON a.id = b.account_id AND a.profile_id = g.profile_id
			WHERE b.agent = $2 AND (b.project_id = p.id OR b.group_id = g.id OR b.profile_id = g.profile_id)
			ORDER BY b.project_id IS NULL, b.group_id IS NULL
			LIMIT 1) a ON true
		WHERE p.id = $1`, projectID, agent).Scan(&id, &profile, &of, &name, &label, &sort, &created, &auth)
	if err != nil {
		return a, false, missing(err, "there is no project %d", projectID)
	}
	if id == nil {
		return a, false, nil
	}
	return Account{ID: *id, ProfileID: *profile, Agent: *of, Name: *name, Pool: *label, Sort: *sort,
		CreatedAt: created.Unix(), Auth: *auth}, true, nil
}

// fillAccounts puts on the map each contour's accounts and the binding of
// every entry, by agent.
func fillAccounts(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, profiles []Profile) error {
	at := map[int]*Profile{}
	groups := map[int]*ProfileGroup{}
	projects := map[int]*ProfileProject{}
	for i := range profiles {
		p := &profiles[i]
		at[p.ID] = p
		p.Accounts, p.Bindings = []Account{}, map[string]int{}
		for g := range p.Groups {
			group := &p.Groups[g]
			groups[group.ID] = group
			group.Bindings = map[string]int{}
			for j := range group.Projects {
				project := &group.Projects[j]
				projects[project.ID] = project
				project.Bindings = map[string]int{}
			}
		}
	}
	rows, err := q.Query(ctx, `SELECT `+accountCols+` FROM accounts ORDER BY profile_id, agent, sort, id`)
	if err != nil {
		return err
	}
	accounts, err := pgx.CollectRows(rows, scanAccount)
	if err != nil {
		return err
	}
	for _, a := range accounts {
		if p, ok := at[a.ProfileID]; ok {
			p.Accounts = append(p.Accounts, a)
		}
	}
	rows, err = q.Query(ctx, `SELECT agent, account_id, profile_id, group_id, project_id FROM account_bindings`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var agent string
		var account int
		var profile, group, project *int
		if err := rows.Scan(&agent, &account, &profile, &group, &project); err != nil {
			return err
		}
		switch {
		case profile != nil && at[*profile] != nil:
			at[*profile].Bindings[agent] = account
		case group != nil && groups[*group] != nil:
			groups[*group].Bindings[agent] = account
		case project != nil && projects[*project] != nil:
			projects[*project].Bindings[agent] = account
		}
	}
	return rows.Err()
}

func accountNameTaken(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return fmt.Errorf("%w: this contour already has an account of that agent with that name", ErrConflict)
	}
	return err
}

func bindingTaken(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return fmt.Errorf("%w: the entry was bound to an account of that agent a moment ago", ErrConflict)
	}
	return err
}
