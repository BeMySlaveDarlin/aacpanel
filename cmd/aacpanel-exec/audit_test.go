package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/executor"
	"aacpanel/internal/heavy"
	"aacpanel/internal/question"
)

type heavyExec struct{ muteExec }

type verdictExec struct{ muteExec }

func (verdictExec) ChecklistCurrent(_ context.Context, target, conversation string, input action.ChecklistInput) (action.ChecklistVerdict, error) {
	if target != "work" || conversation != "conversation" || input.Log != "CALL Edit: main.go" {
		return action.ChecklistVerdict{}, errors.New("wrong checklist input")
	}
	return action.ChecklistVerdict{Current: true, Confidence: 0.7}, nil
}

func (verdictExec) Children(_ context.Context, target, conversation string) ([]action.ChildSession, error) {
	if target != "work" || conversation != "conversation" {
		return nil, errors.New("wrong opening input")
	}
	return []action.ChildSession{{Key: "child"}}, nil
}

func (verdictExec) CheckChild(_ context.Context, target, caller string) (string, error) {
	if target != "child" || caller != "caller" {
		return "", errors.New("wrong check child input")
	}
	return "11111111-1111-4111-8111-111111111111", nil
}

func TestAuditedChecklist(t *testing.T) {
	a := audited{next: verdictExec{}}
	verdict, err := a.ChecklistCurrent(t.Context(), "work", "conversation", action.ChecklistInput{Log: "CALL Edit: main.go"})
	if err != nil || !verdict.Current || verdict.Confidence != 0.7 {
		t.Fatalf("checklist verdict: %+v %v", verdict, err)
	}
	children, err := a.Children(t.Context(), "work", "conversation")
	if err != nil || len(children) != 1 || children[0].Key != "child" {
		t.Fatalf("children: %+v %v", children, err)
	}
	gotChild, err := a.CheckChild(t.Context(), "child", "caller")
	if err != nil || gotChild != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("check child: %q %v", gotChild, err)
	}
	if _, err := (audited{next: muteExec{}}).ChecklistCurrent(t.Context(), "work", "conversation", action.ChecklistInput{}); err == nil {
		t.Fatal("an unavailable classifier was accepted")
	}
	if _, err := (audited{next: muteExec{}}).Children(t.Context(), "work", "conversation"); err == nil {
		t.Fatal("an unavailable opening source was accepted")
	}
	if _, err := (audited{next: muteExec{}}).CheckChild(t.Context(), "child", "caller"); err == nil {
		t.Fatal("an unavailable child checker was accepted")
	}
}

func (verdictExec) Question(_ context.Context, target, conversation, text, human string, asked []string) (question.Verdict, error) {
	if target != "work" || conversation != "conversation" || text != "Publish?" || human != "Ship it" || !reflect.DeepEqual(asked, []string{"Restart it?"}) {
		return question.Verdict{}, errors.New("wrong classifier input")
	}
	return question.Verdict{What: "Publish?"}, nil
}

func TestAuditedForwardsOpenQuestionsToTheClassifier(t *testing.T) {
	got, err := (audited{next: verdictExec{}}).Question(t.Context(), "work", "conversation", "Publish?", "Ship it", []string{"Restart it?"})
	if err != nil || got.What != "Publish?" {
		t.Fatalf("classifier verdict: %+v %v", got, err)
	}
	if _, err := (audited{next: muteExec{}}).Question(t.Context(), "work", "conversation", "Publish?", "", nil); err == nil {
		t.Fatal("an unavailable classifier was accepted")
	}
}

func (heavyExec) Heavy(context.Context) (*heavy.View, error) {
	return &heavy.View{Slots: 2, Waiting: []heavy.WaitingView{{Place: 1, Session: "lab"}}}, nil
}

