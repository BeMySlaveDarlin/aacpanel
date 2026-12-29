package action

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/contourhome"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/role"
)

// ErrBadRequest means the request is not acceptable.
type ErrBadRequest struct{ msg string }

func (e ErrBadRequest) Error() string { return e.msg }

func badRequest(format string, args ...any) error {
	return ErrBadRequest{msg: fmt.Sprintf(format, args...)}
}

// Validate checks a completed-work record without admitting its kind to the
// executor's protocol. A timestamp may be in the past: the work has started.
func (r WorkRecord) Validate(kind Kind, target string) error {
	if !RecordOnly(kind) {
		return badRequest("action %s is not a work record", kind)
	}
	if target == "" || len(target) > targetMax || !safeUUID(r.From) {
		return badRequest("a work record needs the calling session's name and conversation")
	}
	if err := safeTarget(target); err != nil {
		return err
	}
	if err := safeSessionName(r.Name); err != nil {
		return badRequest("the work record needs a valid observer or alarm name: %v", err)
	}
	if kind == ObserverStart {
		if strings.TrimSpace(r.Command) == "" || r.At != "" || r.Every != "" {
			return badRequest("an observer record needs its command and no alarm schedule")
		}
		if !filepath.IsAbs(r.Cwd) || len(r.Cwd) > pathMax {
			return badRequest("an observer record needs its absolute working directory")
		}
		return nil
	}
	if r.Command != "" || r.Cwd != "" {
		return badRequest("an alarm record carries no command or working directory")
	}
	if _, err := time.Parse(time.RFC3339, r.At); err != nil {
		return badRequest("an alarm record needs the first ring as an RFC 3339 moment")
	}
	if r.Every != "" {
		if span, err := time.ParseDuration(r.Every); err != nil || span <= 0 {
			return badRequest("an alarm record's period must be a positive duration")
		}
	}
	return nil
}

