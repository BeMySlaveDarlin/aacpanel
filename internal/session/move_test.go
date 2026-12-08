package session

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"aacpanel/internal/action"
	"aacpanel/internal/mcp"
)

func boundAgy(name, id string) mcp.Bind {
	return func() (mcp.Binding, error) {
		return mcp.Binding{
			Place:     mcp.Place{ConfigDir: "/home/u/.gemini", Dir: "/srv/proj/lab"},
			Name:      name,
			SessionID: id,
			PID:       5150,
			Agy:       true,
		}, nil
	}
}

func boundCodex(name, id string) mcp.Bind {
	return func() (mcp.Binding, error) {
		return mcp.Binding{
			Place:     mcp.Place{ConfigDir: "/home/u/.codex", Dir: "/srv/proj/lab"},
			Name:      name,
			SessionID: id,
			PID:       5250,
			Codex:     true,
		}, nil
	}
}

func TestMoveToolShapeAndInstructions(t *testing.T) {
	tool := Move(Host{})
	if !tool.Allowed {
		t.Error("session_move must be allowed")
	}
	if tool.Name != MoveName || tool.Instructions == "" || strings.Contains(tool.Instructions, "\n") ||
		!strings.Contains(tool.Instructions, tool.Name) {
		t.Errorf("bad instructions for %s: %q", tool.Name, tool.Instructions)
	}
	if n := utf8.RuneCountInString(tool.Instructions); n > 400 {
		t.Errorf("MoveInstructions too long: %d chars", n)
	}
	raw, _ := json.Marshal(tool.InputSchema)
	var schema struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
		Additional *bool                      `json:"additionalProperties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil || schema.Type != "object" ||
		schema.Additional == nil || *schema.Additional {
		t.Fatalf("unexpected schema: %s", raw)
	}
	if len(schema.Properties) != 4 || schema.Properties["dir"] == nil || schema.Properties["name"] == nil ||
		schema.Properties["intent"] == nil || schema.Properties["anyway"] == nil ||
		len(schema.Required) != 1 || schema.Required[0] != "dir" {
		t.Fatalf("unexpected schema fields: %s", raw)
	}
}

func TestMoveSelfFromAgyAndRefusalsForNonAgy(t *testing.T) {
	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"moved lab to /srv/proj/lab-wt","logged":true}`)
	h := hostWith(t, `{"at":2000,"sessions":[{"session":"lab","sessionId":"`+mine+`"}]}`, url)

	// Gemini self-move with intent succeeds.
	said, failed := call(t, AgyMove(h), boundAgy("lab", mine), map[string]any{
		"dir":    "/srv/proj/lab-wt",
		"intent": "Continue on branch feat-wt",
	})
	if failed || !strings.Contains(said, "End the turn now") || !strings.Contains(said, "/srv/proj/lab-wt") {
		t.Fatalf("agy self-move = (%q, %v)", said, failed)
	}
	calls := p.calls()
	if len(calls) != 1 {
		t.Fatalf("panel calls = %d, want 1", len(calls))
	}
	params, _ := calls[0]["params"].(map[string]any)
	if calls[0]["kind"] != string(action.SessionMove) || calls[0]["target"] != "" ||
		params["conversation"] != mine || params["dir"] != "/srv/proj/lab-wt" || params["intent"] != "Continue on branch feat-wt" {
		t.Fatalf("unexpected panel call: %+v", calls[0])
	}

	// Self-move without intent is refused before calling the panel.
	if said, failed := call(t, AgyMove(h), boundAgy("lab", mine), map[string]any{"dir": "/srv/proj/lab-wt"}); !failed || !strings.Contains(said, "intent") {
		t.Errorf("self-move without intent = (%q, %v)", said, failed)
	}
	// Relative directory is refused.
	if said, failed := call(t, AgyMove(h), boundAgy("lab", mine), map[string]any{"dir": "lab-wt", "intent": "go"}); !failed || !strings.Contains(said, "absolute") {
		t.Errorf("relative dir = (%q, %v)", said, failed)
	}
	// Claude self-move is refused with EnterWorktree hint.
	if said, failed := call(t, Move(h), boundAs("lab", mine), map[string]any{"dir": "/srv/proj/lab-wt", "intent": "go"}); !failed || !strings.Contains(said, "EnterWorktree") {
		t.Errorf("claude self-move = (%q, %v)", said, failed)
	}
	// Codex self-move is refused.
	if said, failed := call(t, CodexMove(h), boundCodex("codex-1234", mine), map[string]any{"dir": "/srv/proj/lab-wt", "intent": "go"}); !failed || !strings.Contains(said, "Gemini") {
		t.Errorf("codex self-move = (%q, %v)", said, failed)
	}
	// None of the refusals hit the panel.
	if len(p.calls()) != 1 {
		t.Errorf("refused calls reached the panel: %+v", p.calls()[1:])
	}
}

