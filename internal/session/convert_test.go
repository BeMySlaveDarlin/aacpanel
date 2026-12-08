package session

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"aacpanel/internal/action"
	"aacpanel/internal/mcp"
	"aacpanel/internal/schema"
)

func TestConvertToolQueuesTargetAndChecksWork(t *testing.T) {
	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"Conversion to Codex queued."}`)
	h := hostWith(t, "", url)

	for _, tool := range []struct {
		name string
		got  bool
	}{
		{"claude", Convert(h).Allowed && Convert(h).Name == ConvertName},
		{"codex", CodexConvert(h).Allowed && CodexConvert(h).Name == ConvertName},
		{"agy", AgyConvert(h).Allowed && AgyConvert(h).Name == ConvertName},
	} {
		if !tool.got {
			t.Fatalf("%s convert tool is not registered or allowed", tool.name)
		}
	}

	// Valid calls for all three target agents pass conversation and agent.
	for _, agent := range []string{schema.AgentClaude, schema.AgentCodex, schema.AgentAgy} {
		said, failed := call(t, Convert(h), bound(mine), map[string]any{"agent": agent})
		if failed || !strings.Contains(said, "End the turn") {
			t.Fatalf("convert to %s failed: %v %s", agent, failed, said)
		}
	}
	calls := p.calls()
	if len(calls) != 3 {
		t.Fatalf("got %d panel calls, expected 3: %v", len(calls), calls)
	}
	for i, agent := range []string{schema.AgentClaude, schema.AgentCodex, schema.AgentAgy} {
		params, _ := calls[i]["params"].(map[string]any)
		if calls[i]["kind"] != string(action.SessionConvert) || params["conversation"] != mine || params["agent"] != agent {
			t.Fatalf("call %d went as %v", i, calls[i])
		}
	}

	// Invalid arguments and missing conversation are refused before calling the panel.
	for _, bad := range []map[string]any{
		{},
		{"agent": "other"},
		{"agent": ""},
		{"agent": schema.AgentCodex, "extra": true},
	} {
		if _, failed := call(t, Convert(h), bound(mine), bad); !failed {
			t.Fatalf("accepted bad convert args %v", bad)
		}
	}
	if _, failed := call(t, Convert(h), bound(""), map[string]any{"agent": schema.AgentCodex}); !failed {
		t.Fatal("accepted convert without conversation")
	}
	if len(p.calls()) != 3 {
		t.Fatalf("bad convert calls reached panel: %d", len(p.calls()))
	}

	// Background work blocks conversion unless anyway=true.
	busySnap := `{"at":9999999999,"sessions":[{"session":"demo","sessionId":"` + mine + `","work":{"agents":1}}]}`
	busyHost := hostWith(t, busySnap, url)
	if said, failed := call(t, Convert(busyHost), bound(mine), map[string]any{"agent": schema.AgentCodex}); !failed || !strings.HasPrefix(said, "WAIT:") {
		t.Fatalf("busy session was not held back: failed=%v said=%q", failed, said)
	}
	if said, failed := call(t, Convert(busyHost), bound(mine), map[string]any{"agent": schema.AgentCodex, "anyway": true}); failed {
		t.Fatalf("anyway=true did not override busy wait: %s", said)
	}
	last := p.calls()[len(p.calls())-1]["params"].(map[string]any)
	if last["anyway"] != true {
		t.Fatalf("anyway flag was not forwarded: %v", last)
	}
}

func TestConvertToolSchemaAndInstructionsCoverChild(t *testing.T) {
	for _, tool := range []mcp.Tool{Convert(Host{}), CodexConvert(Host{}), AgyConvert(Host{})} {
		if !tool.Allowed {
			t.Errorf("%s asks for permission", tool.Name)
		}
		if tool.Name != ConvertName || tool.Instructions == "" || strings.Contains(tool.Instructions, "\n") ||
			!strings.Contains(tool.Instructions, tool.Name) || !strings.Contains(tool.Instructions, "session_open") {
			t.Errorf("%s instructions = %q", tool.Name, tool.Instructions)
		}
		if n := utf8.RuneCountInString(tool.Instructions); n > 400 {
			t.Errorf("%s instructions too long: %d runes", tool.Name, n)
		}
		if n := len(tool.Description); n > 1536 {
			t.Errorf("%s description too long: %d bytes", tool.Name, n)
		}
		for _, want := range []string{"only this session", "session_open", "opening record", "anyway", "only on the person's word"} {
			if !strings.Contains(tool.Description, want) {
				t.Errorf("%s description missing %q: %s", tool.Name, want, tool.Description)
			}
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var s struct {
			Type       string                     `json:"type"`
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
			Additional *bool                      `json:"additionalProperties"`
		}
		if err := json.Unmarshal(raw, &s); err != nil || s.Type != "object" ||
			s.Additional == nil || *s.Additional || len(s.Properties) != 3 ||
			s.Properties["name"] == nil || s.Properties["agent"] == nil || s.Properties["anyway"] == nil ||
			!reflect.DeepEqual(s.Required, []string{"agent"}) {
			t.Errorf("%s schema = %s", tool.Name, raw)
		}
	}
}

func TestConvertToolChildConversionChecksWorkAndForwardsCaller(t *testing.T) {
	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"Conversion to Codex queued; the panel waits for the session to save."}`)
	// Parent has busy work; child is idle (and a Codex child matched by title has busy work).
	const (
		idleChild  = "11111111-1111-4111-8111-111111111111"
		busyClaude = "22222222-2222-4222-8222-222222222222"
		busyCodex  = "33333333-3333-4333-8333-333333333333"
	)
	snap := `{"sessionsAt":9999999999,"sessions":[` +
		`{"session":"lead","sessionId":"` + mine + `","work":{"agents":2}},` +
		`{"session":"worker","sessionId":"` + idleChild + `","work":{}},` +
		`{"session":"busy-child","sessionId":"` + busyClaude + `","work":{"workflows":1}},` +
		`{"session":"codex-33333333","title":"cx-worker","agent":"codex","sessionId":"` + busyCodex + `","work":{"observers":1}}` +
		`]}`
	h := hostWith(t, snap, url)

	// Idle child is accepted even while parent has active background work.
	said, failed := call(t, Convert(h), boundAs("lead", mine), map[string]any{"name": "worker", "agent": schema.AgentCodex})
	if failed || strings.Contains(said, "End the turn") || !strings.Contains(said, "this session can continue") || !strings.Contains(said, "by letter") {
		t.Fatalf("child convert reply = %q (failed=%v)", said, failed)
	}
	// Codex and Agy parents forward their own caller id identically.
	if said, failed := call(t, CodexConvert(h), codexBound, map[string]any{"name": "worker", "agent": schema.AgentAgy}); failed || strings.Contains(said, "End the turn") {
		t.Fatalf("codex parent child convert = %q (failed=%v)", said, failed)
	}
	if said, failed := call(t, AgyConvert(h), agyBound, map[string]any{"name": "worker", "agent": schema.AgentClaude}); failed || strings.Contains(said, "End the turn") {
		t.Fatalf("agy parent child convert = %q (failed=%v)", said, failed)
	}

	calls := p.calls()
	if len(calls) != 3 {
		t.Fatalf("expected 3 child convert calls, got %d: %v", len(calls), calls)
	}
	for i, want := range []struct{ caller, agent string }{
		{mine, schema.AgentCodex},
		{codexThread, schema.AgentAgy},
		{agyConv, schema.AgentClaude},
	} {
		params, _ := calls[i]["params"].(map[string]any)
		if calls[i]["kind"] != string(action.SessionConvert) || calls[i]["target"] != "worker" ||
			params["caller"] != want.caller || params["conversation"] != want.caller || params["agent"] != want.agent {
			t.Fatalf("call %d went as %v", i, calls[i])
		}
	}

	// Child background work blocks conversion for both named Claude/Agy and title-addressed Codex children.
	for _, name := range []string{"busy-child", "cx-worker"} {
		said, failed := call(t, Convert(h), boundAs("lead", mine), map[string]any{"name": name, "agent": schema.AgentClaude})
		if !failed || !strings.HasPrefix(said, "WAIT:") {
			t.Fatalf("busy child %s was not held back: failed=%v said=%q", name, failed, said)
		}
	}
	// Invalid names and naming self are refused before contacting the panel.
	for _, bad := range []map[string]any{
		{"name": "../escape", "agent": schema.AgentCodex},
		{"name": "a:b", "agent": schema.AgentCodex},
		{"name": "lead", "agent": schema.AgentCodex},
	} {
		if said, failed := call(t, Convert(h), boundAs("lead", mine), bad); !failed {
			t.Fatalf("bad child convert %v succeeded: %q", bad, said)
		}
	}
	if len(p.calls()) != 3 {
		t.Fatalf("blocked or invalid child convert reached panel: %v", p.calls()[3:])
	}

	// anyway: true overrides child background work wait and forwards anyway to the panel.
	if said, failed := call(t, Convert(h), boundAs("lead", mine), map[string]any{"name": "cx-worker", "agent": schema.AgentClaude, "anyway": true}); failed {
		t.Fatalf("anyway=true did not override busy child wait: %s", said)
	}
	last := p.calls()[len(p.calls())-1]
	lastParams := last["params"].(map[string]any)
	if last["target"] != "cx-worker" || lastParams["caller"] != mine || lastParams["anyway"] != true {
		t.Fatalf("child convert with anyway went as %v", last)
	}

	// Null name through MCP matches omitted name (self-conversion unchanged).
	pSelf, selfURL := startPanel(t, http.StatusOK, `{"ok":true,"detail":"Conversion to Codex queued."}`)
	selfHost := hostWith(t, "", selfURL)
	omitted, failed := callThroughMCP(t, Convert(selfHost), []byte(`{"agent":"codex"}`))
	if failed || !strings.Contains(omitted, "End the turn now") {
		t.Fatalf("self convert omitted name: %q (failed=%v)", omitted, failed)
	}
	nullName, failed := callThroughMCP(t, Convert(selfHost), []byte(`{"agent":"codex","name":null}`))
	if failed || nullName != omitted {
		t.Fatalf("self convert null name = %q (failed=%v), want %q", nullName, failed, omitted)
	}
	selfCalls := pSelf.calls()
	if len(selfCalls) != 2 || !reflect.DeepEqual(selfCalls[0], selfCalls[1]) || selfCalls[0]["target"] != "" {
		t.Fatalf("null name changed self-conversion payload: %v", selfCalls)
	}

	// Panel refusal surfaces as a tool error without telling the parent to end the turn.
	_, refuseURL := startPanel(t, http.StatusForbidden, "session stranger was not opened by the calling session")
	said, failed = call(t, Convert(hostWith(t, "", refuseURL)), boundAs("lead", mine), map[string]any{"name": "stranger", "agent": schema.AgentCodex})
	if !failed || !strings.Contains(said, "not opened by the calling session") || strings.Contains(said, "End the turn") {
		t.Fatalf("refused child convert = %q (failed=%v)", said, failed)
	}
}
