package action

import (
	"errors"
	"time"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/heavy"
	"aacpanel/internal/question"
	personrequest "aacpanel/internal/request"
	"aacpanel/internal/sessionintent"
)

var (
	// ErrNoLayout refuses the homes of accounts on a host whose panel has no
	// root of its own yet.
	ErrNoLayout = errors.New("working contours with accounts come after ./install.sh migrate: the panel's configuration has no root of its own on this host yet")
	// ErrHomeBusy refuses to let the home of an account go while something
	// still works in it: the map keeps the account then.
	ErrHomeBusy         = errors.New("the home of the account is at work")
	ErrTermNotFound     = errors.New("there is no panel terminal")
	ErrSessionNotFound  = errors.New("there is no live session")
	ErrSessionAmbiguous = errors.New("the session name is ambiguous")
)

// HomeBusyError is a refusal to let the home of an account go, in words that
// say what holds it and what to do: the executor gives it, and the service
// shows it as it came. It is an ErrHomeBusy.
type HomeBusyError string

func (e HomeBusyError) Error() string { return string(e) }

func (HomeBusyError) Is(target error) bool { return target == ErrHomeBusy }

const (
	NoLayout         = "no_layout"
	HomeBusy         = "home_busy"
	TermNotFound     = "term_not_found"
	SessionNotFound  = "session_not_found"
	SessionAmbiguous = "session_ambiguous"
	// NoToken refuses a start on an account that runs on its token while
	// the host has no token of it to read: the session stands rather than
	// start on the sign-in of its home.
	NoToken = "no_token"
)

// Response is what came out.
type Response struct {
	ID string `json:"id"`
	OK bool   `json:"ok"`

	Error string `json:"error,omitempty"`
	// Lookup codes survive the executor socket so callers need not parse
	// human wording to distinguish a missing name from an ambiguous one.
	Code string `json:"code,omitempty"`
	// MissingSecrets accompanies PluginCodeNeedsSecret refusals.
	MissingSecrets []string `json:"missingSecrets,omitempty"`

	DurationMs int64 `json:"durationMs"`

	Detail string `json:"detail,omitempty"`

	// SecretPath survives a notification failure after the file was saved.
	SecretPath string `json:"secretPath,omitempty"`

	// Session names the session a New or a resume of codex brought up, where
	// the executor knows it: a codex thread is named by its id, which nobody
	// knows before.
	Session      string         `json:"session,omitempty"`
	Conversation string         `json:"conversation,omitempty"`
	Ownership    *OwnerTransfer `json:"ownership,omitempty"`

	Kinds []Kind `json:"kinds,omitempty"`

	Permission     *Permission     `json:"permission,omitempty"`
	Opening        *Opening        `json:"opening,omitempty"`
	SleepingAlarms *SleepingAlarms `json:"sleepingAlarms,omitempty"`

	Window *Window `json:"window,omitempty"`

	Models *Models `json:"models,omitempty"`

	Mcp *Mcp `json:"mcp,omitempty"`

	Status *Status `json:"status,omitempty"`

	Intents sessionintent.Values `json:"intents,omitempty"`

	Setup *Setup `json:"setup,omitempty"`

	Question  *question.Verdict `json:"question,omitempty"`
	Checklist *ChecklistVerdict `json:"checklist,omitempty"`
	// Draft is the card AskDraft came to.
	Draft    *personrequest.Draft `json:"draft,omitempty"`
	Children []ChildSession       `json:"children,omitempty"`

	Side *Side `json:"side,omitempty"`

	Commands *SessionCommands `json:"commands,omitempty"`

	TermPeek *TermPeekResult `json:"termPeek,omitempty"`

	Account *AccountHome `json:"account,omitempty"`

	Terms []Term `json:"terms,omitempty"`

	Secrets *Secrets `json:"secrets,omitempty"`

	CodexModels []CodexModel `json:"codexModels,omitempty"`
	AgyModels   []CodexModel `json:"agyModels,omitempty"`

	Processes    []Process           `json:"processes,omitempty"`
	Heavy        *heavy.View         `json:"heavy,omitempty"`
	Headroom     *Headroom           `json:"headroom,omitempty"`
	PluginOp     *PluginOpResponse   `json:"pluginOp,omitempty"`
	PluginAction *PluginActionResult `json:"pluginAction,omitempty"`
}

// Failed builds a refusal response.
func Failed(id string, err error, took time.Duration) Response {
	resp := Response{ID: id, OK: false, Error: err.Error(), DurationMs: took.Milliseconds()}
	var saved *SavedSecretError
	if errors.As(err, &saved) {
		resp.SecretPath = saved.Path
	}
	switch {
	case errors.Is(err, ErrNoLayout):
		resp.Code = NoLayout
	case errors.Is(err, ErrHomeBusy):
		resp.Code = HomeBusy
	case errors.Is(err, ErrTermNotFound):
		resp.Code = TermNotFound
	case errors.Is(err, ErrSessionNotFound):
		resp.Code = SessionNotFound
	case errors.Is(err, ErrSessionAmbiguous):
		resp.Code = SessionAmbiguous
	case errors.Is(err, accounttoken.ErrMissing):
		resp.Code = NoToken
	default:
		if code := pluginErrorCode(err); code != "" {
			resp.Code = code
			resp.MissingSecrets = pluginErrorMissingSecrets(err)
		}
	}
	return resp
}

// Done builds a success response.
func Done(id, detail string, took time.Duration) Response {
	return Response{ID: id, OK: true, Detail: detail, DurationMs: took.Milliseconds()}
}

// AccountHome is the home of an account on the host and what a make or a
// look found in it, as the guard of the homes names it; Missing where there
// is no home of the account. SignedIn says the home holds a sign-in of its
// agent, and Who names the account where the agent keeps that beside the
// sign-in; nothing of the sign-in itself is here.
type AccountHome struct {
	Dir      string `json:"dir"`
	Missing  bool   `json:"missing,omitempty"`
	SignedIn bool   `json:"signedIn"`
	Who      string `json:"who,omitempty"`
	// Kept is where the copies the guard took aside lie, when it took any.
	Kept     string   `json:"kept,omitempty"`
	Linked   []string `json:"linked,omitempty"`
	Unlinked []string `json:"unlinked,omitempty"`
	Returned []string `json:"returned,omitempty"`
	Detached []string `json:"detached,omitempty"`
	Foreign  []string `json:"foreign,omitempty"`
}
