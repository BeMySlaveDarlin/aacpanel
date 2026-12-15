package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/rundir"
	"aacpanel/internal/stream"
)

// TurnReport carries one completed, interrupted, or failed turn of a Gemini
// (agy) helper from its holder to the executor's report worker.
//
// Unlike Codex (whose single shared daemon per contour home pushes
// turn/completed over a long-lived JSON-RPC connection into the executor),
// each agy session runs under its own independent holder unit that outlives
// executor restarts. The holder therefore writes each helper turn report into
// a private 0600 spool file under ReportsDir and pings ReportSocketPath for
// immediate delivery without leaking conversation text into the holder's
// public Summary state file.
type TurnReport struct {
	Session  string              `json:"session"`
	Name     string              `json:"name"`
	Owner    stream.SessionOwner `json:"owner"`
	Turn     string              `json:"turn"`
	Status   string              `json:"status"`
	Error    string              `json:"error,omitempty"`
	LastStep string              `json:"lastStep,omitempty"`
	Retried  bool                `json:"retried,omitempty"`
	Text     string              `json:"text,omitempty"`
}

// ReportsDir holds transient 0600 helper turn reports waiting for the
// executor's serial report worker to deliver and unlink them.
func ReportsDir() string {
	return filepath.Join(filepath.Dir(stream.OpenedPath("")), "agy-reports")
}

// ReportSocketPath is the local Unix socket on which the executor listens for
// wake pings whenever an agy holder spools a helper turn report.
func ReportSocketPath() string {
	return rundir.Path("aacpanel-agy-reports", "sock")
}

// SpoolReport persists a helper turn report privately in ReportsDir without
// waking the executor yet. Callers that must publish the spool file before
// clearing busy state call SpoolReport first and WakeReportWorker after.
func SpoolReport(r TurnReport) (bool, error) {
	if r.Session == "" || r.Turn == "" || r.Owner.Conversation == "" {
		return false, nil
	}
	body, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	name := fmt.Sprintf("%020d-%s-%s.json", time.Now().UnixNano(), r.Session, r.Turn)
	path := filepath.Join(ReportsDir(), name)
	if err := stream.Keep(path, body); err != nil {
		return false, err
	}
	return true, nil
}

// SubmitReport persists a helper turn report privately in ReportsDir and wakes
// the executor's report worker if it is currently listening. If the executor
// is restarting, the spool file stays on disk until it starts and drains it.
func SubmitReport(r TurnReport) error {
	wrote, err := SpoolReport(r)
	if err != nil || !wrote {
		return err
	}
	WakeReportWorker()
	return nil
}

