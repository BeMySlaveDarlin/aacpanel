package toolset

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"aacpanel/internal/mcp"
	"aacpanel/internal/plugintools"
)

func TestPluginToolsExposeFilterAndPartitionPolicies(t *testing.T) {
	var mu sync.Mutex
	var calls []plugintools.CallRequest
	tools := []plugintools.Tool{
		{Name: "gh_acme__view_prs", InstanceID: "gh_acme", PluginID: "gh", PluginName: "GitHub", Tool: "view_prs", Title: "PRs", Description: "List PRs", Policy: plugintools.PolicyAllow, ReadOnly: true},
		{Name: "gh_acme__rerun_ci", InstanceID: "gh_acme", PluginID: "gh", PluginName: "GitHub", Tool: "rerun_ci", Title: "Rerun CI", Description: "Rerun CI", Policy: plugintools.PolicyAsk, Changes: true},
	}

	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"cctm"}}`))
		case "/api/plugins/agent/tools":
			mu.Lock()
			list := slices.Clone(tools)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(plugintools.LookupResponse{ContourID: 1, Contour: "acme", Tools: list})
		case "/api/plugins/agent/call":
			var req plugintools.CallRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			calls = append(calls, req)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(plugintools.CallResponse{Text: "ok:" + req.Name})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(panel.Close)
	t.Setenv("AACP_PANEL_URL", panel.URL)

	cAllow, cAsk := ClaudePluginToolsFor("/home/u/.claude-acme", "/srv/acme")
	if !slices.Equal(cAllow, []string{"mcp__aacpanel__gh_acme__view_prs"}) || !slices.Equal(cAsk, []string{"mcp__aacpanel__gh_acme__rerun_ci"}) {
		t.Fatalf("ClaudePluginToolsFor = (%v, %v)", cAllow, cAsk)
	}
	codexAllow := CodexToolsFor("/home/u/.codex-acme", "/srv/acme")
	if !slices.Contains(codexAllow, "gh_acme__view_prs") || !slices.Contains(codexAllow, "gh_acme__rerun_ci") {
		t.Fatalf("CodexToolsFor must include allow and ask plugin tools to avoid double prompting: %v", codexAllow)
	}
	agyAllow, agyAsk := AgyToolsFor("/home/u/.gemini-acme", "/srv/acme")
	if !slices.Contains(agyAllow, "gh_acme__view_prs") || slices.Contains(agyAllow, "gh_acme__rerun_ci") || !slices.Equal(agyAsk, []string{"gh_acme__rerun_ci"}) {
		t.Fatalf("AgyToolsFor = (%v, %v)", agyAllow, agyAsk)
	}

	// Verify all three servers list exposed plugin tools and proxy calls.
	for _, tc := range []struct {
		name string
		srv  *mcp.Server
		meta string
	}{
		{"claude", Server(func() (mcp.Binding, error) {
			return mcp.Binding{Place: mcp.Place{ConfigDir: "/home/u/.claude-acme", Dir: "/srv/acme"}, SessionID: "s1", Name: "lead"}, nil
		}), ""},
		{"agy", AgyServerFor(func(json.RawMessage) (mcp.Binding, error) {
			return mcp.Binding{Place: mcp.Place{ConfigDir: "/home/u/.gemini-acme", Dir: "/srv/acme"}, SessionID: "g1", Name: "gem", Agy: true}, nil
		}, "/home/u/.gemini-acme", "/srv/acme"), `{"antigravity.google/conversation_id":"g1"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := exchange(t, tc.srv, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, toolCall(2, "gh_acme__view_prs", `{"state":"open"}`, tc.meta))
			var names []string
			for _, v := range replies[1]["result"].(map[string]any)["tools"].([]any) {
				names = append(names, v.(map[string]any)["name"].(string))
			}
			if !slices.Contains(names, "gh_acme__view_prs") || !slices.Contains(names, "gh_acme__rerun_ci") {
				t.Fatalf("tools/list missing plugin tools: %v", names)
			}
			res := replies[2]["result"].(map[string]any)
			if res["isError"] != nil || !strings.Contains(replies[2]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string), "ok:gh_acme__view_prs") {
				t.Fatalf("unexpected plugin call result: %v", res)
			}
		})
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 proxied plugin calls, got %d", len(calls))
	}
}

