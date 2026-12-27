package agy

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/stream"
)

const (
	fakeNewSID     = "11111111-1111-4111-8111-111111111111"
	fakeResumedSID = "22222222-2222-4222-8222-222222222222"
	fakeResetSID   = "33333333-3333-4333-8333-333333333333"
	fakeForkedSID  = "44444444-4444-4444-8444-444444444444"
)

// TestMain lets the test binary play a faithful JSON-RPC 2.0 `agy acp` server
// modeled after the live protocol captures without invoking the real agy binary.
func TestMain(m *testing.M) {
	if os.Getenv("AGY_FAKE_CHILD") == "1" {
		os.Exit(fakeChild())
	}
	if os.Getenv("AGY_FAKE_ACP") == "1" {
		os.Exit(fakeACPServer())
	}
	steerAckWait = 60 * time.Millisecond
	os.Exit(m.Run())
}

func fakeChild() int {
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

func fakeACPServer() int {
	if os.Getenv("FAKE_DIE") == "1" {
		fmt.Fprintln(os.Stderr, "boom: binary failed")
		return 3
	}
	logPath := os.Getenv("FAKE_LOG")
	var logMu sync.Mutex
	logf, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if logf != nil {
		defer logf.Close()
	}
	logLine := func(line string) {
		if logf == nil {
			return
		}
		logMu.Lock()
		fmt.Fprintln(logf, line)
		logMu.Unlock()
	}

	var childrenMu sync.Mutex
	var spawned []*exec.Cmd
	var childPipes []io.WriteCloser
	spawnFakeChild := func(args ...string) (int, error) {
		self, err := os.Executable()
		if err != nil {
			return 0, err
		}
		cmd := exec.Command(self, args...)
		cmd.Env = append(os.Environ(), "AGY_FAKE_CHILD=1")
		stdinPipe, err := cmd.StdinPipe()
		if err != nil {
			return 0, err
		}
		if err := cmd.Start(); err != nil {
			_ = stdinPipe.Close()
			return 0, err
		}
		childrenMu.Lock()
		spawned = append(spawned, cmd)
		childPipes = append(childPipes, stdinPipe)
		childrenMu.Unlock()
		go func() {
			_ = cmd.Wait()
			_ = stdinPipe.Close()
		}()
		return cmd.Process.Pid, nil
	}
	defer func() {
		childrenMu.Lock()
		cmds := slices.Clone(spawned)
		pipes := slices.Clone(childPipes)
		childrenMu.Unlock()
		for _, p := range pipes {
			_ = p.Close()
		}
		for _, c := range cmds {
			if c.Process != nil {
				_ = c.Process.Kill()
			}
		}
	}()
	if os.Getenv("FAKE_SPAWN_MCP") == "1" {
		_, _ = spawnFakeChild("-mcp")
		_, _ = spawnFakeChild("--fake-mcp-srv", "db1")
	}

	var outMu sync.Mutex
	send := func(obj any) {
		b, _ := json.Marshal(obj)
		outMu.Lock()
		fmt.Println(string(b))
		outMu.Unlock()
	}

	availModels := []map[string]any{
		{"modelId": "gemini-4-neon-high", "name": "Gemini 4 Neon (High)"},
		{"modelId": "gemini-4-neon-xhigh", "name": "Gemini 4 Neon (XHigh)"},
		{"modelId": "gemini-4-neon-medium", "name": "Gemini 4 Neon (Medium)"},
		{"modelId": "gemini-4-neon-low", "name": "Gemini 4 Neon (Low)"},
		{"modelId": "gemini-4-carbon-medium", "name": "Gemini 4 Carbon (Medium)"},
		{"modelId": "gemini-4-carbon-high", "name": "Gemini 4 Carbon (High)"},
		{"modelId": "gemini-4-carbon-low", "name": "Gemini 4 Carbon (Low)"},
		{"modelId": "gemini-pro-orchestrator-neon", "name": "Orchestrator (Neon)"},
		{"modelId": "claude-opus-5-5-high", "name": "Claude Opus 5.5 (High)"},
		{"modelId": "claude-sonnet-5-5-low", "name": "Claude Sonnet 5.5 (Low)"},
	}
	availModes := []map[string]any{
		{"id": "default", "name": "Default", "description": "Ask before edits and commands."},
		{"id": "accept-edits", "name": "Accept edits", "description": "Approve file edits without asking."},
		{"id": "auto", "name": "Auto", "description": "Approve edits and safe commands."},
		{"id": "plan", "name": "Plan", "description": "Plan before executing."},
	}
	modelChoices := []map[string]any{
		{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
		{"value": "gemini-4-carbon", "name": "Gemini 4 Carbon"},
		{"value": "gemini-pro-orchestrator-neon", "name": "Orchestrator (Neon)"},
		{"value": "claude-opus-5-5", "name": "Claude Opus 5.5"},
		{"value": "claude-sonnet-5-5", "name": "Claude Sonnet 5.5"},
	}

	var mu sync.Mutex
	curModel := "gemini-4-neon"
	curEffort := "high"
	curMode := "default"
	curSID := fakeNewSID
	newCount := 0
	pendingAskID := ""
	permSeq := 0
	retryErrs := 0
	permWaiters := map[string]chan string{}
	var cancelCh chan struct{}
	type fakeTurn struct {
		sid           string
		ownerID       json.RawMessage
		cancel        chan struct{}
		steeredText   []string
		steeredImages int
	}
	var curTurn *fakeTurn

	buildConfigOptions := func() []map[string]any {
		opts := []map[string]any{
			{
				"id": "model", "name": "Model", "category": "model", "type": "select",
				"currentValue": curModel, "options": modelChoices,
			},
		}
		if curModel != "gemini-pro-orchestrator-neon" {
			thoughtOpts := []map[string]any{
				{"value": "low", "name": "Low"},
				{"value": "medium", "name": "Medium"},
				{"value": "high", "name": "High"},
			}
			if curModel == "gemini-4-neon" {
				thoughtOpts = append(thoughtOpts, map[string]any{"value": "xhigh", "name": "Extra"})
			}
			opts = append(opts, map[string]any{
				"id": "thought_level", "name": "Thinking Level", "category": "thought_level", "type": "select",
				"currentValue": curEffort, "options": thoughtOpts,
			})
		}
		opts = append(opts, map[string]any{
			"id": "mode", "name": "Mode", "category": "mode", "type": "select",
			"currentValue": curMode, "options": availModes,
		})
		return opts
	}

	sessionPayload := func(sid string) map[string]any {
		return map[string]any{
			"sessionId": sid,
			"models": map[string]any{
				"availableModels": availModels,
				"currentModelId":  "gemini-4-neon-high",
			},
			"modes": map[string]any{
				"currentModeId":  curMode,
				"availableModes": availModes,
			},
			"configOptions": buildConfigOptions(),
		}
	}

	update := func(sid string, body map[string]any) {
		send(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params":  map[string]any{"sessionId": sid, "update": body},
		})
	}

	appendTranscript := func(sid string, lines ...string) {
		home := os.Getenv("FAKE_AGY_HOME")
		if home == "" || len(lines) == 0 {
			return
		}
		tp := TranscriptPath(home, sid)
		_ = os.MkdirAll(filepath.Dir(tp), 0o700)
		f, err := os.OpenFile(tp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		_, _ = f.WriteString(strings.Join(lines, "\n") + "\n")
		_ = f.Close()
	}

	askPermission := func(sid string, tc map[string]any) string {
		mu.Lock()
		permSeq++
		rid := fmt.Sprintf("%d", permSeq)
		ch := make(chan string, 1)
		permWaiters[rid] = ch
		mu.Unlock()

		send(map[string]any{
			"jsonrpc": "2.0",
			"id":      rid,
			"method":  "session/request_permission",
			"params": map[string]any{
				"sessionId": sid,
				"toolCall":  tc,
				"options": []map[string]any{
					{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
					{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
				},
			},
		})
		return <-ch
	}

	handlePrompt := func(id json.RawMessage, sid string, blocks []ContentBlock, slowCancel <-chan struct{}) {
		var text string
		for _, b := range blocks {
			if b.Type == "text" {
				text = b.Text
				break
			}
		}

		// If an ask_question was pending, complete it first just like agy acp.
		mu.Lock()
		askID := pendingAskID
		pendingAskID = ""
		mu.Unlock()
		if askID != "" {
			update(sid, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    askID,
				"name":          "ask_question",
				"status":        "in_progress",
			})
			update(sid, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    askID,
				"name":          "ask_question",
				"status":        "completed",
			})
			update(sid, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "ANSWERED: " + text},
			})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
			return
		}

		if action.IsPanelMessage(text) && strings.Contains(text, `from="`+action.PanelModelRetry+`"`) {
			if os.Getenv("FAKE_RETRY_MODE") == "error" {
				mu.Lock()
				retryErrs++
				n := retryErrs
				mu.Unlock()
				if n < 3 {
					appendTranscript(sid,
						`{"type":"USER_INPUT","status":"DONE","content":"retry"}`,
						`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"transport error (InvalidArgument, HTTP 400): Request contains an invalid argument.: INVALID_ARGUMENT (code 400): Request contains an invalid argument.","content":"","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"checklist","Arguments":{"items":[]}}}]}`,
					)
					update(sid, map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "\n⚠ INVALID_ARGUMENT (code 400): Request contains an invalid argument.\n"},
					})
					send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
					return
				}
			}
			appendTranscript(sid,
				`{"type":"USER_INPUT","status":"DONE","content":"retry"}`,
				`{"type":"PLANNER_RESPONSE","status":"DONE","content":"recovered after retry"}`,
			)
			update(sid, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "recovered after retry"},
			})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
			return
		}

		switch text {
		case "ok":
			update(sid, map[string]any{
				"sessionUpdate": "available_commands_update",
				"availableCommands": []map[string]any{
					{"name": "compact", "description": "Compact conversation"},
					{"name": "goal", "description": "Run until goal is finished"},
				},
			})
			update(sid, map[string]any{"sessionUpdate": "session_info_update", "title": "Acknowledge Only"})
			update(sid, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "secret internal thought"}})
			update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "secret assistant prose"}})
			update(sid, map[string]any{"sessionUpdate": "usage_update", "used": 9672, "size": 1048576})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "run_cmd":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_run_1",
				"name":          "run_command",
				"args":          map[string]any{"CommandLine": "ls"},
				"status":        "pending",
				"kind":          "execute",
				"title":         "ls",
			}
			update(sid, tc)
			choice := askPermission(sid, tc)
			status := "completed"
			if choice == "deny" {
				status = "failed"
			}
			update(sid, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "call_run_1",
				"name":          "run_command",
				"status":        status,
			})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "write_diff":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_write_1",
				"name":          "write_file",
				"args":          map[string]any{"Path": "/srv/proj/a.txt", "Content": "hello"},
				"status":        "pending",
				"kind":          "edit",
				"title":         "File a.txt",
				"locations":     []map[string]any{{"path": "/srv/proj/a.txt"}},
				"content":       []map[string]any{{"type": "diff", "path": "/srv/proj/a.txt", "newText": "hello"}},
			}
			update(sid, tc)
			choice := askPermission(sid, tc)
			status := "completed"
			if choice == "deny" {
				status = "failed"
			}
			update(sid, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "call_write_1",
				"name":          "write_file",
				"status":        status,
			})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "panel_mcp_call":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_mcp_1",
				"name":          "call_mcp_tool",
				"args":          map[string]any{"ServerName": "aacpanel", "ToolName": "checklist", "Arguments": map[string]any{}},
				"status":        "pending",
				"kind":          "execute",
				"title":         "MCP Tool checklist",
			}
			choice := askPermission(sid, tc)
			update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_mcp_1", "name": "call_mcp_tool", "status": "completed"})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn", "choice": choice}})

		case "panel_mcp_direct":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_mcp_2",
				"name":          "mcp_aacpanel_session_ready",
				"args":          map[string]any{},
				"status":        "pending",
				"kind":          "other",
				"title":         "Run mcp_aacpanel_session_ready",
			}
			_ = askPermission(sid, tc)
			update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_mcp_2", "name": "mcp_aacpanel_session_ready", "status": "completed"})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "panel_mcp_disallowed":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_mcp_3",
				"name":          "call_mcp_tool",
				"args":          map[string]any{"ServerName": "aacpanel", "ToolName": "session_open", "Arguments": map[string]any{}},
				"status":        "pending",
				"kind":          "execute",
				"title":         "MCP Tool session_open",
			}
			_ = askPermission(sid, tc)
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "other_mcp":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_mcp_4",
				"name":          "call_mcp_tool",
				"args":          map[string]any{"ServerName": "other", "ToolName": "checklist", "Arguments": map[string]any{}},
				"status":        "pending",
				"kind":          "execute",
				"title":         "MCP Tool checklist",
			}
			_ = askPermission(sid, tc)
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "other_mcp_direct":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_mcp_5",
				"name":          "mcp_other_lookup",
				"args":          map[string]any{},
				"status":        "pending",
				"kind":          "other",
				"title":         "Run mcp_other_lookup",
			}
			_ = askPermission(sid, tc)
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "plugin_allow_direct":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_plug_1",
				"name":          "mcp_aacpanel_gh_acme__view_prs",
				"args":          map[string]any{},
				"status":        "pending",
				"kind":          "other",
				"title":         "Run gh_acme__view_prs",
			}
			_ = askPermission(sid, tc)
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "plugin_ask_call":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_plug_2",
				"name":          "call_mcp_tool",
				"args":          map[string]any{"ServerName": "aacpanel", "ToolName": "gh_acme__rerun_ci", "Arguments": map[string]any{}},
				"status":        "pending",
				"kind":          "other",
				"title":         "MCP Tool gh_acme__rerun_ci",
			}
			_ = askPermission(sid, tc)
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "plugin_ask_direct":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_plug_3",
				"name":          "mcp_aacpanel_gh_acme__rerun_ci",
				"args":          map[string]any{},
				"status":        "pending",
				"kind":          "other",
				"title":         "Run gh_acme__rerun_ci",
			}
			_ = askPermission(sid, tc)
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "plugin_unlisted_direct":
			tc := map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_plug_4",
				"name":          "mcp_aacpanel_gh_acme__merge_pr",
				"args":          map[string]any{},
				"status":        "pending",
				"kind":          "other",
				"title":         "Run gh_acme__merge_pr",
			}
			_ = askPermission(sid, tc)
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "ask_one":
			args := map[string]any{
				"questions": []map[string]any{
					{"question": "Pick fruit?", "options": []string{"Apple", "Pear"}, "is_multi_select": false},
				},
			}
			update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_ask_1", "name": "ask_question", "args": args, "status": "in_progress"})
			update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_ask_1", "name": "ask_question", "args": args, "status": "pending"})
			mu.Lock()
			pendingAskID = "call_ask_1"
			mu.Unlock()
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "ask_two":
			args := map[string]any{
				"questions": []map[string]any{
					{"question": "Color?", "options": []string{"Red", "Blue"}, "is_multi_select": false},
					{"question": "Tags?", "options": []string{"X", "Y", "Z"}, "is_multi_select": true},
				},
			}
			update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_ask_2", "name": "ask_question", "args": args, "status": "in_progress"})
			update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_ask_2", "name": "ask_question", "args": args, "status": "pending"})
			mu.Lock()
			pendingAskID = "call_ask_2"
			mu.Unlock()
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "slow", "steer_slow":
			select {
			case <-slowCancel:
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "cancelled"}})
			case <-time.After(10 * time.Second):
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
			}

		case "helper_tool":
			update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "earlier progress"}})
			update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_read_1", "name": "read_file", "status": "in_progress"})
			update(sid, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "call_read_1",
				"name":          "read_file",
				"status":        "completed",
				"content":       []map[string]any{{"type": "text", "text": "file body"}},
			})
			update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "final "}})
			update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "answer"}})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "helper_transcript":
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "model_error_end_turn":
			appendTranscript(sid,
				`{"type":"USER_INPUT","status":"DONE","content":"run task"}`,
				`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","tool_calls":[{"name":"run_command","args":{"CommandLine":"git commit -m \"step done\""}}]}`,
				`{"type":"GENERIC","status":"DONE","content":"Command exited with code 0."}`,
				`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"transport error (InvalidArgument, HTTP 400): Request contains an invalid argument.: INVALID_ARGUMENT (code 400): Request contains an invalid argument.","content":"","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"checklist","Arguments":{"items":[]}}}]}`,
			)
			update(sid, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "\n⚠ INVALID_ARGUMENT (code 400): Request contains an invalid argument.\n"},
			})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "model_error_quota_end_turn":
			appendTranscript(sid,
				`{"type":"USER_INPUT","status":"DONE","content":"run task"}`,
				`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"transport error (ResourceExhausted, HTTP 429): quota exceeded","content":""}`,
			)
			update(sid, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "\n⚠ RESOURCE_EXHAUSTED: quota exceeded\n"},
			})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "helper_slow_msg":
			update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "partial before stop"}})
			update(sid, map[string]any{"sessionUpdate": "session_info_update", "title": "Partial Ready"})
			select {
			case <-slowCancel:
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "cancelled"}})
			case <-time.After(10 * time.Second):
				send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
			}

		case "/compact":
			time.Sleep(25 * time.Millisecond)
			update(sid, map[string]any{"sessionUpdate": "usage_update", "used": 2048, "size": 1048576})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "quota_error":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"error":   map[string]any{"code": -32000, "message": "RESOURCE_EXHAUSTED: quota exceeded (429)"},
			})

		case "unknown_req":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      "99",
				"method":  "vendor/unknown",
				"params":  map[string]any{},
			})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		case "spawn_bg":
			pid, err := spawnFakeChild("--fake-bg")
			if err != nil {
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"error":   map[string]any{"code": -32000, "message": err.Error()},
				})
				return
			}
			if pidFile := os.Getenv("FAKE_BG_PID_FILE"); pidFile != "" {
				_ = os.WriteFile(pidFile, []byte(strconv.Itoa(pid)), 0o600)
			}
			update(sid, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_bg_1",
				"name":          "run_command",
				"args":          map[string]any{"CommandLine": "fake-bg"},
				"status":        "in_progress",
				"kind":          "execute",
			})
			update(sid, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "call_bg_1",
				"name":          "run_command",
				"status":        "completed",
				"kind":          "execute",
			})
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

		default:
			send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}

	r := bufio.NewReaderSize(os.Stdin, 1<<16)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				logLine(trimmed)
				var msg rpcMessage
				if json.Unmarshal([]byte(trimmed), &msg) == nil {
					if msg.Method == "" && len(msg.ID) > 0 {
						// Response to our server request (session/request_permission or vendor/unknown).
						key := idKey(msg.ID)
						mu.Lock()
						ch := permWaiters[key]
						delete(permWaiters, key)
						mu.Unlock()
						if ch != nil {
							var ans struct {
								Outcome struct {
									OptionID string `json:"optionId"`
								} `json:"outcome"`
							}
							_ = json.Unmarshal(msg.Result, &ans)
							ch <- ans.Outcome.OptionID
						}
						continue
					}
					switch msg.Method {
					case "initialize":
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      msg.ID,
							"result": map[string]any{
								"protocolVersion": 1,
								"agentInfo":       map[string]any{"name": "Antigravity ACP Server", "version": "1.5.25"},
							},
						})
					case "session/new":
						if os.Getenv("FAKE_AUTH_FAIL") == "1" {
							send(map[string]any{
								"jsonrpc": "2.0",
								"id":      msg.ID,
								"error":   map[string]any{"code": -32000, "message": "Authentication required"},
							})
							continue
						}
						mu.Lock()
						newCount++
						count := newCount
						if count == 1 {
							curSID = fakeNewSID
							if envSID := os.Getenv("FAKE_NEW_SID"); envSID != "" {
								curSID = envSID
							}
						} else {
							curSID = fakeResetSID
							// Fresh ACP session starts with defaults until the holder reapplies settings.
							curModel, curEffort, curMode = "gemini-4-neon", "high", "default"
						}
						mu.Unlock()
						if count > 1 {
							if marker := os.Getenv("FAKE_AGY_NEW_ENTERED"); marker != "" {
								_ = os.WriteFile(marker, []byte("in-flight"), 0o600)
							}
							if release := os.Getenv("FAKE_AGY_NEW_RELEASE"); release != "" {
								deadline := time.Now().Add(5 * time.Second)
								for time.Now().Before(deadline) {
									if _, err := os.Stat(release); err == nil {
										break
									}
									time.Sleep(5 * time.Millisecond)
								}
							} else if d, err := time.ParseDuration(os.Getenv("FAKE_AGY_NEW_DELAY")); err == nil && d > 0 {
								time.Sleep(d)
							}
							if os.Getenv("FAKE_AGY_FAIL_NEW") == "1" {
								send(map[string]any{
									"jsonrpc": "2.0",
									"id":      msg.ID,
									"error":   map[string]any{"code": -32000, "message": "session/new refused by fake"},
								})
								continue
							}
						}
						mu.Lock()
						payload := sessionPayload(curSID)
						mu.Unlock()
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": payload})
					case "session/resume", "session/load":
						var p struct {
							SessionID string `json:"sessionId"`
						}
						_ = json.Unmarshal(msg.Params, &p)
						mu.Lock()
						curSID = p.SessionID
						// Mirror real agy acp: resume resets model/effort/mode to defaults.
						curModel, curEffort, curMode = "gemini-4-neon", "high", "default"
						payload := sessionPayload(curSID)
						mu.Unlock()
						if msg.Method == "session/load" {
							update(p.SessionID, map[string]any{
								"sessionUpdate": "user_message_chunk",
								"content":       map[string]any{"type": "text", "text": "replayed history"},
							})
						}
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": payload})
					case "session/fork":
						if os.Getenv("FAKE_FORK_FAIL") == "1" {
							send(map[string]any{
								"jsonrpc": "2.0", "id": msg.ID,
								"error": map[string]any{"code": -32000, "message": "session/fork refused by fake"},
							})
							continue
						}
						var p struct {
							SessionID string `json:"sessionId"`
						}
						_ = json.Unmarshal(msg.Params, &p)
						mu.Lock()
						if os.Getenv("FAKE_FORK_SAME") == "1" {
							curSID = p.SessionID
						} else {
							curSID = fakeForkedSID
						}
						curModel, curEffort, curMode = "gemini-4-neon", "high", "default"
						payload := sessionPayload(curSID)
						mu.Unlock()
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": payload})
					case "session/set_config_option":
						var p struct {
							ConfigID string `json:"configId"`
							Value    string `json:"value"`
						}
						_ = json.Unmarshal(msg.Params, &p)
						mu.Lock()
						switch p.ConfigID {
						case "model":
							base, eff := SplitModelID(p.Value)
							if base != "gemini-4-neon" && base != "gemini-4-carbon" && base != "gemini-pro-orchestrator-neon" {
								mu.Unlock()
								send(map[string]any{
									"jsonrpc": "2.0", "id": msg.ID,
									"error": map[string]any{"code": -32602, "message": "Unknown model ID: " + p.Value},
								})
								continue
							}
							curModel = base
							if eff != "" {
								curEffort = eff
							} else if curModel == "gemini-4-carbon" {
								curEffort = "medium"
							} else if curModel == "gemini-pro-orchestrator-neon" {
								curEffort = ""
							}
						case "thought_level":
							curEffort = p.Value
						case "mode":
							curMode = p.Value
						}
						opts := buildConfigOptions()
						sid := curSID
						mode := curMode
						mu.Unlock()
						if p.ConfigID == "mode" {
							update(sid, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": mode})
						}
						update(sid, map[string]any{"sessionUpdate": "config_option_update", "configOptions": opts})
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"configOptions": opts}})
					case "session/prompt":
						var p struct {
							SessionID string         `json:"sessionId"`
							Prompt    []ContentBlock `json:"prompt"`
						}
						_ = json.Unmarshal(msg.Params, &p)
						mu.Lock()
						active := curTurn
						hasPerm := len(permWaiters) > 0
						mu.Unlock()
						if (active != nil && active.sid == p.SessionID) || hasPerm {
							if hasPerm || os.Getenv("FAKE_REFUSE_STEER") == "1" {
								reqID := slices.Clone(msg.ID)
								go func() {
									if d, err := time.ParseDuration(os.Getenv("FAKE_REFUSE_STEER_DELAY")); err == nil && d > 0 {
										time.Sleep(d)
									}
									send(map[string]any{
										"jsonrpc": "2.0",
										"id":      reqID,
										"error": map[string]any{
											"code":    -32603,
											"message": "Can't add this prompt to session " + p.SessionID + ": busy",
										},
									})
								}()
								continue
							}
							mu.Lock()
							active = curTurn
							if active != nil && active.sid == p.SessionID {
								prevID := active.ownerID
								active.ownerID = slices.Clone(msg.ID)
								for _, b := range p.Prompt {
									switch b.Type {
									case "text":
										if b.Text != "" {
											active.steeredText = append(active.steeredText, b.Text)
										}
									case "image":
										active.steeredImages++
									}
								}
								mu.Unlock()
								send(map[string]any{
									"jsonrpc": "2.0",
									"id":      prevID,
									"result":  map[string]any{"stopReason": "end_turn"},
								})
								continue
							}
							mu.Unlock()
						}

						firstText := ""
						if len(p.Prompt) > 0 {
							firstText = p.Prompt[0].Text
						}
						if firstText == "slow" || firstText == "steer_slow" || firstText == "helper_slow_msg" ||
							firstText == "model_error_on_cancel" ||
							firstText == "perm_steer_slow" || firstText == "perm_self_clear_slow" {
							ft := &fakeTurn{
								sid:     p.SessionID,
								ownerID: slices.Clone(msg.ID),
								cancel:  make(chan struct{}),
							}
							mu.Lock()
							curTurn = ft
							cancelCh = ft.cancel
							mu.Unlock()
							go func(turn *fakeTurn, kind string) {
								if kind == "helper_slow_msg" {
									update(turn.sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "partial before stop"}})
									update(turn.sid, map[string]any{"sessionUpdate": "session_info_update", "title": "Partial Ready"})
								} else if kind == "model_error_on_cancel" {
									update(turn.sid, map[string]any{"sessionUpdate": "session_info_update", "title": "Cancel Model Error Ready"})
								}
								permChoice := ""
								switch kind {
								case "perm_steer_slow":
									tc := map[string]any{
										"sessionUpdate": "tool_call",
										"toolCallId":    "call_perm_slow_1",
										"name":          "run_command",
										"args":          map[string]any{"CommandLine": "sleep 10"},
										"status":        "pending",
										"kind":          "execute",
										"title":         "sleep 10",
									}
									update(turn.sid, tc)
									permChoice = askPermission(turn.sid, tc)
									update(turn.sid, map[string]any{
										"sessionUpdate": "tool_call_update",
										"toolCallId":    "call_perm_slow_1",
										"name":          "run_command",
										"status":        "in_progress",
									})
								case "perm_self_clear_slow":
									tc := map[string]any{
										"sessionUpdate": "tool_call",
										"toolCallId":    "call_perm_self_1",
										"name":          "run_command",
										"args":          map[string]any{"CommandLine": "sleep 10"},
										"status":        "pending",
										"kind":          "execute",
										"title":         "sleep 10",
									}
									update(turn.sid, tc)
									mu.Lock()
									permSeq++
									rid := strconv.Itoa(permSeq)
									permCh := make(chan string, 1)
									permWaiters[rid] = permCh
									mu.Unlock()
									send(map[string]any{
										"jsonrpc": "2.0",
										"id":      rid,
										"method":  "session/request_permission",
										"params": map[string]any{
											"sessionId": turn.sid,
											"toolCall":  tc,
											"options": []map[string]any{
												{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
												{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
											},
										},
									})
									clearFile := os.Getenv("FAKE_PERM_CLEAR_FILE")
									clearTick := time.NewTicker(10 * time.Millisecond)
									selfCleared := false
									for !selfCleared {
										select {
										case <-turn.cancel:
											selfCleared = true
										case <-permCh:
											selfCleared = true
										case <-clearTick.C:
											if clearFile != "" {
												if _, err := os.Stat(clearFile); err == nil {
													selfCleared = true
												}
											}
										}
									}
									clearTick.Stop()
									mu.Lock()
									delete(permWaiters, rid)
									mu.Unlock()
									update(turn.sid, map[string]any{
										"sessionUpdate": "tool_call_update",
										"toolCallId":    "call_perm_self_1",
										"name":          "run_command",
										"status":        "completed",
									})
								}
								releaseFile := os.Getenv("FAKE_RELEASE_FILE")
								var tick *time.Ticker
								var tickC <-chan time.Time
								if releaseFile != "" && kind != "helper_slow_msg" && kind != "model_error_on_cancel" {
									tick = time.NewTicker(10 * time.Millisecond)
									tickC = tick.C
									defer tick.Stop()
								}
								cancelled := false
								released := false
								timeout := time.After(10 * time.Second)
								for !cancelled && !released {
									select {
									case <-turn.cancel:
										cancelled = true
									case <-tickC:
										if _, err := os.Stat(releaseFile); err == nil {
											released = true
										}
									case <-timeout:
										released = true
									}
								}
								if kind == "perm_steer_slow" {
									status := "completed"
									if cancelled || permChoice == "deny" {
										status = "failed"
									}
									update(turn.sid, map[string]any{
										"sessionUpdate": "tool_call_update",
										"toolCallId":    "call_perm_slow_1",
										"name":          "run_command",
										"status":        status,
									})
								}
								mu.Lock()
								ownerID := turn.ownerID
								texts := slices.Clone(turn.steeredText)
								imgs := turn.steeredImages
								if curTurn == turn {
									curTurn = nil
									cancelCh = nil
								}
								mu.Unlock()
								if cancelled {
									if kind == "model_error_on_cancel" {
										appendTranscript(turn.sid,
											`{"type":"USER_INPUT","status":"DONE","content":"cancel check"}`,
											`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"transport error (InvalidArgument, HTTP 400): Request contains an invalid argument.","content":""}`,
										)
										update(turn.sid, map[string]any{
											"sessionUpdate": "agent_message_chunk",
											"content":       map[string]any{"type": "text", "text": "\n⚠ INVALID_ARGUMENT (code 400): Request contains an invalid argument.\n"},
										})
										send(map[string]any{"jsonrpc": "2.0", "id": ownerID, "result": map[string]any{"stopReason": "end_turn"}})
										return
									}
									send(map[string]any{"jsonrpc": "2.0", "id": ownerID, "result": map[string]any{"stopReason": "cancelled"}})
									return
								}
								if kind == "steer_slow" {
									reply := fmt.Sprintf("DONE|%s|images=%d", strings.Join(texts, "|"), imgs)
									update(turn.sid, map[string]any{
										"sessionUpdate": "agent_message_chunk",
										"content":       map[string]any{"type": "text", "text": reply},
									})
								} else if kind == "perm_steer_slow" || kind == "perm_self_clear_slow" {
									reply := fmt.Sprintf("PERM_DONE|%s|images=%d", strings.Join(texts, "|"), imgs)
									update(turn.sid, map[string]any{
										"sessionUpdate": "agent_message_chunk",
										"content":       map[string]any{"type": "text", "text": reply},
									})
								}
								send(map[string]any{"jsonrpc": "2.0", "id": ownerID, "result": map[string]any{"stopReason": "end_turn"}})
							}(ft, firstText)
							continue
						}
						go handlePrompt(msg.ID, p.SessionID, p.Prompt, nil)
					case "session/cancel":
						mu.Lock()
						ch := cancelCh
						cancelCh = nil
						mu.Unlock()
						if ch != nil {
							close(ch)
						}
					case "session/close":
						var p struct {
							SessionID string `json:"sessionId"`
						}
						_ = json.Unmarshal(msg.Params, &p)
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
						mu.Lock()
						closingActive := p.SessionID == "" || p.SessionID == curSID
						mu.Unlock()
						if closingActive {
							return 0
						}
					}
				}
			}
		}
		if err != nil {
			return 0
		}
	}
}

