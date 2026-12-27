package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"aacpanel/internal/action"
	"aacpanel/internal/stream"
)

const streamSID = "66666666-6666-4666-8666-666666666666"

// fakeHolder answers on a holder's socket the way a holder does and keeps what
// it was asked, so a test sees what would have reached claude.
type fakeHolder struct {
	mu       sync.Mutex
	state    stream.State
	got      []stream.Request
	contacts int
	// Ops the holder answers with an error, as a holder that cannot do them.
	fails map[string]string
	// What claude answers to a control request, by its subtype.
	answers map[string]string
	// What a control request does to the state, by its subtype.
	effects map[string]func(*stream.State, map[string]any)
	// Next session ID returned by OpReset; when set, fakeHolder switches its socket
	// and state file like a real stream holder.
	resetSID  string
	resetWarn string
	ln        net.Listener
}

func (f *fakeHolder) asked() []stream.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]stream.Request{}, f.got...)
}

func onTheStream(t *testing.T, busy bool, pending ...stream.Pending) *fakeHolder {
	t.Helper()
	procFS(t, fakeProc{pid: 5001, comm: "claude", ppid: 1, cwd: "/opt/x", start: "5555",
		args: []string{"claude", "-p", "--input-format", "stream-json", "-n", "demo", "--session-id", streamSID}})
	sessionFiles(t, fakeSession{pid: 5001, name: "demo", start: "5555", sid: streamSID})
	holdStream(t, streamSID, 5001)

	f := &fakeHolder{state: stream.State{Protocol: stream.Protocol, SessionID: streamSID, PID: 5001, Busy: busy,
		Pending: pending, Queue: []stream.Queued{}, Tasks: []stream.Task{}}}
	ln, err := net.Listen("unix", stream.SocketPath(streamSID))
	if err != nil {
		t.Fatal(err)
	}
	f.ln = ln
	t.Cleanup(func() {
		f.mu.Lock()
		cur := f.ln
		f.mu.Unlock()
		if cur != nil {
			_ = cur.Close()
		}
	})
	var serveLn func(net.Listener)
	serveLn = func(l net.Listener) {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			var r stream.Request
			_ = json.NewDecoder(conn).Decode(&r)
			f.mu.Lock()
			f.contacts++
			if r.Op != stream.OpState {
				f.got = append(f.got, r)
			}
			if effect := f.effects[r.Subtype]; effect != nil && r.Op == stream.OpControl {
				effect(&f.state, r.Fields)
			}
			st := f.state
			failed := f.fails[r.Op]
			answer := f.answers[r.Subtype]
			nextSID := f.resetSID
			warn := f.resetWarn
			f.mu.Unlock()
			reply := stream.Reply{OK: true}
			if answer != "" {
				reply.Response = json.RawMessage(answer)
			}
			if r.Op == stream.OpState {
				reply.State = &st
			}
			if r.Op == stream.OpClose {
				busy := st.Busy && len(st.Pending) == 0
				reply.WasBusy = &busy
			}
			if r.Op == stream.OpReset && failed == "" {
				if nextSID == "" {
					nextSID = "99999999-8888-4777-8666-555555555555"
				}
				oldSID := st.SessionID
				newLn, lerr := net.Listen("unix", stream.SocketPath(nextSID))
				if lerr != nil {
					reply = stream.Reply{Error: lerr.Error()}
				} else {
					go serveLn(newLn)
					f.mu.Lock()
					oldLn := f.ln
					f.ln = newLn
					f.state.SessionID = nextSID
					f.state.Busy = false
					f.state.Pending = nil
					f.state.Queue = []stream.Queued{}
					newSummary := stream.Summary{
						Protocol:  f.state.Protocol,
						Name:      f.state.Name,
						SessionID: nextSID,
						PID:       f.state.PID,
						Holder:    os.Getpid(),
					}
					f.mu.Unlock()
					raw, _ := json.Marshal(newSummary)
					_ = os.WriteFile(stream.StatePath(nextSID), raw, 0o600)
					_ = os.Remove(stream.StatePath(oldSID))
					if oldLn != nil {
						_ = oldLn.Close()
					}
					_ = os.Remove(stream.SocketPath(oldSID))
					reply.SessionID = nextSID
					reply.Warning = warn
				}
			}
			if failed != "" {
				reply = stream.Reply{Error: failed}
			}
			_ = json.NewEncoder(conn).Encode(reply)
			_ = conn.Close()
		}
	}
	go serveLn(ln)
	return f
}

func bash(requestID string, suggestions string) stream.Pending {
	p := stream.Pending{RequestID: requestID, Tool: "Bash", ToolUseID: "toolu_b",
		Input:  json.RawMessage(`{"command":"rm -rf build\nmake","description":"clean and build"}`),
		Reason: "Contains rm"}
	if suggestions != "" {
		p.Suggestions = json.RawMessage(suggestions)
	}
	return p
}

