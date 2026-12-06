package install

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/hostcfg"
)

// The token of a contour the wrapper's registry signs in with a token file
// rather than the sign-in of its claude home. The move makes the home's
// account one on a token and carries the token onto it through the door the
// Accounts screen puts one by: the executor keeps the token in a file only
// the owner reads, the map its print and its term. The token is read into
// memory and goes into the body of that request alone — no line of the run,
// the journal, the manifest or the argv of a program holds it. A token that
// cannot be read or put leaves the account on a token without one, as the
// screen leaves an account until its token is put: its sessions stand rather
// than start on the sign-in of the home, which is never taken in its place.

// tokenKeyFlag names the identity of age that opens a token file encrypted
// with age.
const tokenKeyFlag = "--token-key"

// tokenKeys are the identities of age tried, in order, when no --token-key
// names one: the ssh keys a file is most often encrypted to.
var tokenKeys = []string{".ssh/id_ed25519", ".ssh/id_rsa"}

// The two forms of a file age encrypted: binary and armored.
const (
	ageHeader  = "age-encryption.org/v1"
	ageArmored = "-----BEGIN AGE ENCRYPTED FILE-----"
)

// ageHead is as much of a token file as tells an age file from a plain one.
const ageHead = 256

func isAgeFile(head []byte) bool {
	return bytes.HasPrefix(head, []byte(ageHeader)) || bytes.HasPrefix(bytes.TrimLeft(head, " \t\r\n"), []byte(ageArmored))
}

// contourTokenFile is the token file the wrapper's registry signs the claude
// home of the move in with, at its old place or at the home of the account,
// where its owner points it after the move; none for a home it signs in by
// the home's own sign-in.
func (in *Install) contourTokenFile(c *contourMove) string {
	if c.Agent != accounttoken.Agent {
		return ""
	}
	raw, _ := in.M.ReadFile(in.hostEnvPath())
	_, listed := in.registered(hostcfg.Parse(raw))
	for _, row := range listed {
		config := filepath.Clean(row.Config)
		if row.Token != "" && (config == c.Old || c.Account != "" && config == c.home()) {
			return row.Token
		}
	}
	return ""
}

// contourOnToken says the registry signs the claude home of the move in with
// a token: the account goes on the map on a token.
func (in *Install) contourOnToken(c *contourMove) bool { return in.contourTokenFile(c) != "" }

// tokenIsAge says whether the token file is one age encrypted.
func (in *Install) tokenIsAge(file string) (bool, error) {
	head, err := in.M.Head(file, ageHead)
	return err == nil && isAgeFile(head), err
}

// sayTokenPlan says what apply does with the token of a contour on one, and
// what would leave the account without it.
func (in *Install) sayTokenPlan(r *Run, c *contourMove, account string) {
	file := in.contourTokenFile(c)
	if file == "" {
		return
	}
	r.Say(Note, "token of contour "+c.Contour+" from "+in.short(file)+" → account "+account+" (print shown after apply)")
	without := ": apply leaves account " + account + " on a token without one"
	age, err := in.tokenIsAge(file)
	switch {
	case err != nil:
		r.Say(Warn, in.short(file)+" is not read ("+pathless(err)+")"+without)
	case age:
		r.Say(Note, in.short(file)+" is an age file: apply decrypts it with age -d -i and the identity "+tokenKeyFlag+
			" names, else the first of "+strings.Join(in.tokenKeyPaths(), ", ")+" that opens it")
		if _, err := in.M.LookPath("age"); err != nil {
			r.Say(Warn, "no age program is on PATH"+without)
		}
	}
}

func (in *Install) tokenKeyPaths() []string {
	out := make([]string, len(tokenKeys))
	for i, k := range tokenKeys {
		out[i] = "~/" + k
	}
	return out
}

// carryToken puts the token of the contour on account a once. An account
// that holds the same token is left as it is; one that holds another, put on
// the Accounts screen since, keeps it; one taken back to the sign-in of its
// home there stays on it. A token that cannot be read or put leaves the
// account without one and the move goes on: the end of the run asks for the
// token.
func (in *Install) carryToken(r *Run, c *contourMove, a *mapAccount) {
	file := in.contourTokenFile(c)
	if a.Auth != accounttoken.Token {
		r.Say(Note, "account "+c.Account+" runs on the sign-in of its home: the token of "+in.short(file)+" is not put on it")
		return
	}
	token, err := in.readContourToken(r, c, file)
	switch {
	case err != nil && a.Token != nil:
		r.Say(Note, "account "+c.Account+" holds a token, print "+a.Token.Print+", and keeps it: "+err.Error())
		return
	case err != nil:
		in.tokenNotCarried(r, c, file, err)
		return
	}
	own := accounttoken.Print(token)
	switch {
	case a.Token != nil && a.Token.Print == own:
		r.Say(Pass, "account "+c.Account+" holds the token of "+in.short(file)+" already, print "+own)
		return
	case a.Token != nil:
		r.Say(Warn, "account "+c.Account+" holds the token of print "+a.Token.Print+", and "+in.short(file)+" gives print "+own+
			": the account's stays; replace it on the Accounts screen if the file's is the one to run on")
		return
	}
	var put struct {
		Account mapAccount `json:"account"`
	}
	if err := in.call(r, http.MethodPut, "/api/accounts/"+strconv.Itoa(a.ID)+"/token", map[string]any{"token": token}, &put); err != nil {
		in.tokenNotCarried(r, c, file, err)
		return
	}
	if put.Account.Token != nil {
		own = put.Account.Token.Print
	}
	r.Change("the token of account " + c.Account + ", print " + own)
	r.Say(Pass, "token of contour "+c.Contour+" from "+in.short(file)+" → account "+c.Account+", print "+own)
}