type testRig struct {
	sid       string
	rtDir     string
	stateDir  string
	home      string
	dir       string
	logPath   string
	readyPath string
	cancel    context.CancelFunc
	done      chan error
}

func startFakeHolder(t *testing.T, modify func(*Spec), extraEnv ...string) *testRig {
	t.Helper()
	return startFakeHolderIn(t, "", "", modify, extraEnv...)
}

func startFakeHolderIn(t *testing.T, rtDir, stateDir string, modify func(*Spec), extraEnv ...string) *testRig {
	t.Helper()
	if rtDir == "" {
		var err error
		rtDir, err = os.MkdirTemp("/tmp", "agyrt")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rtDir) })
	}
	if stateDir == "" {
		stateDir = t.TempDir()
	}
	t.Setenv("XDG_RUNTIME_DIR", rtDir)
	t.Setenv("XDG_STATE_HOME", stateDir)

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	home := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "acp.log")
	readyPath := filepath.Join(t.TempDir(), "ready.json")

	env := append(os.Environ(), "AGY_FAKE_ACP=1", "FAKE_LOG="+logPath)
	env = append(env, extraEnv...)

	spec := Spec{
		Name:      "demo",
		Dir:       dir,
		Home:      home,
		Contour:   "personal",
		Argv:      []string{self},
		Env:       env,
		ReadyPath: readyPath,
	}
	if modify != nil {
		modify(&spec)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, spec)
		close(done)
	}()

	rig := &testRig{
		rtDir:     rtDir,
		stateDir:  stateDir,
		home:      home,
		dir:       dir,
		logPath:   logPath,
		readyPath: readyPath,
		cancel:    cancel,
		done:      done,
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})

	// Wait for ReadyPath to appear.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(readyPath); err == nil && len(raw) > 0 {
			var r Ready
			if json.Unmarshal(raw, &r) == nil {
				if r.Error != "" {
					t.Fatalf("holder failed to start: %s", r.Error)
				}
				rig.sid = r.SessionID
				return rig
			}
		}
		select {
		case err := <-done:
			t.Fatalf("holder exited before ready: %v", err)
		case <-time.After(15 * time.Millisecond):
		}
	}
	t.Fatal("timed out waiting for agy holder ready file")
	return rig
}

