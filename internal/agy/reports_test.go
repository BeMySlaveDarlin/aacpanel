package agy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aacpanel/internal/action"
)

func TestInspectTranscriptTurn(t *testing.T) {
	writeTranscript := func(t *testing.T, lines []string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "transcript_full.jsonl")
		body := strings.Join(lines, "\n") + "\n"
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	const invalidArgErr = "transport error (InvalidArgument, HTTP 400): Request contains an invalid argument.: INVALID_ARGUMENT (code 400): Request contains an invalid argument."

	t.Run("model error after completed run_command excludes unexecuted checklist call", func(t *testing.T) {
		p := writeTranscript(t, []string{
			`{"type":"USER_INPUT","status":"DONE","content":"do work"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","tool_calls":[{"name":"run_command","args":{"CommandLine":"git commit -m \"step done\""}}]}`,
			`{"type":"GENERIC","status":"DONE","content":"Command exited with code 0."}`,
			`{"type":"PLANNER_RESPONSE","status":"ERROR","error":` + `"` + invalidArgErr + `"` + `,"content":"","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"checklist","Arguments":{"items":[]}}}]}`,
		})
		got := inspectTranscriptTurn(p)
		if !got.failed || got.errText != invalidArgErr {
			t.Fatalf("failed=%v errText=%q, want failed=true err=%q", got.failed, got.errText, invalidArgErr)
		}
		wantStep := `run_command: git commit -m "step done"`
		if got.lastStep != wantStep {
			t.Fatalf("lastStep = %q, want %q", got.lastStep, wantStep)
		}
	})

	t.Run("model error after call_mcp_tool formats tool and target hint", func(t *testing.T) {
		p := writeTranscript(t, []string{
			`{"type":"USER_INPUT","status":"DONE","content":"notify peer"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"send_to_session","Arguments":{"to":"lead","text":"hi"}}}]}`,
			`{"type":"GENERIC","status":"DONE","content":"Sent"}`,
			`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"` + invalidArgErr + `","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"checklist","Arguments":{}}}]}`,
		})
		got := inspectTranscriptTurn(p)
		if !got.failed || got.lastStep != "send_to_session (lead)" {
			t.Fatalf("got = %+v, want failed=true lastStep=%q", got, "send_to_session (lead)")
		}
	})

	t.Run("model error recovered later in same turn clears failure", func(t *testing.T) {
		p := writeTranscript(t, []string{
			`{"type":"USER_INPUT","status":"DONE","content":"do work"}`,
			`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"` + invalidArgErr + `","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"checklist","Arguments":{}}}]}`,
			`{"type":"SYSTEM_MESSAGE","status":"DONE","content":"Stop hook blocked termination"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"","tool_calls":[{"name":"call_mcp_tool","args":{"ServerName":"aacpanel","ToolName":"send_to_session","Arguments":{"to":"lead","text":"done"}}}]}`,
			`{"type":"GENERIC","status":"DONE","content":"Sent"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"Recovered final reply."}`,
		})
		got := inspectTranscriptTurn(p)
		if got.failed || got.errText != "" || got.reply != "Recovered final reply." {
			t.Fatalf("got = %+v, want recovered non-failed turn", got)
		}
	})

	t.Run("failure on first step of new turn does not inherit earlier turn step", func(t *testing.T) {
		p := writeTranscript(t, []string{
			`{"type":"USER_INPUT","status":"DONE","content":"turn 1"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"make test"}}]}`,
			`{"type":"GENERIC","status":"DONE","content":"ok"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"turn 1 done"}`,
			`{"type":"USER_INPUT","status":"DONE","content":"turn 2"}`,
			`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"stream reading error: unexpected EOF"}`,
		})
		got := inspectTranscriptTurn(p)
		if !got.failed || got.errText != "stream reading error: unexpected EOF" || got.lastStep != "" {
			t.Fatalf("got = %+v, want failed with empty lastStep", got)
		}
	})

	t.Run("failure after completed assistant text keeps clipped prose as last step", func(t *testing.T) {
		p := writeTranscript(t, []string{
			`{"type":"USER_INPUT","status":"DONE","content":"check status"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"Committed changes on branch and started full check."}`,
			`{"type":"SYSTEM_MESSAGE","status":"DONE","content":"reminder"}`,
			`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"` + invalidArgErr + `"}`,
		})
		got := inspectTranscriptTurn(p)
		if !got.failed || got.lastStep != "Committed changes on branch and started full check." {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("checkpoint resets prior failed turn", func(t *testing.T) {
		p := writeTranscript(t, []string{
			`{"type":"USER_INPUT","status":"DONE","content":"old"}`,
			`{"type":"PLANNER_RESPONSE","status":"ERROR","error":"boom"}`,
			`{"type":"CHECKPOINT","status":"DONE"}`,
			`{"type":"PLANNER_RESPONSE","status":"DONE","content":"fresh summary"}`,
		})
		got := inspectTranscriptTurn(p)
		if got.failed || got.reply != "fresh summary" {
			t.Fatalf("got = %+v, want non-failed fresh summary", got)
		}
	})
}

func TestStripTurnErrorNotice(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		wantClean  string
		wantNotice string
	}{
		{
			name:       "standalone warning notice",
			in:         "\n⚠ INVALID_ARGUMENT (code 400): Request contains an invalid argument.\n",
			wantClean:  "",
			wantNotice: "INVALID_ARGUMENT (code 400): Request contains an invalid argument.",
		},
		{
			name:       "prose before trailing warning",
			in:         "Partial findings\n⚠ stream reading error: unexpected EOF",
			wantClean:  "Partial findings",
			wantNotice: "stream reading error: unexpected EOF",
		},
		{
			name:       "normal reply without warning",
			in:         "All checks passed.",
			wantClean:  "All checks passed.",
			wantNotice: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clean, notice := stripTurnErrorNotice(tc.in)
			if clean != tc.wantClean || notice != tc.wantNotice {
				t.Fatalf("stripTurnErrorNotice(%q) = (%q, %q), want (%q, %q)", tc.in, clean, notice, tc.wantClean, tc.wantNotice)
			}
		})
	}
}

func TestModelErrorRetryMessage(t *testing.T) {
	withStep := modelErrorRetryMessage(
		"transport error (InvalidArgument, HTTP 400):\n  Request contains an invalid argument.",
		`run_command: git commit -m "step done"`,
	)
	if !action.IsPanelMessage(withStep) {
		t.Fatalf("expected panel-message envelope, got %q", withStep)
	}
	for _, want := range []string{
		`<panel-message from="` + action.PanelModelRetry + `">`,
		"The previous turn was interrupted by a model error (transport error (InvalidArgument, HTTP 400): Request contains an invalid argument.).",
		`Continue from the last completed step: run_command: git commit -m "step done"`,
	} {
		if !strings.Contains(withStep, want) {
			t.Fatalf("retry message missing %q:\n%s", want, withStep)
		}
	}

	withoutStep := modelErrorRetryMessage("", "")
	if !strings.Contains(withoutStep, "The previous turn was interrupted by a model error.\nContinue from where the turn stopped.") {
		t.Fatalf("fallback retry message unexpected:\n%s", withoutStep)
	}
}
