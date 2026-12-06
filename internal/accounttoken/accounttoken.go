// Package accounttoken keeps the long-lived token a claude account of a
// working contour runs on in place of the sign-in of its home, the one
// `claude setup-token` prints. The token is a secret of the host: it lies in
// the owner's directory of secrets, readable by the owner alone, beside and
// not among the notepads sessions asked for — the list of secrets shows only
// the files at its top — and outside the state the panel's container mounts.
// The service and its database never hold it; they keep the print the token
// is told by.
//
// The directory of an account under claude-tokens/ marks it as one that runs
// on its token, and the file token in it is the token. The two are apart so
// that a token that went missing reads as missing, not as an account of its
// home's sign-in: a session of a marked account whose token cannot be read
// does not start, rather than start on the home's sign-in, which is another
// account's limits and history.
package accounttoken

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"aacpanel/internal/contourhome"
	"aacpanel/internal/sessionfile"
)

// Env is the variable claude takes the token from.
const Env = "CLAUDE_CODE_OAUTH_TOKEN"

// Agent is the only agent whose accounts run on a token.
const Agent = "claude"

// The kinds of sign-in of an account: the sign-in of its home, or its token.
const (
	Home  = "home"
	Token = "token"
)

// dir is the directory of the marks under the directory of secrets.
const dir = "claude-tokens"

// File is the file of the token in the mark of an account.
const File = "token"

// Shape of a token: what claude setup-token prints is one line of letters,
// digits and a few marks. Anything else pasted — a space, a line of another
// file, a quote — is a mistake to refuse before the host keeps it.
const (
	minLen = 16
	maxLen = 4096
)

// ErrMissing is the refusal of a start on an account marked as on its token
// whose token is not there to read.
var ErrMissing = errors.New("the token of the account is missing")

// Mark is the directory that marks the account as one on its token.
func Mark(contour, account string) string {
	return filepath.Join(sessionfile.SecretsDir(), dir, contour, account)
}

// Path is the file of the token of the account.
func Path(contour, account string) string {
	return filepath.Join(Mark(contour, account), File)
}

// Check refuses what is no token by its shape. The refusal never quotes what
// it was given.
func Check(token string) error {
	switch {
	case len(token) < minLen:
		return fmt.Errorf("the token is %d characters, shorter than the %d of any token claude setup-token prints", len(token), minLen)
	case len(token) > maxLen:
		return fmt.Errorf("the token is %d characters, longer than the %d a token holds", len(token), maxLen)
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~+/=", c) >= 0 {
			continue
		}
		return fmt.Errorf("the token holds a character at %d that no token of claude setup-token does: "+
			"paste the one line it printed, nothing around it", i+1)
	}
	// An equals sign pads the end of a token alone: one inside is a line
	// that names the variable, pasted whole.
	if i := strings.IndexByte(token, '='); i >= 0 && strings.TrimRight(token[i:], "=") != "" {
		return fmt.Errorf("the token holds an equals sign at %d: paste the value alone, not a line that names it", i+1)
	}
	return nil
}

// Print is the short print a token is told by: the same token gives the same
// print, and the print gives nothing of the token back.
func Print(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:4])
}

// Of is the token of a claude account of a working contour: on says the
// account is marked as one on its token, and err says why a marked one has
// none to read.
func Of(contour, account string) (token string, on bool, err error) {
	if contourhome.Name(contour) != nil || contourhome.Name(account) != nil {
		return "", false, nil
	}
	st, err := os.Stat(Mark(contour, account))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", true, fmt.Errorf("%w: the mark of account %s of contour %s was not read: %v", ErrMissing, account, contour, err)
	}
	if !st.IsDir() {
		return "", true, fmt.Errorf("%w: the mark of account %s of contour %s is no directory", ErrMissing, account, contour)
	}
	raw, err := os.ReadFile(Path(contour, account))
	if errors.Is(err, fs.ErrNotExist) {
		return "", true, fmt.Errorf("%w: account %s of contour %s runs on a token and the host keeps none for it — "+
			"put one on the Accounts screen", ErrMissing, account, contour)
	}
	if err != nil {
		return "", true, fmt.Errorf("%w: the token of account %s of contour %s was not read: %v", ErrMissing, account, contour, err)
	}
	token = strings.TrimSpace(string(raw))
	if Check(token) != nil {
		return "", true, fmt.Errorf("%w: the file of the token of account %s of contour %s holds no token — "+
			"put it again on the Accounts screen", ErrMissing, account, contour)
	}
	return token, true, nil
}

// OfHome is the token of the claude account whose home the config directory
// is, by the names on its path; a directory that is no home of a claude
// account is on no token.
func OfHome(config string) (token string, on bool, err error) {
	contour, agent, account, ok := contourhome.Parse(config)
	if !ok || agent != Agent {
		return "", false, nil
	}
	return Of(contour, account)
}