func TestMoveWaitsOutBackgroundWorkUnlessAnyway(t *testing.T) {
	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"moved","logged":true}`)
	h := hostWith(t, `{"at":2000,"sessions":[{"session":"lab","sessionId":"`+mine+`","work":{"tasks":1}}]}`, url)

	if said, failed := call(t, AgyMove(h), boundAgy("lab", mine), map[string]any{
		"dir": "/srv/proj/lab-wt", "intent": "Continue",
	}); !failed || !strings.HasPrefix(said, "WAIT: nothing was moved") {
		t.Fatalf("move with active background task = (%q, %v)", said, failed)
	}
	if len(p.calls()) != 0 {
		t.Fatalf("panel called despite active task: %+v", p.calls())
	}

	if said, failed := call(t, AgyMove(h), boundAgy("lab", mine), map[string]any{
		"dir": "/srv/proj/lab-wt", "intent": "Continue", "anyway": true,
	}); failed {
		t.Fatalf("move with anyway failed: %q", said)
	}
	calls := p.calls()
	if len(calls) != 1 || calls[0]["params"].(map[string]any)["anyway"] != true {
		t.Fatalf("anyway move call = %+v", calls)
	}
}

func TestMoveChildByParentOptionalIntentAndWorkCheck(t *testing.T) {
	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"moved worker to /srv/proj/lab-wt","logged":true}`)
	h := hostWith(t, `{"at":2000,"sessions":[{"session":"worker","sessionId":"`+other+`","agent":"agy","work":{"observers":1}}]}`, url)

	// Child with active observer blocks without anyway.
	if said, failed := call(t, Move(h), boundAs("lead", mine), map[string]any{
		"name": "worker", "dir": "/srv/proj/lab-wt",
	}); !failed || !strings.HasPrefix(said, "WAIT: nothing was moved") {
		t.Fatalf("child move with observer = (%q, %v)", said, failed)
	}
	// Self-targeting via name is refused.
	if said, failed := call(t, Move(h), boundAs("lead", mine), map[string]any{
		"name": "lead", "dir": "/srv/proj/lab-wt",
	}); !failed || !strings.Contains(said, "omit name") {
		t.Fatalf("self name in child move = (%q, %v)", said, failed)
	}
	// Child move without intent succeeds when anyway is set (or no work running).
	if said, failed := call(t, Move(h), boundAs("lead", mine), map[string]any{
		"name": "worker", "dir": "/srv/proj/lab-wt", "anyway": true,
	}); failed || !strings.Contains(said, "moved child worker") {
		t.Fatalf("child move without intent = (%q, %v)", said, failed)
	}
	// Child move with intent forwards intent too.
	if said, failed := call(t, CodexMove(h), boundCodex("codex-lead", mine), map[string]any{
		"name": "worker", "dir": "/srv/proj/lab-wt", "intent": "Run tests in worktree", "anyway": true,
	}); failed {
		t.Fatalf("codex parent child move with intent = (%q, %v)", said, failed)
	}
	calls := p.calls()
	if len(calls) != 2 {
		t.Fatalf("panel calls = %d, want 2", len(calls))
	}
	p0 := calls[0]["params"].(map[string]any)
	if calls[0]["kind"] != string(action.SessionMove) || calls[0]["target"] != "worker" ||
		p0["caller"] != mine || p0["conversation"] != mine || p0["dir"] != "/srv/proj/lab-wt" || p0["intent"] != nil {
		t.Errorf("first child call = %+v", calls[0])
	}
	p1 := calls[1]["params"].(map[string]any)
	if p1["caller"] != mine || p1["intent"] != "Run tests in worktree" {
		t.Errorf("second child call = %+v", calls[1])
	}
}
