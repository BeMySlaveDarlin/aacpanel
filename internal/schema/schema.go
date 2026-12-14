// Package schema describes the launch parameters of the profile map as data:
// what each one is, where it may be stored, what its options mean, what an
// absent value leaves to, when a live session takes a change and which agent
// it is for. The service validates the map and draws its screens by it; the
// claude launcher reads exactly its common keys and claude's, and a test holds
// the two lists equal.
package schema

import (
	"regexp"
	"slices"

	"aacpanel/internal/action"
	"aacpanel/internal/sessionintent"
)

// Kind is how a value is typed, and so how a screen edits it.
type Kind string

const (
	KindEnum  Kind = "enum"
	KindModel Kind = "model"
	// KindCodexModel is a model of the codex catalogue: picked from the list
	// the codex daemon gives, never typed.
	KindCodexModel Kind = "codexModel"
	// KindAgyModel is a Gemini model of the agy catalogue: picked from the list
	// agy gives, never typed.
	KindAgyModel Kind = "agyModel"
	KindBool     Kind = "bool"
	KindInt      Kind = "int"
	KindText     Kind = "text"
	KindKV       Kind = "kv"
	KindTokens   Kind = "tokens"
)

// The agents a project's sessions start as. A parameter names the one it is
// for; a parameter of both names none. agy's accounts have homes in a working
// contour before the panel starts sessions of it.
const (
	AgentClaude = "claude"
	AgentCodex  = "codex"
	AgentAgy    = "agy"
)

// Level is where a value may be stored.
type Level string

const (
	LevelContour Level = "contour"
	LevelGroup   Level = "group"
	LevelProject Level = "project"
)

var allLevels = []Level{LevelContour, LevelGroup, LevelProject}

// Merge is how a project's value lies over its contour's.
type Merge string

const (
	// MergeOverride: the project's value replaces the contour's.
	MergeOverride Merge = "override"
	// MergeByKey: the project's keys replace the contour's one by one.
	MergeByKey Merge = "merge_by_key"
)

// Live is when a change reaches a session that is already running.
type Live string

const (
	// LiveNow: the session takes it by an action, without a restart.
	LiveNow Live = "now"
	// LiveOnMove: a move between tmux and the stream restarts the
	// process with the project's parameters, and the change goes with it.
	LiveOnMove Live = "on move"
	// LiveNextStart: only a new process takes it.
	LiveNextStart Live = "next start"
)

// Transports a live mark is given for.
const (
	TransportTmux   = "tmux"
	TransportStream = "stream"
)

// Option is one value an enum takes, with what choosing it means.
type Option struct {
	Value   string `json:"value"`
	Label   string `json:"label"`
	Meaning string `json:"meaning,omitempty"`
}

// Param is one launch parameter.
type Param struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Help  string `json:"help,omitempty"`
	Kind  Kind   `json:"kind"`
	// Agent is the agent the parameter is for: claude, codex, agy, or empty for
	// one every agent reads. A screen lays the parameters of each agent out apart.
	Agent string `json:"agent,omitempty"`
	// Levels are where a value may be stored.
	Levels []Level `json:"levels"`
	// Options are the values offered, in order. Held are accepted where they
	// are stored but never offered: they are chosen on the host or not at all.
	Options []Option `json:"options,omitempty"`
	Held    []string `json:"held,omitempty"`
	// Unset is what an absent value leaves to — the outcome, never "not set".
	Unset string `json:"unset"`
	Merge Merge  `json:"merge"`
	// Live says per transport when a change reaches a running session.
	Live map[string]Live `json:"live"`

	Unit   string `json:"unit,omitempty"`
	Min    int    `json:"min,omitempty"`
	Max    int    `json:"max,omitempty"`
	MaxLen int    `json:"maxLen,omitempty"`
	// Reserved are env keys a map may not set, each with the reason.
	Reserved map[string]string `json:"reserved,omitempty"`
	// Forbidden are arguments a map may not add, each with the reason.
	Forbidden map[string]string `json:"forbidden,omitempty"`

	// Default is what the panel takes where no level says anything; null
	// leaves it to claude, and Unset says what that is.
	Default any `json:"default"`
	// Host marks a parameter the launch does not pass to claude: the panel
	// or its host reads it, independently of the agent's command line.
	Host bool `json:"host,omitempty"`
}

