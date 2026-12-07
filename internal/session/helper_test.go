package session

import (
	"net/http"
	"strings"
	"testing"
)

func TestTheHelperToolsCarryTheCallerAndOneStartOptions(t *testing.T) {
	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"done"}`)
	h := hostWith(t, "", url)
	said, failed := call(t, Open(h), boundAs("lead", mine), map[string]any{
		"dir": "/srv/proj", "name": "review", "agent": "codex", "model": "gpt-6.1-sol", "effort": "high",
		"sandbox": "workspace-write", "writableRoots": []string{"/srv/cache"},
	})
	if failed || !strings.Contains(said, "immediately") {
		t.Fatalf("open: %s", said)
	}
	params := p.calls()[0]["params"].(map[string]any)
	c := params["codex"].(map[string]any)
	if p.calls()[0]["target"] != "review" || params["openedBy"] != mine || params["parent"] != "lead" || c["model"] != "gpt-6.1-sol" ||
		c["effort"] != "high" || c["sandbox"] != "workspace-write" || len(c["writableRoots"].([]any)) != 1 {
		t.Fatalf("open lost the caller or launch options: %v", params)
	}
	said, failed = call(t, Close(h), boundAs("lead", mine), map[string]any{"name": "codex-beef0001"})
	if failed || strings.Contains(said, "End the turn") {
		t.Fatalf("child close ended the parent: %s", said)
	}
	asked := p.calls()[1]
	params = asked["params"].(map[string]any)
	if asked["target"] != "codex-beef0001" || params["caller"] != mine || params["conversation"] != nil {
		t.Fatalf("child close lost the caller or closes itself: %v", asked)
	}
	for args, reason := range map[string]string{
		`{"dir":"/srv/proj","agent":"codex","effort":"mystery"}`:          "effort",
		`{"dir":"/srv/proj","agent":"codex","sandbox":"full"}`:            "sandbox",
		`{"dir":"/srv/proj","agent":"codex","writableRoots":["~/cache"]}`: "absolute",
		`{"dir":"/srv/proj","agent":"claude","model":"gpt-test"}`:         "neither an alias nor a model id",
		`{"dir":"/srv/proj","message":"a task"}`:                          "not the tool's",
	} {
		said, failed := Open(h).Call(t.Context(), boundAs("lead", mine), []byte(args))
		if !failed || !strings.Contains(said, reason) {
			t.Errorf("%s: %s", args, said)
		}
	}
	if len(p.calls()) != 2 {
		t.Fatal("invalid options reached the panel")
	}
}

// Claude takes a model and an effort for one start, held to the map's rule for
// them, and none of codex's sandbox: the tool refuses what claude would not
// take when the call names claude. A call that names no agent leaves the
// choice to the panel, which knows the project's agent, and the options go on
// as they were given.
func TestTheOpenToolChecksStartOptionsForTheAgentItNames(t *testing.T) {
	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"session lab started","contour":"work"}`)
	h := hostWith(t, "", url)
	said, failed := call(t, Open(h), boundAs("lead", mine), map[string]any{
		"dir": "/srv/proj/lab", "agent": "claude", "model": "claude-opus-4-5[1m]", "effort": "max",
	})
	if failed {
		t.Fatalf("claude with a model and an effort: %s", said)
	}
	c := p.calls()[0]["params"].(map[string]any)["codex"].(map[string]any)
	if len(c) != 2 || c["model"] != "claude-opus-4-5[1m]" || c["effort"] != "max" {
		t.Fatalf("claude's model and effort did not reach the panel: %v", p.calls()[0])
	}
	for args, reason := range map[string]string{
		`{"dir":"/srv/proj","agent":"claude","effort":"ultra"}`:           "ultracode is not among them",
		`{"dir":"/srv/proj","agent":"claude","sandbox":"read-only"}`:      "sandbox and writableRoots are Codex options",
		`{"dir":"/srv/proj","agent":"claude","writableRoots":["/srv/x"]}`: "sandbox and writableRoots are Codex options",
	} {
		said, failed := Open(h).Call(t.Context(), boundAs("lead", mine), []byte(args))
		if !failed || !strings.Contains(said, reason) {
			t.Errorf("%s: %s", args, said)
		}
	}
	if len(p.calls()) != 1 {
		t.Fatal("options claude does not take reached the panel")
	}
	said, failed = call(t, Open(h), boundAs("lead", mine), map[string]any{
		"dir": "/srv/proj/lab", "model": "claude-opus-4-5", "effort": "ultra", "sandbox": "read-only",
	})
	if failed || len(p.calls()) != 2 {
		t.Fatalf("a call without an agent was refused by the tool: %s", said)
	}
	c = p.calls()[1]["params"].(map[string]any)["codex"].(map[string]any)
	if c["model"] != "claude-opus-4-5" || c["effort"] != "ultra" || c["sandbox"] != "read-only" {
		t.Fatalf("the options of a call without an agent did not reach the panel as given: %v", p.calls()[1])
	}
}

