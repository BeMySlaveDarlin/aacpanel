package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"sync"
	"time"
)

type state struct {
	BootID       string          `json:"bootId"`
	At           int64           `json:"at"`
	AtMs         int64           `json:"atMs"`
	Host         json.RawMessage `json:"host"`
	Sessions     json.RawMessage `json:"sessions"`
	SessionNotes json.RawMessage `json:"sessionNotes"`
	Limits       json.RawMessage `json:"limits"`
	SessionsAt   int64           `json:"sessionsAt"`
	Probes       json.RawMessage `json:"probes"`
	Profiles     json.RawMessage `json:"profiles"`
	// SignIns say whether the home of every account of a working contour is
	// signed in, by the names of the home.
	SignIns json.RawMessage `json:"signIns"`
	// TokenSignIns say how the last probe on the token of every claude
	// account on its token went, by the print of the token it was given.
	TokenSignIns json.RawMessage `json:"tokenSignIns"`
	Models       json.RawMessage `json:"models"`
	// CodexReleases are the releases of codex the daemons of the homes run,
	// for the push that says one moved past the release its protocol was
	// checked against.
	Programs      json.RawMessage `json:"programs"`
	CodexReleases json.RawMessage `json:"codexReleases"`
	AgyReleases   json.RawMessage `json:"agyReleases"`
}

// CacheTTL is how long Reader caches a host snapshot before re-reading it.
var CacheTTL = time.Second

// Reader reads the state written by the agent and caches it for CacheTTL.
type Reader struct {
	path string

	mu     sync.Mutex
	cached []byte
	raw    []byte
	readAt time.Time
	err    error
}

func ageOrZero(at int64) int64 {
	if at == 0 {
		return 0
	}
	return time.Now().Unix() - at
}

func NewReader(path string) *Reader {
	return &Reader{path: path}
}

// Raw returns the snapshot exactly as the agent wrote it.
func (h *Reader) Raw() ([]byte, error) {
	if _, err := h.JSON(); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.raw, nil
}

// JSON returns the agent snapshot with its age added.
func (h *Reader) JSON() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if time.Since(h.readAt) < CacheTTL {
		return h.cached, h.err
	}
	h.readAt = time.Now()

	raw, err := os.ReadFile(h.path)
	h.raw = nil
	if err != nil {
		h.cached, h.err = nil, fmt.Errorf("the host snapshot is unavailable (%s): %w", h.path, err)
		if errors.Is(err, os.ErrNotExist) {
			h.err = fmt.Errorf("the agent has not written a snapshot yet (%s); is aacpanel-agent running?", h.path)
		}
		return nil, h.err
	}

	var st state
	if err := json.Unmarshal(raw, &st); err != nil {
		h.cached, h.err = nil, fmt.Errorf("the host snapshot cannot be parsed: %w", err)
		return nil, h.err
	}
	h.raw = raw

	out := map[string]any{
		"bootId":         st.BootID,
		"at":             st.At,
		"ageSec":         time.Now().Unix() - st.At,
		"host":           st.Host,
		"sessions":       st.Sessions,
		"sessionNotes":   st.SessionNotes,
		"limits":         st.Limits,
		"sessionsAt":     st.SessionsAt,
		"sessionsAgeSec": ageOrZero(st.SessionsAt),
		"probes":         st.Probes,
		"profiles":       st.Profiles,
		"signIns":        st.SignIns,
		"tokenSignIns":   st.TokenSignIns,
		"models":         st.Models,
		"codexReleases":  st.CodexReleases,
		"agyReleases":    st.AgyReleases,
		"programs":       st.Programs,
	}
	if st.AtMs > 0 {
		out["atMs"] = st.AtMs
	}
	payload, err := json.Marshal(out)
	if err != nil {
		h.cached, h.err = nil, err
		return nil, err
	}
	h.cached, h.err = payload, nil
	return payload, nil
}

