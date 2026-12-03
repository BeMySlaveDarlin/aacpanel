package executor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/action"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/launcher"
)

// notServed tells whether an error is the refusal of an agent the host's
// agents leave out, naming the agent and the key that left it out.
func notServed(err error, agent string) bool {
	return err != nil && strings.Contains(err.Error(), agent+" is not among the agents this host serves") &&
		strings.Contains(err.Error(), registry.AgentsEnv)
}

// claude left out of the host's agents is started by no New, session_open or
// resume, whatever the map says the project runs: the refusal names the key,
// and the launcher never runs.
func TestClaudeLeftOutStartsNoSession(t *testing.T) {
	ctx := context.Background()
	root, dir := launchDir(t, "aacpanel")
	trustFile(t, map[string]bool{dir: true})
	t.Setenv(projectRootsEnv, root)
	log := fakeLauncher(t, launcher.Report{Session: "aacpanel", Konsole: 1234, Agent: 1235})
	e, _ := newTest(t, "")
	t.Setenv(registry.AgentsEnv, "codex")

	project := func() *action.Project { return &action.Project{Path: dir, Session: "aacpanel"} }
	if _, err := e.Execute(ctx, openWith(action.SessionOpen, project(), "")); !notServed(err, "claude") {
		t.Errorf("New of claude on a host serving codex alone answered %v", err)
	}
	const uuid = "e29e01f1-748c-4a99-9fd6-e3d8827ed5d1"
	if _, err := e.Execute(ctx, openWith(action.SessionResume, project(), uuid)); !notServed(err, "claude") {
		t.Errorf("a resume of claude on a host serving codex alone answered %v", err)
	}
	if raw, err := os.ReadFile(log); err == nil {
		t.Errorf("the launcher ran for an agent the host does not serve: %q", raw)
	}
}

// codex left out of the host's agents starts no thread and resumes none,
// though the executor still holds a link to a daemon of an earlier choice.
func TestCodexLeftOutStartsNoThread(t *testing.T) {
	srv, e, p := onCodexContour(t)
	t.Setenv(registry.AgentsEnv, "claude")
	if _, _, err := open(t, e, p, `{"agent":"codex"}`); !notServed(err, "codex") {
		t.Errorf("New of codex on a host serving claude alone answered %v", err)
	}
	const past = "019a2000-0000-7000-8000-00000000a1b2"
	resume := action.Request{Kind: action.SessionResume, Target: "shop", Resume: past, Agent: action.ResumeCodex,
		Contour: "acme"}
	if _, _, err := e.Open(context.Background(), resume); !notServed(err, "codex") {
		t.Errorf("a resume of codex on a host serving claude alone answered %v", err)
	}
	if n := len(srv.Calls("thread/start")) + len(srv.Calls("thread/resume")); n != 0 {
		t.Errorf("the daemon was asked %d times to start or resume a thread", n)
	}
}

// No account is made for an agent the host's agents leave out; one of an
// agent it serves is made as before.
func TestNoAccountIsMadeForAnAgentLeftOut(t *testing.T) {
	root, _ := panelRoot(t, "1")
	t.Setenv(registry.AgentsEnv, "claude")
	e := &Executor{}
	if _, err := e.Execute(t.Context(), accountRequest(action.AccountMake, "work", "codex", "one")); !notServed(err, "codex") {
		t.Errorf("a make of an account of codex on a host serving claude alone answered %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "contours", "work", "codex")); !os.IsNotExist(err) {
		t.Errorf("the refused account left codex's directory in the contour: %v", err)
	}
	mustExecute(t, e, accountRequest(action.AccountMake, "work", "claude", "one"))
}

// A claude start of a project the service names by its contour alone — no
// account, no config directory — is refused, and the launcher never runs: it
// would start claude in ~/.claude. The host's main session, which is no
// project of the map, starts there by right.
func TestClaudeWithNoHomeStartsNoSession(t *testing.T) {
	ctx := context.Background()
	root, dir := launchDir(t, "aacpanel")
	trustFile(t, map[string]bool{dir: true})
	t.Setenv(projectRootsEnv, root)
	log := fakeLauncher(t, launcher.Report{Session: "aacpanel", Konsole: 1234, Agent: 1235})
	e, _ := newTest(t, "")

	project := func() *action.Project { return &action.Project{Path: dir, Session: "aacpanel", Contour: "work"} }
	homeless := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "claude has no home for a session of "+dir)
	}
	if _, err := e.Execute(ctx, openWith(action.SessionOpen, project(), "")); !homeless(err) {
		t.Errorf("New of claude with no home answered %v", err)
	}
	const uuid = "e29e01f1-748c-4a99-9fd6-e3d8827ed5d1"
	if _, err := e.Execute(ctx, openWith(action.SessionResume, project(), uuid)); !homeless(err) {
		t.Errorf("a resume of claude with no home answered %v", err)
	}
	summary := req(action.TaskSummary, "aacpanel")
	summary.Project, summary.Contour, summary.Text = project(), "work", "the tasks"
	if _, err := e.Execute(ctx, summary); !homeless(err) {
		t.Errorf("a summary of tasks with no home answered %v", err)
	}
	if raw, err := os.ReadFile(log); err == nil {
		t.Errorf("the launcher ran for claude with no home: %q", raw)
	}
	if err := claudeHomed(homeProject(root, "home")); err != nil {
		t.Errorf("the host's main session was refused: %v", err)
	}
}
