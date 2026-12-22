package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"aacpanel/internal/hook"
	"aacpanel/internal/hostproc"
)

type hookMatcher struct {
	Matcher     string   `json:"matcher"`
	CallbackIDs []string `json:"hookCallbackIds"`
}

// The hook gets time to return after its own wait, as it does in the kit.
// Tests shorten the grace, put a stand-in at the installed path and lay out
// a process table of their own.
var (
	hookGrace      = 5 * time.Second
	hookExecutable = os.Executable
	procDir        = "/proc"
)

// onHook runs beside the reader: claude can ask another callback or report
// state while a hook is still working. Every outcome gets an answer, since
// a request left unanswered would hold the turn indefinitely.
func (h *Holder) onHook(requestID, name string, input json.RawMessage) {
	response := map[string]json.RawMessage{}
	defer func() {
		if p := recover(); p != nil {
			h.logf("the %s hook failed inside the holder: %v\n%s", name, p, debug.Stack())
		}
		_ = h.write(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "success", "request_id": requestID, "response": response,
		}})
	}()
	event := hook.HeldEvent(name)
	var payload struct {
		Event string `json:"hook_event_name"`
	}
	if event == "" || json.Unmarshal(input, &payload) != nil || payload.Event != event {
		return
	}
	ctx, cancel := context.WithTimeout(h.hookCtx, hook.Wait(name)+hookGrace)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.hookPath, hook.Command, name, event)
	cmd.Dir = h.spec.Dir
	cmd.Env = h.hookEnv()
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = io.Discard
	// A child keeping stdout open must not outlive the deadline of the hook.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		h.logf("the %s hook did not answer: %v", name, err)
		return
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return
	}
	var answer map[string]json.RawMessage
	if err := json.Unmarshal(out, &answer); err != nil || answer == nil {
		h.logf("the %s hook did not answer with a JSON object", name)
		return
	}
	response = answer
}

// claudeEnv is the environment claude runs with. The wrapper of the contours
// picks the account by the directory and execs claude with CLAUDE_CONFIG_DIR
// of its own, so the environment the holder started it with names no
// account: a hook given that one reads the limits and the checklist of the
// first contour, and the menu of the models would be kept for an account the
// session is not on. The start environment stands in only when the process
// cannot be read.
func (h *Holder) claudeEnv() []string {
	if vars := hostproc.Environ(procDir, h.cmd.Process.Pid); vars != nil {
		return vars
	}
	return h.cmd.Environ()
}

// hookEnv is the environment a hook from settings inherits as claude's child.
func (h *Holder) hookEnv() []string {
	return append(h.claudeEnv(), hook.PIDEnv+"="+strconv.Itoa(h.cmd.Process.Pid))
}