// WakeReportWorker sends a best-effort non-blocking ping to the executor's
// agy report socket so spooled reports are delivered immediately.
func WakeReportWorker() {
	conn, err := net.DialTimeout("unix", ReportSocketPath(), 200*time.Millisecond)
	if err != nil {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
	_, _ = conn.Write([]byte("1\n"))
	_ = conn.Close()
}

// transcriptTailMax bounds how much of transcript_full.jsonl is scanned when
// inspecting the latest turn's outcome, error, completed step, and reply text.
const transcriptTailMax = 4 << 20

type transcriptTurn struct {
	reply    string
	failed   bool
	errText  string
	lastStep string
}

type transcriptToolCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

// inspectTranscriptTurn summarizes the latest turn after the last USER_INPUT or
// CHECKPOINT in agy's transcript_full.jsonl. When the latest PLANNER_RESPONSE
// ends with status "ERROR", agy acp still returns stopReason "end_turn", so the
// holder uses this to report the model error as failed with the last completed
// step before the failing response.
func inspectTranscriptTurn(path string) transcriptTurn {
	if path == "" {
		return transcriptTurn{}
	}
	f, err := os.Open(path)
	if err != nil {
		return transcriptTurn{}
	}
	defer f.Close()

	var reader io.Reader = f
	if info, err := f.Stat(); err == nil && info.Size() > transcriptTailMax {
		if _, err := f.Seek(info.Size()-transcriptTailMax, io.SeekStart); err == nil {
			b := bufio.NewReader(f)
			// Discard the partial line landed in the middle of by seeking.
			_, _ = b.ReadBytes('\n')
			reader = b
		}
	}

	sc := bufio.NewScanner(reader)
	sc.Buffer(make([]byte, 64<<10), transcriptTailMax)
	var turn transcriptTurn
	var pendingCalls []string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var step struct {
			Type      string               `json:"type"`
			Status    string               `json:"status"`
			Content   string               `json:"content"`
			Error     string               `json:"error"`
			ToolCalls []transcriptToolCall `json:"tool_calls"`
		}
		if json.Unmarshal([]byte(line), &step) != nil {
			continue
		}
		switch step.Type {
		case "USER_INPUT", "CHECKPOINT":
			turn = transcriptTurn{}
			pendingCalls = nil
		case "PLANNER_RESPONSE":
			if step.Status == "ERROR" {
				turn.failed = true
				turn.errText = strings.TrimSpace(step.Error)
				// Tool calls emitted in an errored PLANNER_RESPONSE were rejected
				// or interrupted before execution and are not completed steps.
				pendingCalls = nil
				continue
			}
			turn.failed = false
			turn.errText = ""
			if text := strings.TrimSpace(step.Content); text != "" {
				turn.reply = text
				turn.lastStep = summarizeStepText(text)
			}
			if len(step.ToolCalls) > 0 {
				pendingCalls = make([]string, len(step.ToolCalls))
				for i, tc := range step.ToolCalls {
					pendingCalls[i] = summarizeToolCall(tc)
				}
			} else {
				pendingCalls = nil
			}
		case "GENERIC":
			if len(pendingCalls) > 0 {
				call := pendingCalls[0]
				pendingCalls = pendingCalls[1:]
				if call != "" {
					turn.lastStep = call
				}
			}
		}
	}
	return turn
}

func formatACPToolStep(d UpdateDetail) string {
	raw := d.Args
	if len(raw) == 0 {
		raw = d.RawInput
	}
	if step := summarizeToolCall(transcriptToolCall{Name: d.Name, Args: raw}); step != "" {
		return step
	}
	return clipOneLine(d.Title, 120)
}

func summarizeToolCall(tc transcriptToolCall) string {
	name := strings.TrimSpace(tc.Name)
	if name == "" {
		return ""
	}
	var args map[string]any
	if len(tc.Args) > 0 {
		dec := json.NewDecoder(bytes.NewReader(tc.Args))
		dec.UseNumber()
		_ = dec.Decode(&args)
	}
	switch name {
	case "run_command":
		if cmd := firstArg(args, "CommandLine", "command"); cmd != "" {
			return "run_command: " + clipOneLine(cmd, 120)
		}
		return "run_command"
	case "read_file", "write_file", "edit_file", "view_file", "replace_file_content", "multi_replace_file_content":
		if p := firstArg(args, "Path", "TargetFile", "AbsolutePath", "file_path"); p != "" {
			return name + ": " + clipOneLine(p, 120)
		}
		return name
	case "call_mcp_tool":
		server := firstArg(args, "ServerName")
		tool := firstArg(args, "ToolName")
		if tool == "" {
			return "call_mcp_tool"
		}
		label := tool
		if server != "" && server != "aacpanel" {
			label = server + "/" + tool
		}
		if sub, ok := args["Arguments"].(map[string]any); ok {
			if hint := firstArg(sub, "to", "name"); hint != "" {
				return label + " (" + clipOneLine(hint, 60) + ")"
			}
			if num, ok := sub["number"].(json.Number); ok && num.String() != "" {
				return label + " (#" + num.String() + ")"
			}
		}
		return label
	case "update_steps":
		if title := activeOrDoneStepTitle(args); title != "" {
			return "update_steps: " + clipOneLine(title, 120)
		}
		return "update_steps"
	default:
		return name
	}
}