// LiveSession is what the agent snapshot knows about a live session.
type LiveSession struct {
	Name      string `json:"session"`
	Title     string `json:"title,omitempty"`
	SessionID string `json:"sessionId"`
	// CWD is the session's working directory.
	CWD       string `json:"cwd"`
	Branch    string `json:"branch,omitempty"`
	StartedAt string `json:"startedAt"`
	// Transport is "stream" for a session its holder keeps on the stream, and
	// "bg" for Claude Code background sessions, and empty for a terminal.
	Transport string `json:"transport"`
	// HolderProtocol is the live stream or agy holder's protocol version, used
	// to gate operations an older deployed holder cannot perform.
	HolderProtocol int `json:"holderProtocol,omitempty"`
	// SwitchedFrom is the previous conversation id after an in-process context
	// reset, and SwitchedAt is when it happened, allowing the service to heal
	// ownership and DB rows idempotently if the reset reply timed out.
	SwitchedFrom string `json:"switchedFrom,omitempty"`
	SwitchedAt   string `json:"switchedAt,omitempty"`
	// Outside is a claude out of the panel's reach: on no stream and in no pane
	// of the user's tmux or of a terminal of the panel, so neither side can take
	// it over. A codex outside runs on its own, with no daemon the panel is a
	// client of.
	Outside bool `json:"outside"`
	// Agent is "codex" for a codex thread, "agy" for a Gemini session, empty for claude.
	Agent string `json:"agent"`
	// Profile is the contour name as the collector saw it.
	Profile string `json:"profile,omitempty"`
	// ConfigDir is the account or contour home directory of the session.
	ConfigDir string `json:"configDir,omitempty"`
	// CodexHome is the data directory of a codex thread.
	CodexHome string `json:"codexHome,omitempty"`
	// AgyHome is the data directory of an agy session, where its conversations
	// and state live.
	AgyHome string `json:"agyHome,omitempty"`
	// Account names the credential owner when a session borrows another account.
	Account *SessionAccount `json:"account,omitempty"`
	// Model is the session's active model id.
	Model string `json:"model,omitempty"`
	// Role is the session's assigned role in its repository.
	Role string `json:"role,omitempty"`
	// Checklist is the session's checklist from the snapshot.
	Checklist *LiveChecklist `json:"checklist,omitempty"`
	// Parent is the session that started this one: the session a run of
	// claude runs inside the work of, for a session Outside, or the session
	// that had the panel open this one.
	Parent *SessionRef `json:"parent"`
}

// LiveChecklist is the checklist attached to a live session snapshot row.
type LiveChecklist struct {
	Items  []LiveStep `json:"items"`
	At     string     `json:"at,omitempty"`
	Edited string     `json:"edited,omitempty"`
	Note   string     `json:"note,omitempty"`
	Native bool       `json:"native,omitempty"`
}

// LiveStep is one step in LiveChecklist.
type LiveStep struct {
	Text   string `json:"text"`
	Status string `json:"status"`
	Since  string `json:"since,omitempty"`
}

// SessionAccount is the account owner on a live session snapshot row: either a
// plain account name or the collector's {profile, configDir, codexHome} object.
type SessionAccount struct {
	Profile   string `json:"profile,omitempty"`
	ConfigDir string `json:"configDir,omitempty"`
	CodexHome string `json:"codexHome,omitempty"`
}

func (a *SessionAccount) UnmarshalJSON(raw []byte) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var name string
	if err := json.Unmarshal(raw, &name); err == nil {
		a.Profile = name
		return nil
	}
	type alias SessionAccount
	var obj alias
	if err := json.Unmarshal(raw, &obj); err != nil {
		return err
	}
	*a = SessionAccount(obj)
	return nil
}

// SessionRef names a live session the way the snapshot names one session from
// another.
type SessionRef struct {
	Session string `json:"session"`
}

// OpenedBy is the name of the session that had the panel open this one, empty
// for a session a person opened. A run of claude inside the work of a session
// has a parent too, and is not opened by it: the panel did not start the run,
// and does not start it again.
func (s LiveSession) OpenedBy() string {
	if s.Outside || s.Parent == nil {
		return ""
	}
	return s.Parent.Session
}

