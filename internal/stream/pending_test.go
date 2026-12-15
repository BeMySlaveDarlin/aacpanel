package stream

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type loggedUserFrame struct {
	UUID    string         `json:"uuid"`
	Content string         `json:"-"`
	Origin  map[string]any `json:"origin"`
	Message struct {
		Content string `json:"content"`
	} `json:"message"`
}

func setupPendingEnv(t *testing.T) string {
	t.Helper()
	// Keep unix sockets short under /tmp (< 108 bytes).
	run, err := os.MkdirTemp("", "holdp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(run) })
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("XDG_STATE_HOME", filepath.Join(run, "state"))
	t.Setenv("STREAM_FAKE_CLAUDE", "1")
	return run
}

func startPendingHolder(t *testing.T, run, logName string, mutate func(*Spec)) *rig {
	t.Helper()
	logPath := filepath.Join(run, logName)
	t.Setenv("FAKE_LOG", logPath)

	spec := Spec{Name: "demo", Dir: run, SessionID: NewSessionID(), Argv: []string{os.Args[0], "-test.run=^$"}}
	if mutate != nil {
		mutate(&spec)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &rig{t: t, spec: spec, log: logPath, done: make(chan error, 1), stop: cancel}
	exited := make(chan struct{})
	go func() {
		r.done <- Run(ctx, spec)
		close(exited)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			t.Error("the holder did not end after its context was cancelled")
		}
	})
	return r
}

func closePendingHolder(t *testing.T, r *rig, drop bool) {
	t.Helper()
	reply := r.ask(Request{Op: OpClose, DropPending: drop})
	if !reply.OK {
		t.Fatalf("OpClose failed: %+v", reply)
	}
	select {
	case err := <-r.done:
		if err != nil {
			t.Fatalf("holder exited with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("holder did not exit after OpClose")
	}
	r.stop()
}

func readLoggedUsers(t *testing.T, path string) []loggedUserFrame {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fake log %s: %v", path, err)
	}
	var out []loggedUserFrame
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var head struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(line), &head) != nil || head.Type != "user" {
			continue
		}
		var u loggedUserFrame
		if err := json.Unmarshal([]byte(line), &u); err != nil {
			t.Fatalf("decode user frame %q: %v", line, err)
		}
		u.Content = u.Message.Content
		out = append(out, u)
	}
	return out
}

func waitPendingCondition(t *testing.T, sid, what string, ok func(string) bool) {
	t.Helper()
	path := PendingPath(sid)
	var last string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			last = "<missing>"
		} else if err == nil {
			last = string(raw)
		}
		if ok(last) {
			return
		}
	}
	t.Fatalf("%s never happened for %s; last=%s", what, sid, last)
}

func waitPendingGone(t *testing.T, sid string) {
	t.Helper()
	waitPendingCondition(t, sid, "pending file removal", func(body string) bool {
		return body == "<missing>"
	})
}