// Validate checks the request before it reaches anything that executes.
func (r Request) Validate() error {
	if r.Draft != nil && r.Ask != AskDraft {
		return badRequest("only the draft of a card carries what it is drafted from")
	}
	if r.Checklist != nil && r.Ask != AskChecklist {
		return badRequest("only a checklist review carries its input")
	}
	if r.Claim != "" {
		if r.Kind != SessionLetter || len(r.Claim) != 32 || strings.Trim(r.Claim, "abcdef0123456789") != "" || r.ParentQuestion != "" || r.Report != nil {
			return badRequest("a claim letter needs its claim id and no other panel event")
		}
		if r.From == "" && r.FromPeer == nil && (!safeUUID(r.Conversation) || r.FromCodex != nil || r.Caller != "" || r.MessageID == "") {
			return badRequest("panel claim mail needs its recipient conversation and message id, with no agent sender")
		}
		if (r.From != "" || r.FromPeer != nil) && r.MessageID != "" {
			return badRequest("only panel claim mail names a message")
		}
	}
	if r.Sleeping && ((r.Kind != SessionClose && r.Kind != AlarmCancel) || !safeUUID(r.Conversation) || r.Caller != "") {
		return badRequest("a sleep close or sleeping alarm cancellation needs its conversation and no caller")
	}
	if r.Report != nil && (r.Kind != SessionLetter || !safeUUID(r.Report.Thread) || !safeUUID(r.Report.Parent) || r.Conversation != r.Report.Parent || r.From != "" || r.FromCodex != nil || r.Caller != "" || r.ParentQuestion != "") {
		return badRequest("a helper report needs its child and recipient conversations and has no other sender")
	}
	if r.Silent && (r.Kind != SessionResume || r.Agent == ResumeCodex || r.Text != "") {
		return badRequest("a silent resume takes a Claude or Gemini conversation and no message")
	}
	if r.Fork && (r.Kind != SessionResume || r.Agent != ResumeAgy || r.Project == nil) {
		return badRequest("only a Gemini resume in a mapped project can fork to another directory")
	}
	if r.Clean && ((r.Kind != SessionRestart && r.Kind != SessionReset) || r.Resume != "" || r.Text != "" || r.AutoRestart) {
		return badRequest("a clean restart starts a new conversation without a message or preparation cycle")
	}
	if r.AutoRestart && ((r.Kind != SessionRestart && r.Kind != SessionReset) || r.Resume != "" || !safeUUID(r.Conversation)) {
		return badRequest("an automatic restart needs its conversation and starts with an empty context")
	}
	if r.Anyway && !r.AutoRestart && r.Kind != SessionConvert && r.Kind != SessionMove {
		return badRequest("only an automatic restart, conversion or move can end unfinished work")
	}
	if r.Move != nil && r.Kind != ProjectMove {
		return badRequest("only a project move carries a move specification")
	}
	if r.Caller != "" && ((r.Ask != AskChild && r.Kind != SessionClose && r.Kind != SessionAnswer && r.Kind != SessionLetter && r.Kind != SessionMove) || !safeUUID(r.Caller)) {
		return badRequest("only a child close, answer, letter, move or ownership check takes a caller conversation, which must be a uuid")
	}
	if r.Caller != "" && r.Kind == SessionLetter && r.From != r.Caller {
		return badRequest("a parent reply must come from its caller conversation")
	}
	if r.ParentQuestion != "" && (r.Kind != SessionLetter || !safeUUID(r.ParentQuestion) || !safeUUID(r.Conversation) || r.Caller != "" || r.From != "" || r.FromCodex != nil) {
		return badRequest("a parent question needs its child and recipient conversations and has no agent sender")
	}
	if r.Contour != "" && r.Ask != AskCodexModels && r.Agent != ResumeCodex && r.Agent != ResumeAgy && r.Kind != TaskSummary {
		return badRequest("only the question of the codex models and a resume of codex or agy name a contour")
	}
	if r.Discover && r.Ask != AskMcp {
		return badRequest("only the question of the MCP servers discovers them")
	}
	if r.Ask != "" {
		if r.Kind != "" || r.Resume != "" || r.Secret != nil || r.Agent != "" || r.Intents != nil {
			return badRequest("question %q performs no actions", r.Ask)
		}
		if r.Account != nil {
			if r.Ask != AskCodexModels || r.Account.Agent != ResumeCodex || r.Account.Contour != r.Contour {
				return badRequest("only the question of the codex models names an account: one of codex of the contour it asks")
			}
			if err := validAccount(*r.Account); err != nil {
				return err
			}
		}
		switch r.Ask {
		case AskKinds, AskTerms, AskSecrets, AskCodexModels, AskAgyModels, AskHeavy, AskHeadroom, AskSleepingAlarms:
			if r.Target != "" {
				return badRequest("question %q has no target", r.Ask)
			}
			if r.Contour != "" && !safeID(r.Contour) {
				return badRequest("the contour %q is not a name of one", r.Contour)
			}
		case AskGuards:
			return validateGuards(r)
		case AskPlugin:
			return validatePluginOp(r)
		case AskPermission, AskWindow, AskModels, AskMcp, AskStatus, AskCommands, AskSide, AskSetup, AskProcesses, AskIntent, AskQuestion, AskOpening, AskChild, AskChecklist, AskChildren, AskDraft:
			if r.Target == "" {
				return badRequest("question %q without a session name", r.Ask)
			}
			if len(r.Target) > targetMax {
				return badRequest("the session name is longer than %d characters", targetMax)
			}
			if err := safeTarget(r.Target); err != nil {
				return err
			}
			if r.Ask == AskQuestion {
				return validateQuestion(r)
			}
			if r.Ask == AskDraft {
				return validateDraft(r)
			}
			if r.Ask == AskChecklist {
				return validateChecklist(r)
			}
			if r.Ask == AskChildren && !safeUUID(r.Conversation) {
				return badRequest("a children lookup needs its opening conversation")
			}
			if r.Ask == AskOpening && !safeUUID(r.Conversation) {
				return badRequest("an opening lookup needs its child's conversation")
			}
			if r.Ask == AskChild && (!safeUUID(r.Caller) || r.Conversation != "") {
				return badRequest("a child ownership check needs its caller conversation and no other conversation")
			}
			if r.Ask == AskSide {
				return validateSide(r)
			}
			if (r.Ask == AskSetup) != (r.Part != "") || (r.Part != "" && !SetupParts[r.Part]) {
				return badRequest("question %q names no screen the panel knows: %q", r.Ask, r.Part)
			}
			if r.Text != "" || len(r.History) > 0 {
				return badRequest("question %q carries no text", r.Ask)
			}
		default:
			return badRequest("unknown question %q", r.Ask)
		}
		return nil
	}
	if r.ID == "" {
		return badRequest("request without an id")
	}
	if len(r.ID) > idMax {
		return badRequest("the id is longer than %d characters", idMax)
	}
	if !safeID(r.ID) {
		return badRequest("the id contains forbidden characters")
	}
	if !Valid(r.Kind) {
		return badRequest("unknown action %q", r.Kind)
	}
	if r.Target == "" {
		return badRequest("action %s without a target", r.Kind)
	}
	targetLimit := targetMax
	if r.Kind == ProjectCreate || r.Kind == ProjectMove {
		targetLimit = pathMax
	}
	if len(r.Target) > targetLimit {
		return badRequest("the target is longer than %d characters", targetLimit)
	}
	switch {
	case r.Kind == SessionFreeze || r.Kind == SessionThaw || r.Kind == SessionConvert || r.Kind == SessionMove:
		if !safeUUID(r.Conversation) {
			return badRequest("action %s needs the conversation the session must still run", r.Kind)
		}
	case r.Kind == SessionReset && r.Conversation != "":
		if !safeUUID(r.Conversation) {
			return badRequest("the conversation id does not look like a uuid")
		}
	case r.Kind == SessionKill && r.Conversation != "":
		if !safeUUID(r.Conversation) {
			return badRequest("action %s conversation id does not look like a uuid", r.Kind)
		}
	case r.Kind == CodexUpdate || r.Kind == ClaudeUpdate:
		if r.Target != "host" {
			return badRequest("agent updates target the host")
		}
	case r.Kind == SessionPermit:
		if r.Permit == nil {
			return badRequest("action %s without the item to press", r.Kind)
		}
		if r.Permit.Option < 1 || r.Permit.Option > askOptionsMax {
			return badRequest("permission item %d is outside the range 1..%d", r.Permit.Option, askOptionsMax)
		}
		if r.Permit.Fingerprint == "" {
			return badRequest("a keypress without a dialog fingerprint: there would be nothing to check it against")
		}
		if len(r.Permit.Fingerprint) > PermitFingerprintMax {
			return badRequest("the fingerprint is longer than %d characters", PermitFingerprintMax)
		}
		if !safeID(r.Permit.Fingerprint) {
			return badRequest("the fingerprint contains forbidden characters")
		}
	case r.Kind == SessionAnswer, r.Kind == SessionDismiss:
		if r.Answer == nil {
			return badRequest("action %s without the question it belongs to", r.Kind)
		}
		if r.Answer.AskID == "" || !safeID(r.Answer.AskID) {
			return badRequest("an answer to a question without a usable id")
		}
		if len(r.Answer.AskID) > idMax {
			return badRequest("the question id is longer than %d characters", idMax)
		}
		if r.Kind == SessionDismiss {
			if len(r.Answer.Picks) > 0 || len(r.Answer.Texts) > 0 || len(r.Answer.Notes) > 0 {
				return badRequest("dismissing a question carries no answer: it interrupts the round instead of answering")
			}
			break
		}
		if len(r.Answer.Picks) == 0 {
			return badRequest("the answer is empty: neither picked options nor words of your own")
		}
		if len(r.Answer.Picks) > askQuestionsMax {
			return badRequest("the answer holds more than %d questions", askQuestionsMax)
		}
		for i, picks := range r.Answer.Picks {
			if len(picks) > askOptionsMax {
				return badRequest("question %d has more than %d options picked", i+1, askOptionsMax)
			}
			for _, pick := range picks {
				if pick < 1 || pick > askOptionsMax {
					return badRequest("question %d has a non-existent option %d picked", i+1, pick)
				}
			}
		}
		if len(r.Answer.Texts) > 0 {
			if len(r.Answer.Texts) != len(r.Answer.Picks) {
				return badRequest("%d answers of your own against %d questions in the answer",
					len(r.Answer.Texts), len(r.Answer.Picks))
			}
			for i, text := range r.Answer.Texts {
				if text == "" {
					continue
				}
				if strings.TrimSpace(text) == "" {
					return badRequest("your own answer to question %d is nothing but spaces", i+1)
				}
				if len([]rune(text)) > AskTextMax {
					return badRequest("your own answer to question %d is longer than %d characters", i+1, AskTextMax)
				}
				if err := safeText(text); err != nil {
					return err
				}
				// A pick beside words of one's own is the question's to refuse:
				// a multiple choice takes both, a single one and a terminal
				// dialog do not, and only the executor holds the question.
			}
		}
		if len(r.Answer.Notes) > 0 {
			if len(r.Answer.Notes) != len(r.Answer.Picks) {
				return badRequest("%d notes against %d questions in the answer", len(r.Answer.Notes), len(r.Answer.Picks))
			}
			for i, note := range r.Answer.Notes {
				if note == "" {
					continue
				}
				if strings.TrimSpace(note) == "" {
					return badRequest("the note to question %d is nothing but spaces", i+1)
				}
				if len([]rune(note)) > AskTextMax {
					return badRequest("the note to question %d is longer than %d characters", i+1, AskTextMax)
				}
				if err := safeText(note); err != nil {
					return err
				}
				if len(r.Answer.Picks[i]) == 0 {
					return badRequest("the note to question %d stands beside nothing: no option is picked", i+1)
				}
			}
		}
	case r.Answer != nil:
		return badRequest("action %s takes no answers to questions", r.Kind)
	}
	switch {
	case r.Kind == TaskSummary:
		if r.Project == nil || r.Contour == "" || !safeID(r.Contour) || strings.TrimSpace(r.Text) == "" || len(r.Text) > 256<<10 {
			return badRequest("a task summary needs a mapped contour project and a bounded prompt")
		}
		if err := safeText(r.Text); err != nil {
			return err
		}
		if err := r.Summary.validate(); err != nil {
			return err
		}
	case r.Kind == SessionSend, r.Kind == SessionFile, r.Kind == SessionLetter:
		if r.Kind != SessionFile && strings.TrimSpace(r.Text) == "" {
			return badRequest("a message to the session without text")
		}
		limit := TextMax
		if r.Kind == SessionLetter && r.Claim != "" {
			limit += 512
		}
		if len([]rune(r.Text)) > limit {
			return badRequest("the message is longer than %d characters", limit)
		}
		if err := safeText(r.Text); err != nil {
			return err
		}
		// A letter reaches the model inside its envelope, where a slash is
		// only a character: it runs no command.
		if name, refused := refusedCommand(r.Text); refused && r.Kind != SessionLetter {
			return badRequest("/%s is not sent from the panel: %s", name, Refused[name])
		}
	case r.Kind == SessionShell:
		if strings.TrimSpace(r.Text) == "" {
			return badRequest("a shell command without the command")
		}
		if len([]rune(r.Text)) > TextMax {
			return badRequest("the command is longer than %d characters", TextMax)
		}
		if err := safeText(r.Text); err != nil {
			return err
		}
	case r.Kind == SessionRestart && r.Text != "":
		if err := goingOnWith(r); err != nil {
			return err
		}
	case r.Kind == SessionReset && r.Text != "":
		if err := resetIntent(r.Text); err != nil {
			return err
		}
	case r.Kind == SessionMove:
		if r.Caller == "" && strings.TrimSpace(r.Text) == "" {
			return badRequest("moving this session needs a message to continue with")
		}
		if r.Text != "" {
			if err := RestartIntent(r.Text); err != nil {
				return err
			}
		}
	case r.Text != "":
		return badRequest("action %s takes no message text", r.Kind)
	}
	if r.Kind != TaskSummary && r.Summary != nil {
		return badRequest("action %s takes no summary options", r.Kind)
	}
	if r.Kind == PluginAction {
		if r.Text != "" || len(r.Files) > 0 || r.Command != nil || r.Setting != nil || r.Mcp != nil ||
			r.Rename != "" || r.Remote != nil || r.Intents != nil || r.Pin != nil || r.Role != nil ||
			r.Parent != "" || r.Work != nil || r.Terminal != "" || r.Project != nil || r.MessageID != "" ||
			r.Asked != "" || r.Use != "" || r.From != "" || r.FromPeer != nil || r.FromCodex != nil ||
			r.Switch != nil || r.Resume != "" || r.Agent != "" || r.Secret != nil || r.Account != nil {
			return badRequest("action %s carries only plugin parameters", r.Kind)
		}
		return validatePluginAction(r)
	}
	if r.Plugin != nil {
		return badRequest("action %s takes no plugin parameters", r.Kind)
	}
	if r.Kind == SessionFile {
		if len(r.Files) == 0 {
			return badRequest("a file with no content")
		}
		if len(r.Files) > FilesMax {
			return badRequest("%d files against a ceiling of %d at a time", len(r.Files), FilesMax)
		}
		total := 0
		for _, f := range r.Files {
			if len(f.Data) == 0 {
				return badRequest("file %q has no content", f.Name)
			}
			if len(f.Data) > FileMax {
				return badRequest("file %q is larger than %d MB", f.Name, FileMax>>20)
			}
			if err := safeFileName(f.Name); err != nil {
				return err
			}
			if err := f.checkPreview(); err != nil {
				return err
			}
			total += len(f.Data)
		}
		if total > FilesBytesMax {
			return badRequest("the files together weigh %d MB against a ceiling of %d MB at a time",
				total>>20, FilesBytesMax>>20)
		}
	} else if len(r.Files) > 0 {
		return badRequest("action %s takes no files", r.Kind)
	}
	if r.Kind == SessionCommand {
		if r.Command == nil || r.Command.Name == "" {
			return badRequest("a slash command without a name")
		}
		if err := r.Command.validateCodex(); err != nil {
			return err
		}
		args, ok := Commands[r.Command.Name]
		if _, codex := CodexCommands[r.Command.Name]; codex && !ok {
			args, ok = nil, true
		}
		if !ok {
			return badRequest("command %q is not in the allowed list: %s",
				r.Command.Name, strings.Join(commandNames(), ", "))
		}
		switch {
		case len(args) == 0 && r.Command.Arg != "":
			return badRequest("command /%s takes no argument", r.Command.Name)
		case r.Command.Name == "model" && ModelName(r.Command.Arg):
		case len(args) > 0 && !slices.Contains(args, r.Command.Arg):
			return badRequest("command /%s has no option %q; it has %s",
				r.Command.Name, r.Command.Arg, strings.Join(args, ", "))
		}
	} else if r.Command != nil {
		return badRequest("action %s takes no slash commands", r.Kind)
	}
	if r.Kind == SessionSet {
		if err := r.Setting.validate(); err != nil {
			return err
		}
	} else if r.Setting != nil {
		return badRequest("action %s changes no settings", r.Kind)
	}
	if r.Kind == SessionMcp {
		if err := r.Mcp.validate(); err != nil {
			return err
		}
	} else if r.Mcp != nil {
		return badRequest("action %s changes no MCP server", r.Kind)
	}
	switch {
	case r.Kind == SessionRename && CodexName(r.Target):
		if err := safeThreadName(r.Rename); err != nil {
			return err
		}
	case r.Kind == SessionRename:
		if err := safeSessionName(r.Rename); err != nil {
			return err
		}
		if r.Rename == r.Target {
			return badRequest("session %s is called so already", r.Target)
		}
	case r.Kind == TermRename:
		if err := safeTermName(r.Rename); err != nil {
			return err
		}
	case r.Rename != "":
		return badRequest("action %s renames no session", r.Kind)
	}
	if r.TermCommand != "" && (r.Kind != TermStart || len([]rune(r.TermCommand)) > 2000 || strings.IndexByte(r.TermCommand, 0) >= 0) {
		return badRequest("only term.start accepts a command, up to 2000 characters without NUL")
	}
	if r.Log != "" && (r.Kind != TermPeek || !filepath.IsAbs(r.Log)) {
		return badRequest("only term.peek accepts an absolute log path")
	}
	if r.Capture != nil {
		if r.Kind != TermPeek || !personrequest.ValidID(r.Capture.Act) || r.Capture.Step < 1 || r.Capture.Step > 10 || r.Log != "" {
			return badRequest("only term.peek accepts an act id and a step from 1 to 10, without a log path")
		}
	}
	if r.Place != "" && r.Kind != TermStart {
		return badRequest("action %s opens nothing in a place", r.Kind)
	}
	if r.Kind == SessionRemote {
		if r.Remote == nil {
			return badRequest("action %s without saying on or off", r.Kind)
		}
	} else if r.Remote != nil {
		return badRequest("action %s switches no remote control", r.Kind)
	}
	if r.Kind == SessionIntent {
		if err := validIntents(r.Intents); err != nil {
			return err
		}
	} else if r.Intents != nil {
		return badRequest("action %s sets no opening messages", r.Kind)
	}
	if r.Kind == SessionPin {
		if r.Pin == nil {
			return badRequest("action %s without saying pinned or unpinned", r.Kind)
		}
	} else if r.Pin != nil {
		return badRequest("action %s sets no pin", r.Kind)
	}
	if r.Kind == SessionRole {
		if r.Role == nil {
			return badRequest("action %s without the role: an empty one clears it", r.Kind)
		}
		if err := validRole(*r.Role); err != nil {
			return err
		}
	} else if r.Role != nil {
		return badRequest("action %s sets no role", r.Kind)
	}
	if r.Kind == SessionChecklist {
		if r.ChecklistEdit == nil {
			return badRequest("action %s without the checklist change", r.Kind)
		}
		if err := r.ChecklistEdit.Validate(); err != nil {
			return badRequest("%s", err)
		}
	} else if r.ChecklistEdit != nil {
		return badRequest("action %s changes no checklist", r.Kind)
	}
	if r.Kind == SessionParent || (r.Kind == SessionResume && (r.Agent == ResumeCodex || r.Agent == ResumeAgy) && r.Parent != "") {
		if r.Parent == "" {
			return badRequest("action %s without the session to stand %s under", r.Kind, r.Target)
		}
		if err := ValidParent(r.Parent); err != nil {
			return err
		}
		// A resumed codex thread is the session of its address: its target is
		// only the base of the title the executor gives it, and a helper
		// resumed in its parent's project carries the parent's name there. A
		// resumed agy session comes up under a free name after its target (as
		// a project open or claude resume does) and never takes its parent's
		// name, so target equal to parent is allowed there too.
		switch {
		case r.Kind == SessionParent:
			if r.Parent == r.Target {
				return badRequest("session %s does not stand under itself", r.Target)
			}
		case r.Kind == SessionResume && r.Agent == ResumeCodex:
			if self := CodexSessionName(r.Resume); r.Parent == self {
				return badRequest("session %s does not stand under itself", self)
			}
		}
	} else if r.Parent != "" {
		return badRequest("action %s stands no session under another", r.Kind)
	}
	switch {
	case r.Kind == ObserverStop, r.Kind == AlarmCancel:
		// The executor names an observer and an alarm by sixteen hex digits,
		// and nothing on a screen is their line.
		if r.Work == nil || !heldID(r.Work.ID) {
			return badRequest("action %s without the id the executor keeps it under", r.Kind)
		}
		if r.Work.Line != "" {
			return badRequest("action %s has no line: the id alone names it", r.Kind)
		}
	case r.Kind == TaskStop, r.Kind == AgentStop:
		if r.Work == nil {
			return badRequest("action %s without the work to stop", r.Kind)
		}
		if r.Work.ID == "" {
			return badRequest("action %s without a work id", r.Kind)
		}
		if len(r.Work.ID) > idMax {
			return badRequest("the work id is longer than %d characters", idMax)
		}
		if !safeID(r.Work.ID) {
			return badRequest("the work id contains forbidden characters")
		}
		if r.Kind == AgentStop {
			if r.Work.Line != "" {
				return badRequest("%s has no line: the agent's name is its line on the screen", r.Kind)
			}
			break
		}
		// A session on the stream stops a task by its id alone; the line is
		// what a console is checked against, and the executor asks for it there.
		if len([]rune(r.Work.Line)) > workLineMax {
			return badRequest("the task line is longer than %d characters", workLineMax)
		}
		if strings.ContainsAny(r.Work.Line, "\n\t") {
			return badRequest("the task line spans several lines, while on the screen it is one line")
		}
		if err := safeText(r.Work.Line); err != nil {
			return err
		}
	case r.Work != nil:
		return badRequest("action %s stops no background work", r.Kind)
	}
	switch {
	case r.Kind == SessionBGAttach && !TermID(r.Terminal):
		return badRequest("a background attachment needs a panel terminal id")
	case r.Kind == AccountLogin && !TermID(r.Terminal):
		return badRequest("a sign-in of an account needs a panel terminal id")
	case r.Kind != SessionBGAttach && r.Kind != AccountLogin && r.Terminal != "":
		return badRequest("action %s creates no attachment terminal", r.Kind)
	}
	if r.Kind == SessionBGAdopt && r.Project == nil {
		return badRequest("a background adoption needs its mapped project")
	}
	if r.Kind == SessionConvert && r.Project == nil {
		return badRequest("a session conversion needs its mapped project")
	}
	if r.Kind == SessionMove && r.Project == nil {
		return badRequest("a session move needs its target mapped project")
	}
	if r.Project != nil {
		if r.Kind != SessionOpen && r.Kind != SessionResume && r.Kind != SessionSwitch && r.Kind != SessionRestart && r.Kind != SessionReset && r.Kind != SessionConvert && r.Kind != SessionMove && r.Kind != SessionBGAdopt && r.Kind != TaskSummary {
			return badRequest("action %s takes no project", r.Kind)
		}
		if err := r.Project.validate(); err != nil {
			return err
		}
	}
	if r.MessageID != "" {
		if r.Kind != SessionSend && r.Kind != SessionUnqueue && r.Kind != SessionShell && !(r.Kind == SessionLetter && r.Claim != "") {
			return badRequest("action %s names no message", r.Kind)
		}
		if !safeUUID(r.MessageID) {
			return badRequest("the message id does not look like a uuid")
		}
	} else if r.Kind == SessionUnqueue {
		return badRequest("action %s without the message to take back", r.Kind)
	}
	if r.Asked != "" {
		if r.Kind != SessionSend {
			return badRequest("action %s answers no question", r.Kind)
		}
		if len(r.Asked) > idMax || !safeID(r.Asked) {
			return badRequest("the id of the question is not an id of codex's")
		}
	}
	if r.Use != "" {
		if r.Kind != SessionBackground {
			return badRequest("action %s moves no call", r.Kind)
		}
		if len(r.Use) > idMax {
			return badRequest("the call id is longer than %d characters", idMax)
		}
		if !safeID(r.Use) {
			return badRequest("the call id contains forbidden characters")
		}
	}
	if r.Kind == SessionLetter {
		if r.From == "" && r.FromPeer == nil && r.ParentQuestion == "" && r.Report == nil && r.Claim == "" {
			return badRequest("a letter without the conversation it comes from: it would have no sender")
		}
		if r.From != "" && r.FromPeer != nil {
			return badRequest("a letter carries one sender, session or peer")
		}
		if r.From != "" && !safeUUID(r.From) {
			return badRequest("the conversation a letter comes from does not look like a uuid")
		}
		if r.FromPeer != nil {
			if r.ParentQuestion != "" || r.Report != nil || r.FromCodex != nil || r.Conversation != "" || r.Caller != "" {
				return badRequest("external peer mail cannot carry a session sender or panel event")
			}
			if err := validatePeerSender(r.FromPeer); err != nil {
				return err
			}
		}
	} else if r.From != "" || r.FromPeer != nil {
		return badRequest("action %s carries no letter", r.Kind)
	}
	if r.FromCodex != nil {
		if r.Kind != SessionLetter {
			return badRequest("action %s carries no letter", r.Kind)
		}
		for what, dir := range map[string]string{"the codex home": r.FromCodex.Home, "the directory": r.FromCodex.Dir} {
			if err := codexPlace(what, dir); err != nil {
				return err
			}
		}
	}
	if r.Kind == SessionSwitch {
		if r.Switch == nil {
			return badRequest("action %s without where to move the session", r.Kind)
		}
		if r.Switch.To != SwitchConsole && r.Switch.To != SwitchStream {
			return badRequest("a session moves to %q or %q, not to %q", SwitchConsole, SwitchStream, r.Switch.To)
		}
		if r.Switch.Window && r.Switch.To != SwitchConsole {
			return badRequest("a window opens to a session in tmux, not on the stream")
		}
		// A session on the stream goes to tmux with the project its
		// holder keeps; the other way the panel names the project.
		if r.Project == nil && r.Switch.To != SwitchConsole {
			return badRequest("action %s without the project: the session is started again with its launch parameters", r.Kind)
		}
	} else if r.Switch != nil {
		return badRequest("action %s moves no session", r.Kind)
	}
	if r.Kind == SessionResume && r.Resume == "" {
		return badRequest("resuming a session without a conversation id")
	}
	if r.Agent != "" {
		if r.Kind != SessionResume && r.Kind != SessionRestart && r.Kind != SessionReset && !(r.Kind == SessionClose && r.Agent == ResumeAgy) {
			return badRequest("action %s names no agent", r.Kind)
		}
		if r.Agent != ResumeCodex && r.Agent != ResumeAgy {
			return badRequest("a resume goes on with a conversation of claude, %s or %s, not of %q", ResumeCodex, ResumeAgy, r.Agent)
		}
		if r.Kind == SessionClose && (!safeUUID(r.Conversation) || r.Caller != "" || r.Sleeping || r.Contour != "") {
			return badRequest("closing an outside Gemini session needs its conversation uuid and no caller, sleep or contour")
		}
		if r.Kind == SessionResume && r.Agent == ResumeCodex {
			if r.Contour == "" || !safeID(r.Contour) {
				return badRequest("a resume of a codex thread names the contour whose daemon keeps it, not %q", r.Contour)
			}
			if r.Project != nil {
				return badRequest("a resume of a codex thread takes no project: the daemon of its home knows where it ran")
			}
		}
		if r.Kind == SessionResume && r.Agent == ResumeAgy {
			if r.Contour != "" && !safeID(r.Contour) {
				return badRequest("the contour %q is not a name of one", r.Contour)
			}
			if r.Contour == "" && r.Project == nil {
				return badRequest("a resume of an agy session names its contour or project")
			}
		}
	}
	if r.Resume != "" {
		if r.Kind != SessionResume && r.Kind != SessionRestart {
			return badRequest("action %s takes no conversation id", r.Kind)
		}
		if !safeUUID(r.Resume) {
			return badRequest("the conversation id does not look like a uuid")
		}
	}
	if r.Kind == SecretPut || r.Kind == SecretDrop {
		if err := validateSecret(r); err != nil {
			return err
		}
	} else if r.Secret != nil && r.Kind != AccountToken {
		return badRequest("action %s saves no secret", r.Kind)
	}
	if r.Codex != nil {
		if r.Kind != SessionResume || r.Agent != ResumeCodex {
			return badRequest("only a resume of a codex thread carries codex start overrides")
		}
		if r.Codex.Sandbox != "" || len(r.Codex.WritableRoots) > 0 {
			return badRequest("a codex resume takes only model and effort overrides")
		}
		if err := r.Codex.Validate(); err != nil {
			return err
		}
	}
	agentResume := r.Kind == SessionResume && (r.Agent == ResumeCodex || (r.Agent == ResumeAgy && r.Project == nil))
	if r.Account != nil && agentResume {
		if err := resumedOn(r); err != nil {
			return err
		}
	} else if (r.Account != nil) != AccountKind(r.Kind) {
		return badRequest("only the actions on the home or the token of an account and a resume of a codex or agy " +
			"session name the contour and the agent of an account, and the actions on the account always do")
	}
	if r.Kind == SecretDrop {
		return nil
	}
	if r.Kind == ProjectMove {
		if r.Move == nil || r.Move.From == r.Move.To || !safeID(r.Move.ID) || r.Move.ID == "" || len(r.Move.ID) > idMax {
			return badRequest("a project move needs two different config directories")
		}
		for _, path := range []string{r.Target, r.Move.From, r.Move.To} {
			if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(path) > pathMax {
				return badRequest("a project move needs clean absolute paths")
			}
			if err := safePath(path); err != nil {
				return err
			}
		}
		if r.Move.Finish != "" && r.Move.Finish != "commit" && r.Move.Finish != "rollback" {
			return badRequest("unknown project move finish %q", r.Move.Finish)
		}
		return nil
	}
	if r.Account != nil && !agentResume {
		if r.Account.Name != "" {
			return badRequest("action %s names the account in its target", r.Kind)
		}
		if err := validToken(r); err != nil {
			return err
		}
		return validAccount(AccountRef{Contour: r.Account.Contour, Agent: r.Account.Agent, Name: r.Target, Auth: r.Account.Auth})
	}
	if r.Kind == ProjectCreate {
		if !strings.HasPrefix(r.Target, "/") {
			return badRequest("the project path %q is not absolute", r.Target)
		}
		return safePath(r.Target)
	}
	if TermKind(r.Kind) {
		return validateTerm(r)
	}
	return safeTarget(r.Target)
}

