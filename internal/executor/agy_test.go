package executor

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/launcher"
	"aacpanel/internal/mcp"
	"aacpanel/internal/observer"
	"aacpanel/internal/role"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
)

const (
	testAgySID  = "11111111-2222-4333-8444-555555555555"
	testAgySID2 = "66666666-7777-4888-8999-aaaaaaaaaaaa"
)

type fakeAgyHolder struct {
	t         *testing.T
	proc      string
	home      string
	cwd       string
	sid       string
	child     int
	holder    int
	ln        net.Listener
	mu        sync.Mutex
	state     agy.State
	reqs      []agy.Request
	steer     bool
	onClose   func(agy.Request)
	wasBusy   *bool
	resetSID  string
	resetWarn string
}

func startFakeAgyHolder(t *testing.T, sid, name string) *fakeAgyHolder {
	t.Helper()
	rt, err := os.MkdirTemp("/tmp", "agyex")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	t.Setenv("XDG_RUNTIME_DIR", rt)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AACP_FILES", t.TempDir())
	t.Setenv(seenDirEnv, t.TempDir())
	proc := t.TempDir()
	t.Setenv("AACP_PROC", proc)
	return addFakeAgyHolder(t, proc, t.TempDir(), t.TempDir(), sid, name, 4201)
}

func addFakeAgyHolder(t *testing.T, proc, home, cwd, sid, name string, childPID int) *fakeAgyHolder {
	t.Helper()
	if err := os.MkdirAll(stream.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	holderPID := os.Getpid()
	writeFakeProcStat(t, proc, childPID, "agy", "12345")
	writeFakeProcStat(t, proc, holderPID, "aacpanel-exec", "12340")

	ln, err := net.Listen("unix", stream.SocketPath(sid))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAgyHolder{
		t:      t,
		proc:   proc,
		home:   home,
		cwd:    cwd,
		sid:    sid,
		child:  childPID,
		holder: holderPID,
		ln:     ln,
		state: agy.State{
			Summary: agy.Summary{
				Summary: stream.Summary{
					Protocol:  agy.Protocol,
					Name:      name,
					SessionID: sid,
					PID:       childPID,
					Holder:    holderPID,
					Started:   time.Now(),
					Model:     "gemini-4-neon",
					Effort:    "medium",
					Mode:      agy.ModeDefault,
				},
				Agent:        agy.Agent,
				CWD:          cwd,
				Contour:      "personal",
				AgyHome:      home,
				Transcript:   agy.TranscriptPath(home, sid),
				AgentVersion: "1.5.25",
			},
			Pending: []agy.Pending{},
			Queue:   []agy.Queued{},
			Models: []agy.Model{
				{Model: "gemini-4-neon", Name: "Gemini 4 Neon", Effort: "medium", Efforts: []string{"low", "medium", "high"}},
				{Model: "gemini-4-pro", Name: "Gemini 4 Pro", Effort: "high", Efforts: []string{"low", "high", "xhigh"}},
			},
			Commands: []agy.Command{
				{Name: "compact", Description: "Compact conversation"},
				{Name: "plan", Description: "Enter plan mode"},
			},
			Said: true,
		},
	}
	f.writeSummary()
	go f.serve(ln)
	t.Cleanup(func() {
		f.mu.Lock()
		curLn := f.ln
		curSID := f.sid
		f.mu.Unlock()
		if curLn != nil {
			_ = curLn.Close()
		}
		_ = os.Remove(stream.SocketPath(curSID))
		_ = os.Remove(stream.StatePath(curSID))
		_ = os.Remove(stream.SocketPath(sid))
		_ = os.Remove(stream.StatePath(sid))
	})
	return f
}

func writeFakeProcStat(t *testing.T, proc string, pid int, comm, start string) {
	t.Helper()
	dir := filepath.Join(proc, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fields := append([]string{"S", "1"}, strings.Split(strings.Repeat("0 ", 17), " ")[:17]...)
	stat := fmt.Sprintf("%d (%s) %s %s\n", pid, comm, strings.Join(fields, " "), start)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeAgyHolder) writeSummary() {
	f.mu.Lock()
	sid := f.sid
	raw, _ := json.Marshal(f.state.Summary)
	f.mu.Unlock()
	_ = os.WriteFile(stream.StatePath(sid), raw, 0o600)
}

func (f *fakeAgyHolder) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			var req agy.Request
			if err := json.NewDecoder(c).Decode(&req); err != nil {
				_ = json.NewEncoder(c).Encode(agy.Reply{Error: err.Error()})
				return
			}
			_ = json.NewEncoder(c).Encode(f.handle(req))
		}(conn)
	}
}

func (f *fakeAgyHolder) handle(req agy.Request) agy.Reply {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	switch req.Op {
	case agy.OpState:
		st := f.state
		st.Pending = slices.Clone(f.state.Pending)
		st.Queue = slices.Clone(f.state.Queue)
		f.mu.Unlock()
		return agy.Reply{OK: true, State: &st}
	case agy.OpSend:
		steered := f.state.Busy && f.steer
		queued := f.state.Busy && !steered
		id := req.UUID
		if id == "" {
			id = testAgySID2
		}
		if queued {
			f.state.Queue = append(f.state.Queue, agy.Queued{UUID: id, Text: req.Text, Images: req.Images, Since: time.Now()})
		}
		f.mu.Unlock()
		return agy.Reply{OK: true, UUID: id, Queued: queued, Steered: steered}
	case agy.OpLetter:
		f.mu.Unlock()
		return agy.Reply{OK: true}
	case agy.OpUnqueue:
		idx := slices.IndexFunc(f.state.Queue, func(q agy.Queued) bool { return q.UUID == req.UUID })
		if idx < 0 {
			f.mu.Unlock()
			return agy.Reply{Error: "not queued"}
		}
		f.state.Queue = append(f.state.Queue[:idx], f.state.Queue[idx+1:]...)
		f.mu.Unlock()
		return agy.Reply{OK: true}
	case agy.OpRespond:
		idx := slices.IndexFunc(f.state.Pending, func(p agy.Pending) bool { return p.RequestID == req.RequestID })
		if idx < 0 {
			f.mu.Unlock()
			return agy.Reply{Error: "no such pending request"}
		}
		f.state.Pending = append(f.state.Pending[:idx], f.state.Pending[idx+1:]...)
		f.mu.Unlock()
		return agy.Reply{OK: true}
	case agy.OpAnswer, agy.OpDismiss:
		if f.state.Ask == nil || (req.ToolUseID != "" && f.state.Ask.ToolUseID != req.ToolUseID) {
			f.mu.Unlock()
			return agy.Reply{Error: "no matching ask"}
		}
		f.state.Ask = nil
		f.mu.Unlock()
		return agy.Reply{OK: true}
	case agy.OpControl:
		switch req.Subtype {
		case "set_model":
			f.state.Model, _ = req.Fields["model"].(string)
		case "set_effort":
			f.state.Effort, _ = req.Fields["effort"].(string)
		case "set_mode":
			f.state.Mode, _ = req.Fields["mode"].(string)
		case "cancel":
			f.state.Busy = false
		}
		f.mu.Unlock()
		f.writeSummary()
		return agy.Reply{OK: true}
	case agy.OpRename:
		f.state.Name = req.Name
		f.mu.Unlock()
		f.writeSummary()
		return agy.Reply{OK: true}
	case agy.OpReset:
		nextSID := f.resetSID
		if nextSID == "" {
			nextSID = testAgySID2
		}
		warn := f.resetWarn
		oldSID := f.sid
		oldLn := f.ln
		newLn, err := net.Listen("unix", stream.SocketPath(nextSID))
		if err != nil {
			f.mu.Unlock()
			return agy.Reply{Error: err.Error()}
		}
		f.ln = newLn
		f.sid = nextSID
		f.state.SessionID = nextSID
		f.state.Transcript = agy.TranscriptPath(f.home, nextSID)
		f.state.Busy = false
		f.state.Ask = nil
		f.state.Pending = []agy.Pending{}
		f.state.Queue = []agy.Queued{}
		f.mu.Unlock()
		go f.serve(newLn)
		f.writeSummary()
		_ = os.Remove(stream.StatePath(oldSID))
		if oldLn != nil {
			_ = oldLn.Close()
		}
		_ = os.Remove(stream.SocketPath(oldSID))
		return agy.Reply{OK: true, SessionID: nextSID, Warning: warn}
	case agy.OpParent:
		f.state.Parent = req.Parent
		f.mu.Unlock()
		f.writeSummary()
		return agy.Reply{OK: true}
	case agy.OpClose:
		cb := f.onClose
		wasBusy := f.wasBusy
		f.mu.Unlock()
		if cb != nil {
			cb(req)
		} else if !req.AfterTurn {
			_ = os.RemoveAll(filepath.Join(f.proc, strconv.Itoa(f.holder)))
			_ = os.RemoveAll(filepath.Join(f.proc, strconv.Itoa(f.child)))
			_ = os.Remove(stream.StatePath(f.sid))
		}
		return agy.Reply{OK: true, WasBusy: wasBusy}
	}
	f.mu.Unlock()
	return agy.Reply{Error: "unknown op"}
}

