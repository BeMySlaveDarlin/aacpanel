package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"aacpanel/internal/contourrules"
	"aacpanel/internal/schema"
)

// ErrNotFound means what was asked for does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict means the entry contradicts an existing one.
var ErrConflict = errors.New("conflict with an existing entry")

// ErrNotEmpty means there are projects inside.
var ErrNotEmpty = errors.New("there are projects inside")

// ErrForbidden means the caller may not modify another contour's entry.
var ErrForbidden = errors.New("forbidden")

const (
	profileNameMax = 200
	profilePathMax = 4096
	launchMax      = 8 << 10
)

// Profile is a contour with its own configuration directory and projects.
type Profile struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	ConfigDir string `json:"configDir"`
	Prefix    string `json:"prefix"`
	ClaudeBin string `json:"claudeBin"`
	Auth      string `json:"auth"`

	Hooks     string          `json:"hooks,omitempty"`
	Sort      int             `json:"sort"`
	Launch    json.RawMessage `json:"launch"`
	CreatedAt int64           `json:"createdAt"`
	Groups    []ProfileGroup  `json:"groups"`

	// Account is what the account starts a session with where the map says
	// nothing, as the collector read it on the host; absent where it did not.
	Account map[string]string `json:"account,omitempty"`
	// Route is set where the router's registry on the host holds the account:
	// the directory a session starts in picks it there, so the account fields
	// of the map only mirror the registry.
	Route *ProfileRoute `json:"route,omitempty"`
	// CodexHome is the codex home of the contour as the collector found it on
	// the host; empty where none is named after the contour, and then codex
	// has no daemon to start a session of its projects in.
	CodexHome string `json:"codexHome,omitempty"`
	// Effective is what the contour's projects start with where they say
	// nothing themselves, parameter by parameter, with the layer of each.
	Effective []schema.Value `json:"effective"`
	// Accounts are the sign-ins of the contour's agents; the accounts of the
	// response beside the map are the host's, which no contour stands for.
	Accounts []Account `json:"accounts"`
	// Bindings is the account each agent's sessions start on, by agent.
	Bindings map[string]int `json:"bindings"`
	// Rules are the contour-scoped instructions delivered to new sessions.
	Rules []contourrules.Rule `json:"rules"`
}

// ProfileRoute is what the router's registry says of an account: the
// directory prefix it routes by, "*" for every directory no other one takes.
type ProfileRoute struct {
	Prefix string `json:"prefix"`
}

// ProfileGroup is a group of projects inside a profile.
type ProfileGroup struct {
	ID        int              `json:"id"`
	ProfileID int              `json:"profileId"`
	Name      string           `json:"name"`
	Sort      int              `json:"sort"`
	Launch    json.RawMessage  `json:"launch"`
	Effective []schema.Value   `json:"effective"`
	Projects  []ProfileProject `json:"projects"`
	Bindings  map[string]int   `json:"bindings"`
}

// ProfileProject is a project: the thing that can be opened.
type ProfileProject struct {
	ID            int             `json:"id"`
	GroupID       int             `json:"groupId"`
	Name          string          `json:"name"`
	Path          string          `json:"path"`
	PreviousPaths []string        `json:"previousPaths"`
	Session       string          `json:"session"`
	Base          string          `json:"base"`
	Sort          int             `json:"sort"`
	Launch        json.RawMessage `json:"launch"`
	// Effective is what the project starts with, parameter by parameter,
	// with the layer of each.
	Effective []schema.Value `json:"effective"`
	// Line is the command its next launch runs, word by word.
	Line     *schema.Line   `json:"line,omitempty"`
	Bindings map[string]int `json:"bindings"`
}

// ProfileEdit holds the profile's fields that can be set.
type ProfileEdit struct {
	Name      *string         `json:"name"`
	ConfigDir *string         `json:"configDir"`
	Prefix    *string         `json:"prefix"`
	ClaudeBin *string         `json:"claudeBin"`
	Sort      *int            `json:"sort"`
	Launch    json.RawMessage `json:"launch"`
	// LaunchSet and LaunchUnset change some keys of the launch and leave the
	// rest as stored.
	LaunchSet   map[string]any  `json:"launchSet"`
	LaunchUnset []string        `json:"launchUnset"`
	Bindings    map[string]*int `json:"bindings"`
}

// GroupEdit holds the group's fields.
type GroupEdit struct {
	Name        *string         `json:"name"`
	ProfileID   *int            `json:"profileId"`
	Sort        *int            `json:"sort"`
	MoveProfile bool            `json:"moveProfile"`
	MoveContour bool            `json:"moveContour"`
	Launch      json.RawMessage `json:"launch"`
	LaunchSet   map[string]any  `json:"launchSet"`
	LaunchUnset []string        `json:"launchUnset"`
	Bindings    map[string]*int `json:"bindings"`
}

// Agreed reports whether consent to moving the group was given.
func (e GroupEdit) Agreed() bool { return e.MoveProfile || e.MoveContour }

// ProjectEdit holds the project's fields.
type ProjectEdit struct {
	Name          *string         `json:"name"`
	Path          *string         `json:"path"`
	PreviousPaths *[]string       `json:"previousPaths"`
	Session       *string         `json:"session"`
	Base          *string         `json:"base"`
	GroupID       *int            `json:"groupId"`
	Sort          *int            `json:"sort"`
	MoveProfile   bool            `json:"moveProfile"`
	MoveContour   bool            `json:"moveContour"`
	Launch        json.RawMessage `json:"launch"`
	LaunchSet     map[string]any  `json:"launchSet"`
	LaunchUnset   []string        `json:"launchUnset"`
	Bindings      map[string]*int `json:"bindings"`
}