func only(t *testing.T, f *fakeHolder) stream.Request {
	t.Helper()
	got := f.asked()
	if len(got) != 1 {
		t.Fatalf("the holder was asked %d times: %+v", len(got), got)
	}
	return got[0]
}

func TestAFileSentToABusyStreamCarriesItsSavedPath(t *testing.T) {
	f := onTheStream(t, true)
	dir := t.TempDir()
	t.Setenv(filesEnv, dir)
	e, _ := newTest(t, "")
	if _, err := e.sessionFile(t.Context(), "demo", "inspect this", []action.File{{Name: "shot.png", Data: []byte("the picture")}}); err != nil {
		t.Fatal(err)
	}
	names, err := os.ReadDir(dir)
	if err != nil || len(names) != 1 {
		t.Fatalf("saved files: %v, %v", names, err)
	}
	got := only(t, f)
	if got.Op != stream.OpSend || got.Text != "inspect this\n"+dir+"/"+names[0].Name() {
		t.Fatalf("the holder did not receive the attachment path: %+v", got)
	}
}

func TestStreamInput(t *testing.T) {
	f := onTheStream(t, true)
	e, _ := newTest(t, "")
	r := req(action.SessionSend, "demo")
	r.Text = "run the tests"
	out, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	got := only(t, f)
	if got.Op != stream.OpSend || got.Text != "run the tests" {
		t.Fatalf("the holder was asked %+v", got)
	}
	if !strings.Contains(out, "on the stream") || !strings.Contains(out, "queue") {
		t.Errorf("a busy stream session was not said to queue the message: %q", out)
	}
}

func TestVoiceStreamInput(t *testing.T) {
	f := onTheStream(t, true)
	e, _ := newTest(t, "")
	r := req(action.SessionSend, "demo")
	r.Text, r.Device, r.Origin = "run the tests", "voice", action.OriginVoice
	out, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "on the stream") || !strings.Contains(out, "queue") {
		t.Errorf("voice input to a busy stream session was not said to queue: %q", out)
	}
	if got := only(t, f); !reflect.DeepEqual(got, stream.Request{Op: stream.OpSend, Text: "run the tests"}) {
		t.Errorf("the holder must receive the person's words without an origin mark: %+v", got)
	}
}

func TestStopOnTheStreamInterruptsOnlyABusySession(t *testing.T) {
	f := onTheStream(t, true)
	e, _ := newTest(t, "")
	if _, err := e.Execute(context.Background(), req(action.SessionStop, "demo")); err != nil {
		t.Fatal(err)
	}
	if got := only(t, f); got.Op != stream.OpControl || got.Subtype != "interrupt" {
		t.Fatalf("stop asked the holder %+v", got)
	}

	idle := onTheStream(t, false)
	if _, err := e.Execute(context.Background(), req(action.SessionStop, "demo")); err != nil {
		t.Fatal(err)
	}
	if got := idle.asked(); len(got) != 0 {
		t.Errorf("a free session was interrupted: %+v", got)
	}
}

func TestAPermissionOnTheStreamIsReadAsTheScreenKnowsIt(t *testing.T) {
	onTheStream(t, true, bash("cc-7", `[{"type":"addRules","rules":[{"toolName":"Bash"}]}]`))
	e, _ := newTest(t, "")
	d, err := e.Permission(context.Background(), "demo")
	if err != nil || d == nil {
		t.Fatalf("no permission: %v", err)
	}
	if d.Tool != "Bash" || d.Fingerprint != "cc-7" || strings.Join(d.Action, "|") != "rm -rf build|make" {
		t.Fatalf("permission %+v", d)
	}
	if !strings.Contains(strings.Join(d.Note, " "), "Contains rm") {
		t.Errorf("why claude asks is lost: %v", d.Note)
	}
	if len(d.Options) != 3 || !d.Options[1].Lasting || d.Options[2].Text != "No" {
		t.Fatalf("options %+v", d.Options)
	}
}