func TestAuditedForwardsTheHeavyQueue(t *testing.T) {
	got, err := (audited{next: heavyExec{}}).Heavy(t.Context())
	if err != nil || got == nil || got.Slots != 2 || got.Waiting[0].Session != "lab" {
		t.Fatalf("the journal wrapper loses the queue: %+v, %v", got, err)
	}
	if _, err := (audited{next: muteExec{}}).Heavy(t.Context()); err == nil {
		t.Error("the journal wrapper hides an unavailable queue")
	}
}

func TestAuditedForwardsTheQuestion(t *testing.T) {
	want := &action.Permission{Tool: "Bash command", Options: []action.PermOption{{N: 1, Text: "Yes"}}}
	a := audited{next: askingExec{perm: want}}

	asker, ok := any(a).(action.Asker)
	if !ok {
		t.Fatal("the journal wrapper does not implement action.Asker — the server will answer \"cannot do it\" " +
			"while the parsing works")
	}
	got, err := asker.Permission(t.Context(), "aacpanel")
	if err != nil {
		t.Fatalf("the question did not pass through the wrapper: %v", err)
	}
	if got == nil || got.Tool != want.Tool {
		t.Errorf("the wrapper returned %+v, the dialog of the executor was expected", got)
	}
}

func TestAuditedSaysWhenExecutorCannotAsk(t *testing.T) {
	asker, ok := any(audited{next: muteExec{}}).(action.Asker)
	if !ok {
		t.Fatal("the journal wrapper does not implement action.Asker")
	}
	if _, err := asker.Permission(t.Context(), "aacpanel"); err == nil {
		t.Error("an executor unable to read dialogs said nothing instead of refusing")
	}
}

func TestAuditedForwardsWhatTheHostCanDo(t *testing.T) {
	able, ok := any(audited{next: ableExec{kinds: []action.Kind{action.ContainerStop}}}).(action.Capable)
	if !ok {
		t.Fatal("the journal wrapper does not implement action.Capable — the panel gets the full list " +
			"on a machine where half of the actions cannot be carried out")
	}
	got := able.Kinds()
	if len(got) != 1 || got[0] != action.ContainerStop {
		t.Errorf("the wrapper returned %v, the list of the executor was expected", got)
	}
}

func TestAuditedKeepsFullListForOlderExecutor(t *testing.T) {
	able, ok := any(audited{next: muteExec{}}).(action.Capable)
	if !ok {
		t.Fatal("the journal wrapper does not implement action.Capable")
	}
	if got := able.Kinds(); len(got) != len(action.Kinds) {
		t.Errorf("an executor with no Capable got %d actions out of %d", len(got), len(action.Kinds))
	}
}

type ableExec struct{ kinds []action.Kind }

func (e ableExec) Execute(context.Context, action.Request) (string, error) { return "", nil }
func (e ableExec) Kinds() []action.Kind                                    { return e.kinds }

type askingExec struct{ perm *action.Permission }

func (e askingExec) Execute(context.Context, action.Request) (string, error) { return "", nil }
func (e askingExec) Permission(context.Context, string) (*action.Permission, error) {
	return e.perm, nil
}

type muteExec struct{}

func (muteExec) Execute(context.Context, action.Request) (string, error) {
	return "", errors.New("cannot do it")
}