// Profiles returns the whole map: profiles, their groups and the projects inside.
func (s *Store) Profiles(ctx context.Context) (out []Profile, err error) {
	defer func() { err = Unavailable(err) }()

	pool, err := s.Pool()
	if err != nil {
		return nil, err
	}

	rows, err := pool.Query(ctx, `
		SELECT `+profileCols+`
		FROM profiles ORDER BY sort, id`)
	if err != nil {
		return nil, err
	}
	profiles, err := pgx.CollectRows(rows, scanProfile)
	if err != nil {
		return nil, err
	}

	at := make(map[int]int, len(profiles))
	for i := range profiles {
		at[profiles[i].ID] = i
	}

	rows, err = pool.Query(ctx, `
		SELECT id, profile_id, name, sort, launch FROM profile_groups ORDER BY profile_id, sort, id`)
	if err != nil {
		return nil, err
	}
	groups, err := pgx.CollectRows(rows, scanGroup)
	if err != nil {
		return nil, err
	}
	groupAt := make(map[int][2]int, len(groups))
	for _, g := range groups {
		i, ok := at[g.ProfileID]
		if !ok {
			continue
		}
		g.Projects = []ProfileProject{}
		profiles[i].Groups = append(profiles[i].Groups, g)
		groupAt[g.ID] = [2]int{i, len(profiles[i].Groups) - 1}
	}

	rows, err = pool.Query(ctx, `
		SELECT id, group_id, name, path, session_name, base_branch, sort, launch, previous_paths
		FROM profile_projects ORDER BY group_id, sort, id`)
	if err != nil {
		return nil, err
	}
	projects, err := pgx.CollectRows(rows, scanProject)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		pos, ok := groupAt[p.GroupID]
		if !ok {
			continue
		}
		g := &profiles[pos[0]].Groups[pos[1]]
		g.Projects = append(g.Projects, p)
	}

	if err := fillAccounts(ctx, pool, profiles); err != nil {
		return nil, err
	}
	if err := fillContourRules(ctx, pool, profiles); err != nil {
		return nil, err
	}
	if profiles == nil {
		profiles = []Profile{}
	}
	return profiles, nil
}

const profileCols = `id, name, config_dir, prefix, claude_bin, sort, launch, created_at`

func scanProfile(r pgx.CollectableRow) (Profile, error) {
	var p Profile
	var created time.Time
	if err := r.Scan(&p.ID, &p.Name, &p.ConfigDir, &p.Prefix, &p.ClaudeBin, &p.Sort, &p.Launch, &created); err != nil {
		return p, err
	}
	p.CreatedAt = created.Unix()
	p.Groups = []ProfileGroup{}
	p.Rules = []contourrules.Rule{}
	return p, nil
}

func scanGroup(r pgx.CollectableRow) (ProfileGroup, error) {
	var g ProfileGroup
	err := r.Scan(&g.ID, &g.ProfileID, &g.Name, &g.Sort, &g.Launch)
	return g, err
}

func scanProject(r pgx.CollectableRow) (ProfileProject, error) {
	var p ProfileProject
	err := r.Scan(&p.ID, &p.GroupID, &p.Name, &p.Path, &p.Session, &p.Base, &p.Sort, &p.Launch, &p.PreviousPaths)
	return p, err
}

type rowOnly struct{ row pgx.Row }

func (r rowOnly) Scan(dest ...any) error { return r.row.Scan(dest...) }
func (r rowOnly) Err() error             { return nil }
func (r rowOnly) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}
func (r rowOnly) RawValues() [][]byte { return nil }
func (r rowOnly) Values() ([]any, error) {
	return nil, errors.New("the values of a single row cannot be read")
}
func (r rowOnly) Conn() *pgx.Conn { return nil }

// FillEffective puts on every contour, group and project of the map what it
// starts with, laid the way a launch lays it. A launch that does not parse
// leaves its entry without values rather than the whole map unreadable.
func FillEffective(list []Profile) {
	for i := range list {
		contour, err := launchObject(list[i].Launch, "the profile")
		if err != nil {
			continue
		}
		account := accountOf(list[i])
		list[i].Effective = schema.Effective(account, contour, nil, nil)
		for g := range list[i].Groups {
			group, err := launchObject(list[i].Groups[g].Launch, "the group")
			if err != nil {
				continue
			}
			list[i].Groups[g].Effective = schema.Effective(account, contour, group, nil)
			for p := range list[i].Groups[g].Projects {
				project := &list[i].Groups[g].Projects[p]
				if own, err := launchObject(project.Launch, "the project"); err == nil {
					project.Effective = schema.Effective(account, contour, group, own)
				}
			}
		}
	}
}

// EffectiveOf returns the effective values of a contour's launch parameters
// with a group's and a project's laid over them — the given ones rather than
// the stored, so a draft of any level can be answered; nil where one does not
// parse.
func EffectiveOf(contour Profile, launch, group, project json.RawMessage) []schema.Value {
	base, err := launchObject(launch, "the profile")
	if err != nil {
		return nil
	}
	mid, err := launchObject(group, "the group")
	if err != nil {
		return nil
	}
	own, err := launchObject(project, "the project")
	if err != nil {
		return nil
	}
	return schema.Effective(accountOf(contour), base, mid, own)
}

func accountOf(p Profile) map[string]any {
	var account map[string]any
	for k, v := range p.Account {
		if account == nil {
			account = map[string]any{}
		}
		account[k] = v
	}
	return account
}
