package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/checklist"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/mcp"
	"aacpanel/internal/rundir"
)

// The payloads of agy's events as its documentation gives them, the hooks
// page of Antigravity CLI.
const (
	agyPreToolUse = `{"toolCall": {"id": "toolu_01", "name": "run_command", "args": {"CommandLine": %q, "WaitMsBeforeAsync": 5000}},
		"stepIdx": 19, "hookEventName": "PreToolUse", "cwd": "/workspace/project",
		"conversationId": "ec33ebf9-0cba-4100-8142-c61503f6c587", "workspacePaths": ["/workspace/project"],
		"transcriptPath": "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587/.system_generated/logs/transcript.jsonl",
		"artifactDirectoryPath": "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587", "modelName": "gemini-3.6-flash-medium"}`
	agyPreInvocation = `{"invocationNum": %d, "initialNumSteps": 10, "hookEventName": "PreInvocation", "cwd": "/workspace/project",
		"conversationId": "ec33ebf9-0cba-4100-8142-c61503f6c587", "workspacePaths": ["/workspace/project"],
		"transcriptPath": "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587/.system_generated/logs/transcript.jsonl",
		"artifactDirectoryPath": "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587", "modelName": "gemini-3.6-flash-medium",
		"lastUserInput": %q}`
	agyStop = `{"executionNum": 0, "terminationReason": "NO_TOOL_CALL", "error": "", "fullyIdle": %t, "continuationActive": %t,
		"hookEventName": "Stop", "cwd": "/workspace/project", "conversationId": "ec33ebf9-0cba-4100-8142-c61503f6c587",
		"workspacePaths": ["/workspace/project"],
		"transcriptPath": "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587/.system_generated/logs/transcript.jsonl",
		"artifactDirectoryPath": "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587", "modelName": "gemini-3.6-flash-medium"}`
	agySessionStart = `{"hookEventName": "SessionStart", "cwd": "/workspace/project", "conversationId": "ec33ebf9-0cba-4100-8142-c61503f6c587",
		"workspacePaths": ["/workspace/project"],
		"transcriptPath": "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587/.system_generated/logs/transcript.jsonl",
		"artifactDirectoryPath": "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587", "modelName": "gemini-3.6-flash-medium"}`
)

// agyAnswer runs a hook as agy runs it, at a moment, and reads its answer.
func agyAnswer(t *testing.T, name, payload string, now time.Time) map[string]any {
	t.Helper()
	t.Setenv(AgyEnv, "1")
	var out, errs bytes.Buffer
	runAgy(name, handlers[name], []byte(payload), &out, &errs, now)
	var v map[string]any
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatalf("%s: the answer %q is not agy's JSON (%v); stderr %q", name, out.String(), err, errs.String())
	}
	return v
}

// systemMessage is the words an answer injects as a system message, and
// whether it injects them as agy reads them.
func systemMessage(v map[string]any) (string, bool) {
	steps, _ := v["injectSteps"].([]any)
	if len(steps) != 1 || len(v) != 1 {
		return "", false
	}
	step, _ := steps[0].(map[string]any)
	inner, _ := step["systemMessage"].(map[string]any)
	text, ok := inner["systemMessage"].(string)
	return text, ok && len(step) == 1
}