func waitState(t *testing.T, sid string, want func(State) bool) State {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last State
	for time.Now().Before(deadline) {
		rep, err := Do(context.Background(), sid, Request{Op: OpState})
		if err == nil && rep.OK && rep.State != nil {
			last = *rep.State
			if want(last) {
				return last
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("condition not met; last state = %+v", last)
	return last
}

func readFakeLog(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func TestHolderLifecycleUsageCommandsAndGeminiFilter(t *testing.T) {
	rig := startFakeHolder(t, func(s *Spec) {
		s.Model = "gemini-4-neon"
		s.Effort = "low"
		s.Mode = ModeAcceptEdits
		s.Intent = "ok"
	})

	st := waitState(t, rig.sid, func(s State) bool {
		return !s.Busy && s.Context != nil && s.Context.Tokens == 9672 && s.Title == "Acknowledge Only"
	})

	if st.Model != "gemini-4-neon" || st.Effort != "low" || st.Mode != ModeAcceptEdits {
		t.Errorf("initial settings = model:%q effort:%q mode:%q", st.Model, st.Effort, st.Mode)
	}
	if st.Context.Window != 1048576 {
		t.Errorf("context window = %d, want 1048576", st.Context.Window)
	}
	if st.AgentVersion != "1.5.25" {
		t.Errorf("agentVersion = %q, want 1.5.25", st.AgentVersion)
	}
	if len(st.Commands) != 2 || st.Commands[0].Name != "compact" {
		t.Errorf("commands = %+v", st.Commands)
	}
	for _, m := range st.Models {
		if !IsGeminiModel(m.Model) {
			t.Errorf("non-Gemini model %q leaked into State.Models", m.Model)
		}
	}
	for _, opt := range st.ConfigOptions {
		if opt.ID == "model" {
			for _, c := range opt.Options {
				if !IsGeminiModel(c.Value) {
					t.Errorf("non-Gemini choice %q leaked into State.ConfigOptions", c.Value)
				}
			}
		}
	}

	// Verify state file on disk carries agent="agy", valid summary, and zero conversation prose.
	sum, ok := Held(rig.sid, st.PID)
	if !ok || sum.Agent != Agent || sum.AgyHome != rig.home || sum.Transcript != TranscriptPath(rig.home, rig.sid) {
		t.Fatalf("Held = %+v (ok=%v)", sum, ok)
	}
	rawSum, err := os.ReadFile(stream.StatePath(rig.sid))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSum), "secret internal thought") || strings.Contains(string(rawSum), "secret assistant prose") {
		t.Fatalf("state file leaked conversation text: %s", rawSum)
	}

	// Clean close removes socket and state file and sends session/close.
	rep, err := Do(context.Background(), rig.sid, Request{Op: OpClose})
	if err != nil || !rep.OK {
		t.Fatalf("OpClose = %+v, err=%v", rep, err)
	}
	select {
	case err := <-rig.done:
		if err != nil {
			t.Fatalf("holder returned error on clean close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("holder did not exit after OpClose")
	}
	if _, err := os.Stat(stream.SocketPath(rig.sid)); !os.IsNotExist(err) {
		t.Errorf("socket stayed behind after close")
	}
	if _, err := os.Stat(stream.StatePath(rig.sid)); !os.IsNotExist(err) {
		t.Errorf("state file stayed behind after close")
	}
	if !strings.Contains(readFakeLog(t, rig.logPath), `"method":"session/close"`) {
		t.Errorf("session/close was not sent to agy acp")
	}
}

func TestHolderAutoApprovesAllowedPanelToolsOnly(t *testing.T) {
	rig := startFakeHolder(t, func(s *Spec) {
		// Provide Claude-qualified names as toolset.AllowedFor(dir) produces,
		// plus a third-party entry that must be ignored.
		s.AllowedTools = []string{
			"mcp__aacpanel__checklist",
			"mcp__aacpanel__session_ready",
			"mcp__other__checklist",
		}
	})

	// 1. call_mcp_tool (config/mcp_config.json shape) -> auto-approved.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "panel_mcp_call"}); err != nil || !rep.OK {
		t.Fatalf("send panel_mcp_call: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Said })

	// 2. mcp_aacpanel_<tool> (session/new mcpServers shape) -> auto-approved.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "panel_mcp_direct"}); err != nil || !rep.OK {
		t.Fatalf("send panel_mcp_direct: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })

	// Auto-approved panel tools must never write human permit records.
	if raw, err := os.ReadFile(stream.PermitsPath(rig.sid)); err == nil && len(raw) > 0 {
		t.Fatalf("auto-approved panel tools wrote human permits: %s", raw)
	}

	// 3. Disallowed panel tool (session_open) must wait for human approval.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "panel_mcp_disallowed"}); err != nil || !rep.OK {
		t.Fatalf("send panel_mcp_disallowed: %+v %v", rep, err)
	}
	st := waitState(t, rig.sid, func(s State) bool { return len(s.Pending) == 1 })
	if st.Pending[0].ToolUseID != "call_mcp_3" {
		t.Fatalf("unexpected pending tool: %+v", st.Pending[0])
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: st.Pending[0].RequestID, OptionID: "deny"}); err != nil || !rep.OK {
		t.Fatalf("respond deny to session_open: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })

	// 4. Same tool name on a different MCP server must NOT be auto-approved.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "other_mcp"}); err != nil || !rep.OK {
		t.Fatalf("send other_mcp: %+v %v", rep, err)
	}
	st = waitState(t, rig.sid, func(s State) bool { return len(s.Pending) == 1 })
	if st.Pending[0].ToolUseID != "call_mcp_4" {
		t.Fatalf("third-party MCP server call was not held for approval: %+v", st.Pending)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: st.Pending[0].RequestID, OptionID: "allow"}); err != nil || !rep.OK {
		t.Fatalf("respond allow to other_mcp: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })
}

func TestHolderAutoModeApprovesEveryMCPTool(t *testing.T) {
	rig := startFakeHolder(t, func(s *Spec) {
		s.Mode = ModeAuto
		s.AllowedTools = []string{"mcp__aacpanel__checklist"}
	})
	waitState(t, rig.sid, func(s State) bool { return s.Mode == ModeAuto && !s.Busy })

	// In auto a panel tool off the allowlist and another server's tool both go through.
	for _, script := range []string{"panel_mcp_disallowed", "other_mcp", "other_mcp_direct"} {
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: script}); err != nil || !rep.OK {
			t.Fatalf("send %s: %+v %v", script, rep, err)
		}
		st := waitState(t, rig.sid, func(s State) bool { return !s.Busy || len(s.Pending) > 0 })
		if len(st.Pending) > 0 {
			t.Fatalf("%s waits for the person in auto: %+v", script, st.Pending)
		}
	}
	if raw, err := os.ReadFile(stream.PermitsPath(rig.sid)); err == nil && len(raw) > 0 {
		t.Fatalf("auto-approved MCP tools wrote human permits: %s", raw)
	}

	// Out of auto the allowlist rules again.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpControl, Subtype: "set_mode", Fields: map[string]any{"mode": ModeDefault}}); err != nil || !rep.OK {
		t.Fatalf("set mode default: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return s.Mode == ModeDefault })
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "panel_mcp_disallowed"}); err != nil || !rep.OK {
		t.Fatalf("send panel_mcp_disallowed: %+v %v", rep, err)
	}
	st := waitState(t, rig.sid, func(s State) bool { return len(s.Pending) == 1 })
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: st.Pending[0].RequestID, OptionID: "deny"}); err != nil || !rep.OK {
		t.Fatalf("respond deny: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })
}

func TestHolderPermissionsAllowDenyAndPermitsFile(t *testing.T) {
	rig := startFakeHolder(t, nil)

	// Allow run_command.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "run_cmd"}); err != nil || !rep.OK {
		t.Fatalf("send run_cmd: %+v %v", rep, err)
	}
	st := waitState(t, rig.sid, func(s State) bool { return len(s.Pending) == 1 })
	if st.Pending[0].Tool != "run_command" || st.Pending[0].ToolUseID != "call_run_1" {
		t.Fatalf("pending = %+v", st.Pending[0])
	}
	if !slices.Equal(st.Waiting, []string{"run_command"}) || !slices.Equal(st.WaitingUses, []string{"call_run_1"}) {
		t.Errorf("waiting = %v / %v", st.Waiting, st.WaitingUses)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: st.Pending[0].RequestID, OptionID: "allow"}); err != nil || !rep.OK {
		t.Fatalf("respond allow: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Pending) == 0 })

	// Deny write_file (and check diff content + locations are preserved).
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "write_diff"}); err != nil || !rep.OK {
		t.Fatalf("send write_diff: %+v %v", rep, err)
	}
	st = waitState(t, rig.sid, func(s State) bool { return len(s.Pending) == 1 })
	if !strings.Contains(string(st.Pending[0].Content), `"type":"diff"`) || len(st.Pending[0].Locations) != 1 {
		t.Errorf("write_file diff/locations lost: content=%s loc=%+v", st.Pending[0].Content, st.Pending[0].Locations)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: st.Pending[0].RequestID, OptionID: "deny"}); err != nil || !rep.OK {
		t.Fatalf("respond deny: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Pending) == 0 })

	raw, err := os.ReadFile(stream.PermitsPath(rig.sid))
	if err != nil {
		t.Fatalf("permits file missing: %v", err)
	}
	var permits []stream.Permit
	if err := json.Unmarshal(raw, &permits); err != nil {
		t.Fatal(err)
	}
	if len(permits) != 2 || permits[0].Decision != "allow" || permits[0].Use != "call_run_1" ||
		permits[1].Decision != "deny" || permits[1].Use != "call_write_1" {
		t.Fatalf("permits = %+v", permits)
	}
}

// A question of a round with no answer is named skipped in agy's own words
// rather than left as a blank line; a round of nothing else is no answer.
func TestFormatAnswersNamesASkippedQuestion(t *testing.T) {
	ask := &Ask{Questions: []AskQuestion{{ID: "q1", Text: "Color?"}, {ID: "q2", Text: "Size?"}, {ID: "q3", Text: "When?"}}}
	got, err := FormatAnswers(ask, map[string][]string{"q1": {"Red"}, "q3": {"Later"}})
	if want := "1: Red\n2: User Skipped\n3: Later"; err != nil || got != want {
		t.Errorf("the round went as %q, %v; want %q", got, err, want)
	}
	if got, err := FormatAnswers(ask, map[string][]string{"q2": {" "}}); err == nil {
		t.Errorf("a round answered in nothing went as %q", got)
	}
}

func TestHolderAskQuestionAnswerMultiAndDismiss(t *testing.T) {
	rig := startFakeHolder(t, nil)

	// Single question + OpAnswer.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "ask_one"}); err != nil || !rep.OK {
		t.Fatalf("send ask_one: %+v %v", rep, err)
	}
	st := waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Ask != nil })
	if st.Ask.ToolUseID != "call_ask_1" || len(st.Ask.Questions) != 1 || st.Ask.Questions[0].Text != "Pick fruit?" {
		t.Fatalf("ask = %+v", st.Ask)
	}
	if !slices.Equal(st.Waiting, []string{"AskUserQuestion"}) || !slices.Equal(st.WaitingUses, []string{"call_ask_1"}) {
		t.Errorf("ask waiting = %v / %v", st.Waiting, st.WaitingUses)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{
		Op: OpAnswer, ToolUseID: "call_ask_1", Answers: map[string][]string{"q1": {"Apple"}},
	}); err != nil || !rep.OK {
		t.Fatalf("OpAnswer single: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Ask == nil })
	if !strings.Contains(readFakeLog(t, rig.logPath), `"text":"Apple"`) {
		t.Errorf("single answer did not reach agy acp as Apple")
	}

	// Multi-question + numbered formatting.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "ask_two"}); err != nil || !rep.OK {
		t.Fatalf("send ask_two: %+v %v", rep, err)
	}
	st = waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Ask != nil })
	if len(st.Ask.Questions) != 2 || !st.Ask.Questions[1].Multi {
		t.Fatalf("multi ask = %+v", st.Ask)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{
		Op:      OpAnswer,
		Answers: map[string][]string{"q1": {"Red"}, "q2": {"X", "Z"}},
	}); err != nil || !rep.OK {
		t.Fatalf("OpAnswer multi: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Ask == nil })
	if !strings.Contains(readFakeLog(t, rig.logPath), `"text":"1: Red\n2: X, Z"`) {
		t.Errorf("multi answer did not reach agy acp as numbered lines; log:\n%s", readFakeLog(t, rig.logPath))
	}

	// Dismiss sends Dismissed phrase and clears Ask.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "ask_one"}); err != nil || !rep.OK {
		t.Fatalf("send ask_one for dismiss: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Ask != nil })
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpDismiss}); err != nil || !rep.OK {
		t.Fatalf("OpDismiss: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Ask == nil })
	if !strings.Contains(readFakeLog(t, rig.logPath), Dismissed) {
		t.Errorf("dismiss phrase did not reach agy acp")
	}
}

func TestHolderQueueUnqueueCancelAndLetter(t *testing.T) {
	rig := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1")

	// Start a slow turn.
	rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "slow"})
	if err != nil || !rep.OK || rep.Queued {
		t.Fatalf("send slow: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return s.Busy })

	// Queue two user messages and one panel letter while busy.
	q1, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "drop me please"})
	if err != nil || !q1.OK || !q1.Queued {
		t.Fatalf("queue 1: %+v %v", q1, err)
	}
	q2, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "deliver_after_cancel"})
	if err != nil || !q2.OK || !q2.Queued {
		t.Fatalf("queue 2: %+v %v", q2, err)
	}
	if lr, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "panel_letter_body"}); err != nil || !lr.OK {
		t.Fatalf("letter: %+v %v", lr, err)
	}

	// Verify state file has fingerprints only (no message text) and excludes the letter.
	rawSum, err := os.ReadFile(stream.StatePath(rig.sid))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSum), "drop me please") || strings.Contains(string(rawSum), "panel_letter_body") {
		t.Fatalf("state file leaked queued text: %s", rawSum)
	}
	var sum Summary
	if err := json.Unmarshal(rawSum, &sum); err != nil || sum.Queue != 2 || len(sum.Queued) != 2 {
		t.Fatalf("summary queue = %+v (err=%v)", sum, err)
	}
	// The words of the queue are kept beside it, for every screen to draw,
	// and the letter of the panel is not among them.
	outbox := outboxPath(stream.StatePath(rig.sid))
	wantOutbox(t, outbox, "outbox", q1.UUID+" drop me please", q2.UUID+" deliver_after_cancel")
	if info, err := os.Stat(outbox); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("outbox mode = %v (err=%v), want the owner's alone", info, err)
	}

	// Unqueue first message before cancel.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpUnqueue, UUID: q1.UUID}); err != nil || !rep.OK {
		t.Fatalf("unqueue: %+v %v", rep, err)
	}
	wantOutbox(t, outbox, "outbox after unqueue", q2.UUID+" deliver_after_cancel")

	// Cancel slow turn -> queued q2 and panel letter should drain cleanly.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpControl, Subtype: "cancel"}); err != nil || !rep.OK {
		t.Fatalf("cancel: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })

	// Wait briefly for the queued panel letter turn to also finish.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(readFakeLog(t, rig.logPath), "panel_letter_body") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })

	log := readFakeLog(t, rig.logPath)
	if !strings.Contains(log, `"method":"session/cancel"`) {
		t.Errorf("session/cancel not logged")
	}
	if strings.Count(log, "drop me please") != 1 {
		t.Errorf("unqueued message count = %d, want 1 (refused steer attempt only, not re-sent after cancel)", strings.Count(log, "drop me please"))
	}
	if !strings.Contains(log, "deliver_after_cancel") || !strings.Contains(log, "panel_letter_body") {
		t.Errorf("remaining queue or letter did not drain after cancel:\n%s", log)
	}
	if _, err := os.Stat(outbox); !os.IsNotExist(err) {
		t.Errorf("outbox of an empty queue is still there (err=%v)", err)
	}
}

func TestHolderSteerMidTurnWithTextImageAndSingleReport(t *testing.T) {
	releaseFile := filepath.Join(t.TempDir(), "release")
	rig := startFakeHolder(t, nil, "FAKE_RELEASE_FILE="+releaseFile)

	parentSID := "77777777-7777-4777-8777-777777777777"
	if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "demo",
		Agent:        Agent,
	}); err != nil {
		t.Fatal(err)
	}

	r0, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "steer_slow"})
	if err != nil || !r0.OK || r0.Queued || r0.Steered {
		t.Fatalf("initial OpSend = %+v %v, want OK free", r0, err)
	}
	waitState(t, rig.sid, func(s State) bool { return s.Busy })

	// Steer mid-turn with text: delivered right away without queueing.
	r1, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "also reply BANANA"})
	if err != nil || !r1.OK || r1.Queued || !r1.Steered || r1.UUID == "" {
		t.Fatalf("first steer = %+v %v, want OK+Steered", r1, err)
	}
	st := waitState(t, rig.sid, func(s State) bool { return s.Busy })
	if len(st.Queue) != 0 {
		t.Fatalf("steered message remained in queue: %+v", st.Queue)
	}
	if got := readSpooledReports(t); len(got) != 0 {
		t.Fatalf("early prompt yield emitted premature report: %+v", got)
	}

	// Already-delivered steer message cannot be unqueued.
	uq, err := Do(context.Background(), rig.sid, Request{Op: OpUnqueue, UUID: r1.UUID})
	if err != nil || uq.OK || !strings.Contains(uq.Error, "already delivered") {
		t.Fatalf("unqueue after steer = %+v %v, want already delivered refusal", uq, err)
	}

	// Second mid-turn steer carrying an image.
	r2, err := Do(context.Background(), rig.sid, Request{
		Op:     OpSend,
		Text:   "check image",
		Images: []Image{{MIMEType: "image/png", Data: "iVBORw0KGgo="}},
	})
	if err != nil || !r2.OK || r2.Queued || !r2.Steered {
		t.Fatalf("second steer with image = %+v %v, want OK+Steered", r2, err)
	}
	if st, err := Do(context.Background(), rig.sid, Request{Op: OpState}); err != nil || !st.OK || !st.State.Busy || len(st.State.Queue) != 0 {
		t.Fatalf("state after second steer = %+v %v, want Busy with empty queue", st, err)
	}
	if got := readSpooledReports(t); len(got) != 0 {
		t.Fatalf("second steer emitted premature report: %+v", got)
	}

	// Peer letter sent while busy with empty queues steers directly into the running turn.
	lr, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "peer_letter_mid_turn"})
	if err != nil || !lr.OK || lr.Queued || !lr.Steered {
		t.Fatalf("OpLetter = %+v %v, want OK+Steered", lr, err)
	}
	if st, err := Do(context.Background(), rig.sid, Request{Op: OpState}); err != nil || !st.OK || len(st.State.Queue) != 0 {
		t.Fatalf("state after steered letter = %+v %v, want empty human Queue", st, err)
	}
	if !strings.Contains(readFakeLog(t, rig.logPath), "peer_letter_mid_turn") {
		t.Fatalf("peer letter did not steer mid-turn before release:\n%s", readFakeLog(t, rig.logPath))
	}

	// Release the active turn -> single helper report covering initial turn, steers, and steered letter.
	if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(readSpooledReports(t)) >= 1 {
			after := waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
			if after.Busy {
				t.Fatalf("busy stuck true after steered turn: %+v", after)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	after := waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
	if after.Busy {
		t.Fatalf("busy stuck true after steered turn: %+v", after)
	}

	reports := readSpooledReports(t)
	if len(reports) != 1 {
		t.Fatalf("spooled reports = %d (%+v), want 1 combined report", len(reports), reports)
	}
	if reports[0].Status != "completed" ||
		!strings.Contains(reports[0].Text, "also reply BANANA") ||
		!strings.Contains(reports[0].Text, "check image") ||
		!strings.Contains(reports[0].Text, "images=1") ||
		!strings.Contains(reports[0].Text, "peer_letter_mid_turn") {
		t.Fatalf("steered turn report = %+v, want combined text, image count, and steered letter", reports[0])
	}

	log := readFakeLog(t, rig.logPath)
	imgIdx := strings.Index(log, `"type":"image","mimeType":"image/png","data":"iVBORw0KGgo="`)
	letterIdx := strings.Index(log, "peer_letter_mid_turn")
	if imgIdx < 0 || letterIdx < 0 || letterIdx < imgIdx {
		t.Fatalf("expected image steer before mid-turn letter in ACP log:\n%s", log)
	}
}

func TestHolderLetterSteerRefusalAndDrainAfterPending(t *testing.T) {
	t.Run("steer refusal keeps letter in h.letters ahead of second letter", func(t *testing.T) {
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1", "FAKE_RELEASE_FILE="+releaseFile)
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("OpSend = %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy })

		lr1, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "letter_first_refused"})
		if err != nil || !lr1.OK || !lr1.Queued || lr1.Steered {
			t.Fatalf("OpLetter 1 = %+v %v, want Queued=true Steered=false", lr1, err)
		}
		lr2, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "letter_second_queued"})
		if err != nil || !lr2.OK || !lr2.Queued || lr2.Steered {
			t.Fatalf("OpLetter 2 = %+v %v, want Queued=true Steered=false", lr2, err)
		}
		if st, err := Do(context.Background(), rig.sid, Request{Op: OpState}); err != nil || len(st.State.Queue) != 0 {
			t.Fatalf("letters leaked into human Queue: %+v (%v)", st, err)
		}
		if sum, ok := Held(rig.sid, 0); !ok || len(sum.Queued) != 0 {
			t.Fatalf("Summary.Queued exposed letters: %+v (ok=%v)", sum, ok)
		}
		rawPending, err := os.ReadFile(PendingPath(rig.sid))
		if err != nil || !strings.Contains(string(rawPending), "letter_first_refused") || !strings.Contains(string(rawPending), "letter_second_queued") {
			t.Fatalf("PendingPath missing letters: %s (%v)", rawPending, err)
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "letter_second_queued") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		log := readFakeLog(t, rig.logPath)
		i1 := strings.Index(log, "letter_first_refused")
		i2 := strings.Index(log, "letter_second_queued")
		if i1 < 0 || i2 < 0 || i1 >= i2 {
			t.Fatalf("expected letter_first_refused before letter_second_queued:\n%s", log)
		}
	})

	t.Run("drains alone after OpRespond clears permission", func(t *testing.T) {
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_RELEASE_FILE="+releaseFile)
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "run_cmd"}); err != nil || !rep.OK {
			t.Fatalf("send run_cmd: %+v %v", rep, err)
		}
		st := waitState(t, rig.sid, func(s State) bool { return len(s.Pending) == 1 })
		reqID := st.Pending[0].RequestID

		lr, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "letter_after_perm_respond"})
		if err != nil || !lr.OK || !lr.Queued || lr.Steered {
			t.Fatalf("OpLetter while perm pending = %+v %v, want Queued", lr, err)
		}
		if strings.Contains(readFakeLog(t, rig.logPath), "letter_after_perm_respond") {
			t.Fatalf("letter reached ACP while permission pending")
		}
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: reqID, OptionID: "allow"}); err != nil || !rep.OK {
			t.Fatalf("OpRespond: %+v %v", rep, err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "letter_after_perm_respond") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !strings.Contains(readFakeLog(t, rig.logPath), "letter_after_perm_respond") {
			t.Fatalf("letter did not drain via steer after OpRespond cleared permission:\n%s", readFakeLog(t, rig.logPath))
		}
		_ = os.WriteFile(releaseFile, []byte("go"), 0o600)
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })
	})

	t.Run("drains behind human queue when self-clearing permission clears", func(t *testing.T) {
		tmp := t.TempDir()
		clearFile := filepath.Join(tmp, "perm-clear")
		releaseFile := filepath.Join(tmp, "release")
		rig := startFakeHolder(t, nil, "FAKE_PERM_CLEAR_FILE="+clearFile, "FAKE_RELEASE_FILE="+releaseFile)
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "perm_self_clear_slow"}); err != nil || !rep.OK {
			t.Fatalf("OpSend = %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy && len(s.Pending) == 1 })

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "human_queued_first"}); err != nil || !rep.OK || !rep.Queued {
			t.Fatalf("human OpSend = %+v %v, want Queued", rep, err)
		}
		if lr, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "letter_queued_after_human"}); err != nil || !lr.OK || !lr.Queued {
			t.Fatalf("OpLetter = %+v %v, want Queued", lr, err)
		}
		if st, err := Do(context.Background(), rig.sid, Request{Op: OpState}); err != nil || len(st.State.Queue) != 1 || st.State.Queue[0].Text != "human_queued_first" {
			t.Fatalf("Queue = %+v (%v), want human_queued_first only", st.State, err)
		}

		if err := os.WriteFile(clearFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "letter_queued_after_human") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		log := readFakeLog(t, rig.logPath)
		hIdx := strings.Index(log, "human_queued_first")
		lIdx := strings.Index(log, "letter_queued_after_human")
		if hIdx < 0 || lIdx < 0 || hIdx >= lIdx {
			t.Fatalf("expected human_queued_first before letter_queued_after_human:\n%s", log)
		}
		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })
	})
}

