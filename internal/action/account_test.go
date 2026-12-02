package action

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// An action on the home of an account names the contour, the agent and the
// account, each one plain entry of a directory, the account in its target, and
// no other action names an account so; a session starts on an account of
// claude by all three names.
func TestAnAccountRequestNamesItsHome(t *testing.T) {
	for _, kind := range []Kind{AccountMake, AccountLook, AccountGuard} {
		ok := Request{ID: "a1", Kind: kind, Target: "one", Account: &AccountRef{Contour: "work", Agent: "codex"}}
		if err := ok.Validate(); err != nil {
			t.Fatalf("a plain %s is refused: %v", kind, err)
		}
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
		"named twice":      {Request{ID: "a1", Kind: AccountGuard, Target: "one", Account: &AccountRef{Contour: "work", Agent: "claude", Name: "one"}}, "target"},
		"codex start": {Request{ID: "a1", Kind: SessionOpen, Target: "site", Project: &Project{Path: "/srv/site", Session: "site",
			Account: &AccountRef{Contour: "work", Agent: "codex", Name: "one"}}}, "codex"},
		"start up": {Request{ID: "a1", Kind: SessionOpen, Target: "site", Project: &Project{Path: "/srv/site", Session: "site",
			Account: &AccountRef{Contour: "work", Agent: "claude", Name: ".."}}}, "dot"},
	} {
		err := c.r.Validate()
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want a refusal saying %q", name, err, c.says)
		}
	}
}

type homesExecutor struct {
	home    AccountHome
	refuse  error
	started *Project
}

func (h *homesExecutor) Execute(_ context.Context, req Request) (string, error) {
	h.started = req.Project
	return "started", nil
}

func (h *homesExecutor) StartHome(p *Project) (*AccountHome, error) {
	if h.refuse != nil {
		return nil, h.refuse
	}
	if p.Account == nil {
		return nil, nil
	}
	p.ConfigDir = h.home.Dir
	return &h.home, nil
}

// A session on an account starts on the home the executor names, and the
// answer carries what the guard of the home did; a home refused starts
// nothing, and an executor that starts nothing on accounts refuses one.
func TestAStartOnAnAccountCarriesItsGuard(t *testing.T) {
	start := func() Request {
		return Request{ID: "a1", Kind: SessionOpen, Target: "site", Project: &Project{Path: "/srv/site", Session: "site",
			Account: &AccountRef{Contour: "work", Agent: "claude", Name: "one"}}}
	}
	exec := &homesExecutor{home: AccountHome{Dir: "/srv/root/contours/work/claude/accounts/one", Returned: []string{"settings.json"}}}
	resp := NewServer("", exec, 0).handle(t.Context(), start())
	if !resp.OK || resp.Account == nil || !slices.Equal(resp.Account.Returned, []string{"settings.json"}) {
		t.Errorf("the answer is %+v", resp)
	}
	if exec.started == nil || exec.started.ConfigDir != exec.home.Dir {
		t.Errorf("the session started with %+v", exec.started)
	}

	refused := &homesExecutor{refuse: errors.New("the home of account \"one\" is not found")}
	if resp := NewServer("", refused, 0).handle(t.Context(), start()); resp.OK || refused.started != nil ||
		!strings.Contains(resp.Error, "not found") {
		t.Errorf("a refused home answered %+v, started %+v", resp, refused.started)
	}

	var plain *Project
	none := ExecutorFunc(func(_ context.Context, req Request) (string, error) { plain = req.Project; return "", nil })
	if resp := NewServer("", none, 0).handle(t.Context(), start()); resp.OK || plain != nil {
		t.Errorf("an executor with no homes answered %+v", resp)
	}
}
