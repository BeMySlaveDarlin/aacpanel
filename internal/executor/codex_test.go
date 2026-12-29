package executor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	"aacpanel/internal/codex/codextest"
	registry "aacpanel/internal/contours"
)

const (
	codexThread = "019a1f00-0000-7000-8000-00000000abcd"
	codexName   = "codex-0000abcd"
)

func TestCodexShellActionReachesTheDaemonAndReturnsItsError(t *testing.T) {
	srv, e := onCodex(t, nil)
	command := "printf '%s\\n' 'a b' | cat"
	req := action.Request{Kind: action.SessionShell, Target: codexName, Text: command, MessageID: "run-from-feed"}
	detail, err := e.Execute(context.Background(), req)
	if err != nil || !strings.Contains(detail, "the command runs in "+codexName) {
		t.Fatalf("shell action = %q, %v", detail, err)
	}
	calls := srv.Calls("thread/shellCommand")
	if len(calls) != 1 {
		t.Fatalf("shell requests = %q", calls)
	}
	var got struct{ ThreadID, Command string }
	if err := json.Unmarshal(calls[0], &got); err != nil {
		t.Fatal(err)
	}
	if got.ThreadID != codexThread || got.Command != command || len(srv.Calls("turn/start")) != 0 {
		t.Errorf("the shell action sent %s and %d model turns", calls[0], len(srv.Calls("turn/start")))
	}
	srv.Refuse("thread/shellCommand")
	detail, err = e.Execute(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "thread/shellCommand") || detail != "" {
		t.Errorf("refused shell action = %q, %v", detail, err)
	}
}