func TestPendingSurvivesResumeInOrderOnce(t *testing.T) {
	run := setupPendingEnv(t)
	sid := NewSessionID()

	r1 := startPendingHolder(t, run, "log1.jsonl", func(s *Spec) {
		s.SessionID = sid
	})
	r1.waitFor("handshake", func(s State) bool { return len(s.Init) > 0 })

	if rep := r1.ask(Request{Op: OpSend, Text: "start-busy"}); !rep.OK {
		t.Fatalf("start-busy failed: %+v", rep)
	}
	r1.waitFor("busy turn started", func(s State) bool { return s.Busy && len(s.Queue) == 0 })

	const (
		humanID  = "aaaaaaaa-1111-4111-8111-111111111111"
		panelID  = "bbbbbbbb-2222-4222-8222-222222222222"
		peerID   = "cccccccc-3333-4333-8333-333333333333"
		panelEnv = "<cross-session-message from-name=\"observer ci\">\npanel note\n</cross-session-message>"
		peerEnv  = "<cross-session-message from=\"uds:/tmp/sender.sock\" from-name=\"sender\">\npeer note\n</cross-session-message>"
	)
	if rep := r1.ask(Request{Op: OpSend, UUID: humanID, Text: "human queued"}); !rep.OK {
		t.Fatalf("queued OpSend failed: %+v", rep)
	}
	if rep := r1.ask(Request{Op: OpLetter, UUID: panelID, Text: panelEnv}); !rep.OK {
		t.Fatalf("queued panel OpLetter failed: %+v", rep)
	}
	if rep := r1.ask(Request{Op: OpLetter, UUID: peerID, Text: peerEnv, PeerFrom: "uds:/tmp/sender.sock", Unasserted: true}); !rep.OK {
		t.Fatalf("queued peer OpLetter failed: %+v", rep)
	}

	st := r1.state()
	if len(st.Queue) != 1 || st.Queue[0].UUID != humanID {
		t.Fatalf("State.Queue = %+v, want only human message %s", st.Queue, humanID)
	}
	waitPendingCondition(t, sid, "all three items persisted", func(body string) bool {
		return strings.Contains(body, humanID) && strings.Contains(body, panelID) && strings.Contains(body, peerID)
	})

	closePendingHolder(t, r1, false)
	if _, err := os.Stat(PendingPath(sid)); err != nil {
		t.Fatalf("pending file vanished on non-dropping close: %v", err)
	}

	r2 := startPendingHolder(t, run, "log2.jsonl", func(s *Spec) {
		s.SessionID = sid
		s.Resumed = true
		s.Intent = "continue"
	})
	r2.waitFor("replayed queue absorbed", func(s State) bool { return len(s.Init) > 0 && !s.Busy && len(s.Queue) == 0 })
	waitPendingGone(t, sid)
	closePendingHolder(t, r2, false)

	users := readLoggedUsers(t, r2.log)
	if len(users) != 4 {
		t.Fatalf("replayed user frame count = %d, want 4 (%+v)", len(users), users)
	}
	if users[0].Content != "continue" ||
		users[1].UUID != humanID || users[1].Content != "human queued" ||
		users[2].UUID != panelID || users[2].Content != panelEnv ||
		users[3].UUID != peerID || users[3].Content != peerEnv {
		t.Fatalf("replayed order/content mismatch: %+v", users)
	}
	if users[2].Origin["fromMode"] != "prompting" || users[2].Origin["from"] != "" {
		t.Fatalf("panel letter lost asserting origin: %#v", users[2].Origin)
	}
	if users[3].Origin["from"] != "uds:/tmp/sender.sock" {
		t.Fatalf("peer letter lost PeerFrom: %#v", users[3].Origin)
	}
	if _, hasMode := users[3].Origin["fromMode"]; hasMode {
		t.Fatalf("unasserted peer letter must omit fromMode on replay: %#v", users[3].Origin)
	}

	// Resuming again must not repeat already accepted items.
	r3 := startPendingHolder(t, run, "log3.jsonl", func(s *Spec) {
		s.SessionID = sid
		s.Resumed = true
	})
	r3.waitFor("handshake", func(s State) bool { return len(s.Init) > 0 })
	closePendingHolder(t, r3, false)
	if third := readLoggedUsers(t, r3.log); len(third) != 0 {
		t.Fatalf("accepted items replayed on third start: %+v", third)
	}
}

