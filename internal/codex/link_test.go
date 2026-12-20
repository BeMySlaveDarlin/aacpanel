package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"aacpanel/internal/codex/codextest"
	"aacpanel/internal/stream"
)

func TestMain(m *testing.M) {
	PollEvery = 20 * time.Millisecond
	redialEvery = 50 * time.Millisecond
	stopPoll = 10 * time.Millisecond
	readyPoll = 10 * time.Millisecond
	CallWait = 3 * time.Second
	os.Exit(m.Run())
}

func TestShellCommandUsesTheThreadsShellAndReturnsDaemonErrors(t *testing.T) {
	srv, l := linked(t, idle(threadA))
	until(t, "the thread", written(t, threadA))
	command := "printf '%s\\n' 'a b' | cat > result.txt"
	if err := l.ShellCommand(context.Background(), threadA, command); err != nil {
		t.Fatal(err)
	}
	calls := srv.Calls("thread/shellCommand")
	if len(calls) != 1 {
		t.Fatalf("shell requests = %q", calls)
	}
	var got map[string]any
	if err := json.Unmarshal(calls[0], &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["threadId"] != threadA || got["command"] != command {
		t.Errorf("shell request = %s", calls[0])
	}
	srv.Refuse("thread/shellCommand")
	if err := l.ShellCommand(context.Background(), threadA, command); err == nil || !strings.Contains(err.Error(), "thread/shellCommand") {
		t.Errorf("daemon refusal = %v", err)
	}
}

func TestShellDaemonEmitsUserShellItemsAndKeepsTheirHistory(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprint(busy), func(t *testing.T) {
			srv := codextest.New(t)
			srv.Add(idle(threadA))
			srv.ShellResult("ready\n", 7)
			if busy {
				srv.Running(threadA, "model-turn")
			}
			notes := make(chan message, 8)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, err := dial(ctx, srv.Socket(), func(m message) { notes <- m })
			if err != nil {
				t.Fatal(err)
			}
			defer c.disconnect()
			var ack map[string]any
			if err := c.call(ctx, "thread/shellCommand", map[string]any{"threadId": threadA, "command": "printf ready"}, &ack); err != nil {
				t.Fatal(err)
			}
			if ack == nil || len(ack) != 0 {
				t.Errorf("shell acknowledgement = %v", ack)
			}
			var turnID, itemID string
			for _, method := range []string{"item/started", "item/commandExecution/outputDelta", "item/completed"} {
				var m message
				select {
				case m = <-notes:
				case <-ctx.Done():
					t.Fatal("the shell item lifecycle did not arrive")
				}
				var p struct {
					ThreadID, TurnID, ItemID, Delta string
					Item                            struct {
						ID, Type, Source, Status, Command, CWD, AggregatedOutput string
						ExitCode                                                 *int
					}
				}
				if err := json.Unmarshal(m.Params, &p); err != nil {
					t.Fatal(err)
				}
				if m.Method != method || p.ThreadID != threadA || p.TurnID == "" {
					t.Fatalf("shell notification = %s %s, expected %s", m.Method, m.Params, method)
				}
				if method == "item/commandExecution/outputDelta" {
					if p.ItemID != itemID || p.Delta != "ready\n" || p.TurnID != turnID {
						t.Errorf("shell output = %s", m.Params)
					}
					continue
				}
				it := p.Item
				if it.Type != "commandExecution" || it.Source != "userShell" || it.Command != "printf ready" || it.CWD != "/srv/proj" {
					t.Errorf("shell item = %s", m.Params)
				}
				if method == "item/started" {
					itemID, turnID = it.ID, p.TurnID
					if itemID == "" || it.Status != "inProgress" || it.ExitCode != nil {
						t.Errorf("shell start = %s", m.Params)
					}
				} else if it.ID != itemID || p.TurnID != turnID || it.Status != "failed" || it.AggregatedOutput != "ready\n" || it.ExitCode == nil || *it.ExitCode != 7 {
					t.Errorf("shell end = %s", m.Params)
				}
			}
			var history struct {
				Data []struct{ Item map[string]any }
			}
			if err := c.call(ctx, "thread/items/list", map[string]any{"threadId": threadA, "turnId": turnID}, &history); err != nil {
				t.Fatal(err)
			}
			if len(history.Data) != 1 || history.Data[0].Item["source"] != "userShell" || history.Data[0].Item["exitCode"] != float64(7) {
				t.Errorf("shell history = %+v", history)
			}
			if busy && turnID != "model-turn" {
				t.Errorf("an auxiliary shell started turn %s", turnID)
			}
		})
	}
}