func TestPermitOnTheStreamAnswersTheRequestItWasMeantFor(t *testing.T) {
	ctx := context.Background()
	permit := func(option int, fingerprint string) action.Request {
		r := req(action.SessionPermit, "demo")
		r.Permit = &action.Permit{Option: option, Fingerprint: fingerprint}
		return r
	}
	rules := `[{"type":"addRules","rules":[{"toolName":"Bash"}]}]`

	t.Run("yes", func(t *testing.T) {
		f := onTheStream(t, true, bash("cc-7", rules))
		e, _ := newTest(t, "")
		if _, err := e.Execute(ctx, permit(1, "cc-7")); err != nil {
			t.Fatal(err)
		}
		got := only(t, f)
		if got.Op != stream.OpRespond || got.RequestID != "cc-7" || !strings.Contains(string(got.Response), `"allow"`) ||
			strings.Contains(string(got.Response), "updatedPermissions") {
			t.Fatalf("allow once sent %+v %s", got, got.Response)
		}
	})
	t.Run("yes and do not ask again", func(t *testing.T) {
		f := onTheStream(t, true, bash("cc-7", rules))
		e, _ := newTest(t, "")
		if _, err := e.Execute(ctx, permit(2, "cc-7")); err != nil {
			t.Fatal(err)
		}
		if got := only(t, f); !strings.Contains(string(got.Response), `"updatedPermissions":[{"type":"addRules"`) {
			t.Fatalf("a lasting allow did not carry the rule claude offered: %s", got.Response)
		}
	})
	t.Run("no", func(t *testing.T) {
		f := onTheStream(t, true, bash("cc-7", rules))
		e, _ := newTest(t, "")
		if _, err := e.Execute(ctx, permit(3, "cc-7")); err != nil {
			t.Fatal(err)
		}
		if got := only(t, f); !strings.Contains(string(got.Response), `"deny"`) {
			t.Fatalf("no sent %s", got.Response)
		}
	})
	t.Run("a press meant for another request", func(t *testing.T) {
		f := onTheStream(t, true, bash("cc-8", rules))
		e, _ := newTest(t, "")
		if _, err := e.Execute(ctx, permit(1, "cc-7")); err == nil {
			t.Fatal("a press meant for an earlier request answered the next one")
		}
		if got := f.asked(); len(got) != 0 {
			t.Fatalf("the holder was answered anyway: %+v", got)
		}
	})
}

func question() stream.Pending {
	return stream.Pending{RequestID: "cc-9", Tool: "AskUserQuestion", ToolUseID: "toolu_q",
		Input: json.RawMessage(`{"questions":[` +
			`{"question":"Pick a colour","options":[{"label":"Red","preview":"R"},{"label":"Blue","preview":"B"}]},` +
			`{"question":"Which checks","multiSelect":true,"options":[{"label":"unit"},{"label":"lint"},{"label":"e2e"}]},` +
			`{"question":"Anything else","options":[{"label":"no"}]}]}`)}
}