func (f *fakeAgyHolder) lastReq() agy.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[len(f.reqs)-1]
}

func TestAgyActionsSendFileUnqueueSetStopEscapeAndCommand(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	e := New(nil, "")
	ctx := t.Context()

	// Send while free and while busy (queued), then unqueue.
	detail, err := e.Execute(ctx, action.Request{ID: "1", Kind: action.SessionSend, Target: "gem", Text: "hello"})
	if err != nil || !strings.Contains(detail, "free") {
		t.Fatalf("send free = %q, %v", detail, err)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "1b", Kind: action.SessionSend, Target: "gem", Text: "hi", Asked: "q1"}); err == nil {
		t.Fatal("agy accepted Codex-only Asked field")
	}
	f.mu.Lock()
	f.state.Busy = true
	f.mu.Unlock()
	detail, err = e.Execute(ctx, action.Request{ID: "2", Kind: action.SessionSend, Target: "gem", Text: "later", MessageID: testAgySID2})
	if err != nil || !strings.Contains(detail, "queue") {
		t.Fatalf("send busy = %q, %v", detail, err)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "3", Kind: action.SessionUnqueue, Target: "gem", MessageID: testAgySID2}); err != nil {
		t.Fatalf("unqueue: %v", err)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "3b", Kind: action.SessionUnqueue, Target: "gem", MessageID: testAgySID2}); err == nil {
		t.Fatal("unqueue of already-removed message succeeded")
	}

	// File: inline PNG image + plain text file path + caption.
	png := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 32))
	detail, err = e.Execute(ctx, action.Request{
		ID: "4", Kind: action.SessionFile, Target: "gem", Text: "check both",
		Files: []action.File{
			{Name: "shot.png", Data: png},
			{Name: "notes.txt", Data: []byte("plain text")},
		},
	})
	if err != nil {
		t.Fatalf("file send: %v", err)
	}
	req := f.lastReq()
	if req.Op != agy.OpSend || len(req.Images) != 1 || req.Images[0].MIMEType != "image/png" ||
		req.Images[0].Data != base64.StdEncoding.EncodeToString(png) {
		t.Fatalf("image payload = %+v", req)
	}
	if !strings.Contains(req.Text, "check both") || !strings.Contains(req.Text, "notes.txt") {
		t.Fatalf("text payload = %q", req.Text)
	}

	// Set model, effort, model+effort, and all 4 unified permission modes.
	if _, err := e.Execute(ctx, action.Request{ID: "5", Kind: action.SessionSet, Target: "gem",
		Setting: &action.Setting{Model: "gemini-4-pro", Effort: "xhigh"}}); err != nil {
		t.Fatalf("set model+effort: %v", err)
	}
	if f.state.Model != "gemini-4-pro" || f.state.Effort != "xhigh" {
		t.Fatalf("state after set model+effort = model:%q effort:%q", f.state.Model, f.state.Effort)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "5b", Kind: action.SessionSet, Target: "gem",
		Setting: &action.Setting{Model: "gpt-5"}}); err == nil {
		t.Fatal("non-Gemini model accepted by agySet")
	}
	if _, err := e.Execute(ctx, action.Request{ID: "5c", Kind: action.SessionSet, Target: "gem",
		Setting: &action.Setting{Model: "gemini-4-neon", Scope: action.ScopeDefault}}); err == nil {
		t.Fatal("ScopeDefault accepted by agySet")
	}
	for unified, wantACP := range map[string]string{
		"plan":        agy.ModePlan,
		"ask":         agy.ModeDefault,
		"acceptEdits": agy.ModeAcceptEdits,
		"auto":        agy.ModeAuto,
	} {
		if _, err := e.Execute(ctx, action.Request{ID: "m-" + unified, Kind: action.SessionSet, Target: "gem",
			Setting: &action.Setting{Mode: unified}}); err != nil {
			t.Fatalf("set mode %s: %v", unified, err)
		}
		if f.state.Mode != wantACP {
			t.Fatalf("mode %s sent ACP %q, want %q", unified, f.state.Mode, wantACP)
		}
	}

	// Stop when busy, then when idle.
	detail, err = e.Execute(ctx, action.Request{ID: "6", Kind: action.SessionStop, Target: "gem"})
	if err != nil || !strings.Contains(detail, "interrupted") {
		t.Fatalf("stop busy = %q, %v", detail, err)
	}
	detail, err = e.Execute(ctx, action.Request{ID: "7", Kind: action.SessionStop, Target: "gem"})
	if err != nil || !strings.Contains(detail, "nothing to interrupt") {
		t.Fatalf("stop idle = %q, %v", detail, err)
	}

	// Command: /compact works; /clear and /review refused.
	if _, err := e.Execute(ctx, action.Request{ID: "8", Kind: action.SessionCommand, Target: "gem",
		Command: &action.Command{Name: "compact"}}); err != nil {
		t.Fatalf("/compact: %v", err)
	}
	if got := f.lastReq(); got.Op != agy.OpSend || got.Text != "/compact" {
		t.Fatalf("/compact sent %+v", got)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "8b", Kind: action.SessionCommand, Target: "gem",
		Command: &action.Command{Name: "clear"}}); err == nil {
		t.Fatal("/clear accepted for agy")
	}

	// Escape clears pending permission + ask; idle reports nothing stands in the way.
	f.mu.Lock()
	f.state.Pending = []agy.Pending{{
		RequestID: "req-1", Tool: "run_command",
		Options: []agy.PermissionOption{
			{OptionID: "allow", Name: "Allow", Kind: "allow_once"},
			{OptionID: "deny", Name: "Reject", Kind: "reject_once"},
		},
	}}
	f.state.Ask = &agy.Ask{ToolUseID: "ask-1", Questions: []agy.AskQuestion{{ID: "q1", Text: "Go?"}}}
	f.mu.Unlock()
	if detail, err := e.Execute(ctx, action.Request{ID: "9", Kind: action.SessionEscape, Target: "gem"}); err != nil || !strings.Contains(detail, "2 requests") {
		t.Fatalf("escape = %q, %v", detail, err)
	}
	if detail, err := e.Execute(ctx, action.Request{ID: "10", Kind: action.SessionEscape, Target: "gem"}); err != nil || !strings.Contains(detail, "nothing stands in the way") {
		t.Fatalf("escape idle = %q, %v", detail, err)
	}

	// Unsupported actions return clean refusal.
	for _, kind := range []action.Kind{action.SessionShell, action.SessionRemote, action.WindowOpen, action.TaskStop} {
		if _, err := e.Execute(ctx, action.Request{ID: "u-" + string(kind), Kind: kind, Target: "gem"}); err == nil || !strings.Contains(err.Error(), "Gemini session") {
			t.Errorf("%s: got %v, want Gemini refusal", kind, err)
		}
	}
}