// tokenNotCarried says why the account was left without the token, and how
// it gets one.
func (in *Install) tokenNotCarried(r *Run, c *contourMove, file string, why error) {
	c.TokenLeft = true
	r.Say(Stop, "the token of contour "+c.Contour+" is not carried to account "+c.Account+": "+why.Error())
	r.Say(Note, in.tokenFix(c, file))
}

// tokenFix is what puts the token on an account the move left without one.
func (in *Install) tokenFix(c *contourMove, file string) string {
	carry := "./install.sh contour verify " + in.short(c.Old)
	if age, _ := in.tokenIsAge(file); age {
		carry += " " + tokenKeyFlag + " <identity of age>"
	}
	return carry + " carries it from " + in.short(file) + ", or put the token of account " + c.Account + " on the Accounts screen"
}

// tokenStep is what the end of a move says of a token it did not carry.
func tokenStep(c *contourMove) string {
	return "the token of contour " + c.Contour + " is not carried: the sessions of account " + c.Account +
		" do not start until its token is put on the Accounts screen"
}

// tokenHeld is the line of verify on the token of the account.
func (in *Install) tokenHeld(c *contourMove, a *mapAccount) string {
	if a.Token != nil {
		return "account " + c.Account + " holds its token, print " + a.Token.Print
	}
	return "account " + c.Account + " runs on a token and holds none: " + in.tokenFix(c, in.contourTokenFile(c))
}

// readContourToken reads the token of the file: a plain file holds it,
// around it nothing but white space; an age file is decrypted by age. What
// goes wrong is said without the value.
func (in *Install) readContourToken(r *Run, c *contourMove, file string) (string, error) {
	raw, err := in.M.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("%s is not read: %s", in.short(file), pathless(err))
	}
	token := string(raw)
	if isAgeFile(raw) {
		if token, err = in.decryptToken(r, c, file); err != nil {
			return "", err
		}
	}
	token = strings.TrimSpace(token)
	if err := accounttoken.Check(token); err != nil {
		return "", fmt.Errorf("%s holds no token of claude setup-token: %w", in.short(file), err)
	}
	r.Hide(token)
	return token, nil
}

// decryptToken decrypts an age file with the identity --token-key names, or
// the one the person takes when asked, the first of tokenKeys that opens the
// file suggested. age gets the paths alone and gives the token on its
// standard output; what it says on standard error is shown when it fails.
func (in *Install) decryptToken(r *Run, c *contourMove, file string) (string, error) {
	age, err := in.M.LookPath("age")
	if err != nil {
		return "", fmt.Errorf("%s is an age file, and no age program is on PATH to decrypt it", in.short(file))
	}
	open := func(key string) (string, error) {
		out, err := in.M.Run(age, "-d", "-i", key, file)
		if err != nil {
			return "", fmt.Errorf("age -d -i %s does not open %s: %s", in.short(key), in.short(file), firstLine(err.Error()))
		}
		return out, nil
	}
	if key, ok := r.Answers[tokenKeyFlag]; ok {
		return open(Expand(key, in.home()))
	}
	var found, token string
	var why []string
	for _, k := range tokenKeys {
		key := filepath.Join(in.home(), k)
		if !exists(in.M, key) {
			continue
		}
		out, err := open(key)
		if err == nil {
			found, token = key, out
			break
		}
		why = append(why, err.Error())
	}
	if found == "" && r.Ask == nil {
		if len(why) == 0 {
			why = []string{"none of " + strings.Join(in.tokenKeyPaths(), ", ") + " is there"}
		}
		return "", fmt.Errorf("no identity of age opens %s, and no %s names one: %s", in.short(file), tokenKeyFlag, strings.Join(why, "; "))
	}
	key, err := r.Answer(in.tokenKeyQuestion(c, file, found))
	if err != nil {
		return "", err
	}
	if key = Expand(key, in.home()); key == found {
		return token, nil
	}
	return open(key)
}

// tokenKeyQuestion asks the identity of age that opens the token file:
// found, when one of tokenKeys does, is the answer Enter gives.
func (in *Install) tokenKeyQuestion(c *contourMove, file, found string) Question {
	q := Question{ID: "token-key", Tab: "Token", Prompt: "Which identity of age opens the token of contour " + c.Contour + "?",
		Note: in.short(file) + " is an age file: age -d -i decrypts it with the identity, and the token goes to account " + c.Account + ".",
		Form: One, Own: typePath, Flag: tokenKeyFlag, Check: checkKeyPath, Default: found, Required: found == ""}
	if found != "" {
		q.Options = []Option{{Value: found, Label: in.short(found), Source: "opens " + in.short(file)}}
	}
	return q
}

func checkKeyPath(v string) error {
	if v != "~" && !strings.HasPrefix(v, "~/") && !filepath.IsAbs(v) {
		return errors.New("a path starts with / or ~")
	}
	return nil
}

// pathless is what went wrong with a file, without the path the line names
// already.
func pathless(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