// goingOnWith keeps intent on manual restarts tied to a continued conversation.
// The service's context cycle and a Codex restart can carry it into a fresh one.
func goingOnWith(r Request) error {
	if r.Resume == "" && !r.AutoRestart && r.Agent != ResumeCodex && r.Agent != ResumeAgy {
		return badRequest("a message to go on with is for a restart that goes on with the conversation; " +
			"one that starts anew opens with the map's message after a restart")
	}
	return RestartIntent(r.Text)
}

// RestartIntent checks words used as the first message, either on a continued
// conversation or after the session has saved its state for an automatic restart.
func RestartIntent(intent string) error {
	text := strings.TrimSpace(intent)
	if text == "" {
		return badRequest("the message to go on with is empty")
	}
	if len([]rune(intent)) > IntentMax {
		return badRequest("the message to go on with is longer than %d characters", IntentMax)
	}
	if strings.HasPrefix(text, "-") {
		return badRequest("the message to go on with starts with a dash, which claude in a terminal takes for an option")
	}
	if strings.HasPrefix(text, "/") {
		return badRequest("the message to go on with starts with /, which claude runs as a command rather than " +
			"reads as words")
	}
	return safeText(intent)
}

// resetIntent checks the composed first message delivered to a fresh context
// after session.reset. Unlike RestartIntent it allows a full handoff payload up
// to TextMax while keeping the same guard against leading flags or commands.
func resetIntent(intent string) error {
	text := strings.TrimSpace(intent)
	if text == "" {
		return badRequest("the reset message is empty")
	}
	if len([]rune(intent)) > TextMax {
		return badRequest("the reset message is longer than %d characters", TextMax)
	}
	if strings.HasPrefix(text, "-") {
		return badRequest("the reset message starts with a dash, which claude in a terminal takes for an option")
	}
	if strings.HasPrefix(text, "/") {
		return badRequest("the reset message starts with /, which claude runs as a command rather than reads as words")
	}
	return safeText(intent)
}