// TestAgyPayloadsReadAsClaudes: agy's payload is read into the shape the
// hooks read — the conversation, the directory, claude's event, a shell call
// as Bash with its command line — and agy's transcript is never passed under
// transcript_path (which claude hooks would misread), only under agy_transcript
// alongside agy_artifact_dir; a subagent conversation carries agent_id.
func TestAgyPayloadsReadAsClaudes(t *testing.T) {
	const (
		tx  = "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587/.system_generated/logs/transcript.jsonl"
		art = "~/.gemini/antigravity/brain/ec33ebf9-0cba-4100-8142-c61503f6c587"
	)
	for _, c := range []struct {
		payload string
		event   string
		want    map[string]any
	}{
		{fmt.Sprintf(agyPreToolUse, "npm test"), "PreToolUse", map[string]any{"session_id": "ec33ebf9-0cba-4100-8142-c61503f6c587", "cwd": "/workspace/project",
			"hook_event_name": "PreToolUse", "prompt": "", "stop_hook_active": false, "agy_transcript": tx, "agy_artifact_dir": art,
			"tool_name": "Bash", "tool_input": map[string]any{"command": "npm test"}}},
		{fmt.Sprintf(agyPreInvocation, 3, "Fix the failing unit test"), "UserPromptSubmit", map[string]any{"session_id": "ec33ebf9-0cba-4100-8142-c61503f6c587",
			"cwd": "/workspace/project", "hook_event_name": "UserPromptSubmit", "prompt": "Fix the failing unit test", "stop_hook_active": false,
			"agy_transcript": tx, "agy_artifact_dir": art}},
		{fmt.Sprintf(agyStop, false, true), "Stop", map[string]any{"session_id": "ec33ebf9-0cba-4100-8142-c61503f6c587", "cwd": "/workspace/project",
			"hook_event_name": "Stop", "prompt": "", "stop_hook_active": true, "fully_idle": false, "agy_transcript": tx, "agy_artifact_dir": art}},
	} {
		event, payload, _, err := fromAgyPayload([]byte(c.payload))
		var got map[string]any
		if err == nil {
			err = json.Unmarshal(payload, &got)
		}
		if err != nil || event != c.event || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s reads as %s %v (%v), want %v", c.event, event, got, err, c.want)
		}
		if _, leaked := got["transcript_path"]; leaked {
			t.Errorf("%s leaked agy transcript into transcript_path", c.event)
		}
	}
	// A subagent carries rootConversationId != conversationId -> agent_id is set.
	_, subPayload, _, err := fromAgyPayload([]byte(`{"hookEventName":"PreInvocation","conversationId":"11111111-1111-1111-1111-111111111111","rootConversationId":"22222222-2222-2222-2222-222222222222","cwd":"/workspace/project","lastUserInput":"hi"}`))
	if err != nil {
		t.Fatalf("subagent payload: %v", err)
	}
	var subGot map[string]any
	_ = json.Unmarshal(subPayload, &subGot)
	if subGot["agent_id"] != "11111111-1111-1111-1111-111111111111" {
		t.Errorf("subagent agent_id = %v, want child conversation id", subGot["agent_id"])
	}
	if _, _, _, err := fromAgyPayload([]byte(`{"hookEventName": "PostToolUse"}`)); err == nil {
		t.Error("an event no hook answers is read")
	}
}

// TestAgyGateDeniesOrDelegates: a heavy command line of run_command is
// refused with agy's deny and the line in the queue, without claude's
// run_in_background; any other call gets allow, which delegates to the next
// hook and the person's rules — never auto_approve, which would skip the
// question agy's policy asks.
func TestAgyGateDeniesOrDelegates(t *testing.T) {
	withExecutable(t, "/home/u/bin/aacpanel-exec")
	v := agyAnswer(t, "heavy-gate", fmt.Sprintf(agyPreToolUse, "go test ./..."), time.Now())
	why, _ := v["reason"].(string)
	if len(v) != 2 || v["decision"] != "deny" || !strings.Contains(why, "/home/u/bin/aacpanel-exec -heavy -- bash -c 'go test ./...'") ||
		strings.Contains(why, "run_in_background") || !strings.Contains(why, "outside agy's terminal sandbox") {
		t.Errorf("a heavy line is answered %v", v)
	}
	if v := agyAnswer(t, "heavy-gate", fmt.Sprintf(agyPreToolUse, "ls -la"), time.Now()); !reflect.DeepEqual(v, map[string]any{"decision": "allow"}) {
		t.Errorf("a light line is answered %v, want the decision that delegates", v)
	}
}

// TestAgyIsAnsweredWhereverItRuns: the command agy runs carries AgyEnv, and
// the dispatcher answers in agy's words even under a holder of claude's
// stream, which answers the Stop of claude's sessions and serves no agy.
func TestAgyIsAnsweredWhereverItRuns(t *testing.T) {
	withExecutable(t, "/home/u/bin/aacpanel-exec")
	t.Setenv("AACP_STATE_DIR", t.TempDir())
	t.Setenv(AgyEnv, "1")
	t.Setenv(HeldEnv, "1")
	for _, c := range []struct{ hook, payload, decision string }{
		{"heavy-gate", fmt.Sprintf(agyPreToolUse, "make check"), "deny"},
		{"background-reminder", fmt.Sprintf(agyStop, true, false), "stop"},
	} {
		code, out, errs := run(t, []string{c.hook}, c.payload)
		var v map[string]any
		if err := json.Unmarshal([]byte(out), &v); code != 0 || err != nil || v["decision"] != c.decision {
			t.Errorf("%s: exit %d, the answer %q, stderr %q", c.hook, code, out, errs)
		}
	}
}

