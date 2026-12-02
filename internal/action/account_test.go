package action

import (
	"strings"
	"testing"
)

// An account.make or an account.look names the contour, the agent and the
// account, each one plain entry of a directory, and no other action names an
// account.
func TestAnAccountRequestNamesItsHome(t *testing.T) {
	ok := Request{ID: "a1", Kind: AccountMake, Target: "one", Account: &AccountRef{Contour: "work", Agent: "codex"}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a plain request is refused: %v", err)
	}
	for name, c := range map[string]struct {
		r    Request
		says string
	}{
		"no account":       {Request{ID: "a1", Kind: AccountLook, Target: "one"}, "account"},
		"another kind":     {Request{ID: "a1", Kind: SecretDrop, Target: "one", Account: &AccountRef{Contour: "work", Agent: "claude"}}, "account"},
		"unknown agent":    {Request{ID: "a1", Kind: AccountMake, Target: "one", Account: &AccountRef{Contour: "work", Agent: "agy"}}, "agy"},
		"contour up":       {Request{ID: "a1", Kind: AccountMake, Target: "one", Account: &AccountRef{Contour: "..", Agent: "claude"}}, "dot"},
		"account in a dir": {Request{ID: "a1", Kind: AccountMake, Target: "a/b", Account: &AccountRef{Contour: "work", Agent: "claude"}}, "holds"},
		"hidden account":   {Request{ID: "a1", Kind: AccountMake, Target: ".one", Account: &AccountRef{Contour: "work", Agent: "claude"}}, "dot"},
	} {
		err := c.r.Validate()
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want a refusal saying %q", name, err, c.says)
		}
	}
}
