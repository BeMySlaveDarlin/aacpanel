package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/hostcfg"
)

// agy, Google's Antigravity CLI, runs the hooks of ~/.gemini/config/hooks.json
// with a protocol of its own: the event's payload in camelCase on stdin —
// conversationId, cwd, lastUserInput, toolCall {name, args} — and a JSON
// answer of its own words on stdout. The installer marks the command of every
// hook it puts there with AgyEnv, and the dispatcher reads the payload into
// claude's shape, which the hooks read, and says the reply in agy's words:
//
//   - PreToolUse: a refusal is {"decision": "deny"}; anything else is
//     {"decision": "allow"}, which agy documents as "Allows the tool call to
//     proceed, delegating to the next hook or default policy" — the person's
//     rules and agy's own questions stand. auto_approve would skip the
//     question agy's policy asks, and a hook of the panel never answers it.
//   - Stop: a hold is {"decision": "continue", "reason": …}, a round more
//     with the reason as a system message; the round after it comes with
//     continuationActive, which reads as claude's stop_hook_active.
//   - SessionStart and PreInvocation: words for the model go as a system
//     message of injectSteps.
//
// PreInvocation comes before every call of the model, a turn calling it many
// times; it stands for claude's UserPromptSubmit only at the first call after
// a new input of the person, and the hooks of it are silent on the rest. agy
// keeps an injected step in the conversation for good, so the same words at
// every call would fill the context.

// AgyEnv marks a command agy runs from its hooks.json.
const AgyEnv = "AACP_HOOK_AGY"

// AgyShell is agy's tool that runs a shell command, claude's Bash; its
// command line is the argument CommandLine.
const AgyShell = "run_command"

// agyEvents are claude's events the events of agy stand for.
var agyEvents = map[string]string{
	"SessionStart":  "SessionStart",
	"PreToolUse":    "PreToolUse",
	"PreInvocation": "UserPromptSubmit",
	"Stop":          "Stop",
}

// AgyEvent is agy's event that stands for claude's, none where agy has none.
func AgyEvent(event string) string {
	for agy, claude := range agyEvents {
		if claude == event {
			return agy
		}
	}
	return ""
}

// AgyTool is agy's tool that stands for claude's a hook matches, none where
// agy has none.
func AgyTool(tool string) string {
	if tool == gateTool {
		return AgyShell
	}
	return ""
}

// fromAgy tells whether agy runs the hook.
func fromAgy() bool { return os.Getenv(AgyEnv) == "1" }