func TestHolderSteerRefusalAndPermissionFallbackToQueue(t *testing.T) {
	t.Run("pending permission queues without steering", func(t *testing.T) {
		rig := startFakeHolder(t, nil)
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "run_cmd"}); err != nil || !rep.OK {
			t.Fatalf("send run_cmd: %+v %v", rep, err)
		}
		st := waitState(t, rig.sid, func(s State) bool { return len(s.Pending) == 1 })
		reqID := st.Pending[0].RequestID

		m1, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "drop while perm"})
		if err != nil || !m1.OK || !m1.Queued || m1.Steered {
			t.Fatalf("m1 while pending perm = %+v %v, want Queued", m1, err)
		}
		m2, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "deliver after perm"})
		if err != nil || !m2.OK || !m2.Queued || m2.Steered {
			t.Fatalf("m2 while pending perm = %+v %v, want Queued", m2, err)
		}
		preLog := readFakeLog(t, rig.logPath)
		if strings.Contains(preLog, "drop while perm") || strings.Contains(preLog, "deliver after perm") {
			t.Fatalf("message reached ACP while permission pending:\n%s", preLog)
		}

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpUnqueue, UUID: m1.UUID}); err != nil || !rep.OK {
			t.Fatalf("unqueue m1: %+v %v", rep, err)
		}
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: reqID, OptionID: "allow"}); err != nil || !rep.OK {
			t.Fatalf("approve permission: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 && len(s.Pending) == 0 })

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "deliver after perm") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		log := readFakeLog(t, rig.logPath)
		if !strings.Contains(log, "deliver after perm") || strings.Contains(log, "drop while perm") {
			t.Fatalf("unexpected post-permission log:\n%s", log)
		}
	})

	t.Run("immediate refusal falls back to queue with image", func(t *testing.T) {
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1", "FAKE_RELEASE_FILE="+releaseFile)

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "steer_slow"}); err != nil || !rep.OK {
			t.Fatalf("send steer_slow: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy })

		q1, err := Do(context.Background(), rig.sid, Request{
			Op:     OpSend,
			Text:   "refused steer with image",
			Images: []Image{{MIMEType: "image/png", Data: "iVBORw0KGgo="}},
		})
		if err != nil || !q1.OK || !q1.Queued || q1.Steered {
			t.Fatalf("refused steer = %+v %v, want OK+Queued", q1, err)
		}
		q2, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "drop after refusal"})
		if err != nil || !q2.OK || !q2.Queued || q2.Steered {
			t.Fatalf("queued behind refusal = %+v %v, want OK+Queued", q2, err)
		}
		st := waitState(t, rig.sid, func(s State) bool { return s.Busy && len(s.Queue) == 2 })
		if st.Queue[0].UUID != q1.UUID || st.Queue[1].UUID != q2.UUID {
			t.Fatalf("queue order = %+v", st.Queue)
		}
		outbox := outboxPath(stream.StatePath(rig.sid))
		if got := outboxWords(t, outbox, func(got []string) bool { return len(got) == 2 }); len(got) != 2 || got[0] != q1.UUID+" refused steer with image" {
			t.Fatalf("outbox = %+v", got)
		}
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpUnqueue, UUID: q2.UUID}); err != nil || !rep.OK {
			t.Fatalf("unqueue q2: %+v %v", rep, err)
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			log := readFakeLog(t, rig.logPath)
			if strings.Count(log, "refused steer with image") >= 2 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		log := readFakeLog(t, rig.logPath)
		if strings.Count(log, "refused steer with image") != 2 || strings.Count(log, `"type":"image","mimeType":"image/png","data":"iVBORw0KGgo="`) != 2 {
			t.Fatalf("refused steer with image did not retry after turn:\n%s", log)
		}
		if strings.Contains(log, "drop after refusal") {
			t.Fatalf("unqueued second message was sent:\n%s", log)
		}
	})

	t.Run("delayed refusal past steerAckWait recovers into queue", func(t *testing.T) {
		wasAckWait := steerAckWait
		steerAckWait = 20 * time.Millisecond
		t.Cleanup(func() { steerAckWait = wasAckWait })

		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1", "FAKE_REFUSE_STEER_DELAY=60ms", "FAKE_RELEASE_FILE="+releaseFile)

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "steer_slow"}); err != nil || !rep.OK {
			t.Fatalf("send steer_slow: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy })

		rep, err := Do(context.Background(), rig.sid, Request{
			Op:     OpSend,
			Text:   "delayed refusal fallback",
			Images: []Image{{MIMEType: "image/png", Data: "iVBORw0KGgo="}},
		})
		if err != nil || !rep.OK || rep.Queued || !rep.Steered {
			t.Fatalf("delayed steer initial reply = %+v %v, want OK+Steered after steerAckWait", rep, err)
		}

		// Once the delayed RPC refusal arrives, the holder must recover the message into Queue.
		st := waitState(t, rig.sid, func(s State) bool { return len(s.Queue) == 1 })
		if !st.Busy || st.Queue[0].UUID != rep.UUID || st.Queue[0].Text != "delayed refusal fallback" {
			t.Fatalf("state after delayed refusal = %+v", st)
		}
		outbox := outboxPath(stream.StatePath(rig.sid))
		wantOutbox(t, outbox, "outbox after delayed refusal", rep.UUID+" delayed refusal fallback")

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Count(readFakeLog(t, rig.logPath), "delayed refusal fallback") >= 2 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if cnt := strings.Count(readFakeLog(t, rig.logPath), "delayed refusal fallback"); cnt != 2 {
			t.Fatalf("delayed refusal fallback prompt count = %d, want 2", cnt)
		}
	})

	t.Run("turn boundary refusal retries on next turn and spools prior report", func(t *testing.T) {
		wasAckWait := steerAckWait
		steerAckWait = 120 * time.Millisecond
		t.Cleanup(func() { steerAckWait = wasAckWait })
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1", "FAKE_REFUSE_STEER_DELAY=60ms", "FAKE_RELEASE_FILE="+releaseFile)

		const parentSID = "66666666-6666-4666-8666-666666666666"
		if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
			SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
			Session:      "demo",
			Agent:        Agent,
		}); err != nil {
			t.Fatal(err)
		}

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "steer_slow"}); err != nil || !rep.OK {
			t.Fatalf("send steer_slow: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy })

		sendCh := make(chan Reply, 1)
		sendErr := make(chan error, 1)
		go func() {
			rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "boundary fallback"})
			sendCh <- rep
			sendErr <- err
		}()

		// Wait until the steer request is on agy's stdin, then finish steer_slow
		// before the delayed -32603 refusal returns.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "boundary fallback") {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}

		rep := <-sendCh
		if err := <-sendErr; err != nil || !rep.OK {
			t.Fatalf("boundary OpSend = %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })

		deadline = time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if len(readSpooledReports(t)) >= 2 && strings.Count(readFakeLog(t, rig.logPath), "boundary fallback") >= 2 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		reports := readSpooledReports(t)
		if len(reports) != 2 || reports[0].Status != "completed" || !strings.Contains(reports[0].Text, "DONE||images=0") || reports[1].Status != "completed" {
			t.Fatalf("boundary refusal reports = %+v", reports)
		}
		if cnt := strings.Count(readFakeLog(t, rig.logPath), "boundary fallback"); cnt != 2 {
			t.Fatalf("boundary fallback prompt count = %d, want 2", cnt)
		}
	})
}

func TestHolderSteerCancelMidTurn(t *testing.T) {
	releaseFile := filepath.Join(t.TempDir(), "release")
	rig := startFakeHolder(t, nil, "FAKE_RELEASE_FILE="+releaseFile)

	const parentSID = "55555555-5555-4555-8555-555555555555"
	if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "demo",
		Agent:        Agent,
	}); err != nil {
		t.Fatal(err)
	}

	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "steer_slow"}); err != nil || !rep.OK {
		t.Fatalf("send steer_slow: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return s.Busy })

	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "steered before cancel"}); err != nil || !rep.OK || !rep.Steered {
		t.Fatalf("steer = %+v %v, want OK+Steered", rep, err)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpControl, Subtype: "cancel"}); err != nil || !rep.OK {
		t.Fatalf("cancel = %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })

	reports := readSpooledReports(t)
	if len(reports) != 1 || reports[0].Status != "interrupted" {
		t.Fatalf("cancelled steered turn reports = %+v, want 1 interrupted report", reports)
	}
}

func TestHolderQueueDrainsViaSteerAfterPermissionClears(t *testing.T) {
	t.Run("respond approves permission and drains two queued messages in order", func(t *testing.T) {
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_RELEASE_FILE="+releaseFile)

		const parentSID = "44444444-4444-4444-8444-444444444441"
		if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
			SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
			Session:      "demo",
			Agent:        Agent,
		}); err != nil {
			t.Fatal(err)
		}

		r0, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "perm_steer_slow"})
		if err != nil || !r0.OK || r0.Queued || r0.Steered {
			t.Fatalf("initial OpSend = %+v %v", r0, err)
		}
		st := waitState(t, rig.sid, func(s State) bool { return s.Busy && len(s.Pending) == 1 })
		reqID := st.Pending[0].RequestID

		m1, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "first_steered_after_perm"})
		if err != nil || !m1.OK || !m1.Queued || m1.Steered {
			t.Fatalf("m1 while pending perm = %+v %v, want Queued", m1, err)
		}
		m2, err := Do(context.Background(), rig.sid, Request{
			Op:     OpSend,
			Text:   "second_steered_after_perm",
			Images: []Image{{MIMEType: "image/png", Data: "iVBORw0KGgo="}},
		})
		if err != nil || !m2.OK || !m2.Queued || m2.Steered {
			t.Fatalf("m2 while pending perm = %+v %v, want Queued", m2, err)
		}
		st = waitState(t, rig.sid, func(s State) bool { return len(s.Queue) == 2 })
		if st.Queue[0].UUID != m1.UUID || st.Queue[1].UUID != m2.UUID {
			t.Fatalf("queue order while pending = %+v", st.Queue)
		}
		outbox := outboxPath(stream.StatePath(rig.sid))
		wantOutbox(t, outbox, "outbox while pending", m1.UUID+" first_steered_after_perm", m2.UUID+" second_steered_after_perm")

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: reqID, OptionID: "allow"}); err != nil || !rep.OK {
			t.Fatalf("respond allow: %+v %v", rep, err)
		}

		// Both queued messages must steer into the still-running turn before FAKE_RELEASE_FILE exists.
		deadline := time.Now().Add(2 * time.Second)
		drained := false
		for time.Now().Before(deadline) {
			rep, err := Do(context.Background(), rig.sid, Request{Op: OpState})
			if err == nil && rep.OK && rep.State != nil &&
				rep.State.Busy && len(rep.State.Pending) == 0 && len(rep.State.Queue) == 0 &&
				strings.Contains(readFakeLog(t, rig.logPath), "second_steered_after_perm") {
				drained = true
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !drained {
			rep, _ := Do(context.Background(), rig.sid, Request{Op: OpState})
			t.Fatalf("queued messages did not drain mid-turn after respond (state=%+v, log=%s)", rep.State, readFakeLog(t, rig.logPath))
		}
		// The queue file follows the queue when the holder saves its summary,
		// after the state the request above reads has already emptied.
		gone := time.Now().Add(2 * time.Second)
		_, err = os.Stat(outbox)
		for !os.IsNotExist(err) && time.Now().Before(gone) {
			time.Sleep(15 * time.Millisecond)
			_, err = os.Stat(outbox)
		}
		if !os.IsNotExist(err) {
			t.Fatalf("outbox remained after permission drain (err=%v)", err)
		}
		if got := readSpooledReports(t); len(got) != 0 {
			t.Fatalf("mid-turn drain emitted premature report: %+v", got)
		}
		for _, id := range []string{m1.UUID, m2.UUID} {
			uq, err := Do(context.Background(), rig.sid, Request{Op: OpUnqueue, UUID: id})
			if err != nil || uq.OK || !strings.Contains(uq.Error, "already delivered") {
				t.Fatalf("unqueue %s after drain = %+v %v, want already delivered refusal", id, uq, err)
			}
		}

		m3, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "third_direct_steer"})
		if err != nil || !m3.OK || m3.Queued || !m3.Steered {
			t.Fatalf("third direct steer after drain = %+v %v, want OK+Steered", m3, err)
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })

		deadline = time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if len(readSpooledReports(t)) >= 1 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		reports := readSpooledReports(t)
		if len(reports) != 1 || reports[0].Status != "completed" ||
			reports[0].Text != "PERM_DONE|first_steered_after_perm|second_steered_after_perm|third_direct_steer|images=1" {
			t.Fatalf("spooled reports = %+v, want single combined report", reports)
		}
		log := readFakeLog(t, rig.logPath)
		i1 := strings.Index(log, "first_steered_after_perm")
		i2 := strings.Index(log, "second_steered_after_perm")
		i3 := strings.Index(log, "third_direct_steer")
		if i1 < 0 || i2 < i1 || i3 < i2 {
			t.Fatalf("steered prompt order wrong in ACP log (%d, %d, %d):\n%s", i1, i2, i3, log)
		}
	})

	t.Run("turn clears permission on its own and drains queue", func(t *testing.T) {
		tmp := t.TempDir()
		clearFile := filepath.Join(tmp, "perm-clear")
		releaseFile := filepath.Join(tmp, "release")
		rig := startFakeHolder(t, nil, "FAKE_PERM_CLEAR_FILE="+clearFile, "FAKE_RELEASE_FILE="+releaseFile)

		const parentSID = "44444444-4444-4444-8444-444444444442"
		if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
			SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
			Session:      "demo",
			Agent:        Agent,
		}); err != nil {
			t.Fatal(err)
		}

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "perm_self_clear_slow"}); err != nil || !rep.OK {
			t.Fatalf("initial OpSend = %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy && len(s.Pending) == 1 })

		m1, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "self_clear_first"})
		if err != nil || !m1.OK || !m1.Queued {
			t.Fatalf("m1 = %+v %v, want Queued", m1, err)
		}
		m2, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "self_clear_second"})
		if err != nil || !m2.OK || !m2.Queued {
			t.Fatalf("m2 = %+v %v, want Queued", m2, err)
		}

		if err := os.WriteFile(clearFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		drained := false
		for time.Now().Before(deadline) {
			rep, err := Do(context.Background(), rig.sid, Request{Op: OpState})
			if err == nil && rep.OK && rep.State != nil &&
				rep.State.Busy && len(rep.State.Pending) == 0 && len(rep.State.Queue) == 0 &&
				strings.Contains(readFakeLog(t, rig.logPath), "self_clear_second") {
				drained = true
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !drained {
			rep, _ := Do(context.Background(), rig.sid, Request{Op: OpState})
			t.Fatalf("queue did not drain when turn cleared permission on its own (state=%+v)", rep.State)
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })

		deadline = time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if len(readSpooledReports(t)) >= 1 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		reports := readSpooledReports(t)
		if len(reports) != 1 || reports[0].Status != "completed" ||
			reports[0].Text != "PERM_DONE|self_clear_first|self_clear_second|images=0" {
			t.Fatalf("spooled reports = %+v, want single combined report", reports)
		}
	})

	t.Run("refused drain restores message to head of queue", func(t *testing.T) {
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1", "FAKE_RELEASE_FILE="+releaseFile)

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "perm_steer_slow"}); err != nil || !rep.OK {
			t.Fatalf("initial OpSend = %+v %v", rep, err)
		}
		st := waitState(t, rig.sid, func(s State) bool { return s.Busy && len(s.Pending) == 1 })
		reqID := st.Pending[0].RequestID

		m1, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "head_order_first"})
		if err != nil || !m1.OK || !m1.Queued {
			t.Fatalf("m1 = %+v %v, want Queued", m1, err)
		}
		m2, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "head_order_second"})
		if err != nil || !m2.OK || !m2.Queued {
			t.Fatalf("m2 = %+v %v, want Queued", m2, err)
		}

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: reqID, OptionID: "allow"}); err != nil || !rep.OK {
			t.Fatalf("respond allow: %+v %v", rep, err)
		}

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "head_order_first") {
				rep, err := Do(context.Background(), rig.sid, Request{Op: OpState})
				if err == nil && rep.OK && rep.State != nil && len(rep.State.Pending) == 0 && len(rep.State.Queue) == 2 {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}

		// Sending m3 serializes on sendMu, ensuring the refused drain has completely settled.
		m3, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "head_order_third"})
		if err != nil || !m3.OK || !m3.Queued {
			t.Fatalf("m3 = %+v %v, want Queued", m3, err)
		}
		st = waitState(t, rig.sid, func(s State) bool { return len(s.Queue) == 3 })
		if st.Queue[0].UUID != m1.UUID || st.Queue[1].UUID != m2.UUID || st.Queue[2].UUID != m3.UUID {
			t.Fatalf("queue order after refused drain = %+v, want [%s %s %s]", st.Queue, m1.UUID, m2.UUID, m3.UUID)
		}
		outbox := outboxPath(stream.StatePath(rig.sid))
		wantOutbox(t, outbox, "outbox after refused drain", m1.UUID+" head_order_first", m2.UUID+" head_order_second", m3.UUID+" head_order_third")
		if strings.Contains(readFakeLog(t, rig.logPath), "head_order_second") {
			t.Fatalf("second queued message was attempted after first drain steer was refused")
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "head_order_third") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })

		log := readFakeLog(t, rig.logPath)
		i1 := strings.LastIndex(log, "head_order_first")
		i2 := strings.Index(log, "head_order_second")
		i3 := strings.Index(log, "head_order_third")
		if i1 < 0 || i2 < i1 || i3 < i2 {
			t.Fatalf("post-turn drain order wrong (%d, %d, %d):\n%s", i1, i2, i3, log)
		}
	})
}