// ValidParent checks the name of the session another stands under. It goes
// into the environment of the child and back into the snapshot, so it is a
// session name like any other: one with a way out of a path or a character
// the names never carry is refused.
func ValidParent(name string) error {
	if len(name) > targetMax {
		return badRequest("the name of the parent session is longer than %d characters", targetMax)
	}
	if err := safeTarget(name); err != nil {
		return err
	}
	if strings.Contains(name, "/") {
		return badRequest("the name of the parent session %q contains /", name)
	}
	return nil
}

// validRole checks a role as the session's role tool would keep it: no
// longer than a role is, and with no control characters but line breaks and
// tabs.
func validRole(text string) error {
	if _, err := role.Clean(text); err != nil {
		return badRequest("%v", err)
	}
	return safeText(text)
}

func (p Project) validate() error {
	if p.OpenedBy != "" && !safeUUID(p.OpenedBy) {
		return badRequest("the conversation opening a session must be a uuid")
	}
	if p.Role != nil {
		if err := validRole(p.Role.Text); err != nil {
			return err
		}
		if p.Role.Opener != "" {
			if err := ValidParent(p.Role.Opener); err != nil {
				return err
			}
		}
	}
	if p.Codex != nil {
		if err := p.Codex.Validate(); err != nil {
			return err
		}
	}
	if p.Path == "" {
		return badRequest("a project without a path")
	}
	if len(p.Path) > pathMax {
		return badRequest("the project path is longer than %d characters", pathMax)
	}
	if !strings.HasPrefix(p.Path, "/") {
		return badRequest("the project path %q is not absolute", p.Path)
	}
	if err := safePath(p.Path); err != nil {
		return err
	}
	if p.Session == "" {
		return badRequest("a project without a session name")
	}
	if len(p.Session) > targetMax {
		return badRequest("the session name is longer than %d characters", targetMax)
	}
	if err := safeTarget(p.Session); err != nil {
		return err
	}
	if strings.Contains(p.Session, "/") {
		return badRequest("the session name %q contains /", p.Session)
	}
	if p.Parent != "" {
		if err := ValidParent(p.Parent); err != nil {
			return err
		}
	}
	if len(p.Launch) > 0 {
		if len(p.Launch) > launchMax {
			return badRequest("the launch parameters are longer than %d bytes", launchMax)
		}
		var obj map[string]any
		if err := json.Unmarshal(p.Launch, &obj); err != nil {
			return badRequest("the launch parameters are not a JSON object: %v", err)
		}
	}
	if p.ClaudeBin != "" {
		if len(p.ClaudeBin) > pathMax {
			return badRequest("the path to claude is longer than %d characters", pathMax)
		}
		if !strings.HasPrefix(p.ClaudeBin, "/") {
			return badRequest("the path to claude %q is not absolute", p.ClaudeBin)
		}
		if err := safePath(p.ClaudeBin); err != nil {
			return err
		}
	}
	if p.Account != nil {
		if p.ConfigDir != "" {
			return badRequest("a session starts on an account or on a config directory, not on both")
		}
		if agent := LaunchAgent(p.Launch); p.Account.Agent != agent {
			return badRequest("a session of %s starts on an account of %s, not of %q", agent, agent, p.Account.Agent)
		}
		if p.Account.Auth == AuthHome {
			return badRequest("a session starts on an account on its token, or on the sign-in of its home with no word of it")
		}
		if err := validAccount(*p.Account); err != nil {
			return err
		}
	}
	if p.ConfigDir != "" {
		if len(p.ConfigDir) > pathMax {
			return badRequest("the profile config directory is longer than %d characters", pathMax)
		}
		if !strings.HasPrefix(p.ConfigDir, "/") {
			return badRequest("the profile config directory %q is not absolute", p.ConfigDir)
		}
		if err := safePath(p.ConfigDir); err != nil {
			return err
		}
	}
	if p.Contour != "" {
		if err := contourhome.Name(p.Contour); err != nil {
			return badRequest("the contour of the project: %v", err)
		}
	}
	return nil
}