// TestAgyStopHoldsOnceAndNeverItsAnswer: background work at successive stops
// of a conversation is named past an hour with agy's continue; the round
// after it comes with continuationActive and is let stop, and so is a
// conversation fully idle.
func TestAgyStopHoldsOnceAndNeverItsAnswer(t *testing.T) {
	t.Setenv("AACP_STATE_DIR", t.TempDir())
	start := time.Unix(1700000000, 0)
	for _, step := range []struct {
		at                   int64
		idle, continuing, on bool
	}{
		{0, false, false, false},
		{3599, false, false, false},
		{3600, false, true, false},
		{3600, false, false, true},
		{3601, false, false, false},
		{3700, true, false, false},
		{3800, false, false, false},
		{7400, false, false, true},
	} {
		v := agyAnswer(t, "background-reminder", fmt.Sprintf(agyStop, step.idle, step.continuing), start.Add(time.Duration(step.at)*time.Second))
		reason, _ := v["reason"].(string)
		switch {
		case step.on && (v["decision"] != "continue" || !strings.Contains(reason, "manage_task") || strings.Contains(reason, "TaskStop")):
			t.Fatalf("at %d: %v, want a continue naming manage_task", step.at, v)
		case !step.on && !reflect.DeepEqual(v, map[string]any{"decision": "stop"}):
			t.Fatalf("at %d (idle %v, continuing %v): %v, want the stop let be", step.at, step.idle, step.continuing, v)
		}
	}
}

// TestAgyStampsOncePerInput: PreInvocation comes before every call of the
// model; the stamp is injected as a system message at the first after a new
// input and is silent on the rest of it. It names no limits — claude's are
// not agy's — and no context, which the snapshot does not know for agy.
func TestAgyStampsOncePerInput(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/u/.claude")
	now := time.Unix(1700000000, 0)
	writeJSON(t, filepath.Join(state, "state.json"), map[string]any{"at": now.Unix(),
		"host":   map[string]any{"cpuPct": 17, "mem": map[string]any{"pct": 49}},
		"limits": map[string]any{"contours": []any{map[string]any{"profile": ".claude", "sevenDay": map[string]any{"pct": 18}}}}})
	first, ok := systemMessage(agyAnswer(t, "prompt-stamp", fmt.Sprintf(agyPreInvocation, 0, "Fix the failing unit test"), now))
	if !ok || !strings.HasPrefix(first, now.Format(stampDate)) || !strings.Contains(first, "Load:     CPU 17% · RAM 49%") ||
		strings.Contains(first, "Limits:") || strings.Contains(first, "Context:") {
		t.Fatalf("the first call of an input is stamped %q (%v)", first, ok)
	}
	if v := agyAnswer(t, "prompt-stamp", fmt.Sprintf(agyPreInvocation, 1, "Fix the failing unit test"), now); len(v) != 0 {
		t.Errorf("the second call of the same input is stamped %v", v)
	}
	if _, ok := systemMessage(agyAnswer(t, "prompt-stamp", fmt.Sprintf(agyPreInvocation, 2, "Now the linter"), now)); !ok {
		t.Error("a new input is not stamped")
	}
	if _, err := os.Stat(filepath.Join(state, "stamp-input-ec33ebf9-0cba-4100-8142-c61503f6c587.state")); err != nil {
		t.Errorf("the input is not marked where the stamp's sweep finds it: %v", err)
	}
}