const (
	threadA = "019a1f00-0000-7000-8000-00000000abcd"
	threadB = "019a1f00-0000-7000-8000-0000000000ef"
)

// linked starts a fake daemon with the thread on it and a link to it. The
// state files go to a runtime directory of the test's own, and what outlives
// an executor to a state directory of its own.
func linked(t *testing.T, threads ...codextest.Thread) (*codextest.Server, *Link) {
	t.Helper()
	return linkedRefusing(t, nil, threads...)
}

// linkedRefusing is linked to a daemon that refuses the given methods from
// its first call: a refusal set once the link runs comes after its first poll
// on a fast runner and before it on a slow one.
func linkedRefusing(t *testing.T, refused []string, threads ...codextest.Thread) (*codextest.Server, *Link) {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	srv := codextest.New(t)
	for _, th := range threads {
		srv.Add(th)
	}
	for _, method := range refused {
		srv.Refuse(method)
	}
	l := NewLink(srv.Home, "acme")
	running(t, l)
	return srv, l
}

// running keeps the link until the test ends or stop is called, the way an
// executor keeps it until it stops.
func running(t *testing.T, l *Link) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		l.Run(ctx)
		close(done)
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
	t.Cleanup(stop)
	return stop
}

func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func stateOf(t *testing.T, id string) (State, []byte, bool) {
	t.Helper()
	raw, err := os.ReadFile(stream.StatePath(id))
	if err != nil {
		return State{}, nil, false
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("the state file of %s does not read: %v\n%s", id, err, raw)
	}
	return st, raw, true
}

func written(t *testing.T, id string) func() bool {
	return func() bool {
		_, _, ok := stateOf(t, id)
		return ok
	}
}

func idle(id string) codextest.Thread {
	return codextest.Thread{ID: id, CWD: "/srv/proj", Path: "/srv/codex/sessions/rollout-" + id + ".jsonl",
		Model: "gpt-test", Effort: "low", Created: 1791554348}
}