// validToken checks what an action on the token of an account carries: the
// token itself for a put, whose refusal never quotes it, what the account
// runs on after for a take-off, and a token for a make whose account starts on
// one. The other actions on an account say nothing of what it runs on.
func validToken(r Request) error {
	if TokenKind(r.Kind) && r.Account.Agent != accounttoken.Agent {
		return badRequest("only an account of %s runs on a token, not one of %s", accounttoken.Agent, r.Account.Agent)
	}
	switch r.Kind {
	case AccountToken:
		switch {
		case r.Account.Auth != "":
			return badRequest("account.token marks the account as on its token: it names no sign-in")
		case r.Secret == nil:
			return badRequest("account.token without the token")
		case r.Secret.Name != "" || r.Secret.Act != "":
			return badRequest("account.token carries the token alone, neither a name of a secret nor an act")
		}
		if err := accounttoken.Check(r.Secret.Text); err != nil {
			return badRequest("%v", err)
		}
	case AccountUntoken:
		if r.Account.Auth != AuthHome && r.Account.Auth != AuthToken {
			return badRequest("account.untoken names what the account runs on after: %s or %s", AuthToken, AuthHome)
		}
	case AccountMake:
		// A new account goes on the sign-in of its home, or on a token with
		// none yet: its sessions stand until one is put.
		if r.Account.Auth != "" && r.Account.Auth != AuthToken {
			return badRequest("account.make puts an account on a token or says nothing of what it runs on")
		}
	default:
		if r.Account.Auth != "" {
			return badRequest("action %s says nothing of what the account runs on", r.Kind)
		}
	}
	return nil
}

