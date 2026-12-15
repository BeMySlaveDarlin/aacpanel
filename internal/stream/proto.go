// Package stream holds a claude session that speaks the stream protocol.
//
// A session in tmux is a terminal: text goes in as keystrokes and a dialog is
// read off the screen. A session on the stream protocol is `claude -p` with
// stream-json on both pipes: a message is a line of JSON, a question and a
// permission are requests with an id, an answer is a reply to that id. Its
// pipes need a process that outlives the executor and the panel, the way the
// tmux server does for a terminal — that is the holder.
//
// The holder is the parent of claude and reads everything claude writes. It
// keeps nothing of the conversation and passes nothing of it on: its socket
// answers with the requests that wait for a person and with the state of the
// session, and its state file carries no text at all. The feed is still read
// off the transcript by the collector. The one thing it carries is the output
// of a command run with "!", and that goes from claude back to claude.
package stream

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"aacpanel/internal/hostpaths"
	"aacpanel/internal/rundir"
)

// Protocol is the version of the socket protocol. A holder outlives the
// executor that started it, so an executor may be talking to an older one.
// From LettersSince on a holder takes OpLetter; from ResetSince on it takes
// OpReset and follows conversation id changes on /clear; from PeerLettersSince
// on OpLetter carries cross-session letters with an explicit sender address
// and unasserted permission class, and undelivered input survives restarts.
const (
	Protocol         = 4
	LettersSince     = 2
	ResetSince       = 3
	PeerLettersSince = 4
)

const dirName = "aacpanel-stream"

// Dir is where the holders keep their sockets and state files. It is not the
// directory of the executor's socket: that one is mounted into the panel's
// container, and a holder's socket there would let the service talk to a
// session past the closed list of actions.
func Dir() string {
	return rundir.Path(dirName)
}

// keptDir is where the files that outlive a holder lie: what the transcript
// does not say about a conversation, kept so the archive of it says the same.
func keptDir() string {
	return hostpaths.Stream()
}

// WithdrawnPath keeps the fingerprints of the messages a person took back from
// the queue of one conversation. The transcript cannot tell a message taken
// back from one that was read — claude writes the same record for both — and
// the feed would show it as sent. It holds no words: a fingerprint is a hash
// of the message, not the message.
func WithdrawnPath(sessionID string) string {
	return filepath.Join(keptDir(), "withdrawn", sessionID+".json")
}

// PermitsPath keeps the answers a person gave to the permissions of one
// conversation. The transcript has the call and its result and nothing of the
// question between them — on the stream it is a request and a reply that
// never reach the file — and the feed would show a call nobody was asked
// about. It holds no words: what the call was about is in the transcript.
func PermitsPath(sessionID string) string {
	return filepath.Join(keptDir(), "permits", sessionID+".json")
}

// NamedPath keeps the name the panel gave one codex thread. Codex names a
// thread by itself too — its terminal makes a title of the first request — and
// the protocol tells such a name from one a person gave in no way, so the
// panel shows the name of a thread only while it is the one the panel gave;
// the executor started after a restart has to know which one that was. It
// holds the words of that name and nothing else.
func NamedPath(sessionID string) string {
	return filepath.Join(keptDir(), "named", sessionID+".json")
}

// ParentPath keeps the session that had the panel open one codex thread, by
// its name. A thread has no process of its own to carry it in, as a claude
// session carries it in its environment, and the executor that started the
// thread is gone after its own restart; the one started after it reads the
// parent here. A resume of the thread from the archive takes the file away. It
// holds a session name and nothing else.
func ParentPath(sessionID string) string {
	return filepath.Join(keptDir(), "parents", sessionID+".json")
}

// ProcessParentPath keeps the session a live claude was stood under after it
// started, by the process: the environment of a running process cannot be
// changed, so the parent the panel sets later lies beside the one the launcher
// puts there. It is the process's and not the name's: a session started later
// under the same name is another process and is no child of it, and a restart
// starts the next process with the parent in its environment. An empty name
// says the session was taken from under its parent: it stands under none,
// whatever its environment names. It holds a session name and the start of the
// process, nothing else.
func ProcessParentPath(pid int) string {
	return filepath.Join(keptDir(), "process-parents", strconv.Itoa(pid)+".json")
}