func TestAgySendDetailOutcomes(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	e := New(nil, "")
	ctx := t.Context()

	detail, err := e.Execute(ctx, action.Request{ID: "free", Kind: action.SessionSend, Target: "gem", Text: "first"})
	if err != nil || !strings.Contains(detail, "free — a turn started with it") || strings.Contains(detail, "busy") {
		t.Fatalf("send free = %q, %v", detail, err)
	}

	f.mu.Lock()
	f.state.Busy = true
	f.steer = true
	f.mu.Unlock()
	detail, err = e.Execute(ctx, action.Request{ID: "steer", Kind: action.SessionSend, Target: "gem", Text: "second"})
	if err != nil || !strings.Contains(detail, "busy — the message joins the running turn") ||
		strings.Contains(detail, "free") || strings.Contains(detail, "queue") {
		t.Fatalf("send steer = %q, %v", detail, err)
	}

	f.mu.Lock()
	f.steer = false
	f.mu.Unlock()
	detail, err = e.Execute(ctx, action.Request{ID: "queued", Kind: action.SessionSend, Target: "gem", Text: "third"})
	if err != nil || !strings.Contains(detail, "busy — the message waits in its queue") ||
		strings.Contains(detail, "free") || strings.Contains(detail, "joins") {
		t.Fatalf("send queued = %q, %v", detail, err)
	}
}

func TestAgyPermissionProtocolOnlyAndAskAnswerDismiss(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	e := New(nil, "")
	ctx := t.Context()

	// Permission exposes ONLY protocol options (no synthesized Allow always, Lasting: false)
	// and never touches antigravity-cli/settings.json.
	f.mu.Lock()
	f.state.Pending = []agy.Pending{{
		RequestID: "perm-42",
		Tool:      "run_command",
		Title:     "Run command",
		Input:     json.RawMessage(`{"CommandLine":"echo hi"}`),
		Options: []agy.PermissionOption{
			{OptionID: "allow", Name: "Allow", Kind: "allow_once"},
			{OptionID: "deny", Name: "Reject", Kind: "reject_once"},
		},
	}}
	f.mu.Unlock()

	perm, err := e.Permission(ctx, "gem")
	if err != nil || perm == nil {
		t.Fatalf("Permission = %+v, %v", perm, err)
	}
	if perm.Tool != "run_command" || perm.Fingerprint != "perm-42" || len(perm.Options) != 2 {
		t.Fatalf("perm = %+v", perm)
	}
	for _, opt := range perm.Options {
		if opt.Lasting {
			t.Fatalf("agy permission synthesized Lasting option: %+v", perm.Options)
		}
	}
	// Wrong fingerprint must be refused.
	if _, err := e.Execute(ctx, action.Request{ID: "p1", Kind: action.SessionPermit, Target: "gem",
		Permit: &action.Permit{Option: 1, Fingerprint: "stale"}}); err == nil {
		t.Fatal("stale fingerprint accepted")
	}
	// Correct fingerprint sends OptionID "allow" without creating settings.json.
	if _, err := e.Execute(ctx, action.Request{ID: "p2", Kind: action.SessionPermit, Target: "gem",
		Permit: &action.Permit{Option: 1, Fingerprint: "perm-42"}}); err != nil {
		t.Fatalf("SessionPermit: %v", err)
	}
	if got := f.lastReq(); got.Op != agy.OpRespond || got.RequestID != "perm-42" || got.OptionID != "allow" {
		t.Fatalf("permit sent %+v", got)
	}
	settingsPath := filepath.Join(f.home, "antigravity-cli", "settings.json")
	if _, err := os.Stat(settingsPath); !os.IsNotExist(err) {
		t.Fatalf("SessionPermit touched agy settings.json: %v", err)
	}

	// Ask + Answer + Dismiss.
	f.mu.Lock()
	f.state.Ask = &agy.Ask{
		SessionID: testAgySID,
		ToolUseID: "ask-99",
		Questions: []agy.AskQuestion{
			{ID: "q1", Text: "Color?", Options: []agy.AskOption{{Label: "Red"}, {Label: "Blue"}}},
			{ID: "q2", Text: "Tags?", Multi: true, Options: []agy.AskOption{{Label: "A"}, {Label: "B"}}},
		},
	}
	f.mu.Unlock()
	if _, err := e.Execute(ctx, action.Request{ID: "a1", Kind: action.SessionAnswer, Target: "gem",
		Answer: &action.Answer{AskID: "ask-99", Picks: [][]int{{1, 2}, {1}}}}); err == nil {
		t.Fatal("single-choice question accepted two picks")
	}
	if _, err := e.Execute(ctx, action.Request{ID: "a2", Kind: action.SessionAnswer, Target: "gem",
		Answer: &action.Answer{AskID: "ask-99", Picks: [][]int{{2}, {1, 2}}, Notes: []string{"dark", ""}}}); err != nil {
		t.Fatalf("SessionAnswer: %v", err)
	}
	got := f.lastReq()
	if got.Op != agy.OpAnswer || got.ToolUseID != "ask-99" ||
		!slices.Equal(got.Answers["q1"], []string{"Blue — dark"}) ||
		!slices.Equal(got.Answers["q2"], []string{"A", "B"}) {
		t.Fatalf("answer request = %+v", got)
	}

	f.mu.Lock()
	f.state.Ask = &agy.Ask{SessionID: testAgySID, ToolUseID: "ask-100", Questions: []agy.AskQuestion{{ID: "q1", Text: "Next?"}}}
	f.mu.Unlock()
	if _, err := e.Execute(ctx, action.Request{ID: "d1", Kind: action.SessionDismiss, Target: "gem",
		Answer: &action.Answer{AskID: "ask-100"}}); err != nil {
		t.Fatalf("SessionDismiss: %v", err)
	}
	if got := f.lastReq(); got.Op != agy.OpDismiss || got.ToolUseID != "ask-100" {
		t.Fatalf("dismiss request = %+v", got)
	}
}

// A question of a round passed without an answer goes to the holder with no
// answer of its own, and the holder names it skipped; a round answered in
// nothing never reaches the holder.
func TestAgyRoundSkipsAQuestion(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	e := New(nil, "")
	f.mu.Lock()
	f.state.Ask = &agy.Ask{SessionID: testAgySID, ToolUseID: "ask-3", Questions: []agy.AskQuestion{
		{ID: "q1", Text: "Color?", Options: []agy.AskOption{{Label: "Red"}, {Label: "Blue"}}},
		{ID: "q2", Text: "Size?", Options: []agy.AskOption{{Label: "S"}, {Label: "L"}}},
		{ID: "q3", Text: "When?", Options: []agy.AskOption{{Label: "Now"}, {Label: "Later"}}},
	}}
	f.mu.Unlock()
	answer := func(id string, picks [][]int) error {
		_, err := e.Execute(t.Context(), action.Request{ID: id, Kind: action.SessionAnswer, Target: "gem",
			Answer: &action.Answer{AskID: "ask-3", Picks: picks}})
		return err
	}
	if err := answer("empty", [][]int{{}, {}, {}}); err == nil || !strings.Contains(err.Error(), "nothing to send") {
		t.Fatalf("a round answered in nothing = %v, want a refusal", err)
	}
	if got := f.lastReq(); got.Op == agy.OpAnswer {
		t.Fatalf("a round answered in nothing reached the holder: %+v", got)
	}
	if err := answer("skip", [][]int{{2}, {}, {1}}); err != nil {
		t.Fatalf("a round with its second question skipped: %v", err)
	}
	got := f.lastReq()
	if _, said := got.Answers["q2"]; said || got.Op != agy.OpAnswer || len(got.Answers) != 2 ||
		!slices.Equal(got.Answers["q1"], []string{"Blue"}) || !slices.Equal(got.Answers["q3"], []string{"Now"}) {
		t.Fatalf("answer request = %+v", got)
	}
}