func TestPendingSurvivesFreshRestartWithPendingFrom(t *testing.T) {
	run := setupPendingEnv(t)
	oldSID := NewSessionID()
	newSID := NewSessionID()

	r1 := startPendingHolder(t, run, "fresh1.jsonl", func(s *Spec) {
		s.SessionID = oldSID
	})
	r1.waitFor("handshake", func(s State) bool { return len(s.Init) > 0 })
	if rep := r1.ask(Request{Op: OpSend, Text: "start-busy"}); !rep.OK {
		t.Fatalf("start-busy failed: %+v", rep)
	}
	r1.waitFor("busy", func(s State) bool { return s.Busy && len(s.Queue) == 0 })

	const (
		humanID  = "dddddddd-1111-4111-8111-111111111111"
		panelID  = "eeeeeeee-2222-4222-8222-222222222222"
		peerID   = "ffffffff-3333-4333-8333-333333333333"
		panelEnv = "<cross-session-message from-name=\"observer ci\">\nfresh panel\n</cross-session-message>"
		peerEnv  = "<cross-session-message from=\"unknown\" from-name=\"codex-11111111\">\nfresh peer\n</cross-session-message>"
	)
	if rep := r1.ask(Request{Op: OpSend, UUID: humanID, Text: "fresh human"}); !rep.OK {
		t.Fatalf("OpSend: %+v", rep)
	}
	if rep := r1.ask(Request{Op: OpLetter, UUID: panelID, Text: panelEnv}); !rep.OK {
		t.Fatalf("panel OpLetter: %+v", rep)
	}
	if rep := r1.ask(Request{Op: OpLetter, UUID: peerID, Text: peerEnv, PeerFrom: "unknown", Unasserted: true}); !rep.OK {
		t.Fatalf("peer OpLetter: %+v", rep)
	}
	waitPendingCondition(t, oldSID, "all items persisted", func(body string) bool {
		return strings.Contains(body, peerID)
	})
	closePendingHolder(t, r1, false)

	r2 := startPendingHolder(t, run, "fresh2.jsonl", func(s *Spec) {
		s.SessionID = newSID
		s.PendingFrom = oldSID
		s.Intent = "fresh start"
	})
	r2.waitFor("fresh replay accepted", func(s State) bool { return len(s.Init) > 0 && !s.Busy && len(s.Queue) == 0 })
	waitPendingGone(t, oldSID)
	waitPendingGone(t, newSID)
	closePendingHolder(t, r2, false)

	users := readLoggedUsers(t, r2.log)
	if len(users) != 4 {
		t.Fatalf("fresh replay user count = %d, want 4 (%+v)", len(users), users)
	}
	if users[0].Content != "fresh start" ||
		users[1].UUID != humanID || users[1].Content != "fresh human" ||
		users[2].UUID != panelID || users[2].Content != panelEnv ||
		users[3].UUID != peerID || users[3].Content != peerEnv {
		t.Fatalf("fresh replay order/content mismatch: %+v", users)
	}
	if users[3].Origin["from"] != "unknown" {
		t.Fatalf("fresh peer letter lost PeerFrom: %#v", users[3].Origin)
	}
	if _, hasMode := users[3].Origin["fromMode"]; hasMode {
		t.Fatalf("fresh peer letter must omit fromMode: %#v", users[3].Origin)
	}
}

func TestAcceptedBeforeRestartIsNotRepeated(t *testing.T) {
	run := setupPendingEnv(t)
	t.Setenv("FAKE_ACCEPT_LIFECYCLE", "1")
	sid := NewSessionID()

	r1 := startPendingHolder(t, run, "accept1.jsonl", func(s *Spec) {
		s.SessionID = sid
	})
	r1.waitFor("handshake", func(s State) bool { return len(s.Init) > 0 })

	if rep := r1.ask(Request{Op: OpSend, Text: "accept:human-done"}); !rep.OK {
		t.Fatalf("accepted OpSend failed: %+v", rep)
	}
	r1.waitFor("human-done finished", func(s State) bool { return !s.Busy && len(s.Queue) == 0 })

	const acceptedLetterID = "12121212-1111-4111-8111-111111111111"
	const acceptedEnv = "<cross-session-message from-name=\"observer ci\">\naccept:letter-done\n</cross-session-message>"
	if rep := r1.ask(Request{Op: OpLetter, UUID: acceptedLetterID, Text: acceptedEnv}); !rep.OK {
		t.Fatalf("accepted OpLetter failed: %+v", rep)
	}
	waitPendingGone(t, sid)

	if rep := r1.ask(Request{Op: OpSend, Text: "start-busy"}); !rep.OK {
		t.Fatalf("start-busy failed: %+v", rep)
	}
	r1.waitFor("busy", func(s State) bool { return s.Busy && len(s.Queue) == 0 })

	const queuedID = "13131313-1111-4111-8111-111111111111"
	if rep := r1.ask(Request{Op: OpSend, UUID: queuedID, Text: "queued-mid-turn"}); !rep.OK {
		t.Fatalf("queued OpSend failed: %+v", rep)
	}
	waitPendingCondition(t, sid, "only queued item pending", func(body string) bool {
		return strings.Contains(body, queuedID) && !strings.Contains(body, "human-done") && !strings.Contains(body, acceptedLetterID)
	})
	closePendingHolder(t, r1, false)

	r2 := startPendingHolder(t, run, "accept2.jsonl", func(s *Spec) {
		s.SessionID = sid
		s.Resumed = true
	})
	r2.waitFor("replayed item accepted", func(s State) bool { return len(s.Init) > 0 && !s.Busy && len(s.Queue) == 0 })
	waitPendingGone(t, sid)
	closePendingHolder(t, r2, false)

	users := readLoggedUsers(t, r2.log)
	if len(users) != 1 || users[0].UUID != queuedID || users[0].Content != "queued-mid-turn" {
		t.Fatalf("expected only queued-mid-turn after restart, got %+v", users)
	}
}