// ProcessParent is the file of ProcessParentPath. Start is the start of the
// process in clock ticks, as /proc/<pid>/stat says it: a pid used again by
// another process does not take the parent over.
type ProcessParent struct {
	Session string `json:"session"`
	Start   string `json:"procStart"`
}

// Keep writes a file that outlives a holder whole or not at all: whoever
// reads it meets the old file or the new one, never half of one.
func Keep(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// CodexReleasePath keeps the release of codex the daemon of one home ran
// when the executor last shook hands with it. It outlives the executor and a
// restart of the machine: a daemon that is down, or not dialled yet after a
// boot, last ran what the file says, and a file gone with the runtime
// directory would have the panel say the same release again once the daemon
// is back. It holds two numbers of releases and nothing else.
func CodexReleasePath(home string) string {
	return filepath.Join(keptDir(), "codex-release", home+".json")
}

// AgyReleasePath keeps the release of agy a holder of one home ran at its last
// handshake, beside the contract reference release. It outlives the holder and
// a restart of the machine and holds only the two release numbers and identity.
func AgyReleasePath(home string) string {
	return filepath.Join(keptDir(), "agy-release", home+".json")
}

// ProgramPath holds an installed agent version and the last update verdict.
// It outlives the executor so a failed update stays visible after a restart.
func ProgramPath(name string) string { return filepath.Join(keptDir(), "programs", name+".json") }

// Permit is an answer to a permission, by the call it was given for.
type Permit struct {
	Use  string `json:"use"`
	Tool string `json:"tool"`
	// allow or deny.
	Decision string `json:"decision"`
	// Allowed and not asked again: the answer carried rules for the session.
	Lasting bool `json:"lasting,omitempty"`
}

// Fingerprint names a message without keeping its words.
func Fingerprint(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:16])
}

// SocketPath is the socket of the holder of one conversation.
func SocketPath(sessionID string) string { return filepath.Join(Dir(), sessionID+".sock") }

// StatePath is the state file of the holder of one conversation.
func StatePath(sessionID string) string { return filepath.Join(Dir(), sessionID+".json") }

// LogPath is the holder's own log: its start and its end, never the conversation.
func LogPath(sessionID string) string { return filepath.Join(Dir(), sessionID+".log") }

// Spec is what a holder is started with.
type Spec struct {
	Name      string   `json:"name"`
	Dir       string   `json:"dir"`
	SessionID string   `json:"sessionId"`
	Argv      []string `json:"argv"`
	// Env is the launcher's prepared environment, shared by claude and its
	// hooks. It travels on stdin only and never enters the state file.
	Env []string `json:"env,omitempty"`
	// The first message, sent once claude has answered the handshake. A
	// session in a terminal gets it as an argument; on the stream it is a
	// message like any other.
	Intent string `json:"intent,omitempty"`
	// RemoteControl switches Remote Control on once claude has answered the
	// handshake. A terminal takes it as an argument; on the stream it is a
	// request.
	RemoteControl bool `json:"remoteControl,omitempty"`
	// Resumed says the session goes on with a conversation already on the
	// disk, rather than starting one.
	Resumed bool `json:"resumed,omitempty"`
	// PendingFrom names the previous conversation id on a fresh restart so the
	// new holder adopts undelivered messages and letters from that conversation.
	PendingFrom string `json:"pendingFrom,omitempty"`
	// Launched is what the launcher started the session with — the project,
	// its launch parameters and its contour. The session is started again from
	// it where the panel that knows the project is not there to ask.
	Launched json.RawMessage `json:"launched,omitempty"`
}

// Ops of the socket.
const (
	OpState   = "state"
	OpSend    = "send"
	OpRespond = "respond"
	OpControl = "control"
	OpClose   = "close"
	// NoSuchOp opens the refusal of an operation the holder does not know. A
	// holder stays on the program it was started with for the life of its
	// session, so one started before an operation existed answers with it,
	// word for word, however new the rest of the panel is.
	NoSuchOp = "there is no such operation"
	// NoSuchControl closes the refusal of a control request the holder does
	// not pass on: a holder started before the request joined Controls
	// answers with it, word for word, as it answers NoSuchOp.
	NoSuchControl = "is not a request the panel passes on"

	// OpShell runs a shell command a person typed after "!", the way the
	// composer of a terminal runs one: claude runs it with no turn of the
	// model, and its output goes into the conversation when it ends.
	OpShell = "shell"

	// OpLetter gives claude a letter of the panel — the wake of an observer
	// — that is not its person's words: the text is the envelope claude reads
	// a letter of another session in, and the message is marked as one,
	// which claude frames for its model as it frames a letter. A busy
	// session reads it once its turn is over.
	OpLetter = "letter"

	// OpReset clears the conversation in place via /clear, follows the new
	// conversation id across socket and state file, and optionally sends Text
	// as the first message of the fresh context.
	OpReset = "reset"
)

