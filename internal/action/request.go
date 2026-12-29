package action

import (
	"encoding/json"
	"slices"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/checklist"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/sessionintent"
)

// Request is what the service asks to be done.
type Request struct {
	// Terminal is the panel terminal created for a background-session attachment.
	Terminal string `json:"terminal,omitempty"`
	ID       string `json:"id"`

	Kind Kind `json:"kind"`

	Target string `json:"target"`

	Device string `json:"device,omitempty"`

	// Origin is set by the service listener, independently of the device's
	// display name: voice input must never fall back to a letter.
	Origin string `json:"origin,omitempty"`

	// Resume is the conversation to go on with: the one session.resume brings
	// back, or the one session.restart closes and starts again.
	Resume string `json:"resume,omitempty"`
	// ResumeAt relocates a conversation from a former project directory. Only
	// the executor can check the candidate and fall back to the current root.
	ResumeAt *ResumeDirectory `json:"resumeAt,omitempty"`
	// Silent resumes a conversation without either saved opening message.
	Silent bool `json:"silent,omitempty"`
	// Fork resumes a closed Gemini conversation into another directory of the
	// same project via ACP session/fork.
	Fork bool `json:"fork,omitempty"`

	// Conversation binds a close, restart, freeze or thaw to the conversation
	// the session must still run. A thread of codex names the thread.
	// A Claude open names the absent conversation whose opener recovery keeps.
	Conversation string `json:"conversation,omitempty"`
	// Sleeping preserves alarms on a sleep close, or cancels a sleeping orphan.
	Sleeping bool `json:"sleeping,omitempty"`

	// AutoRestart marks the service's context cycle: its intent opens a fresh
	// conversation. Anyway ends unfinished work after the cycle's reminder.
	AutoRestart bool `json:"autoRestart,omitempty"`
	// Scheduled marks timer-driven agent updates so disabled schedules exit quietly
	// and rejected releases are not retried automatically.
	Scheduled bool `json:"scheduled,omitempty"`
	// Clean suppresses both the map and the session's saved opening message.
	Clean  bool `json:"clean,omitempty"`
	Anyway bool `json:"anyway,omitempty"`

	// Caller acts on a child by the conversation that opened it. It is checked
	// on the host against the opening record, never against visual grouping.
	Caller string `json:"caller,omitempty"`

	Project *Project         `json:"project,omitempty"`
	Move    *ProjectMoveSpec `json:"move,omitempty"`
	// Account names the contour and the agent of the account an
	// account.make, an account.drop, an account.guard or an account.login is
	// about, and the account of codex a resume of a codex thread goes on in,
	// by all three names: the account the project of the thread is bound to;
	// the question of the codex models names the account its contour is
	// bound to.
	Account *AccountRef `json:"account,omitempty"`
	// Codex carries model and effort overrides saved from a thread's start
	// when resuming that Codex thread automatically.
	Codex *CodexLaunch `json:"codex,omitempty"`

	Permit *Permit `json:"permit,omitempty"`

	Text         string   `json:"text,omitempty"`
	AlreadyAsked []string `json:"already_asked,omitempty"`
	// Human is what the person said in the turn a question is classified for.
	Human     string          `json:"human,omitempty"`
	Checklist *ChecklistInput `json:"checklist,omitempty"`
	// ChecklistEdit carries a person's edit to the session's checklist file.
	ChecklistEdit *checklist.Change `json:"checklistEdit,omitempty"`
	// Draft is what AskDraft drafts a card for the person from.
	Draft *personrequest.DraftInput `json:"draft,omitempty"`

	Answer *Answer `json:"answer,omitempty"`

	Files []File `json:"files,omitempty"`

	Command *Command `json:"command,omitempty"`

	Work *Work `json:"work,omitempty"`

	Switch *Switch `json:"switch,omitempty"`

	// Use is the call session.background moves: the id of the tool_use block
	// that started it. Empty moves every call running in the foreground.
	Use string `json:"use,omitempty"`

	// MessageID names a message sent to a session on the stream, so that it can
	// be taken back from the queue while it waits there.
	MessageID string `json:"messageId,omitempty"`

	// Asked names the question a codex thread asked without waiting that a
	// session.send answers, by the id codex gives it: the answer goes into
	// the turn that runs past whatever waits in the panel's queue, and is
	// never queued itself.
	Asked string `json:"asked,omitempty"`

	// From is the conversation of the session a session.letter comes from:
	// the sender is found by it, not by a name the request could make up. A
	// letter of a codex thread names the thread.
	From string `json:"from,omitempty"`

	// FromCodex says a session.letter comes from the codex thread From names,
	// and where that thread runs.
	FromCodex *CodexSender `json:"fromCodex,omitempty"`

	// FromPeer says a session.letter comes from an external peer over its
	// socket rather than a panel session.
	FromPeer *PeerSender `json:"fromPeer,omitempty"`

	// ParentQuestion sends a panel letter to the opener of this child
	// conversation; Conversation binds the recipient found before the send.
	ParentQuestion string `json:"parentQuestion,omitempty"`
	// Claim permits the protocol header beside the letter's text. Panel mail
	// has no From and binds its recipient by Conversation and MessageID.
	Claim string `json:"claim,omitempty"`

	// Report delivers a Codex helper's turn to its opener. The persistent
	// opening record still binds the recipient after the helper has closed.
	Report *HelperReport `json:"report,omitempty"`

	// Setting is what session.set changes.
	Setting *Setting `json:"setting,omitempty"`

	// Mcp is what session.mcp does, and to which server.
	Mcp *McpChange `json:"mcp,omitempty"`

	// Rename is the new name session.rename gives a session, or term.rename
	// a terminal of the panel.
	Rename string `json:"rename,omitempty"`

	// Place is the directory term.start opens its terminal in.
	Place       string  `json:"place,omitempty"`
	TermCommand string  `json:"termCommand,omitempty"`
	Capture     *ActLog `json:"capture,omitempty"`
	// Log accepts requests from a service that still sends a host path.
	Log string `json:"log,omitempty"`

	// Remote is whether session.remote switches Remote Control on or off.
	Remote *bool `json:"remote,omitempty"`

	// Role is the role session.role gives a session; empty clears it.
	Role *string `json:"role,omitempty"`

	// Intents changes only the messages named; an empty text clears its override.
	Intents sessionintent.Values `json:"intents,omitempty"`
	// Pin says whether session.pin pins the group or takes its pin away.
	Pin *bool `json:"pin,omitempty"`

	// Parent is the session session.parent stands the target under, by its
	// name, as Project.Parent names the session that had one opened.
	Parent string `json:"parent,omitempty"`

	// Secret is what secret.put saves.
	Secret *Secret `json:"secret,omitempty"`

	Ask string `json:"ask,omitempty"`

	// Part names the screen a setup question asks for.
	Part string `json:"part,omitempty"`

	// Discover has the question of the MCP servers of a codex session list
	// them as configured now rather than as the thread runs them: codex
	// starts every stdio server of the thread anew for it, which is what
	// tells a server whose configuration changed since the thread started.
	// A claude session answers the same either way.
	Discover bool `json:"discover,omitempty"`

	// History is the side chat so far, sent with a question aside.
	History []SideTurn `json:"history,omitempty"`

	// Guards are what the host keeps of the context guard of every place.
	Guards []Guard `json:"guards,omitempty"`

	// Contour names the contour whose codex daemon the question of the codex
	// models asks — empty asks the first daemon that answers — or a resume of
	// a codex thread goes to.
	Contour string `json:"contour,omitempty"`

	// Agent is whose conversation session.resume goes on or session.restart
	// replaces: ResumeCodex for a codex thread, ResumeAgy for an agy session,
	// empty for claude. A resume names the contour (and project for agy); a
	// restart uses the live session's home.
	Agent string `json:"agent,omitempty"`

	// Summary carries the chosen agent, model and effort for task.summary.
	Summary *TaskSummaryOptions `json:"summary,omitempty"`

	// PluginOp carries parameters for AskPlugin host queries and management ops.
	PluginOp *PluginOpRequest `json:"pluginOp,omitempty"`
	// Plugin carries parameters for a confirmed plugin.action execution.
	Plugin *PluginActionRequest `json:"plugin,omitempty"`
}