// Retired is a key that means nothing any more.
type Retired struct {
	Key string `json:"key"`
	Why string `json:"why"`
}

const accountRoute = "moves the session into another account — change the contour instead"

const ownFlag = "the panel sets it from its own parameter"

// What New and a restart of a project start, and the keys of each agent's
// launch: a key of one agent is passed over by the launch of the other.
var params = []Param{
	{
		Key: "reviveAfterReboot", Label: "Revive after reboot", Kind: KindBool,
		Levels: allLevels, Default: true, Host: true,
		Help:  "resume root sessions after the host reboots, without a message; paused sessions keep their pause",
		Unset: "On", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "reviveAtOnce", Label: "Revive at once", Kind: KindBool,
		Levels: allLevels, Default: false, Host: true,
		Help:  "resume root sessions right after the host boots without waiting for the reboot delay; children still wait with the rest",
		Unset: "Off", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "agent", Label: "Agent", Kind: KindEnum,
		Levels: allLevels,
		Help:   "what New and a restart of a project start; a session that runs keeps its agent",
		Options: []Option{
			{Value: AgentClaude, Label: "Claude Code", Meaning: "claude, as the Claude tab says"},
			{Value: AgentCodex, Label: "Codex", Meaning: "a thread of the codex daemon of the contour, as the Codex tab says"},
			{Value: AgentAgy, Label: "Gemini", Meaning: "a session of agy on ACP or in terminal, as the Gemini tab says"},
		},
		Unset: "Claude Code", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNextStart, TransportStream: LiveNextStart},
	},
	{
		Key: "transport", Label: "Where it lives", Kind: KindEnum, Agent: AgentClaude,
		Levels: allLevels,
		Options: []Option{
			{Value: TransportStream, Label: "In panel",
				Meaning: "the panel answers with structure; no window on the host"},
			{Value: TransportTmux, Label: "In terminal",
				Meaning: "a terminal session on the host; the panel types keys and reads the screen"},
		},
		Unset: "In terminal", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveOnMove, TransportStream: LiveOnMove},
	},
	{
		Key: "model", Label: "Model", Kind: KindModel, Agent: AgentClaude,
		Levels: allLevels,
		Unset:  "the account's model", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "effort", Label: "Effort", Kind: KindEnum, Agent: AgentClaude,
		Levels: allLevels,
		Help:   "ultracode is not among them: claude does not take it at launch, a live session takes it from the composer",
		Options: []Option{
			{Value: "low", Label: "Low"},
			{Value: "medium", Label: "Medium"},
			{Value: "high", Label: "High"},
			{Value: "xhigh", Label: "Extra"},
			{Value: "max", Label: "Max"},
		},
		Unset: "the account's effort", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "permissionMode", Label: "Permissions", Kind: KindEnum, Agent: AgentClaude,
		Levels: allLevels,
		Options: []Option{
			{Value: "plan", Label: "Plan", Meaning: "plans first, changes nothing"},
			{Value: "default", Label: "Ask", Meaning: "asks before every change"},
			{Value: "acceptEdits", Label: "Accept edits", Meaning: "file edits go through, the rest asks"},
			{Value: "auto", Label: "Auto", Meaning: "claude decides what to ask"},
		},
		Held:  []string{"bypassPermissions", "dontAsk"},
		Unset: "the account's mode", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNextStart, TransportStream: LiveNow},
	},
	{
		Key: "remoteControl", Label: "Remote Control", Kind: KindBool, Agent: AgentClaude,
		Levels: allLevels,
		Help:   "the session is reachable from the Claude app and claude.ai",
		Unset:  "Off", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "intent", Label: "First message", Kind: KindText,
		Levels: allLevels,
		Help:   "sent right after the start — to a new session and to a resumed one alike; empty cancels the inherited message",
		Unset:  "the conversation opens empty", Merge: MergeOverride, MaxLen: action.IntentMax,
		Live: map[string]Live{TransportTmux: LiveNextStart, TransportStream: LiveNextStart},
	},
	{
		Key: "panelTools", Label: "Panel tools", Kind: KindBool,
		Levels: allLevels, Default: true,
		Help: "the session gets the panel's tools over MCP: the checklist of its work, briefs, a call to the " +
			"phone, credentials asked for in a notepad of the panel, its own restart, letters to other sessions and " +
			"new sessions opened as projects of the map. " +
			"A session started by hand outside the panel does not have them",
		Unset: "On", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveOnMove, TransportStream: LiveOnMove},
	},
	{
		Key: "parentQuestions", Label: "Questions to parent", Kind: KindBool,
		Levels: allLevels, Default: true, Host: true,
		Help:  "a child's questions and overdue claims go to the conversation that opened it before the phone is called; permissions and requests go straight to the person",
		Unset: "On for children opened through session_open", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "parentQuestionWait", Label: "Wait for parent", Kind: KindInt, Unit: "min", Min: 1, Max: 60,
		Levels: allLevels, Default: 5, Host: true,
		Help:  "how long the parent has to answer before an outstanding question is pushed to the person",
		Unset: "5 minutes", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "claimDue", Label: "Claim due", Kind: KindInt, Unit: "min", Min: 1, Max: 1440, Host: true,
		Levels: allLevels,
		Help:   "the due of incoming claims when their sender gives none; overdue claims remind the recipient, then its parent and sender, then the person",
		Unset:  "No due and no reminders", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "contextCap", Label: "Context cap", Kind: KindInt, Unit: "%", Min: CapMin, Max: CapMax,
		Levels: allLevels, Default: CapDefault, Host: true,
		Help: "the share of the model's window a session works up to: past it, or idle for ten minutes close " +
			"under it, a session with Auto restart wraps up and starts afresh; without Auto restart the prompt " +
			"stamp names it as the point to finalize from; Codex in terminal uses only this finalize threshold",
		Unset: "80% of the model's window", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "autoRestart", Label: "Auto restart", Kind: KindBool,
		Levels: allLevels, Default: false, Host: true,
		Help: "the service asks the session to save its work past the context cap, then restarts it in the same place; " +
			"Codex threads must run in panel, not in terminal",
		Unset: "Off", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "restartIntent", Label: "Message after a restart", Kind: KindText, MaxLen: action.IntentMax,
		Levels: allLevels, Host: true,
		Help:  "the first message of the session a restart brings up, automatic or asked for; Codex restarts require running in panel",
		Unset: "the session comes back without a message and waits", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: sessionintent.Quick, Label: "Quick phrases", Kind: KindText,
		Levels: allLevels, Host: true, Default: sessionintent.DefaultQuick,
		Help:  "up to five phrases, one per line, up to 200 characters each; blank lines are ignored and an empty list inherits",
		Unset: "the panel's quick phrases", Merge: MergeOverride,
		Live: map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow},
	},
	{
		Key: "env", Label: "Environment", Kind: KindKV, Agent: AgentClaude,
		Levels: allLevels,
		Unset:  "the host's own environment", Merge: MergeByKey,
		Reserved: map[string]string{
			"CLAUDE_CONFIG_DIR":       accountRoute,
			"CLAUDE_CODE_OAUTH_TOKEN": accountRoute,
			"CLAUDE_PROFILE":          "the router's own variable",
		},
		Live: map[string]Live{TransportTmux: LiveOnMove, TransportStream: LiveOnMove},
	},
	{
		Key: "args", Label: "Extra arguments", Kind: KindTokens, Agent: AgentClaude,
		Levels: allLevels,
		Help:   "added to the end of the claude command, a word each — a lower level replaces the inherited list",
		Unset:  "none", Merge: MergeOverride,
		Forbidden: map[string]string{
			"--model":                  ownFlag,
			"--effort":                 ownFlag,
			"--permission-mode":        ownFlag,
			"--remote-control":         ownFlag,
			"-n":                       ownFlag,
			"--name":                   ownFlag,
			"--resume":                 "the panel resumes a conversation itself",
			"--session-id":             "the panel names the conversation itself",
			"-p":                       "the panel decides where the session lives",
			"--print":                  "the panel decides where the session lives",
			"--input-format":           "the stream sets it",
			"--output-format":          "the stream sets it",
			"--permission-prompt-tool": "the stream sets it",
		},
		Live: map[string]Live{TransportTmux: LiveOnMove, TransportStream: LiveOnMove},
	},
	{
		Key: "codexTransport", Label: "Where it lives", Kind: KindEnum, Agent: AgentCodex,
		Levels: allLevels,
		Options: []Option{
			{Value: "daemon", Label: "In panel",
				Meaning: "the thread lives in the daemon of the contour, and the panel is its client"},
			{Value: TransportTmux, Label: "In terminal", Meaning: "codex in a terminal session on the same daemon"},
		},
		Unset: "In panel", Merge: MergeOverride,
		Live: codexNextStart,
	},
	{
		Key: "codexModel", Label: "Model", Kind: KindCodexModel, Agent: AgentCodex,
		Levels: allLevels,
		Help:   "picked from the models the codex daemon lists",
		Unset:  codexHome, Merge: MergeOverride,
		Live: codexLiveNow,
	},
	{
		Key: "codexEffort", Label: "Effort", Kind: KindEnum, Agent: AgentCodex,
		Levels: allLevels,
		Help:   "a model takes the efforts the codex daemon lists for it",
		Options: []Option{
			{Value: "low", Label: "Low"},
			{Value: "medium", Label: "Medium"},
			{Value: "high", Label: "High"},
			{Value: "xhigh", Label: "Extra"},
			{Value: "max", Label: "Max"},
			{Value: "ultra", Label: "Ultra"},
		},
		Unset: codexHome, Merge: MergeOverride,
		Live: codexLiveNow,
	},
	{
		// Off-scale values are kept where a map stores them and never
		// offered: a tap on a phone does not stop codex asking before it acts.
		Key: "codexPermissionMode", Label: "Permissions", Kind: KindEnum, Agent: AgentCodex,
		Levels: allLevels,
		Options: []Option{
			{Value: "plan", Label: "Plan", Meaning: "plans first, changes nothing until you say go"},
			{Value: "ask", Label: "Ask", Meaning: "reads the project and asks before any change"},
			{Value: "acceptEdits", Label: "Accept edits", Meaning: "writes in the project, asks for anything else"},
			{Value: "auto", Label: "Auto", Meaning: "writes in the project, a second pass checks requests"},
		},
		Held:  []string{"never", "danger-full-access", "danger-full-access:never", "read-only:never", "untrusted", "untrusted:read-only"},
		Unset: codexHome, Merge: MergeOverride,
		Live: codexLiveNow,
	},
	{
		Key: "agyTransport", Label: "Where it lives", Kind: KindEnum, Agent: AgentAgy,
		Levels: allLevels,
		Options: []Option{
			{Value: TransportStream, Label: "In panel",
				Meaning: "the panel holds agy on ACP; no window on the host"},
			{Value: TransportTmux, Label: "In terminal",
				Meaning: "a terminal session on the host; the panel types keys and reads the screen"},
		},
		Unset: "In panel", Merge: MergeOverride,
		Live: agyOnMove,
	},
	{
		Key: "agyModel", Label: "Model", Kind: KindAgyModel, Agent: AgentAgy,
		Levels: allLevels,
		Help:   "picked from the Gemini models agy lists",
		Unset:  agyDefault, Merge: MergeOverride,
		Live: agyLiveNow,
	},
	{
		Key: "agyEffort", Label: "Effort", Kind: KindEnum, Agent: AgentAgy,
		Levels: allLevels,
		Help:   "a model takes the thinking levels agy lists for it",
		Options: []Option{
			{Value: "low", Label: "Low"},
			{Value: "medium", Label: "Medium"},
			{Value: "high", Label: "High"},
			{Value: "xhigh", Label: "Extra"},
		},
		Unset: agyDefault, Merge: MergeOverride,
		Live: agyLiveNow,
	},
	{
		Key: "agyPermissionMode", Label: "Permissions", Kind: KindEnum, Agent: AgentAgy,
		Levels: allLevels,
		Options: []Option{
			{Value: "plan", Label: "Plan", Meaning: "plans first, changes nothing until you say go"},
			{Value: "ask", Label: "Ask", Meaning: "asks before every change"},
			{Value: "acceptEdits", Label: "Accept edits", Meaning: "file edits go through, the rest asks"},
			{Value: "auto", Label: "Auto", Meaning: "agy decides what to ask"},
		},
		Unset: agyDefault, Merge: MergeOverride,
		Live: agyLiveNow,
	},
	{
		Key: "agyRemoteControl", Label: "Remote Control", Kind: KindBool, Agent: AgentAgy,
		Levels: allLevels,
		Help:   "in terminal mode, starts agy with --remote-control so the session is reachable from web and mobile",
		Unset:  "Off", Merge: MergeOverride,
		Live: agyNextStart,
	},
}

