package hook

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"aacpanel/internal/plugintools"
)

func TestPluginPolicyHookDynamicDecisions(t *testing.T) {
	var mu sync.Mutex
	tools := []plugintools.Tool{
		{Name: "gh_acme__view_prs", Policy: plugintools.PolicyAllow},
		{Name: "gh_acme__rerun_ci", Policy: plugintools.PolicyAsk},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/plugins/agent/tools" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(plugintools.LookupResponse{Contour: "acme", Tools: tools})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AACP_PANEL_URL", srv.URL)
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/u/.claude-acme")

	call := func(tool string) Reply {
		raw, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       tool,
			"session_id":      "conv-1",
			"cwd":             "/srv/acme",
		})
		return checkPluginPolicy("PreToolUse", raw, time.Now())
	}

	if r := call("mcp__aacpanel__checklist"); r != (Reply{}) {
		t.Fatalf("built-in tool must pass through untouched, got %+v", r)
	}
	if r := call("mcp__other__gh_acme__rerun_ci"); r != (Reply{}) {
		t.Fatalf("foreign MCP server tool must pass through untouched, got %+v", r)
	}
	if r := call("mcp__aacpanel__gh_acme__view_prs"); r.Allow == "" || r.Ask != "" || r.Deny != "" {
		t.Fatalf("allow tool reply = %+v", r)
	}
	if r := call("mcp__aacpanel__gh_acme__rerun_ci"); r.Ask == "" || r.Allow != "" || r.Deny != "" {
		t.Fatalf("ask tool reply = %+v", r)
	}
	if r := call("mcp__aacpanel__gh_acme__merge_pr"); r.Deny == "" {
		t.Fatalf("omitted/off tool must deny, got %+v", r)
	}

	// Dynamic flip ask -> allow without restart.
	mu.Lock()
	tools[1].Policy = plugintools.PolicyAllow
	mu.Unlock()
	if r := call("mcp__aacpanel__gh_acme__rerun_ci"); r.Allow == "" {
		t.Fatalf("dynamic allow flip failed: %+v", r)
	}

	// Verify wire JSON format for ask and allow.
	var buf strings.Builder
	if err := answer(&buf, "PreToolUse", Reply{Ask: "confirm"}); err != nil || !strings.Contains(buf.String(), `"permissionDecision":"ask"`) {
		t.Fatalf("wire ask JSON = %q (%v)", buf.String(), err)
	}
	buf.Reset()
	if err := answer(&buf, "PreToolUse", Reply{Allow: "ok"}); err != nil || !strings.Contains(buf.String(), `"permissionDecision":"allow"`) {
		t.Fatalf("wire allow JSON = %q (%v)", buf.String(), err)
	}

	// Unreachable panel fails safe to ask.
	t.Setenv("AACP_PANEL_URL", "http://127.0.0.1:1")
	if r := call("mcp__aacpanel__gh_acme__view_prs"); r.Ask == "" {
		t.Fatalf("unreachable panel must fail safe to ask, got %+v", r)
	}
}