// Every question the server asks goes through the wrapper, and the server finds
// out whether one is answered by what the wrapper implements: a question it
// forgets to pass on is answered "cannot" on a host whose executor can.
func TestAuditedPassesOnEveryQuestion(t *testing.T) {
	var a any = audited{next: modelsExec{}}
	for name, ok := range map[string]bool{
		"Asker":       func() bool { _, ok := a.(action.Asker); return ok }(),
		"WindowAsker": func() bool { _, ok := a.(action.WindowAsker); return ok }(),
		"ModelsAsker": func() bool { _, ok := a.(action.ModelsAsker); return ok }(),
		"McpAsker":    func() bool { _, ok := a.(action.McpAsker); return ok }(),
		"StatusAsker": func() bool { _, ok := a.(action.StatusAsker); return ok }(),
		"Capable":     func() bool { _, ok := a.(action.Capable); return ok }(),
	} {
		if !ok {
			t.Errorf("the journal wrapper does not implement action.%s", name)
		}
	}
	got, err := a.(action.ModelsAsker).Models(t.Context(), "aacpanel")
	if err != nil || got == nil || got.Transport != "stream" {
		t.Errorf("the question about models came back as %+v, %v", got, err)
	}
	if _, err := any(audited{next: muteExec{}}).(action.ModelsAsker).Models(t.Context(), "aacpanel"); err == nil {
		t.Error("an executor that does not know models said nothing instead of refusing")
	}
	mcp, err := a.(action.McpAsker).Mcp(t.Context(), "aacpanel", false)
	if err != nil || mcp == nil || len(mcp.Servers) != 1 {
		t.Errorf("the question about MCP came back as %+v, %v", mcp, err)
	}
	if mcp, err := a.(action.McpAsker).Mcp(t.Context(), "aacpanel", true); err != nil || mcp == nil || len(mcp.Servers) != 2 {
		t.Errorf("the discovery of MCP came back as %+v, %v", mcp, err)
	}
	if _, err := any(audited{next: muteExec{}}).(action.McpAsker).Mcp(t.Context(), "aacpanel", false); err == nil {
		t.Error("an executor that does not know MCP said nothing instead of refusing")
	}
	status, err := a.(action.StatusAsker).Status(t.Context(), "aacpanel")
	if err != nil || status == nil || status.Version != "2.1.282" {
		t.Errorf("the question about the session came back as %+v, %v", status, err)
	}
	if _, err := any(audited{next: muteExec{}}).(action.StatusAsker).Status(t.Context(), "aacpanel"); err == nil {
		t.Error("an executor that does not know the session said nothing instead of refusing")
	}
}

type modelsExec struct{ muteExec }

func (modelsExec) Models(context.Context, string) (*action.Models, error) {
	return &action.Models{Transport: "stream"}, nil
}

func (modelsExec) Status(context.Context, string) (*action.Status, error) {
	return &action.Status{Transport: "stream", Version: "2.1.282"}, nil
}

// Mcp answers a discovery with one server more, so a wrapper that loses the
// word asks the other question.
func (modelsExec) Mcp(_ context.Context, _ string, discover bool) (*action.Mcp, error) {
	servers := []action.McpServer{{Name: "docker", Status: "connected"}}
	if discover {
		servers = append(servers, action.McpServer{Name: "late", Status: "changed"})
	}
	return &action.Mcp{Transport: "stream", Servers: servers}, nil
}

type keepingExec struct {
	muteExec
	got *[]action.Guard
}

func (k keepingExec) KeepGuards(_ context.Context, guards []action.Guard) error {
	*k.got = guards
	return nil
}

// The guards reach the executor through the journal wrapper: without it the
// server answers "does not keep" while the host file goes stale unseen.
func TestAuditedForwardsTheGuards(t *testing.T) {
	var got []action.Guard
	keeper, ok := any(audited{next: keepingExec{got: &got}}).(action.GuardKeeper)
	if !ok {
		t.Fatal("the journal wrapper does not implement action.GuardKeeper")
	}
	want := []action.Guard{{Path: "/opt/x", Cap: 80, Restart: true}}
	if err := keeper.KeepGuards(t.Context(), want); err != nil || len(got) != 1 || got[0] != want[0] {
		t.Errorf("the guards reached the executor as %v, %v", got, err)
	}
	if err := any(audited{next: muteExec{}}).(action.GuardKeeper).KeepGuards(t.Context(), want); err == nil {
		t.Error("an executor that keeps no guards said nothing instead of refusing")
	}
}