// Worktrees maps the git worktrees the agent saw on disk to their main
// checkouts. A session run in a worktree belongs to the project of the main
// checkout, and the service cannot look at the disk to find it out. The walk
// of the projects stops at the first directory that looks like a project, so
// a worktree kept beside its repository under such a directory is not among
// its rows: the agent names the checkout of every live session as well, by
// the session's directory.
func (h *Reader) Worktrees() map[string]string {
	raw, err := h.Raw()
	if err != nil {
		return nil
	}
	var snapshot struct {
		Projects struct {
			Dirs []struct {
				Path       string `json:"path"`
				WorktreeOf string `json:"worktreeOf"`
			} `json:"dirs"`
		} `json:"projects"`
		Sessions []struct {
			CWD      string `json:"cwd"`
			Checkout string `json:"checkout"`
		} `json:"sessions"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return nil
	}
	out := map[string]string{}
	for _, d := range snapshot.Projects.Dirs {
		if d.WorktreeOf != "" {
			out[d.Path] = d.WorktreeOf
		}
	}
	for _, s := range snapshot.Sessions {
		if s.CWD != "" && s.Checkout != "" {
			out[path.Clean(s.CWD)] = s.Checkout
		}
	}
	return out
}

// LiveSession returns a live session by name together with whether it was found.
func (h *Reader) LiveSession(name string) (LiveSession, bool) {
	return h.liveSession(func(s LiveSession) bool { return s.MatchesName(name) })
}

func (h *Reader) SessionsNamed(name string) []LiveSession {
	return h.liveSessions(func(s LiveSession) bool { return s.MatchesName(name) })
}

// AllLiveSessions returns every live session in the latest snapshot, or nil
// when the snapshot is unavailable.
func (h *Reader) AllLiveSessions() []LiveSession {
	return h.liveSessions(func(LiveSession) bool { return true })
}

// MatchesName keeps the stable Codex or Gemini address usable after a panel rename.
func (s LiveSession) MatchesName(name string) bool {
	return s.Name == name || ((s.Agent == "codex" || s.Agent == "agy") && s.Title != "" && s.Title == name)
}

// LiveSessionOf returns the live session a conversation runs in. A session
// that asks the panel about itself knows its conversation, not the name the
// panel calls it by.
func (h *Reader) LiveSessionOf(conversation string) (LiveSession, bool) {
	if conversation == "" {
		return LiveSession{}, false
	}
	return h.liveSession(func(s LiveSession) bool { return s.SessionID == conversation })
}

func (h *Reader) liveSession(match func(LiveSession) bool) (LiveSession, bool) {
	found := h.liveSessions(match)
	if len(found) != 1 {
		return LiveSession{}, false
	}
	return found[0], true
}

func (h *Reader) liveSessions(match func(LiveSession) bool) []LiveSession {
	payload, err := h.JSON()
	if err != nil {
		return nil
	}
	var snapshot struct {
		Sessions []LiveSession `json:"sessions"`
	}
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return nil
	}
	var found []LiveSession
	for _, s := range snapshot.Sessions {
		if match(s) {
			found = append(found, s)
		}
	}
	return found
}

// AuthBuiltin, AuthToken and AuthMissing are the authorization states of a contour.
const (
	AuthBuiltin = "builtin"
	AuthToken   = "token"
	AuthMissing = "missing"

	// HooksSame and the states next to it describe the profile settings against the personal ones.
	HooksSame     = "same"
	HooksDiverged = "diverged"
	HooksUnknown  = "unknown"
)

// ContourState is a contour as the host agent sees it.
type ContourState struct {
	Name      string
	ConfigDir string
	Auth      string
	Hooks     string
	// Account is what the account starts a session with — model, effort,
	// permissionMode — as its settings say; nil where they were not read.
	Account map[string]string
	// Routed says the router's registry holds the account: a session started
	// in a directory under Prefix goes into it, whatever the map says; "*" is
	// the prefix of the rest.
	Routed bool
	Prefix string
	// CodexHome is the codex home named after the contour, where the
	// collector found its directory: New starts codex only in a contour that
	// has one.
	CodexHome string
	// AgyHome is the agy home named after the contour, where the collector
	// found its directory.
	AgyHome string
	// Moved says the host lists the contour's directory as the old place of
	// a home moved into the panel's root: a link to the home of an account
	// of a working contour, which a wrapper's registry may name still.
	Moved bool
}

// Agents are the agents the install chose for the host to serve, and whether
// the snapshot names them at all: one that names none — an install made before
// the choice — serves every agent.
func (h *Reader) Agents() ([]string, bool) {
	payload, err := h.JSON()
	if err != nil {
		return nil, false
	}
	var snapshot struct {
		Host struct {
			Agents *[]string `json:"agents"`
		} `json:"host"`
	}
	if json.Unmarshal(payload, &snapshot) != nil || snapshot.Host.Agents == nil {
		return nil, false
	}
	return *snapshot.Host.Agents, true
}

// Contours returns the host contours from the agent snapshot, in snapshot order.
func (h *Reader) Contours() []ContourState {
	payload, err := h.JSON()
	if err != nil {
		return nil
	}
	var snapshot struct {
		Profiles []struct {
			Name      string            `json:"name"`
			ConfigDir string            `json:"configDir"`
			Auth      string            `json:"auth"`
			Hooks     string            `json:"hooks"`
			Account   map[string]string `json:"account"`
			Routed    bool              `json:"routed"`
			Prefix    string            `json:"prefix"`
			CodexHome string            `json:"codexHome"`
			AgyHome   string            `json:"agyHome"`
			Moved     bool              `json:"moved"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return nil
	}
	out := make([]ContourState, 0, len(snapshot.Profiles))
	for _, c := range snapshot.Profiles {
		if c.Name == "" && c.ConfigDir == "" {
			continue
		}
		row := ContourState{Name: c.Name, ConfigDir: c.ConfigDir, Account: c.Account,
			Routed: c.Routed, Prefix: c.Prefix, CodexHome: c.CodexHome, AgyHome: c.AgyHome, Moved: c.Moved}
		switch c.Auth {
		case AuthBuiltin, AuthToken, AuthMissing:
			row.Auth = c.Auth
		}
		switch c.Hooks {
		case HooksSame, HooksDiverged, HooksUnknown:
			row.Hooks = c.Hooks
		}
		out = append(out, row)
	}
	return out
}

