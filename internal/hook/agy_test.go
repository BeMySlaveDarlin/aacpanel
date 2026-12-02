package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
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
// as Bash with its command line — and agy's transcript, which no hook reads,
// is not passed on.
func TestAgyPayloadsReadAsClaudes(t *testing.T) {
	for _, c := range []struct {
		payload string
		event   string
		want    map[string]any
	}{
		{fmt.Sprintf(agyPreToolUse, "npm test"), "PreToolUse", map[string]any{"session_id": "ec33ebf9-0cba-4100-8142-c61503f6c587", "cwd": "/workspace/project",
			"hook_event_name": "PreToolUse", "prompt": "", "stop_hook_active": false, "tool_name": "Bash", "tool_input": map[string]any{"command": "npm test"}}},
		{fmt.Sprintf(agyPreInvocation, 3, "Fix the failing unit test"), "UserPromptSubmit", map[string]any{"session_id": "ec33ebf9-0cba-4100-8142-c61503f6c587",
			"cwd": "/workspace/project", "hook_event_name": "UserPromptSubmit", "prompt": "Fix the failing unit test", "stop_hook_active": false}},
		{fmt.Sprintf(agyStop, false, true), "Stop", map[string]any{"session_id": "ec33ebf9-0cba-4100-8142-c61503f6c587", "cwd": "/workspace/project",
			"hook_event_name": "Stop", "prompt": "", "stop_hook_active": true, "fully_idle": false}},
	} {
		event, payload, _, err := fromAgyPayload([]byte(c.payload))
		var got map[string]any
		if err == nil {
			err = json.Unmarshal(payload, &got)
		}
		if err != nil || event != c.event || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s reads as %s %v (%v), want %v", c.event, event, got, err, c.want)
		}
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

// TestAgySessionStartTakesNoGuideOfClaudes: the guide of the panel's tools
// speaks of claude's tools and goes to claude alone; with nothing else to
// say, agy is answered an empty object.
func TestAgySessionStartTakesNoGuideOfClaudes(t *testing.T) {
	guide := func(bool) string { return "the guide" }
	var out, errs bytes.Buffer
	RunWithGuide([]string{"task-context"}, strings.NewReader(`{"session_id": "s", "cwd": "/workspace/project"}`), &out, &errs, guide)
	if !strings.Contains(out.String(), "the guide") {
		t.Fatalf("claude is not given the guide: %q %q", out.String(), errs.String())
	}
	t.Setenv(AgyEnv, "1")
	out.Reset()
	RunWithGuide([]string{"task-context"}, strings.NewReader(agySessionStart), &out, &errs, guide)
	if out.String() != "{}\n" {
		t.Errorf("agy is answered %q", out.String())
	}
}