// validAccount checks the names of an account: an agent with homes of
// accounts, and a contour and an account each one plain entry of a directory.
// resumedOn checks the account a resume of a codex or agy session goes on in:
// one of the same agent and contour, by all three names.
func resumedOn(r Request) error {
	if r.Account.Agent != r.Agent || r.Account.Contour != r.Contour {
		return badRequest("a %s session of contour %s resumes on an account of %s of the same contour, not %+v",
			r.Agent, r.Contour, r.Agent, *r.Account)
	}
	return validAccount(*r.Account)
}

// LaunchAgent is the agent a launch starts: codex or agy where it says so, and
// claude for anything else.
func LaunchAgent(launch []byte) string {
	return LaunchAgentOr(launch, "claude")
}

// LaunchAgentOr is the agent a launch starts: the one it explicitly names
// (claude, codex or agy), or fallback when launch leaves it unset (claude if
// fallback is empty).
func LaunchAgentOr(launch []byte, fallback string) string {
	var l struct {
		Agent string `json:"agent"`
	}
	_ = json.Unmarshal(launch, &l)
	if l.Agent == "claude" || l.Agent == ResumeCodex || l.Agent == ResumeAgy {
		return l.Agent
	}
	if fallback != "" {
		return fallback
	}
	return "claude"
}

func validAccount(a AccountRef) error {
	if !contourhome.Known(a.Agent) {
		return badRequest("agent %q has no accounts of working contours", a.Agent)
	}
	switch {
	case a.Auth != "" && a.Auth != AuthHome && a.Auth != AuthToken:
		return badRequest("an account runs on the sign-in of its home or on a token, not on %q", a.Auth)
	case a.Auth != "" && a.Agent != accounttoken.Agent:
		return badRequest("only an account of %s runs on a token, not one of %s", accounttoken.Agent, a.Agent)
	}
	for _, name := range []string{a.Contour, a.Name} {
		if err := contourhome.Name(name); err != nil {
			return badRequest("%v", err)
		}
	}
	return nil
}