// CatalogOK and CatalogUnknown are the states of the model catalog of a
// contour: the menu claude gave its account at the handshake of a session on
// the stream, or none yet.
const (
	CatalogOK      = "ok"
	CatalogUnknown = "unknown"
)

// Model is a line of the menu of an account: what claude takes — an alias or
// a version — the model it stands for now, how claude names and describes
// it, and its context window where the collector knows it.
type Model struct {
	Value       string `json:"value,omitempty"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Window      int    `json:"window,omitempty"`
}

// Catalog is the model catalog of one contour.
type Catalog struct {
	State  string  `json:"state"`
	At     int64   `json:"at,omitempty"`
	Models []Model `json:"models,omitempty"`
}

// ModelTrait is what a model takes, as a session on the stream learned it.
type ModelTrait struct {
	Effort   bool     `json:"effort"`
	Efforts  []string `json:"efforts,omitempty"`
	AutoMode bool     `json:"autoMode"`
}

// ModelTraits returns what the models take, by resolved id; empty where no
// session on the stream has said it yet.
func (h *Reader) ModelTraits() map[string]ModelTrait {
	payload, err := h.JSON()
	if err != nil {
		return map[string]ModelTrait{}
	}
	var snapshot struct {
		Models struct {
			Traits map[string]ModelTrait `json:"traits"`
		} `json:"models"`
	}
	if json.Unmarshal(payload, &snapshot) != nil || snapshot.Models.Traits == nil {
		return map[string]ModelTrait{}
	}
	return snapshot.Models.Traits
}

// ModelCatalog returns the model catalog of the host, one for all contours.
func (h *Reader) ModelCatalog() Catalog {
	rows := h.contourCatalogs()
	for _, row := range rows {
		if row.State == CatalogOK && len(row.Models) > 0 {
			return row
		}
	}
	return Catalog{State: CatalogUnknown}
}

func (h *Reader) contourCatalogs() []Catalog {
	payload, err := h.JSON()
	if err != nil {
		return nil
	}
	var snapshot struct {
		Models struct {
			Contours []struct {
				Profile string  `json:"profile"`
				State   string  `json:"state"`
				At      int64   `json:"at"`
				Models  []Model `json:"models"`
			} `json:"contours"`
		} `json:"models"`
	}
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return nil
	}
	out := make([]Catalog, 0, len(snapshot.Models.Contours))
	for _, c := range snapshot.Models.Contours {
		if c.Profile == "" {
			continue
		}
		switch c.State {
		case CatalogOK, CatalogUnknown:
		default:
			continue
		}
		row := Catalog{State: c.State, At: c.At}
		for _, m := range c.Models {
			if m.ID != "" {
				row.Models = append(row.Models, m)
			}
		}
		out = append(out, row)
	}
	return out
}