func TestAnAnswerOnTheStreamIsTheWordsOfTheOptions(t *testing.T) {
	f := onTheStream(t, true, question())
	e, _ := newTest(t, "")
	r := req(action.SessionAnswer, "demo")
	r.Answer = &action.Answer{AskID: "toolu_q", Picks: [][]int{{2}, {1, 3}, {}}, Texts: []string{"", "", "ship it tonight"}}
	if _, err := e.Execute(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	got := only(t, f)
	var body struct {
		Behavior     string `json:"behavior"`
		UpdatedInput struct {
			Answers   map[string]string `json:"answers"`
			Questions []any             `json:"questions"`
		} `json:"updatedInput"`
	}
	if err := json.Unmarshal(got.Response, &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Pick a colour": "Blue", "Which checks": "unit, e2e", "Anything else": "ship it tonight"}
	for q, a := range want {
		if body.UpdatedInput.Answers[q] != a {
			t.Errorf("%q answered %q, want %q", q, body.UpdatedInput.Answers[q], a)
		}
	}
	if body.Behavior != "allow" || len(body.UpdatedInput.Questions) != 3 {
		t.Errorf("the answer lost the questions it answers: %s", got.Response)
	}
}

// A question passed without an answer is left out of the answers, and the
// journal says it was skipped; a round answered in nothing is refused.
func TestAStreamRoundSkipsAQuestion(t *testing.T) {
	f := onTheStream(t, true, question())
	e, _ := newTest(t, "")
	r := req(action.SessionAnswer, "demo")
	r.Answer = &action.Answer{AskID: "toolu_q", Picks: [][]int{{}, {}, {}}}
	if _, err := e.Execute(context.Background(), r); err == nil || len(f.asked()) != 0 {
		t.Fatalf("a round answered in nothing went to the holder: %v", err)
	}
	r = req(action.SessionAnswer, "demo")
	r.Answer = &action.Answer{AskID: "toolu_q", Picks: [][]int{{2}, {}, {1}}}
	detail, err := e.Execute(context.Background(), r)
	if err != nil || !strings.Contains(detail, "Blue · skipped · no") {
		t.Fatalf("a round with its second question skipped: %q, %v", detail, err)
	}
	var body struct {
		UpdatedInput struct {
			Answers map[string]string `json:"answers"`
		} `json:"updatedInput"`
	}
	if err := json.Unmarshal(only(t, f).Response, &body); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"Pick a colour": "Blue", "Anything else": "no"}; !reflect.DeepEqual(body.UpdatedInput.Answers, want) {
		t.Errorf("the round was answered %v, want %v", body.UpdatedInput.Answers, want)
	}
}

// Words of one's own go beside the picks of a multiple choice as one more item
// of its list.
func TestOwnWordsGoBesideThePicksOfAMultipleChoice(t *testing.T) {
	f := onTheStream(t, true, question())
	e, _ := newTest(t, "")
	r := req(action.SessionAnswer, "demo")
	r.Answer = &action.Answer{AskID: "toolu_q", Picks: [][]int{{1}, {1, 3}, {}}, Texts: []string{"", " and a smoke run ", ""}}
	if _, err := e.Execute(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	var body struct {
		UpdatedInput struct {
			Answers map[string]string `json:"answers"`
		} `json:"updatedInput"`
	}
	if err := json.Unmarshal(only(t, f).Response, &body); err != nil {
		t.Fatal(err)
	}
	if got := body.UpdatedInput.Answers["Which checks"]; got != "unit, e2e, and a smoke run" {
		t.Errorf("the multiple choice was answered %q", got)
	}
}

// A single choice takes a pick or words of one's own, and both are refused.
func TestASingleChoiceTakesAPickOrOwnWords(t *testing.T) {
	f := onTheStream(t, true, question())
	e, _ := newTest(t, "")
	r := req(action.SessionAnswer, "demo")
	r.Answer = &action.Answer{AskID: "toolu_q", Picks: [][]int{{1}, {}, {1}}, Texts: []string{"", "", "later"}}
	if _, err := e.Execute(context.Background(), r); err == nil {
		t.Error("a single choice went with both a pick and words of one's own")
	}
	if len(f.asked()) != 0 {
		t.Error("the holder was answered anyway")
	}
}

// A note beside a pick reaches the model with the answer, keyed by the
// question the way the tool reads it.
func TestANoteBesideAPickGoesWithTheAnswer(t *testing.T) {
	f := onTheStream(t, true, question())
	e, _ := newTest(t, "")
	r := req(action.SessionAnswer, "demo")
	r.Answer = &action.Answer{AskID: "toolu_q", Picks: [][]int{{2}, {1}, {}}, Texts: []string{"", "", "later"},
		Notes: []string{"  but a darker shade  ", "", ""}}
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		UpdatedInput struct {
			Annotations map[string]map[string]string `json:"annotations"`
		} `json:"updatedInput"`
	}
	if err := json.Unmarshal(only(t, f).Response, &body); err != nil {
		t.Fatal(err)
	}
	notes := body.UpdatedInput.Annotations
	if len(notes) != 1 || notes["Pick a colour"]["notes"] != "but a darker shade" {
		t.Errorf("the notes reached claude as %+v", notes)
	}
	if !strings.Contains(detail, "1 note") {
		t.Errorf("the report %q does not say a note went along", detail)
	}
}

func TestAnAnswerToAQuestionNoLongerAskedIsRefused(t *testing.T) {
	f := onTheStream(t, true, question())
	e, _ := newTest(t, "")
	r := req(action.SessionAnswer, "demo")
	r.Answer = &action.Answer{AskID: "toolu_old", Picks: [][]int{{1}, {1}, {1}}}
	if _, err := e.Execute(context.Background(), r); err == nil {
		t.Fatal("an answer to a withdrawn question went through")
	}
	if len(f.asked()) != 0 {
		t.Fatal("the holder was answered anyway")
	}
}

func TestDismissAndEscapeOnTheStreamRefuseWithAReason(t *testing.T) {
	f := onTheStream(t, true, question())
	e, _ := newTest(t, "")
	r := req(action.SessionDismiss, "demo")
	r.Answer = &action.Answer{AskID: "toolu_q"}
	if _, err := e.Execute(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := only(t, f); !strings.Contains(string(got.Response), `"deny"`) || !strings.Contains(string(got.Response), "conversation") {
		t.Fatalf("dismiss sent %s", got.Response)
	}

	esc := onTheStream(t, true, bash("cc-7", ""))
	if _, err := e.Execute(context.Background(), req(action.SessionEscape, "demo")); err != nil {
		t.Fatal(err)
	}
	if got := only(t, esc); got.RequestID != "cc-7" || !strings.Contains(string(got.Response), "refused") {
		t.Fatalf("escape sent %+v %s", got, got.Response)
	}
}

func TestStreamAskMissingOrReplaced(t *testing.T) {
	checkMissing := func(t *testing.T, askedCount func() int) {
		t.Helper()
		e, _ := newTest(t, "")

		dr := req(action.SessionDismiss, "demo")
		dr.Answer = &action.Answer{AskID: "toolu_old"}
		out, err := e.Execute(context.Background(), dr)
		if err != nil {
			t.Fatalf("dismiss without question failed: %v", err)
		}
		if !strings.Contains(out, "nothing to dismiss") {
			t.Fatalf("dismiss without question = %q, want nothing to dismiss", out)
		}

		ar := req(action.SessionAnswer, "demo")
		ar.Answer = &action.Answer{AskID: "toolu_old", Picks: [][]int{{1}, {1}, {1}}}
		if _, err := e.Execute(context.Background(), ar); err == nil {
			t.Fatal("answer without question went through")
		} else if !strings.Contains(err.Error(), "restart") || !strings.Contains(err.Error(), "ordinary message") || strings.Contains(err.Error(), "asking something else") {
			t.Fatalf("answer without question error = %q", err)
		}
		if askedCount() != 0 {
			t.Fatalf("holder received %d responses without a question", askedCount())
		}
	}

	t.Run("empty pending", func(t *testing.T) {
		f := onTheStream(t, true)
		checkMissing(t, func() int { return len(f.asked()) })
	})
	t.Run("permission only", func(t *testing.T) {
		f := onTheStream(t, true, bash("cc-9", ""))
		checkMissing(t, func() int { return len(f.asked()) })
	})

	f := onTheStream(t, true, question())
	e, _ := newTest(t, "")

	ar := req(action.SessionAnswer, "demo")
	ar.Answer = &action.Answer{AskID: "toolu_old", Picks: [][]int{{1}, {1}, {1}}}
	if _, err := e.Execute(context.Background(), ar); err == nil || !strings.Contains(err.Error(), "asking something else") {
		t.Fatalf("answer with another question = %v, want asking something else", err)
	}

	dr := req(action.SessionDismiss, "demo")
	dr.Answer = &action.Answer{AskID: "toolu_old"}
	if _, err := e.Execute(context.Background(), dr); err == nil || !strings.Contains(err.Error(), "asking something else") {
		t.Fatalf("dismiss with another question = %v, want asking something else", err)
	}
	if len(f.asked()) != 0 {
		t.Fatalf("holder received responses for another question: %+v", f.asked())
	}
}

func TestATerminalSessionNeverAsksAHolder(t *testing.T) {
	if onStream(liveSession{Name: "demo", PID: 5001, SessionID: "s-5001"}) {
		t.Fatal("a session with no holder was taken for a stream one")
	}
	_ = os.Getpid()
}

func TestASlashCommandToAStreamSessionIsAMessage(t *testing.T) {
	f := onTheStream(t, false)
	e, _ := newTest(t, "")
	r := req(action.SessionCommand, "demo")
	r.Command = &action.Command{Name: "compact", Arg: "keep the plan"}
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	got := only(t, f)
	if got.Op != stream.OpSend || got.Text != "/compact keep the plan" {
		t.Errorf("the holder was asked %+v, expected the command as a message", got)
	}
	if !strings.Contains(detail, "/compact keep the plan sent to demo on the stream") {
		t.Errorf("the report %q does not say what went where", detail)
	}
}

// A model named with the command is set by the request of the protocol, the
// way claude's own client sets it: as a message it would wait for a busy
// session to end its turn.
func TestAModelCommandOnTheStreamIsSetPastTheQueue(t *testing.T) {
	f := onTheStream(t, true)
	e, _ := newTest(t, "")
	r := req(action.SessionCommand, "demo")
	r.Command = &action.Command{Name: "model", Arg: "opus[1m]"}
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	got := only(t, f)
	if got.Op != stream.OpControl || got.Subtype != "set_model" || got.Fields["model"] != "opus[1m]" {
		t.Errorf("the holder was asked %+v, expected set_model", got)
	}
	if !strings.Contains(detail, "/model opus[1m] set on demo") {
		t.Errorf("the report %q does not say what was set where", detail)
	}
}

// A model the session does not take is refused with claude's reason, rather
// than reported sent.
func TestAModelTheStreamRefusesIsNotReportedSet(t *testing.T) {
	f := onTheStream(t, false)
	f.fails = map[string]string{stream.OpControl: "model nope is not available"}
	e, _ := newTest(t, "")
	r := req(action.SessionCommand, "demo")
	r.Command = &action.Command{Name: "model", Arg: "nope"}
	if _, err := e.Execute(context.Background(), r); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Errorf("the refusal came back as %v", err)
	}
}

// An effort named with the command is set by the request claude's own client
// sends, and a busy session runs on it from that moment: as a message it would
// wait for the turn to end.
func TestAnEffortCommandOnTheStreamIsSetPastTheQueue(t *testing.T) {
	f := onTheStream(t, true)
	e, _ := newTest(t, "")
	r := req(action.SessionCommand, "demo")
	r.Command = &action.Command{Name: "effort", Arg: "high"}
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if got := only(t, f); !levelSet(got, "high") {
		t.Errorf("the holder was asked %+v, expected apply_flag_settings with effort high and ultracode off", got)
	}
	if !strings.Contains(detail, "/effort high set on demo on the stream at once") {
		t.Errorf("the report %q does not say the effort was set at once", detail)
	}
}

// Ultracode named with the command is the flag of the session, set at once the
// same way.
func TestUltracodeCommandOnTheStreamIsTheFlag(t *testing.T) {
	f := onTheStream(t, true)
	e, _ := newTest(t, "")
	r := req(action.SessionCommand, "demo")
	r.Command = &action.Command{Name: "effort", Arg: action.Ultracode}
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	got := only(t, f)
	settings, _ := got.Fields["settings"].(map[string]any)
	if got.Op != stream.OpControl || got.Subtype != "apply_flag_settings" || settings["ultracode"] != true || len(settings) != 1 {
		t.Errorf("the holder was asked %+v", got)
	}
	for _, say := range []string{"ultracode", "at once", "this session only"} {
		if !strings.Contains(detail, say) {
			t.Errorf("the report %q does not say %q", detail, say)
		}
	}
}

// An effort the session does not run on comes back as claude's word on what
// it runs instead, rather than as a command reported set.
func TestAnEffortTheStreamRefusesIsNotReportedSet(t *testing.T) {
	f := onTheStream(t, false)
	f.fails = map[string]string{stream.OpControl: "effort max did not take in this session: it runs at high"}
	e, _ := newTest(t, "")
	r := req(action.SessionCommand, "demo")
	r.Command = &action.Command{Name: "effort", Arg: "max"}
	detail, err := e.Execute(context.Background(), r)
	if err == nil || !strings.Contains(err.Error(), "runs at high") {
		t.Errorf("the refusal came back as %v, the report as %q", err, detail)
	}
}

// A holder that passes on only ultracode refuses a level by the shape of the
// request, and takes it as a message: the command goes that way, and the
// session runs on the level once its turn ends.
func TestAnEffortAHolderCannotSetGoesAsAMessage(t *testing.T) {
	f := onTheStream(t, true)
	f.fails = map[string]string{stream.OpControl: "apply_flag_settings passes on only {settings: {ultracode}}"}
	e, _ := newTest(t, "")
	r := req(action.SessionCommand, "demo")
	r.Command = &action.Command{Name: "effort", Arg: "high"}
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatalf("a level the holder takes as a message came back as %v", err)
	}
	var sent []stream.Request
	for _, got := range f.asked() {
		if got.Op == stream.OpSend {
			sent = append(sent, got)
		}
	}
	if len(sent) != 1 || sent[0].Text != "/effort high" {
		t.Errorf("the holder was sent %+v, expected the one message /effort high", sent)
	}
	if !strings.Contains(detail, "/effort high sent to demo on the stream: it is busy, the command waits in its queue") {
		t.Errorf("the report %q does not say the command waits in the queue", detail)
	}
}

