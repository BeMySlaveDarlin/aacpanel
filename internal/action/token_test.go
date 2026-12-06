package action

import (
	"errors"
	"strings"
	"testing"

	"aacpanel/internal/accounttoken"
)

// fakeToken is shaped like a token of claude setup-token and is nobody's.
const fakeToken = "fake-oat-Token_0123456789abcdefABCDEF-one"

func onToken(kind Kind, agent, auth string, secret *Secret) Request {
	return Request{ID: "1", Kind: kind, Target: "night", Secret: secret,
		Account: &AccountRef{Contour: "work", Agent: agent, Auth: auth}}
}

// The token goes with account.token alone and in its shape, a take-off names
// what the account runs on after, a make may put a new account on a token
// with none, and only a claude account runs on a token. No refusal quotes the
// token.
func TestATokenGoesWithItsActionAlone(t *testing.T) {
	token := &Secret{Text: fakeToken}
	for name, req := range map[string]Request{
		"a put":                   onToken(AccountToken, "claude", "", token),
		"a take-off on the token": onToken(AccountUntoken, "claude", AuthToken, nil),
		"a take-off to the home":  onToken(AccountUntoken, "claude", AuthHome, nil),
		"a make on a token":       onToken(AccountMake, "claude", AuthToken, nil),
		"a make on its home":      onToken(AccountMake, "claude", "", nil),
	} {
		if err := req.Validate(); err != nil {
			t.Errorf("%s is refused: %v", name, err)
		}
	}
	for name, req := range map[string]Request{
		"a put without the token":          onToken(AccountToken, "claude", "", nil),
		"a put naming a sign-in":           onToken(AccountToken, "claude", AuthToken, token),
		"a put with a name of a secret":    onToken(AccountToken, "claude", "", &Secret{Name: "x", Text: fakeToken}),
		"a put of a codex account":         onToken(AccountToken, "codex", "", token),
		"a put of the line around a token": onToken(AccountToken, "claude", "", &Secret{Text: accounttoken.Env + "=" + fakeToken}),
		"a take-off naming nothing":        onToken(AccountUntoken, "claude", "", nil),
		"a take-off carrying a token":      onToken(AccountUntoken, "claude", AuthToken, token),
		"a make naming the home":           onToken(AccountMake, "claude", AuthHome, nil),
		"a make carrying a token":          onToken(AccountMake, "claude", AuthToken, token),
		"a make of codex on a token":       onToken(AccountMake, "codex", AuthToken, nil),
		"a guard on a token":               onToken(AccountGuard, "claude", AuthToken, nil),
		"a guard carrying a token":         onToken(AccountGuard, "claude", "", token),
	} {
		err := req.Validate()
		if err == nil {
			t.Errorf("%s is taken", name)
			continue
		}
		if strings.Contains(err.Error(), fakeToken) || strings.Contains(err.Error(), "Token_0123") {
			t.Errorf("%s: the refusal quotes the token: %v", name, err)
		}
	}
}

// A start names an account on its token, or names nothing of its sign-in; a
// start on a token of an agent that has none is refused.
func TestAStartNamesAnAccountOnItsToken(t *testing.T) {
	start := func(agent, auth string) Request {
		return Request{ID: "1", Kind: SessionOpen, Target: "site", Project: &Project{Path: "/srv/site", Session: "site",
			Account: &AccountRef{Contour: "work", Agent: agent, Name: "night", Auth: auth}}}
	}
	if err := start("claude", AuthToken).Validate(); err != nil {
		t.Errorf("a start on the token is refused: %v", err)
	}
	if err := start("claude", "").Validate(); err != nil {
		t.Errorf("a start with no word of the sign-in is refused: %v", err)
	}
	for _, req := range []Request{start("claude", AuthHome), start("codex", AuthToken), start("claude", "both")} {
		if err := req.Validate(); err == nil {
			t.Errorf("a start on %s of %s is taken", req.Project.Account.Auth, req.Project.Account.Agent)
		}
	}
}

// A start that stood for want of a token answers with the code the service
// pushes by.
func TestAMissingTokenAnswersWithItsCode(t *testing.T) {
	err := errors.Join(errors.New("session site"), accounttoken.ErrMissing)
	if got := Failed("1", err, 0); got.Code != NoToken {
		t.Errorf("a missing token answers with code %q", got.Code)
	}
	if got := Failed("1", errors.New("the session did not start"), 0); got.Code == NoToken {
		t.Error("any failure answers as a missing token")
	}
}