// agyPayload is what the hooks read of agy's payload.
type agyPayload struct {
	Conversation     string `json:"conversationId"`
	RootConversation string `json:"rootConversationId"`
	Cwd              string `json:"cwd"`
	LastUserInput    string `json:"lastUserInput"`
	TranscriptPath   string `json:"transcriptPath"`
	ArtifactDir      string `json:"artifactDirectoryPath"`
	Event            string `json:"hookEventName"`
	ToolCall         struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"toolCall"`
	ContinuationActive bool   `json:"continuationActive"`
	FullyIdle          *bool  `json:"fullyIdle"`
	Error              string `json:"error"`
}

// fromAgyPayload is agy's payload in claude's shape, and claude's event it
// stands for. agy's transcript is no transcript of claude's and is never passed
// under transcript_path: a hook of claude's would misread it. agy's own hook
// paths read agy_transcript and agy_artifact_dir instead.
func fromAgyPayload(raw []byte) (event string, payload []byte, p agyPayload, err error) {
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", nil, p, err
	}
	event, ok := agyEvents[p.Event]
	if !ok {
		return "", nil, p, fmt.Errorf("agy's event %q is none the hooks answer", p.Event)
	}
	in := map[string]any{
		"session_id":       p.Conversation,
		"cwd":              p.Cwd,
		"hook_event_name":  event,
		"prompt":           p.LastUserInput,
		"stop_hook_active": p.ContinuationActive,
	}
	if p.RootConversation != "" && p.RootConversation != p.Conversation {
		in["agent_id"] = p.Conversation
	}
	if p.TranscriptPath != "" {
		in["agy_transcript"] = p.TranscriptPath
	}
	if p.ArtifactDir != "" {
		in["agy_artifact_dir"] = p.ArtifactDir
	}
	if p.ToolCall.Name != "" {
		tool := p.ToolCall.Name
		if tool == AgyShell {
			tool = gateTool
		}
		command, _ := p.ToolCall.Args["CommandLine"].(string)
		in["tool_name"], in["tool_input"] = tool, map[string]any{"command": command}
	}
	if p.FullyIdle != nil {
		in["fully_idle"] = *p.FullyIdle
	}
	if p.Error != "" {
		in["agy_error"] = p.Error
	}
	payload, err = json.Marshal(in)
	return event, payload, p, err
}

// runAgy answers an event of agy with the hook h: the payload read into
// claude's shape, the reply said in agy's words.
func runAgy(name string, h handler, raw []byte, out, errs io.Writer, now time.Time) {
	event, payload, p, err := fromAgyPayload(raw)
	if err != nil {
		fmt.Fprintf(errs, "aacpanel-exec hook %s: %v\n", name, err)
		return
	}
	if event != h.Event && !slices.Contains(h.Also, event) {
		fmt.Fprintf(errs, "aacpanel-exec hook %s: it does not answer agy's %s\n", name, p.Event)
		return
	}
	var r Reply
	if p.Event != "PreInvocation" || newInput(hostcfg.Load().StateDir, p.Conversation, p.LastUserInput) {
		r = h.Answer(event, payload, now)
	}
	if err := answerAgy(out, p.Event, r); err != nil {
		fmt.Fprintf(errs, "aacpanel-exec hook %s: the answer: %v\n", name, err)
	}
}

// answerAgy writes a reply as agy reads it on the event of agy's name.
func answerAgy(out io.Writer, event string, r Reply) error {
	var v map[string]any
	switch event {
	case "PreToolUse":
		v = map[string]any{"decision": "allow"}
		if why := r.Deny + r.Block; why != "" {
			v = map[string]any{"decision": "deny", "reason": why}
		}
	case "Stop":
		// Any decision but continue lets the stop be.
		v = map[string]any{"decision": "stop"}
		if why := r.Block + r.Context; why != "" {
			v = map[string]any{"decision": "continue", "reason": why}
		}
	default:
		v = map[string]any{}
		if r.Context != "" {
			v["injectSteps"] = []any{map[string]any{"systemMessage": map[string]any{"systemMessage": r.Context}}}
		}
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// newInput tells whether the input of a conversation is new since the last
// PreInvocation the hooks spoke to, and marks it. A mark that cannot be
// written says no: the words would come again at every call of the model.
// The marks are the stamp's files of the state directory and go with its
// sweep.
func newInput(dir, conversation, input string) bool {
	if conversation == "" || notSession.MatchString(conversation) {
		return false
	}
	sum := sha256.Sum256([]byte(input))
	mark := hex.EncodeToString(sum[:])
	path := filepath.Join(dir, "stamp-input-"+conversation+".state")
	if was, err := os.ReadFile(path); err == nil && string(was) == mark {
		return false
	}
	return replaceFile(path, []byte(mark)) == nil
}

// expandHome resolves a leading ~/ in paths agy puts in its hook payloads.
func expandHome(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if after, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, after)
		}
	}
	return path
}

// agyHomeFromArtifact derives agy's data directory from an artifactDirectoryPath
// of the form <home>/antigravity-cli/brain/<id> or <home>/antigravity/brain/<id>.
func agyHomeFromArtifact(dir string) string {
	if dir == "" {
		return ""
	}
	clean := filepath.Clean(expandHome(dir))
	brain := filepath.Dir(clean)
	if filepath.Base(brain) != "brain" {
		return ""
	}
	app := filepath.Dir(brain)
	if base := filepath.Base(app); base != "antigravity-cli" && base != "antigravity" {
		return ""
	}
	home := filepath.Dir(app)
	if home == "" || home == "." || home == string(filepath.Separator) {
		return ""
	}
	return home
}

// agyPersonalHome is the default ~/.gemini home of the user running the hook.
func agyPersonalHome() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".gemini")
}

// remindAgyBackground reminds a conversation of agy of background work left
// running long. agy says only whether the conversation is fully idle at its
// stop, so the mark measures how long background work has stayed present
// across stops, as the codex reminder measures terminals; it names no task.
func remindAgyBackground(p map[string]any, now time.Time) Reply {
	if p["hook_event_name"] != "Stop" || truthy(p["stop_hook_active"]) {
		return Reply{}
	}
	id, _ := p["session_id"].(string)
	if id == "" || notSession.MatchString(id) {
		return Reply{}
	}
	path := filepath.Join(marksDir(), id+".json")
	if idle, ok := p["fully_idle"].(bool); !ok || idle {
		_ = os.Remove(path)
		return Reply{}
	}
	stamp := seconds(now)
	marks := loadMarks(path)
	m, seen := marks["background"]
	if !seen {
		m.First = stamp
	}
	age := stamp - m.First
	due := age >= firstRemind && stamp-m.Reminded >= repeatRemind
	if due {
		m.Reminded = stamp
	}
	if !saveMarks(path, map[string]mark{"background": m}, now) || !due {
		return Reply{}
	}
	return Reply{Block: fmt.Sprintf("This conversation has had background work running at successive stops for %d min. "+
		"Review it with manage_task and kill what has done its job or is no longer needed. "+
		"If it is still needed, end the turn without a word about this. "+
		"This reminder names no task and asks at most once in %d hours.",
		int(math.Floor(age/60)), int(repeatRemind/3600))}
}