// A reload goes to the holder as the line typed, its dash and all: claude runs
// it itself and writes its answer into the transcript.
func TestAReloadToAStreamSessionIsTheLineTyped(t *testing.T) {
	for _, name := range []string{"reload-plugins", "reload-skills"} {
		f := onTheStream(t, false)
		e, _ := newTest(t, "")
		r := req(action.SessionCommand, "demo")
		r.Command = &action.Command{Name: name}
		if _, err := e.Execute(context.Background(), r); err != nil {
			t.Fatalf("/%s: %v", name, err)
		}
		if got := only(t, f); got.Op != stream.OpSend || got.Text != "/"+name {
			t.Errorf("the holder was asked %+v, expected /%s as a message", got, name)
		}
	}
}

// /clear on the stream delegates to OpReset on the holder, switches the
// conversation id, and returns the ownership transfer to the service.
func TestClearOnStreamResetsViaHolderAndTransfersOwnership(t *testing.T) {
	f := onTheStream(t, false)
	const nextSID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	f.resetSID = nextSID
	e, _ := newTest(t, "")
	r := req(action.SessionCommand, "demo")
	r.Command = &action.Command{Name: "clear"}
	detail, ownership, err := e.Restart(context.Background(), r)
	if err != nil {
		t.Fatalf("/clear on stream failed: %v", err)
	}
	if !strings.Contains(detail, nextSID) {
		t.Errorf("detail = %q, want %s", detail, nextSID)
	}
	if ownership == nil || ownership.From != streamSID || ownership.Conversation != nextSID || ownership.Name != "demo" {
		t.Errorf("ownership = %+v, want from=%s conversation=%s name=demo", ownership, streamSID, nextSID)
	}
	if got := only(t, f); got.Op != stream.OpReset || got.Text != "" {
		t.Errorf("holder received %+v, want OpReset with empty intent", got)
	}
}

