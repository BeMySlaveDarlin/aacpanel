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

// held are the hooks the holder of claude's stream answers as callbacks, in
// the order it registers them with claude at its greeting.
var held = []string{"prompt-stamp", "checklist-reminder", "background-reminder", "turn", "plugin-policy"}

// Held are the hooks the holder answers, in the order it registers them.
func Held() []string { return slices.Clone(held) }

// HeldEvent is the event the holder serves for a hook, empty for hooks that
// still belong to settings. The same list keeps settings calls silent.
func HeldEvent(name string) string {
	if !slices.Contains(held, name) {
		return ""
	}
	return handlers[name].Event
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
	// Ask forces a permission prompt for a PreToolUse tool call even when auto
	// mode or an allow rule would otherwise let it run.
	Ask string
	// Allow permits a PreToolUse tool call with the given reason.
	Allow string
	// Context is said to the model as additional context of the event, which
	// holds nothing.
	Context string
}

// Spec is a hook as the agents run it: the events it answers, the tool it
// stands under, the time it is given and what its command needs. The
// executor answers by it, and the installer wires claude, codex and agy by
// it: the installer adds only the part of the kit a hook belongs to.
type Spec struct {
	// Event is claude's event the hook answers, and Also the others it
	// answers as well. The word after the hook's name says which, as it did to the
	// script whose work the hook does; without one the hook answers Event.
	Event string
	Also  []string
	// Matcher is claude's tool the hook stands under, none for every one.
	Matcher string
	// Timeout is the seconds the kit gives the hook, none for claude's own:
	// longer than its Wait, since claude kills a hook at its timeout and the
	// answer of a hook killed mid-wait is lost.
	Timeout int
	// State is a hook that reads the collector's snapshot or keeps files of
	// its own in the state directory: a state directory other than the
	// default is named in its command.
	State bool
	// Codex is a hook codex runs as well, from the hooks.json of its home,
	// and Agy one agy runs as well, on agy's event that stands for Event
	// (AgyEvent).
	Codex, Agy bool
}

// handler is a hook of the executor: what it is, and the answer to a payload
// at a moment.
type handler struct {
	Spec
	// Wait is the longest the hook may take to answer, nothing for one that
	// answers at once.
	Wait   time.Duration
	Answer func(event string, payload []byte, now time.Time) Reply
}

// handlers are the hooks the executor serves, by the name the command of the
// hook gives: the base name of the script of the panel's tree whose work it
// does.
var handlers = map[string]handler{
	"task-context":        {Spec: Spec{Event: "SessionStart", Timeout: 3, Codex: true, Agy: true}, Answer: taskContext},
	"turn":                {Spec: Spec{Event: "Stop", Timeout: 20, Codex: true, Agy: true}, Wait: turnWait, Answer: turn},
	"artifact-copy":       {Spec: Spec{Event: "PostToolUse", Matcher: copyTool, Timeout: 10}, Wait: copyWait, Answer: copyPage},
	"ask-hook":            {Spec: Spec{Event: "PreToolUse", Matcher: relayTool, Timeout: 5, Codex: true}, Wait: relayWait, Answer: relayQuestion},
	"background-reminder": {Spec: Spec{Event: "Stop", Timeout: 5, State: true, Codex: true, Agy: true}, Answer: remindBackground},
	"checklist-reminder":  {Spec: Spec{Event: "Stop", Timeout: 20, Codex: true, Agy: true}, Wait: checklistWait, Answer: remindChecklist},
	"context-guard":       {Spec: Spec{Event: "Stop"}, Answer: guardContext},
	"heavy-gate":          {Spec: Spec{Event: "PreToolUse", Matcher: gateTool, Timeout: 5, Codex: true, Agy: true}, Answer: gateHeavy},
	"plugin-policy":       {Spec: Spec{Event: "PreToolUse", Matcher: pluginPolicyMatcher, Timeout: 5}, Wait: pluginPolicyWait, Answer: checkPluginPolicy},
	"prompt-stamp":        {Spec: Spec{Event: "UserPromptSubmit", Timeout: 5, State: true, Codex: true, Agy: true}, Answer: stampPrompt},
}

// Of is the hook of the name, and whether the executor serves one.
func Of(name string) (Spec, bool) {
	h, ok := handlers[name]
	return h.Spec, ok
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

// Guide is the panel's tool guide a session starts with: agy's for a Gemini
// session, claude's otherwise, with the task registry's tools when registry.
type Guide func(agy, registry bool) string

// RunWithGuide supplies the compiled-in tool guide from the entry point. The
// toolset depends on the stream holder, which itself uses hooks.
func RunWithGuide(args []string, in io.Reader, out, errs io.Writer, guide Guide) int {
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
	case r.Ask != "":
		v = map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event,
			"permissionDecision": "ask", "permissionDecisionReason": r.Ask}}
	case r.Allow != "":
		v = map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event,
			"permissionDecision": "allow", "permissionDecisionReason": r.Allow}}
	case r.Context != "":
		v = map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event, "additionalContext": r.Context}}
	default:
		return nil
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
