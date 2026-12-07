package check

import (
	"strings"
	"testing"
)

func TestSessionResetButtonAvailabilityByAgentAndTransport(t *testing.T) {
	execAll := map[string]any{
		"available": true,
		"kinds":     []string{"session.reset", "session.restart", "session.close", "session.pin"},
	}
	execOld := map[string]any{
		"available": true,
		"kinds":     []string{"session.restart", "session.close", "session.pin"},
	}
	pin := map[string]any{"why": ""}
	call := func(s, ex map[string]any, busy bool) []any {
		return []any{map[string]any{"s": s, "exec": ex, "pin": pin, "busy": busy}}
	}

	got := runModuleJS(t, "src/screens/sessions/controls.js", "endsOf", [][]any{
		call(map[string]any{"session": "c1", "transport": "stream", "holderProtocol": 3}, execAll, false),
		call(map[string]any{"session": "c2", "transport": "tmux"}, execAll, false),
		call(map[string]any{"session": "cx1", "agent": "codex", "transport": "stream"}, execAll, false),
		call(map[string]any{"session": "cx2", "agent": "codex", "transport": "tmux"}, execAll, false),
		call(map[string]any{"session": "ag1", "agent": "agy", "transport": "stream", "holderProtocol": 2}, execAll, false),
		call(map[string]any{"session": "ag2", "agent": "agy", "transport": "tmux"}, execAll, false),
		call(map[string]any{"session": "sl1", "transport": "stream", "holderProtocol": 3, "sleeping": true}, execAll, false),
		call(map[string]any{"session": "old1", "transport": "stream", "holderProtocol": 3}, execOld, false),
		call(map[string]any{"session": "busy1", "transport": "stream", "holderProtocol": 3}, execAll, true),
		call(map[string]any{"session": "c-old", "transport": "stream", "holderProtocol": 2}, execAll, false),
		call(map[string]any{"session": "c-nop", "transport": "stream"}, execAll, false),
		call(map[string]any{"session": "ag-old", "agent": "agy", "transport": "stream", "holderProtocol": 1}, execAll, false),
	})

	why := func(i int) string {
		m, _ := got[i].(map[string]any)
		s, _ := m["resetWhy"].(string)
		return s
	}
	note := func(i int) string {
		m, _ := got[i].(map[string]any)
		s, _ := m["resetNote"].(string)
		return s
	}

	for idx, label := range map[int]string{0: "claude stream", 1: "claude tmux", 2: "codex stream", 4: "agy stream"} {
		if w := why(idx); w != "" {
			t.Errorf("%s reset unexpectedly disabled: %q", label, w)
		}
		if note(idx) == "" {
			t.Errorf("%s missing resetNote", label)
		}
	}
	if !strings.Contains(why(3), "tmux") {
		t.Errorf("codex tmux resetWhy = %q, want tmux explanation", why(3))
	}
	if !strings.Contains(why(5), "move to the stream") {
		t.Errorf("agy tmux resetWhy = %q, want stream explanation", why(5))
	}
	if why(6) != "sleeping" {
		t.Errorf("sleeping resetWhy = %q, want sleeping", why(6))
	}
	if why(7) == "" {
		t.Error("old executor without session.reset left reset enabled")
	}
	if !strings.Contains(why(8), "already") {
		t.Errorf("busy resetWhy = %q, want busy explanation", why(8))
	}
	if !strings.Contains(why(9), "older stream holder") {
		t.Errorf("protocol 2 claude stream resetWhy = %q, want older stream holder explanation", why(9))
	}
	if !strings.Contains(why(10), "older stream holder") {
		t.Errorf("missing protocol claude stream resetWhy = %q, want older stream holder explanation", why(10))
	}
	if !strings.Contains(why(11), "older Gemini holder") {
		t.Errorf("protocol 1 agy stream resetWhy = %q, want older Gemini holder explanation", why(11))
	}
}
