// Package agy holds an Antigravity CLI (agy) session speaking the Agent Client
// Protocol (ACP) over stdio JSON-RPC 2.0.
//
// Unlike codex, agy has no shared per-home daemon with a Unix control socket:
// `agy acp` is a stdio process per conversation. A dedicated holder process
// outlives the executor, owns the child's pipes in its own unit under the
// agents slice, exposes a Unix control socket beside the stream holders, and
// writes a summary state file carrying no conversation text for the collector.
package agy

import (
	"encoding/json"
	"path/filepath"
	"time"

	"aacpanel/internal/stream"
)

const (
	// Agent names agy in state files and process metadata.
	Agent = "agy"

	// Protocol is the version of the agy holder socket protocol.
	// From ResetSince on a holder takes OpReset and switches ACP sessions in place.
	Protocol   = 2
	ResetSince = 2

	// HoldFlag starts the executor binary as the holder of one agy ACP session.
	HoldFlag = "-hold-agy"

	// ModelsFlag starts the executor binary to list available Gemini models
	// through agy on the desktop bus.
	ModelsFlag = "-agy-models"

	// MCPOffEnv tells the panel's MCP server to expose no tools when a project
	// disables panelTools without editing the home's shared mcp_config.json.
	MCPOffEnv = "AACP_MCP_OFF"

	// Dismissed is the reply sent to close a pending ask_question when the
	// person puts the question card away to answer in the conversation.
	Dismissed = "The person put the question away and will answer in the conversation."
	// Skipped stands for a question of a round the person passed: the words
	// agy itself writes for one, so the model does not guess at a blank line.
	Skipped = "User Skipped"
)

// Permission modes supported by agy ACP.
const (
	ModeDefault     = "default"
	ModeAcceptEdits = "accept-edits"
	ModeAuto        = "auto"
	ModePlan        = "plan"
)

// Modes lists the permission modes agy ACP accepts, in display order.
var Modes = []string{ModeDefault, ModeAcceptEdits, ModeAuto, ModePlan}

// PanelModes lists the panel's unified permission stops in scale order.
var PanelModes = []string{"plan", "ask", "acceptEdits", "auto"}

// PermissionToACP maps a panel permission stop (plan, ask, acceptEdits, auto)
// to the ACP mode id agy takes (plan, default, accept-edits, auto). Native ACP
// mode ids pass through unchanged. Launch parsing and live session.set both
// translate modes through this single mapping.
func PermissionToACP(mode string) (string, bool) {
	switch mode {
	case "plan":
		return ModePlan, true
	case "ask", ModeDefault:
		return ModeDefault, true
	case "acceptEdits", ModeAcceptEdits:
		return ModeAcceptEdits, true
	case "auto":
		return ModeAuto, true
	}
	return "", false
}

// PermissionFromACP maps an agy ACP mode id to the panel's unified permission
// stop (plan, ask, acceptEdits, auto), leaving unknown values unchanged.
func PermissionFromACP(acpMode string) string {
	switch acpMode {
	case ModePlan:
		return "plan"
	case ModeDefault:
		return "ask"
	case ModeAcceptEdits:
		return "acceptEdits"
	case ModeAuto:
		return "auto"
	}
	return acpMode
}

// Socket operations accepted by the agy holder.
const (
	OpState   = "state"
	OpSend    = "send"
	OpLetter  = "letter"
	OpUnqueue = "unqueue"
	OpRespond = "respond"
	OpAnswer  = "answer"
	OpDismiss = "dismiss"
	OpControl = "control"
	OpRename  = "rename"
	OpParent  = "parent"
	OpReset   = "reset"
	OpClose   = "close"
)

// Controls is the closed list of control subtypes accepted by OpControl.
var Controls = map[string]bool{
	"cancel":            true,
	"set_model":         true,
	"set_effort":        true,
	"set_mode":          true,
	"set_config_option": true,
}

// MCPServer is an external stdio MCP server passed to session/new or
// session/resume when the agy home does not already wire the panel's server.
type MCPServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []MCPEnv `json:"env,omitempty"`
}