// TaskSummaryOptions chooses which agent, model and reasoning effort writes a
// task stand-up summary. Empty fields fall back to the agent's default.
type TaskSummaryOptions struct {
	Agent  string `json:"agent,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// PeerSender names an external participant that delivered a letter over its
// socket instead of inside a Claude or Codex session.
type PeerSender struct {
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
	Inbox bool   `json:"inbox,omitempty"`
}

const (
	OriginVoice = "voice"
	OriginPeer  = "peer"
)

// HelperReport identifies conversations so a reused name receives no old report.
type HelperReport struct {
	Thread string `json:"thread"`
	Parent string `json:"parent"`
}

// ProjectMoveSpec is filled from the map, never from paths on the phone.
// Finish is empty to move, commit to discard the undo, or rollback to use it.
type ProjectMoveSpec struct {
	ID     string `json:"id"`
	From   string `json:"from"`
	To     string `json:"to"`
	Finish string `json:"finish,omitempty"`
}

// AccountRef is where the home of an account lies in the layout of working
// contours: the executor builds the path from them under the host's own root,
// and the service never names a path of the host.
type AccountRef struct {
	Contour string `json:"contour"`
	Agent   string `json:"agent"`
	// Name is the account a session starts or resumes on; an action on the
	// home of an account names it in its target instead.
	Name string `json:"name,omitempty"`
	// Auth is what a claude account runs on as the map says: AuthToken for its
	// token, empty for the sign-in of its home. A start on an account the map
	// says is on its token, and the host keeps no mark of, does not start; the
	// host's mark decides the rest. account.untoken names what the account
	// runs on once its token is off: AuthToken or AuthHome; account.make
	// names AuthToken for an account made on a token with none yet.
	Auth string `json:"auth,omitempty"`
}

// The kinds of sign-in of a claude account, as AccountRef.Auth names them.
const (
	AuthHome  = accounttoken.Home
	AuthToken = accounttoken.Token
)

// CodexSender is where the codex thread a letter comes from runs: the home of
// its codex and the directory it works in. The letter names them to its
// recipient; nothing is done in either.
type CodexSender struct {
	Home string `json:"home"`
	Dir  string `json:"dir"`
}

// ResumeDirectory names a relocated conversation's directory and its root.
type ResumeDirectory struct {
	Path string `json:"path"`
	Root string `json:"root"`
}

// Project is the project to open.
type Project struct {
	Path string `json:"path"`

	Session string `json:"session"`

	// Parent is the session that had this one opened through session_open,
	// by its name: a restart starts another conversation under the same
	// name, so a name outlives the conversation the link was made in. A
	// restart and a move of the session carry it on; empty for a session a
	// person opened.
	Parent string `json:"parent,omitempty"`

	Launch json.RawMessage `json:"launch,omitempty"`

	// OpenedBy is the conversation that called session_open. Parent is only
	// the session's place in the panel and may also be set by a person.
	OpenedBy string       `json:"openedBy,omitempty"`
	Codex    *CodexLaunch `json:"codex,omitempty"`

	// Role is the role session_open gives the session it opens or resumes:
	// it is kept under the name the session comes up under, before its claude
	// starts. Without it the session keeps the role its name has.
	Role *OpenRole `json:"role,omitempty"`

	ClaudeBin string `json:"claudeBin,omitempty"`

	ConfigDir string `json:"configDir,omitempty"`
	// Account is the account of a working contour the session starts on, in
	// place of ConfigDir: the executor makes the path of its home from the
	// names and guards the home before the start.
	Account *AccountRef `json:"account,omitempty"`
	// Contour is the contour of the map the project stands in, named where
	// the session starts on neither an account nor a config directory: a
	// contour with no directory of its own. codex starts on the home the host
	// lists for the contour of that name; claude has no home there and is
	// refused, as an empty directory would read as ~/.claude.
	Contour string `json:"contour,omitempty"`
}

// OpenRole is the role a session is opened with, and the session that opened
// it, by its name, empty when it has none.
type OpenRole struct {
	Text   string `json:"text"`
	Opener string `json:"opener,omitempty"`
}

// Answer is the reply to a pending session question.
type Answer struct {
	AskID string `json:"askId"`

	Picks [][]int `json:"picks"`

	Texts []string `json:"texts,omitempty"`

	// Notes are a person's words beside a pick, one per question: the model
	// reads them with the answer. Only a session on the stream takes them — a
	// terminal dialog has no field for them.
	Notes []string `json:"notes,omitempty"`
}

// File is a file sent from the phone.
type File struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
	// Preview is a smaller JPEG of a picture the feed cannot show from the
	// file itself — one over what the collector serves in one answer, or a
	// HEIC that not every browser draws. The phone draws it when it sends the
	// picture: the host has no library to decode pictures with.
	Preview []byte `json:"preview,omitempty"`
}

// Command is a slash command for session.command. A command of codex that
// needs more than one word carries it in a field of its own: what a review
// looks at, what a goal does.
type Command struct {
	Name string `json:"name"`
	Arg  string `json:"arg,omitempty"`

	Review *Review `json:"review,omitempty"`

	Goal *Goal `json:"goal,omitempty"`
}

// Work is one background job of a session.
type Work struct {
	ID string `json:"id"`

	Line string `json:"line,omitempty"`
}

// Where session.switch moves a session.
const (
	// SwitchConsole is a terminal in tmux: every screen of claude is there.
	SwitchConsole = "console"
	// SwitchStream is the stream protocol under a holder: the feed answers it with structure.
	SwitchStream = "stream"
)

// Switch is where a live session moves. Force says the person was shown the
// background work that stops on the way and agreed to it: that work lives
// inside the process, and resuming the conversation does not bring it back.
type Switch struct {
	To string `json:"to"`

	Force bool `json:"force,omitempty"`
	// Window opens a terminal window on the host to the session once it is in
	// tmux: a window is what a session on the stream does not have.
	Window bool `json:"window,omitempty"`
}

// Commands is what the panel can send as a slash command, and with which options.
var Commands = map[string][]string{
	"clear":          nil,
	"compact":        nil,
	"context":        nil,
	"usage":          nil,
	"reload-plugins": nil,
	"reload-skills":  nil,
	"model":          {"default", "fable", "opus", "opus[1m]", "sonnet", "haiku"},
	"effort":         {"low", "medium", "high", "xhigh", "max", "ultracode"},
}

func commandNames() []string {
	out := make([]string, 0, len(Commands)+len(CodexCommands))
	for name := range Commands {
		out = append(out, name)
	}
	for name := range CodexCommands {
		if _, both := Commands[name]; !both {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// AskKinds asks what this executor can do.
const AskKinds = "kinds"

// AskPermission asks which permission prompt a session is standing on.
const AskPermission = "permission"

// AskWindow asks whether a session has a terminal window open on the host.
const AskWindow = "window"

// AskModels asks what a session can be switched to: its models as claude
// lists them, and the mode and the effort it runs with.
const AskModels = "models"

// AskMcp asks a session on the stream about its MCP servers.
const AskMcp = "mcp"

// AskStatus asks a session about itself: its version and its account.
const AskStatus = "status"

// AskSetup asks a session for one of its read-only screens of settings: the
// part names which.
const AskSetup = "setup"