func TestWithdrawnQueuedMessageDoesNotReturnOnRestart(t *testing.T) {
	run := setupPendingEnv(t)
	sid := NewSessionID()

	r1 := startPendingHolder(t, run, "withdraw1.jsonl", func(s *Spec) {
		s.SessionID = sid
	})
	r1.waitFor("handshake", func(s State) bool { return len(s.Init) > 0 })
	if rep := r1.ask(Request{Op: OpSend, Text: "start-busy"}); !rep.OK {
		t.Fatalf("start-busy failed: %+v", rep)
	}
	r1.waitFor("busy", func(s State) bool { return s.Busy && len(s.Queue) == 0 })

	const (
		keepID = "21212121-1111-4111-8111-111111111111"
		dropID = "23232323-2222-4222-8222-222222222222"
	)
	if rep := r1.ask(Request{Op: OpSend, UUID: keepID, Text: "keep-me"}); !rep.OK {
		t.Fatalf("keep OpSend: %+v", rep)
	}
	if rep := r1.ask(Request{Op: OpSend, UUID: dropID, Text: "drop-me"}); !rep.OK {
		t.Fatalf("drop OpSend: %+v", rep)
	}
	waitPendingCondition(t, sid, "both queued items persisted", func(body string) bool {
		return strings.Contains(body, keepID) && strings.Contains(body, dropID)
	})

	cancelRep := r1.ask(Request{Op: OpControl, Subtype: "cancel_async_message", Fields: map[string]any{"message_uuid": dropID}})
	if !cancelRep.OK || !cancelled(cancelRep.Response) {
		t.Fatalf("cancel_async_message failed: %+v (%s)", cancelRep, cancelRep.Response)
	}
	waitPendingCondition(t, sid, "withdrawn item removed from pending file", func(body string) bool {
		return strings.Contains(body, keepID) && !strings.Contains(body, dropID)
	})
	closePendingHolder(t, r1, false)

	r2 := startPendingHolder(t, run, "withdraw2.jsonl", func(s *Spec) {
		s.SessionID = sid
		s.Resumed = true
	})
	r2.waitFor("replayed item accepted", func(s State) bool { return len(s.Init) > 0 && !s.Busy && len(s.Queue) == 0 })
	closePendingHolder(t, r2, false)

	users := readLoggedUsers(t, r2.log)
	if len(users) != 1 || users[0].UUID != keepID || users[0].Content != "keep-me" {
		t.Fatalf("expected only keep-me after withdraw + restart, got %+v", users)
	}
}

func TestPermanentCloseDeletesPending(t *testing.T) {
	run := setupPendingEnv(t)
	sid := NewSessionID()

	r1 := startPendingHolder(t, run, "close1.jsonl", func(s *Spec) {
		s.SessionID = sid
	})
	r1.waitFor("handshake", func(s State) bool { return len(s.Init) > 0 })
	if rep := r1.ask(Request{Op: OpSend, Text: "start-busy"}); !rep.OK {
		t.Fatalf("start-busy failed: %+v", rep)
	}
	r1.waitFor("busy", func(s State) bool { return s.Busy && len(s.Queue) == 0 })

	if rep := r1.ask(Request{Op: OpSend, Text: "drop on close"}); !rep.OK {
		t.Fatalf("OpSend: %+v", rep)
	}
	if rep := r1.ask(Request{Op: OpLetter, Text: "<cross-session-message from=\"unknown\" from-name=\"codex\">\ndrop letter\n</cross-session-message>", PeerFrom: "unknown", Unasserted: true}); !rep.OK {
		t.Fatalf("OpLetter: %+v", rep)
	}
	waitPendingCondition(t, sid, "pending file exists before close", func(body string) bool {
		return body != "<missing>" && strings.Contains(body, "drop on close")
	})

	closePendingHolder(t, r1, true)
	if _, err := os.Stat(PendingPath(sid)); !os.IsNotExist(err) {
		t.Fatalf("PendingPath still present after DropPending close: %v", err)
	}

	r2 := startPendingHolder(t, run, "close2.jsonl", func(s *Spec) {
		s.SessionID = sid
		s.Resumed = true
	})
	r2.waitFor("handshake", func(s State) bool { return len(s.Init) > 0 })
	closePendingHolder(t, r2, false)

	if users := readLoggedUsers(t, r2.log); len(users) != 0 {
		t.Fatalf("dropped pending items replayed after resume: %+v", users)
	}
}