// TestAgySessionStartTakesItsOwnGuide: agy keeps the panel server's word in
// a file its model opens only by choice, so the start hook gives a Gemini
// session the guide of its own tools, and claude keeps claude's.
func TestAgySessionStartTakesItsOwnGuide(t *testing.T) {
	guide := func(agy, _ bool) string {
		if agy {
			return "the guide of agy"
		}
		return "the guide of claude"
	}
	var out, errs bytes.Buffer
	RunWithGuide([]string{"task-context"}, strings.NewReader(`{"session_id": "s", "cwd": "/workspace/project"}`), &out, &errs, guide)
	if !strings.Contains(out.String(), "the guide of claude") || strings.Contains(out.String(), "the guide of agy") {
		t.Fatalf("claude is given %q %q", out.String(), errs.String())
	}
	t.Setenv(AgyEnv, "1")
	out.Reset()
	RunWithGuide([]string{"task-context"}, strings.NewReader(agySessionStart), &out, &errs, guide)
	if !strings.Contains(out.String(), "the guide of agy") || strings.Contains(out.String(), "the guide of claude") {
		t.Errorf("agy is answered %q %q", out.String(), errs.String())
	}
}

// TestAgyStampShowsContextGeminiLimitsRoleAndSkipsSubagentRole: when the
// collector snapshot carries an agy session and Gemini quota, PreInvocation
// stamps Context, Gemini Limits (never Claude's), and Role once — skipping Role
// on subagents and matching working-contour agy account rows by configDir.
func TestAgyStampShowsContextGeminiLimitsRoleAndSkipsSubagentRole(t *testing.T) {
	home := t.TempDir()
	state := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AACP_STATE_DIR", state)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	now := time.Unix(1700000000, 0)

	const (
		personalSID = "ec33ebf9-0cba-4100-8142-c61503f6c587"
		workSID     = "aaaaaaaa-1111-4111-8111-111111111111"
		subSID      = "bbbbbbbb-2222-4222-8222-222222222222"
	)
	workHome := filepath.Join(home, "accounts", "work", "agy", "primary")
	writeJSON(t, filepath.Join(state, "state.json"), map[string]any{
		"at":   now.Unix(),
		"host": map[string]any{"cpuPct": 12, "mem": map[string]any{"pct": 40}},
		"sessions": []any{
			map[string]any{
				"sessionId": personalSID, "agent": "agy", "profile": "personal",
				"agyHome": filepath.Join(home, ".gemini"),
				"tokens":  120000, "limit": 1000000, "pct": 12, "role": "release steward", "compacts": 0,
			},
			map[string]any{
				"sessionId": workSID, "agent": "agy", "profile": "work",
				"agyHome": workHome,
				"tokens":  50000, "limit": 1000000, "pct": 5,
			},
		},
		"limits": map[string]any{
			"contours": []any{
				map[string]any{
					"profile":   "personal",
					"configDir": filepath.Join(home, ".claude"),
					"fiveHour":  map[string]any{"pct": 99},
					"sevenDay":  map[string]any{"pct": 88},
					"gemini": map[string]any{
						"fiveHour": map[string]any{"pct": 14},
						"sevenDay": map[string]any{"pct": 31},
						"ageSec":   10,
					},
				},
			},
			"accounts": []any{
				map[string]any{
					"profile": "work", "agent": "agy", "account": "primary",
					"configDir": workHome,
					"fiveHour":  map[string]any{"pct": 22},
					"sevenDay":  map[string]any{"pct": 44},
					"ageSec":    300,
				},
			},
		},
	})

	// Personal conversation gets Gemini limits (14%/31%), never Claude's (99%/88%),
	// plus Context with finalize-from and Role.
	got, ok := systemMessage(agyAnswer(t, "prompt-stamp", fmt.Sprintf(agyPreInvocation, 0, "first task"), now))
	if !ok {
		t.Fatalf("personal agy prompt not stamped")
	}
	for _, want := range []string{
		"Context:  120k/1M (12%) · finalize from 800k",
		"Limits:   5h 14% · week 31%",
		"Role:     release steward",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("personal stamp missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "99%") || strings.Contains(got, "88%") {
		t.Errorf("personal stamp leaked Claude limits:\n%s", got)
	}

	// Working contour conversation resolves limits from limits.accounts (agent=agy)
	// and shows the stale note when ageSec > staleSec.
	workPayload := fmt.Sprintf(`{"invocationNum":0,"hookEventName":"PreInvocation","cwd":"/srv/work","conversationId":%q,"artifactDirectoryPath":%q,"lastUserInput":"work task"}`,
		workSID, filepath.Join(workHome, "antigravity-cli", "brain", workSID))
	workGot, ok := systemMessage(agyAnswer(t, "prompt-stamp", workPayload, now))
	if !ok || !strings.Contains(workGot, "Limits:   5h 22% · week 44% (the snapshot is 5 min old)") ||
		!strings.Contains(workGot, "Context:  50k/1M (5%)") {
		t.Errorf("work agy stamp = %q (%v)", workGot, ok)
	}

	// Subagent conversation (rootConversationId != conversationId) must not emit
	// or claim the main conversation's role.
	subPayload := fmt.Sprintf(`{"invocationNum":0,"hookEventName":"PreInvocation","cwd":"/workspace/project","conversationId":%q,"rootConversationId":%q,"lastUserInput":"sub task"}`,
		subSID, personalSID)
	subGot, ok := systemMessage(agyAnswer(t, "prompt-stamp", subPayload, now))
	if !ok || strings.Contains(subGot, "Role:") {
		t.Errorf("subagent stamp should not carry Role: %q (%v)", subGot, ok)
	}

	// An unknown agy home not listed in accounts and not ~/.gemini must not
	// borrow another contour's limits.
	otherSID := "cccccccc-3333-4333-8333-333333333333"
	otherPayload := fmt.Sprintf(`{"invocationNum":0,"hookEventName":"PreInvocation","cwd":"/srv/other","conversationId":%q,"artifactDirectoryPath":%q,"lastUserInput":"other"}`,
		otherSID, filepath.Join(home, "elsewhere", "antigravity-cli", "brain", otherSID))
	otherGot, ok := systemMessage(agyAnswer(t, "prompt-stamp", otherPayload, now))
	if !ok || strings.Contains(otherGot, "Limits:") {
		t.Errorf("unknown agy home should not borrow limits: %q (%v)", otherGot, ok)
	}
}

// TestAgyChecklistReminderHoldsAfterToolCallsAndRespectsIdleState: Stop on an
// agy session with an unfinished checklist and tool calls after the checklist
// timestamp asks /api/checklist/idle and returns agy's continue/stop decisions;
// background work (fullyIdle=false), continuationActive, subagents, finished
// checklists, or turns with no post-checklist tool calls let stop directly.
func TestAgyChecklistReminderHoldsAfterToolCallsAndRespectsIdleState(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(dir, "run"))
	t.Setenv("AACP_STATE_DIR", filepath.Join(dir, "state"))

	const sid = "ec33ebf9-0cba-4100-8142-c61503f6c587"
	agyHome := filepath.Join(dir, "gemini")
	projectDir := filepath.Join(dir, "proj")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(agyHome, "antigravity-cli", "brain", sid, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	// Register a live holder state file with our own PID so heldAgySession finds it.
	statePath := filepath.Join(rundir.Path("aacpanel-stream"), sid+".json")
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, statePath, heldAgySummary{
		Agent:      "agy",
		Name:       "demo-agy",
		SessionID:  sid,
		Holder:     os.Getpid(),
		CWD:        projectDir,
		AgyHome:    agyHome,
		Transcript: transcript,
	})

	t0 := time.Date(2026, 10, 10, 10, 0, 10, 0, time.UTC)
	binding := mcp.Binding{
		Place:     mcp.Place{ConfigDir: agyHome, Dir: projectDir},
		Name:      "demo-agy",
		SessionID: sid,
		PID:       os.Getpid(),
		Agy:       true,
	}
	if _, err := checklist.Keep(checklist.Dir(), binding, []checklist.Item{
		{Text: "Run tests", Status: checklist.Active},
		{Text: "Report", Status: checklist.Pending},
	}, "", t0); err != nil {
		t.Fatal(err)
	}

	writeTranscript := func(lines ...string) {
		if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var (
		blockAnswer = true
		panelCalls  int
		lastReq     idleChecklistRequest
	)
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/checklist/idle" {
			http.NotFound(w, r)
			return
		}
		panelCalls++
		if err := json.NewDecoder(r.Body).Decode(&lastReq); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"block": blockAnswer})
	}))
	t.Cleanup(panel.Close)
	t.Setenv(hostcfg.PanelEnv, panel.URL)

	stopPayload := func(fullyIdle, cont bool, extra string) string {
		if extra != "" {
			extra = "," + extra
		}
		return fmt.Sprintf(`{"executionNum":0,"terminationReason":"NO_TOOL_CALL","fullyIdle":%t,"continuationActive":%t,"hookEventName":"Stop","cwd":%q,"conversationId":%q,"transcriptPath":%q,"artifactDirectoryPath":%q%s}`,
			fullyIdle, cont, projectDir, sid, filepath.Join(filepath.Dir(transcript), "transcript.jsonl"), filepath.Join(agyHome, "antigravity-cli", "brain", sid), extra)
	}

	// 1. Only a checklist call at/after written and assistant text -> no real tool work, lets stop.
	writeTranscript(
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-10T10:00:11Z","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"checklist","Arguments":{}}}]}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-10T10:00:12Z","content":"Updated checklist."}`,
	)
	if v := agyAnswer(t, "checklist-reminder", stopPayload(true, false, ""), t0); !reflect.DeepEqual(v, map[string]any{"decision": "stop"}) || panelCalls != 0 {
		t.Fatalf("without non-checklist tool calls: got %v, panelCalls=%d", v, panelCalls)
	}

	// 2. Real tool call after checklist timestamp -> asks panel and holds with continue.
	writeTranscript(
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-10T10:00:09Z","tool_calls":[{"name":"run_command","args":{"CommandLine":"old"}}]}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-10T10:00:12Z","tool_calls":[{"name":"run_command","args":{"CommandLine":"go test ./..."}}]}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","created_at":"2026-10-10T10:00:13Z","content":"Created At: 2026-10-10T10:00:13Z\nCompleted At: 2026-10-10T10:00:13Z\nPASS"}`,
		`{"step_index":4,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-10-10T10:00:14Z","content":"Tests passed."}`,
	)
	v := agyAnswer(t, "checklist-reminder", stopPayload(true, false, ""), t0)
	if v["decision"] != "continue" || !strings.Contains(fmt.Sprint(v["reason"]), "checklist tool") {
		t.Fatalf("after post-checklist tool call: got %v, want continue", v)
	}
	uuidRE := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	if panelCalls != 1 || lastReq.Conversation != sid || lastReq.Session != "demo-agy" || lastReq.Codex ||
		!uuidRE.MatchString(lastReq.Message) || !strings.Contains(lastReq.Span, "CALL run_command: go test ./...") ||
		strings.Contains(lastReq.Span, "old") || len(lastReq.Checklist) != 2 {
		t.Errorf("unexpected idle checklist request: calls=%d req=%+v", panelCalls, lastReq)
	}

	// 3. Panel says block=false -> lets stop.
	blockAnswer = false
	if v := agyAnswer(t, "checklist-reminder", stopPayload(true, false, ""), t0); !reflect.DeepEqual(v, map[string]any{"decision": "stop"}) {
		t.Errorf("when panel allows stop: got %v", v)
	}
	blockAnswer = true
	callsBefore := panelCalls

	// 4. fullyIdle=false, continuationActive=true, and subagent all let stop without calling panel.
	for name, payload := range map[string]string{
		"background":   stopPayload(false, false, ""),
		"continuation": stopPayload(true, true, ""),
		"subagent":     stopPayload(true, false, `"rootConversationId":"99999999-9999-4999-8999-999999999999"`),
	} {
		if v := agyAnswer(t, "checklist-reminder", payload, t0); !reflect.DeepEqual(v, map[string]any{"decision": "stop"}) {
			t.Errorf("%s: got %v, want stop", name, v)
		}
	}
	if panelCalls != callsBefore {
		t.Errorf("skippable stops called panel %d extra times", panelCalls-callsBefore)
	}

	// 5. Finished checklist lets stop without calling panel.
	if _, err := checklist.Keep(checklist.Dir(), binding, []checklist.Item{
		{Text: "Run tests", Status: checklist.Done},
		{Text: "Report", Status: checklist.Done},
	}, "", t0); err != nil {
		t.Fatal(err)
	}
	if v := agyAnswer(t, "checklist-reminder", stopPayload(true, false, ""), t0); !reflect.DeepEqual(v, map[string]any{"decision": "stop"}) || panelCalls != callsBefore {
		t.Errorf("finished checklist: got %v, panelCalls=%d", v, panelCalls)
	}
}