func TestCodexPluginToolsEnforceLivePolicyViaElicitation(t *testing.T) {
	var mu sync.Mutex
	var policy = plugintools.PolicyAsk
	var called int
	var listed = true

	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tasks/registry":
			_, _ = w.Write([]byte(`{"project":{"writer":"cctm"}}`))
		case "/api/plugins/agent/tools":
			mu.Lock()
			curListed, curPolicy := listed, policy
			mu.Unlock()
			out := []plugintools.Tool{}
			if curListed {
				out = append(out, plugintools.Tool{
					Name: "gh_acme__rerun_ci", InstanceID: "gh_acme", PluginID: "gh", PluginName: "GitHub",
					Tool: "rerun_ci", Title: "Rerun CI", Policy: curPolicy, Changes: true,
				})
			}
			_ = json.NewEncoder(w).Encode(plugintools.LookupResponse{ContourID: 1, Contour: "acme", Tools: out})
		case "/api/plugins/agent/call":
			mu.Lock()
			called++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(plugintools.CallResponse{Text: "rerun started"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(panel.Close)
	t.Setenv("AACP_PANEL_URL", panel.URL)

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	srv := CodexServerFor(func(json.RawMessage) (mcp.Binding, error) {
		return mcp.Binding{Place: mcp.Place{ConfigDir: "/home/u/.codex-acme", Dir: "/srv/acme"}, SessionID: codexThread, Name: "codex-1", Codex: true}, nil
	}, "/home/u/.codex-acme", "/srv/acme")
	done := make(chan error, 1)
	go func() {
		err := srv.Serve(context.Background(), inR, outW)
		_ = outW.Close()
		_ = inR.Close()
		done <- err
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("codex MCP server did not exit")
		}
	})

	rd := bufio.NewReader(outR)
	send := func(line string) {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	recv := func() map[string]any {
		t.Helper()
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("read reply: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("parse reply %q: %v", line, err)
		}
		return m
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"elicitation":{}}}}`)
	_ = recv()

	// 1. Verify schema requires ConfirmField boolean and message carries argument values.
	checkConfirmSchema := func(elicit map[string]any, wantMsgContains string) {
		t.Helper()
		if elicit["method"] != "elicitation/create" {
			t.Fatalf("expected elicitation/create for ask policy, got %v", elicit)
		}
		params, _ := elicit["params"].(map[string]any)
		if wantMsgContains != "" {
			msg, _ := params["message"].(string)
			if !strings.Contains(msg, wantMsgContains) {
				t.Fatalf("elicitation message %q missing %q", msg, wantMsgContains)
			}
		}
		schema, _ := params["requestedSchema"].(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		allowProp, _ := props[mcp.ConfirmField].(map[string]any)
		if len(props) == 0 || allowProp["type"] != "boolean" {
			t.Fatalf("requestedSchema must have non-empty boolean property %q, got %v", mcp.ConfirmField, schema)
		}
		reqFields, _ := schema["required"].([]any)
		hasReq := false
		for _, f := range reqFields {
			if f == mcp.ConfirmField {
				hasReq = true
			}
		}
		if !hasReq {
			t.Fatalf("requestedSchema must require %q, got %v", mcp.ConfirmField, schema)
		}
	}

	const declinedMsg = "declined by the person or by the thread's approval policy"

	// 1a. Policy ask + user declines -> elicitation sent, plugin NOT executed.
	send(toolCall(2, "gh_acme__rerun_ci", `{"runId":7}`, `{"threadId":"`+codexThread+`"}`))
	elicit := recv()
	checkConfirmSchema(elicit, "runId: 7")
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": elicit["id"], "result": map[string]any{"action": "decline"}})
	send(string(raw))
	reply := recv()
	res := reply["result"].(map[string]any)
	gotText := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if res["isError"] != true || called != 0 || !strings.Contains(gotText, declinedMsg) {
		t.Fatalf("decline must refuse without calling plugin: res=%v called=%d", res, called)
	}

	// 1b. Policy ask + accept without confirming field (empty {}, missing content, false) -> NOT executed.
	for i, resultPayload := range []map[string]any{
		{"action": "accept", "content": map[string]any{}},
		{"action": "accept"},
		{"action": "accept", "content": map[string]any{mcp.ConfirmField: false}},
	} {
		send(toolCall(10+i, "gh_acme__rerun_ci", `{"runId":7}`, `{"threadId":"`+codexThread+`"}`))
		elicit = recv()
		checkConfirmSchema(elicit, "")
		raw, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": elicit["id"], "result": resultPayload})
		send(string(raw))
		reply = recv()
		res = reply["result"].(map[string]any)
		gotText = res["content"].([]any)[0].(map[string]any)["text"].(string)
		if res["isError"] != true || called != 0 || !strings.Contains(gotText, declinedMsg) {
			t.Fatalf("unconfirmed accept %v must refuse without calling plugin: res=%v called=%d", resultPayload, res, called)
		}
	}

	// 2. Policy ask + accept with allow=true -> plugin executes.
	send(toolCall(3, "gh_acme__rerun_ci", `{"runId":8}`, `{"threadId":"`+codexThread+`"}`))
	elicit = recv()
	checkConfirmSchema(elicit, "runId: 8")
	raw, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": elicit["id"], "result": map[string]any{"action": "accept", "content": map[string]any{mcp.ConfirmField: true}}})
	send(string(raw))
	reply = recv()
	res = reply["result"].(map[string]any)
	if res["isError"] != nil || called != 1 {
		t.Fatalf("confirmed accept must execute plugin: res=%v called=%d", res, called)
	}

	// 3. Live flip to allow -> NO elicitation needed without reconnect!
	mu.Lock()
	policy = plugintools.PolicyAllow
	mu.Unlock()
	send(toolCall(4, "gh_acme__rerun_ci", `{"runId":9}`, `{"threadId":"`+codexThread+`"}`))
	reply = recv()
	if reply["method"] != nil {
		t.Fatalf("allow policy must not elicit: %v", reply)
	}
	res = reply["result"].(map[string]any)
	if res["isError"] != nil || called != 2 {
		t.Fatalf("live allow must execute plugin: res=%v called=%d", res, called)
	}

	// 4. Live flip to off (omitted) -> refused immediately without reconnect!
	mu.Lock()
	listed = false
	mu.Unlock()
	send(toolCall(5, "gh_acme__rerun_ci", `{"runId":10}`, `{"threadId":"`+codexThread+`"}`))
	reply = recv()
	res = reply["result"].(map[string]any)
	if res["isError"] != true || called != 2 {
		t.Fatalf("live off must refuse without calling plugin: res=%v called=%d", res, called)
	}
}

func TestFormatElicitPromptValuesAndTruncation(t *testing.T) {
	tool := plugintools.Tool{Name: "gh_acme__merge_pr", Title: "Merge PR", Danger: true}
	longVal := strings.Repeat("a", 120) + strings.Repeat("b", 120)
	msg := formatElicitPrompt(tool, map[string]any{
		"repo":   "org/app",
		"pr":     42,
		"force":  true,
		"labels": []string{"ready", "v2"},
		"note":   "line1\nline2\r\nline3",
		"blob":   longVal,
		"tail":   "visible",
	})
	if !strings.Contains(msg, "Allow plugin tool Merge PR (gh_acme__merge_pr)? [danger]") {
		t.Fatalf("missing header: %q", msg)
	}
	for _, want := range []string{
		"\nforce: true",
		"\nlabels: [\"ready\",\"v2\"]",
		"\nnote: line1 line2 line3",
		"\npr: 42",
		"\nrepo: org/app",
		"\ntail: visible",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("prompt missing %q:\n%s", want, msg)
		}
	}
	blobIdx := strings.Index(msg, "\nblob: ")
	if blobIdx < 0 {
		t.Fatalf("missing blob line: %s", msg)
	}
	blobLine := msg[blobIdx+len("\nblob: "):]
	if end := strings.IndexByte(blobLine, '\n'); end >= 0 {
		blobLine = blobLine[:end]
	}
	if utf8.RuneCountInString(blobLine) != elicitArgValueMaxRunes || !strings.HasSuffix(blobLine, "…") {
		t.Fatalf("blob value not truncated to %d runes with ellipsis: len=%d val=%q", elicitArgValueMaxRunes, utf8.RuneCountInString(blobLine), blobLine)
	}
	// Multi-byte UTF-8 value truncation stays valid and respects rune ceiling.
	utf8Msg := formatElicitPrompt(tool, map[string]any{"text": strings.Repeat("é", 250)})
	textLine := utf8Msg[strings.Index(utf8Msg, "\ntext: ")+len("\ntext: "):]
	if !utf8.ValidString(textLine) || utf8.RuneCountInString(textLine) != elicitArgValueMaxRunes || !strings.HasSuffix(textLine, "…") {
		t.Fatalf("UTF-8 value truncation broken: valid=%v len=%d", utf8.ValidString(textLine), utf8.RuneCountInString(textLine))
	}
	// Total prompt ceiling across many arguments.
	many := map[string]any{}
	for i := range 20 {
		many[string(rune('a'+i))] = strings.Repeat("x", 180)
	}
	capped := formatElicitPrompt(tool, many)
	if utf8.RuneCountInString(capped) != elicitPromptMaxRunes || !strings.HasSuffix(capped, "…") {
		t.Fatalf("total prompt length = %d runes, want %d with ellipsis", utf8.RuneCountInString(capped), elicitPromptMaxRunes)
	}
}