// The journal wrapper stands between the socket and the executor, and the
// server asks it, not the executor, what it can do: every question the
// executor answers has to pass through the wrapper, or the panel is told
// "this executor cannot" about a thing the executor does — as the side chat,
// the commands and the setup of a session once were.
func TestAuditedAnswersEveryQuestionTheExecutorAnswers(t *testing.T) {
	askers := []reflect.Type{
		reflect.TypeFor[action.Asker](), reflect.TypeFor[action.WindowAsker](), reflect.TypeFor[action.ModelsAsker](),
		reflect.TypeFor[action.McpAsker](), reflect.TypeFor[action.StatusAsker](), reflect.TypeFor[action.CommandsAsker](),
		reflect.TypeFor[action.QuestionAsker](), reflect.TypeFor[action.CardDrafter](), reflect.TypeFor[action.SideAsker](), reflect.TypeFor[action.SetupAsker](), reflect.TypeFor[action.GuardKeeper](),
		reflect.TypeFor[action.ChecklistAsker](), reflect.TypeFor[action.ChildrenAsker](), reflect.TypeFor[action.ChildAsker](),
		reflect.TypeFor[action.Capable](), reflect.TypeFor[action.Opener](), reflect.TypeFor[action.Restarter](), reflect.TypeFor[action.CodexModelsAsker](),
		reflect.TypeFor[action.AgyModelsAsker](), reflect.TypeFor[action.TermsAsker](), reflect.TypeFor[action.SecretsAsker](),
		reflect.TypeFor[action.PluginAsker](), reflect.TypeFor[action.PluginRunner](),
	}
	exec := reflect.TypeFor[*executor.Executor]()
	wrap := reflect.TypeFor[audited]()
	for _, asker := range askers {
		if exec.Implements(asker) && !wrap.Implements(asker) {
			t.Errorf("the executor is a %s and the wrapper is not: the panel is told the executor cannot", asker)
		}
	}
}

type openingExec struct{ muteExec }

func (openingExec) Open(context.Context, action.Request) (string, string, error) {
	return "started", "codex-0000beef", nil
}

// The wrapper passes on the name of the session New brought up: the screen
// opens the session by it.
func TestAuditedPassesOnTheSessionNewBroughtUp(t *testing.T) {
	t.Setenv("AACP_SEEN_DIR", t.TempDir())
	detail, session, err := audited{next: openingExec{}}.Open(t.Context(), action.Request{Kind: action.SessionOpen})
	if err != nil || detail != "started" || session != "codex-0000beef" {
		t.Errorf("New through the wrapper answered %q %q %v", detail, session, err)
	}
}

// Every question the executor answers passes through the journal's wrapper:
// one the wrapper leaves out is answered "does not know" in production, while
// the executor's own tests stay green. The list is read from the sources of
// the action package, so a new kind of question cannot slip past it.
func TestTheWrapperPassesOnEveryQuestionOfTheExecutor(t *testing.T) {
	askers := map[string]reflect.Type{
		"Asker":               reflect.TypeFor[action.Asker](),
		"WindowAsker":         reflect.TypeFor[action.WindowAsker](),
		"ModelsAsker":         reflect.TypeFor[action.ModelsAsker](),
		"McpAsker":            reflect.TypeFor[action.McpAsker](),
		"StatusAsker":         reflect.TypeFor[action.StatusAsker](),
		"SetupAsker":          reflect.TypeFor[action.SetupAsker](),
		"SideAsker":           reflect.TypeFor[action.SideAsker](),
		"QuestionAsker":       reflect.TypeFor[action.QuestionAsker](),
		"CardDrafter":         reflect.TypeFor[action.CardDrafter](),
		"ChecklistAsker":      reflect.TypeFor[action.ChecklistAsker](),
		"ChildrenAsker":       reflect.TypeFor[action.ChildrenAsker](),
		"OpeningAsker":        reflect.TypeFor[action.OpeningAsker](),
		"ChildAsker":          reflect.TypeFor[action.ChildAsker](),
		"CommandsAsker":       reflect.TypeFor[action.CommandsAsker](),
		"TermsAsker":          reflect.TypeFor[action.TermsAsker](),
		"HeavyAsker":          reflect.TypeFor[action.HeavyAsker](),
		"SecretsAsker":        reflect.TypeFor[action.SecretsAsker](),
		"CodexModelsAsker":    reflect.TypeFor[action.CodexModelsAsker](),
		"AgyModelsAsker":      reflect.TypeFor[action.AgyModelsAsker](),
		"ProcessesAsker":      reflect.TypeFor[action.ProcessesAsker](),
		"IntentAsker":         reflect.TypeFor[action.IntentAsker](),
		"HeadroomAsker":       reflect.TypeFor[action.HeadroomAsker](),
		"SleepingAlarmsAsker": reflect.TypeFor[action.SleepingAlarmsAsker](),
		"PluginAsker":         reflect.TypeFor[action.PluginAsker](),
	}
	files, err := filepath.Glob("../../internal/action/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("the sources of the action package were not found: %v", err)
	}
	declared := regexp.MustCompile(`(?m)^type (\w*Asker) interface`)
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range declared.FindAllStringSubmatch(string(body), -1) {
			if _, ok := askers[m[1]]; !ok {
				t.Errorf("action.%s is not in this test's list: add it, and the wrapper's method if the executor answers it", m[1])
			}
		}
	}
	ex, wrapped := reflect.TypeOf(executor.New(nil, "")), reflect.TypeFor[audited]()
	for name, asker := range askers {
		if ex.Implements(asker) && !wrapped.Implements(asker) {
			t.Errorf("the executor answers action.%s, and the journal's wrapper does not pass it on", name)
		}
	}
}

