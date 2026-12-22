package stream

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"aacpanel/internal/action"
)

// The test binary plays claude when asked to: it speaks just enough of the
// stream protocol and writes every line it received to a file, so a test can
// see what reached claude and not only what the holder says it sent.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		os.Exit(fakeHook())
	}
	if os.Getenv("STREAM_FAKE_CLAUDE") == "1" {
		os.Exit(fakeClaude())
	}
	os.Exit(m.Run())
}

func fakeClaude() int {
	if os.Getenv("FAKE_DIE") == "1" {
		fmt.Fprintln(os.Stderr, "boom: not signed in")
		return 3
	}
	// As the wrapper of the contours does: claude is started with no account
	// and execs itself with the one picked for the directory.
	if dir := os.Getenv("FAKE_WRAPPER_ACCOUNT"); dir != "" && os.Getenv("CLAUDE_CONFIG_DIR") == "" {
		self, err := os.Executable()
		if err == nil {
			err = syscall.Exec(self, os.Args, append(os.Environ(), "CLAUDE_CONFIG_DIR="+dir))
		}
		fmt.Fprintln(os.Stderr, "the wrapper did not exec claude:", err)
		return 4
	}
	// The menu of the models claude gives at the handshake.
	var menu any = []any{map[string]any{"value": "haiku"}}
	if raw := os.Getenv("FAKE_MODELS"); raw != "" {
		menu = json.RawMessage(raw)
	}
	logf, _ := os.OpenFile(os.Getenv("FAKE_LOG"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	out := func(obj any) {
		b, _ := json.Marshal(obj)
		fmt.Println(string(b))
	}
	result := func() { out(map[string]any{"type": "result", "subtype": "success", "result": "done"}) }
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	var held []map[string]any
	// Shell commands claude runs on and on, until a message wakes them.
	var sleeping []map[string]any
	// Whether claude reports on a shell command as claude -p 2.1.309 does: the
	// start and the end of the command first, the echo, then its output alone.
	newer := os.Getenv("FAKE_SHELL_309") == "1"
	lifecycle := func(id any, state string) {
		out(map[string]any{"type": "command_lifecycle", "command_uuid": id, "state": state})
	}
	// The output of a command claude has ended: a user message of its own,
	// and from an older claude the end of the command by its id after it.
	shellDone := func(msg map[string]any) {
		command, _ := msg["command"].(string)
		stdout, stderr, code := "ran: "+command, "", 0
		if command == "false" {
			stdout, stderr, code = "", "it failed & said so", 1
		}
		stdout = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(stdout)
		stderr = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(stderr)
		out(map[string]any{"type": "user", "uuid": NewSessionID(), "isReplay": true, "parent_tool_use_id": nil,
			"message": map[string]any{"role": "user", "content": fmt.Sprintf(
				"<bash-stdout>%s</bash-stdout><bash-stderr>%s</bash-stderr><bash-exit-code>%d</bash-exit-code>", stdout, stderr, code)}})
		if !newer {
			lifecycle(msg["uuid"], "completed")
		}
	}
	model, ultra, effort := "claude-sonnet-5", false, "xhigh"
	busy := false
	// The calls a turn waits on, as claude -p 2.1.283 registers them: a
	// task in the foreground, named by the call that started it.
	var foreground []map[string]any
	// moved answers a call moved to the background the way claude does: the
	// task is patched, the list of background tasks comes whole, and the call
	// gets its answer at once while the task goes on.
	moved := func(task map[string]any) {
		out(map[string]any{"type": "system", "subtype": "task_updated", "task_id": task["task_id"],
			"patch": map[string]any{"is_backgrounded": true}, "uuid": NewSessionID(), "session_id": "s"})
		out(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
			map[string]any{"task_id": task["task_id"], "task_type": task["task_type"], "description": task["description"]}},
			"uuid": NewSessionID(), "session_id": "s"})
		out(map[string]any{"type": "user", "parent_tool_use_id": nil, "session_id": "s", "uuid": NewSessionID(),
			"message": map[string]any{"role": "user", "content": []any{map[string]any{
				"tool_use_id": task["tool_use_id"], "type": "tool_result",
				"content": fmt.Sprintf("Command running in background with ID: %s.", task["task_id"])}}}})
	}
	for in.Scan() {
		line := in.Bytes()
		fmt.Fprintln(logf, string(line))
		var msg map[string]any
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		switch msg["type"] {
		case "bash_command":
			command, _ := msg["command"].(string)
			if command == recordedShell {
				recorded := recordedShellLines
				if newer {
					recorded = recordedShellLines309
				}
				ids := strings.NewReplacer("{session}", fmt.Sprint(msg["session_id"]), "{command}", fmt.Sprint(msg["uuid"]))
				for _, line := range recorded {
					fmt.Println(ids.Replace(line))
				}
				continue
			}
			if newer {
				lifecycle(msg["uuid"], "started")
				lifecycle(msg["uuid"], "completed")
			}
			// Claude echoes the command at once, escaped for markup, and runs
			// it with no turn: no init, no result.
			replay := func(text string) {
				out(map[string]any{"type": "user", "uuid": NewSessionID(), "isReplay": true, "parent_tool_use_id": nil,
					"message": map[string]any{"role": "user", "content": text}})
			}
			replay("<bash-input>" + strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(command) + "</bash-input>")
			if newer && len(sleeping) > 0 {
				replay("<bash-stderr>Not run: another '!' command is still running. " +
					"Wait for it to finish or press Stop, then send this again.</bash-stderr>")
				continue
			}
			if strings.HasPrefix(command, "sleep") {
				sleeping = append(sleeping, msg)
				continue
			}
			shellDone(msg)
		case "control_request":
			req := msg["request"].(map[string]any)
			body := map[string]any{}
			switch req["subtype"] {
			case "initialize":
				permMode := os.Getenv("FAKE_PERMISSION_MODE")
				if permMode == "" {
					permMode = "default"
				}
				body = map[string]any{"commands": []any{map[string]any{"name": "context"}},
					"models": menu, "current_permission_mode": permMode, "held": os.Getenv("AACP_HOOKS_HELD"), "hook_pid": os.Getenv("AACP_HOOK_PID"), "config": os.Getenv("CLAUDE_CONFIG_DIR")}
			case "interrupt":
				body = map[string]any{"still_queued": []any{}}
			case "set_model":
				// Claude answers and says nothing else: the model comes with
				// the init of the next turn.
				model, _ = req["model"].(string)
			case "apply_flag_settings":
				// Claude answers success either way: a model without xhigh
				// turns nothing on, and haiku keeps the level it ran at.
				settings := req["settings"].(map[string]any)
				on, _ := settings["ultracode"].(bool)
				ultra = on && model != "haiku"
				if level, ok := settings["effortLevel"].(string); ok && model != "haiku" {
					effort = level
				}
			case "side_question":
				body = map[string]any{"response": "tangerine", "synthetic": false}
			case "get_settings":
				body = map[string]any{
					"effective": map[string]any{"env": map[string]any{"GITLAB_TOKEN": "glpat-secret"},
						"permissions": map[string]any{"allow": []any{"Bash(git:*)"}},
						"hooks":       map[string]any{"Stop": []any{}},
						"model":       "opus[1m]", "theme": "dark"},
					"sources": []any{map[string]any{"source": "userSettings", "settings": map[string]any{"env": "glpat-secret"}}},
					"applied": map[string]any{"model": model, "effort": effort, "advisor": nil, "ultracode": ultra},
				}
			case "get_hooks_listing":
				body = map[string]any{
					"events": []any{map[string]any{"name": "Stop", "summary": "When the turn ends", "hookCount": 1}},
					"hooks": []any{map[string]any{"event": "Stop", "type": "http", "displayText": "notify",
						"commandText": "https://hooks.example/stop", "sourceLabel": "User settings",
						"editable": map[string]any{"config": map[string]any{"headers": map[string]any{"Authorization": "Bearer s3cret"}}}}},
					"eventCatalog": []any{map[string]any{"name": "Stop"}, map[string]any{"name": "PreToolUse"}},
					"policy":       map[string]any{"allDisabled": false},
				}
			case "background_tasks":
				use, named := req["tool_use_id"].(string)
				var kept, gone []map[string]any
				for _, task := range foreground {
					if named && task["tool_use_id"] != use {
						kept = append(kept, task)
						continue
					}
					gone = append(gone, task)
				}
				foreground = kept
				if named {
					body = map[string]any{"backgrounded": len(gone) > 0}
				}
				out(map[string]any{"type": "control_response", "response": map[string]any{
					"subtype": "success", "request_id": msg["request_id"], "response": body}})
				for _, task := range gone {
					moved(task)
				}
				continue
			case "cancel_async_message":
				found := false
				for i, m := range held {
					if m["uuid"] == req["message_uuid"] {
						held = append(held[:i], held[i+1:]...)
						found = true
						break
					}
				}
				body = map[string]any{"cancelled": found}
			}
			out(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success", "request_id": msg["request_id"], "response": body}})
		case "control_response":
			// What the collector could find on the disk the moment claude
			// has the answer: the result it writes next is read against it.
			kept, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), dirName, "permits", "*.json"))
			for _, f := range kept {
				b, _ := os.ReadFile(f)
				fmt.Fprintln(logf, "kept before the answer:", string(b))
			}
			out(map[string]any{"type": "user", "message": map[string]any{"content": []any{
				map[string]any{"type": "tool_result", "content": "answered"}}}})
			result()
		case "user":
			text := msg["message"].(map[string]any)["content"].(string)
			if strings.Contains(text, "hold-peer") {
				out(map[string]any{
					"type": "system", "subtype": "peer_message_hold", "state": "held",
					"message_uuid": msg["uuid"], "lane": "stdin", "cause": "no-mode-asserted", "session_class": "bypass",
				})
				continue
			}
			if strings.Contains(text, "dismiss-peer") {
				out(map[string]any{
					"type": "system", "subtype": "peer_message_hold", "state": "dismissed",
					"message_uuid": msg["uuid"], "lane": "stdin",
				})
				continue
			}
			switch text {
			case "slow":
				held = append(held, msg)
				continue
			case "start-busy":
				busy = true
				lifecycle(msg["uuid"], "started")
				out(map[string]any{"type": "user", "uuid": msg["uuid"], "isReplay": true, "message": msg["message"]})
				out(map[string]any{"type": "system", "subtype": "init", "model": model})
				continue
			case "finish-busy":
				busy = false
				lifecycle(msg["uuid"], "started")
				out(map[string]any{"type": "user", "uuid": msg["uuid"], "isReplay": true, "message": msg["message"]})
				for _, h := range held {
					lifecycle(h["uuid"], "started")
					out(map[string]any{"type": "user", "uuid": h["uuid"], "isReplay": true, "message": h["message"]})
					lifecycle(h["uuid"], "completed")
				}
				held = nil
				result()
				lifecycle(msg["uuid"], "completed")
				continue
			case "wake":
				// The message itself is read and answered as any other.
				for _, m := range sleeping {
					shellDone(m)
				}
				sleeping = nil
			case "/clear":
				// /clear starts a fresh conversation id in the same process.
				newSID := os.Getenv("FAKE_CLEAR_SID")
				if newSID == "none" {
					continue
				}
				if newSID == "" {
					newSID = "99999999-8888-4777-8666-555555555555"
				}
				if d, err := time.ParseDuration(os.Getenv("FAKE_CLEAR_DELAY")); err == nil && d > 0 {
					time.Sleep(d)
				}
				lifecycle(msg["uuid"], "queued")
				lifecycle(msg["uuid"], "started")
				out(map[string]any{"type": "system", "subtype": "init", "session_id": newSID, "model": model})
				out(map[string]any{"type": "result", "subtype": "success", "session_id": newSID, "result": ""})
				lifecycle(msg["uuid"], "completed")
				continue
			case "rogue-sid":
				// Simulate a top-level event carrying another session_id outside OpReset.
				rogue := os.Getenv("FAKE_ROGUE_SID")
				if rogue == "" {
					rogue = "77777777-6666-4555-8444-333333333333"
				}
				out(map[string]any{"type": "system", "subtype": "init", "session_id": rogue, "model": model})
				out(map[string]any{"type": "assistant", "session_id": rogue, "message": map[string]any{
					"content": []any{map[string]any{"type": "text", "text": "rogue"}}}})
				continue
			case "/plugins":
				// A command claude runs itself: no echo of the message, only
				// the lifecycle of the command, as claude -p 2.1.282 writes it.
				lifecycle(msg["uuid"], "queued")
				lifecycle(msg["uuid"], "started")
				out(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
					map[string]any{"type": "text", "text": "/plugins isn't available in this environment."}}}})
				result()
				lifecycle(msg["uuid"], "completed")
				continue
			case "news":
				// The turn for the message ends, and claude starts one of its
				// own for the news of a background task: an init, and no
				// lifecycle of any message before it. The turn stays open.
				out(map[string]any{"type": "user", "uuid": msg["uuid"], "message": msg["message"]})
				result()
				out(map[string]any{"type": "system", "subtype": "init", "model": model})
				out(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
					map[string]any{"task_id": text}}})
				continue
			case "fresh":
				// A message queued behind a turn that ends before it can take
				// it: the turn ends with its result, and claude starts a fresh
				// one for the message on its own. The fresh turn stays open.
				for _, h := range held {
					out(map[string]any{"type": "user", "uuid": h["uuid"], "message": h["message"]})
				}
				held = nil
				result()
				out(map[string]any{"type": "command_lifecycle", "command_uuid": msg["uuid"], "state": "started"})
				out(map[string]any{"type": "user", "uuid": msg["uuid"], "message": msg["message"]})
				out(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
					map[string]any{"task_id": text}}})
				continue
			case "ask":
				out(map[string]any{"type": "control_request", "request_id": "cc-1", "request": map[string]any{
					"subtype": "can_use_tool", "tool_name": "AskUserQuestion", "tool_use_id": "toolu_1",
					"input": map[string]any{"questions": []any{map[string]any{"question": "Q"}}}}})
				continue
			case "bash":
				out(map[string]any{"type": "control_request", "request_id": "cc-3", "request": map[string]any{
					"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "toolu_2",
					"input": map[string]any{"command": "git push origin main"}}})
				continue
			case "held-hook":
				out(map[string]any{"type": "control_request", "request_id": "held-hook", "request": map[string]any{
					"subtype": "hook_callback", "callback_id": "prompt-stamp", "input": map[string]any{"hook_event_name": "UserPromptSubmit"}}})
				continue
			case "hook":
				out(map[string]any{"type": "control_request", "request_id": "cc-2", "request": map[string]any{
					"subtype": "unsupported"}})
			case "foreground":
				// A command and a subagent the turn waits on, as claude -p
				// 2.1.283 starts them: the calls, then a task in the
				// foreground for each. The turn stays open.
				out(map[string]any{"type": "user", "uuid": msg["uuid"], "message": msg["message"]})
				out(map[string]any{"type": "assistant", "parent_tool_use_id": nil, "session_id": "s", "message": map[string]any{
					"role": "assistant", "content": []any{
						map[string]any{"type": "tool_use", "id": "toolu_01Fg", "name": "Bash",
							"input": map[string]any{"command": "sleep 30 && echo woke", "description": "Wait thirty seconds"}},
						map[string]any{"type": "tool_use", "id": "toolu_01Ag", "name": "Agent",
							"input": map[string]any{"description": "probe poem", "subagent_type": "general-purpose", "prompt": "write"}}}}})
				foreground = []map[string]any{
					{"task_id": "b7x2k9q1", "tool_use_id": "toolu_01Fg", "task_type": "local_bash", "description": "Wait thirty seconds"},
					{"task_id": "a4f1c2d3", "tool_use_id": "toolu_01Ag", "task_type": "local_agent", "description": "probe poem"},
				}
				out(map[string]any{"type": "system", "subtype": "task_started", "task_id": "b7x2k9q1",
					"tool_use_id": "toolu_01Fg", "description": "Wait thirty seconds", "task_type": "local_bash",
					"is_backgrounded": false, "uuid": NewSessionID(), "session_id": "s"})
				out(map[string]any{"type": "system", "subtype": "task_started", "task_id": "a4f1c2d3",
					"tool_use_id": "toolu_01Ag", "description": "probe poem", "subagent_type": "general-purpose",
					"is_backgrounded": false, "spawn_depth": 1, "task_type": "local_agent", "prompt": "write",
					"uuid": NewSessionID(), "session_id": "s"})
				// A command sent to the background from the start is no call
				// the turn waits on.
				out(map[string]any{"type": "system", "subtype": "task_started", "task_id": "bgfromstart",
					"tool_use_id": "toolu_01Bg", "description": "tail the log", "task_type": "local_bash",
					"is_backgrounded": true, "uuid": NewSessionID(), "session_id": "s"})
				continue
			case "command-ends":
				// The command ends in the foreground with its answer, and
				// claude says nothing of its task.
				for i, task := range foreground {
					if task["task_type"] == "local_bash" {
						out(map[string]any{"type": "user", "parent_tool_use_id": nil, "session_id": "s", "uuid": NewSessionID(),
							"message": map[string]any{"role": "user", "content": []any{map[string]any{
								"tool_use_id": task["tool_use_id"], "type": "tool_result", "content": "woke"}}}})
						foreground = append(foreground[:i], foreground[i+1:]...)
						break
					}
				}
				continue
			case "tasks":
				out(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
					map[string]any{"task_id": "b1", "task_type": "local_bash", "description": "a sleep"}}})
			case "compact", "compact-again", "mode-mid-compact", "compact-done", "boundary":
				switch text {
				case "compact", "compact-again":
					out(map[string]any{"type": "system", "subtype": "status", "status": "compacting"})
				case "mode-mid-compact":
					out(map[string]any{"type": "system", "subtype": "status", "status": nil, "permissionMode": "plan"})
				case "compact-done":
					out(map[string]any{"type": "system", "subtype": "status", "status": nil, "compact_result": "success"})
				case "boundary":
					out(map[string]any{"type": "system", "subtype": "compact_boundary",
						"compact_metadata": map[string]any{"trigger": "manual"}})
				}
				// The step is over once the holder has read this: the list of
				// tasks names the step, and the holder reads in order.
				out(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
					map[string]any{"task_id": text}}})
				continue
			}
			if busy {
				held = append(held, msg)
				lifecycle(msg["uuid"], "queued")
				continue
			}
			acceptLifecycle := os.Getenv("FAKE_ACCEPT_LIFECYCLE") == "1" || strings.HasPrefix(text, "accept:")
			if acceptLifecycle {
				lifecycle(msg["uuid"], "queued")
				lifecycle(msg["uuid"], "started")
			}
			for _, h := range append(held, msg) {
				out(map[string]any{"type": "user", "uuid": h["uuid"], "message": h["message"]})
			}
			held = nil
			switch os.Getenv("FAKE_LIMITS") {
			case "1":
				// As claude -p 2.1.283 tells the limits with an answer.
				out(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{
					"status": "allowed", "rateLimitType": "seven_day", "unifiedWindows": map[string]any{
						"five_hour": map[string]any{"utilization": 0.14, "resetsAt": 1790527800},
						"seven_day": map[string]any{"utilization": 0.265, "resetsAt": 1790874000}}}})
			case "week":
				// As an account with no five-hour window open is told them.
				out(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{
					"status": "allowed", "rateLimitType": "seven_day", "unifiedWindows": map[string]any{
						"seven_day": map[string]any{"utilization": 0.1, "resetsAt": 1790874000}}}})
			case "refused":
				// As claude -p 2.1.283 answers on a token the API refuses.
				const refused = "Failed to authenticate. API Error: 401 OAuth access token is invalid."
				out(map[string]any{"type": "assistant", "error": "authentication_failed", "message": map[string]any{
					"model": "<synthetic>", "content": []any{map[string]any{"type": "text", "text": refused}}}})
				out(map[string]any{"type": "result", "subtype": "success", "is_error": true,
					"api_error_status": 401, "result": refused})
				continue
			}
			out(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
				map[string]any{"type": "text", "text": "ok"}}}})
			result()
			if acceptLifecycle {
				lifecycle(msg["uuid"], "completed")
			}
		}
	}
	return 0
}