func TestAgyAskMissingOrReplaced(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	e := New(nil, "")
	ctx := t.Context()

	assertNoAskOps := func(label string) {
		t.Helper()
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, r := range f.reqs {
			if r.Op == agy.OpAnswer || r.Op == agy.OpDismiss {
				t.Fatalf("%s sent unexpected holder op %+v", label, r)
			}
		}
	}

	out, err := e.Execute(ctx, action.Request{
		ID: "d-empty", Kind: action.SessionDismiss, Target: "gem",
		Answer: &action.Answer{AskID: "ask-old"},
	})
	if err != nil {
		t.Fatalf("dismiss without question failed: %v", err)
	}
	if !strings.Contains(out, "nothing to dismiss") {
		t.Fatalf("dismiss without question = %q, want nothing to dismiss", out)
	}
	assertNoAskOps("dismiss without question")

	if _, err := e.Execute(ctx, action.Request{
		ID: "a-empty", Kind: action.SessionAnswer, Target: "gem",
		Answer: &action.Answer{AskID: "ask-old", Picks: [][]int{{1}}},
	}); err == nil {
		t.Fatal("answer without question went through")
	} else if !strings.Contains(err.Error(), "restart") || !strings.Contains(err.Error(), "ordinary message") || strings.Contains(err.Error(), "asking something else") {
		t.Fatalf("answer without question error = %q", err)
	}
	assertNoAskOps("answer without question")

	f.mu.Lock()
	f.state.Ask = &agy.Ask{SessionID: testAgySID, ToolUseID: "ask-new", Questions: []agy.AskQuestion{{ID: "q1", Text: "New?"}}}
	f.mu.Unlock()

	if _, err := e.Execute(ctx, action.Request{
		ID: "a-other", Kind: action.SessionAnswer, Target: "gem",
		Answer: &action.Answer{AskID: "ask-old", Picks: [][]int{{1}}},
	}); err == nil || !strings.Contains(err.Error(), "asking something else") {
		t.Fatalf("answer with another question = %v, want asking something else", err)
	}
	if _, err := e.Execute(ctx, action.Request{
		ID: "d-other", Kind: action.SessionDismiss, Target: "gem",
		Answer: &action.Answer{AskID: "ask-old"},
	}); err == nil || !strings.Contains(err.Error(), "asking something else") {
		t.Fatalf("dismiss with another question = %v, want asking something else", err)
	}
	assertNoAskOps("other question")
}

