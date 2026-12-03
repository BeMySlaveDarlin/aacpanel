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
// no other action names an account so; a session starts on an account of its
// own agent by all three names, and a codex thread resumes on an account of
// codex of its own contour.
func TestAnAccountRequestNamesItsHome(t *testing.T) {
	for _, kind := range []Kind{AccountMake, AccountDrop, AccountGuard} {
		ok := Request{ID: "a1", Kind: kind, Target: "one", Account: &AccountRef{Contour: "work", Agent: "codex"}}
		if err := ok.Validate(); err != nil {
			t.Fatalf("a plain %s is refused: %v", kind, err)
		}
	}
	codexStart := Request{ID: "a1", Kind: SessionOpen, Target: "site", Project: &Project{Path: "/srv/site", Session: "site",
		Launch: []byte(`{"agent":"codex"}`), Account: &AccountRef{Contour: "work", Agent: "codex", Name: "one"}}}
	codexResume := Request{ID: "a1", Kind: SessionResume, Target: "site", Agent: ResumeCodex, Contour: "work",
		Resume: "019a2000-0000-7000-8000-00000000a1b2", Account: &AccountRef{Contour: "work", Agent: "codex", Name: "one"}}
	byContour := Request{ID: "a1", Kind: SessionOpen, Target: "site", Project: &Project{Path: "/srv/site", Session: "site",
		Launch: []byte(`{"agent":"codex"}`), Contour: "work"}}
	for _, ok := range []Request{codexStart, codexResume, byContour} {
		if err := ok.Validate(); err != nil {
			t.Fatalf("%s on an account of codex is refused: %v", ok.Kind, err)
		}
	}
	claudeOnCodex := codexStart
	claudeOnCodex.Project = &Project{Path: "/srv/site", Session: "site", Launch: []byte(`{"agent":"codex"}`),
		Account: &AccountRef{Contour: "work", Agent: "claude", Name: "one"}}
	otherContour, claudeResume, unnamed := codexResume, codexResume, codexResume
	otherContour.Account = &AccountRef{Contour: "acme", Agent: "codex", Name: "one"}
	claudeResume.Agent, claudeResume.Contour = "", ""
	unnamed.Account = &AccountRef{Contour: "work", Agent: "codex"}
	for name, c := range map[string]struct {
		r    Request
		says string
	}{
		"no account":       {Request{ID: "a1", Kind: AccountDrop, Target: "one"}, "account"},
		"another kind":     {Request{ID: "a1", Kind: SecretDrop, Target: "one", Account: &AccountRef{Contour: "work", Agent: "claude"}}, "account"},
		"unknown agent":    {Request{ID: "a1", Kind: AccountMake, Target: "one", Account: &AccountRef{Contour: "work", Agent: "gemini"}}, "gemini"},
		"contour up":       {Request{ID: "a1", Kind: AccountMake, Target: "one", Account: &AccountRef{Contour: "..", Agent: "claude"}}, "dot"},
		"account in a dir": {Request{ID: "a1", Kind: AccountMake, Target: "a/b", Account: &AccountRef{Contour: "work", Agent: "claude"}}, "holds"},
		"hidden account":   {Request{ID: "a1", Kind: AccountMake, Target: ".one", Account: &AccountRef{Contour: "work", Agent: "claude"}}, "dot"},
		"named twice":      {Request{ID: "a1", Kind: AccountGuard, Target: "one", Account: &AccountRef{Contour: "work", Agent: "claude", Name: "one"}}, "target"},
		"codex start": {Request{ID: "a1", Kind: SessionOpen, Target: "site", Project: &Project{Path: "/srv/site", Session: "site",
			Account: &AccountRef{Contour: "work", Agent: "codex", Name: "one"}}}, "codex"},
		"start up": {Request{ID: "a1", Kind: SessionOpen, Target: "site", Project: &Project{Path: "/srv/site", Session: "site",
			Account: &AccountRef{Contour: "work", Agent: "claude", Name: ".."}}}, "dot"},
		"contour of a start up": {Request{ID: "a1", Kind: SessionOpen, Target: "site", Project: &Project{Path: "/srv/site",
			Session: "site", Launch: []byte(`{"agent":"codex"}`), Contour: "../work"}}, "holds"},
		"codex on claude's":           {claudeOnCodex, "claude"},
		"resume of another contour":   {otherContour, "acme"},
		"claude resume on an account": {claudeResume, "account"},
		"resume of no account":        {unnamed, "empty"},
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

	resume := Request{ID: "a2", Kind: SessionResume, Target: "site", Agent: ResumeCodex, Contour: "work",
		Resume: "019a2000-0000-7000-8000-00000000a1b2", Account: &AccountRef{Contour: "work", Agent: "codex", Name: "one"}}
	if resp := NewServer("", exec, 0).handle(t.Context(), resume); !resp.OK || resp.Account == nil ||
		resp.Account.Dir != exec.home.Dir {
		t.Errorf("a resume of a codex thread on an account answered %+v: its home was not guarded first", resp)
	}
	if resp := NewServer("", refused, 0).handle(t.Context(), resume); resp.OK || !strings.Contains(resp.Error, "not found") {
		t.Errorf("a resume on a refused home answered %+v", resp)
	}

	var plain *Project
	none := ExecutorFunc(func(_ context.Context, req Request) (string, error) { plain = req.Project; return "", nil })
	if resp := NewServer("", none, 0).handle(t.Context(), start()); resp.OK || plain != nil {
		t.Errorf("an executor with no homes answered %+v", resp)
	}
}