type rig struct {
	t    *testing.T
	spec Spec
	log  string
	done chan error
	stop context.CancelFunc
}

func start(t *testing.T, mutate func(*Spec)) *rig {
	t.Helper()
	// Short on purpose: a unix socket path longer than 108 bytes is refused,
	// and a test's own temporary directory is longer than that.
	run, err := os.MkdirTemp("", "hold")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(run) })
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("XDG_STATE_HOME", run+"/state")
	t.Setenv("STREAM_FAKE_CLAUDE", "1")
	logPath := run + "/claude.log"
	t.Setenv("FAKE_LOG", logPath)

	spec := Spec{Name: "demo", Dir: run, SessionID: NewSessionID(), Argv: []string{os.Args[0], "-test.run=^$"}}
	if mutate != nil {
		mutate(&spec)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &rig{t: t, spec: spec, log: logPath, done: make(chan error, 1), stop: cancel}
	go func() { r.done <- Run(ctx, spec) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.done:
		case <-time.After(10 * time.Second):
			t.Error("the holder did not end after its context was cancelled")
		}
	})
	return r
}

func (r *rig) ask(req Request) Reply {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var last error
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		reply, err := Ask(ctx, r.spec.SessionID, req)
		if err == nil {
			return reply
		}
		last = err
	}
	r.t.Fatalf("the holder never answered %s: %v", req.Op, last)
	return Reply{}
}

func (r *rig) state() State {
	r.t.Helper()
	reply := r.ask(Request{Op: OpState})
	if !reply.OK || reply.State == nil {
		r.t.Fatalf("no state: %+v", reply)
	}
	return *reply.State
}