type passingRestartExec struct{ muteExec }

func (passingRestartExec) Restart(context.Context, action.Request) (string, *action.OwnerTransfer, error) {
	return "restarted", &action.OwnerTransfer{From: "11111111-1111-4111-8111-111111111111", Name: "parent", Conversation: "22222222-2222-4222-8222-222222222222"}, nil
}

func TestAuditedPassesTheRestartOwnershipResult(t *testing.T) {
	t.Setenv("AACP_SEEN_DIR", t.TempDir())
	detail, ownership, err := audited{next: passingRestartExec{}}.Restart(t.Context(), action.Request{Kind: action.SessionRestart, Target: "parent"})
	if err != nil || detail != "restarted" || ownership == nil || ownership.Conversation != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("restart through the audit wrapper lost its transfer: %q %+v %v", detail, ownership, err)
	}
}

func TestTerminalCaptureStaysOutOfAudit(t *testing.T) {
	var journal bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&journal)
	t.Cleanup(func() { log.SetOutput(previous) })
	const capture = `{"dead":true,"status":0,"tail":"private-terminal-output","lines":1}`
	wrapped := audited{next: action.ExecutorFunc(func(context.Context, action.Request) (string, error) { return capture, nil })}
	got, err := wrapped.Execute(t.Context(), action.Request{ID: "peek-1", Kind: action.TermPeek, Target: "t-1a2b3c4d"})
	if err != nil || got != capture {
		t.Fatalf("capture changed: %s %v", got, err)
	}
	if strings.Contains(journal.String(), "private-terminal-output") || !strings.Contains(journal.String(), "terminal captured") {
		t.Fatalf("audit: %s", journal.String())
	}
}

type pluginSecretExec struct{ muteExec }

func (pluginSecretExec) PluginOp(context.Context, action.PluginOpRequest) (*action.PluginOpResponse, error) {
	return &action.PluginOpResponse{Secrets: []action.PluginSecretMeta{{ID: "token", Bytes: 12}}}, nil
}

func TestPluginSecretStaysOutOfAudit(t *testing.T) {
	var journal bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&journal)
	t.Cleanup(func() { log.SetOutput(previous) })
	const secretVal = "super-secret-value-never-logged"
	wrapped := audited{next: pluginSecretExec{}}
	_, err := wrapped.PluginOp(t.Context(), action.PluginOpRequest{
		Op:          action.PluginOpSecretPut,
		InstanceID:  "sample_acme",
		SecretID:    "token",
		SecretValue: secretVal,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(journal.String(), secretVal) || !strings.Contains(journal.String(), "plugin.secret_put") {
		t.Fatalf("audit log leaked or omitted plugin secret op: %s", journal.String())
	}
}