func activeOrDoneStepTitle(args map[string]any) string {
	if args == nil {
		return ""
	}
	steps, ok := args["steps"].([]any)
	if !ok {
		return ""
	}
	var first, lastDone string
	for _, entry := range steps {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		title, _ := m["title"].(string)
		title = strings.TrimSpace(title)
		if title == "" {
			continue
		}
		if first == "" {
			first = title
		}
		switch status, _ := m["status"].(string); status {
		case "in_progress":
			return title
		case "done":
			lastDone = title
		}
	}
	if lastDone != "" {
		return lastDone
	}
	return first
}

func firstArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := args[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func summarizeStepText(s string) string {
	return clipOneLine(s, 160)
}

func clipOneLine(s string, maxRunes int) string {
	one := strings.Join(strings.Fields(s), " ")
	if one == "" || maxRunes <= 0 {
		return one
	}
	runes := []rune(one)
	if len(runes) <= maxRunes {
		return one
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

// stripTurnErrorNotice separates the trailing "⚠ <error>" warning chunk emitted
// by agy acp on model errors from any preceding assistant prose.
func stripTurnErrorNotice(text string) (clean, notice string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", ""
	}
	if text == "⚠" || strings.HasPrefix(text, "⚠ ") {
		return "", strings.TrimSpace(strings.TrimPrefix(text, "⚠"))
	}
	if idx := strings.LastIndex(text, "\n⚠"); idx >= 0 {
		rest := text[idx+len("\n⚠"):]
		if rest == "" || strings.HasPrefix(rest, " ") {
			return strings.TrimSpace(text[:idx]), strings.TrimSpace(rest)
		}
	}
	return text, ""
}

// resolveTurnTranscript reconciles ACP stop/error results with the latest turn
// in transcript_full.jsonl. Only completed turns are inspected so an RPC-failed
// turn (such as an immediate quota error) never picks up an earlier turn's
// transcript state.
func resolveTurnTranscript(status, errText, lastStep, prevRetryStep, text, transcript string) (outStatus, outErr, outLastStep, outText string, modelErrFailed bool) {
	outStatus = status
	outErr = errText
	outLastStep = lastStep
	outText = text
	if status == "completed" && transcript != "" {
		tt := inspectTranscriptTurn(transcript)
		if tt.failed {
			modelErrFailed = true
			outStatus = "failed"
			var notice string
			outText, notice = stripTurnErrorNotice(text)
			outErr = tt.errText
			if outErr == "" {
				outErr = notice
			}
			if outErr == "" {
				outErr = "model turn ended with an error"
			}
			switch {
			case tt.lastStep != "":
				outLastStep = tt.lastStep
			case outLastStep == "" && prevRetryStep != "":
				outLastStep = prevRetryStep
			}
		} else {
			outLastStep = ""
			if outText == "" {
				outText = tt.reply
			}
		}
	}
	if outStatus != "failed" {
		outLastStep = ""
	}
	return outStatus, outErr, outLastStep, outText, modelErrFailed
}

// modelErrorRetryMessage formats the automatic panel continuation sent when a
// Gemini turn stops mid-stream on a model error.
func modelErrorRetryMessage(errText, lastStep string) string {
	reason := clipOneLine(errText, 300)
	var b strings.Builder
	if reason != "" {
		fmt.Fprintf(&b, "The previous turn was interrupted by a model error (%s).", reason)
	} else {
		b.WriteString("The previous turn was interrupted by a model error.")
	}
	if step := clipOneLine(lastStep, 160); step != "" {
		fmt.Fprintf(&b, "\nContinue from the last completed step: %s", step)
	} else {
		b.WriteString("\nContinue from where the turn stopped.")
	}
	return action.PanelMessage(action.PanelModelRetry, b.String())
}
