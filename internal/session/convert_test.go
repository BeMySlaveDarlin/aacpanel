package session

import (
	"net/http"
	"strings"
	"testing"

	"aacpanel/internal/action"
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