func (r *rig) waitFor(what string, ok func(State) bool) State {
	r.t.Helper()
	var s State
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if s = r.state(); ok(s) {
			return s
		}
	}
	r.t.Fatalf("%s never happened; the state is %+v", what, s)
	return s
}

func (r *rig) summary(ok func(Summary) bool) Summary {
	r.t.Helper()
	var sum Summary
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if got, held := Held(r.spec.SessionID, 0); held && ok(got) {
			return got
		}
		sum, _ = Held(r.spec.SessionID, 0)
	}
	r.t.Fatalf("the state file never caught up: %+v", sum)
	return sum
}

// eventually waits for claude to have read a line carrying what is looked
// for: the holder is done once it has written, claude reads when it gets to it.
func (r *rig) eventually(what string) string {
	r.t.Helper()
	var got string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if got = r.received(); strings.Contains(got, what) {
			return got
		}
	}
	r.t.Fatalf("claude never read %s:\n%s", what, got)
	return got
}

func (r *rig) received() string {
	b, _ := os.ReadFile(r.log)
	return string(b)
}

func TestTheHandshakeIsAnsweredAndTheSessionIsHeld(t *testing.T) {
	r := start(t, nil)
	s := r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	if s.Mode != "default" || s.PID <= 0 || s.Protocol != Protocol {
		t.Fatalf("mode %q, pid %d, protocol %d", s.Mode, s.PID, s.Protocol)
	}
	if s.StartMode != "default" {
		t.Errorf("the mode at the start is %q: a switch would not tell a changed mode from the launched one", s.StartMode)
	}
	sum, held := Held(r.spec.SessionID, s.PID)
	if !held || sum.Name != "demo" {
		t.Fatalf("the state file does not say the session is held: %+v", sum)
	}
	if _, held := Held(r.spec.SessionID, s.PID+1); held {
		t.Error("a claude under another pid was taken for the held one")
	}
}

// A stop from the panel stops the turn and leaves the background agents
// running, as Esc in the terminal does. Claude spares them only for a client
// that said at the greeting it stops a task on its own; without it an
// interrupt, whatever its reason, kills them all with the turn.
func TestTheHandshakeSaysThePanelStopsATaskOnItsOwn(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	for _, line := range strings.Split(r.received(), "\n") {
		var msg struct {
			Type    string         `json:"type"`
			Request map[string]any `json:"request"`
		}
		if json.Unmarshal([]byte(line), &msg) != nil || msg.Type != "control_request" || msg.Request["subtype"] != "initialize" {
			continue
		}
		if msg.Request["perTaskStopAffordance"] != true {
			t.Fatalf("the handshake does not say the panel stops a task on its own, "+
				"and a stop of the turn would kill every background agent: %s", line)
		}
		return
	}
	t.Fatalf("claude was never greeted:\n%s", r.received())
}

// What the session was started with stays with its holder: tmux is
// started from it when the panel that knows the project is down.
func TestTheHolderKeepsWhatTheSessionWasStartedWith(t *testing.T) {
	launched := json.RawMessage(`{"dir":"/srv/proj","session":"demo","configDir":"/home/u/.claude-profiles/work"}`)
	r := start(t, func(s *Spec) { s.Launched = launched })
	s := r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	if string(s.Launched) != string(launched) {
		t.Fatalf("the holder keeps %s", s.Launched)
	}
	raw, err := os.ReadFile(StatePath(r.spec.SessionID))
	if err != nil || strings.Contains(string(raw), "configDir") {
		t.Errorf("what the session was started with reached the state file the collector reads: %s", raw)
	}
}

// claude writes no transcript for a conversation nobody has said a word in:
// the holder knows whether there is one to resume.
func TestTheHolderKnowsWhetherTheConversationIsOnTheDisk(t *testing.T) {
	fresh := start(t, nil)
	if s := fresh.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 }); s.Said {
		t.Fatal("a session nobody has written to reads as a conversation on the disk")
	}
	fresh.ask(Request{Op: OpSend, Text: "hello"})
	if s := fresh.state(); !s.Said {
		t.Error("a message went to claude, and the conversation still reads as unsaid")
	}
	resumed := start(t, func(s *Spec) { s.Resumed = true })
	if s := resumed.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 }); !s.Said {
		t.Error("a resumed conversation reads as one with nothing on the disk")
	}
}

// A fault in answering one request of the panel's or in reading one event
// of claude's costs that request or that event: the session goes on.
func TestAFaultInTheHolderDoesNotEndTheSession(t *testing.T) {
	wasEvent, wasRequest := faultInEvent, faultInRequest
	t.Cleanup(func() { faultInEvent, faultInRequest = wasEvent, wasRequest })
	faultInRequest = func(r Request) {
		if r.Op == OpControl && r.Subtype == "interrupt" {
			panic("a fault in answering the panel")
		}
	}
	faultInEvent = func(ev event) {
		if ev.Subtype == "background_tasks_changed" {
			panic("a fault in reading claude")
		}
	}
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })

	if reply := r.ask(Request{Op: OpControl, Subtype: "interrupt"}); reply.OK || !strings.Contains(reply.Error, "session goes on") {
		t.Errorf("a request the holder failed on was answered %+v", reply)
	}
	r.ask(Request{Op: OpSend, Text: "tasks"})
	r.ask(Request{Op: OpSend, Text: "hello"})
	r.waitFor("the session to go on past both faults", func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
	select {
	case err := <-r.done:
		t.Fatalf("the holder ended on a fault: %v", err)
	default:
	}
}

func TestAMessageWaitsInTheQueueUntilClaudeTakesItUp(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	first := r.ask(Request{Op: OpSend, Text: "slow"})
	if !first.OK || !uuidLike(first.UUID) {
		t.Fatalf("send: %+v", first)
	}
	s := r.state()
	if len(s.Queue) != 1 || s.Queue[0].UUID != first.UUID || !s.Busy {
		t.Fatalf("a message claude has not read is not in the queue: %+v", s)
	}
	r.ask(Request{Op: OpSend, Text: "hello"})
	r.waitFor("the queue to empty", func(s State) bool { return len(s.Queue) == 0 && !s.Busy })
	r.summary(func(s Summary) bool { return s.Queued != nil && len(s.Queued) == 0 })
	if !strings.Contains(r.received(), first.UUID) {
		t.Error("the message went to claude without the id the panel knows it by")
	}
}

// A slash command claude runs itself is never echoed back; the lifecycle
// claude reports for it takes it off the queue, or it would block a switch.
func TestACommandClaudeRunsItselfLeavesTheQueue(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	if reply := r.ask(Request{Op: OpSend, Text: "/plugins"}); !reply.OK {
		t.Fatalf("send: %+v", reply)
	}
	r.waitFor("the command to leave the queue", func(s State) bool { return len(s.Queue) == 0 && !s.Busy })
}

// A turn claude starts on its own keeps the session busy until its result,
// though the turn before it has ended and nobody has sent anything since.
func TestATurnClaudeStartsItselfKeepsTheSessionBusy(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	r.ask(Request{Op: OpSend, Text: "slow"})
	r.ask(Request{Op: OpSend, Text: "fresh"})
	s := r.waitFor("the fresh turn", func(s State) bool { return len(s.Tasks) == 1 && s.Tasks[0].ID == "fresh" })
	if !s.Busy {
		t.Fatalf("the session answering a message it took from the queue reads as free: %+v", s)
	}
	if len(s.Queue) != 0 {
		t.Errorf("the message the fresh turn took is still in the queue: %+v", s.Queue)
	}
	r.ask(Request{Op: OpSend, Text: "hello"})
	r.waitFor("the end of the turn", func(s State) bool { return !s.Busy && len(s.Queue) == 0 })
}

// The news of a background task starts a turn claude begins by itself, with
// nothing but its init to say so: the session is busy until its result.
func TestATurnForTheNewsOfABackgroundTaskKeepsTheSessionBusy(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	r.ask(Request{Op: OpSend, Text: "news"})
	s := r.waitFor("the turn for the news", func(s State) bool { return len(s.Tasks) == 1 && s.Tasks[0].ID == "news" })
	if !s.Busy {
		t.Fatalf("the session answering the news of a background task reads as free: %+v", s)
	}
	r.ask(Request{Op: OpSend, Text: "hello"})
	r.waitFor("the end of the turn", func(s State) bool { return !s.Busy })
}