func TestHolderSteerWaitsForNewTurnInitialPromptBeforeWriting(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	client := NewClient(inW, outR, nil, nil)

	runCtx, runCancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		runCancel()
		_ = client.Close()
		_ = outW.Close()
		_ = outR.Close()
		_ = inR.Close()
	})

	sent1 := make(chan struct{})
	sent2 := make(chan struct{})
	p1 := &activePrompt{seq: 1, uuid: "11111111-1111-4111-8111-111111111111", done: make(chan struct{}), outcome: make(chan bool, 1)}
	p2 := &activePrompt{seq: 2, uuid: "22222222-2222-4222-8222-222222222222", done: make(chan struct{}), outcome: make(chan bool, 1)}

	var seenMu sync.Mutex
	var seen []string
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		r := bufio.NewReaderSize(inR, 1<<16)
		var prevID json.RawMessage
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				var msg rpcMessage
				if json.Unmarshal(line, &msg) == nil && msg.Method == "session/prompt" {
					var p struct {
						Prompt []ContentBlock `json:"prompt"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					text := ""
					if len(p.Prompt) > 0 {
						text = p.Prompt[0].Text
					}
					seenMu.Lock()
					seen = append(seen, text)
					seenMu.Unlock()
					if len(prevID) > 0 {
						yielded, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": prevID, "result": map[string]any{"stopReason": "end_turn"}})
						_, _ = outW.Write(append(yielded, '\n'))
						final, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
						_, _ = outW.Write(append(final, '\n'))
						prevID = nil
					} else {
						prevID = slices.Clone(msg.ID)
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()

	h := &Holder{
		client:        client,
		runCtx:        runCtx,
		runCancel:     runCancel,
		runningPrompt: true,
		turnSent:      sent1,
		activePrompts: map[uint64]*activePrompt{1: p1},
		latestPrompt:  p1,
		answeredPerms: map[string]bool{},
		state: State{
			Summary: Summary{Summary: stream.Summary{SessionID: fakeNewSID}},
		},
	}

	waitCalls := 0
	turn2Done := make(chan struct{})
	h.beforeTurnSentWait = func() {
		waitCalls++
		switch waitCalls {
		case 1:
			// Simulate Turn 1 finishing and pumpLocked opening Turn 2 before send retries.
			h.mu.Lock()
			delete(h.activePrompts, 1)
			close(p1.done)
			h.activePrompts[2] = p2
			h.latestPrompt = p2
			h.turnSent = sent2
			h.mu.Unlock()
			close(sent1)
		case 2:
			seenMu.Lock()
			written := slices.Clone(seen)
			seenMu.Unlock()
			if len(written) != 0 {
				t.Errorf("steer reached stdin before turn 2 initial prompt: %v", written)
			}
			wait2, err := h.client.StartCall("session/prompt", map[string]any{
				"sessionId": fakeNewSID,
				"prompt":    []ContentBlock{{Type: "text", Text: "turn2_initial"}},
			})
			close(sent2)
			if err != nil {
				close(turn2Done)
				t.Errorf("turn 2 initial StartCall: %v", err)
				return
			}
			go func() {
				defer close(turn2Done)
				var res PromptResult
				err := wait2(runCtx, &res)
				h.finishPrompt(p2, res, err, false)
			}()
		}
	}

	_, queued, steered, err := h.send("steer_after_turn2", nil, "")
	if waitCalls != 2 {
		t.Fatalf("turnSent wait calls = %d, want 2", waitCalls)
	}
	if err != nil || queued || !steered {
		t.Fatalf("send = (queued=%v, steered=%v, err=%v), want steered", queued, steered, err)
	}
	select {
	case <-turn2Done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for turn 2 completion")
	}
	_ = inW.Close()
	<-serverDone

	seenMu.Lock()
	got := slices.Clone(seen)
	seenMu.Unlock()
	if !slices.Equal(got, []string{"turn2_initial", "steer_after_turn2"}) {
		t.Fatalf("prompt order on ACP stdin = %v, want [turn2_initial steer_after_turn2]", got)
	}
}

// outboxWords reads the queue file as "id words" lines, in its order.
// outboxWords reads the queue file once settled accepts it. The holder
// rewrites the file when it saves its summary, after the state a request reads
// has already changed, so a single read can see the file a step behind or not
// yet written.
func outboxWords(t *testing.T, path string, settled func([]string) bool) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got, err := readOutbox(path)
		if err == nil && settled(got) {
			return got
		}
		if time.Now().After(deadline) {
			if err != nil {
				t.Fatalf("outbox: %v", err)
			}
			return got
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// wantOutbox fails the test unless the queue file comes to hold want.
func wantOutbox(t *testing.T, path, what string, want ...string) {
	t.Helper()
	if got := outboxWords(t, path, func(got []string) bool { return slices.Equal(got, want) }); !slices.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

func readOutbox(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var box struct {
		Queue []outboxRow `json:"queue"`
	}
	if err := json.Unmarshal(raw, &box); err != nil {
		return nil, fmt.Errorf("outbox %s: %w", raw, err)
	}
	out := []string{}
	for _, row := range box.Queue {
		out = append(out, row.ID+" "+row.Text)
	}
	return out, nil
}

func TestHolderLiveConfigModelEffortModeAndOrchestrator(t *testing.T) {
	rig := startFakeHolder(t, nil)

	// Non-Gemini model must be rejected before calling agy acp.
	rep, err := Do(context.Background(), rig.sid, Request{
		Op: OpControl, Subtype: "set_model", Fields: map[string]any{"model": "claude-opus-5-5"},
	})
	if err != nil || rep.OK || !strings.Contains(rep.Error, "Gemini") {
		t.Fatalf("claude model was not refused: %+v %v", rep, err)
	}

	// Switch to Orchestrator -> thought_level disappears, Effort clears to "".
	rep, err = Do(context.Background(), rig.sid, Request{
		Op: OpControl, Subtype: "set_model", Fields: map[string]any{"model": "gemini-pro-orchestrator-neon"},
	})
	if err != nil || !rep.OK {
		t.Fatalf("set orchestrator: %+v %v", rep, err)
	}
	st := waitState(t, rig.sid, func(s State) bool { return s.Model == "gemini-pro-orchestrator-neon" })
	if st.Effort != "" {
		t.Errorf("orchestrator kept stale effort %q", st.Effort)
	}
	// Setting effort on Orchestrator must fail cleanly.
	rep, err = Do(context.Background(), rig.sid, Request{
		Op: OpControl, Subtype: "set_effort", Fields: map[string]any{"effort": "low"},
	})
	if err != nil || rep.OK {
		t.Fatalf("set_effort on orchestrator should fail: %+v %v", rep, err)
	}

	// Switch to Carbon + low effort + plan mode.
	for _, call := range []Request{
		{Op: OpControl, Subtype: "set_model", Fields: map[string]any{"model": "gemini-4-carbon"}},
		{Op: OpControl, Subtype: "set_effort", Fields: map[string]any{"effort": "low"}},
		{Op: OpControl, Subtype: "set_mode", Fields: map[string]any{"mode": ModePlan}},
	} {
		if r, e := Do(context.Background(), rig.sid, call); e != nil || !r.OK {
			t.Fatalf("control %+v failed: %+v %v", call, r, e)
		}
	}
	st = waitState(t, rig.sid, func(s State) bool {
		return s.Model == "gemini-4-carbon" && s.Effort == "low" && s.Mode == ModePlan
	})
	if st.Model != "gemini-4-carbon" || st.Effort != "low" || st.Mode != ModePlan {
		t.Fatalf("live settings = %+v", st)
	}
}

func TestHolderResumeAndLoadReapplySettings(t *testing.T) {
	// session/resume resets model/effort/mode to defaults; holder must reapply them.
	rig := startFakeHolder(t, func(s *Spec) {
		s.Resumed = true
		s.SessionID = fakeResumedSID
		s.Model = "gemini-4-carbon"
		s.Effort = "low"
		s.Mode = ModeAuto
	})
	if rig.sid != fakeResumedSID {
		t.Fatalf("resumed sid = %q, want %q", rig.sid, fakeResumedSID)
	}
	st := waitState(t, rig.sid, func(s State) bool { return s.Model == "gemini-4-carbon" })
	if st.Effort != "low" || st.Mode != ModeAuto || !st.Said {
		t.Errorf("resumed state did not restore settings: model=%q effort=%q mode=%q said=%v",
			st.Model, st.Effort, st.Mode, st.Said)
	}
	log := readFakeLog(t, rig.logPath)
	if !strings.Contains(log, `"method":"session/resume"`) {
		t.Errorf("session/resume was not called:\n%s", log)
	}

	// Close first holder before starting session/load on the same conversation id.
	_, _ = Do(context.Background(), rig.sid, Request{Op: OpClose})
	<-rig.done

	rigLoad := startFakeHolder(t, func(s *Spec) {
		s.Resumed = true
		s.Load = true
		s.SessionID = fakeResumedSID
		s.Mode = ModeAcceptEdits
	})
	stLoad := waitState(t, rigLoad.sid, func(s State) bool { return s.Mode == ModeAcceptEdits })
	if stLoad.Mode != ModeAcceptEdits {
		t.Errorf("loaded mode = %q, want %q", stLoad.Mode, ModeAcceptEdits)
	}
	if !strings.Contains(readFakeLog(t, rigLoad.logPath), `"method":"session/load"`) {
		t.Errorf("session/load was not called")
	}
}

func TestHolderCompactImageQuotaAndAuthFailure(t *testing.T) {
	rig := startFakeHolder(t, nil)

	// /compact sets Compacting while running and clears it on end_turn.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "/compact"}); err != nil || !rep.OK {
		t.Fatalf("send /compact: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return s.Compacting != nil })
	st := waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Compacting == nil })
	if st.Context == nil || st.Context.Tokens != 2048 {
		t.Errorf("context after compact = %+v", st.Context)
	}

	// Image attachment travels as an ACP image block.
	if rep, err := Do(context.Background(), rig.sid, Request{
		Op:     OpSend,
		Text:   "inspect",
		Images: []Image{{MIMEType: "image/png", Data: "iVBORw0KGgo="}},
	}); err != nil || !rep.OK {
		t.Fatalf("send image: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })
	if !strings.Contains(readFakeLog(t, rig.logPath), `"type":"image","mimeType":"image/png","data":"iVBORw0KGgo="`) {
		t.Errorf("image block did not reach agy acp:\n%s", readFakeLog(t, rig.logPath))
	}

	// Quota error sets LimitHit; a subsequent good turn clears it.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "quota_error"}); err != nil || !rep.OK {
		t.Fatalf("send quota_error: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.LimitHit != nil })
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "ok"}); err != nil || !rep.OK {
		t.Fatalf("send ok after quota: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.LimitHit == nil })

	// Auth failure on session/new writes Ready.Error and leaves no stale files.
	self, _ := os.Executable()
	readyPath := filepath.Join(t.TempDir(), "ready-fail.json")
	err := Run(context.Background(), Spec{
		Name:      "unauth",
		Dir:       t.TempDir(),
		Home:      t.TempDir(),
		Argv:      []string{self},
		Env:       append(os.Environ(), "AGY_FAKE_ACP=1", "FAKE_AUTH_FAIL=1"),
		ReadyPath: readyPath,
	})
	if err == nil || !strings.Contains(err.Error(), "Authentication required") {
		t.Fatalf("expected auth error, got %v", err)
	}
	rawReady, rerr := os.ReadFile(readyPath)
	if rerr != nil || !strings.Contains(string(rawReady), "Authentication required") {
		t.Fatalf("ready file did not capture auth error: %q (err=%v)", rawReady, rerr)
	}
}

func TestHolderSurvivesPanicAndRefusesUnknownServerRequest(t *testing.T) {
	rig := startFakeHolder(t, nil)

	// Unknown server request gets -32601 reply without hanging the session.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "unknown_req"}); err != nil || !rep.OK {
		t.Fatalf("send unknown_req: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(readFakeLog(t, rig.logPath), `-32601`) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(readFakeLog(t, rig.logPath), `-32601`) {
		t.Errorf("unknown server request was not answered with -32601")
	}

	// A panic inside a socket request must return an error without crashing the holder.
	was := faultInRequest
	faultInRequest = func(req Request) {
		if req.Op == OpUnqueue {
			panic("injected request fault")
		}
	}
	t.Cleanup(func() { faultInRequest = was })

	rep, err := Do(context.Background(), rig.sid, Request{Op: OpUnqueue, UUID: fakeNewSID})
	if err != nil || rep.OK || !strings.Contains(rep.Error, "session goes on") {
		t.Fatalf("panic recovery reply = %+v, err=%v", rep, err)
	}
	// Holder must still serve subsequent requests cleanly.
	if st, err := Do(context.Background(), rig.sid, Request{Op: OpState}); err != nil || !st.OK {
		t.Fatalf("holder died after recovered panic: %+v %v", st, err)
	}
}

func TestHolderRenameParentLookupAndCloseAfterTurn(t *testing.T) {
	rig := startFakeHolder(t, nil)

	// List, ByName, and ByConversation find the live holder.
	if got := ByName("demo"); len(got) != 1 || got[0].SessionID != rig.sid {
		t.Fatalf("ByName(demo) = %+v", got)
	}
	if sum, ok := ByConversation(rig.sid); !ok || sum.Name != "demo" {
		t.Fatalf("ByConversation = %+v, %v", sum, ok)
	}

	// Rename updates state file and lookup immediately; empty name is refused.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRename, Name: "   "}); err != nil || rep.OK {
		t.Fatalf("empty rename = %+v, err=%v", rep, err)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRename, Name: "renamed-agy"}); err != nil || !rep.OK {
		t.Fatalf("rename = %+v, err=%v", rep, err)
	}
	if got := ByName("demo"); len(got) != 0 {
		t.Fatalf("old name still listed: %+v", got)
	}
	if got := ByName("renamed-agy"); len(got) != 1 || got[0].SessionID != rig.sid {
		t.Fatalf("new name not listed: %+v", got)
	}

	// Parent sets and clears summary.Parent on disk.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpParent, Parent: "lead"}); err != nil || !rep.OK {
		t.Fatalf("set parent = %+v, err=%v", rep, err)
	}
	if sum, ok := ByConversation(rig.sid); !ok || sum.Parent != "lead" {
		t.Fatalf("parent after set = %+v, %v", sum, ok)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpParent, Parent: ""}); err != nil || !rep.OK {
		t.Fatalf("clear parent = %+v, err=%v", rep, err)
	}
	if sum, ok := ByConversation(rig.sid); !ok || sum.Parent != "" {
		t.Fatalf("parent after clear = %+v, %v", sum, ok)
	}

	// Close with AfterTurn waits until the running turn completes, refuses further input, then shuts down.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
		t.Fatalf("send slow = %+v, err=%v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return s.Busy })

	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpClose, AfterTurn: true}); err != nil || !rep.OK {
		t.Fatalf("close after turn = %+v, err=%v", rep, err)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "too late"}); err != nil || rep.OK {
		t.Fatalf("send after close-after-turn = %+v, err=%v", rep, err)
	}
	select {
	case err := <-rig.done:
		t.Fatalf("holder closed before slow turn finished (err=%v)", err)
	case <-time.After(100 * time.Millisecond):
	}
	// Cancel the slow turn so it returns cleanly and triggers the deferred close.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpControl, Subtype: "cancel"}); err != nil || !rep.OK {
		t.Fatalf("cancel slow = %+v, err=%v", rep, err)
	}
	select {
	case err := <-rig.done:
		if err != nil {
			t.Fatalf("holder returned error on deferred close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("holder did not close after turn ended")
	}
}

func readSpooledReports(t *testing.T) []TurnReport {
	t.Helper()
	entries, err := os.ReadDir(ReportsDir())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	var out []TurnReport
	for _, name := range names {
		path := filepath.Join(ReportsDir(), name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("report spool %s has mode %o, want 0600", name, info.Mode().Perm())
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var r TurnReport
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestHolderSpoolsHelperTurnReportsWithoutLeakingText(t *testing.T) {
	rig := startFakeHolder(t, nil)

	// Unowned sessions spool no turn reports.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "ok"}); err != nil || !rep.OK {
		t.Fatalf("send ok: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Said })
	if got := readSpooledReports(t); len(got) != 0 {
		t.Fatalf("unowned session spooled reports: %+v", got)
	}

	// Register an opening parent so subsequent turns emit helper reports.
	parentSID := "99999999-9999-4999-8999-999999999999"
	if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "demo",
		Agent:        Agent,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Pre-tool progress chunk is discarded; only post-tool final chunks are reported,
	// and conversation prose never leaks into the holder's Summary state file.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "helper_tool"}); err != nil || !rep.OK {
		t.Fatalf("send helper_tool: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })
	got := readSpooledReports(t)
	if len(got) != 1 || got[0].Status != "completed" || got[0].Text != "final answer" ||
		got[0].Owner.Conversation != parentSID || got[0].Name != "demo" {
		t.Fatalf("helper_tool report = %+v", got)
	}
	rawSum, err := os.ReadFile(stream.StatePath(rig.sid))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSum), "final answer") || strings.Contains(string(rawSum), "earlier progress") {
		t.Fatalf("state file leaked helper report text: %s", rawSum)
	}

	// 2. When no agent_message_chunk arrives, fall back to the latest PLANNER_RESPONSE in transcript_full.jsonl.
	tp := TranscriptPath(rig.home, rig.sid)
	if err := os.MkdirAll(filepath.Dir(tp), 0o700); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join([]string{
		`{"type":"USER_INPUT","content":"first"}`,
		`{"type":"PLANNER_RESPONSE","content":"old reply"}`,
		`{"type":"USER_INPUT","content":"second"}`,
		`{"type":"PLANNER_RESPONSE","content":"from transcript"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(tp, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "helper_transcript"}); err != nil || !rep.OK {
		t.Fatalf("send helper_transcript: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })
	got = readSpooledReports(t)
	if len(got) != 2 || got[1].Status != "completed" || got[1].Text != "from transcript" {
		t.Fatalf("transcript fallback report = %+v", got)
	}

	// 3. Failed turn reports status="failed" with the JSON-RPC error and does not
	// repeat the previous turn's transcript text.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "quota_error"}); err != nil || !rep.OK {
		t.Fatalf("send quota_error: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.LimitHit != nil })
	got = readSpooledReports(t)
	if len(got) != 3 || got[2].Status != "failed" || !strings.Contains(got[2].Error, "RESOURCE_EXHAUSTED") || got[2].Text != "" {
		t.Fatalf("failed turn report = %+v", got)
	}

	// 4. A blocking ask_question suppresses a premature end_turn report until answered.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "ask_one"}); err != nil || !rep.OK {
		t.Fatalf("send ask_one: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Ask != nil })
	if got = readSpooledReports(t); len(got) != 3 {
		t.Fatalf("blocking ask_question emitted a premature turn report: %+v", got)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpAnswer, ToolUseID: "call_ask_1", Answers: map[string][]string{"q1": {"Apple"}}}); err != nil || !rep.OK {
		t.Fatalf("answer ask_one: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Ask == nil })
	got = readSpooledReports(t)
	if len(got) != 4 || got[3].Status != "completed" || !strings.Contains(got[3].Text, "ANSWERED:") {
		t.Fatalf("post-answer turn report = %+v", got)
	}

	// 5. Closing mid-turn flushes an interrupted report before the holder exits.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "helper_slow_msg"}); err != nil || !rep.OK {
		t.Fatalf("send helper_slow_msg: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return s.Busy && s.Title == "Partial Ready" })
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpClose}); err != nil || !rep.OK {
		t.Fatalf("close mid-turn: %+v %v", rep, err)
	}
	select {
	case err := <-rig.done:
		if err != nil {
			t.Fatalf("holder returned error on close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("holder did not exit after close")
	}
	got = readSpooledReports(t)
	if len(got) != 5 || got[4].Status != "interrupted" || got[4].Text != "partial before stop" {
		t.Fatalf("interrupted turn report = %+v", got)
	}
}

func TestHolderResetSwitchesSessionInSameProcess(t *testing.T) {
	rig := startFakeHolder(t, func(s *Spec) {
		s.Parent = "lead"
		s.Model = "gemini-4-carbon"
		s.Effort = "low"
		s.Mode = ModeAuto
	}, "FAKE_REFUSE_STEER=1")
	oldSID := rig.sid
	before := waitState(t, oldSID, func(s State) bool { return s.SessionID == oldSID })
	if before.Model != "gemini-4-carbon" || before.Effort != "low" || before.Mode != ModeAuto || before.Parent != "lead" {
		t.Fatalf("initial state = %+v", before.Summary)
	}
	const parentSID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	if err := stream.KeepOpened(oldSID, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "demo",
		SessionID:    oldSID,
		Agent:        Agent,
		Profile:      "personal",
	}); err != nil {
		t.Fatal(err)
	}

	// Start a slow turn and queue a follow-up message: non-forced reset must refuse,
	// forced reset must cancel the active turn, switch to fakeResetSID, deliver the
	// opening intent FIRST, and carry the queued follow-up onto the new session.
	if rep, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
		t.Fatalf("send slow: %+v %v", rep, err)
	}
	waitState(t, oldSID, func(s State) bool { return s.Busy })
	if rep, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "queued follow-up"}); err != nil || !rep.OK || !rep.Queued {
		t.Fatalf("queue follow-up: %+v %v", rep, err)
	}
	if rep, err := Do(context.Background(), oldSID, Request{Op: OpReset, Text: "Continue from handoff"}); err != nil || rep.OK {
		t.Fatalf("non-forced reset while busy should fail: %+v %v", rep, err)
	}

	rep, err := Do(context.Background(), oldSID, Request{Op: OpReset, Text: "Continue from handoff", Force: true})
	if err != nil || !rep.OK || rep.SessionID != fakeResetSID {
		t.Fatalf("forced reset = %+v, err=%v, want OK with %s", rep, err, fakeResetSID)
	}

	// Old socket and state file are gone; new socket answers for the exact same agy PID.
	if _, err := os.Stat(stream.SocketPath(oldSID)); !os.IsNotExist(err) {
		t.Errorf("old socket stayed after reset: %v", err)
	}
	if _, err := os.Stat(stream.StatePath(oldSID)); !os.IsNotExist(err) {
		t.Errorf("old state file stayed after reset: %v", err)
	}
	after := waitState(t, fakeResetSID, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
	if after.SessionID != fakeResetSID || after.SwitchedFrom != oldSID || after.PID != before.PID || after.Holder != before.Holder ||
		after.Name != "demo" || after.Parent != "lead" {
		t.Errorf("state after reset = %+v, want sid=%s switchedFrom=%s pid=%d holder=%d name=demo parent=lead",
			after.Summary, fakeResetSID, oldSID, before.PID, before.Holder)
	}
	if after.Model != "gemini-4-carbon" || after.Effort != "low" || after.Mode != ModeAuto {
		t.Errorf("settings after reset = (%s, %s, %s), want (gemini-4-carbon, low, auto)", after.Model, after.Effort, after.Mode)
	}
	if after.Ask != nil || len(after.Pending) != 0 {
		t.Errorf("stale conversation state survived reset: ask=%+v pending=%+v", after.Ask, after.Pending)
	}
	if got := stream.OpenedOf(fakeResetSID); got.Conversation != parentSID || got.SessionID != fakeResetSID {
		t.Errorf("opening record not migrated to %s: %+v", fakeResetSID, got)
	}
	if _, err := os.Stat(stream.OpenedPath(oldSID)); !os.IsNotExist(err) {
		t.Errorf("old opening record stayed after reset: %v", err)
	}

	// Verify ACP JSON-RPC log: session/close on oldSID, intent prompt first on fakeResetSID,
	// then carried queued follow-up on fakeResetSID (never on oldSID).
	logBytes, err := os.ReadFile(rig.logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logBytes)
	if !strings.Contains(logText, `"method":"session/close"`) || !strings.Contains(logText, oldSID) {
		t.Errorf("ACP log missing session/close for old session:\n%s", logText)
	}
	intentIdx := strings.Index(logText, "Continue from handoff")
	queuedIdx := strings.LastIndex(logText, "queued follow-up")
	if intentIdx < 0 || queuedIdx < 0 || queuedIdx < intentIdx {
		t.Errorf("expected intent before carried queued follow-up in ACP log:\n%s", logText)
	}

	// Follow-up prompt works on the new socket, and holder shuts down cleanly on OpClose.
	if rep, err := Do(context.Background(), fakeResetSID, Request{Op: OpSend, Text: "follow up"}); err != nil || !rep.OK {
		t.Fatalf("follow-up send on new socket: %+v %v", rep, err)
	}
	waitState(t, fakeResetSID, func(s State) bool { return !s.Busy })
	if rep, err := Do(context.Background(), fakeResetSID, Request{Op: OpClose}); err != nil || !rep.OK {
		t.Fatalf("close on new socket: %+v %v", rep, err)
	}
	select {
	case err := <-rig.done:
		if err != nil {
			t.Fatalf("holder returned error on close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("holder did not exit after close on new socket")
	}
}

func TestHolderResetHoldsInputAndLettersDuringNewSessionAndDeliversIntentFirst(t *testing.T) {
	if got, min := agyRequestWait(Request{Op: OpReset}), controlWait+13*time.Second; got <= min {
		t.Fatalf("agyRequestWait(OpReset) = %s, must exceed forced cancel + controlWait + close (%s)", got, min)
	}
	marker := filepath.Join(t.TempDir(), "new-entered")
	release := filepath.Join(t.TempDir(), "new-release")
	t.Setenv("FAKE_AGY_NEW_ENTERED", marker)
	t.Setenv("FAKE_AGY_NEW_RELEASE", release)

	rig := startFakeHolder(t, nil)
	oldSID := rig.sid
	waitState(t, oldSID, func(s State) bool { return s.SessionID == oldSID && !s.Busy })

	resetDone := make(chan Reply, 1)
	resetErr := make(chan error, 1)
	go func() {
		rep, err := Do(context.Background(), oldSID, Request{Op: OpReset, Text: "OPENING_INTENT"})
		resetDone <- rep
		resetErr <- err
	}()

	// Wait until session/new is actively in flight (h.resetting == true).
	waitDeadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatal("session/new did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Send both a user message and a child report letter while resetting: both
	// must be held without starting a turn on oldSID, then delivered after intent on fakeResetSID.
	sendRep, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "MID_RESET_USER"})
	if err != nil || !sendRep.OK || !sendRep.Queued {
		t.Fatalf("mid-reset OpSend = %+v %v, want OK+Queued", sendRep, err)
	}
	letterRep, err := Do(context.Background(), oldSID, Request{Op: OpLetter, Text: "MID_RESET_LETTER"})
	if err != nil || !letterRep.OK {
		t.Fatalf("mid-reset OpLetter = %+v %v, want OK", letterRep, err)
	}
	if err := os.WriteFile(release, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}

	rep := <-resetDone
	if err := <-resetErr; err != nil || !rep.OK || rep.SessionID != fakeResetSID {
		t.Fatalf("OpReset = %+v %v, want OK with %s", rep, err, fakeResetSID)
	}

	// Wait until all three turns (intent, queued user message, held letter) finish on fakeResetSID.
	waitDeadline = time.Now().Add(5 * time.Second)
	var prompts []struct {
		sid  string
		text string
	}
	for {
		raw, _ := os.ReadFile(rig.logPath)
		prompts = nil
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var m struct {
				Method string `json:"method"`
				Params struct {
					SessionID string `json:"sessionId"`
					Prompt    []struct {
						Text string `json:"text"`
					} `json:"prompt"`
				} `json:"params"`
			}
			if json.Unmarshal([]byte(line), &m) == nil && m.Method == "session/prompt" && len(m.Params.Prompt) > 0 {
				prompts = append(prompts, struct {
					sid  string
					text string
				}{sid: m.Params.SessionID, text: m.Params.Prompt[0].Text})
			}
		}
		if len(prompts) == 3 {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatalf("expected 3 prompts on %s, got %+v\nlog:\n%s", fakeResetSID, prompts, raw)
		}
		time.Sleep(20 * time.Millisecond)
	}

	wantOrder := []string{"OPENING_INTENT", "MID_RESET_USER", "MID_RESET_LETTER"}
	for i, want := range wantOrder {
		if prompts[i].sid != fakeResetSID || prompts[i].text != want {
			t.Errorf("prompt[%d] = (%s, %q), want (%s, %q)", i, prompts[i].sid, prompts[i].text, fakeResetSID, want)
		}
	}
	_, _ = Do(context.Background(), fakeResetSID, Request{Op: OpClose})
	<-rig.done
}

func TestHolderResetRefusesConcurrentResetAndRespectsQuotaHitOnPump(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failNew bool
	}{
		{"aborted reset keeps quota hit", true},
		{"empty-intent reset keeps quota hit", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "new-entered")
			release := filepath.Join(t.TempDir(), "new-release")
			t.Setenv("FAKE_AGY_NEW_ENTERED", marker)
			t.Setenv("FAKE_AGY_NEW_RELEASE", release)
			if tc.failNew {
				t.Setenv("FAKE_AGY_FAIL_NEW", "1")
			}

			rig := startFakeHolder(t, nil)
			oldSID := rig.sid
			waitState(t, oldSID, func(s State) bool { return s.SessionID == oldSID && !s.Busy })

			// Hit quota on the previous turn so LimitHit != nil.
			if rep, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "quota_error"}); err != nil || !rep.OK {
				t.Fatalf("send quota_error: %+v %v", rep, err)
			}
			waitState(t, oldSID, func(s State) bool { return !s.Busy && s.LimitHit != nil })

			resetDone := make(chan Reply, 1)
			go func() {
				rep, _ := Do(context.Background(), oldSID, Request{Op: OpReset})
				resetDone <- rep
			}()

			waitDeadline := time.Now().Add(3 * time.Second)
			for {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				if time.Now().After(waitDeadline) {
					t.Fatal("session/new did not start")
				}
				time.Sleep(10 * time.Millisecond)
			}

			// While resetting, a concurrent OpReset is refused immediately and user input queues.
			stacked, err := Do(context.Background(), oldSID, Request{Op: OpReset})
			if err != nil || stacked.OK || !strings.Contains(stacked.Error, "a reset is still pending") {
				t.Fatalf("concurrent OpReset = (%+v, %v), want refusal with 'a reset is still pending'", stacked, err)
			}
			sendRep, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "HELD_UNDER_QUOTA"})
			if err != nil || !sendRep.OK || !sendRep.Queued {
				t.Fatalf("mid-reset OpSend = (%+v, %v), want OK+Queued", sendRep, err)
			}
			if err := os.WriteFile(release, []byte("go"), 0o600); err != nil {
				t.Fatal(err)
			}

			rep := <-resetDone
			activeSID := fakeResetSID
			if tc.failNew {
				if rep.OK {
					t.Fatalf("expected failed reset when session/new fails, got %+v", rep)
				}
				activeSID = oldSID
			} else if !rep.OK || rep.SessionID != fakeResetSID {
				t.Fatalf("OpReset = %+v, want OK with %s", rep, fakeResetSID)
			}

			// Because the previous turn hit quota, pumpLocked must NOT auto-send HELD_UNDER_QUOTA.
			time.Sleep(40 * time.Millisecond)
			st, err := Do(context.Background(), activeSID, Request{Op: OpState})
			if err != nil || !st.OK || st.State == nil {
				t.Fatalf("OpState(%s) = (%+v, %v)", activeSID, st, err)
			}
			if len(st.State.Queue) != 1 || st.State.Queue[0].Text != "HELD_UNDER_QUOTA" {
				t.Errorf("queued message was pumped despite quota hit: queue=%+v", st.State.Queue)
			}
			raw, _ := os.ReadFile(rig.logPath)
			if strings.Contains(string(raw), "HELD_UNDER_QUOTA") {
				t.Errorf("HELD_UNDER_QUOTA was sent to ACP despite quota hit:\n%s", raw)
			}
			_, _ = Do(context.Background(), activeSID, Request{Op: OpClose})
			<-rig.done
		})
	}
}