// Request is one question to a holder.
type Request struct {
	Op        string          `json:"op"`
	Text      string          `json:"text,omitempty"`
	UUID      string          `json:"uuid,omitempty"`
	RequestID string          `json:"requestId,omitempty"`
	Response  json.RawMessage `json:"response,omitempty"`
	Subtype   string          `json:"subtype,omitempty"`
	Fields    map[string]any  `json:"fields,omitempty"`
	Force     bool            `json:"force,omitempty"`
	// PeerFrom names the sender address for a cross-session OpLetter ("uds:..."
	// or "unknown"); Unasserted omits fromMode from origin so claude applies
	// its own crossSessionInbound check instead of trusting the recipient class.
	PeerFrom   string `json:"peerFrom,omitempty"`
	Unasserted bool   `json:"unasserted,omitempty"`
	// DropPending tells OpClose to delete persisted undelivered input because
	// the session is closing permanently rather than restarting or sleeping.
	DropPending bool `json:"dropPending,omitempty"`
}

// Reply is what a holder answers.
type Reply struct {
	OK        bool            `json:"ok"`
	Error     string          `json:"error,omitempty"`
	Warning   string          `json:"warning,omitempty"`
	State     *State          `json:"state,omitempty"`
	UUID      string          `json:"uuid,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Response  json.RawMessage `json:"response,omitempty"`
	WasBusy   *bool           `json:"wasBusy,omitempty"`
}

// Pending is a request of claude that waits for a person: a permission for a
// tool, a question, a plan to approve. The input of the tool is what the
// person decides on — the command, the edit, the questions — and it is what a
// terminal would show in its dialog.
type Pending struct {
	RequestID   string          `json:"requestId"`
	Tool        string          `json:"tool"`
	ToolUseID   string          `json:"toolUseId,omitempty"`
	Input       json.RawMessage `json:"input,omitempty"`
	Description string          `json:"description,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	Suggestions json.RawMessage `json:"suggestions,omitempty"`
	Since       time.Time       `json:"since"`
}

// Queued is a message sent while claude was busy and not yet taken up.
type Queued struct {
	UUID  string    `json:"uuid"`
	Text  string    `json:"text"`
	Since time.Time `json:"since"`
}

// Shell is a shell command a person started from the panel and claude still
// runs: its output has not gone into the conversation yet.
type Shell struct {
	UUID    string    `json:"uuid"`
	Command string    `json:"command"`
	Since   time.Time `json:"since"`
}

// Task is a task claude runs: a shell command, a monitor, a subagent.
type Task struct {
	ID          string `json:"task_id"`
	Type        string `json:"task_type,omitempty"`
	Description string `json:"description,omitempty"`
	// ToolUseID is the call that started the task. background_tasks names a
	// call in the foreground by it.
	ToolUseID string `json:"tool_use_id,omitempty"`
}