// A person decides on the whole of what a tool is about to do: on the stream
// the whole input is there, and a long command is shown whole; only a runaway
// is cut, and says so.
func TestAPermissionOnTheStreamShowsTheWholeInput(t *testing.T) {
	long := func(n int) stream.Pending {
		lines := make([]string, n)
		for i := range lines {
			lines[i] = fmt.Sprintf("echo line %d", i+1)
		}
		body, _ := json.Marshal(map[string]string{"command": strings.Join(lines, "\n")})
		return stream.Pending{RequestID: "r-long", Tool: "Bash", Input: body}
	}
	whole := permissionLines(long(120))
	if len(whole) != 120 || whole[119] != "echo line 120" {
		t.Errorf("a 120-line command is shown as %d lines, ending %q", len(whole), whole[len(whole)-1])
	}
	cut := permissionLines(long(permLines + 100))
	if len(cut) != permLines+1 || cut[permLines] != "… 100 more lines" {
		t.Errorf("a runaway is shown as %d lines, ending %q", len(cut), cut[len(cut)-1])
	}
}

const queuedID = "11111111-2222-4333-8444-555555555555"

func TestASendOnTheStreamCarriesTheIDOfItsMessage(t *testing.T) {
	f := onTheStream(t, true)
	e, _ := newTest(t, "")
	r := req(action.SessionSend, "demo")
	r.Text, r.MessageID = "and then the tests", queuedID
	if _, err := e.Execute(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := only(t, f); got.Op != stream.OpSend || got.UUID != queuedID {
		t.Errorf("the holder was asked %+v: the message would not be found to be taken back", got)
	}
}

func TestAQueuedMessageIsTakenBack(t *testing.T) {
	f := onTheStream(t, true)
	f.mu.Lock()
	f.answers = map[string]string{"cancel_async_message": `{"subtype":"success","response":{"cancelled":true}}`}
	f.mu.Unlock()
	e, _ := newTest(t, "")
	r := req(action.SessionUnqueue, "demo")
	r.MessageID = queuedID
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	got := only(t, f)
	if got.Subtype != "cancel_async_message" || got.Fields["message_uuid"] != queuedID {
		t.Errorf("the holder was asked %+v", got)
	}
	if !strings.Contains(detail, "taken back") {
		t.Errorf("the report %q does not say the message was taken back", detail)
	}
}

// A message the session has already read cannot be taken back, and the panel
// says so rather than pretending it was.
func TestAMessageAlreadyReadIsNotTakenBack(t *testing.T) {
	f := onTheStream(t, true)
	f.mu.Lock()
	f.answers = map[string]string{"cancel_async_message": `{"subtype":"success","response":{"cancelled":false}}`}
	f.mu.Unlock()
	e, _ := newTest(t, "")
	r := req(action.SessionUnqueue, "demo")
	r.MessageID = queuedID
	if _, err := e.Execute(context.Background(), r); err == nil || !strings.Contains(err.Error(), "already delivered") {
		t.Fatalf("a message already read passed for taken back: %v", err)
	}
}

// The models of a session on the stream are the ones claude listed at the
// handshake, with the efforts each takes: the holder kept them, nothing is
// asked of claude again.
func TestTheModelsOfAStreamSessionAreTheOnesClaudeListed(t *testing.T) {
	f := onTheStream(t, false)
	f.mu.Lock()
	f.state.Init = json.RawMessage(`{"models":[` +
		`{"value":"default","resolvedModel":"claude-opus-5-5[1m]","displayName":"Default (recommended)",` +
		`"description":"Opus 5.5 with 1M context","supportedEffortLevels":["low","high","max"]},` +
		`{"value":"haiku","resolvedModel":"claude-haiku-4-5","displayName":"Haiku","description":"Fastest"},` +
		`{"displayName":"no value"}]}`)
	f.state.Mode, f.state.Effort, f.state.Picked = "auto", "xhigh", "opus[1m]"
	f.mu.Unlock()
	e, _ := newTest(t, "")
	got, err := e.Models(context.Background(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if got.Transport != action.SwitchStream || got.Mode != "auto" || got.Effort != "xhigh" || got.Picked != "opus[1m]" {
		t.Errorf("the answer is %+v", got)
	}
	if len(got.List) != 2 || got.List[0].Value != "default" || got.List[0].Resolved != "claude-opus-5-5[1m]" ||
		len(got.List[0].Efforts) != 3 || got.List[1].Name != "Haiku" {
		t.Errorf("the models read %+v", got.List)
	}
	if len(f.asked()) != 0 {
		t.Errorf("claude was asked for what the holder already had: %+v", f.asked())
	}
}

// A model and an effort picked from the list go the way a person types them,
// which the holder remembers across a switch: each by the request that sets
// it.
func TestAModelPickedOnTheStreamIsTheSlashCommand(t *testing.T) {
	for _, c := range []struct {
		set     action.Setting
		subtype string
	}{
		{action.Setting{Model: "claude-opus-4-8"}, "set_model"},
		{action.Setting{Effort: "max"}, "apply_flag_settings"},
	} {
		f := onTheStream(t, false)
		e, _ := newTest(t, "")
		r := req(action.SessionSet, "demo")
		set := c.set
		r.Setting = &set
		if _, err := e.Execute(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		got := only(t, f)
		if got.Op != stream.OpControl || got.Subtype != c.subtype {
			t.Errorf("the holder was asked %+v, expected %s", got, c.subtype)
		}
		if c.set.Model != "" && got.Fields["model"] != c.set.Model {
			t.Errorf("set_model carried %v, expected %q", got.Fields, c.set.Model)
		}
		if c.set.Effort != "" && !levelSet(got, c.set.Effort) {
			t.Errorf("apply_flag_settings carried %v, expected effort %q with ultracode off", got.Fields, c.set.Effort)
		}
	}
}

func TestAModeOnTheStreamIsClaudesOwnRequest(t *testing.T) {
	f := onTheStream(t, false)
	e, _ := newTest(t, "")
	r := req(action.SessionSet, "demo")
	r.Setting = &action.Setting{Mode: "plan"}
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	got := only(t, f)
	if got.Op != stream.OpControl || got.Subtype != "set_permission_mode" || got.Fields["mode"] != "plan" {
		t.Errorf("the holder was asked %+v", got)
	}
	if !strings.Contains(detail, "plan mode") {
		t.Errorf("the report %q does not name the mode", detail)
	}
}

// A terminal has no request for a mode, only a key on its screen; the panel
// says so rather than pressing blind.
func TestATerminalSessionListsNoModelsAndTakesNoMode(t *testing.T) {
	procFS(t, fakeProc{pid: 5002, comm: "claude", ppid: 1, cwd: "/opt/x", start: "5556",
		args: []string{"claude", "-n", "term"}})
	sessionFiles(t, fakeSession{pid: 5002, name: "term", start: "5556", sid: "s-5002"})
	e, _ := newTest(t, "")
	got, err := e.Models(context.Background(), "term")
	if err != nil {
		t.Fatal(err)
	}
	if got.Transport != action.SwitchConsole || len(got.List) != 0 {
		t.Errorf("a terminal session answered %+v", got)
	}
	r := req(action.SessionSet, "term")
	r.Setting = &action.Setting{Mode: "auto"}
	if _, err := e.Execute(context.Background(), r); err == nil || !strings.Contains(err.Error(), "shift+tab") {
		t.Errorf("a mode for a terminal session was not refused with a reason: %v", err)
	}
}

// stopsTheTask takes the task a stop names off the running ones, as claude does.
func stopsTheTask() func(*stream.State, map[string]any) {
	return func(st *stream.State, fields map[string]any) {
		kept := st.Tasks[:0]
		for _, t := range st.Tasks {
			if t.ID != fields["task_id"] {
				kept = append(kept, t)
			}
		}
		st.Tasks = kept
	}
}

// A background task on the stream — an agent sent off to work among them — is
// stopped by the id claude knows it by, and counts as stopped once it has left
// the running ones.
func TestAStreamTaskIsStoppedByItsID(t *testing.T) {
	f := onTheStream(t, false)
	f.state.Tasks = []stream.Task{{ID: "b1", Type: "local_bash"}, {ID: "a391c0067276d1fd9", Type: "local_agent"}}
	f.effects = map[string]func(*stream.State, map[string]any){"stop_task": stopsTheTask()}
	e, _ := newTest(t, "")
	r := req(action.TaskStop, "demo")
	r.Work = &action.Work{ID: "a391c0067276d1fd9", Line: "probe sleeper"}
	out, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	got := only(t, f)
	if got.Op != stream.OpControl || got.Subtype != "stop_task" || got.Fields["task_id"] != "a391c0067276d1fd9" {
		t.Fatalf("the holder was asked %+v", got)
	}
	if !strings.Contains(out, "probe sleeper") || !strings.Contains(out, "stopped") {
		t.Errorf("the report does not name what stopped: %q", out)
	}
}

// Claude answers success for a task that has already ended too: the panel
// does not send a stop for one that is gone, and does not report a stop for
// one that keeps running.
func TestAStreamTaskStopIsReadOffTheRunningOnes(t *testing.T) {
	gone := onTheStream(t, false)
	e, _ := newTest(t, "")
	r := req(action.TaskStop, "demo")
	r.Work = &action.Work{ID: "b1"}
	if _, err := e.Execute(context.Background(), r); err == nil || !strings.Contains(err.Error(), "no longer running") {
		t.Fatalf("a stop of a task that is gone: %v", err)
	}
	if n := len(gone.asked()); n != 0 {
		t.Errorf("a stop went to claude for a task that is gone: %d requests", n)
	}
}

func TestAStreamTaskThatKeepsRunningIsNotReportedStopped(t *testing.T) {
	f := onTheStream(t, false)
	f.state.Tasks = []stream.Task{{ID: "b1", Type: "local_bash"}}
	e, _ := newTest(t, "")
	r := req(action.TaskStop, "demo")
	r.Work = &action.Work{ID: "b1"}
	if _, err := e.Execute(context.Background(), r); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("a task that kept running was reported: %v", err)
	}
}

func TestStreamSendPanelMessageWhileBusyReportsJoiningTurn(t *testing.T) {
	onTheStream(t, true)
	e, _ := newTest(t, "")
	r := req(action.SessionSend, "demo")
	r.Text = action.PanelMessage("shutdown", "Save now.")
	detail, err := e.Execute(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "busy — the panel message joins the running turn") {
		t.Fatalf("detail = %q, want panel mid-turn confirmation", detail)
	}
}