func TestHolderWritesOwnerBeforeInitialIntentTurnReport(t *testing.T) {
	const parentSID = "88888888-8888-4888-8888-888888888888"
	rig := startFakeHolder(t, func(s *Spec) {
		s.Intent = "helper_tool"
		s.Owner = &stream.SessionOwner{Name: "lead", Conversation: parentSID}
	})
	waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Said })

	rec := stream.OpenedOf(rig.sid)
	if rec.Conversation != parentSID || rec.SessionID != rig.sid || rec.Agent != Agent || rec.Session != "demo" {
		t.Fatalf("opening record not written before first turn: %+v", rec)
	}
	reports := readSpooledReports(t)
	if len(reports) != 1 || reports[0].Status != "completed" || reports[0].Text != "final answer" ||
		reports[0].Owner.Conversation != parentSID {
		t.Fatalf("initial intent turn report = %+v", reports)
	}
}

func TestHolderForkSessionRebindsCWDAndRecordsSwitchedFrom(t *testing.T) {
	newDir := t.TempDir()
	rig := startFakeHolder(t, func(s *Spec) {
		s.Dir = newDir
		s.SessionID = fakeResumedSID
		s.Resumed = true
		s.Fork = true
		s.SwitchedFrom = fakeResumedSID
		s.Model = "gemini-4-carbon"
		s.Effort = "low"
		s.Mode = ModeAuto
		s.Intent = "continue work in worktree"
	})
	if rig.sid != fakeForkedSID {
		t.Fatalf("forked sid = %q, want %q", rig.sid, fakeForkedSID)
	}
	st := waitState(t, rig.sid, func(s State) bool { return !s.Busy && s.Said })
	if st.CWD != newDir || st.SwitchedFrom != fakeResumedSID || st.SwitchedAt == nil || st.SwitchedAt.IsZero() {
		t.Fatalf("forked state = %+v, want cwd=%s switchedFrom=%s with switchedAt", st, newDir, fakeResumedSID)
	}
	if st.Model != "gemini-4-carbon" || st.Effort != "low" || st.Mode != ModeAuto {
		t.Fatalf("reapplied config = (%q, %q, %q), want (gemini-4-carbon, low, auto)", st.Model, st.Effort, st.Mode)
	}
	sum, ok := ByConversation(rig.sid)
	if !ok || sum.SwitchedFrom != fakeResumedSID || sum.SwitchedAt == nil || sum.CWD != newDir {
		t.Fatalf("saved summary = (%+v, %v), want switchedFrom=%s cwd=%s", sum, ok, fakeResumedSID, newDir)
	}
	raw, _ := os.ReadFile(rig.logPath)
	logText := string(raw)
	if !strings.Contains(logText, `"method":"session/fork"`) || !strings.Contains(logText, fakeResumedSID) || !strings.Contains(logText, newDir) {
		t.Fatalf("ACP log did not call session/fork with source sid and new cwd:\n%s", logText)
	}
	if !strings.Contains(logText, "continue work in worktree") {
		t.Fatalf("ACP log did not send continuation intent:\n%s", logText)
	}
}

func TestHolderForkRejectsBadSpecAndSameSourceID(t *testing.T) {
	base := Spec{Name: "demo", Dir: t.TempDir(), Home: t.TempDir(), Argv: []string{"/bin/true"}}
	for name, spec := range map[string]Spec{
		"fork without resume": func() Spec { s := base; s.Fork = true; return s }(),
		"fork with load": func() Spec {
			s := base
			s.Resumed = true
			s.SessionID = fakeResumedSID
			s.Fork = true
			s.Load = true
			return s
		}(),
		"bad switchedFrom": func() Spec { s := base; s.SwitchedFrom = "not-a-uuid"; return s }(),
		"bad pendingFrom":  func() Spec { s := base; s.PendingFrom = "not-a-uuid"; return s }(),
	} {
		if err := checkSpec(spec); err == nil {
			t.Errorf("%s: expected checkSpec error", name)
		}
	}

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(t.TempDir(), "ready.json")
	spec := Spec{
		Name:      "demo",
		Dir:       t.TempDir(),
		Home:      t.TempDir(),
		SessionID: fakeResumedSID,
		Resumed:   true,
		Fork:      true,
		Argv:      []string{self, "-test.run=^$"},
		Env:       append(os.Environ(), "AGY_FAKE_ACP=1", "FAKE_FORK_SAME=1"),
		ReadyPath: readyPath,
	}
	if err := Run(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "source conversation id") {
		t.Fatalf("Run with same fork sid = %v, want source conversation id error", err)
	}
}

type loggedPrompt struct {
	sid    string
	text   string
	images []string
}