func TestPollWritesTheStateOfAThreadAndNothingOfTheConversation(t *testing.T) {
	sub := idle(threadB)
	sub.Parent = threadA
	srv, _ := linked(t, idle(threadA), sub)
	until(t, "the state file", written(t, threadA))

	st, raw, _ := stateOf(t, threadA)
	if st.Agent != "codex" || st.Name != "codex-0000abcd" || st.SessionID != threadA || st.Holder != os.Getpid() ||
		st.PID != 0 || st.Busy || st.CWD != "/srv/proj" || st.Contour != "acme" || st.CodexHome != srv.Home ||
		st.Transcript != "/srv/codex/sessions/rollout-"+threadA+".jsonl" || st.Model != "gpt-test" ||
		st.Effort != "low" || !st.Started.Equal(time.Unix(1791554348, 0)) || st.Protocol != stream.Protocol {
		t.Errorf("the state file says %s", raw)
	}
	if !strings.Contains(string(raw), `"waiting":[]`) || !strings.Contains(string(raw), `"waitingUses":[]`) {
		t.Errorf("a thread that waits on nothing has to say so with an empty list: %s", raw)
	}
	if strings.Contains(string(raw), "the first words") {
		t.Errorf("the state file carries the preview of the thread, its first message: %s", raw)
	}
	if st.Title != "" || st.Ask != nil || st.Goal != nil {
		t.Errorf("a thread with no name, no goal and nothing asked says %s", raw)
	}
	time.Sleep(5 * PollEvery)
	if _, _, ok := stateOf(t, threadB); ok {
		t.Error("the thread of a subagent is on the map as a session of its own")
	}
	if srv.Subscribed(threadA) || len(srv.Calls("thread/resume")) > 0 {
		t.Error("the link subscribed to a thread that waits on nothing: the daemon would never unload it")
	}

	hello := srv.Calls("initialize")
	if len(hello) != 1 || len(srv.Calls("initialized")) != 1 {
		t.Fatalf("the handshake: %d initialize, %d initialized", len(hello), len(srv.Calls("initialized")))
	}
	var params struct {
		ClientInfo   struct{ Name string } `json:"clientInfo"`
		Capabilities struct {
			Experimental  bool     `json:"experimentalApi"`
			Attestation   bool     `json:"requestAttestation"`
			HumanApproval bool     `json:"requiredHumanApproval"`
			Quiet         []string `json:"optOutNotificationMethods"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(hello[0], &params); err != nil {
		t.Fatal(err)
	}
	if params.ClientInfo.Name != "aacpanel" || !params.Capabilities.Experimental || params.Capabilities.Attestation || !params.Capabilities.HumanApproval {
		t.Errorf("initialize went with %s", hello[0])
	}
	for _, m := range []string{"item/completed", "item/agentMessage/delta", "turn/diff/updated",
		"turn/plan/updated", "item/reasoning/textDelta", "thread/started"} {
		if !slices.Contains(params.Capabilities.Quiet, m) {
			t.Errorf("%s carries the conversation and is not turned off", m)
		}
	}
	if slices.Contains(params.Capabilities.Quiet, "serverRequest/resolved") {
		t.Error("the word that a request was answered is turned off: a request answered in the TUI would wait on the phone")
	}
	for m, why := range map[string]string{
		"turn/completed":                          "a helper would never report back to its parent",
		"thread/name/updated":                     "a name changed in the TUI would leave the panel's on the row until the next read",
		"thread/goal/updated":                     "the goal would stand as it was until the next read",
		"thread/goal/cleared":                     "a goal cleared in the TUI would stay on the row until the next read",
		"thread/status/changed":                   "a thread that turns free would wait a round for the next message of the queue",
		"thread/settings/updated":                 "a model or a mode changed in the TUI would not reach the panel",
		"thread/tokenUsage/updated":               "the fill of the context would wait for the rollout",
		"account/rateLimits/updated":              "the limits would wait for the next read",
		"item/autoApprovalReview/started":         "guardian work would appear as an owner approval",
		"item/autoApprovalReview/completed":       "guardian decisions would remain owner approvals",
		"autoApprovalReview/strictReviewRequired": "a matching request could not reach the owner",
	} {
		if slices.Contains(params.Capabilities.Quiet, m) {
			t.Errorf("%s is turned off: %s", m, why)
		}
	}
}

func TestAnApprovalReachesThePanelAndTakesTheDecisionAsItIs(t *testing.T) {
	srv, l := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))

	decisions := []any{"accept", map[string]any{"acceptWithExecpolicyAmendment": map[string]any{
		"execpolicy_amendment": []string{"touch", "late.txt"}}}, "cancel"}
	id := srv.Ask(threadA, "item/commandExecution/requestApproval", map[string]any{
		"turnId": "turn-x", "itemId": "exec-1", "command": "/bin/bash -lc 'touch late.txt'",
		"availableDecisions": decisions})
	until(t, "the request to reach the link", func() bool { return len(l.Pending(threadA)) == 1 })
	if !srv.Subscribed(threadA) {
		t.Error("the request reached the link without a subscription")
	}
	until(t, "the state to say what waits", func() bool {
		st, _, _ := stateOf(t, threadA)
		return st.Busy && slices.Equal(st.Waiting, []string{"Bash"}) &&
			slices.Equal(st.WaitingUses, []string{fmt.Sprintf("%d", id)})
	})

	r := l.Pending(threadA)[0]
	if r.Command != "/bin/bash -lc 'touch late.txt'" || r.TurnID != "turn-x" || len(r.Decisions()) != 3 {
		t.Errorf("the request is %+v", r)
	}
	chosen := r.Decisions()[1]
	if err := l.Respond(context.Background(), threadA, r.Key(), chosen); err != nil {
		t.Fatal(err)
	}
	until(t, "the answer to reach the daemon", func() bool { return len(srv.Answers()) == 1 })
	answer := srv.Answers()[0]
	var got struct {
		Decision json.RawMessage `json:"decision"`
	}
	_ = json.Unmarshal(answer.Result, &got)
	if answer.ID != id || string(got.Decision) != string(chosen) {
		t.Errorf("the daemon got %d %s, expected %d with the decision %s", answer.ID, answer.Result, id, chosen)
	}
	if err := l.Respond(context.Background(), threadA, r.Key(), chosen); err != ErrAnswered {
		t.Errorf("a second answer to the same request: %v", err)
	}

	srv.Set(threadA, "idle")
	until(t, "the link to leave the free thread", func() bool { return !srv.Subscribed(threadA) })
	until(t, "the state to wait on nothing", func() bool {
		st, _, _ := stateOf(t, threadA)
		return !st.Busy && len(st.Waiting) == 0 && len(st.WaitingUses) == 0
	})
}

func TestAnApprovalAnsweredElsewhereLeavesThePanel(t *testing.T) {
	srv, l := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))
	id := srv.Ask(threadA, "item/fileChange/requestApproval", map[string]any{"turnId": "turn-x", "itemId": "patch-1"})
	until(t, "the request to reach the link", func() bool { return len(l.Pending(threadA)) == 1 })
	if r := l.Pending(threadA)[0]; !r.FileChange() || r.Tool() != "Edit" || len(r.Decisions()) != 4 {
		t.Errorf("a change to files is %+v with %d decisions", r, len(r.Decisions()))
	}

	srv.Resolve(id)
	until(t, "the request to go", func() bool { return len(l.Pending(threadA)) == 0 })
	until(t, "the state to wait on nothing", func() bool {
		st, _, _ := stateOf(t, threadA)
		return len(st.Waiting) == 0
	})
}

// A message to a free thread starts a turn. A message to a busy one goes into
// the turn that runs at once, named by the turn's id, the way claude takes a
// message written during a turn at its next step: the daemon is not asked to
// start a turn, nothing waits for the one that runs to end, and the state
// counts no queue. Once the thread is free the link leaves it.
func TestSendStartsATurnOnAFreeThreadAndSteersABusyOne(t *testing.T) {
	srv, l := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))
	ctx := context.Background()

	sent, err := l.Send(ctx, threadA, Message{Text: "look at the tests"})
	if err != nil || sent != (Sent{}) {
		t.Fatalf("a message to a free thread: %+v, %v", sent, err)
	}
	starts := srv.Calls("turn/start")
	if len(starts) != 1 || !strings.Contains(string(starts[0]), `"text":"look at the tests"`) {
		t.Fatalf("turn/start went as %s", starts)
	}

	for _, m := range []Message{
		{ID: "id-docs", Text: "and the docs"},
		{ID: "id-shot", Text: "and this", Images: []string{"/srv/files/a.png"}},
	} {
		sent, err := l.Send(ctx, threadA, m)
		if err != nil || sent != (Sent{Steered: true}) {
			t.Fatalf("a message to a busy thread: %+v, %v", sent, err)
		}
	}
	steers := srv.Calls("turn/steer")
	if n := len(srv.Calls("turn/start")); n != 1 || len(steers) != 2 {
		t.Fatalf("two messages to a busy thread went as %d turn/start and %d turn/steer", n-1, len(steers))
	}
	for i, want := range []string{
		`[{"text":"and the docs","text_elements":[],"type":"text"}]`,
		`[{"text":"and this","text_elements":[],"type":"text"},{"path":"/srv/files/a.png","type":"localImage"}]`,
	} {
		p := params(t, steers[i])
		input, _ := json.Marshal(p["input"])
		if p["threadId"] != threadA || p["expectedTurnId"] != "turn-1" || string(input) != want ||
			p["clientUserMessageId"] != []string{"id-docs", "id-shot"}[i] {
			t.Errorf("turn/steer went as %s", steers[i])
		}
	}
	if st, _, _ := stateOf(t, threadA); st.Queue != 0 {
		t.Errorf("messages the turn took are counted as a queue of %d", st.Queue)
	}

	srv.Set(threadA, "idle")
	until(t, "the link to leave the thread once it is free", func() bool { return !srv.Subscribed(threadA) })
	if len(srv.Calls("thread/unsubscribe")) == 0 {
		t.Error("the link left without saying so")
	}
	if n := len(srv.Calls("turn/start")); n != 1 {
		t.Errorf("a message the turn took went again as %d turns", n-1)
	}
}

// A message sent as the turn ends finds no turn to go into: the daemon
// refuses the steer, and the message starts a turn of its own rather than
// wait in a queue.
func TestAMessageSentAsTheTurnEndsStartsATurn(t *testing.T) {
	srv, l := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))
	srv.Running(threadA, "turn-tui")
	srv.EndAtSteer(threadA)

	sent, err := l.Send(context.Background(), threadA, Message{ID: "late", Text: "one more thing"})
	if err != nil || sent != (Sent{}) {
		t.Fatalf("a message as the turn ends: %+v, %v", sent, err)
	}
	if n := len(srv.Calls("turn/steer")); n != 1 {
		t.Fatalf("turn/steer went %d times", n)
	}
	starts := srv.Calls("turn/start")
	if len(starts) != 1 || !strings.Contains(string(starts[0]), `"text":"one more thing"`) ||
		!strings.Contains(string(starts[0]), `"clientUserMessageId":"late"`) {
		t.Fatalf("turn/start went as %s", starts)
	}
	if st, _, _ := stateOf(t, threadA); st.Queue != 0 {
		t.Errorf("the message waits in a queue of %d", st.Queue)
	}
}

// A turn that takes no message — a compaction, a review — leaves the
// person's message in the panel's queue, and a message after it goes behind
// it rather than past it. Once that turn is over the first starts a turn and
// the next goes into that turn, the way claude's queue goes into its next
// turn; a turn that starts as the one before ends, as a goal codex works
// towards starts the next, takes them as well, with no free moment between.
func TestATurnThatTakesNoMessageLeavesItForTheNextTurn(t *testing.T) {
	srv, l := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))
	ctx := context.Background()
	if err := l.Compact(ctx, threadA); err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{"older", "newer"} {
		sent, err := l.Send(ctx, threadA, Message{ID: text, Text: text})
		if err != nil || sent != (Sent{Place: i + 1}) {
			t.Fatalf("a message to a compaction: %+v, %v", sent, err)
		}
	}
	stateSays(t, threadA, "the queue of two", func(st State) bool { return st.Queue == 2 })
	time.Sleep(5 * PollEvery)
	if n := len(srv.Calls("turn/start")); n != 0 || len(steersOf(t, srv, "newer")) != 0 {
		t.Fatalf("while the compaction ran the queue started %d turns, and tried the newer message past the "+
			"older %d times", n, len(steersOf(t, srv, "newer")))
	}

	srv.Set(threadA, "idle")
	until(t, "the queue to go", func() bool { return len(steersOf(t, srv, "newer")) == 1 })
	if got := turnTexts(t, srv); len(got) != 1 || got[0] != "text:older" {
		t.Errorf("the queue started turns with %q", got)
	}
	if turn := steersOf(t, srv, "newer")[0]["expectedTurnId"]; turn != "turn-2" {
		t.Errorf("the newer message went into %v, expected the turn the older one started", turn)
	}
	stateSays(t, threadA, "an empty queue", func(st State) bool { return st.Queue == 0 })

	// A goal: the compaction ends and the next turn runs, with no free
	// moment between them for the queue to wait for.
	srv.Set(threadA, "idle")
	if err := l.Compact(ctx, threadA); err != nil {
		t.Fatal(err)
	}
	if sent, err := l.Send(ctx, threadA, Message{ID: "goal", Text: "mind the budget"}); err != nil || sent.Place != 1 {
		t.Fatalf("a message to a compaction: %+v, %v", sent, err)
	}
	srv.Running(threadA, "turn-goal")
	until(t, "the message to go into the next turn", func() bool {
		steers := steersOf(t, srv, "goal")
		return len(steers) > 0 && steers[len(steers)-1]["expectedTurnId"] == "turn-goal"
	})
	stateSays(t, threadA, "an empty queue", func(st State) bool { return st.Queue == 0 })
	if n := len(srv.Calls("turn/start")); n != 1 {
		t.Errorf("the message waited for a free thread and started %d turns", n-1)
	}
}

// steersOf are the turn/steer calls that carried the message of the name.
func steersOf(t *testing.T, srv *codextest.Server, id string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, raw := range srv.Calls("turn/steer") {
		if p := params(t, raw); p["clientUserMessageId"] == id {
			out = append(out, p)
		}
	}
	return out
}

// A message for a thread whose turn another client runs goes into that turn,
// as it does into one the panel started, and nothing of it goes again once
// that turn ends.
func TestAMessageGoesIntoATurnOfAnotherClient(t *testing.T) {
	srv, l := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))
	srv.Running(threadA, "turn-tui")

	sent, err := l.Send(context.Background(), threadA, Message{Text: "one more thing"})
	if err != nil || !sent.Steered {
		t.Fatalf("%+v, %v", sent, err)
	}
	if steers := srv.Calls("turn/steer"); len(steers) != 1 || params(t, steers[0])["expectedTurnId"] != "turn-tui" {
		t.Fatalf("turn/steer went as %s", steers)
	}
	srv.Set(threadA, "idle")
	time.Sleep(5 * PollEvery)
	if n, m := len(srv.Calls("turn/start")), len(srv.Calls("turn/steer")); n != 0 || m != 1 {
		t.Errorf("once the turn ended the message went again: %d turn/start, %d turn/steer", n, m)
	}
}

func TestInterruptStopsTheRunningTurnOnly(t *testing.T) {
	srv, l := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))
	ctx := context.Background()

	if stopped, err := l.Interrupt(ctx, threadA); err != nil || stopped {
		t.Fatalf("a free thread: stopped %v, %v", stopped, err)
	}
	if len(srv.Calls("turn/interrupt")) != 0 {
		t.Fatal("a free thread was interrupted")
	}
	srv.Running(threadA, "turn-tui")
	if stopped, err := l.Interrupt(ctx, threadA); err != nil || !stopped {
		t.Fatalf("a busy thread: stopped %v, %v", stopped, err)
	}
	calls := srv.Calls("turn/interrupt")
	if len(calls) != 1 || !strings.Contains(string(calls[0]), `"turnId":"turn-tui"`) {
		t.Errorf("turn/interrupt went as %s", calls)
	}
}

func TestAnUnloadedThreadLeavesTheMap(t *testing.T) {
	srv, _ := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))
	srv.Unload(threadA)
	until(t, "the state file to go", func() bool { return !written(t, threadA)() })
}

func TestAWaitingThreadIsJoinedAgainWhateverTheLinkBelieves(t *testing.T) {
	srv, l := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))
	if _, err := l.Send(context.Background(), threadA, Message{Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	until(t, "the link to follow the turn it started", func() bool { return srv.Subscribed(threadA) })
	srv.Drop(threadA)
	srv.Ask(threadA, "item/commandExecution/requestApproval", map[string]any{"command": "ls"})
	until(t, "the waiting request to reach the panel", func() bool { return len(l.Pending(threadA)) == 1 })
}

func TestADaemonOfADeepHomeIsDialledWhereItsSocketLies(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	srv := codextest.New(t)
	srv.Add(idle(threadA))
	home := filepath.Join(t.TempDir(), strings.Repeat("deep/", 20), ".codex-profiles", "acme")
	sock := SocketPath(home)
	if len(sock) <= 108 {
		t.Fatalf("the home is not deep enough to pass the address of a socket: %d bytes", len(sock))
	}
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(srv.Socket(), sock); err != nil {
		t.Fatal(err)
	}
	l := NewLink(home, "acme")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		l.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	until(t, "the state file of the deep home's thread", written(t, threadA))
}

func TestTheLinkComesBackWithTheDaemon(t *testing.T) {
	srv, _ := linked(t, idle(threadA))
	until(t, "the state file", written(t, threadA))
	srv.Close()
	until(t, "the state file to go with the daemon", func() bool { return !written(t, threadA)() })
	srv.Start(t)
	until(t, "the state file to come back with the daemon", written(t, threadA))
}

func TestSweepRemovesOnlyTheFilesOfADeadExecutor(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dead := gone.Process.Pid
	files := map[string]map[string]any{
		"dead-codex":  {"agent": "codex", "holder": dead},
		"live-codex":  {"agent": "codex", "holder": os.Getpid()},
		"dead-claude": {"sessionId": "dead-claude", "holder": dead},
	}
	if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		raw, _ := json.Marshal(body)
		if err := os.WriteFile(filepath.Join(stream.Dir(), name+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	Start(context.Background(), nil, nil)

	for name, keep := range map[string]bool{"dead-codex": false, "live-codex": true, "dead-claude": true} {
		_, err := os.Stat(filepath.Join(stream.Dir(), name+".json"))
		if (err == nil) != keep {
			t.Errorf("%s: kept %v, expected %v", name, err == nil, keep)
		}
	}
}

func TestSessionNameTakesTheTailOfTheID(t *testing.T) {
	if got := SessionName("01a120f5-e6eb-7b20-95e9-e4adc7c8da30"); got != "codex-c7c8da30" {
		t.Errorf("the name is %s", got)
	}
}