// MCPEnv is one environment variable in an ACP MCPServer definition.
type MCPEnv struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Spec is what an agy holder is started with on stdin.
type Spec struct {
	Name      string `json:"name"`
	Dir       string `json:"dir"`
	Home      string `json:"home"`
	Contour   string `json:"contour,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	// Resumed says the holder resumes an existing conversation rather than
	// opening a fresh one via session/new.
	Resumed bool `json:"resumed,omitempty"`
	// Load uses session/load instead of session/resume when Resumed is true.
	Load bool `json:"load,omitempty"`
	// Fork uses session/fork instead of session/resume when Resumed is true,
	// producing a new conversation rooted at Dir with the source history.
	Fork bool `json:"fork,omitempty"`
	// SwitchedFrom records the previous live conversation id when this holder
	// replaces another live conversation (such as a directory move via fork).
	SwitchedFrom string `json:"switchedFrom,omitempty"`
	// PendingFrom names the previous conversation id whose persisted pending
	// queue and letters this fresh holder adopts on startup and removes once
	// accepted under its own conversation id.
	PendingFrom string `json:"pendingFrom,omitempty"`
	// Argv is the command that starts `agy acp`.
	Argv []string `json:"argv"`
	// Env is the prepared environment for agy. It travels on stdin only and
	// never enters the state file.
	Env []string `json:"env,omitempty"`
	// Initial model, thinking level and permission mode applied right after
	// session/new or session/resume (session/resume resets them to defaults).
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Mode   string `json:"mode,omitempty"`
	// Intent is the opening prompt sent after handshake and configuration.
	Intent string `json:"intent,omitempty"`
	Parent string `json:"parent,omitempty"`
	// Owner records the session that opened this helper so the holder writes
	// its opening record before starting any initial intent turn.
	Owner *stream.SessionOwner `json:"owner,omitempty"`
	// PanelTools controls whether panel MCP tools are enabled; nil means on.
	PanelTools *bool `json:"panelTools,omitempty"`
	// MCPServers are passed to session/new and session/resume as a fallback
	// when the home's config/mcp_config.json does not define the panel server.
	MCPServers []MCPServer `json:"mcpServers,omitempty"`
	// AllowedTools are panel MCP tools the holder auto-approves without asking
	// the person. Bare names, Claude-qualified names, and agy rule syntax are
	// all accepted and normalized to panel tool names.
	AllowedTools []string `json:"allowedTools,omitempty"`
	// AskTools are panel plugin tools that must always wait for confirmation,
	// bypassing ModeAuto's unconditional MCP auto-approval.
	AskTools []string `json:"askTools,omitempty"`
	// Launched preserves the launcher's spec for restarts without the service.
	Launched json.RawMessage `json:"launched,omitempty"`
	// ReadyPath is an optional file written atomically once the holder has
	// completed handshake and opened its socket, or with Error if start fails.
	ReadyPath string `json:"readyPath,omitempty"`
}

// Ready is written to Spec.ReadyPath when startup finishes or fails.
type Ready struct {
	SessionID string `json:"sessionId,omitempty"`
	PID       int    `json:"pid,omitempty"`
	Holder    int    `json:"holder,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Image is an inline base64-encoded image sent alongside a prompt.
type Image struct {
	MIMEType string `json:"mimeType"`
	Data     string `json:"data"`
}

// Request is one call on the holder's Unix socket.
type Request struct {
	Op          string              `json:"op"`
	Text        string              `json:"text,omitempty"`
	Images      []Image             `json:"images,omitempty"`
	UUID        string              `json:"uuid,omitempty"`
	RequestID   string              `json:"requestId,omitempty"`
	OptionID    string              `json:"optionId,omitempty"`
	ToolUseID   string              `json:"toolUseId,omitempty"`
	Answers     map[string][]string `json:"answers,omitempty"`
	Subtype     string              `json:"subtype,omitempty"`
	Fields      map[string]any      `json:"fields,omitempty"`
	Name        string              `json:"name,omitempty"`
	Parent      string              `json:"parent,omitempty"`
	AfterTurn   bool                `json:"afterTurn,omitempty"`
	DropPending bool                `json:"dropPending,omitempty"`
	Force       bool                `json:"force,omitempty"`
}

// Reply is the holder's answer to a Request.
type Reply struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	Warning   string `json:"warning,omitempty"`
	State     *State `json:"state,omitempty"`
	UUID      string `json:"uuid,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Queued    bool   `json:"queued,omitempty"`
	Steered   bool   `json:"steered,omitempty"`
	WasBusy   *bool  `json:"wasBusy,omitempty"`
}

// Context is how full the conversation's context window is, from usage_update.
type Context struct {
	Tokens int64     `json:"tokens"`
	Window int64     `json:"window"`
	At     time.Time `json:"at"`
}

// PermissionOption is one choice offered by session/request_permission.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// Location is a file path referenced by a tool call.
type Location struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

// Pending is a session/request_permission waiting for the person's decision.
type Pending struct {
	RequestID string             `json:"requestId"`
	Tool      string             `json:"tool"`
	ToolUseID string             `json:"toolUseId,omitempty"`
	Kind      string             `json:"kind,omitempty"`
	Title     string             `json:"title,omitempty"`
	Input     json.RawMessage    `json:"input,omitempty"`
	Content   json.RawMessage    `json:"content,omitempty"`
	Locations []Location         `json:"locations,omitempty"`
	Options   []PermissionOption `json:"options"`
	Since     time.Time          `json:"since"`

	rawID json.RawMessage
}

// Ask is a pending ask_question tool call, in the same shape codex writes to
// its state file so the collector and chat screen render it uniformly.
type Ask struct {
	SessionID string        `json:"sessionId"`
	ToolUseID string        `json:"toolUseId"`
	CWD       string        `json:"cwd,omitempty"`
	At        time.Time     `json:"at"`
	Questions []AskQuestion `json:"questions"`
}

// AskQuestion is one question in a pending ask_question call.
type AskQuestion struct {
	ID       string      `json:"id"`
	Text     string      `json:"text"`
	Header   string      `json:"header"`
	Multi    bool        `json:"multi"`
	Options  []AskOption `json:"options"`
	Other    bool        `json:"other"`
	Required bool        `json:"required,omitempty"`
}

// AskOption is one selectable option of an AskQuestion.
type AskOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Queued is a user message waiting in the holder's queue until it can be sent
// (while a permission, question, reset, or compaction is active, or after a
// steer refusal).
type Queued struct {
	UUID   string    `json:"uuid"`
	Text   string    `json:"text"`
	Images []Image   `json:"images,omitempty"`
	Since  time.Time `json:"since"`
}

// Model is one Gemini model grouped with its supported thinking levels.
type Model struct {
	Model   string   `json:"model"`
	Name    string   `json:"name"`
	Effort  string   `json:"effort,omitempty"`
	Efforts []string `json:"efforts"`
}

// ModeOption is one permission mode advertised by agy ACP.
type ModeOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ConfigChoice is one option of an ACP configOptions select.
type ConfigChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ConfigOption is one select entry from ACP configOptions (model,
// thought_level, mode).
type ConfigOption struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Category     string         `json:"category,omitempty"`
	Type         string         `json:"type,omitempty"`
	CurrentValue string         `json:"currentValue"`
	Options      []ConfigChoice `json:"options"`
}

// Command is one slash command advertised by available_commands_update.
type Command struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Summary is written atomically to stream.StatePath(sessionId) for the
// collector. It carries no conversation text beyond the session title and an
// active ask_question card waiting for the person.
type Summary struct {
	stream.Summary
	Agent        string     `json:"agent"`
	CWD          string     `json:"cwd"`
	Contour      string     `json:"contour,omitempty"`
	AgyHome      string     `json:"agyHome"`
	Transcript   string     `json:"transcript"`
	Title        string     `json:"title,omitempty"`
	Parent       string     `json:"parent,omitempty"`
	Context      *Context   `json:"context,omitempty"`
	Ask          *Ask       `json:"ask,omitempty"`
	LimitHit     *time.Time `json:"limitHit,omitempty"`
	AgentVersion string     `json:"agentVersion,omitempty"`
	// BgProcs is the number of live non-MCP direct child processes of agy acp
	// last observed by the holder. Nil until the first check and absent on older holders.
	BgProcs *int `json:"bgProcs,omitempty"`
	// BgClearAt is when the holder observed BgProcs reach 0 (or re-confirmed 0
	// after a turn or run_command), used as doneAt for unrecorded finished bash
	// tasks. Nil while BgProcs > 0 or before the first check.
	BgClearAt *time.Time `json:"bgClearAt,omitempty"`
}

// State is the full holder snapshot returned over the Unix socket by OpState.
type State struct {
	Summary
	Pending       []Pending       `json:"pending"`
	Queue         []Queued        `json:"queue"`
	Models        []Model         `json:"models"`
	Modes         []ModeOption    `json:"modes"`
	ConfigOptions []ConfigOption  `json:"configOptions"`
	Commands      []Command       `json:"commands"`
	Launched      json.RawMessage `json:"launched,omitempty"`
	Said          bool            `json:"said,omitempty"`
}

// TranscriptPath is where agy writes the NDJSON transcript for a conversation
// inside its --gemini_dir data directory.
func TranscriptPath(home, sessionID string) string {
	return filepath.Join(home, "antigravity-cli", "brain", sessionID, ".system_generated", "logs", "transcript_full.jsonl")
}
