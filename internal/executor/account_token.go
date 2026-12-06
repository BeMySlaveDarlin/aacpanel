package executor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/action"
)

// accountToken puts the token of a claude account on the host or takes it
// off, the way a secret of a session is kept: a file closed to everyone but
// the owner, written whole or not at all. Neither the answer nor an error
// carries a byte of the token; the answer names its print, which the map
// keeps to tell the token by. The home must be there: a token of an account
// the host has no home of would start nothing.
func accountToken(req action.Request) (string, error) {
	a := req.Account
	if a.Agent != accounttoken.Agent {
		return "", fmt.Errorf("only an account of %s runs on a token, not one of %s", accounttoken.Agent, a.Agent)
	}
	agent, err := agentOf(a.Contour, a.Agent)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(agent.Account(req.Target)); err != nil || !st.IsDir() {
		return "", fmt.Errorf("the home of account %q of contour %s is not found: create the account again",
			req.Target, a.Contour)
	}
	mark := accounttoken.Mark(a.Contour, req.Target)
	var said string
	switch {
	case req.Kind == action.AccountToken:
		if req.Secret == nil {
			return "", errors.New("account.token without the token")
		}
		if err := markOf(mark); err != nil {
			return "", err
		}
		if _, err := writeSecretIn(mark, accounttoken.File, req.Secret.Text); err != nil {
			return "", err
		}
		said = fmt.Sprintf("the token of account %s of contour %s is put (print %s): its sessions start on it",
			req.Target, a.Contour, accounttoken.Print(req.Secret.Text))
	case a.Auth == action.AuthToken:
		// The mark stays, and with it what the account runs on: a start
		// finds no token and stands.
		if err := tokenless(a.Contour, req.Target); err != nil {
			return "", err
		}
		said = fmt.Sprintf("the token of account %s of contour %s is off the host: its sessions do not start "+
			"until another is put", req.Target, a.Contour)
	default:
		if err := os.RemoveAll(mark); err != nil {
			return "", fmt.Errorf("the token of account %s was not removed: %w", req.Target, err)
		}
		// The directory of the contour goes with its last account.
		_ = os.Remove(filepath.Dir(mark))
		said = fmt.Sprintf("account %s of contour %s runs on the sign-in of its home: no token of it is left on the host",
			req.Target, a.Contour)
	}
	forgetSignIn(a.Contour, req.Target, agent.Account(req.Target))
	return said, nil
}

// tokenless marks an account as on a token with none: its sessions stand
// until one is put. A token some earlier account of the name left is no
// token of this one.
func tokenless(contour, account string) error {
	if err := markOf(accounttoken.Mark(contour, account)); err != nil {
		return err
	}
	if err := os.Remove(accounttoken.Path(contour, account)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("a token left of an earlier account %s was not removed: %w", account, err)
	}
	return nil
}

// markOf makes the mark of an account on its token, every directory on the
// way closed to everyone but the owner, whatever it was before.
func markOf(mark string) error {
	secrets, err := secretsHome()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(mark, secretsDirMode); err != nil {
		return fmt.Errorf("the directory of the token was not made: %w", err)
	}
	for dir := mark; dir != secrets && len(dir) > len(secrets); dir = filepath.Dir(dir) {
		if err := os.Chmod(dir, secretsDirMode); err != nil {
			return fmt.Errorf("permissions of the directory of the token: %w", err)
		}
	}
	return nil
}

// dropToken takes the token of an account the map lets go off the host, its
// mark with it: a token left behind would be a secret nobody can see on a
// screen, and an account made again under the name would start on it.
func dropToken(contour, account string) error {
	mark := accounttoken.Mark(contour, account)
	if err := os.RemoveAll(mark); err != nil {
		return fmt.Errorf("the token of account %s was not removed: %w", account, err)
	}
	_ = os.Remove(filepath.Dir(mark))
	_ = os.Remove(tokenStatusPath(contour, account))
	return nil
}

// forgetSignIn drops what the host read of the account under its sign-in
// before the change: the limits the home's last probe or status line wrote
// and how the last probe on a token went. They were another sign-in's, and
// the next look of the limits probes the account afresh.
func forgetSignIn(contour, account, home string) {
	_ = os.Remove(tokenStatusPath(contour, account))
	_ = os.Remove(filepath.Join(home, "rate-limits.json"))
}
