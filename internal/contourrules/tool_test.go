package contourrules

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aacpanel/internal/mcp"
)

func TestToolValidationAndPanelForwarding(t *testing.T) {
	var seen []ToolRequest
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/contour-rules/tool" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var req ToolRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		seen = append(seen, req)
		rule := Rule{ID: 7, ProfileID: 2, Sort: 0, Text: "Use Go 1.24", Enabled: true, Author: "worker", CreatedAt: 100, UpdatedAt: 100}
		_ = json.NewEncoder(w).Encode(ToolResponse{
			Contour: "work",
			Rule:    &rule,
			Rules:   []Rule{rule},
		})
	}))
	defer panel.Close()

	tool := Tool(panel.URL)
	if !tool.Allowed || tool.Name != ToolName || tool.Standing != nil {
		t.Fatalf("unexpected tool metadata: allowed=%v name=%q standingNil=%v", tool.Allowed, tool.Name, tool.Standing == nil)
	}

	bind := func() (mcp.Binding, error) {
		return mcp.Binding{SessionID: "conv-123", Name: "worker"}, nil
	}

	// Valid add forwards bound SessionID and cleans text.
	out, failed := tool.Call(context.Background(), bind, json.RawMessage(`{"action":"add","text":"  Use Go 1.24  "}`))
	if failed {
		t.Fatalf("valid add failed: %s", out)
	}
	if len(seen) != 1 || seen[0].Conversation != "conv-123" || seen[0].Action != "add" || *seen[0].Text != "Use Go 1.24" {
		t.Fatalf("unexpected forwarded request: %+v", seen)
	}
	if !strings.Contains(out, `"position":1`) || !strings.Contains(out, `"contour":"work"`) {
		t.Fatalf("unexpected formatted tool reply: %s", out)
	}

	// Client-side validation rejects invalid calls without hitting panel.
	for name, args := range map[string]string{
		"empty add text":     `{"action":"add","text":"   "}`,
		"missing update id":  `{"action":"update","text":"x"}`,
		"empty update patch": `{"action":"update","id":7}`,
		"missing delete id":  `{"action":"delete"}`,
		"move zero pos":      `{"action":"move","id":7,"position":0}`,
		"unknown action":     `{"action":"drop"}`,
		"unknown field":      `{"action":"list","contour":"other"}`,
	} {
		out, failed := tool.Call(context.Background(), bind, json.RawMessage(args))
		if !failed {
			t.Errorf("%s succeeded unexpectedly: %s", name, out)
		}
	}
	if len(seen) != 1 {
		t.Errorf("invalid calls hit panel: %d requests", len(seen))
	}

	// Missing session ID is refused cleanly.
	unbound := func() (mcp.Binding, error) { return mcp.Binding{}, nil }
	if out, failed := tool.Call(context.Background(), unbound, json.RawMessage(`{"action":"list"}`)); !failed {
		t.Errorf("unbound call succeeded: %s", out)
	}
}