func TestTheOpenToolChecksAgyStartOptionsAndHelperCallers(t *testing.T) {
	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"session gem-2 started","contour":"work"}`)
	h := hostWith(t, "", url)
	said, failed := call(t, Open(h), boundAs("lead", mine), map[string]any{
		"dir": "/srv/proj/lab", "name": "gem-helper", "agent": "agy",
		"model": "gemini-4-neon-low", "effort": "low",
	})
	if failed || !strings.Contains(said, "immediately") {
		t.Fatalf("claude opening agy helper: %s", said)
	}
	said, failed = call(t, AgyOpen(h), agyBound, map[string]any{
		"dir": "/srv/proj/lab", "agent": "agy", "model": "gemini-4-neon-high", "effort": "high",
	})
	if failed {
		t.Fatalf("agy opening agy helper: %s", said)
	}
	if len(p.calls()) != 2 {
		t.Fatalf("expected 2 open calls, got %d", len(p.calls()))
	}
	p0 := p.calls()[0]["params"].(map[string]any)
	c0 := p0["codex"].(map[string]any)
	if p.calls()[0]["target"] != "gem-helper" || p0["agent"] != "agy" || p0["openedBy"] != mine ||
		p0["parent"] != "lead" || c0["model"] != "gemini-4-neon-low" || c0["effort"] != "low" {
		t.Fatalf("open lost agy options or caller: %v", p.calls()[0])
	}
	p1 := p.calls()[1]["params"].(map[string]any)
	c1 := p1["codex"].(map[string]any)
	if p1["agent"] != "agy" || p1["openedBy"] != agyConv || p1["parent"] != "gem-work" ||
		c1["model"] != "gemini-4-neon-high" || c1["effort"] != "high" {
		t.Fatalf("agy caller open lost identity or options: %v", p.calls()[1])
	}
	for args, reason := range map[string]string{
		`{"dir":"/srv/proj","agent":"agy","model":"gpt-6.1-sol"}`:      "Gemini model",
		`{"dir":"/srv/proj","agent":"agy","effort":"ultra"}`:           "not one of low, medium, high, xhigh",
		`{"dir":"/srv/proj","agent":"agy","effort":"max"}`:             "not one of low, medium, high, xhigh",
		`{"dir":"/srv/proj","agent":"agy","sandbox":"read-only"}`:      "Codex options",
		`{"dir":"/srv/proj","agent":"agy","writableRoots":["/srv/x"]}`: "Codex options",
		`{"resume":"` + other + `","agent":"agy"}`:                     "for a new session",
	} {
		said, failed := Open(h).Call(t.Context(), boundAs("lead", mine), []byte(args))
		if !failed || !strings.Contains(said, reason) {
			t.Errorf("%s: %q (failed=%v), want %q", args, said, failed, reason)
		}
	}
	if len(p.calls()) != 2 {
		t.Fatalf("invalid agy options reached the panel: %d calls", len(p.calls()))
	}
	said, failed = call(t, AgyClose(h), agyBound, map[string]any{"name": "gem-helper"})
	if failed || strings.Contains(said, "End the turn") {
		t.Fatalf("agy closing child: %s", said)
	}
	closeCall := p.calls()[2]
	closeParams := closeCall["params"].(map[string]any)
	if closeCall["kind"] != "session.close" || closeCall["target"] != "gem-helper" ||
		closeParams["caller"] != agyConv || closeParams["conversation"] != nil {
		t.Fatalf("agy child close asked %v", closeCall)
	}
}

// session_open names an account for a new session alone, by name, and the
// panel checks it against the project's contour; a resume takes none.
func TestTheOpenToolCarriesTheAccountOfANewSession(t *testing.T) {
	p, url := startPanel(t, http.StatusOK, `{"ok":true,"detail":"session lab started","contour":"work"}`)
	h := hostWith(t, "", url)
	if said, failed := call(t, Open(h), boundAs("lead", mine), map[string]any{"dir": "/srv/proj/lab", "account": "two"}); failed {
		t.Fatalf("open on two: %s", said)
	}
	if got := p.calls()[0]["params"].(map[string]any)["account"]; got != "two" {
		t.Errorf("the open went to the panel with account %v, meant two", got)
	}
	said, failed := call(t, Open(h), boundAs("lead", mine), map[string]any{
		"resume": "11111111-1111-4111-8111-111111111111", "account": "two"})
	if !failed || !strings.Contains(said, "account") || len(p.calls()) != 1 {
		t.Errorf("a resume naming an account went with %q (failed %v), panel calls %d", said, failed, len(p.calls()))
	}
}