func loggedPrompts(logPath string) []loggedPrompt {
	raw, err := os.ReadFile(logPath)
	if err != nil {
		return nil
	}
	var out []loggedPrompt
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var m struct {
			Method string `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
				Prompt    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
					Data string `json:"data"`
				} `json:"prompt"`
			} `json:"params"`
		}
		if json.Unmarshal([]byte(line), &m) != nil || m.Method != "session/prompt" {
			continue
		}
		var lp loggedPrompt
		lp.sid = m.Params.SessionID
		for _, b := range m.Params.Prompt {
			if b.Type == "text" && lp.text == "" {
				lp.text = b.Text
			}
			if b.Type == "image" && b.Data != "" {
				lp.images = append(lp.images, b.Data)
			}
		}
		out = append(out, lp)
	}
	return out
}

func waitLoggedPrompts(t *testing.T, logPath string, n int) []loggedPrompt {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := loggedPrompts(logPath)
		if len(got) >= n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected at least %d prompts in %s, got %+v\nlog:\n%s", n, logPath, got, readFakeLog(t, logPath))
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestHolderPendingSurvivesRestartRebootAndDoesNotDuplicate(t *testing.T) {
	t.Run("queued user message with image unqueue and letters survive restart and reboot once", func(t *testing.T) {
		rig1 := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1")
		sid := rig1.sid

		if rep, err := Do(context.Background(), sid, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK || rep.Queued {
			t.Fatalf("send slow: %+v %v", rep, err)
		}
		waitState(t, sid, func(s State) bool { return s.Busy })

		q1, err := Do(context.Background(), sid, Request{Op: OpSend, Text: "drop before restart"})
		if err != nil || !q1.OK || !q1.Queued {
			t.Fatalf("q1: %+v %v", q1, err)
		}
		q2, err := Do(context.Background(), sid, Request{
			Op:     OpSend,
			Text:   "queued_after_restart",
			Images: []Image{{MIMEType: "image/png", Data: "iVBORw0KGgo="}},
		})
		if err != nil || !q2.OK || !q2.Queued {
			t.Fatalf("q2: %+v %v", q2, err)
		}
		if lr, err := Do(context.Background(), sid, Request{Op: OpLetter, Text: "letter_first"}); err != nil || !lr.OK {
			t.Fatalf("letter 1: %+v %v", lr, err)
		}
		if lr, err := Do(context.Background(), sid, Request{Op: OpLetter, Text: "letter_second"}); err != nil || !lr.OK {
			t.Fatalf("letter 2: %+v %v", lr, err)
		}

		// Summary and agy-outbox never leak peer letters; pending file is private (0600 inside 0700).
		rawSum, err := os.ReadFile(stream.StatePath(sid))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"drop before restart", "queued_after_restart", "letter_first", "letter_second"} {
			if strings.Contains(string(rawSum), secret) {
				t.Fatalf("state file leaked %q: %s", secret, rawSum)
			}
		}
		outbox := outboxPath(stream.StatePath(sid))
		wantOutbox(t, outbox, "outbox", q1.UUID+" drop before restart", q2.UUID+" queued_after_restart")
		pendingFile := PendingPath(sid)
		dirInfo, err := os.Stat(filepath.Dir(pendingFile))
		if err != nil || dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("pending dir mode = %v (err=%v), want 0700", dirInfo, err)
		}
		fileInfo, err := os.Stat(pendingFile)
		if err != nil || fileInfo.Mode().Perm() != 0o600 {
			t.Fatalf("pending file mode = %v (err=%v), want 0600", fileInfo, err)
		}

		// Unqueue q1 and verify removal from both outbox and pending file.
		if rep, err := Do(context.Background(), sid, Request{Op: OpUnqueue, UUID: q1.UUID}); err != nil || !rep.OK {
			t.Fatalf("unqueue q1: %+v %v", rep, err)
		}
		wantOutbox(t, outbox, "outbox after unqueue", q2.UUID+" queued_after_restart")
		rawPending, err := os.ReadFile(pendingFile)
		if err != nil || strings.Contains(string(rawPending), "drop before restart") {
			t.Fatalf("pending file after unqueue = %q (err=%v)", rawPending, err)
		}

		// Close holder 1 without DropPending (restart / reboot path).
		if rep, err := Do(context.Background(), sid, Request{Op: OpClose}); err != nil || !rep.OK {
			t.Fatalf("close holder 1: %+v %v", rep, err)
		}
		if err := <-rig1.done; err != nil {
			t.Fatalf("holder 1 exited with err: %v", err)
		}
		if _, err := os.Stat(pendingFile); err != nil {
			t.Fatalf("pending file disappeared across non-permanent close: %v", err)
		}
		if _, err := os.Stat(outbox); !os.IsNotExist(err) {
			t.Fatalf("outbox remained after holder exit: %v", err)
		}

		// Start holder 2 with a fresh runtime directory (simulating reboot) and the same state dir.
		rt2, err := os.MkdirTemp("/tmp", "agyrt2")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rt2) })
		rig2 := startFakeHolderIn(t, rt2, rig1.stateDir, func(s *Spec) {
			s.Resumed = true
			s.SessionID = sid
		})
		waitState(t, sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
		prompts := waitLoggedPrompts(t, rig2.logPath, 3)
		if len(prompts) != 3 {
			t.Fatalf("holder 2 prompt count = %d, want 3 (%+v)", len(prompts), prompts)
		}
		want := []string{"queued_after_restart", "letter_first", "letter_second"}
		for i, w := range want {
			if prompts[i].sid != sid || prompts[i].text != w {
				t.Errorf("prompt[%d] = %+v, want text=%q on %s", i, prompts[i], w, sid)
			}
		}
		if !slices.Equal(prompts[0].images, []string{"iVBORw0KGgo="}) {
			t.Errorf("restored user message lost image: %+v", prompts[0])
		}
		if strings.Contains(readFakeLog(t, rig2.logPath), "drop before restart") {
			t.Errorf("unqueued message reached holder 2")
		}
		if _, err := os.Stat(pendingFile); !os.IsNotExist(err) {
			t.Fatalf("pending file still present after delivery: %v", err)
		}

		if rep, err := Do(context.Background(), sid, Request{Op: OpClose}); err != nil || !rep.OK {
			t.Fatalf("close holder 2: %+v %v", rep, err)
		}
		if err := <-rig2.done; err != nil {
			t.Fatalf("holder 2 exited with err: %v", err)
		}

		// Second restart must deliver nothing extra.
		rt3, err := os.MkdirTemp("/tmp", "agyrt3")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rt3) })
		rig3 := startFakeHolderIn(t, rt3, rig1.stateDir, func(s *Spec) {
			s.Resumed = true
			s.SessionID = sid
		})
		st3 := waitState(t, sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
		if st3.SessionID != sid {
			t.Fatalf("holder 3 sid = %q, want %q", st3.SessionID, sid)
		}
		if got := loggedPrompts(rig3.logPath); len(got) != 0 {
			t.Fatalf("second restart duplicated prompts: %+v", got)
		}
		_, _ = Do(context.Background(), sid, Request{Op: OpClose})
		<-rig3.done
	})

	t.Run("restored queue and letter drain via steer on startup", func(t *testing.T) {
		rig1 := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1")
		sid := rig1.sid
		if rep, err := Do(context.Background(), sid, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("send slow: %+v %v", rep, err)
		}
		waitState(t, sid, func(s State) bool { return s.Busy })

		if q, err := Do(context.Background(), sid, Request{Op: OpSend, Text: "steer_slow"}); err != nil || !q.OK || !q.Queued {
			t.Fatalf("queue steer_slow: %+v %v", q, err)
		}
		if lr, err := Do(context.Background(), sid, Request{Op: OpLetter, Text: "letter_after_steer"}); err != nil || !lr.OK {
			t.Fatalf("letter: %+v %v", lr, err)
		}
		if rep, err := Do(context.Background(), sid, Request{Op: OpClose}); err != nil || !rep.OK {
			t.Fatalf("close holder 1: %+v %v", rep, err)
		}
		<-rig1.done

		releaseFile := filepath.Join(t.TempDir(), "release")
		rt2, err := os.MkdirTemp("/tmp", "agyrt2")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rt2) })
		rig2 := startFakeHolderIn(t, rt2, rig1.stateDir, func(s *Spec) {
			s.Resumed = true
			s.SessionID = sid
		}, "FAKE_RELEASE_FILE="+releaseFile)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig2.logPath), "letter_after_steer") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !strings.Contains(readFakeLog(t, rig2.logPath), "letter_after_steer") {
			t.Fatalf("restored peer letter did not drain via steer before release:\n%s", readFakeLog(t, rig2.logPath))
		}
		st := waitState(t, sid, func(s State) bool { return s.Busy && len(s.Queue) == 0 })
		if !st.Busy {
			t.Fatalf("turn finished unexpectedly before release: %+v", st)
		}
		if _, err := os.Stat(PendingPath(sid)); !os.IsNotExist(err) {
			t.Fatalf("pending file remained after startup drain: %v", err)
		}

		steerRep, err := Do(context.Background(), sid, Request{Op: OpSend, Text: "live_steer_msg"})
		if err != nil || !steerRep.OK || !steerRep.Steered || steerRep.Queued {
			t.Fatalf("live steer = %+v %v, want Steered", steerRep, err)
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
		prompts := waitLoggedPrompts(t, rig2.logPath, 3)
		want := []string{"steer_slow", "letter_after_steer", "live_steer_msg"}
		for i, w := range want {
			if i >= len(prompts) || prompts[i].text != w {
				t.Fatalf("prompts = %+v, want %v", prompts, want)
			}
		}
		if _, err := os.Stat(PendingPath(sid)); !os.IsNotExist(err) {
			t.Fatalf("pending file remained: %v", err)
		}
		_, _ = Do(context.Background(), sid, Request{Op: OpClose})
		<-rig2.done
	})

	t.Run("concurrent queue and letter writes survive restart in order", func(t *testing.T) {
		rig1 := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1")
		sid := rig1.sid
		if rep, err := Do(context.Background(), sid, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("send slow: %+v %v", rep, err)
		}
		waitState(t, sid, func(s State) bool { return s.Busy })

		var wg sync.WaitGroup
		userIDs := make([]string, 3)
		for i := range 3 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				rep, err := Do(context.Background(), sid, Request{Op: OpSend, Text: fmt.Sprintf("user_%d", idx)})
				if err != nil || !rep.OK || !rep.Queued {
					t.Errorf("concurrent OpSend %d = %+v %v", idx, rep, err)
					return
				}
				userIDs[idx] = rep.UUID
			}(i)
		}
		for i := range 3 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				rep, err := Do(context.Background(), sid, Request{Op: OpLetter, Text: fmt.Sprintf("letter_%d", idx)})
				if err != nil || !rep.OK {
					t.Errorf("concurrent OpLetter %d = %+v %v", idx, rep, err)
				}
			}(i)
		}
		wg.Wait()

		if rep, err := Do(context.Background(), sid, Request{Op: OpUnqueue, UUID: userIDs[0]}); err != nil || !rep.OK {
			t.Fatalf("unqueue user_0: %+v %v", rep, err)
		}
		if rep, err := Do(context.Background(), sid, Request{Op: OpClose}); err != nil || !rep.OK {
			t.Fatalf("close holder 1: %+v %v", rep, err)
		}
		<-rig1.done

		rt2, err := os.MkdirTemp("/tmp", "agyrt2")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rt2) })
		rig2 := startFakeHolderIn(t, rt2, rig1.stateDir, func(s *Spec) {
			s.Resumed = true
			s.SessionID = sid
		})
		waitState(t, sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
		prompts := waitLoggedPrompts(t, rig2.logPath, 5)
		if len(prompts) != 5 {
			t.Fatalf("prompts = %+v, want 5", prompts)
		}
		seen := map[string]int{}
		for i, p := range prompts {
			seen[p.text]++
			if i < 2 && !strings.HasPrefix(p.text, "user_") {
				t.Errorf("expected user message before letters at index %d: %+v", i, prompts)
			}
			if i >= 2 && !strings.HasPrefix(p.text, "letter_") {
				t.Errorf("expected letter after user messages at index %d: %+v", i, prompts)
			}
		}
		if seen["user_0"] != 0 || seen["user_1"] != 1 || seen["user_2"] != 1 ||
			seen["letter_0"] != 1 || seen["letter_1"] != 1 || seen["letter_2"] != 1 {
			t.Fatalf("unexpected delivery counts: %+v", seen)
		}
		if _, err := os.Stat(PendingPath(sid)); !os.IsNotExist(err) {
			t.Fatalf("pending file remained: %v", err)
		}
		_, _ = Do(context.Background(), sid, Request{Op: OpClose})
		<-rig2.done
	})

	t.Run("permanent close with DropPending clears pending file", func(t *testing.T) {
		rig1 := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1")
		sid := rig1.sid
		if rep, err := Do(context.Background(), sid, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("send slow: %+v %v", rep, err)
		}
		waitState(t, sid, func(s State) bool { return s.Busy })

		if q, err := Do(context.Background(), sid, Request{Op: OpSend, Text: "drop_on_close"}); err != nil || !q.OK || !q.Queued {
			t.Fatalf("queue: %+v %v", q, err)
		}
		if lr, err := Do(context.Background(), sid, Request{Op: OpLetter, Text: "drop_letter_on_close"}); err != nil || !lr.OK {
			t.Fatalf("letter: %+v %v", lr, err)
		}
		if _, err := os.Stat(PendingPath(sid)); err != nil {
			t.Fatalf("pending file missing before close: %v", err)
		}
		if rep, err := Do(context.Background(), sid, Request{Op: OpClose, DropPending: true}); err != nil || !rep.OK {
			t.Fatalf("close DropPending: %+v %v", rep, err)
		}
		<-rig1.done
		if _, err := os.Stat(PendingPath(sid)); !os.IsNotExist(err) {
			t.Fatalf("pending file still exists after DropPending close: %v", err)
		}

		rt2, err := os.MkdirTemp("/tmp", "agyrt2")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rt2) })
		rig2 := startFakeHolderIn(t, rt2, rig1.stateDir, func(s *Spec) {
			s.Resumed = true
			s.SessionID = sid
		})
		waitState(t, sid, func(s State) bool { return !s.Busy })
		if got := loggedPrompts(rig2.logPath); len(got) != 0 {
			t.Fatalf("dropped pending items replayed: %+v", got)
		}
		_, _ = Do(context.Background(), sid, Request{Op: OpClose})
		<-rig2.done
	})

	t.Run("in-process reset migrates pending file to new session id", func(t *testing.T) {
		rig := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1")
		oldSID := rig.sid
		if rep, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("send slow: %+v %v", rep, err)
		}
		waitState(t, oldSID, func(s State) bool { return s.Busy })

		if q, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "carry_reset_user"}); err != nil || !q.OK || !q.Queued {
			t.Fatalf("queue: %+v %v", q, err)
		}
		if lr, err := Do(context.Background(), oldSID, Request{Op: OpLetter, Text: "carry_reset_letter"}); err != nil || !lr.OK {
			t.Fatalf("letter: %+v %v", lr, err)
		}
		if _, err := os.Stat(PendingPath(oldSID)); err != nil {
			t.Fatalf("pending file missing before reset: %v", err)
		}

		rep, err := Do(context.Background(), oldSID, Request{Op: OpReset, Force: true, Text: "reset_intent"})
		if err != nil || !rep.OK || rep.SessionID != fakeResetSID {
			t.Fatalf("reset = %+v %v", rep, err)
		}
		waitState(t, fakeResetSID, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
		prompts := waitLoggedPrompts(t, rig.logPath, 5)
		var onNew []string
		for _, p := range prompts {
			if p.sid == fakeResetSID {
				onNew = append(onNew, p.text)
			}
		}
		if !slices.Equal(onNew, []string{"reset_intent", "carry_reset_user", "carry_reset_letter"}) {
			t.Fatalf("prompts on %s = %q (all=%+v), want [reset_intent carry_reset_user carry_reset_letter]", fakeResetSID, onNew, prompts)
		}
		if _, err := os.Stat(PendingPath(oldSID)); !os.IsNotExist(err) {
			t.Fatalf("old pending file stayed after reset: %v", err)
		}
		if _, err := os.Stat(PendingPath(fakeResetSID)); !os.IsNotExist(err) {
			t.Fatalf("new pending file stayed after delivery: %v", err)
		}
		_, _ = Do(context.Background(), fakeResetSID, Request{Op: OpClose})
		<-rig.done
	})

	t.Run("fresh restart carries queue with image and letters after intent once and keeps file on failed start", func(t *testing.T) {
		rig1 := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1")
		oldSID := rig1.sid
		if rep, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("send slow: %+v %v", rep, err)
		}
		waitState(t, oldSID, func(s State) bool { return s.Busy })

		q, err := Do(context.Background(), oldSID, Request{
			Op:     OpSend,
			Text:   "queued_fresh_user",
			Images: []Image{{MIMEType: "image/png", Data: "iVBORw0KGgo="}},
		})
		if err != nil || !q.OK || !q.Queued {
			t.Fatalf("queue: %+v %v", q, err)
		}
		if lr, err := Do(context.Background(), oldSID, Request{Op: OpLetter, Text: "letter_fresh_1"}); err != nil || !lr.OK {
			t.Fatalf("letter 1: %+v %v", lr, err)
		}
		if lr, err := Do(context.Background(), oldSID, Request{Op: OpLetter, Text: "letter_fresh_2"}); err != nil || !lr.OK {
			t.Fatalf("letter 2: %+v %v", lr, err)
		}
		if rep, err := Do(context.Background(), oldSID, Request{Op: OpClose}); err != nil || !rep.OK {
			t.Fatalf("close holder 1: %+v %v", rep, err)
		}
		<-rig1.done

		oldPending := PendingPath(oldSID)
		rawBefore, err := os.ReadFile(oldPending)
		if err != nil {
			t.Fatalf("pending file missing before fresh start: %v", err)
		}

		// Failed fresh start must leave the old pending file intact on disk.
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		failErr := Run(context.Background(), Spec{
			Name:        "demo",
			Dir:         t.TempDir(),
			Home:        t.TempDir(),
			Contour:     "personal",
			PendingFrom: oldSID,
			Intent:      "fresh_restart_intent",
			Argv:        []string{self},
			Env:         append(os.Environ(), "AGY_FAKE_ACP=1", "FAKE_AUTH_FAIL=1"),
			ReadyPath:   filepath.Join(t.TempDir(), "ready.json"),
		})
		if failErr == nil {
			t.Fatal("failed fresh start succeeded unexpectedly")
		}
		rawAfterFail, err := os.ReadFile(oldPending)
		if err != nil || string(rawAfterFail) != string(rawBefore) {
			t.Fatalf("pending file after failed fresh start = %q (err=%v), want %q", rawAfterFail, err, rawBefore)
		}

		rt2, err := os.MkdirTemp("/tmp", "agyrt2")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rt2) })
		rig2 := startFakeHolderIn(t, rt2, rig1.stateDir, func(s *Spec) {
			s.PendingFrom = oldSID
			s.Intent = "fresh_restart_intent"
		}, "FAKE_NEW_SID="+fakeResetSID)
		if rig2.sid != fakeResetSID || rig2.sid == oldSID {
			t.Fatalf("fresh holder sid = %q, want %q (old=%q)", rig2.sid, fakeResetSID, oldSID)
		}
		waitState(t, fakeResetSID, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
		prompts := waitLoggedPrompts(t, rig2.logPath, 4)
		if len(prompts) != 4 {
			t.Fatalf("holder 2 prompt count = %d, want 4 (%+v)", len(prompts), prompts)
		}
		want := []string{"fresh_restart_intent", "queued_fresh_user", "letter_fresh_1", "letter_fresh_2"}
		for i, w := range want {
			if prompts[i].sid != fakeResetSID || prompts[i].text != w {
				t.Errorf("prompt[%d] = %+v, want text=%q on %s", i, prompts[i], w, fakeResetSID)
			}
		}
		if !slices.Equal(prompts[1].images, []string{"iVBORw0KGgo="}) {
			t.Errorf("restored fresh-restart user message lost image: %+v", prompts[1])
		}
		if _, err := os.Stat(oldPending); !os.IsNotExist(err) {
			t.Fatalf("old pending file stayed after fresh holder adopted it: %v", err)
		}
		if _, err := os.Stat(PendingPath(fakeResetSID)); !os.IsNotExist(err) {
			t.Fatalf("new pending file stayed after delivery: %v", err)
		}

		if rep, err := Do(context.Background(), fakeResetSID, Request{Op: OpClose}); err != nil || !rep.OK {
			t.Fatalf("close holder 2: %+v %v", rep, err)
		}
		<-rig2.done

		// Subsequent restart must not replay anything from either conversation.
		rt3, err := os.MkdirTemp("/tmp", "agyrt3")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rt3) })
		rig3 := startFakeHolderIn(t, rt3, rig1.stateDir, func(s *Spec) {
			s.Resumed = true
			s.SessionID = fakeResetSID
		})
		waitState(t, fakeResetSID, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
		if got := loggedPrompts(rig3.logPath); len(got) != 0 {
			t.Fatalf("subsequent restart replayed prompts: %+v", got)
		}
		_, _ = Do(context.Background(), fakeResetSID, Request{Op: OpClose})
		<-rig3.done
	})

	t.Run("fresh restart drains restored queue and letter via steer after intent", func(t *testing.T) {
		rig1 := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1")
		oldSID := rig1.sid
		if rep, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("send slow: %+v %v", rep, err)
		}
		waitState(t, oldSID, func(s State) bool { return s.Busy })

		if q, err := Do(context.Background(), oldSID, Request{Op: OpSend, Text: "steer_slow"}); err != nil || !q.OK || !q.Queued {
			t.Fatalf("queue steer_slow: %+v %v", q, err)
		}
		if lr, err := Do(context.Background(), oldSID, Request{Op: OpLetter, Text: "letter_after_fresh_steer"}); err != nil || !lr.OK {
			t.Fatalf("letter: %+v %v", lr, err)
		}
		if rep, err := Do(context.Background(), oldSID, Request{Op: OpClose}); err != nil || !rep.OK {
			t.Fatalf("close holder 1: %+v %v", rep, err)
		}
		<-rig1.done

		releaseFile := filepath.Join(t.TempDir(), "release")
		rt2, err := os.MkdirTemp("/tmp", "agyrt2")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rt2) })
		rig2 := startFakeHolderIn(t, rt2, rig1.stateDir, func(s *Spec) {
			s.PendingFrom = oldSID
			s.Intent = "fresh_intent"
		}, "FAKE_NEW_SID="+fakeResetSID, "FAKE_RELEASE_FILE="+releaseFile)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig2.logPath), "letter_after_fresh_steer") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !strings.Contains(readFakeLog(t, rig2.logPath), "letter_after_fresh_steer") {
			t.Fatalf("restored peer letter did not drain via steer after fresh intent before release:\n%s", readFakeLog(t, rig2.logPath))
		}
		st := waitState(t, fakeResetSID, func(s State) bool { return s.Busy && len(s.Queue) == 0 })
		if !st.Busy {
			t.Fatalf("turn finished unexpectedly before release: %+v", st)
		}
		if _, err := os.Stat(PendingPath(oldSID)); !os.IsNotExist(err) {
			t.Fatalf("old pending file remained: %v", err)
		}
		if _, err := os.Stat(PendingPath(fakeResetSID)); !os.IsNotExist(err) {
			t.Fatalf("new pending file remained: %v", err)
		}

		steerRep, err := Do(context.Background(), fakeResetSID, Request{Op: OpSend, Text: "live_steer_after_fresh"})
		if err != nil || !steerRep.OK || !steerRep.Steered || steerRep.Queued {
			t.Fatalf("live steer = %+v %v, want Steered", steerRep, err)
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, fakeResetSID, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
		prompts := waitLoggedPrompts(t, rig2.logPath, 4)
		want := []string{"fresh_intent", "steer_slow", "letter_after_fresh_steer", "live_steer_after_fresh"}
		if len(prompts) != len(want) {
			t.Fatalf("prompts = %+v, want %v", prompts, want)
		}
		for i, w := range want {
			if prompts[i].sid != fakeResetSID || prompts[i].text != w {
				t.Fatalf("prompts = %+v, want %v on %s", prompts, want, fakeResetSID)
			}
		}
		_, _ = Do(context.Background(), fakeResetSID, Request{Op: OpClose})
		<-rig2.done
	})
}

func TestOpCloseReportsWasBusy(t *testing.T) {
	t.Run("mid-turn", func(t *testing.T) {
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_RELEASE_FILE="+releaseFile)
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("OpSend = %+v, err=%v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy })
		rep, err := Do(context.Background(), rig.sid, Request{Op: OpClose})
		if err != nil || !rep.OK || rep.WasBusy == nil || !*rep.WasBusy {
			t.Fatalf("OpClose mid-turn = %+v (err=%v), want WasBusy=true", rep, err)
		}
		<-rig.done
	})

	t.Run("idle", func(t *testing.T) {
		rig := startFakeHolder(t, nil)
		rep, err := Do(context.Background(), rig.sid, Request{Op: OpClose})
		if err != nil || !rep.OK || rep.WasBusy == nil || *rep.WasBusy {
			t.Fatalf("OpClose idle = %+v (err=%v), want WasBusy=false", rep, err)
		}
		<-rig.done
	})

	t.Run("waiting for permission", func(t *testing.T) {
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_RELEASE_FILE="+releaseFile)
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "perm_self_clear_slow"}); err != nil || !rep.OK {
			t.Fatalf("OpSend = %+v, err=%v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy && len(s.Pending) == 1 })
		rep, err := Do(context.Background(), rig.sid, Request{Op: OpClose})
		if err != nil || !rep.OK || rep.WasBusy == nil || *rep.WasBusy {
			t.Fatalf("OpClose waiting = %+v (err=%v), want WasBusy=false", rep, err)
		}
		<-rig.done
	})
}

func TestPanelMessageSteersMidTurnAndStaysOutOfHumanQueue(t *testing.T) {
	waitLog := func(t *testing.T, logPath, substr string) string {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if log := readFakeLog(t, logPath); strings.Contains(log, substr) {
				return log
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("ACP log did not receive %q:\n%s", substr, readFakeLog(t, logPath))
		return ""
	}

	t.Run("steers immediately mid-turn without human queue", func(t *testing.T) {
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_RELEASE_FILE="+releaseFile)
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("OpSend slow = %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy })

		panelMsg := action.PanelMessage("shutdown", "Save now.")
		rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: panelMsg})
		if err != nil || !rep.OK || !rep.Steered || rep.Queued {
			t.Fatalf("panel OpSend = %+v %v, want Steered=true Queued=false", rep, err)
		}
		log := waitLog(t, rig.logPath, "Save now.")
		if !strings.Contains(log, "Save now.") {
			t.Fatalf("panel steer missing from log:\n%s", log)
		}
		if stRep, err := Do(context.Background(), rig.sid, Request{Op: OpState}); err != nil || len(stRep.State.Queue) != 0 {
			t.Fatalf("panel message entered human Queue: %+v (%v)", stRep, err)
		}
		if sum, ok := Held(rig.sid, 0); !ok || len(sum.Queued) != 0 {
			t.Fatalf("Summary.Queued exposed panel message: %+v (ok=%v)", sum, ok)
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })
		_, _ = Do(context.Background(), rig.sid, Request{Op: OpClose})
		<-rig.done
	})

	t.Run("drains ahead of human queue when permission clears", func(t *testing.T) {
		tmp := t.TempDir()
		clearFile := filepath.Join(tmp, "perm-clear")
		releaseFile := filepath.Join(tmp, "release")
		rig := startFakeHolder(t, nil, "FAKE_PERM_CLEAR_FILE="+clearFile, "FAKE_RELEASE_FILE="+releaseFile)
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "perm_self_clear_slow"}); err != nil || !rep.OK {
			t.Fatalf("OpSend = %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy && len(s.Pending) == 1 })

		humanRep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "human_wait"})
		if err != nil || !humanRep.OK || !humanRep.Queued {
			t.Fatalf("human OpSend = %+v %v, want Queued", humanRep, err)
		}
		panelRep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: action.PanelMessage("shutdown", "Urgent save")})
		if err != nil || !panelRep.OK || !panelRep.Queued {
			t.Fatalf("panel OpSend = %+v %v, want Queued while Pending active", panelRep, err)
		}
		if stRep, err := Do(context.Background(), rig.sid, Request{Op: OpState}); err != nil || len(stRep.State.Queue) != 1 || stRep.State.Queue[0].Text != "human_wait" {
			t.Fatalf("Queue altered by panel message: %+v (%v)", stRep.State, err)
		}
		if sum, ok := Held(rig.sid, 0); !ok || len(sum.Queued) != 1 || sum.Queued[0].MessageID != humanRep.UUID {
			t.Fatalf("Summary.Queued = %+v, want human_wait only", sum.Queued)
		}
		rawPending, err := os.ReadFile(PendingPath(rig.sid))
		if err != nil || !strings.Contains(string(rawPending), `"panel"`) || !strings.Contains(string(rawPending), "Urgent save") {
			t.Fatalf("PendingPath did not persist panel slot: %s (%v)", rawPending, err)
		}

		if err := os.WriteFile(clearFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		log := waitLog(t, rig.logPath, "human_wait")
		panelIdx := strings.Index(log, "Urgent save")
		humanIdx := strings.Index(log, "human_wait")
		if panelIdx < 0 || humanIdx < 0 || panelIdx >= humanIdx {
			t.Fatalf("expected panel message to drain before human_wait:\n%s", log)
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })
		_, _ = Do(context.Background(), rig.sid, Request{Op: OpClose})
		<-rig.done
	})

	t.Run("steer refusal keeps panel message out of human queue and pumps first", func(t *testing.T) {
		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolder(t, nil, "FAKE_REFUSE_STEER=1", "FAKE_RELEASE_FILE="+releaseFile)
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "slow"}); err != nil || !rep.OK {
			t.Fatalf("OpSend = %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy })

		humanRep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "human_second"})
		if err != nil || !humanRep.OK || !humanRep.Queued {
			t.Fatalf("human OpSend = %+v %v, want Queued", humanRep, err)
		}
		panelRep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: action.PanelMessage("shutdown", "First after turn")})
		if err != nil || !panelRep.OK || !panelRep.Queued {
			t.Fatalf("panel OpSend = %+v %v, want Queued on steer refusal", panelRep, err)
		}
		if stRep, err := Do(context.Background(), rig.sid, Request{Op: OpState}); err != nil || len(stRep.State.Queue) != 1 || stRep.State.Queue[0].Text != "human_second" {
			t.Fatalf("Queue after refusal = %+v (%v)", stRep.State, err)
		}
		if sum, ok := Held(rig.sid, 0); !ok || len(sum.Queued) != 1 {
			t.Fatalf("Summary.Queued after refusal = %+v", sum.Queued)
		}

		beforeRelease := len(readFakeLog(t, rig.logPath))
		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
		log := waitLog(t, rig.logPath, "human_second")
		after := log[beforeRelease:]
		panelIdx := strings.Index(after, "First after turn")
		humanIdx := strings.Index(after, "human_second")
		if panelIdx < 0 || humanIdx < 0 || panelIdx >= humanIdx {
			t.Fatalf("expected panel message to pump before human_second:\n%s", after)
		}
		_, _ = Do(context.Background(), rig.sid, Request{Op: OpClose})
		<-rig.done
	})
}

func TestHolderStartupDrainsPendingIntoRunningTurn(t *testing.T) {
	seedPending := func(t *testing.T, stateDir, sid string, p pendingInput) {
		t.Helper()
		t.Setenv("XDG_STATE_HOME", stateDir)
		path := PendingPath(sid)
		body, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := writePrivateAtomic(path, body); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("drains panel, human queue, and two letters into running intent turn in order", func(t *testing.T) {
		const sid = fakeResetSID
		const parentSID = "88888888-8888-4888-8888-888888888881"
		stateDir := t.TempDir()
		rtDir, err := os.MkdirTemp("/tmp", "agyrt-drain")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rtDir) })

		panelMsg := action.PanelMessage("shutdown", "panel_startup_first")
		seedPending(t, stateDir, sid, pendingInput{
			Panel: []string{panelMsg},
			Queue: []Queued{{
				UUID:  newUUID(),
				Text:  "human_startup_second",
				Since: time.Now().UTC(),
			}},
			Letters: []string{"letter_startup_third", "letter_startup_fourth"},
		})

		t.Setenv("XDG_STATE_HOME", stateDir)
		if err := stream.KeepOpened(sid, stream.OpenedSession{
			SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
			Session:      "demo",
			Agent:        Agent,
		}); err != nil {
			t.Fatal(err)
		}

		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolderIn(t, rtDir, stateDir, func(s *Spec) {
			s.Resumed = true
			s.SessionID = sid
			s.Intent = "steer_slow"
		}, "FAKE_RELEASE_FILE="+releaseFile)

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "letter_startup_fourth") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !strings.Contains(readFakeLog(t, rig.logPath), "letter_startup_fourth") {
			t.Fatalf("loaded pending items did not steer into running turn before release:\n%s", readFakeLog(t, rig.logPath))
		}

		st := waitState(t, sid, func(s State) bool { return s.Busy && len(s.Queue) == 0 })
		if !st.Busy {
			t.Fatalf("expected active turn before release, got %+v", st)
		}
		if sum, ok := Held(sid, 0); !ok || len(sum.Queued) != 0 {
			t.Fatalf("Summary.Queued not empty after startup drain: %+v (ok=%v)", sum, ok)
		}
		if _, err := os.Stat(PendingPath(sid)); !os.IsNotExist(err) {
			t.Fatalf("pending file remained after startup drain: %v", err)
		}
		if reports := readSpooledReports(t); len(reports) != 0 {
			t.Fatalf("startup drain emitted premature report: %+v", reports)
		}

		prompts := loggedPrompts(rig.logPath)
		want := []string{"steer_slow", panelMsg, "human_startup_second", "letter_startup_third", "letter_startup_fourth"}
		if len(prompts) != len(want) {
			t.Fatalf("pre-release prompts = %+v, want %v", prompts, want)
		}
		for i, w := range want {
			if prompts[i].sid != sid || prompts[i].text != w {
				t.Fatalf("prompt[%d] = %+v, want %q on %s", i, prompts[i], w, sid)
			}
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitState(t, sid, func(s State) bool { return !s.Busy && len(s.Queue) == 0 })

		deadline = time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if len(readSpooledReports(t)) >= 1 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		reports := readSpooledReports(t)
		if len(reports) != 1 || reports[0].Status != "completed" ||
			!strings.Contains(reports[0].Text, "panel_startup_first") ||
			!strings.Contains(reports[0].Text, "human_startup_second") ||
			!strings.Contains(reports[0].Text, "letter_startup_third") ||
			!strings.Contains(reports[0].Text, "letter_startup_fourth") {
			t.Fatalf("combined startup turn report = %+v", reports)
		}
		_, _ = Do(context.Background(), sid, Request{Op: OpClose})
		<-rig.done
	})

	t.Run("refused startup steer restores first letter to head and runs both after turn", func(t *testing.T) {
		const sid = fakeResetSID
		stateDir := t.TempDir()
		rtDir, err := os.MkdirTemp("/tmp", "agyrt-refuse")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rtDir) })

		seedPending(t, stateDir, sid, pendingInput{
			Letters: []string{"letter_refused_1", "letter_refused_2"},
		})

		releaseFile := filepath.Join(t.TempDir(), "release")
		rig := startFakeHolderIn(t, rtDir, stateDir, func(s *Spec) {
			s.Resumed = true
			s.SessionID = sid
			s.Intent = "steer_slow"
		}, "FAKE_REFUSE_STEER=1", "FAKE_RELEASE_FILE="+releaseFile)

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "letter_refused_1") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !strings.Contains(readFakeLog(t, rig.logPath), "letter_refused_1") {
			t.Fatalf("first startup letter was not attempted via steer:\n%s", readFakeLog(t, rig.logPath))
		}
		// Give any delayed refusal callback time to settle on sendMu before checking PendingPath.
		if _, err := Do(context.Background(), sid, Request{Op: OpLetter, Text: "letter_live_third"}); err != nil {
			t.Fatalf("live OpLetter: %v", err)
		}
		if strings.Contains(readFakeLog(t, rig.logPath), "letter_refused_2") {
			t.Fatalf("second letter attempted while first startup steer was refused:\n%s", readFakeLog(t, rig.logPath))
		}
		rawPending, err := os.ReadFile(PendingPath(sid))
		if err != nil {
			t.Fatalf("pending file lost after refused startup steer: %v", err)
		}
		i1 := strings.Index(string(rawPending), "letter_refused_1")
		i2 := strings.Index(string(rawPending), "letter_refused_2")
		i3 := strings.Index(string(rawPending), "letter_live_third")
		if i1 < 0 || i2 < i1 || i3 < i2 {
			t.Fatalf("pending file order wrong after refusal: %s", rawPending)
		}

		if err := os.WriteFile(releaseFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(readFakeLog(t, rig.logPath), "letter_live_third") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		waitState(t, sid, func(s State) bool { return !s.Busy })
		log := readFakeLog(t, rig.logPath)
		p1 := strings.LastIndex(log, "letter_refused_1")
		p2 := strings.Index(log, "letter_refused_2")
		p3 := strings.Index(log, "letter_live_third")
		if p1 < 0 || p2 < p1 || p3 < p2 {
			t.Fatalf("post-turn letter order wrong (%d, %d, %d):\n%s", p1, p2, p3, log)
		}
		if _, err := os.Stat(PendingPath(sid)); !os.IsNotExist(err) {
			t.Fatalf("pending file remained after post-turn delivery: %v", err)
		}
		_, _ = Do(context.Background(), sid, Request{Op: OpClose})
		<-rig.done
	})

	t.Run("idle startup with no intent and no pending items stays idle", func(t *testing.T) {
		const sid = fakeResetSID
		stateDir := t.TempDir()
		rtDir, err := os.MkdirTemp("/tmp", "agyrt-idle")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rtDir) })

		rig := startFakeHolderIn(t, rtDir, stateDir, func(s *Spec) {
			s.Resumed = true
			s.SessionID = sid
		})
		st := waitState(t, sid, func(s State) bool { return s.SessionID == sid && !s.Busy })
		if st.Busy || len(loggedPrompts(rig.logPath)) != 0 {
			t.Fatalf("idle startup started work: state=%+v prompts=%+v", st, loggedPrompts(rig.logPath))
		}
		_, _ = Do(context.Background(), sid, Request{Op: OpClose})
		<-rig.done
	})
}

func TestHolderReportsModelErrorPlannerResponseAsFailed(t *testing.T) {
	home := t.TempDir()
	rig := startFakeHolder(t, func(s *Spec) {
		s.Home = home
	}, "FAKE_AGY_HOME="+home, "FAKE_RETRY_MODE=error")

	const parentSID = "99999999-9999-4999-8999-999999999998"
	if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
		SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
		Session:      "demo",
		Agent:        Agent,
	}); err != nil {
		t.Fatal(err)
	}

	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "model_error_end_turn"}); err != nil || !rep.OK {
		t.Fatalf("send model_error_end_turn: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(readSpooledReports(t)) >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	prompts := loggedPrompts(rig.logPath)
	if len(prompts) != 2 {
		t.Fatalf("prompts sent = %d, want 2 (initial + 1 retry): %+v", len(prompts), prompts)
	}
	got := readSpooledReports(t)
	if len(got) != 1 {
		t.Fatalf("spooled reports = %+v, want 1", got)
	}
	r := got[0]
	if r.Status != "failed" || !r.Retried {
		t.Fatalf("report Status=%q Retried=%v, want failed and Retried=true (%+v)", r.Status, r.Retried, r)
	}
	if !strings.Contains(r.Error, "InvalidArgument") {
		t.Fatalf("report Error = %q, want InvalidArgument error", r.Error)
	}
	if !strings.Contains(r.LastStep, `run_command: git commit -m "step done"`) || strings.Contains(r.LastStep, "checklist") {
		t.Fatalf("report LastStep = %q, want completed run_command without unexecuted checklist", r.LastStep)
	}
	if r.Text != "" {
		t.Fatalf("report Text = %q, want empty after stripping error warning chunk", r.Text)
	}
}

func TestHolderAutoRetriesModelErrorOnce(t *testing.T) {
	waitReports := func(t *testing.T, want int) []TurnReport {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if got := readSpooledReports(t); len(got) >= want {
				return got
			}
			time.Sleep(15 * time.Millisecond)
		}
		got := readSpooledReports(t)
		t.Fatalf("spooled reports = %d, want %d (%+v)", len(got), want, got)
		return nil
	}

	const parentSID = "99999999-9999-4999-8999-999999999998"

	t.Run("model error retries once with panel message and reports completed", func(t *testing.T) {
		home := t.TempDir()
		rig := startFakeHolder(t, func(s *Spec) {
			s.Home = home
		}, "FAKE_AGY_HOME="+home)

		if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
			SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
			Session:      "demo",
			Agent:        Agent,
		}); err != nil {
			t.Fatal(err)
		}

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "model_error_end_turn"}); err != nil || !rep.OK {
			t.Fatalf("send model_error_end_turn: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })

		prompts := loggedPrompts(rig.logPath)
		if len(prompts) != 2 {
			t.Fatalf("prompts = %d, want 2: %+v", len(prompts), prompts)
		}
		retryText := prompts[1].text
		if !action.IsPanelMessage(retryText) ||
			!strings.Contains(retryText, `<panel-message from="`+action.PanelModelRetry+`">`) ||
			!strings.Contains(retryText, "InvalidArgument") ||
			!strings.Contains(retryText, `run_command: git commit -m "step done"`) {
			t.Fatalf("unexpected retry prompt:\n%s", retryText)
		}

		got := waitReports(t, 1)
		if len(got) != 1 {
			t.Fatalf("spooled reports = %d, want only final report (%+v)", len(got), got)
		}
		r := got[0]
		if r.Status != "completed" || !r.Retried || r.Error != "" || r.LastStep != "" || r.Text != "recovered after retry" {
			t.Fatalf("unexpected final report after retry: %+v", r)
		}
	})

	t.Run("two consecutive model errors report failed after one retry and reset on next turn", func(t *testing.T) {
		home := t.TempDir()
		rig := startFakeHolder(t, func(s *Spec) {
			s.Home = home
		}, "FAKE_AGY_HOME="+home, "FAKE_RETRY_MODE=error")

		if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
			SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
			Session:      "demo",
			Agent:        Agent,
		}); err != nil {
			t.Fatal(err)
		}

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "model_error_end_turn"}); err != nil || !rep.OK {
			t.Fatalf("send chain 1: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })

		prompts := loggedPrompts(rig.logPath)
		if len(prompts) != 2 {
			t.Fatalf("chain 1 prompts = %d, want exactly 2 (1 initial + 1 retry): %+v", len(prompts), prompts)
		}
		got := waitReports(t, 1)
		if len(got) != 1 || got[0].Status != "failed" || !got[0].Retried ||
			!strings.Contains(got[0].Error, "InvalidArgument") ||
			!strings.Contains(got[0].LastStep, `run_command: git commit -m "step done"`) {
			t.Fatalf("chain 1 report = %+v", got)
		}

		// A new human turn starts a fresh chain whose retry budget resets to 1.
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "model_error_end_turn"}); err != nil || !rep.OK {
			t.Fatalf("send chain 2: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })

		prompts = loggedPrompts(rig.logPath)
		if len(prompts) != 4 {
			t.Fatalf("prompts after chain 2 = %d, want 4 (retry budget reset on new turn): %+v", len(prompts), prompts)
		}
		got = waitReports(t, 2)
		if len(got) != 2 || got[1].Status != "failed" || !got[1].Retried {
			t.Fatalf("chain 2 report = %+v", got)
		}
	})

	t.Run("human cancel does not retry", func(t *testing.T) {
		home := t.TempDir()
		rig := startFakeHolder(t, func(s *Spec) {
			s.Home = home
		}, "FAKE_AGY_HOME="+home)

		if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
			SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
			Session:      "demo",
			Agent:        Agent,
		}); err != nil {
			t.Fatal(err)
		}

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "helper_slow_msg"}); err != nil || !rep.OK {
			t.Fatalf("send helper_slow_msg: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy && s.Title == "Partial Ready" })
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpControl, Subtype: "cancel"}); err != nil || !rep.OK {
			t.Fatalf("cancel helper_slow_msg: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })

		if prompts := loggedPrompts(rig.logPath); len(prompts) != 1 {
			t.Fatalf("prompts after cancel = %d, want 1: %+v", len(prompts), prompts)
		}
		got := waitReports(t, 1)
		if len(got) != 1 || got[0].Status != "interrupted" || got[0].Retried {
			t.Fatalf("cancelled report = %+v", got)
		}

		// Even if agy acp still returns end_turn with PLANNER_RESPONSE ERROR after
		// session/cancel, human cancellation prevents an automatic retry.
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "model_error_on_cancel"}); err != nil || !rep.OK {
			t.Fatalf("send model_error_on_cancel: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return s.Busy && s.Title == "Cancel Model Error Ready" })
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpControl, Subtype: "cancel"}); err != nil || !rep.OK {
			t.Fatalf("cancel model_error_on_cancel: %+v %v", rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })

		if prompts := loggedPrompts(rig.logPath); len(prompts) != 2 {
			t.Fatalf("prompts after cancelled model error = %d, want 2 (no retry): %+v", len(prompts), prompts)
		}
		got = waitReports(t, 2)
		if len(got) != 2 || got[1].Retried {
			t.Fatalf("cancelled model error report = %+v, want Retried=false", got)
		}
	})

	t.Run("quota error in planner response does not retry", func(t *testing.T) {
		home := t.TempDir()
		rig := startFakeHolder(t, func(s *Spec) {
			s.Home = home
		}, "FAKE_AGY_HOME="+home)

		if err := stream.KeepOpened(rig.sid, stream.OpenedSession{
			SessionOwner: stream.SessionOwner{Name: "lead", Conversation: parentSID},
			Session:      "demo",
			Agent:        Agent,
		}); err != nil {
			t.Fatal(err)
		}

		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpLetter, Text: "model_error_quota_end_turn"}); err != nil || !rep.OK {
			t.Fatalf("send model_error_quota_end_turn: %+v %v", rep, err)
		}
		st := waitState(t, rig.sid, func(s State) bool { return !s.Busy })
		if st.LimitHit == nil {
			t.Fatalf("expected LimitHit to be set after quota PLANNER_RESPONSE error")
		}
		if prompts := loggedPrompts(rig.logPath); len(prompts) != 1 {
			t.Fatalf("prompts after quota model error = %d, want 1 (no retry): %+v", len(prompts), prompts)
		}
		got := waitReports(t, 1)
		if len(got) != 1 || got[0].Status != "failed" || got[0].Retried || !strings.Contains(got[0].Error, "ResourceExhausted") {
			t.Fatalf("quota model error report = %+v", got)
		}
	})
}

func TestHolderPluginToolPoliciesInAutoAndDefaultModes(t *testing.T) {
	rig := startFakeHolder(t, func(s *Spec) {
		s.Mode = ModeAuto
		s.AllowedTools = []string{"gh_acme__view_prs"}
		s.AskTools = []string{"gh_acme__rerun_ci"}
	})
	waitState(t, rig.sid, func(s State) bool { return s.Mode == ModeAuto && !s.Busy })

	// Allow tool goes through in auto without waiting.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "plugin_allow_direct"}); err != nil || !rep.OK {
		t.Fatalf("send plugin_allow_direct: %+v %v", rep, err)
	}
	st := waitState(t, rig.sid, func(s State) bool { return !s.Busy || len(s.Pending) > 0 })
	if len(st.Pending) > 0 {
		t.Fatalf("allowed plugin tool waited in auto: %+v", st.Pending)
	}

	// Ask (both call_mcp_tool and direct shapes) and unallowed __ plugin tools bypass ModeAuto shortcut.
	for _, tc := range []struct{ script, wantUse string }{
		{"plugin_ask_call", "call_plug_2"},
		{"plugin_ask_direct", "call_plug_3"},
		{"plugin_unlisted_direct", "call_plug_4"},
	} {
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: tc.script}); err != nil || !rep.OK {
			t.Fatalf("send %s: %+v %v", tc.script, rep, err)
		}
		st = waitState(t, rig.sid, func(s State) bool { return len(s.Pending) == 1 })
		if st.Pending[0].ToolUseID != tc.wantUse {
			t.Fatalf("%s pending = %+v, want %s", tc.script, st.Pending[0], tc.wantUse)
		}
		if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: st.Pending[0].RequestID, OptionID: "deny"}); err != nil || !rep.OK {
			t.Fatalf("deny %s: %+v %v", tc.script, rep, err)
		}
		waitState(t, rig.sid, func(s State) bool { return !s.Busy })
	}

	// In default mode, allowed plugin tool still auto-approves while ask tool waits.
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpControl, Subtype: "set_mode", Fields: map[string]any{"mode": ModeDefault}}); err != nil || !rep.OK {
		t.Fatalf("set mode default: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return s.Mode == ModeDefault })
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "plugin_allow_direct"}); err != nil || !rep.OK {
		t.Fatalf("send plugin_allow_direct in default: %+v %v", rep, err)
	}
	st = waitState(t, rig.sid, func(s State) bool { return !s.Busy || len(s.Pending) > 0 })
	if len(st.Pending) > 0 {
		t.Fatalf("allowed plugin tool waited in default mode: %+v", st.Pending)
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpSend, Text: "plugin_ask_call"}); err != nil || !rep.OK {
		t.Fatalf("send plugin_ask_call in default: %+v %v", rep, err)
	}
	st = waitState(t, rig.sid, func(s State) bool { return len(s.Pending) == 1 })
	if st.Pending[0].ToolUseID != "call_plug_2" {
		t.Fatalf("default mode pending = %+v", st.Pending[0])
	}
	if rep, err := Do(context.Background(), rig.sid, Request{Op: OpRespond, RequestID: st.Pending[0].RequestID, OptionID: "deny"}); err != nil || !rep.OK {
		t.Fatalf("deny default ask: %+v %v", rep, err)
	}
	waitState(t, rig.sid, func(s State) bool { return !s.Busy })
}

// The holder takes the heaviest message the panel lets through — a full batch
// of pictures inline, under the longest caption — rather than hanging up on it
// halfway, which the executor only sees as a broken pipe.
func TestHolderReadsAFullBatchOfPictures(t *testing.T) {
	req := Request{Op: "weigh", Text: strings.Repeat("\U0001F4F7", action.TextMax)}
	picture := base64.StdEncoding.EncodeToString(make([]byte, action.FilesBytesMax/action.FilesMax))
	for range action.FilesMax {
		req.Images = append(req.Images, Image{MIMEType: "image/jpeg", Data: picture})
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}

	server, client := net.Pipe()
	answered := make(chan struct{})
	go func() {
		(&Holder{}).answer(server)
		close(answered)
	}()
	written := make(chan error, 1)
	go func() {
		_, err := client.Write(raw)
		written <- err
	}()
	var rep Reply
	err = json.NewDecoder(client).Decode(&rep)
	client.Close()
	<-answered
	if err != nil {
		t.Fatalf("no reply to a request of %d bytes: %v", len(raw), err)
	}
	if !strings.Contains(rep.Error, stream.NoSuchOp) {
		t.Fatalf("a request of %d bytes was answered %q, want it read whole and refused only for its op", len(raw), rep.Error)
	}
	if err := <-written; err != nil {
		t.Fatalf("the holder hung up while %d bytes were written: %v", len(raw), err)
	}
}
