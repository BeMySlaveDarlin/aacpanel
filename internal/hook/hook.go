// Package hook answers the hooks of claude the executor serves:
// aacpanel-exec hook <name> reads the payload of the event on stdin and
// answers on stdout. A hook of the executor needs neither python nor the
// tree of the panel on the machine, only the binary every install has.
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// A hook never holds the session it serves, so every one of them exits 0,
// whatever befalls it. An exit of 2 is claude's word for "hold": a Stop hook
// that exits 2 does not let the session stop and is asked again at the next
// stop, a loop that lasts as long as the hook keeps failing; a PreToolUse hook
// refuses the call, a UserPromptSubmit one throws the prompt away. What a hook
// has to say goes in the JSON of its answer instead: a Stop is held by
// {"decision": "block", "reason": …}, which lets the turn go on for one round
// with the reason, and the stop after that round comes with stop_hook_active.
// A Go panic exits 2 as well; the dispatcher takes it back and says it on
// stderr, which claude shows in its log and passes over.

// Command is the word of the executor's command line that answers a hook:
// aacpanel-exec hook <name>.
const Command = "hook"

// HeldEnv marks a session whose holder answers its stream hooks. PIDEnv
// identifies a callback invocation, where claude is a sibling of the hook.
const (
	HeldEnv = "AACP_HOOKS_HELD"
	PIDEnv  = "AACP_HOOK_PID"
	// CodexHomeEnv names the home whose hooks.json installed this command.
	// A default codex home need not be present in the daemon's environment.
	CodexHomeEnv = "AACP_HOOK_CODEX_HOME"
)

// HeldEvent is the event the holder serves for a hook, empty for hooks that
// still belong to settings. The same list keeps settings calls silent.
func HeldEvent(name string) string {
	switch name {
	case "prompt-stamp":
		return "UserPromptSubmit"
	case "checklist-reminder", "background-reminder", "turn":
		return "Stop"
	}
	return ""
}

// Reply is what a hook answers: nothing, the event held with a reason, a
// tool call refused, or words for the model beside the event.
type Reply struct {
	// Block holds the event: a Stop goes on for a round with the reason as
	// its prompt, a tool call is refused with it.
	Block string
	// Deny refuses a tool call with the reason, said to the model, as the
	// permission decision of a PreToolUse: the form codex takes as well.
	Deny string
	// Context is said to the model as additional context of the event, which
	// holds nothing.
	Context string
}

// handler is a hook of the executor: the event it answers and the answer to
// a payload at a moment.
type handler struct {
	// Event is the event the hook answers, and Also the others it answers
	// as well. The word after the hook's name says which, as it did to the
	// script whose work the hook does; without one the hook answers Event.
	Event string
	Also  []string
	// Wait is the longest the hook may take to answer, nothing for one that
	// answers at once. The kit's timeout for the hook is longer: claude kills
	// a hook at its timeout, and the answer of a hook killed mid-wait is lost.
	Wait   time.Duration
	Answer func(event string, payload []byte, now time.Time) Reply
}

// handlers are the hooks the executor serves, by the name the command of the
// hook gives: the base name of the script of the panel's tree whose work it
// does.
var handlers = map[string]handler{
	"task-context":        {Event: "SessionStart", Answer: taskContext},
	"turn":                {Event: "Stop", Wait: turnWait, Answer: turn},
	"artifact-copy":       {Event: "PostToolUse", Wait: copyWait, Answer: copyPage},
	"ask-hook":            {Event: "PreToolUse", Wait: relayWait, Answer: relayQuestion},
	"background-reminder": {Event: "Stop", Answer: remindBackground},
	"checklist-reminder":  {Event: "Stop", Wait: checklistWait, Answer: remindChecklist},
	"context-guard":       {Event: "Stop", Answer: guardContext},
	"heavy-gate":          {Event: "PreToolUse", Answer: gateHeavy},
	"prompt-stamp":        {Event: "UserPromptSubmit", Answer: stampPrompt},
}

// Wait is the longest the hook of the name may take to answer.
func Wait(name string) time.Duration {
	return handlers[name].Wait
}

// Names are the hooks the executor serves, in order.
func Names() []string {
	names := make([]string, 0, len(handlers))
	for name := range handlers {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Run answers one event: args name the hook, in carries its payload. The
// answer goes to out and what went wrong to errs. The exit is 0 for every
// event and every outcome — an unknown name, a payload that does not read, a
// hook that panics — for the reason above.
func Run(args []string, in io.Reader, out, errs io.Writer) int {
	return RunWithGuide(args, in, out, errs, nil)
}

// RunWithGuide supplies the compiled-in tool guide from the entry point. The
// toolset depends on the stream holder, which itself uses hooks.
func RunWithGuide(args []string, in io.Reader, out, errs io.Writer, guide func(bool) string) int {
	if len(args) == 0 {
		fmt.Fprintf(errs, "aacpanel-exec hook: no hook named; the executor serves %s\n", strings.Join(Names(), ", "))
		return 0
	}
	name := args[0]
	// No holder serves agy: its hooks are answered here, wherever it runs.
	agy := fromAgy()
	if !agy && HeldEvent(name) != "" && os.Getenv(HeldEnv) == "1" && os.Getenv(PIDEnv) == "" {
		return 0
	}
	h, ok := handlers[name]
	if !ok {
		fmt.Fprintf(errs, "aacpanel-exec hook: no hook %q; the executor serves %s\n", name, strings.Join(Names(), ", "))
		return 0
	}
	if name == "task-context" && guide != nil {
		h.Answer = func(_ string, payload []byte, _ time.Time) Reply {
			return taskContextWithGuide(payload, guide)
		}
	}
	event := h.Event
	if len(args) > 1 && !agy {
		if args[1] != h.Event && !slices.Contains(h.Also, args[1]) {
			fmt.Fprintf(errs, "aacpanel-exec hook %s: it does not answer %s\n", name, args[1])
			return 0
		}
		event = args[1]
	}
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(errs, "aacpanel-exec hook %s: %v\n", name, p)
		}
	}()
	payload, err := io.ReadAll(in)
	if err != nil {
		fmt.Fprintf(errs, "aacpanel-exec hook %s: the payload: %v\n", name, err)
		return 0
	}
	if agy {
		runAgy(name, h, payload, out, errs, time.Now())
		return 0
	}
	if err := answer(out, event, h.Answer(event, payload, time.Now())); err != nil {
		fmt.Fprintf(errs, "aacpanel-exec hook %s: the answer: %v\n", name, err)
	}
	return 0
}

// answer writes a reply as claude reads it, and nothing for an empty one.
func answer(out io.Writer, event string, r Reply) error {
	var v any
	switch {
	case r.Block != "":
		v = map[string]any{"decision": "block", "reason": r.Block}
	case r.Deny != "":
		v = map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event,
			"permissionDecision": "deny", "permissionDecisionReason": r.Deny}}
	case r.Context != "":
		v = map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event, "additionalContext": r.Context}}
	default:
		return nil
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
