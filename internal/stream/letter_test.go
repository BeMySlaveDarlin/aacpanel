package stream

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// A letter of the panel goes to claude as a message that names another
// session as its origin, in the permission class of this session, so claude
// frames it as a letter rather than the person's words and a session that
// runs without prompts takes it at once; it is no message of the person's
// and waits in no queue the panel shows. An empty one is refused.
func TestALetterOfThePanelIsNotThePersonsWords(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	if reply := r.ask(Request{Op: OpLetter, Text: " "}); reply.OK {
		t.Error("an empty letter was taken")
	}
	envelope := "<cross-session-message from-name=\"observer ci\">\nhit\n</cross-session-message>"
	if reply := r.ask(Request{Op: OpLetter, Text: envelope}); !reply.OK {
		t.Fatalf("the letter was refused: %+v", reply)
	}
	got := r.eventually(`"origin":{"from":"","fromMode":"prompting","kind":"peer"}`)
	if !strings.Contains(got, `from-name=\"observer ci\"`) {
		t.Errorf("claude read the letter as\n%s", got)
	}
	if s := r.state(); len(s.Queue) != 0 || !s.Said {
		t.Errorf("a letter stands in the queue of the person's messages, or left the conversation unsaid: %+v", s)
	}
}

// The class a letter names is the one claude counts the session in: bypass
// for a session that runs tools without asking, plan mode entered from it
// among them, prompting for any other — by the mode claude named, and before
// it has, by the mode it was started in.
func TestALetterNamesThePermissionClassOfTheSession(t *testing.T) {
	for _, c := range []struct {
		mode string
		argv []string
		want string
	}{
		{"bypassPermissions", nil, "bypass"},
		{"", []string{"claude", "--permission-mode", "bypassPermissions"}, "bypass"},
		{"", []string{"claude", "--permission-mode=bypassPermissions"}, "bypass"},
		{"plan", []string{"claude", "--dangerously-skip-permissions"}, "bypass"},
		{"plan", []string{"claude", "--permission-mode", "bypassPermissions"}, "bypass"},
		{"plan", []string{"claude"}, "prompting"},
		{"auto", []string{"claude", "--allow-dangerously-skip-permissions"}, "prompting"},
		{"default", []string{"claude", "--permission-mode", "bypassPermissions"}, "prompting"},
		{"", []string{"claude"}, "prompting"},
	} {
		if got := peerClass(c.mode, c.argv); got != c.want {
			t.Errorf("mode %q started with %q is %s, meant %s", c.mode, c.argv, got, c.want)
		}
	}
}

func TestAClaimLetterRetainsItsMessageIdentity(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	const id = "11111111-1111-4111-8111-111111111111"
	if reply := r.ask(Request{Op: OpLetter, UUID: "bad", Text: "The claim is due."}); reply.OK {
		t.Fatal("an invalid letter id was accepted")
	}
	if reply := r.ask(Request{Op: OpLetter, UUID: id, Text: "The claim is due."}); !reply.OK {
		t.Fatalf("claim letter: %+v", reply)
	}
	got := r.eventually(`"uuid":"` + id + `"`)
	if !strings.Contains(got, `"kind":"peer"`) {
		t.Fatalf("claim letter lost its origin: %s", got)
	}
}

func TestUnassertedPeerLetterOmitsFromModeInBypassMode(t *testing.T) {
	t.Setenv("FAKE_PERMISSION_MODE", "bypassPermissions")
	r := start(t, func(s *Spec) {
		s.Argv = append(s.Argv, "--permission-mode", "bypassPermissions")
	})
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 && s.Mode == "bypassPermissions" })

	panelEnv := "<cross-session-message from-name=\"observer ci\">\npanel note\n</cross-session-message>"
	if reply := r.ask(Request{Op: OpLetter, Text: panelEnv}); !reply.OK {
		t.Fatalf("panel OpLetter failed: %+v", reply)
	}
	r.eventually(`"fromMode":"bypass"`)

	const sockID = "22222222-2222-4222-8222-222222222222"
	peerEnv := "<cross-session-message from=\"uds:/tmp/s.sock\" from-name=\"lab\">\npeer note\n</cross-session-message>"
	if reply := r.ask(Request{Op: OpLetter, UUID: sockID, Text: peerEnv, PeerFrom: "uds:/tmp/s.sock", Unasserted: true}); !reply.OK {
		t.Fatalf("unasserted uds OpLetter failed: %+v", reply)
	}
	line := r.eventually(`"uuid":"` + sockID + `"`)
	var frame struct {
		Origin map[string]any `json:"origin"`
	}
	for _, raw := range strings.Split(line, "\n") {
		if strings.Contains(raw, sockID) {
			if err := json.Unmarshal([]byte(raw), &frame); err != nil {
				t.Fatalf("decode logged frame: %v", err)
			}
		}
	}
	if frame.Origin["kind"] != "peer" || frame.Origin["from"] != "uds:/tmp/s.sock" {
		t.Fatalf("unexpected peer origin: %#v", frame.Origin)
	}
	if _, hasMode := frame.Origin["fromMode"]; hasMode {
		t.Fatalf("unasserted peer letter must omit fromMode, got %#v", frame.Origin)
	}

	const heldID = "33333333-3333-4333-8333-333333333333"
	heldEnv := "<cross-session-message from=\"unknown\" from-name=\"codex\">\nhold-peer\n</cross-session-message>"
	if reply := r.ask(Request{Op: OpLetter, UUID: heldID, Text: heldEnv, PeerFrom: "unknown", Unasserted: true}); !reply.OK {
		t.Fatalf("held OpLetter failed: %+v", reply)
	}
	waitPendingCondition(t, r.spec.SessionID, "held peer letter stays pending", func(body string) bool {
		return strings.Contains(body, heldID)
	})
	// Give reader a moment to process peer_message_hold(state=held) and assert it stays pending.
	time.Sleep(100 * time.Millisecond)
	raw, err := os.ReadFile(PendingPath(r.spec.SessionID))
	if err != nil || !strings.Contains(string(raw), heldID) {
		t.Fatalf("peer_message_hold(held) must keep item pending, got %q (%v)", raw, err)
	}

	const dismissID = "44444444-4444-4444-8444-444444444444"
	dismissEnv := "<cross-session-message from=\"unknown\" from-name=\"codex\">\ndismiss-peer\n</cross-session-message>"
	if reply := r.ask(Request{Op: OpLetter, UUID: dismissID, Text: dismissEnv, PeerFrom: "unknown", Unasserted: true}); !reply.OK {
		t.Fatalf("dismiss OpLetter failed: %+v", reply)
	}
	waitPendingCondition(t, r.spec.SessionID, "dismissed peer letter drops from pending", func(body string) bool {
		return !strings.Contains(body, dismissID)
	})
	raw, err = os.ReadFile(PendingPath(r.spec.SessionID))
	if err != nil || !strings.Contains(string(raw), heldID) || strings.Contains(string(raw), dismissID) {
		t.Fatalf("expected held item kept and dismissed item dropped, got %q (%v)", raw, err)
	}
}