// onCodex starts a fake codex daemon set up by setup and an executor linked
// to it, with no claude session alive. The daemon is set up before the link
// comes: the link reads its threads at once on connecting, and a request that
// waits then reaches it without the wait of a poll.
func onCodex(t *testing.T, setup func(*codextest.Server)) (*codextest.Server, *Executor) {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	sessionFiles(t)
	srv := codextest.New(t)
	srv.Add(codextest.Thread{ID: codexThread, CWD: "/srv/proj", Model: "gpt-test", Created: 1791554348})
	if setup != nil {
		setup(srv)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := New(nil, "")
	e.codex = codex.Start(ctx, []registry.CodexHome{{Dir: srv.Home, Contour: "acme"}}, nil, e.reportCodexTurn)
	t.Cleanup(func() {
		cancel()
		e.codex.Wait()
	})
	waitFor(t, "the executor to see the codex session", func() bool { return len(e.codex.Find(codexName)) == 1 })
	return srv, e
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func askedPermission(t *testing.T, e *Executor) *action.Permission {
	t.Helper()
	var d *action.Permission
	waitFor(t, "the request to reach the executor", func() bool {
		var err error
		d, err = e.Permission(context.Background(), codexName)
		if err != nil {
			t.Fatal(err)
		}
		return d != nil
	})
	return d
}

func decision(t *testing.T, a codextest.Answer) string {
	t.Helper()
	var body struct {
		Decision json.RawMessage `json:"decision"`
	}
	if err := json.Unmarshal(a.Result, &body); err != nil {
		t.Fatal(err)
	}
	return string(body.Decision)
}

func TestCodexPermissionOffersWhatTheDaemonOffersAndSendsThePickAsItIs(t *testing.T) {
	amend := `{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["touch","late.txt"]}}`
	var id int
	srv, e := onCodex(t, func(srv *codextest.Server) {
		id = srv.Ask(codexThread, "item/commandExecution/requestApproval", map[string]any{
			"turnId": "turn-x", "itemId": "exec-1", "command": "/bin/bash -lc 'touch late.txt'",
			"reason":             "it writes outside the sandbox",
			"availableDecisions": []any{"accept", json.RawMessage(amend), "cancel"}})
	})

	d := askedPermission(t, e)
	want := []action.PermOption{
		{N: 1, Text: "Yes"},
		{N: 2, Text: "Yes, and don't ask again for commands that start with `touch late.txt`", Lasting: true},
		{N: 3, Text: "No, and stop: tell Codex what to do differently"},
	}
	if len(d.Options) != len(want) {
		t.Fatalf("the options are %+v", d.Options)
	}
	for i := range want {
		if d.Options[i] != want[i] {
			t.Errorf("option %d is %+v, expected %+v", i+1, d.Options[i], want[i])
		}
	}
	if d.Tool != "Bash" || strings.Join(d.Action, "\n") != "/bin/bash -lc 'touch late.txt'" ||
		d.Fingerprint != "1" || len(d.Note) != 1 || !strings.Contains(d.Note[0], "outside the sandbox") {
		t.Errorf("the permission is %+v", d)
	}

	if _, err := e.Execute(context.Background(), action.Request{Kind: action.SessionPermit, Target: codexName,
		Permit: &action.Permit{Option: 2, Fingerprint: "another"}}); err == nil ||
		!strings.Contains(err.Error(), "changed while you were looking") {
		t.Errorf("a press meant for another request: %v", err)
	}
	if len(srv.Answers()) != 0 {
		t.Fatal("a press meant for another request answered this one")
	}

	detail, err := e.Execute(context.Background(), action.Request{Kind: action.SessionPermit, Target: codexName,
		Permit: &action.Permit{Option: 2, Fingerprint: d.Fingerprint}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the answer to reach the daemon", func() bool { return len(srv.Answers()) == 1 })
	if a := srv.Answers()[0]; a.ID != id || decision(t, a) != amend {
		t.Errorf("the daemon got %d %s, expected %d with %s", a.ID, a.Result, id, amend)
	}
	if !strings.Contains(detail, "don't ask again") {
		t.Errorf("the answer says %q", detail)
	}
}

func TestCodexFileChangeShowsTheChangeTheItemHolds(t *testing.T) {
	srv, e := onCodex(t, func(srv *codextest.Server) {
		srv.Item(codexThread, "turn-x", map[string]any{"type": "fileChange", "id": "patch-1", "status": "inProgress",
			"changes": []any{map[string]any{"path": "/srv/proj/main.go", "kind": map[string]any{"type": "update"},
				"diff": "@@ -1 +1 @@\n-old line\n+new line\n"}}})
		srv.Ask(codexThread, "item/fileChange/requestApproval", map[string]any{"turnId": "turn-x", "itemId": "patch-1"})
	})

	d := askedPermission(t, e)
	if d.Tool != "Edit" || strings.Join(d.Action, "|") != "/srv/proj/main.go|@@ -1 +1 @@|-old line|+new line" {
		t.Errorf("the change reads %q as %s", d.Action, d.Tool)
	}
	var texts []string
	for _, o := range d.Options {
		texts = append(texts, o.Text)
	}
	if strings.Join(texts, "|") != "Yes|Yes, and don't ask again this session|No, go on without it|"+
		"No, and stop: tell Codex what to do differently" {
		t.Errorf("a request that names no decisions offers %q", texts)
	}

	if _, err := e.Execute(context.Background(), action.Request{Kind: action.SessionEscape, Target: codexName}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the answer to reach the daemon", func() bool { return len(srv.Answers()) == 1 })
	if got := decision(t, srv.Answers()[0]); got != `"decline"` {
		t.Errorf("escape answered %s, expected a decline", got)
	}
}

func TestCodexEscapeCancelsWhereNoDeclineIsOffered(t *testing.T) {
	srv, e := onCodex(t, func(srv *codextest.Server) {
		srv.Ask(codexThread, "item/commandExecution/requestApproval", map[string]any{
			"turnId": "turn-x", "itemId": "exec-1", "command": "make", "availableDecisions": []any{"accept", "cancel"}})
	})
	askedPermission(t, e)
	if _, err := e.Execute(context.Background(), action.Request{Kind: action.SessionEscape, Target: codexName}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the answer to reach the daemon", func() bool { return len(srv.Answers()) == 1 })
	if got := decision(t, srv.Answers()[0]); got != `"cancel"` {
		t.Errorf("escape answered %s, expected a cancel", got)
	}
}

func TestCodexSendAndStopGoThroughTheDaemon(t *testing.T) {
	srv, e := onCodex(t, nil)
	ctx := context.Background()

	detail, err := e.Execute(ctx, action.Request{Kind: action.SessionSend, Target: codexName, Text: "run the tests"})
	if err != nil {
		t.Fatal(err)
	}
	if len(srv.Calls("turn/start")) != 1 || !strings.Contains(detail, "a turn started") {
		t.Fatalf("a message to a free session: %q, turn/start %s", detail, srv.Calls("turn/start"))
	}
	detail, err = e.Execute(ctx, action.Request{Kind: action.SessionSend, Target: codexName, Text: "and the linter"})
	if err != nil {
		t.Fatal(err)
	}
	steers := srv.Calls("turn/steer")
	if len(srv.Calls("turn/start")) != 1 || len(steers) != 1 ||
		!strings.Contains(string(steers[0]), `"expectedTurnId":"turn-1"`) ||
		!strings.Contains(detail, "busy — the turn that runs takes it at its next step") {
		t.Fatalf("a message to a busy session: %q, turn/start %s, turn/steer %s", detail, srv.Calls("turn/start"), steers)
	}

	if _, err := e.Execute(ctx, action.Request{Kind: action.SessionStop, Target: codexName}); err != nil {
		t.Fatal(err)
	}
	stops := srv.Calls("turn/interrupt")
	if len(stops) != 1 || !strings.Contains(string(stops[0]), `"turnId":"turn-1"`) {
		t.Errorf("turn/interrupt went as %s", stops)
	}

	// A turn that takes no message leaves it in the panel's queue.
	if _, err := e.Execute(ctx, action.Request{Kind: action.SessionCommand, Target: codexName,
		Command: &action.Command{Name: "compact"}}); err != nil {
		t.Fatal(err)
	}
	detail, err = e.Execute(ctx, action.Request{Kind: action.SessionSend, Target: codexName, Text: "and the docs"})
	if err != nil || !strings.Contains(detail, "runs a turn that takes no message now: the message waits in the "+
		"panel's queue, first, and goes into the first turn that takes it") {
		t.Errorf("a message to a compaction: %q, %v", detail, err)
	}
}

// The answer to a question codex asked without waiting goes into the turn
// that runs, where codex goes on and reads it, and starts a turn on a free
// thread; it never waits in the panel's queue behind the turn it is for.
func TestAnAnswerToAQuestionCodexDidNotWaitForGoesIntoTheTurnThatRuns(t *testing.T) {
	srv, e := onCodex(t, func(srv *codextest.Server) { srv.Running(codexThread, "turn-r") })
	ctx := context.Background()
	answer := action.Request{Kind: action.SessionSend, Target: codexName, Text: "Blue", Asked: "call_ask1"}

	detail, err := e.Execute(ctx, answer)
	if err != nil {
		t.Fatal(err)
	}
	steers := srv.Calls("turn/steer")
	if len(steers) != 1 || !strings.Contains(string(steers[0]), `"expectedTurnId":"turn-r"`) ||
		!strings.Contains(string(steers[0]), `"Blue"`) || len(srv.Calls("turn/start")) != 0 ||
		!strings.Contains(detail, "into the turn that runs") {
		t.Fatalf("the answer to a busy thread said %q, steered %s, started %s", detail, steers, srv.Calls("turn/start"))
	}

	srv.Set(codexThread, "idle")
	detail, err = e.Execute(ctx, answer)
	if err != nil {
		t.Fatal(err)
	}
	if len(srv.Calls("turn/start")) != 1 || len(srv.Calls("turn/steer")) != 1 || !strings.Contains(detail, "a turn started") {
		t.Errorf("the answer to a free thread said %q, started %s", detail, srv.Calls("turn/start"))
	}
}

// The sheet of the question sends its answer as the words the screen puts
// together of it — a head, each question with what was picked or written, and
// the note beside the pick, a line each and indented under the question. The
// action takes them as they are, and codex gets them whole, the lines and
// their indents kept, into the turn that runs or as the turn a free thread
// starts: the feed reads the answer back off these very words, and one space
// lost turns its card into a bubble.
func TestAComposedAnswerReachesCodexWhole(t *testing.T) {
	srv, e := onCodex(t, func(srv *codextest.Server) { srv.Running(codexThread, "turn-r") })
	ctx := context.Background()
	const composed = "The answers to your 2 questions:\n\n" +
		"Which theme should the page take?\n   Dark\n   note: keep the contrast high\n   on every page\n\n" +
		"Should the logo stay?\n   Drop it, the title\n   \n   is enough"
	answer := action.Request{ID: "a-composed", Kind: action.SessionSend, Target: codexName, Text: composed,
		Asked: "call_ask_logo"}
	if err := answer.Validate(); err != nil {
		t.Fatalf("the composed answer is refused: %v", err)
	}
	said := func(raw json.RawMessage) string {
		var params struct {
			Input []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(raw, &params); err != nil || len(params.Input) != 1 || params.Input[0].Type != "text" {
			t.Fatalf("the input went as %s: %v", raw, err)
		}
		return params.Input[0].Text
	}

	if _, err := e.Execute(ctx, answer); err != nil {
		t.Fatal(err)
	}
	steers := srv.Calls("turn/steer")
	if len(steers) != 1 || said(steers[0]) != composed || len(srv.Calls("turn/start")) != 0 {
		t.Fatalf("the turn that runs got %s and turns started %s, want the composed answer whole in the turn",
			steers, srv.Calls("turn/start"))
	}

	srv.Set(codexThread, "idle")
	if _, err := e.Execute(ctx, answer); err != nil {
		t.Fatal(err)
	}
	starts := srv.Calls("turn/start")
	if len(starts) != 1 || said(starts[0]) != composed {
		t.Fatalf("the turn the answer started got %s, want the composed answer whole", starts)
	}
}

// Words of one's own typed in the composer while the question hangs are its
// answer as a tap is, and come named as any message of the composer does: the
// turn that runs takes them under the name they came with, and the answer
// never stands in the panel's queue, so there is nothing of it to take back.
func TestAnAnswerFromTheComposerGoesIntoTheTurnUnderItsName(t *testing.T) {
	srv, e := onCodex(t, func(srv *codextest.Server) { srv.Running(codexThread, "turn-r") })
	ctx := context.Background()
	const answering = "6a1d2b3c-4d5e-4f60-9b7c-8d9e0f1a2b3c"

	detail, err := e.Execute(ctx, action.Request{Kind: action.SessionSend, Target: codexName,
		Text: "Drop it, the title is enough", MessageID: answering, Asked: "call_ask_logo"})
	if err != nil {
		t.Fatal(err)
	}
	steers := srv.Calls("turn/steer")
	if len(steers) != 1 || !strings.Contains(string(steers[0]), `"expectedTurnId":"turn-r"`) ||
		!strings.Contains(string(steers[0]), `"clientUserMessageId":"`+answering+`"`) ||
		!strings.Contains(string(steers[0]), `"Drop it, the title is enough"`) ||
		len(srv.Calls("turn/start")) != 0 || !strings.Contains(detail, "into the turn that runs") {
		t.Fatalf("the answer said %q, steered %s, started %s", detail, steers, srv.Calls("turn/start"))
	}

	if _, err := e.Execute(ctx, action.Request{Kind: action.SessionUnqueue, Target: codexName,
		MessageID: answering}); err == nil || !strings.Contains(err.Error(), "already delivered") {
		t.Errorf("the answer was taken back from the queue: %v", err)
	}
}

// An agent of a codex thread is stopped in its own thread: the turn it runs
// there is interrupted, by the id of that thread. A thread the session did
// not start is no agent of it and is not touched, and an agent with no turn
// running has nothing to stop.
func TestAStopOfAnAgentOfACodexSessionInterruptsTheTurnOfItsOwnThread(t *testing.T) {
	const (
		agent    = "019a1f00-0000-7000-8000-0000000000a1"
		stranger = "019a1f00-0000-7000-8000-0000000000b1"
	)
	srv, e := onCodex(t, func(srv *codextest.Server) {
		srv.Add(codextest.Thread{ID: agent, Parent: codexThread, CWD: "/srv/proj", Model: "gpt-test", Created: 1791554349})
		srv.Running(agent, "turn-a")
		srv.Add(codextest.Thread{ID: stranger, CWD: "/srv/proj", Model: "gpt-test", Created: 1791554350})
		srv.Running(stranger, "turn-s")
	})
	stop := func(id string) (string, error) {
		return e.Execute(context.Background(), action.Request{Kind: action.AgentStop, Target: codexName,
			Work: &action.Work{ID: id}})
	}

	if _, err := stop(stranger); err == nil || !strings.Contains(err.Error(), "no agent this session started") {
		t.Errorf("a stop of a thread the session did not start: %v", err)
	}
	if calls := srv.Calls("turn/interrupt"); len(calls) != 0 {
		t.Fatalf("a thread that is no agent of the session was interrupted: %s", calls)
	}

	detail, err := stop(agent)
	if err != nil {
		t.Fatal(err)
	}
	calls := srv.Calls("turn/interrupt")
	if len(calls) != 1 || !strings.Contains(string(calls[0]), `"threadId":"`+agent+`"`) ||
		!strings.Contains(string(calls[0]), `"turnId":"turn-a"`) || !strings.Contains(detail, "is stopped") {
		t.Errorf("the stop of the agent said %q and interrupted %s", detail, calls)
	}

	detail, err = stop(agent)
	if err != nil || !strings.Contains(detail, "not running a turn any more") || len(srv.Calls("turn/interrupt")) != 1 {
		t.Errorf("a stop of an agent that runs no turn: %q, %v", detail, err)
	}
}

// A secret a thread of codex asked for is saved as any secret is, and the
// thread is told its path as the panel tells it anything — a turn of its own
// on a free thread — with the names of its keys and never a value.
func TestASecretOfACodexSessionIsSavedAndTheThreadToldItsPath(t *testing.T) {
	srv, e := onCodex(t, nil)
	dir := SecretsDir()
	text := "GH_TOKEN=" + marker + "\n"

	detail, err := e.Execute(context.Background(), action.Request{ID: "1", Kind: action.SecretPut, Target: codexName,
		Secret: &action.Secret{Name: "github-token", Text: text, Act: strings.Repeat("a", 32)}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "github-token")
	if raw, err := os.ReadFile(path); err != nil || string(raw) != text || modeOf(t, path) != 0o600 {
		t.Fatalf("the file holds %q (%v)", raw, err)
	}
	turns := srv.Calls("turn/start")
	if len(turns) != 1 || !strings.Contains(string(turns[0]), `The secret \"github-token\" is saved: `+path) ||
		!strings.Contains(string(turns[0]), "Keys: GH_TOKEN.") || !strings.Contains(string(turns[0]), "(act "+strings.Repeat("a", 32)+")") {
		t.Fatalf("the thread was told %s", turns)
	}
	if strings.Contains(string(turns[0]), marker) || strings.Contains(detail, marker) ||
		!strings.Contains(detail, "told "+codexName) {
		t.Errorf("the notepad went past the file: %q, %s", detail, turns)
	}
}

func TestEveryOtherActionOnACodexSessionIsRefused(t *testing.T) {
	_, e := onCodex(t, nil)
	ctx := context.Background()
	taken := map[action.Kind]bool{action.SessionSend: true, action.SessionLetter: true, action.SessionStop: true, action.SessionEscape: true,
		action.SessionPermit: true, action.SessionClose: true, action.SessionSet: true, action.SessionUnqueue: true,
		action.SessionFile: true, action.SessionShell: true, action.SessionAnswer: true, action.SessionDismiss: true, action.SessionCommand: true,
		action.SessionRename: true, action.SessionParent: true, action.SessionDetach: true, action.TaskStop: true, action.AgentStop: true, action.SecretPut: true,
		action.SessionRestart: true, action.SessionReset: true, action.SessionConvert: true, action.SessionMcp: true, action.ObserverStop: true, action.AlarmCancel: true, action.SessionPin: true, action.SessionRole: true, action.SessionChecklist: true, action.SessionIntent: true}
	for _, k := range action.Kinds {
		if !sessionTarget(k) || taken[k] {
			continue
		}
		_, err := e.Execute(ctx, action.Request{Kind: k, Target: codexName})
		if err == nil || !strings.Contains(err.Error(), codexName+" is a codex session") {
			t.Errorf("%s on a codex session: %v", k, err)
		}
	}

	asks := map[string]func() error{
		"window":   func() error { _, err := e.Window(ctx, codexName); return err },
		"status":   func() error { _, err := e.Status(ctx, codexName); return err },
		"commands": func() error { _, err := e.Commands(ctx, codexName); return err },
		"side":     func() error { _, err := e.Side(ctx, codexName, "why?", nil); return err },
		"setup":    func() error { _, err := e.Setup(ctx, codexName, action.SetupAgents); return err },
	}
	for name, ask := range asks {
		if err := ask(); err == nil || !strings.Contains(err.Error(), "is a codex session") {
			t.Errorf("the %s question about a codex session: %v", name, err)
		}
	}
}

func TestASharedClaudeAndCodexNameIsAmbiguous(t *testing.T) {
	_, e := onCodex(t, nil)
	procFS(t, fakeProc{pid: 5001, comm: "claude", ppid: 1, cwd: "/srv/proj", start: "5555", args: []string{"claude"}})
	sessionFiles(t, fakeSession{pid: 5001, name: codexName, start: "5555"})

	th, err := e.codexSession(codexName)
	if !errors.Is(err, action.ErrSessionAmbiguous) || th != nil || !strings.Contains(err.Error(), "Claude, pid 5001") {
		t.Errorf("a shared Claude and Codex name was not refused: %+v, %v", th, err)
	}
}

// The models codex offers come from the daemon's own catalogue, every page of
// it, each with the efforts it takes and the one it starts at; a model codex
// keeps out of its picker stays out. The question names no session and asks
// no thread: a launch parameter is picked before any session runs.
func TestCodexModelsAreTheDaemonsCatalogue(t *testing.T) {
	srv, e := onCodex(t, func(srv *codextest.Server) {
		srv.Catalogue(
			codextest.Model{ID: "gpt-5.5-codex", Model: "gpt-5.5-codex", Name: "GPT-5.5 Codex",
				Efforts: []string{"low", "medium", "high", "xhigh"}, Default: "medium"},
			codextest.Model{ID: "gpt-5.5", Model: "gpt-5.5", Name: "GPT-5.5", Efforts: []string{"minimal", "low", "high"}, Default: "low"},
			codextest.Model{ID: "gpt-old", Model: "gpt-old", Name: "GPT old", Efforts: []string{"medium"}, Hidden: true},
			codextest.Model{ID: "gpt-5.5-mini", Model: "gpt-5.5-mini", Name: "GPT-5.5 mini", Efforts: []string{"medium"}, Default: "medium"},
		)
	})
	got, err := e.CodexModels(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []action.CodexModel{
		{Model: "gpt-5.5-codex", Name: "GPT-5.5 Codex", Efforts: []string{"low", "medium", "high", "xhigh"}, Effort: "medium"},
		{Model: "gpt-5.5", Name: "GPT-5.5", Efforts: []string{"minimal", "low", "high"}, Effort: "low"},
		{Model: "gpt-5.5-mini", Name: "GPT-5.5 mini", Efforts: []string{"medium"}, Effort: "medium"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the models are\n%+v\nmeant\n%+v", got, want)
	}
	if n := len(srv.Calls("model/list")); n != 2 {
		t.Errorf("model/list was asked %d times — the catalogue is two pages", n)
	}
	if n := len(srv.Calls("thread/resume")) + len(srv.Calls("turn/start")); n != 0 {
		t.Errorf("listing the models touched a thread %d times", n)
	}
}

// The modes a request names for codex are the ones the link knows how to set.
func TestTheCodexModesOfAnActionAreTheLinks(t *testing.T) {
	if !reflect.DeepEqual(action.CodexModes, codex.Modes) {
		t.Errorf("an action offers %v, and the link sets %v", action.CodexModes, codex.Modes)
	}
}

func codexCatalogue(srv *codextest.Server) {
	srv.Catalogue(
		codextest.Model{ID: "gpt-test", Model: "gpt-test", Name: "GPT test", Efforts: []string{"low", "high"}, Default: "low"},
		codextest.Model{ID: "gpt-other", Model: "gpt-other", Name: "GPT other", Efforts: []string{"medium", "ultra"},
			Default: "medium"},
	)
}

func set(s action.Setting) action.Request {
	return action.Request{Kind: action.SessionSet, Target: codexName, Setting: &s}
}

// A model, an effort, a mode and the plan of a codex session change through
// its daemon, checked against the daemon's catalogue first; what codex has no
// way for is refused with the reason.
func TestCodexSettingsGoThroughTheDaemon(t *testing.T) {
	srv, e := onCodex(t, codexCatalogue)
	ctx := context.Background()
	on := true

	detail, err := e.Execute(ctx, set(action.Setting{Model: "gpt-other", Effort: "ultra"}))
	if err != nil || detail != codexName+" runs gpt-other at the ultra effort from its next turn" {
		t.Fatalf("a model with its effort: %q, %v", detail, err)
	}
	for _, c := range []struct {
		set  action.Setting
		says string
	}{
		{action.Setting{Model: "gpt-z"}, "codex offers no model"},
		{action.Setting{Effort: "high"}, `gpt-other does not take the effort "high"`},
		{action.Setting{Mode: "default"}, "it has no default mode; its modes are plan, ask, acceptEdits, auto"},
		{action.Setting{Model: "gpt-test", Scope: action.ScopeDefault}, "config.toml"},
	} {
		if _, err := e.Execute(ctx, set(c.set)); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%+v: %v, meant to say %q", c.set, err, c.says)
		}
	}
	if detail, err := e.Execute(ctx, set(action.Setting{Mode: "auto"})); err != nil || !strings.Contains(detail, "the auto mode") {
		t.Errorf("the auto mode: %q, %v", detail, err)
	}
	if detail, err := e.Execute(ctx, set(action.Setting{Plan: &on})); err != nil || !strings.Contains(detail, "plans") {
		t.Errorf("plan mode: %q, %v", detail, err)
	}
	if th := srv.Settings(codexThread); th.Model != "gpt-other" || th.Effort != "ultra" || !th.Plan ||
		th.Reviewer != "auto_review" || th.Profile != ":workspace" {
		t.Errorf("the thread runs with %+v", th)
	}
	if n := len(srv.Calls("thread/settings/update")); n != 3 {
		t.Errorf("thread/settings/update went %d times for three changes", n)
	}

	srv.Refuse("thread/settings/update")
	detail, err = e.Execute(ctx, set(action.Setting{Model: "gpt-test"}))
	if err != nil || !strings.Contains(detail, "goes with the next message") || !strings.Contains(detail, "gpt-test at the low effort") {
		t.Errorf("a model on a daemon that does not change a running thread: %q, %v", detail, err)
	}
	if _, err := e.Execute(ctx, set(action.Setting{Mode: "ask"})); err == nil || !strings.Contains(err.Error(), "unknown variant") {
		t.Errorf("a mode on a daemon that does not change a running thread: %v", err)
	}
}

// A message for a codex session whose turn takes none waits in the panel's
// queue and is taken back from there; one that went is a turn's already.
func TestCodexUnqueueTakesBackWhatWaits(t *testing.T) {
	srv, e := onCodex(t, nil)
	ctx := context.Background()
	if _, err := e.Execute(ctx, action.Request{Kind: action.SessionCommand, Target: codexName,
		Command: &action.Command{Name: "compact"}}); err != nil {
		t.Fatal(err)
	}
	id := "8b0c6a52-9f1e-4d39-a2ad-5b5e6f7f0a11"
	if _, err := e.Execute(ctx, action.Request{Kind: action.SessionSend, Target: codexName, Text: "later",
		MessageID: id}); err != nil {
		t.Fatal(err)
	}
	detail, err := e.Execute(ctx, action.Request{Kind: action.SessionUnqueue, Target: codexName, MessageID: id})
	if err != nil || !strings.Contains(detail, "taken back") {
		t.Fatalf("taking back: %q, %v", detail, err)
	}
	if _, err := e.Execute(ctx, action.Request{Kind: action.SessionUnqueue, Target: codexName, MessageID: id}); err == nil ||
		!strings.Contains(err.Error(), "already delivered") {
		t.Errorf("taking back twice: %v", err)
	}
	srv.Set(codexThread, "idle")
	time.Sleep(6 * codex.PollEvery)
	if n := len(srv.Calls("turn/start")); n != 0 {
		t.Errorf("a message taken back went as %d turns", n)
	}
}

// A picture goes into the turn as a file codex reads itself, any other file
// as its path after the caption; both are where a claude session gets them.
func TestCodexFileSendsPicturesAsImagesAndFilesAsPaths(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(filesEnv, dir)
	srv, e := onCodex(t, nil)
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	detail, err := e.Execute(context.Background(), action.Request{Kind: action.SessionFile, Target: codexName,
		Text: "look at both", Files: []action.File{{Name: "shot.png", Data: png}, {Name: "notes.txt", Data: []byte("words")}}})
	if err != nil {
		t.Fatal(err)
	}
	starts := srv.Calls("turn/start")
	if len(starts) != 1 {
		t.Fatalf("turn/start went %d times", len(starts))
	}
	var p struct {
		Input []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Path string `json:"path"`
		} `json:"input"`
	}
	if err := json.Unmarshal(starts[0], &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Input) != 2 || p.Input[0].Type != "text" || p.Input[1].Type != "localImage" ||
		!strings.HasPrefix(p.Input[0].Text, "look at both\n"+dir+"/") || !strings.HasSuffix(p.Input[0].Text, "-notes.txt") ||
		!strings.HasPrefix(p.Input[1].Path, dir+"/") || !strings.HasSuffix(p.Input[1].Path, "-shot.png") {
		t.Errorf("the turn went with %+v", p.Input)
	}
	for _, path := range []string{p.Input[1].Path, strings.Split(p.Input[0].Text, "\n")[1]} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("a file the turn names is not there: %v", err)
		}
	}
	if !strings.Contains(detail, "2 files") {
		t.Errorf("the answer says %q", detail)
	}
}

// What only codex takes is refused for claude before the session is looked
// for.
func TestClaudeRefusesWhatOnlyCodexTakes(t *testing.T) {
	e := New(nil, "")
	on := true
	for _, c := range []struct {
		set  action.Setting
		says string
	}{
		{action.Setting{Plan: &on}, "no plan switch"},
		{action.Setting{Model: "sonnet", Effort: "high"}, "one setting at a time"},
		{action.Setting{Model: "gpt-6.1-sol"}, `no model "gpt-6.1-sol"`},
		{action.Setting{Effort: "ultra"}, `no effort "ultra"`},
	} {
		if _, err := e.sessionSet(context.Background(), "aacpanel", &c.set); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%+v for claude: %v", c.set, err)
		}
	}
}