// State is what a holder knows about its session.
type State struct {
	Protocol  int       `json:"protocol"`
	Name      string    `json:"name"`
	SessionID string    `json:"sessionId"`
	PID       int       `json:"pid"`
	Holder    int       `json:"holder"`
	Started   time.Time `json:"started"`
	Busy      bool      `json:"busy"`
	Model     string    `json:"model,omitempty"`
	Mode      string    `json:"mode,omitempty"`
	// StartMode is the mode claude reported at the handshake. A mode equal to
	// it is the one the launch parameters gave, and a switch does not carry it:
	// the other side is started with the same parameters.
	StartMode string `json:"startMode,omitempty"`
	// Picked is the model as a person chose it since the start — "opus[1m]",
	// not the id claude resolves it to, which loses the context window — and
	// Effort the effort chosen since the start. A switch starts the other side
	// with them; empty is what the launch parameters gave.
	Picked  string    `json:"picked,omitempty"`
	Effort  string    `json:"effort,omitempty"`
	Pending []Pending `json:"pending"`
	Queue   []Queued  `json:"queue"`
	Tasks   []Task    `json:"tasks"`
	// Foreground are the calls the turn waits on — a shell command or a
	// subagent claude runs in the foreground — which background_tasks moves
	// to the background. A turn that ended waits on none.
	Foreground []Task `json:"foreground"`
	// Shells are the shell commands started from the panel that have not
	// ended yet, or whose output has not reached claude as a message.
	Shells []Shell `json:"shells,omitempty"`
	// Compacting is when a compaction of the conversation started, while it
	// runs. Claude reports the start and the end and nothing between: how far
	// it has got is not known to anybody.
	Compacting *time.Time      `json:"compacting,omitempty"`
	Init       json.RawMessage `json:"init,omitempty"`
	// Launched is what the session was started with; see Spec.
	Launched json.RawMessage `json:"launched,omitempty"`
	// Said is whether the conversation is on the disk to be resumed: it was
	// resumed, or a message went to claude. claude writes no transcript for
	// a conversation nobody has said a word in.
	Said bool `json:"said,omitempty"`
	// SwitchedFrom is the conversation id this holder switched away from on
	// an in-process context reset, so the service can idempotently heal live
	// records and pauses even if the reset reply timed out or was interrupted.
	SwitchedFrom string `json:"switchedFrom,omitempty"`
	// SwitchedAt is when the holder switched from SwitchedFrom.
	SwitchedAt *time.Time `json:"switchedAt,omitempty"`
}

// Summary is the state file: what the collector reads to place the session on
// the map. No text of the conversation is in it — the names of the tools that
// wait, the ids of their calls and the counts, nothing a person wrote or
// claude answered. WaitingUses stands beside Waiting, a call each, empty
// where claude named none: the collector finds what a call runs in the
// transcript by its id.
type Summary struct {
	Protocol    int       `json:"protocol"`
	Name        string    `json:"name"`
	SessionID   string    `json:"sessionId"`
	PID         int       `json:"pid"`
	Holder      int       `json:"holder"`
	Started     time.Time `json:"started"`
	Busy        bool      `json:"busy"`
	Model       string    `json:"model,omitempty"`
	Mode        string    `json:"mode,omitempty"`
	Effort      string    `json:"effort,omitempty"`
	Waiting     []string  `json:"waiting"`
	WaitingUses []string  `json:"waitingUses"`
	Queue       int       `json:"queue"`
	// Queued names the messages still cancellable without putting their words
	// in the state file. The transcript does not retain their input UUIDs.
	Queued []QueueRef `json:"queued"`
	Tasks  int        `json:"tasks"`
	// Compacting is when a compaction started, while it runs.
	Compacting *time.Time `json:"compacting,omitempty"`
	// SwitchedFrom names the previous conversation id after an in-process
	// context reset, and SwitchedAt is when the switch happened.
	SwitchedFrom string     `json:"switchedFrom,omitempty"`
	SwitchedAt   *time.Time `json:"switchedAt,omitempty"`
	Updated      time.Time  `json:"updated"`
}

type QueueRef struct {
	MessageID   string    `json:"messageId"`
	Fingerprint string    `json:"fingerprint"`
	Since       time.Time `json:"since"`
}

// Controls are the control requests a holder passes on to claude. The list
// is closed for the same reason the list of actions is: a request not on it
// is not forwarded, whoever asks.
var Controls = map[string]bool{
	"interrupt":               true,
	"set_model":               true,
	"set_permission_mode":     true,
	"set_max_thinking_tokens": true,
	"cancel_async_message":    true,
	"list_models":             true,
	"get_context_usage":       true,
	"get_usage":               true,
	"get_session_cost":        true,
	"mcp_status":              true,
	"mcp_toggle":              true,
	"mcp_reconnect":           true,
	"stop_task":               true,
	"background_tasks":        true,
	"apply_flag_settings":     true,
	"update_settings":         true,
	"get_settings":            true,
	"side_question":           true,
	"get_hooks_listing":       true,
	"get_memory_dialog":       true,
	"get_skills_dialog":       true,
	"rename_session":          true,
	"remote_control":          true,
}