// What an agy key left unset comes to, and when a change of one reaches a
// running session: model, effort and permissions apply live, transport follows
// a move between ACP and tmux, and Remote Control is chosen at tmux start.
const agyDefault = "what the agy account starts with"

var (
	agyLiveNow   = map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow}
	agyOnMove    = map[string]Live{TransportTmux: LiveOnMove, TransportStream: LiveOnMove}
	agyNextStart = map[string]Live{TransportTmux: LiveNextStart, TransportStream: LiveNextStart}
)

// What a codex key left unset comes to, and when a change of one reaches a
// running thread: the daemon updates model, effort and permissions live via
// thread/settings/update, while transport is chosen at start.
const codexHome = "what config.toml of the contour's codex home says"

var (
	codexLiveNow   = map[string]Live{TransportTmux: LiveNow, TransportStream: LiveNow}
	codexNextStart = map[string]Live{TransportTmux: LiveNextStart, TransportStream: LiveNextStart}
)

// codexModelName is the shape of a codex model's name. Which models exist is
// the daemon's to say; the shape keeps a name from reading as a flag or
// carrying a space.
var codexModelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,79}$`)

// CodexModelName says whether a name has the shape of a codex model.
func CodexModelName(name string) bool {
	return codexModelName.MatchString(name)
}

// agyModelName is the shape of a Gemini model id agy takes: only Gemini models
// (including Orchestrator) are admitted; third-party models agy exposes are
// refused here as in the holder.
var agyModelName = regexp.MustCompile(`^gemini-[a-z0-9][a-z0-9._-]{0,72}$`)

// AgyModelName says whether a name has the shape of a Gemini model for agy.
func AgyModelName(name string) bool {
	return agyModelName.MatchString(name)
}

var retired = []Retired{
	{Key: "room", Why: "sessions no longer go to rooms; the key reaches nothing"},
	{Key: "finalizeAt", Why: "replaced by the context cap and Auto restart"},
	{Key: "codexApproval", Why: "replaced by codexPermissionMode"},
	{Key: "codexSandbox", Why: "replaced by codexPermissionMode"},
}

// The context cap, in percent of the model's window. Below the floor a session
// restarted by it would start past it again: what a session loads before its
// first word is a tenth of a small window.
const (
	CapMin     = 50
	CapMax     = 95
	CapDefault = 80
)

// Params returns the launch parameters in the order a page shows them.
func Params() []Param {
	return params
}

// RetiredKeys returns the keys that mean nothing any more.
func RetiredKeys() []Retired {
	return retired
}

// Find returns the parameter of a key.
func Find(key string) (Param, bool) {
	for _, p := range params {
		if p.Key == key {
			return p, true
		}
	}
	return Param{}, false
}

// Retire says why a key means nothing any more, or false for a live one.
func Retire(key string) (string, bool) {
	for _, r := range retired {
		if r.Key == key {
			return r.Why, true
		}
	}
	return "", false
}

// Offers says whether a value is among the ones offered or held.
func (p Param) Offers(value string) bool {
	return slices.ContainsFunc(p.Options, func(o Option) bool { return o.Value == value }) ||
		slices.Contains(p.Held, value)
}

// At says whether the parameter may be stored at a level.
func (p Param) At(level Level) bool {
	return slices.Contains(p.Levels, level)
}