func TestAgyRenameMetadataLettersAskersAndAmbiguity(t *testing.T) {
	f1 := startFakeAgyHolder(t, testAgySID, "gem")
	f2 := addFakeAgyHolder(t, f1.proc, t.TempDir(), t.TempDir(), testAgySID2, "peer", 4202)
	e := New(nil, "")
	ctx := t.Context()

	// Role, Intent, Pin, Parent, Detach, SecretPut.
	roleText := "lead engineer"
	if _, err := e.Execute(ctx, action.Request{ID: "r1", Kind: action.SessionRole, Target: "gem", Role: &roleText}); err != nil {
		t.Fatalf("role: %v", err)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "i1", Kind: action.SessionIntent, Target: "gem",
		Intents: sessionintent.Values{sessionintent.First: "start here"}}); err != nil {
		t.Fatalf("intent: %v", err)
	}
	vals, err := e.Intents(ctx, "gem")
	if err != nil || vals[sessionintent.First] != "start here" {
		t.Fatalf("Intents = %v, %v", vals, err)
	}
	pinOn := true
	if _, err := e.Execute(ctx, action.Request{ID: "p1", Kind: action.SessionPin, Target: "gem", Pin: &pinOn}); err != nil {
		t.Fatalf("pin: %v", err)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "pa1", Kind: action.SessionParent, Target: "gem", Parent: "peer"}); err != nil {
		t.Fatalf("parent: %v", err)
	}
	if f1.state.Parent != "peer" {
		t.Fatalf("parent = %q, want peer", f1.state.Parent)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "dt1", Kind: action.SessionDetach, Target: "gem"}); err != nil {
		t.Fatalf("detach: %v", err)
	}
	if f1.state.Parent != "" {
		t.Fatalf("parent after detach = %q", f1.state.Parent)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "sec1", Kind: action.SecretPut, Target: "gem",
		Secret: &action.Secret{Name: "demo-secret", Text: "top-secret"}}); err != nil {
		t.Fatalf("secret.put: %v", err)
	}

	// Checklist kept under gem moves when gem is renamed to gem2.
	place := agyPlace(f1.state.Summary)
	if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{Place: place, Name: "gem", SessionID: testAgySID, PID: f1.child},
		[]checklist.Item{{Text: "step 1", Status: checklist.Active}}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	// Collision with peer is refused.
	if _, err := e.Execute(ctx, action.Request{ID: "rn0", Kind: action.SessionRename, Target: "gem", Rename: "peer"}); err == nil {
		t.Fatal("rename to taken agy name succeeded")
	}
	if _, err := e.Execute(ctx, action.Request{ID: "rn1", Kind: action.SessionRename, Target: "gem", Rename: "gem2"}); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if got := role.Read(role.Dir(), place, "gem2"); got == nil || got.Role != roleText {
		t.Fatalf("role did not follow rename: %+v", got)
	}
	if got := checklist.Read(checklist.Dir(), place, "gem2"); got == nil || len(got.Items) != 1 {
		t.Fatalf("checklist did not follow rename: %+v", got)
	}

	// Letters: peer -> gem2 works, self-letter refused.
	if _, err := e.Execute(ctx, action.Request{ID: "l1", Kind: action.SessionLetter, Target: "gem2", From: testAgySID2, Text: "status?"}); err != nil {
		t.Fatalf("letter peer->gem2: %v", err)
	}
	if got := f1.lastReq(); got.Op != agy.OpLetter || !strings.Contains(got.Text, "status?") {
		t.Fatalf("letter request = %+v", got)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "l2", Kind: action.SessionLetter, Target: "gem2", From: testAgySID, Text: "self"}); err == nil {
		t.Fatal("self-letter accepted")
	}

	// Askers: Models (maps ACP mode to unified), Commands, Status, Mcp, ChecklistCurrent.
	f1.mu.Lock()
	f1.state.Mode = agy.ModeAcceptEdits
	f1.mu.Unlock()
	models, err := e.Models(ctx, "gem2")
	if err != nil || models.Agent != agy.Agent || models.Mode != "acceptEdits" || len(models.List) != 2 {
		t.Fatalf("Models = %+v, %v", models, err)
	}
	cmds, err := e.Commands(ctx, "gem2")
	if err != nil || len(cmds.List) != 2 || cmds.List[0].Name != "compact" {
		t.Fatalf("Commands = %+v, %v", cmds, err)
	}
	st, err := e.Status(ctx, "gem2")
	if err != nil || st.Version != "1.5.25" {
		t.Fatalf("Status = %+v, %v", st, err)
	}
	if err := os.MkdirAll(filepath.Join(f1.home, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f1.home, "config", "mcp_config.json"),
		[]byte(`{"mcpServers":{"aacpanel":{"command":"/bin/aacpanel-exec","args":["-mcp"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mcpView, err := e.Mcp(ctx, "gem2", false)
	if err != nil || len(mcpView.Servers) != 1 || mcpView.Servers[0].Name != "aacpanel" {
		t.Fatalf("Mcp = %+v, %v", mcpView, err)
	}
	t.Setenv("AACP_AGY", filepath.Join(t.TempDir(), "missing-agy"))
	if _, err := e.ChecklistCurrent(ctx, "gem2", testAgySID, action.ChecklistInput{
		Checklist: action.ChecklistState{Items: []checklist.Item{{Text: "step 1", Status: checklist.Active}}},
		Log:       "CALL read",
	}); err == nil {
		t.Fatalf("ChecklistCurrent unexpectedly succeeded without agy")
	}
	if _, err := e.ChecklistCurrent(ctx, "gem2", testAgySID2, action.ChecklistInput{
		Checklist: action.ChecklistState{Items: []checklist.Item{{Text: "step 1", Status: checklist.Active}}},
		Log:       "CALL read",
	}); err == nil || !strings.Contains(err.Error(), "another conversation") {
		t.Fatalf("ChecklistCurrent wrong conversation err = %v", err)
	}
	for name, askErr := range map[string]error{
		"Side":      func() error { _, e := e.Side(ctx, "gem2", "hi", nil); return e }(),
		"Setup":     func() error { _, e := e.Setup(ctx, "gem2", action.SetupHooks); return e }(),
		"Window":    func() error { _, e := e.Window(ctx, "gem2"); return e }(),
		"Processes": func() error { _, e := e.Processes(ctx, "gem2"); return e }(),
	} {
		if askErr == nil || !strings.Contains(askErr.Error(), "Gemini session") {
			t.Errorf("%s error = %v, want Gemini refusal", name, askErr)
		}
	}

	// Ambiguity across two live agy sessions sharing the same name returns ErrSessionAmbiguous.
	f2.mu.Lock()
	f2.state.Name = "gem2"
	f2.mu.Unlock()
	f2.writeSummary()
	if _, err := e.Execute(ctx, action.Request{ID: "amb", Kind: action.SessionSend, Target: "gem2", Text: "hi"}); !errors.Is(err, action.ErrSessionAmbiguous) {
		t.Fatalf("ambiguous agy target = %v, want ErrSessionAmbiguous", err)
	}
}

func TestAgyFreezeThawAndObservers(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	e := New(nil, "")
	ctx := t.Context()

	// Set up observer alarm for the agy holder.
	k, _, dir := keptBy(t, e)
	caller := observer.Caller{Conversation: testAgySID, PID: f.child, Name: "gem", Agy: true, Home: f.home, Dir: f.cwd}
	if _, err := k.SetAlarm(ctx, caller, observer.AlarmAsk{Name: "wake", In: "5m"}); err != nil {
		t.Fatalf("SetAlarm for agy: %v", err)
	}
	// Verify observer Resolve/Alive/Wake work for agy.
	owners := observerOwners{e: e}
	owner, ok, err := owners.Find(ctx, testAgySID)
	if err != nil || !ok || !owner.Agy || owner.PID != f.child {
		t.Fatalf("observerOwners.Find = %+v %v %v", owner, ok, err)
	}
	if alive, known := owners.Alive(owner); !alive || !known {
		t.Fatalf("observerOwners.Alive = %v, %v", alive, known)
	}
	if err := owners.Wake(ctx, owner, "alarm wake", "time is up"); err != nil {
		t.Fatalf("observerOwners.Wake: %v", err)
	}
	if got := f.lastReq(); got.Op != agy.OpLetter || !strings.Contains(got.Text, "time is up") {
		t.Fatalf("wake letter = %+v", got)
	}

	// Set up cgroup v2 directory for the holder under aacp-agents.slice/run-agy.service.
	root := t.TempDir()
	beforeRoot := cgroupRoot
	cgroupRoot = root
	t.Cleanup(func() { cgroupRoot = beforeRoot })
	group := "/user.slice/user-1001.slice/user@1001.service/aacp.slice/" + AgentsSlice + "/run-agy.service"
	cgDir := filepath.Join(root, group)
	if err := os.MkdirAll(cgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.proc, strconv.Itoa(f.holder), "cgroup"), []byte("0::"+group+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"cgroup.events":  "populated 1\nfrozen 0\n",
		"cgroup.freeze":  "0",
		"memory.current": "1048576\n",
		"memory.reclaim": "",
	} {
		if err := os.WriteFile(filepath.Join(cgDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	beforeWrite := writeFreeze
	t.Cleanup(func() { writeFreeze = beforeWrite })
	var writes []string
	writeFreeze = func(path string, raw []byte, mode os.FileMode) error {
		v := string(raw)
		writes = append(writes, v)
		if err := os.WriteFile(path, raw, mode); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(cgDir, "cgroup.events"), []byte("populated 1\nfrozen "+v+"\n"), 0o600)
	}

	// Freeze -> marks alarm sleeping, freezes cgroup, blocks socket actions.
	if detail, err := e.Execute(ctx, action.Request{ID: "fr1", Kind: action.SessionFreeze, Target: "gem", Conversation: testAgySID}); err != nil || !strings.Contains(detail, "sleeps in run-agy.service") {
		t.Fatalf("SessionFreeze = %q, %v", detail, err)
	}
	alarmDir := filepath.Join(filepath.Dir(dir), "alarms")
	alarmRaw, err := os.ReadFile(filepath.Join(alarmDir, onlyEntry(t, alarmDir, ".json")+".json"))
	if err != nil || !strings.Contains(string(alarmRaw), `"sleeping":true`) {
		t.Fatalf("alarm not marked sleeping: %s (%v)", alarmRaw, err)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "fr-send", Kind: action.SessionSend, Target: "gem", Text: "hello"}); err == nil || !strings.Contains(err.Error(), "sleeps") {
		t.Fatalf("send while frozen = %v, want sleeps refusal", err)
	}

	// Thaw -> unfreezes cgroup, clears alarm sleeping, resumes actions.
	if detail, err := e.Execute(ctx, action.Request{ID: "th1", Kind: action.SessionThaw, Target: "gem", Conversation: testAgySID}); err != nil || !strings.Contains(detail, "awake") {
		t.Fatalf("SessionThaw = %q, %v", detail, err)
	}
	if !slices.Equal(writes, []string{"1", "0"}) {
		t.Fatalf("freeze writes = %v, want [1 0]", writes)
	}
	if _, err := e.Execute(ctx, action.Request{ID: "th-send", Kind: action.SessionSend, Target: "gem", Text: "back"}); err != nil {
		t.Fatalf("send after thaw: %v", err)
	}
}

func TestAgyOpenStrictContourHomeNoPersonalFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(registry.AgentsEnv, "claude,codex,agy")
	t.Setenv(registry.AgyHomesEnv, "")
	t.Setenv(hostcfg.ProjectRootsEnv, home)

	projDir := filepath.Join(home, "proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Fake systemd-run that records the launcher.Spec stdin and returns a launcher.Report.
	specFile := filepath.Join(t.TempDir(), "spec.json")
	fakeRun := filepath.Join(t.TempDir(), "systemd-run")
	script := fmt.Sprintf("#!/bin/sh\ncat > %q\nprintf '{\"session\":\"proj\",\"dir\":%q,\"agent\":9999,\"transport\":\"stream\",\"conversation\":%q}\\n'\n",
		specFile, projDir, testAgySID)
	if err := os.WriteFile(fakeRun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, fakeRun)

	e := New(nil, "")
	ctx := t.Context()

	// 1. Working contour WITHOUT a bound agy account MUST BE REFUSED (no fallback to ~/.gemini).
	_, _, err := e.Open(ctx, action.Request{
		ID: "o1", Kind: action.SessionOpen, Target: "proj",
		Project: &action.Project{
			Path: projDir, Session: "proj", Contour: "work",
			Launch: json.RawMessage(`{"agent":"agy","agyModel":"gemini-4-neon","agyPermissionMode":"acceptEdits"}`),
		},
	})
	if err == nil || !strings.Contains(err.Error(), "contour work has no agy") {
		t.Fatalf("working contour without agy account = %v, want refusal", err)
	}
	if _, serr := os.Stat(specFile); !os.IsNotExist(serr) {
		t.Fatal("launcher was invoked for working contour without agy account")
	}

	// 2. Resume on a working contour without an agy account MUST ALSO BE REFUSED.
	_, _, err = e.Open(ctx, action.Request{
		ID: "r1", Kind: action.SessionResume, Target: "proj", Resume: testAgySID,
		Agent: action.ResumeAgy, Contour: "work",
		Project: &action.Project{Path: projDir, Session: "proj", Contour: "work", Launch: json.RawMessage(`{"agent":"agy"}`)},
	})
	if err == nil || !strings.Contains(err.Error(), "contour work has no agy") {
		t.Fatalf("working contour resume without agy account = %v, want refusal", err)
	}

	// 3. Personal contour starts on ~/.gemini with ACP permission mode mapped from unified stop.
	detail, sess, err := e.Open(ctx, action.Request{
		ID: "o2", Kind: action.SessionOpen, Target: "proj",
		Project: &action.Project{
			Path: projDir, Session: "proj", Contour: "personal",
			Launch: json.RawMessage(`{"agent":"agy","agyModel":"gemini-4-neon","agyEffort":"low","agyPermissionMode":"acceptEdits","panelTools":false}`),
		},
	})
	if err != nil || sess != "proj" || !strings.Contains(detail, "contour personal") {
		t.Fatalf("personal open = %q %q %v", detail, sess, err)
	}
	rawSpec, err := os.ReadFile(specFile)
	if err != nil {
		t.Fatal(err)
	}
	var spec launcher.Spec
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Agy == nil || spec.Agy.Home != filepath.Join(home, ".gemini") || spec.Agy.Contour != "personal" ||
		spec.Agy.Model != "gemini-4-neon" || spec.Agy.Effort != "low" || spec.Agy.Mode != agy.ModeAcceptEdits ||
		spec.Agy.PanelTools == nil || *spec.Agy.PanelTools {
		t.Fatalf("personal agy spec = %+v (agy=%+v)", spec, spec.Agy)
	}

	// 4. Working contour WITH a bound agy account uses that account's home.
	acctHome := filepath.Join(home, "root", "contours", "work", "agy", "accounts", "one")
	detail, sess, err = e.Open(ctx, action.Request{
		ID: "o3", Kind: action.SessionOpen, Target: "proj",
		Project: &action.Project{
			Path: projDir, Session: "proj", ConfigDir: acctHome,
			Account: &action.AccountRef{Contour: "work", Agent: "agy", Name: "one"},
			Launch:  json.RawMessage(`{"agent":"agy"}`),
		},
	})
	if err != nil || sess != "proj" || !strings.Contains(detail, "account one of contour work") {
		t.Fatalf("working account open = %q %q %v", detail, sess, err)
	}
	rawSpec, _ = os.ReadFile(specFile)
	spec = launcher.Spec{}
	_ = json.Unmarshal(rawSpec, &spec)
	if spec.Agy == nil || spec.Agy.Home != acctHome || spec.Agy.Contour != "work" {
		t.Fatalf("working account agy spec = %+v", spec.Agy)
	}
}

func TestAgyRestartFreshResumeMcpReconnectCloseAndModels(t *testing.T) {
	f := startFakeAgyHolder(t, testAgySID, "gem")
	t.Setenv(hostcfg.ProjectRootsEnv, f.cwd)
	t.Setenv(registry.AgentsEnv, "claude,codex,agy")

	// Record a child owned by testAgySID so fresh restart transfers it via PassOwners.
	if err := stream.KeepOpened("child-1", stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "gem", Conversation: testAgySID},
		Session:      "child-1", SessionID: "child-1",
	}); err != nil {
		t.Fatal(err)
	}

	specFile := filepath.Join(t.TempDir(), "restart-spec.json")
	failLaunchFile := filepath.Join(t.TempDir(), "fail-launch")
	fakeRun := filepath.Join(t.TempDir(), "systemd-run")
	script := fmt.Sprintf(`#!/bin/sh
for a in "$@"; do last="$a"; done
if [ "$last" = "%s" ]; then
  printf '{"models":[{"model":"gemini-4-neon","name":"Gemini 4 Neon","effort":"medium","efforts":["low","medium"]}]}\n'
  exit 0
fi
if [ -f %q ]; then
  echo "simulated launch failure" >&2
  exit 1
fi
cat > %q
printf '{"session":"gem","dir":%q,"agent":4300,"transport":"stream","conversation":%q}\n'
`, agy.ModelsFlag, failLaunchFile, specFile, f.cwd, testAgySID2)
	if err := os.WriteFile(fakeRun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(systemdRunEnv, fakeRun)

	// Fake agy binary so launcher.AgyProgram() finds it.
	fakeAgyBin := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(fakeAgyBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_AGY", fakeAgyBin)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	e := New(nil, "")
	e.poll = 5 * time.Millisecond
	ctx := t.Context()

	// AgyModels runs -agy-models unit and caches result; fallback to cache when agy missing.
	models, err := e.AgyModels(ctx)
	if err != nil || len(models) != 1 || models[0].Model != "gemini-4-neon" {
		t.Fatalf("AgyModels = %+v, %v", models, err)
	}
	origPath := os.Getenv("PATH")
	t.Setenv("AACP_AGY", filepath.Join(t.TempDir(), "missing-agy"))
	t.Setenv("PATH", t.TempDir())
	cached, err := e.AgyModels(ctx)
	if err != nil || len(cached) != 1 || cached[0].Model != "gemini-4-neon" {
		t.Fatalf("AgyModels cache fallback = %+v, %v", cached, err)
	}
	t.Setenv("PATH", origPath)
	if _, err := os.Stat(hostpaths.Stream()); err != nil {
		t.Fatalf("hostpaths stream missing: %v", err)
	}

	// Self-close when busy schedules AfterTurn: true.
	f.mu.Lock()
	f.state.Busy = true
	f.mu.Unlock()
	detail, err := e.Execute(ctx, action.Request{ID: "cl-self", Kind: action.SessionClose, Target: "gem", Conversation: testAgySID})
	if err != nil || !strings.Contains(detail, "end of this turn") {
		t.Fatalf("self-close busy = %q, %v", detail, err)
	}
	if got := f.lastReq(); got.Op != agy.OpClose || !got.AfterTurn {
		t.Fatalf("self-close sent %+v, want AfterTurn=true", got)
	}

	// MCP reconnect refuses while busy, and refuses enable/disable.
	if _, err := e.Execute(ctx, action.Request{ID: "mcp1", Kind: action.SessionMcp, Target: "gem",
		Mcp: &action.McpChange{Server: "aacpanel", Do: action.McpDisable}}); err == nil {
		t.Fatal("McpDisable accepted for agy")
	}
	if _, err := e.Execute(ctx, action.Request{ID: "mcp2", Kind: action.SessionMcp, Target: "gem",
		Mcp: &action.McpChange{Server: "aacpanel", Do: action.McpReconnect}}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("McpReconnect while busy = %v, want busy refusal", err)
	}

	// Fresh restart transfers ownership of child-1 from testAgySID to testAgySID2
	// and hands the pending file to the new holder via PendingFrom.
	f.mu.Lock()
	f.state.Busy = false
	f.state.Parent = "lead"
	f.mu.Unlock()
	f.writeSummary()
	if err := stream.Keep(agy.PendingPath(testAgySID), []byte(`{"letters":["carry"]}`)); err != nil {
		t.Fatal(err)
	}

	detail, transfer, err := e.Restart(ctx, action.Request{
		ID: "rs1", Kind: action.SessionRestart, Target: "gem",
		Agent: action.ResumeAgy, Conversation: testAgySID, Text: "pick up the baton",
	})
	if err != nil || !strings.Contains(detail, "empty context") {
		t.Fatalf("fresh restart = %q, %+v, %v", detail, transfer, err)
	}
	if got := f.lastReq(); got.Op != agy.OpClose || got.DropPending {
		t.Fatalf("fresh restart close req = %+v, want DropPending=false", got)
	}
	if _, err := os.Stat(agy.PendingPath(testAgySID)); err != nil {
		t.Fatalf("fresh restart removed pending file before new holder adopted it: %v", err)
	}
	if transfer == nil || transfer.From != testAgySID || transfer.Conversation != testAgySID2 {
		t.Fatalf("owner transfer = %+v", transfer)
	}
	if got := stream.OwnerOf("child-1"); got.Conversation != testAgySID2 {
		t.Fatalf("child-1 owner after restart = %+v", got)
	}
	rawSpec, _ := os.ReadFile(specFile)
	var nextSpec launcher.Spec
	_ = json.Unmarshal(rawSpec, &nextSpec)
	if nextSpec.Resume != "" || nextSpec.Parent != "lead" || nextSpec.Agy == nil ||
		nextSpec.Agy.Intent != "pick up the baton" || nextSpec.Agy.PendingFrom != testAgySID {
		t.Fatalf("fresh restart spec = %+v (agy=%+v)", nextSpec, nextSpec.Agy)
	}

	// Failed fresh restart leaves the old pending file intact on disk.
	const testAgySID4 = "88888888-9999-4aaa-8bbb-cccccccccccc"
	f4 := addFakeAgyHolder(t, f.proc, f.home, f.cwd, testAgySID4, "gem-fail", 4207)
	pendingBody := `{"queue":[{"uuid":"aaaaaaaa-1111-4222-8333-444444444444","text":"keep-on-fail"}],"letters":["keep-letter"]}`
	if err := stream.Keep(agy.PendingPath(testAgySID4), []byte(pendingBody)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(failLaunchFile, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, failErr := e.Restart(ctx, action.Request{
		ID: "rs-fail", Kind: action.SessionRestart, Target: "gem-fail",
		Agent: action.ResumeAgy, Conversation: testAgySID4, Text: "try restart",
	})
	_ = os.Remove(failLaunchFile)
	if failErr == nil {
		t.Fatal("failed fresh restart succeeded unexpectedly")
	}
	if got := f4.lastReq(); got.Op != agy.OpClose || got.DropPending {
		t.Fatalf("failed fresh restart close req = %+v, want DropPending=false", got)
	}
	if gotPending, readErr := os.ReadFile(agy.PendingPath(testAgySID4)); readErr != nil || string(gotPending) != pendingBody {
		t.Fatalf("pending file after failed restart = %q (err=%v), want %q", gotPending, readErr, pendingBody)
	}

	// Soft reload via SessionMcp McpReconnect when idle preserves conversation id,
	// pending file, model, effort, and mode.
	f2 := addFakeAgyHolder(t, f.proc, f.home, f.cwd, testAgySID2, "gem-mcp", 4205)
	f2.mu.Lock()
	f2.state.Model = "gemini-4-pro"
	f2.state.Effort = "high"
	f2.state.Mode = agy.ModeAuto
	f2.mu.Unlock()
	if err := stream.Keep(agy.PendingPath(testAgySID2), []byte(`{"letters":["keep-on-reload"]}`)); err != nil {
		t.Fatal(err)
	}
	if detail, err := e.Execute(ctx, action.Request{ID: "mcp-ok", Kind: action.SessionMcp, Target: "gem-mcp",
		Mcp: &action.McpChange{Server: "aacpanel", Do: action.McpReconnect}}); err != nil || !strings.Contains(detail, "reloading") {
		t.Fatalf("McpReconnect idle = %q, %v", detail, err)
	}
	if got := f2.lastReq(); got.Op != agy.OpClose || got.DropPending {
		t.Fatalf("mcp reconnect close req = %+v, want DropPending=false", got)
	}
	if _, err := os.Stat(agy.PendingPath(testAgySID2)); err != nil {
		t.Fatalf("mcp reconnect removed pending file: %v", err)
	}
	rawSpec, _ = os.ReadFile(specFile)
	nextSpec = launcher.Spec{}
	_ = json.Unmarshal(rawSpec, &nextSpec)
	if nextSpec.Resume != testAgySID2 || nextSpec.Agy == nil || nextSpec.Agy.PendingFrom != "" ||
		nextSpec.Agy.Model != "gemini-4-pro" || nextSpec.Agy.Effort != "high" || nextSpec.Agy.Mode != agy.ModeAuto {
		t.Fatalf("mcp reconnect reload spec = %+v (agy=%+v)", nextSpec, nextSpec.Agy)
	}

	// Permanent close clears pending file.
	const testAgySID3 = "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
	f3 := addFakeAgyHolder(t, f.proc, f.home, f.cwd, testAgySID3, "gem-close", 4206)
	if err := stream.Keep(agy.PendingPath(testAgySID3), []byte(`{"letters":["drop-on-close"]}`)); err != nil {
		t.Fatal(err)
	}
	if detail, err := e.Execute(ctx, action.Request{ID: "cl-perm", Kind: action.SessionClose, Target: "gem-close",
		Conversation: testAgySID3}); err != nil || !strings.Contains(detail, "closed gracefully") {
		t.Fatalf("permanent close = %q, %v", detail, err)
	}
	if got := f3.lastReq(); got.Op != agy.OpClose || !got.DropPending {
		t.Fatalf("permanent close req = %+v, want DropPending=true", got)
	}
	if _, err := os.Stat(agy.PendingPath(testAgySID3)); !os.IsNotExist(err) {
		t.Fatalf("permanent close left pending file behind: %v", err)
	}

	// Kill clears pending file.
	const testAgySID5 = "99999999-aaaa-4bbb-8ccc-dddddddddddd"
	f5 := addFakeAgyHolder(t, f.proc, f.home, f.cwd, testAgySID5, "gem-kill", 4208)
	dummyHolder := exec.Command("cat")
	dummyIn, err := dummyHolder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := dummyHolder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = dummyIn.Close()
		_ = dummyHolder.Wait()
	})
	fakeHolderPID := dummyHolder.Process.Pid
	writeFakeProcStat(t, f.proc, fakeHolderPID, "aacpanel-exec", "12340")
	f5.mu.Lock()
	f5.holder = fakeHolderPID
	f5.state.Holder = fakeHolderPID
	f5.mu.Unlock()
	f5.writeSummary()
	if err := stream.Keep(agy.PendingPath(testAgySID5), []byte(`{"letters":["drop-on-kill"]}`)); err != nil {
		t.Fatal(err)
	}
	prevSignal := e.sendSignal
	e.sendSignal = func(pid int, sig syscall.Signal) error {
		procEntry := filepath.Join(f.proc, strconv.Itoa(pid))
		if sig == 0 {
			if _, err := os.Stat(procEntry); err != nil {
				return syscall.ESRCH
			}
			return nil
		}
		if sig == syscall.SIGKILL {
			_ = os.RemoveAll(procEntry)
		}
		return nil
	}
	detail, err = e.Execute(ctx, action.Request{ID: "kill-perm", Kind: action.SessionKill, Target: "gem-kill"})
	e.sendSignal = prevSignal
	if err != nil || !strings.Contains(detail, "killed") {
		t.Fatalf("kill = %q, %v", detail, err)
	}
	if _, err := os.Stat(agy.PendingPath(testAgySID5)); !os.IsNotExist(err) {
		t.Fatalf("kill left pending file behind: %v", err)
	}
}

func TestAgyResumeRestartContinuation(t *testing.T) {
	newRestartEnv := func(t *testing.T, f *fakeAgyHolder) string {
		t.Helper()
		t.Setenv(hostcfg.ProjectRootsEnv, f.cwd)
		t.Setenv(registry.AgentsEnv, "claude,codex,agy")
		specFile := filepath.Join(t.TempDir(), "restart-spec.json")
		fakeRun := filepath.Join(t.TempDir(), "systemd-run")
		script := fmt.Sprintf("#!/bin/sh\ncat > %q\nprintf '{\"session\":\"gem\",\"dir\":%q,\"agent\":4300,\"transport\":\"stream\",\"conversation\":%q}\\n'\n",
			specFile, f.cwd, testAgySID)
		if err := os.WriteFile(fakeRun, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(systemdRunEnv, fakeRun)
		fakeAgyBin := filepath.Join(t.TempDir(), "agy")
		if err := os.WriteFile(fakeAgyBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AACP_AGY", fakeAgyBin)
		return specFile
	}

	t.Run("mid-turn with step and work", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "gem")
		specFile := newRestartEnv(t, f)
		seenDir, err := os.MkdirTemp("/tmp", "agyseen")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(seenDir) })
		t.Setenv(seenDirEnv, seenDir)
		seenLn, err := net.Listen("unix", filepath.Join(seenDir, seenSocketName))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = seenLn.Close() })
		seen := &fakeSeen{
			found:     true,
			end:       4210,
			agyTasks:  []string{"build app"},
			agyAgents: []string{"researcher"},
		}
		go seen.serve(seenLn)

		wasBusy := true
		f.mu.Lock()
		f.state.Busy = true
		f.wasBusy = &wasBusy
		f.mu.Unlock()

		if _, err := checklist.Keep(checklist.Dir(), mcp.Binding{
			Place:     mcp.Place{ConfigDir: f.home, Dir: f.cwd},
			Name:      "gem",
			SessionID: testAgySID,
			PID:       f.child,
			Agy:       true,
		}, []checklist.Item{{Text: "verify diff", Status: checklist.Active}}, "", time.Now()); err != nil {
			t.Fatal(err)
		}

		e := New(nil, "")
		if _, _, err := e.Restart(t.Context(), action.Request{
			ID: "rs-busy", Kind: action.SessionRestart, Target: "gem",
			Agent: action.ResumeAgy, Conversation: testAgySID, Resume: testAgySID,
		}); err != nil {
			t.Fatalf("Restart failed: %v", err)
		}
		rawSpec, err := os.ReadFile(specFile)
		if err != nil {
			t.Fatal(err)
		}
		var nextSpec launcher.Spec
		if err := json.Unmarshal(rawSpec, &nextSpec); err != nil {
			t.Fatal(err)
		}
		if nextSpec.Resume != testAgySID || nextSpec.Agy == nil {
			t.Fatalf("unexpected spec: %+v", nextSpec)
		}
		for _, want := range []string{
			`<panel-message from="session restart">`,
			"interrupted mid-turn by a panel restart",
			"Active checklist step: verify diff.",
			"build app, researcher",
			"those processes are gone and their results are lost.",
		} {
			if !strings.Contains(nextSpec.Agy.Intent, want) {
				t.Errorf("continuation missing %q:\n%s", want, nextSpec.Agy.Intent)
			}
		}
	})

	t.Run("idle", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "gem")
		specFile := newRestartEnv(t, f)
		wasBusy := false
		f.mu.Lock()
		f.state.Busy = false
		f.wasBusy = &wasBusy
		f.mu.Unlock()

		e := New(nil, "")
		if _, _, err := e.Restart(t.Context(), action.Request{
			ID: "rs-idle", Kind: action.SessionRestart, Target: "gem",
			Agent: action.ResumeAgy, Conversation: testAgySID, Resume: testAgySID,
		}); err != nil {
			t.Fatalf("Restart failed: %v", err)
		}
		rawSpec, _ := os.ReadFile(specFile)
		var nextSpec launcher.Spec
		_ = json.Unmarshal(rawSpec, &nextSpec)
		if nextSpec.Agy == nil || nextSpec.Agy.Intent != "" {
			t.Fatalf("idle resume restart sent unexpected intent: %+v", nextSpec.Agy)
		}
	})

	t.Run("waiting", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "gem")
		specFile := newRestartEnv(t, f)
		f.mu.Lock()
		f.state.Busy = true
		f.state.Ask = &agy.Ask{
			SessionID: testAgySID,
			ToolUseID: "t1",
			Questions: []agy.AskQuestion{{ID: "q1", Header: "Confirm", Text: "Proceed?"}},
		}
		f.mu.Unlock()

		e := New(nil, "")
		if _, _, err := e.Restart(t.Context(), action.Request{
			ID: "rs-wait", Kind: action.SessionRestart, Target: "gem",
			Agent: action.ResumeAgy, Conversation: testAgySID, Resume: testAgySID,
		}); err != nil {
			t.Fatalf("Restart failed: %v", err)
		}
		rawSpec, _ := os.ReadFile(specFile)
		var nextSpec launcher.Spec
		_ = json.Unmarshal(rawSpec, &nextSpec)
		if nextSpec.Agy == nil || nextSpec.Agy.Intent != "" {
			t.Fatalf("waiting resume restart sent unexpected intent: %+v", nextSpec.Agy)
		}
	})

	t.Run("fresh restart while busy", func(t *testing.T) {
		f := startFakeAgyHolder(t, testAgySID, "gem")
		specFile := newRestartEnv(t, f)
		wasBusy := true
		f.mu.Lock()
		f.state.Busy = true
		f.wasBusy = &wasBusy
		f.mu.Unlock()

		e := New(nil, "")
		if _, _, err := e.Restart(t.Context(), action.Request{
			ID: "rs-fresh", Kind: action.SessionRestart, Target: "gem",
			Agent: action.ResumeAgy, Conversation: testAgySID,
			Project: &action.Project{
				Path:   f.cwd,
				Launch: json.RawMessage(`{"agent":"agy","intent":"start fresh"}`),
			},
		}); err != nil {
			t.Fatalf("Restart failed: %v", err)
		}
		rawSpec, _ := os.ReadFile(specFile)
		var nextSpec launcher.Spec
		_ = json.Unmarshal(rawSpec, &nextSpec)
		if nextSpec.Agy == nil || nextSpec.Agy.Intent != "start fresh" || action.IsPanelMessage(nextSpec.Agy.Intent) {
			t.Fatalf("fresh restart got unexpected intent: %+v", nextSpec.Agy)
		}
	})
}