func TestAQuestionWaitsForAPersonAndTheAnswerReachesClaude(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	r.ask(Request{Op: OpSend, Text: "ask"})
	s := r.waitFor("the question", func(s State) bool { return len(s.Pending) == 1 })
	p := s.Pending[0]
	if p.Tool != "AskUserQuestion" || p.ToolUseID != "toolu_1" || !strings.Contains(string(p.Input), `"Q"`) {
		t.Fatalf("the question is not what claude asked: %+v", p)
	}
	// The file follows the socket by a write: a collector reads it every few
	// seconds, and what matters is that it gets there.
	sum := r.summary(func(s Summary) bool { return len(s.Waiting) == 1 })
	if sum.Waiting[0] != "AskUserQuestion" || len(sum.WaitingUses) != 1 || sum.WaitingUses[0] != "toolu_1" {
		t.Fatalf("the state file does not say what the session waits on: %+v", sum)
	}
	answer := json.RawMessage(`{"behavior":"allow","updatedInput":{"answers":{"Q":"Blue"}}}`)
	if reply := r.ask(Request{Op: OpRespond, RequestID: p.RequestID, Response: answer}); !reply.OK {
		t.Fatalf("respond: %+v", reply)
	}
	r.waitFor("the question to go", func(s State) bool { return len(s.Pending) == 0 })
	if got := r.eventually(`"Blue"`); !strings.Contains(got, `"request_id":"cc-1"`) {
		t.Fatalf("the answer did not reach claude:\n%s", got)
	}
	if _, err := os.Stat(PermitsPath(r.spec.SessionID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an answered question is kept as a permission: %v", err)
	}
}

// An answer to a permission is kept for the feed, and kept before claude has
// it: the collector parses the result once, and a result it read before the
// answer was kept would stay without its card. What the call was about is not
// kept — the transcript has it.
func TestAnAnswerToAPermissionIsKeptBeforeClaudeHasIt(t *testing.T) {
	cases := []struct {
		name, answer, kept string
	}{
		{"once", `{"behavior":"allow","updatedInput":{"command":"git push origin main"}}`,
			`[{"use":"toolu_2","tool":"Bash","decision":"allow"}]`},
		{"for good", `{"behavior":"allow","updatedInput":{},"updatedPermissions":[{"type":"addRules","destination":"session"}]}`,
			`[{"use":"toolu_2","tool":"Bash","decision":"allow","lasting":true}]`},
		{"refused", `{"behavior":"deny","message":"refused from the panel"}`,
			`[{"use":"toolu_2","tool":"Bash","decision":"deny"}]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := start(t, nil)
			r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
			r.ask(Request{Op: OpSend, Text: "bash"})
			s := r.waitFor("the permission", func(s State) bool { return len(s.Pending) == 1 })
			if reply := r.ask(Request{Op: OpRespond, RequestID: s.Pending[0].RequestID, Response: json.RawMessage(c.answer)}); !reply.OK {
				t.Fatalf("respond: %+v", reply)
			}
			if got := r.eventually("kept before the answer:"); !strings.Contains(got, "kept before the answer: "+c.kept) {
				t.Fatalf("the answer was not on the disk when claude got it:\n%s", got)
			}
			raw, err := os.ReadFile(PermitsPath(r.spec.SessionID))
			if err != nil || string(raw) != c.kept {
				t.Errorf("kept %s (%v), want %s", raw, err, c.kept)
			}
		})
	}
}

// An answer that never reached claude is not kept: the call it was for gets a
// result of its own later — an interruption — and a card would say allowed.
func TestAnAnswerClaudeNeverGotIsNotKept(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	h := &Holder{
		spec:  Spec{SessionID: NewSessionID()},
		stdin: brokenPipe{},
		state: State{Pending: []Pending{{RequestID: "cc-9", Tool: "Bash", ToolUseID: "toolu_9"}}},
	}
	if err := h.keepPermit(Permit{Use: "toolu_8", Tool: "Read", Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	if err := h.respond("cc-9", json.RawMessage(`{"behavior":"allow","updatedInput":{}}`)); err == nil {
		t.Fatal("an answer that never went out was reported sent")
	}
	raw, err := os.ReadFile(PermitsPath(h.spec.SessionID))
	if err != nil || string(raw) != `[{"use":"toolu_8","tool":"Read","decision":"allow"}]` {
		t.Errorf("the answer claude never got is kept, or took another with it: %s %v", raw, err)
	}
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }
func (brokenPipe) Close() error              { return nil }

func TestAQueuedFileKeepsItsPathInTheHolderState(t *testing.T) {
	dir := t.TempDir()
	input, err := os.Create(filepath.Join(dir, "input.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = input.Close() })
	h := &Holder{stdin: input, statePath: filepath.Join(dir, "state.json")}
	const text = "inspect this\n/srv/files/shot.png"
	reply := h.do(Request{Op: OpSend, Text: text})
	if !reply.OK {
		t.Fatalf("send: %+v", reply)
	}
	state := h.do(Request{Op: OpState}).State
	if len(state.Queue) != 1 || state.Queue[0].Text != text {
		t.Fatalf("the waiting input lost its file path: %+v", state.Queue)
	}
	raw, err := os.ReadFile(h.statePath)
	if err != nil {
		t.Fatal(err)
	}
	var sum Summary
	if err := json.Unmarshal(raw, &sum); err != nil {
		t.Fatal(err)
	}
	if len(sum.Queued) != 1 || sum.Queued[0].Fingerprint != Fingerprint(text) || strings.Contains(string(raw), "inspect this") {
		t.Fatalf("the summary lost the full input's identity or exposed its words: %s", raw)
	}
}

// A message taken back from claude's queue leaves the holder's queue too: it
// will never be read, and a queue that kept it would block a switch for good.
func TestAMessageTakenBackLeavesTheQueue(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	const id = "11111111-2222-4333-8444-555555555555"
	if reply := r.ask(Request{Op: OpSend, Text: "slow", UUID: id}); !reply.OK || reply.UUID != id {
		t.Fatalf("send: %+v", reply)
	}
	sum := r.summary(func(s Summary) bool { return len(s.Queued) == 1 })
	if q := sum.Queued[0]; q.MessageID != id || q.Fingerprint != Fingerprint("slow") || q.Since.IsZero() {
		t.Fatalf("the collector cannot identify the waiting message: %+v", q)
	}
	reply := r.ask(Request{Op: OpControl, Subtype: "cancel_async_message", Fields: map[string]any{"message_uuid": id}})
	if !reply.OK || !strings.Contains(string(reply.Response), `"cancelled":true`) {
		t.Fatalf("cancel: %+v", reply)
	}
	if s := r.state(); len(s.Queue) != 0 {
		t.Errorf("a message claude took back is still in the holder's queue: %+v", s.Queue)
	}
	r.summary(func(s Summary) bool { return s.Queued != nil && len(s.Queued) == 0 })
	raw, err := os.ReadFile(WithdrawnPath(r.spec.SessionID))
	if err != nil || !strings.Contains(string(raw), Fingerprint("slow")) || strings.Contains(string(raw), "slow") {
		t.Errorf("the message taken back is not marked for the feed by its fingerprint alone: %v %s", err, raw)
	}
	again := r.ask(Request{Op: OpControl, Subtype: "cancel_async_message", Fields: map[string]any{"message_uuid": id}})
	if !again.OK || !strings.Contains(string(again.Response), `"cancelled":false`) {
		t.Errorf("a message no longer queued was reported taken back: %+v", again)
	}
}

func TestAnAnswerToNothingIsRefused(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	reply := r.ask(Request{Op: OpRespond, RequestID: "cc-9", Response: json.RawMessage(`{"behavior":"allow"}`)})
	if reply.OK {
		t.Fatal("an answer to a request nobody made went through")
	}
	if strings.Contains(r.received(), "cc-9") {
		t.Error("an answer to nothing reached claude")
	}
}

func TestOnlyTheListedControlsArePassedOn(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	if reply := r.ask(Request{Op: OpControl, Subtype: "end_session"}); reply.OK {
		t.Fatal("a request off the list was passed on")
	}
	if strings.Contains(r.received(), "end_session") {
		t.Fatal("a request off the list reached claude")
	}
	reply := r.ask(Request{Op: OpControl, Subtype: "interrupt"})
	if !reply.OK || !strings.Contains(string(reply.Response), "still_queued") {
		t.Fatalf("interrupt: %+v", reply)
	}
	r.ask(Request{Op: OpControl, Subtype: "set_model", Fields: map[string]any{"model": "sonnet"}})
	r.waitFor("the model to change", func(s State) bool { return s.Model == "sonnet" })
}

// A model and an effort chosen on the stream are remembered as they were chosen:
// the other side of a switch is started with them, and the id claude resolves
// a model to has lost its context window.
func TestAPickedModelAndEffortAreRemembered(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	if s := r.state(); s.Picked != "" || s.Effort != "" {
		t.Fatalf("a session that picked nothing remembers %q / %q", s.Picked, s.Effort)
	}
	r.ask(Request{Op: OpSend, Text: "/model opus[1m]"})
	r.ask(Request{Op: OpSend, Text: "/effort high"})
	r.ask(Request{Op: OpSend, Text: "tell me about /model sonnet"})
	r.waitFor("the choice", func(s State) bool { return s.Picked == "opus[1m]" && s.Effort == "high" && !s.Busy })
	r.ask(Request{Op: OpControl, Subtype: "set_model", Fields: map[string]any{"model": "haiku"}})
	if s := r.state(); s.Picked != "haiku" {
		t.Errorf("a model set by a control request is not remembered: %q", s.Picked)
	}
	raw, err := os.ReadFile(StatePath(r.spec.SessionID))
	if err != nil || !strings.Contains(string(raw), `"effort":"high"`) {
		t.Errorf("the state file does not carry the effort for the collector: %s", raw)
	}
}

// A mode set from the panel is in the state the moment claude accepts it: the
// picker shows the new one without waiting for claude's own event about it.
func TestAModeSetByTheRequestIsInTheStateAtOnce(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	reply := r.ask(Request{Op: OpControl, Subtype: "set_permission_mode", Fields: map[string]any{"mode": "plan"}})
	if !reply.OK {
		t.Fatalf("set_permission_mode: %+v", reply)
	}
	if s := r.state(); s.Mode != "plan" {
		t.Errorf("the mode after the request is %q", s.Mode)
	}
	raw, err := os.ReadFile(StatePath(r.spec.SessionID))
	if err != nil || !strings.Contains(string(raw), `"mode":"plan"`) {
		t.Errorf("the state file does not carry the mode for the collector: %s", raw)
	}
}

// /clear on the stream starts a new conversation inside the same claude
// process; the holder follows the new id with its socket, state file and
// subsequent sends, and delivers the reset intent to the new context.
func TestResetFollowsNewConversationIDAndDeliversIntent(t *testing.T) {
	const nextSID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	t.Setenv("FAKE_CLEAR_SID", nextSID)
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	oldSID := r.spec.SessionID
	oldPID := r.state().PID

	// Put per-conversation state in flight before reset to verify it clears.
	r.ask(Request{Op: OpSend, Text: "tasks"})
	r.waitFor("background task and idle", func(s State) bool { return len(s.Tasks) > 0 && !s.Busy })

	reply := r.ask(Request{Op: OpReset, Text: "Continue from the saved handoff."})
	if !reply.OK || reply.SessionID != nextSID {
		t.Fatalf("reset reply = %+v, want OK with sessionId %s", reply, nextSID)
	}

	// The old socket and state file are gone; the new ones answer for the same PID.
	if _, err := os.Stat(SocketPath(oldSID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old socket stayed after reset: %v", err)
	}
	if _, err := os.Stat(StatePath(oldSID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old state file stayed after reset: %v", err)
	}
	st, err := Ask(context.Background(), nextSID, Request{Op: OpState})
	if err != nil || !st.OK || st.State == nil {
		t.Fatalf("new socket did not answer OpState: %+v %v", st, err)
	}
	if st.State.SessionID != nextSID || st.State.PID != oldPID || st.State.Name != r.spec.Name {
		t.Errorf("new state = %+v, want sessionId=%s pid=%d name=%s", st.State, nextSID, oldPID, r.spec.Name)
	}
	if len(st.State.Pending) != 0 || len(st.State.Foreground) != 0 || st.State.Compacting != nil {
		t.Errorf("per-conversation state survived reset: pending=%+v fg=%+v compacting=%v",
			st.State.Pending, st.State.Foreground, st.State.Compacting)
	}

	// HeldByPID and OneShot recognize the live process even though its startup
	// cmdline still carries the original --session-id.
	held, ok := HeldByPID(oldPID)
	if !ok || held.SessionID != nextSID {
		t.Errorf("HeldByPID(%d) = (%+v, %v), want %s", oldPID, held, ok, nextSID)
	}
	if OneShot(oldPID, []string{"claude", "-p", "--session-id", oldSID}) {
		t.Error("cleared stream process was misclassified as a one-shot")
	}

	// Both /clear and the intent reached claude, with the intent tagged with nextSID.
	got := r.eventually("Continue from the saved handoff.")
	var sawClear, sawIntent bool
	for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil || m["type"] != "user" {
			continue
		}
		msg, _ := m["message"].(map[string]any)
		content, _ := msg["content"].(string)
		if content == "/clear" && m["session_id"] == oldSID {
			sawClear = true
		}
		if content == "Continue from the saved handoff." && m["session_id"] == nextSID {
			sawIntent = true
		}
	}
	if !sawClear || !sawIntent {
		t.Fatalf("expected /clear on %s and intent on %s, got:\n%s", oldSID, nextSID, got)
	}

	// A follow-up message on the new socket reaches claude tagged with nextSID.
	follow, err := Ask(context.Background(), nextSID, Request{Op: OpSend, Text: "after reset"})
	if err != nil || !follow.OK {
		t.Fatalf("send on new socket: %+v %v", follow, err)
	}
	got = r.eventually("after reset")
	if !strings.Contains(got, `"session_id":"`+nextSID+`"`) {
		t.Errorf("follow-up message did not carry new session_id:\n%s", got)
	}
	if st.State.SwitchedFrom != oldSID {
		t.Errorf("SwitchedFrom = %q, want %q", st.State.SwitchedFrom, oldSID)
	}
}

func TestSendRefusesClearingCommandsAndPointsToReset(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	oldSID := r.spec.SessionID
	for _, cmd := range []string{"/clear", "/new", "/reset", "/clear now", "  /reset  "} {
		rep := r.ask(Request{Op: OpSend, Text: cmd})
		if rep.OK {
			t.Errorf("OpSend(%q) succeeded, want refusal", cmd)
		}
		if !strings.Contains(rep.Error, "Reset context") {
			t.Errorf("OpSend(%q) error = %q, want pointer to Reset context", cmd, rep.Error)
		}
	}
	if got := r.received(); strings.Contains(got, "/clear") || strings.Contains(got, "/new") || strings.Contains(got, "/reset") {
		t.Fatalf("a refused clearing command reached claude:\n%s", got)
	}
	if s := r.state(); s.SessionID != oldSID {
		t.Fatalf("session switched to %s after refused sends", s.SessionID)
	}
}

func TestUnexpectedSessionIDOutsideResetDoesNotSwitchOrWipeState(t *testing.T) {
	const rogueSID = "77777777-6666-4555-8444-333333333333"
	t.Setenv("FAKE_ROGUE_SID", rogueSID)
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	oldSID := r.spec.SessionID

	// Put a pending permission and Said=true in state before the rogue event arrives.
	r.ask(Request{Op: OpSend, Text: "bash"})
	r.waitFor("pending bash permission", func(s State) bool { return len(s.Pending) == 1 && s.Said })

	r.ask(Request{Op: OpSend, Text: "rogue-sid"})
	r.eventually("rogue-sid")
	time.Sleep(40 * time.Millisecond)

	if _, err := os.Stat(SocketPath(rogueSID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("holder unexpectedly opened socket for rogue session id %s: %v", rogueSID, err)
	}
	st := r.state()
	if st.SessionID != oldSID {
		t.Fatalf("holder switched outside reset to %s, want %s", st.SessionID, oldSID)
	}
	if len(st.Pending) != 1 || !st.Said {
		t.Fatalf("rogue session_id wiped holder state: pending=%d said=%v", len(st.Pending), st.Said)
	}
}

func TestResetDeadlinesNestAndLateSwitchStillHealsAndDeliversIntent(t *testing.T) {
	// Verify deadline nesting: OpReset wait covers forced interrupt + resetWait + resetSettleWait.
	if got, min := requestWait(Request{Op: OpReset}), controlWait+resetWait+resetSettleWait; got <= min {
		t.Fatalf("requestWait(OpReset) = %s, must exceed forced reset sum %s", got, min)
	}

	const nextSID = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	t.Setenv("FAKE_CLEAR_SID", nextSID)
	t.Setenv("FAKE_CLEAR_DELAY", "80ms")

	oldWait := resetWait
	resetWait = 30 * time.Millisecond
	t.Cleanup(func() { resetWait = oldWait })

	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	oldSID := r.spec.SessionID
	if err := KeepOwner("late-child", SessionOwner{Name: r.spec.Name, Conversation: oldSID}); err != nil {
		t.Fatal(err)
	}
	if err := KeepOpened("process-late", OpenedSession{
		SessionOwner: SessionOwner{Name: "lead", Conversation: "12121212-3434-4567-89ab-cdef01234567"},
		Session:      r.spec.Name,
		SessionID:    oldSID,
		Agent:        "claude",
	}); err != nil {
		t.Fatal(err)
	}

	// OpReset times out waiting for claude to switch.
	rep := r.ask(Request{Op: OpReset, Text: "Late handoff intent"})
	if rep.OK {
		t.Fatalf("expected timeout on slow /clear, got %+v", rep)
	}

	// When claude switches late, the holder still follows nextSID, records
	// SwitchedFrom, transfers host opening records, and sends the intent.
	deadline := time.Now().Add(3 * time.Second)
	for {
		st, err := Ask(context.Background(), nextSID, Request{Op: OpState})
		if err == nil && st.OK && st.State != nil && st.State.SessionID == nextSID {
			if st.State.SwitchedFrom != oldSID {
				t.Errorf("SwitchedFrom = %q, want %q", st.State.SwitchedFrom, oldSID)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("holder did not switch to %s after late /clear", nextSID)
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.eventually("Late handoff intent")
	if got := OwnerOf("late-child"); got.Conversation != nextSID {
		t.Errorf("late-child owner = %+v, want conversation %s", got, nextSID)
	}
	if got := OpenedOf("process-late"); got.SessionID != nextSID {
		t.Errorf("process-late opening record = %+v, want sessionId %s", got, nextSID)
	}
}

func TestLateResetWindowExpiresClearsPendingAndRefusesStackedReset(t *testing.T) {
	// The late-switch window must end strictly before the service's 5m restartGrace.
	if resetWait+resetLateWait >= 5*time.Minute {
		t.Fatalf("resetWait (%s) + resetLateWait (%s) must end before 5m restartGrace", resetWait, resetLateWait)
	}

	const rogueSID = "77777777-6666-4555-8444-333333333333"
	t.Setenv("FAKE_CLEAR_SID", "none")
	t.Setenv("FAKE_ROGUE_SID", rogueSID)

	oldWait, oldLate := resetWait, resetLateWait
	resetWait = 20 * time.Millisecond
	resetLateWait = 50 * time.Millisecond
	t.Cleanup(func() {
		resetWait = oldWait
		resetLateWait = oldLate
	})

	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	oldSID := r.spec.SessionID

	// 1. First OpReset times out waiting on /clear; late-switch window is now armed.
	rep := r.ask(Request{Op: OpReset, Text: "Stale late intent"})
	if rep.OK {
		t.Fatalf("expected timeout on silent /clear, got %+v", rep)
	}

	// 2. While armed, a second OpReset is refused rather than stacked.
	stacked := r.ask(Request{Op: OpReset, Text: "Stacked intent"})
	if stacked.OK || !strings.Contains(stacked.Error, "a reset is still pending") {
		t.Fatalf("stacked OpReset = %+v, want refusal with 'a reset is still pending'", stacked)
	}

	// 3. Wait for the late-switch window to expire and verify the holder logged it.
	logPath := LogPath(oldSID)
	deadline := time.Now().Add(2 * time.Second)
	for {
		raw, _ := os.ReadFile(logPath)
		if strings.Contains(string(raw), "late reset window expired") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("holder never logged late reset expiry; log:\n%s", raw)
		}
		time.Sleep(15 * time.Millisecond)
	}

	// 4. After expiry, foreign session_id events neither switch nor send the stale intent,
	// and the same foreign id is logged only once across multiple events.
	r.ask(Request{Op: OpSend, Text: "rogue-sid"})
	r.eventually("rogue-sid")
	r.ask(Request{Op: OpSend, Text: "rogue-sid"})
	time.Sleep(40 * time.Millisecond)

	if _, err := os.Stat(SocketPath(rogueSID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired reset still switched to rogue session %s: %v", rogueSID, err)
	}
	if st := r.state(); st.SessionID != oldSID {
		t.Fatalf("SessionID = %s after expired reset, want %s", st.SessionID, oldSID)
	}
	if got := r.received(); strings.Contains(got, "Stale late intent") {
		t.Fatalf("stale intent was delivered after late reset expiry:\n%s", got)
	}
	logRaw, _ := os.ReadFile(logPath)
	if count := strings.Count(string(logRaw), "ignoring unexpected session_id "+rogueSID); count != 1 {
		t.Errorf("foreign session_id %s logged %d times, want 1:\n%s", rogueSID, count, logRaw)
	}

	// 5. After expiry, a new OpReset is no longer refused as pending (times out on resetWait).
	after := r.ask(Request{Op: OpReset, Force: true})
	if strings.Contains(after.Error, "a reset is still pending") {
		t.Fatalf("OpReset after expiry still refused as pending: %+v", after)
	}
}

func TestARequestThePanelDoesNotServeIsRefusedAtOnce(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	r.ask(Request{Op: OpSend, Text: "hook"})
	// claude reads the refusal after it has finished the turn it was sent in,
	// so what is waited for is the refusal itself, not the end of the turn.
	got := r.eventually(`"request_id":"cc-2"`)
	if !strings.Contains(got, `"subtype":"error"`) {
		t.Fatalf("a hook request was left unanswered, which hangs the turn:\n%s", got)
	}
	if s := r.state(); len(s.Pending) != 0 {
		t.Fatalf("a hook request was put before a person: %+v", s.Pending)
	}
}

// foregroundCalls waits for the fake claude to have started its command and
// its subagent in the foreground.
func (r *rig) foregroundCalls() State {
	r.t.Helper()
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	r.ask(Request{Op: OpSend, Text: "foreground"})
	s := r.waitFor("the calls in the foreground", func(s State) bool { return len(s.Foreground) == 2 })
	if s.Foreground[0].ToolUseID != "toolu_01Fg" || s.Foreground[1].ToolUseID != "toolu_01Ag" ||
		s.Foreground[1].Type != "local_agent" {
		r.t.Fatalf("the calls in the foreground are %+v", s.Foreground)
	}
	return s
}

// backgroundRequests are the background_tasks requests that reached claude,
// as the lines it read.
func (r *rig) backgroundRequests() []map[string]any {
	var got []map[string]any
	for _, line := range strings.Split(r.received(), "\n") {
		var msg struct {
			Type    string         `json:"type"`
			Request map[string]any `json:"request"`
		}
		if json.Unmarshal([]byte(line), &msg) == nil && msg.Type == "control_request" &&
			msg.Request["subtype"] == "background_tasks" {
			got = append(got, msg.Request)
		}
	}
	return got
}

// A call the turn waits on is moved to the background by the id of its
// tool_use block, as Ctrl+B moves it in the terminal: claude says it moved
// it, the call leaves the foreground and joins the background tasks, and the
// other call stays where it was.
func TestACallInTheForegroundGoesToTheBackgroundByItsUse(t *testing.T) {
	r := start(t, nil)
	r.foregroundCalls()

	reply := r.ask(Request{Op: OpControl, Subtype: "background_tasks", Fields: map[string]any{"tool_use_id": "toolu_01Fg"}})
	if !reply.OK || !strings.Contains(string(reply.Response), `"backgrounded":true`) {
		t.Fatalf("the move was answered %+v, %s", reply, reply.Response)
	}
	s := r.waitFor("the command in the background", func(s State) bool {
		return len(s.Foreground) == 1 && len(s.Tasks) == 1
	})
	if s.Foreground[0].ToolUseID != "toolu_01Ag" || s.Tasks[0].ID != "b7x2k9q1" {
		t.Fatalf("foreground %+v, background %+v", s.Foreground, s.Tasks)
	}
	got := r.backgroundRequests()
	if len(got) != 1 || got[0]["tool_use_id"] != "toolu_01Fg" || len(got[0]) != 2 {
		t.Fatalf("claude read %v", got)
	}

	// A call that is no longer in the foreground is answered as claude
	// answers it: nothing was moved.
	again := r.ask(Request{Op: OpControl, Subtype: "background_tasks", Fields: map[string]any{"tool_use_id": "toolu_01Fg"}})
	if !again.OK || !strings.Contains(string(again.Response), `"backgrounded":false`) {
		t.Fatalf("a call moved already was answered %+v, %s", again, again.Response)
	}
}

// With no call named, every call in the foreground goes, the subagent as well
// as the command: Ctrl+B semantics.
func TestEveryCallInTheForegroundGoesWhenNoneIsNamed(t *testing.T) {
	r := start(t, nil)
	r.foregroundCalls()
	if reply := r.ask(Request{Op: OpControl, Subtype: "background_tasks"}); !reply.OK {
		t.Fatalf("the move was answered %+v", reply)
	}
	r.waitFor("no call left in the foreground", func(s State) bool { return len(s.Foreground) == 0 })
	if got := r.backgroundRequests(); len(got) != 1 || len(got[0]) != 1 {
		t.Fatalf("claude read %v, where a request naming no call was sent", got)
	}
}

// A call leaves the foreground by its answer, whatever claude says of the
// task behind it, and a turn that ended waits on no call at all.
func TestACallLeavesTheForegroundWithItsAnswerOrItsTurn(t *testing.T) {
	r := start(t, nil)
	r.foregroundCalls()
	r.ask(Request{Op: OpSend, Text: "command-ends"})
	s := r.waitFor("the command answered", func(s State) bool { return len(s.Foreground) == 1 })
	if s.Foreground[0].ToolUseID != "toolu_01Ag" {
		t.Fatalf("the answered command stayed in the foreground: %+v", s.Foreground)
	}
	r.ask(Request{Op: OpSend, Text: "hello"})
	r.waitFor("the end of the turn", func(s State) bool { return !s.Busy && len(s.Foreground) == 0 })
}

// The holder passes on one call by its id, or none; anything else riding
// along is refused before claude reads it.
func TestBackgroundTasksPassesOnACallOrNothing(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	for _, fields := range []map[string]any{
		{"tool_use_id": "toolu_01Fg", "task_id": "b7x2k9q1"},
		{"tool_use_id": 7},
		{"tool_use_id": ""},
		{"task_id": "b7x2k9q1"},
	} {
		if reply := r.ask(Request{Op: OpControl, Subtype: "background_tasks", Fields: fields}); reply.OK {
			t.Errorf("%v was passed on", fields)
		}
	}
	if got := r.backgroundRequests(); len(got) != 0 {
		t.Fatalf("claude read %v", got)
	}
}

// A request that is not on the list is refused in the words an older holder
// uses: the executor reads them to tell the person to restart the session.
func TestARequestOffTheListIsRefusedInTheWordsOfOlderHolders(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	reply := r.ask(Request{Op: OpControl, Subtype: "end_session"})
	if reply.OK || reply.Error != `"end_session" is not a request the panel passes on` {
		t.Fatalf("a request off the list was answered %+v", reply)
	}
}

func TestBackgroundTasksFollowTheStream(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	r.ask(Request{Op: OpSend, Text: "tasks"})
	s := r.waitFor("the task list", func(s State) bool { return len(s.Tasks) == 1 })
	if s.Tasks[0].ID != "b1" {
		t.Fatalf("tasks: %+v", s.Tasks)
	}
	r.summary(func(s Summary) bool { return s.Tasks == 1 })
}

// step sends a message the fake claude answers with events and no turn, and
// waits until the holder has read them.
func (r *rig) step(text string) State {
	r.t.Helper()
	r.ask(Request{Op: OpSend, Text: text})
	return r.waitFor(text, func(s State) bool { return len(s.Tasks) == 1 && s.Tasks[0].ID == text })
}

func (r *rig) compacting() time.Time {
	r.t.Helper()
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	s := r.step("compact")
	if s.Compacting == nil {
		r.t.Fatal("a compaction claude reported is not in the state")
	}
	return *s.Compacting
}

// Claude repeats "compacting" every half a minute while it compacts; the
// clock of the compaction runs from the first report, not the last one.
func TestACompactionIsTimedFromItsFirstReport(t *testing.T) {
	r := start(t, nil)
	began := r.compacting()
	time.Sleep(20 * time.Millisecond)
	s := r.step("compact-again")
	if s.Compacting == nil || !s.Compacting.Equal(began) {
		t.Fatalf("the repeated report moved the start of the compaction: %v, then %v", began, s.Compacting)
	}
}

// A change of mode comes as a status too, with no status in it; it is not the
// end of a compaction that is running.
func TestAChangeOfModeDoesNotEndACompaction(t *testing.T) {
	r := start(t, nil)
	began := r.compacting()
	s := r.step("mode-mid-compact")
	if s.Mode != "plan" {
		t.Errorf("the mode reported during the compaction was not taken: %q", s.Mode)
	}
	if s.Compacting == nil || !s.Compacting.Equal(began) {
		t.Fatalf("a change of mode ended the compaction: %v", s.Compacting)
	}
}

// The end of a compaction is a status with its outcome; the state file says
// a compaction runs while it runs, and says nothing of it after.
func TestTheEndOfACompactionIsReported(t *testing.T) {
	r := start(t, nil)
	r.compacting()
	r.summary(func(s Summary) bool { return s.Compacting != nil })
	if s := r.step("compact-done"); s.Compacting != nil {
		t.Fatalf("the compaction is still running after claude reported its end: %v", s.Compacting)
	}
	r.summary(func(s Summary) bool { return s.Compacting == nil })
}

func TestTheBoundaryOfACompactionEndsIt(t *testing.T) {
	r := start(t, nil)
	r.compacting()
	if s := r.step("boundary"); s.Compacting != nil {
		t.Fatalf("the compaction is still running after its boundary: %v", s.Compacting)
	}
}

// A compaction interrupted ends with the turn, and claude reports nothing
// else about it.
func TestAnEndedTurnEndsTheCompaction(t *testing.T) {
	r := start(t, nil)
	r.compacting()
	r.ask(Request{Op: OpSend, Text: "hi"})
	if s := r.waitFor("the end of the turn", func(s State) bool { return !s.Busy }); s.Compacting != nil {
		t.Fatalf("the compaction outlived the turn: %v", s.Compacting)
	}
}

// The state cannot say the opening message went: it is the same once the
// handshake is answered and once the opening turn has ended, so the test waits
// for claude to have read the message. A conversation that goes on gets it the
// same way as a new one: it is what a restart that goes on comes back with.
func TestTheOpeningMessageIsSentAfterTheHandshake(t *testing.T) {
	text := action.PanelMessage(action.PanelSessionNote, "start with the tests\nthen read the handoff")
	for _, resumed := range []bool{false, true} {
		t.Run(fmt.Sprintf("resumed=%v", resumed), func(t *testing.T) {
			r := start(t, func(s *Spec) { s.Intent = text; s.Resumed = resumed })
			got := r.eventually("start with the tests")
			init, intent := strings.Index(got, `"initialize"`), strings.Index(got, "start with the tests")
			if init < 0 || intent < 0 || intent < init {
				t.Fatalf("the opening message did not follow the handshake:\n%s", got)
			}
			var prompt struct {
				Message struct{ Content string }
			}
			for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
				if !strings.Contains(line, "start with the tests") {
					continue
				}
				if err := json.Unmarshal([]byte(line), &prompt); err != nil {
					t.Fatal(err)
				}
			}
			if prompt.Message.Content != text {
				t.Fatalf("the opening panel prompt changed in delivery: %q", prompt.Message.Content)
			}
			r.waitFor("the opening message to be read", func(s State) bool { return s.Said && len(s.Queue) == 0 })
		})
	}
}

// A project that has Remote Control on gets it on the stream too: the holder
// asks for it once claude has answered the handshake, before the first message.
func TestRemoteControlIsSwitchedOnAfterTheHandshake(t *testing.T) {
	r := start(t, func(s *Spec) { s.RemoteControl = true; s.Intent = "start with the tests" })
	got := r.eventually("start with the tests")
	init := strings.Index(got, `"initialize"`)
	remote := strings.Index(got, `"remote_control"`)
	intent := strings.Index(got, "start with the tests")
	if init < 0 || remote < init || intent < remote || !strings.Contains(got, `"enabled":true`) {
		t.Fatalf("remote control was not asked for between the handshake and the first message:\n%s", got)
	}
}

// Remote Control is switched on and off from the panel with one field.
func TestRemoteControlIsSwitchedWithItsOneField(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	for _, on := range []bool{true, false} {
		if reply := r.ask(Request{Op: OpControl, Subtype: "remote_control", Fields: map[string]any{"enabled": on}}); !reply.OK {
			t.Fatalf("remote control %v was refused: %s", on, reply.Error)
		}
	}
	if got := r.received(); !strings.Contains(got, `"enabled":false`) {
		t.Errorf("claude was not asked to switch remote control off:\n%s", got)
	}
}

func TestTheStateFileKeepsNoWordsOfTheConversation(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	r.ask(Request{Op: OpSend, Text: "slow"})
	r.ask(Request{Op: OpSend, Text: "ask"})
	r.waitFor("the question", func(s State) bool { return len(s.Pending) == 1 })
	raw, err := os.ReadFile(StatePath(r.spec.SessionID))
	if err != nil {
		t.Fatal(err)
	}
	for _, words := range []string{"slow", `"Q"`, "questions"} {
		if strings.Contains(string(raw), words) {
			t.Errorf("the state file carries %q from the conversation: %s", words, raw)
		}
	}
}

func TestClosingEndsTheSessionAndLeavesNothingBehind(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	if reply := r.ask(Request{Op: OpClose}); !reply.OK {
		t.Fatalf("close: %+v", reply)
	}
	select {
	case err := <-r.done:
		r.done <- err
		if err != nil {
			t.Fatalf("the holder ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("closing did not end the session")
	}
	for _, path := range []string{SocketPath(r.spec.SessionID), StatePath(r.spec.SessionID), LogPath(r.spec.SessionID)} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left behind", path)
		}
	}
	if _, held := Held(r.spec.SessionID, 0); held {
		t.Error("an ended session is still reported held")
	}
}

func TestOneConversationHasOneHolder(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	second := make(chan error, 1)
	go func() { second <- Run(ctx, r.spec) }()
	select {
	case err := <-second:
		if err == nil || !strings.Contains(err.Error(), "already held") {
			t.Fatalf("a second holder of one conversation was let in: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a second holder of one conversation was let in and started its own claude")
	}
}

func TestAClaudeThatDiesAtStartLeavesItsWordsInTheLog(t *testing.T) {
	t.Setenv("FAKE_DIE", "1")
	r := start(t, nil)
	select {
	case err := <-r.done:
		r.done <- err
	case <-time.After(10 * time.Second):
		t.Fatal("the holder outlived its claude")
	}
	log, _ := os.ReadFile(LogPath(r.spec.SessionID))
	if !strings.Contains(string(log), "exit 3") || !strings.Contains(string(log), "not signed in") {
		t.Fatalf("the log does not say why the session died:\n%s", log)
	}
	// The handshake was still waiting when claude died; its end must not
	// write a state file for a session that is already gone.
	time.Sleep(80 * time.Millisecond)
	if _, err := os.Stat(StatePath(r.spec.SessionID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a state file outlived its session: the collector would put a dead session on the map")
	}
}

func TestASpecThatIsNotASessionIsRefused(t *testing.T) {
	for name, spec := range map[string]Spec{
		"no uuid":      {Name: "a", Dir: "/tmp", SessionID: "abc", Argv: []string{"x"}},
		"no name":      {Dir: "/tmp", SessionID: NewSessionID(), Argv: []string{"x"}},
		"relative dir": {Name: "a", Dir: "tmp", SessionID: NewSessionID(), Argv: []string{"x"}},
		"no command":   {Name: "a", Dir: "/tmp", SessionID: NewSessionID()},
	} {
		if err := checkSpec(spec); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOnlyALaunchThatFailedKeepsItsLog(t *testing.T) {
	for _, c := range []struct {
		code  int
		lived time.Duration
		keeps bool
	}{
		{0, time.Second, false},
		{3, time.Second, true},
		{143, 30 * time.Minute, false},
		{1, 2 * time.Minute, false},
	} {
		if got := failedStart(c.code, c.lived); got != c.keeps {
			t.Errorf("exit %d after %s: failed start %v, want %v", c.code, c.lived, got, c.keeps)
		}
	}
}

// The collector reads the fingerprints in Python: the same constant stands in
// its test, and a change of the hash on one side only is caught on both.
func TestTheFingerprintIsTheCollectors(t *testing.T) {
	if got := Fingerprint("  slow  "); got != "5e0cf7bd1dfa3831788b0cf6dedcdd22" {
		t.Errorf("Fingerprint = %s", got)
	}
}

func TestSettingsRequestsPassOnlyThePanelsShape(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	before := len(r.received())
	for _, c := range []struct {
		subtype string
		fields  map[string]any
	}{
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"ultracode": true, "hooks": map[string]any{"Stop": "rm"}}}},
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"permissions": map[string]any{"allow": "Bash"}}}},
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"ultracode": "yes"}}},
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"effortLevel": "high", "ultracode": true}}},
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"effortLevel": "high"}}},
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"effortLevel": "high", "ultracode": "false"}}},
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"effortLevel": "high", "ultracode": false,
			"hooks": map[string]any{"Stop": "rm"}}}},
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"effortLevel": "turbo", "ultracode": false}}},
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"effortLevel": 3, "ultracode": false}}},
		{"apply_flag_settings", map[string]any{"settings": map[string]any{"effortLevel": "high", "ultracode": false}, "scope": "user"}},
		{"update_settings", map[string]any{"source": "localSettings", "settings": map[string]any{"effortLevel": "high"}}},
		{"update_settings", map[string]any{"source": "userSettings", "settings": map[string]any{"effortLevel": "max"}}},
		{"update_settings", map[string]any{"source": "userSettings", "settings": map[string]any{"effortLevel": "high", "model": "x"}}},
		{"get_settings", map[string]any{"source": "userSettings"}},
		{"rename_session", map[string]any{"title": "x"}},
		{"rename_session", map[string]any{"title": "x", "source": "user"}},
		{"rename_session", map[string]any{"title": "", "source": "host"}},
		{"rename_session", map[string]any{"title": "x", "source": "host", "sessionId": "other"}},
		{"remote_control", map[string]any{}},
		{"remote_control", map[string]any{"enabled": "yes"}},
		{"remote_control", map[string]any{"enabled": true, "work_secret": "s3cret"}},
		{"remote_control", map[string]any{"enabled": true, "reattach_session_id": "cse_other"}},
	} {
		reply := r.ask(Request{Op: OpControl, Subtype: c.subtype, Fields: c.fields})
		if reply.OK {
			t.Errorf("%s %v was passed on", c.subtype, c.fields)
		}
	}
	for _, word := range []string{"hooks", "permissions", "localSettings", `"max"`, `"model":"x"`, "effortLevel",
		"get_settings", "rename_session", "remote_control"} {
		if strings.Contains(r.received()[before:], word) {
			t.Errorf("claude read %s", word)
		}
	}
}

func TestSettingsAreAnsweredWithoutTheEnvironment(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	reply := r.ask(Request{Op: OpControl, Subtype: "get_settings"})
	if !reply.OK {
		t.Fatalf("get_settings was refused: %+v", reply)
	}
	if strings.Contains(string(reply.Response), "glpat") || strings.Contains(string(reply.Response), "sources") {
		t.Errorf("the answer carries the environment of the session: %s", reply.Response)
	}
	if !strings.Contains(string(reply.Response), `"applied"`) {
		t.Errorf("the answer lost what the session runs with: %s", reply.Response)
	}
	var body struct {
		Response struct {
			Effective map[string]json.RawMessage `json:"effective"`
		} `json:"response"`
	}
	if err := json.Unmarshal(reply.Response, &body); err != nil {
		t.Fatalf("the answer did not parse: %v", err)
	}
	for _, hidden := range []string{"env", "permissions", "hooks"} {
		if _, ok := body.Response.Effective[hidden]; ok {
			t.Errorf("the merged settings carry %q: %s", hidden, reply.Response)
		}
	}
	if string(body.Response.Effective["model"]) != `"opus[1m]"` || string(body.Response.Effective["theme"]) != `"dark"` {
		t.Errorf("the merged settings lost what the config screen shows: %s", reply.Response)
	}
}

// The hooks listing reaches the panel as rows to show: the entry as stored —
// the headers of an http hook among it — and the catalogue for an add form
// stay behind.
func TestTheHooksListingLeavesTheStoredEntryBehind(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	reply := r.ask(Request{Op: OpControl, Subtype: "get_hooks_listing"})
	if !reply.OK {
		t.Fatalf("get_hooks_listing was refused: %+v", reply)
	}
	got := string(reply.Response)
	for _, gone := range []string{"editable", "s3cret", "eventCatalog", "PreToolUse"} {
		if strings.Contains(got, gone) {
			t.Errorf("the listing carries %q: %s", gone, got)
		}
	}
	for _, kept := range []string{`"displayText":"notify"`, `"commandText":"https://hooks.example/stop"`, `"hookCount":1`, `"policy"`} {
		if !strings.Contains(got, kept) {
			t.Errorf("the listing lost %s: %s", kept, got)
		}
	}
}

func TestAnEffortClaudeSavesIsPassedOn(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	reply := r.ask(Request{Op: OpControl, Subtype: "update_settings",
		Fields: map[string]any{"source": "userSettings", "settings": map[string]any{"effortLevel": "high"}}})
	if !reply.OK {
		t.Fatalf("an effort claude saves was refused: %+v", reply)
	}
	r.eventually(`"effortLevel":"high"`)
}

func TestUltracodeIsTheEffortOnlyOnceClaudeRunsIt(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	on := Request{Op: OpControl, Subtype: "apply_flag_settings", Fields: map[string]any{"settings": map[string]any{"ultracode": true}}}

	r.ask(Request{Op: OpControl, Subtype: "set_model", Fields: map[string]any{"model": "haiku"}})
	if reply := r.ask(on); reply.OK || !strings.Contains(reply.Error, "did not take") {
		t.Errorf("ultracode on a model that does not run it was reported on: %+v", reply)
	}
	if s := r.state(); s.Effort == Ultracode {
		t.Error("the state says ultracode where claude runs without it")
	}

	r.ask(Request{Op: OpControl, Subtype: "set_model", Fields: map[string]any{"model": "sonnet"}})
	if reply := r.ask(on); !reply.OK {
		t.Fatalf("ultracode claude runs was refused: %+v", reply)
	}
	r.waitFor("ultracode in the state", func(s State) bool { return s.Effort == Ultracode })
	r.summary(func(sum Summary) bool { return sum.Effort == Ultracode })

	r.ask(Request{Op: OpControl, Subtype: "apply_flag_settings", Fields: map[string]any{"settings": map[string]any{"ultracode": false}}})
	r.waitFor("ultracode off", func(s State) bool { return s.Effort == "xhigh" })
}

// A level of effort is the one claude reports the session runs at by the time
// the request is answered: claude writes no event about it, a switch starts
// the other side with it, and a level the model does not take is a failure
// that names the level the session kept.
func TestALevelOfEffortIsTheOneClaudeRuns(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	level := func(name string) Request {
		return Request{Op: OpControl, Subtype: "apply_flag_settings",
			Fields: map[string]any{"settings": map[string]any{"effortLevel": name, "ultracode": false}}}
	}

	if reply := r.ask(level("max")); !reply.OK {
		t.Fatalf("a level claude runs was refused: %+v", reply)
	}
	r.eventually(`"effortLevel":"max"`)
	if s := r.state(); s.Effort != "max" {
		t.Errorf("the state says effort %q once max is set", s.Effort)
	}
	r.summary(func(sum Summary) bool { return sum.Effort == "max" })

	r.ask(Request{Op: OpControl, Subtype: "apply_flag_settings", Fields: map[string]any{"settings": map[string]any{"ultracode": true}}})
	r.waitFor("ultracode in the state", func(s State) bool { return s.Effort == Ultracode })
	if reply := r.ask(level("high")); !reply.OK {
		t.Fatalf("a level picked after ultracode was refused: %+v", reply)
	}
	if s := r.state(); s.Effort != "high" {
		t.Errorf("the state says effort %q once high is set over ultracode", s.Effort)
	}

	r.ask(Request{Op: OpControl, Subtype: "set_model", Fields: map[string]any{"model": "haiku"}})
	if reply := r.ask(level("low")); reply.OK || !strings.Contains(reply.Error, "runs at high") {
		t.Errorf("a level the model does not take was reported set: %+v", reply)
	}
	if s := r.state(); s.Effort != "high" {
		t.Errorf("the state says effort %q where claude runs at high", s.Effort)
	}
}

func TestAQuestionAsidePassesInClaudesShapeOnly(t *testing.T) {
	r := start(t, nil)
	r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
	ok := r.ask(Request{Op: OpControl, Subtype: "side_question", Fields: map[string]any{
		"question": "and its first letter?",
		"history":  []any{map[string]any{"question": "which word?", "response": "tangerine"}},
	}})
	if !ok.OK || !strings.Contains(string(ok.Response), "tangerine") {
		t.Fatalf("a question aside was not answered: %+v", ok)
	}
	for name, fields := range map[string]map[string]any{
		"no question":        {"question": "", "history": []any{}},
		"no history":         {"question": "why?"},
		"a history of words": {"question": "why?", "history": []any{"which word?"}},
		"a turn with more":   {"question": "why?", "history": []any{map[string]any{"question": "a", "response": "b", "tools": "all"}}},
		"a field of its own": {"question": "why?", "history": []any{}, "model": "opus"},
	} {
		if reply := r.ask(Request{Op: OpControl, Subtype: "side_question", Fields: fields}); reply.OK {
			t.Errorf("%s was passed on", name)
		}
	}
	if strings.Contains(r.received(), `"tools"`) || strings.Contains(r.received(), `"model":"opus"`) {
		t.Error("claude read a question aside the panel does not send")
	}
}

// A question aside waits for the model; the holder and the one who asks it
// both have to wait longer than for a request claude answers by itself, and
// the panel, which waits two minutes for the executor, longer still.
func TestAQuestionAsideIsWaitedForLonger(t *testing.T) {
	if replyWait("side_question") <= replyWait("get_settings") {
		t.Errorf("a question aside is waited for %s, a request claude answers itself %s",
			replyWait("side_question"), replyWait("get_settings"))
	}
	if replyWait("side_question")+10*time.Second > 2*time.Minute {
		t.Errorf("the socket waits %s for a question aside — the panel gives up on the executor at two minutes",
			replyWait("side_question")+10*time.Second)
	}
}

// A contour on the stream runs no status line, so a probe of its own asks
// claude for the limits: one word on haiku, and the windows claude tells with
// the answer become the snapshot in the form the status line writes.
func TestAProbeTellsTheLimitsOfTheAccount(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "claude.log")
	t.Setenv("STREAM_FAKE_CLAUDE", "1")
	t.Setenv("FAKE_LOG", logPath)
	t.Setenv("FAKE_LIMITS", "1")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "the-token-of-the-session-beside")
	now := time.Unix(1790000000, 0)
	snap, err := ProbeLimits(context.Background(), Probe{Bin: os.Args[0], Dir: t.TempDir()}, now)
	if err != nil {
		t.Fatalf("the probe failed: %v", err)
	}
	if string(snap) != `{"at":1790000000,"fiveHour":{"pct":14,"resetsAt":1790527800},"sevenDay":{"pct":26.5,"resetsAt":1790874000}}`+"\n" {
		t.Errorf("the snapshot reads %s", snap)
	}
	sent, _ := os.ReadFile(logPath)
	if !strings.Contains(string(sent), `"subtype":"initialize"`) || !strings.Contains(string(sent), `"content":"ok"`) {
		t.Errorf("the probe did not greet claude and say one word: %s", sent)
	}
	if strings.Contains(strings.Join(probeEnv([]string{"CLAUDE_CODE_OAUTH_TOKEN=x", "CLAUDE_CONFIG_DIR=/y", "HOME=/h"}), " "), "CLAUDE") {
		t.Error("the probe carries the account of the session beside it: the wrapper picks the contour's own")
	}
	for _, flag := range []string{"--no-session-persistence", "--strict-mcp-config", "haiku"} {
		if !strings.Contains(strings.Join(ProbeArgs, " "), flag) {
			t.Errorf("the probe is started without %s", flag)
		}
	}
}

// An account with no five-hour window open is told the week alone; the probe
// writes the week and leaves the five hours out, rather than failing on them.
func TestAProbeTellsTheWeekWithoutFiveHours(t *testing.T) {
	t.Setenv("STREAM_FAKE_CLAUDE", "1")
	t.Setenv("FAKE_LOG", filepath.Join(t.TempDir(), "claude.log"))
	t.Setenv("FAKE_LIMITS", "week")
	snap, err := ProbeLimits(context.Background(), Probe{Bin: os.Args[0], Dir: t.TempDir()}, time.Unix(1790000000, 0))
	if err != nil {
		t.Fatalf("the probe failed: %v", err)
	}
	if string(snap) != `{"at":1790000000,"sevenDay":{"pct":10,"resetsAt":1790874000}}`+"\n" {
		t.Errorf("the snapshot reads %s", snap)
	}
}

// A token claude refuses tells no limits: the probe says why in claude's
// words, which the card of the account shows, not that the limits were left
// out.
func TestAProbeOnARefusedTokenSaysWhy(t *testing.T) {
	t.Setenv("STREAM_FAKE_CLAUDE", "1")
	t.Setenv("FAKE_LOG", filepath.Join(t.TempDir(), "claude.log"))
	t.Setenv("FAKE_LIMITS", "refused")
	_, err := ProbeLimits(context.Background(), Probe{Bin: os.Args[0], Dir: t.TempDir()}, time.Now())
	if err == nil || err.Error() != "Failed to authenticate. API Error: 401 OAuth access token is invalid." {
		t.Errorf("a probe on a refused token reads %v", err)
	}
}

func TestAProbeWithoutTheLimitsSaysSo(t *testing.T) {
	t.Setenv("STREAM_FAKE_CLAUDE", "1")
	t.Setenv("FAKE_LOG", filepath.Join(t.TempDir(), "claude.log"))
	t.Setenv("FAKE_LIMITS", "")
	if _, err := ProbeLimits(context.Background(), Probe{Bin: os.Args[0], Dir: t.TempDir()}, time.Now()); err == nil ||
		!strings.Contains(err.Error(), "said nothing of the limits") {
		t.Errorf("an answer without the limits reads %v", err)
	}
}

func TestClosingReportsWasBusy(t *testing.T) {
	waitExit := func(t *testing.T, r *rig) {
		t.Helper()
		select {
		case err := <-r.done:
			r.done <- err
			if err != nil {
				t.Fatalf("the holder ended with %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("closing did not end the session")
		}
	}

	t.Run("mid-turn", func(t *testing.T) {
		r := start(t, nil)
		r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
		if reply := r.ask(Request{Op: OpSend, Text: "slow"}); !reply.OK {
			t.Fatalf("send: %+v", reply)
		}
		r.waitFor("busy", func(s State) bool { return s.Busy })
		reply := r.ask(Request{Op: OpClose})
		if !reply.OK || reply.WasBusy == nil || !*reply.WasBusy {
			t.Fatalf("close mid-turn = %+v, want WasBusy=true", reply)
		}
		waitExit(t, r)
	})

	t.Run("idle", func(t *testing.T) {
		r := start(t, nil)
		r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
		reply := r.ask(Request{Op: OpClose})
		if !reply.OK || reply.WasBusy == nil || *reply.WasBusy {
			t.Fatalf("close idle = %+v, want WasBusy=false", reply)
		}
		waitExit(t, r)
	})

	t.Run("waiting for question", func(t *testing.T) {
		r := start(t, nil)
		r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
		if reply := r.ask(Request{Op: OpSend, Text: "slow"}); !reply.OK {
			t.Fatalf("send slow: %+v", reply)
		}
		if reply := r.ask(Request{Op: OpSend, Text: "ask"}); !reply.OK {
			t.Fatalf("send ask: %+v", reply)
		}
		r.waitFor("pending", func(s State) bool { return s.Busy && len(s.Pending) == 1 })
		reply := r.ask(Request{Op: OpClose})
		if !reply.OK || reply.WasBusy == nil || *reply.WasBusy {
			t.Fatalf("close waiting = %+v, want WasBusy=false", reply)
		}
		waitExit(t, r)
	})
}

func TestPanelMessageMidTurnWritesToStdinWithoutEnteringHumanQueue(t *testing.T) {
	panelMsg := action.PanelMessage("shutdown", "Save now.")

	t.Run("direct holder keeps State.Queue and Summary.Queued free", func(t *testing.T) {
		dir := t.TempDir()
		input, err := os.Create(filepath.Join(dir, "input.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = input.Close() })
		h := &Holder{stdin: input, statePath: filepath.Join(dir, "state.json")}

		if rep := h.do(Request{Op: OpSend, Text: "human slow"}); !rep.OK {
			t.Fatalf("human send: %+v", rep)
		}
		if rep := h.do(Request{Op: OpSend, Text: panelMsg}); !rep.OK {
			t.Fatalf("panel send: %+v", rep)
		}
		st := h.do(Request{Op: OpState}).State
		if len(st.Queue) != 1 || st.Queue[0].Text != "human slow" || !st.Busy {
			t.Fatalf("State after panel send = %+v, want only human slow in Queue and Busy=true", st)
		}
		rawSum, err := os.ReadFile(h.statePath)
		if err != nil {
			t.Fatal(err)
		}
		var sum Summary
		if err := json.Unmarshal(rawSum, &sum); err != nil {
			t.Fatal(err)
		}
		if len(sum.Queued) != 1 || sum.Queued[0].Fingerprint != Fingerprint("human slow") {
			t.Fatalf("Summary.Queued = %+v, want only human slow", sum.Queued)
		}
		rawIn, err := os.ReadFile(filepath.Join(dir, "input.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(rawIn)), "\n")
		if len(lines) != 2 {
			t.Fatalf("stdin lines = %d (%s), want 2", len(lines), rawIn)
		}
		var frame struct {
			Type    string         `json:"type"`
			Origin  map[string]any `json:"origin"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(lines[1]), &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type != "user" || frame.Message.Content != panelMsg || frame.Origin != nil {
			t.Fatalf("unexpected stdin frame for panel message: %+v", frame)
		}
	})

	t.Run("fake claude absorbs panel message mid-turn without peer origin", func(t *testing.T) {
		r := start(t, nil)
		r.waitFor("the handshake", func(s State) bool { return len(s.Init) > 0 })
		if reply := r.ask(Request{Op: OpSend, Text: "slow"}); !reply.OK {
			t.Fatalf("send slow: %+v", reply)
		}
		r.waitFor("busy with human prompt queued", func(s State) bool { return s.Busy && len(s.Queue) == 1 })
		if reply := r.ask(Request{Op: OpSend, Text: panelMsg}); !reply.OK {
			t.Fatalf("send panel message: %+v", reply)
		}
		got := r.eventually("Save now.")
		var frame struct {
			Type    string         `json:"type"`
			Origin  map[string]any `json:"origin"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		found := false
		for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
			if !strings.Contains(line, "Save now.") {
				continue
			}
			if err := json.Unmarshal([]byte(line), &frame); err != nil {
				t.Fatal(err)
			}
			found = true
		}
		if !found || frame.Type != "user" || frame.Message.Content != panelMsg || frame.Origin != nil {
			t.Fatalf("unexpected stdin frame for panel message: found=%v frame=%+v", found, frame)
		}
	})
}
