package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/chat"
	"aacpanel/internal/contourhome"
	"aacpanel/internal/contours"
	"aacpanel/internal/schema"
	"aacpanel/internal/store"
)

type projectNode struct {
	ID            int      `json:"id"`
	Name          string   `json:"name"`
	Comment       string   `json:"comment"`
	Path          string   `json:"path"`
	PreviousPaths []string `json:"previousPaths"`
	Session       string   `json:"session"`
	// Line is the command the project's next launch runs.
	Line *schema.Line `json:"line,omitempty"`
	// Own is what the project sets otherwise than its contour would: the
	// row of a project shows these and nothing it merely inherits.
	Own []schema.Value `json:"own,omitempty"`
	// Agent is what New of the project starts, claude, codex or agy, said in
	// full: the sheet of New offers it first and the others beside it.
	Agent string `json:"agent"`
	// CodexOff says why codex cannot start in the project though its contour
	// has a codex home: see codexOff. The sheet of New offers codex switched
	// off with it.
	CodexOff string `json:"codexOff,omitempty"`
	// ClaudeOff says why claude cannot start in the project: its contour has no
	// configuration directory of its own and no claude account is bound to the
	// project, as homeless would refuse it. The sheet of New offers claude
	// switched off with it, as it does codex with CodexOff.
	ClaudeOff string `json:"claudeOff,omitempty"`
	// AgyOff says why agy cannot start in the project: its contour is a working
	// contour and no agy account is bound to the project, as homeless would
	// refuse it.
	AgyOff string `json:"agyOff,omitempty"`
	// Bound is the id of the account each agent of the project starts on by
	// the binding — the project's own, else its group's, else its contour's —
	// as startOn finds it. The sheet of New offers the accounts of the agent
	// of its contour with this one taken and marked.
	Bound map[string]int `json:"bound,omitempty"`
}

type groupNode struct {
	Name     string        `json:"name"`
	Projects []projectNode `json:"projects"`
}

// profileNode is a contour of the map. Default marks the one kept in the
// default config directory of the owner: the personal contour, which the
// screens take for whatever no other contour holds, wherever the map puts it.
//
// CodexHome is the codex home of the contour where the host has one: without
// it codex has no daemon for the contour's projects, and the sheet of New
// offers it switched off rather than let the press be refused.
//
// Accounts are the accounts of a working contour, in the order of the map:
// the screens draw the limits of each from its row in limits.accounts, found
// by the id, and name the account of a session by its accountId.
type profileNode struct {
	ID        int           `json:"id"`
	Profile   string        `json:"profile"`
	Default   bool          `json:"default,omitempty"`
	CodexHome string        `json:"codexHome,omitempty"`
	Groups    []groupNode   `json:"groups"`
	Accounts  []accountNode `json:"accounts,omitempty"`
}

type accountNode struct {
	ID    int    `json:"id"`
	Agent string `json:"agent"`
	Name  string `json:"name"`
	Sort  int    `json:"sort"`
	// Auth says what a claude account runs on: a session of an account on
	// its token has no bridge to claude.ai, whatever its contour runs on.
	Auth string `json:"auth,omitempty"`
}

func (s *Server) hostSnapshot(ctx context.Context) ([]byte, error) {
	payload, err := s.host.JSON()
	if err != nil {
		return nil, err
	}
	payload, err = spliceField(payload, "hostName", s.hostName)
	if err != nil {
		return nil, err
	}
	if cert, err := s.lanCertificate(); err != nil {
		return nil, err
	} else if cert != nil {
		if payload, err = spliceField(payload, "lanCertificate", cert); err != nil {
			return nil, err
		}
	}
	if s.insecureSeen.Load() {
		if payload, err = spliceField(payload, "cookieInsecure", true); err != nil {
			return nil, err
		}
	}
	if snap := s.shutdownSnapshot(); snap != nil {
		if payload, err = spliceField(payload, "shutdown", snap); err != nil {
			return nil, err
		}
	}
	if payload, err = spliceField(payload, "panel", s.panelRelease()); err != nil {
		return nil, err
	}
	var list []store.Profile
	if s.db != nil {
		got, err := s.db.Profiles(ctx)
		if err != nil {
			log.Printf("profile map: %v", err)
		}
		list = got
	}
	payload, err = s.sessionsPaused(ctx, payload)
	if err != nil {
		return nil, err
	}
	payload = limitsByContour(payload, list)
	payload = sessionsByContour(payload, list)
	payload = sessionsGuarded(payload, list)
	payload = s.heavySnapshot(ctx, payload)
	payload = s.sessionsRestarting(ctx, payload, list)
	payload = s.sessionsCalled(ctx, payload)
	payload = s.sessionsSeen(ctx, payload)
	payload = s.sessionsWaiting(ctx, payload)
	payload = s.sessionsAtParent(ctx, payload, time.Now())
	payload = s.sessionsPeers(payload)
	if len(list) == 0 {
		return payload, nil
	}
	payload = sessionsByProject(payload, list, s.worktrees(), s.db.ProjectRoots())
	// The account is a layer too: a project that repeats what its account
	// says is not setting anything of its own.
	s.fillMap(list)
	tree := profileMapFor(list, s.home, s.defaultAgent())
	if len(tree) == 0 {
		return payload, nil
	}
	spliced, err := spliceField(payload, "profileMap", tree)
	if err != nil {
		log.Printf("profile map: %v", err)
		return payload, nil
	}
	return spliced, nil
}

// sessionsCalled puts the time of the call on every session whose
// conversation called the person and was not opened since: the lists mark it
// until it is.
func (s *Server) sessionsCalled(ctx context.Context, payload []byte) []byte {
	if s.db == nil {
		return payload
	}
	unseen, err := s.db.UnseenCalls(ctx)
	if err != nil {
		log.Printf("the calls of the sessions: %v", err)
		return payload
	}
	if len(unseen) == 0 {
		return payload
	}
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return payload
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(snapshot["sessions"], &rows); err != nil {
		return payload
	}
	marked := false
	for _, row := range rows {
		at, ok := unseen[textField(row, "sessionId")]
		if !ok {
			continue
		}
		raw, err := json.Marshal(at.UTC().Format(time.RFC3339))
		if err != nil {
			return payload
		}
		row["called"] = raw
		marked = true
	}
	if !marked {
		return payload
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return payload
	}
	snapshot["sessions"] = raw
	out, err := json.Marshal(snapshot)
	if err != nil {
		return payload
	}
	return out
}

// sessionsSeen puts on every session when the person last had its
// conversation on screen, on any device: a turn that ended after it is not
// seen yet. A conversation never on screen says so with an empty mark; the
// mark is left off only when the store cannot say, so a screen tells "never
// seen" from "not known".
func (s *Server) sessionsSeen(ctx context.Context, payload []byte) []byte {
	if s.db == nil {
		return payload
	}
	var snapshot map[string]json.RawMessage
	var rows []map[string]json.RawMessage
	if json.Unmarshal(payload, &snapshot) != nil || json.Unmarshal(snapshot["sessions"], &rows) != nil {
		return payload
	}
	ids := []string{}
	for _, row := range rows {
		if id := textField(row, "sessionId"); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return payload
	}
	seen, err := s.db.SessionSeen().Of(ctx, ids)
	if err != nil {
		log.Printf("the conversations seen: %v", err)
		return payload
	}
	for _, row := range rows {
		mark := ""
		if at, ok := seen[textField(row, "sessionId")]; ok {
			mark = at.UTC().Format(time.RFC3339Nano)
		}
		row["seenAt"], _ = json.Marshal(mark)
	}
	snapshot["sessions"], _ = json.Marshal(rows)
	out, err := json.Marshal(snapshot)
	if err != nil {
		return payload
	}
	return out
}

func spliceField(payload []byte, key string, value any) ([]byte, error) {
	var out map[string]json.RawMessage
	if err := json.Unmarshal(payload, &out); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	out[key] = raw
	return json.Marshal(out)
}

func profileMap(list []store.Profile, home string) []profileNode {
	return profileMapFor(list, home, schema.AgentClaude)
}

func profileMapFor(list []store.Profile, home, fallbackAgent string) []profileNode {
	order := make([]store.Profile, len(list))
	copy(order, list)
	sort.SliceStable(order, func(i, j int) bool {
		return order[i].Prefix == "" && order[j].Prefix != ""
	})

	hasDefaultConfig := false
	for _, profile := range order {
		if contours.IsDefaultConfig(profile.ConfigDir, home) {
			hasDefaultConfig = true
			break
		}
	}

	out := make([]profileNode, 0, len(order))
	for _, profile := range order {
		groups := make([]groupNode, 0, len(profile.Groups))
		for _, group := range profile.Groups {
			projects := make([]projectNode, 0, len(group.Projects))
			baseEff := group.Effective
			if len(baseEff) == 0 {
				baseEff = profile.Effective
			}
			for _, p := range group.Projects {
				projects = append(projects, projectNode{
					ID:            p.ID,
					Name:          p.Name,
					Path:          p.Path,
					PreviousPaths: p.PreviousPaths,
					Session:       sessionNameOf(p),
					Line:          p.Line,
					Own:           ownValues(baseEff, p.Effective),
					Agent:         agentOf(p.Effective, fallbackAgent),
					CodexOff:      codexOff(profile, group, p),
					ClaudeOff:     claudeOff(profile, group, p),
					AgyOff:        agyOff(profile, group, p),
					Bound:         boundOf(profile, group, p),
				})
			}
			if len(projects) == 0 {
				continue
			}
			groups = append(groups, groupNode{Name: group.Name, Projects: projects})
		}
		if len(groups) == 0 {
			continue
		}
		var accounts []accountNode
		for _, a := range profile.Accounts {
			accounts = append(accounts, accountNode{ID: a.ID, Agent: a.Agent, Name: a.Name, Sort: a.Sort, Auth: a.Auth})
		}
		out = append(out, profileNode{ID: profile.ID, Profile: profile.Name,
			Default: contours.IsDefaultConfig(profile.ConfigDir, home) ||
				(!hasDefaultConfig && cleanDir(profile.ConfigDir) == "" && profile.Name == contours.Personal),
			CodexHome: profile.CodexHome, Groups: groups,
			Accounts: accounts})
	}
	return out
}

// boundOf is the account each agent of a project starts on by the bindings
// of the map, nil where none is bound to any of them.
func boundOf(profile store.Profile, group store.ProfileGroup, p store.ProfileProject) map[string]int {
	var out map[string]int
	for _, agent := range []string{schema.AgentClaude, schema.AgentCodex, schema.AgentAgy} {
		for _, bound := range []map[string]int{p.Bindings, group.Bindings, profile.Bindings} {
			if id := bound[agent]; id != 0 {
				if out == nil {
					out = map[string]int{}
				}
				out[agent] = id
				break
			}
		}
	}
	return out
}

// agyOff says why an agy start of the project would be refused: the contour is
// a working contour and no agy account of it is bound to the project, by
// itself, its group or its contour — the reason homeless gives. Empty for the
// personal contour or where an agy account is bound.
func agyOff(profile store.Profile, group store.ProfileGroup, p store.ProfileProject) string {
	if profile.Name == contours.Personal || boundOf(profile, group, p)[schema.AgentAgy] != 0 {
		return ""
	}
	return fmt.Sprintf("contour %s has no %s account bound to the project — add one to the contour and bind it",
		profile.Name, schema.AgentAgy)
}

// claudeOff says why a claude start of the project would be refused: the
// contour has no directory of its own and no claude account is bound to the
// project, by itself, its group or its contour — the reason homeless gives.
// Empty where claude starts.
func claudeOff(profile store.Profile, group store.ProfileGroup, p store.ProfileProject) string {
	if cleanDir(profile.ConfigDir) != "" || boundOf(profile, group, p)[schema.AgentClaude] != 0 {
		return ""
	}
	return fmt.Sprintf("contour %s has no configuration directory of its own, and no claude account of it is "+
		"bound to the project — bind one", profile.Name)
}

// codexOff says why a codex start of the project would be refused though its
// contour has a codex home: the home the collector gives the contour is the
// one of its first account of codex — the host lists none that pairs with it —
// and no account of codex is bound to the project, by itself, its group or
// its contour. The start would go on the contour's directory or name, where
// the executor finds no home. Empty where codex starts, or where the contour
// has no codex home at all, which the sheet says on its own.
func codexOff(profile store.Profile, group store.ProfileGroup, p store.ProfileProject) string {
	if _, agent, _, ok := contourhome.Parse(profile.CodexHome); !ok || agent != schema.AgentCodex {
		return ""
	}
	for _, bound := range []map[string]int{p.Bindings, group.Bindings, profile.Bindings} {
		if bound[schema.AgentCodex] != 0 {
			return ""
		}
	}
	return fmt.Sprintf("no codex account of contour %s is bound to the project, and the host lists no codex home for "+
		"the contour — bind one", profile.Name)
}

// agentOf is the agent the effective values of a project start: claude, codex
// or agy where they say so, and fallback (claude if empty) for anything else.
func agentOf(values []schema.Value, fallback string) string {
	for _, v := range values {
		if v.Key == "agent" {
			if v.Value == schema.AgentClaude || v.Value == schema.AgentCodex || v.Value == schema.AgentAgy {
				return v.Value.(string)
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return schema.AgentClaude
}

func sessionNameOf(p store.ProfileProject) string {
	if name := strings.TrimSpace(p.Session); name != "" {
		return name
	}
	return path.Base(strings.TrimRight(p.Path, "/"))
}

type mapProject struct {
	profile store.Profile
	group   string
	project store.ProfileProject
	// at is where the conversation runs when that is not the project's own
	// directory: a worktree of it or a directory inside it. The conversation is
	// resumed there — its transcript is kept by that directory — with the
	// launch parameters of the project.
	at string
	// previous is the former root that matched the conversation's directory.
	previous string
}

func (m mapProject) groupLaunch() json.RawMessage {
	for _, g := range m.profile.Groups {
		if g.ID == m.project.GroupID || (m.project.GroupID == 0 && g.Name == m.group) {
			return g.Launch
		}
	}
	return nil
}

func (m mapProject) boundAgent(agent string) int {
	for _, g := range m.profile.Groups {
		if g.ID == m.project.GroupID || (m.project.GroupID == 0 && g.Name == m.group) {
			return boundOf(m.profile, g, m.project)[agent]
		}
	}
	return boundOf(m.profile, store.ProfileGroup{}, m.project)[agent]
}

// launchProject finds the project of the map a session is opened or resumed
// as — by the id the screen names, by the directory the conversation ran in
// or by the session's name — and what the executor is handed to start it. A
// project not found is no project and no refusal: the executor looks for one
// on the host.
func (s *Server) launchProject(ctx context.Context, params map[string]any, cwd, target string) (*action.Project, mapProject, error) {
	id, err := projectFromParams(params)
	if err != nil {
		return nil, mapProject{}, err
	}
	if s.db == nil {
		if id > 0 {
			return nil, mapProject{}, fmt.Errorf("the project from the map cannot be found: the database is not configured")
		}
		return nil, mapProject{}, nil
	}
	list, err := s.db.Profiles(ctx)
	if err != nil {
		if id > 0 {
			return nil, mapProject{}, fmt.Errorf("the project from the map cannot be found: %w", err)
		}
		log.Printf("the project to launch in: the map is unavailable, the executor will look for it: %v", err)
		return nil, mapProject{}, nil
	}

	worktreeOf := s.worktrees()
	if id == 0 {
		worktreeOf = s.worktreesFor(ctx, list, cwd, worktreeOf)
	}
	found, err := locateProject(list, id, cwd, target, worktreeOf, s.db.ProjectRoots())
	if err != nil {
		return nil, mapProject{}, err
	}
	if found == nil {
		return nil, mapProject{}, nil
	}
	want, err := s.launchOf(ctx, *found)
	if err != nil {
		return nil, mapProject{}, err
	}
	return want, *found, nil
}

// projectIn finds the project of the map a directory belongs to — the
// project's own, one inside it or a worktree of it — for a session opened
// there, and what the executor is handed to start it. The directory alone
// decides: a directory no project holds is refused rather than looked up by
// the session's name, since the panel would know neither the account to open
// it in nor its launch parameters.
func (s *Server) projectIn(ctx context.Context, dir string) (*action.Project, mapProject, error) {
	if s.db == nil {
		return nil, mapProject{}, fmt.Errorf("a session is opened in a directory only as a project of the map, " +
			"and the database with the map is not configured")
	}
	clean, err := store.CheckProjectPath(dir, s.db.ProjectRoots())
	if err != nil {
		return nil, mapProject{}, fmt.Errorf("a session cannot be opened there: %w", err)
	}
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return nil, mapProject{}, fmt.Errorf("the project of %s cannot be found: %w", clean, err)
	}
	found, ok := projectAt(list, clean, s.worktreesFor(ctx, list, clean, s.worktrees()), s.db.ProjectRoots())
	if !ok {
		return nil, mapProject{}, fmt.Errorf("no project of the map holds %s: the panel knows neither the account "+
			"to open a session there in nor its launch parameters — add the directory to the map first", clean)
	}
	want, err := s.launchOf(ctx, found)
	if err != nil {
		return nil, mapProject{}, err
	}
	return want, found, nil
}

// resumeProject finds the project of the map a conversation is resumed as, by
// the directory it ran in, and checks the directory a session names for the
// resume against it: the conversation goes on where it ran, and a directory of
// another project would name a project it is not of.
func (s *Server) resumeProject(ctx context.Context, params map[string]any, cwd, target, dir string) (*action.Project, mapProject, error) {
	want, found, err := s.launchProject(ctx, params, cwd, target)
	if err != nil || dir == "" {
		return want, found, err
	}
	namedWant, named, err := s.projectIn(ctx, dir)
	if err != nil {
		return nil, mapProject{}, err
	}
	if cwd == "" {
		return namedWant, named, nil
	}
	if want == nil || named.project.ID != found.project.ID {
		return nil, mapProject{}, fmt.Errorf("the conversation ran in %s, outside project %q of %s: it goes on only in "+
			"the project it ran in", cwd, named.project.Name, dir)
	}
	return want, found, nil
}

// recordedProject is the project a live or sleeping conversation was recorded
// in, when the directory it ran in is on the map no more: a worktree removed
// while the session slept. The conversation goes on where it ran if the host
// still has that directory, and in the project's own if not. A project gone
// from the map leaves the resume without one, as before.
func (s *Server) recordedProject(ctx context.Context, id int, cwd string) (*action.Project, mapProject, *action.ResumeDirectory, error) {
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return nil, mapProject{}, nil, fmt.Errorf("the project of the conversation cannot be found: %w", err)
	}
	found, ok := projectByID(list, id)
	if !ok {
		return nil, mapProject{}, nil, nil
	}
	want, err := s.launchOf(ctx, found)
	if err != nil {
		return nil, mapProject{}, nil, err
	}
	var at *action.ResumeDirectory
	if strings.TrimSpace(cwd) != "" {
		at = &action.ResumeDirectory{Path: cwd, Root: found.project.Path}
	}
	return want, found, at, nil
}

// launchOf is what the executor is handed to start a session of a project
// found on the map: where it runs, under the project's session name, with the
// launch parameters of its account and its own, on the home startOn picks.
func (s *Server) launchOf(ctx context.Context, found mapProject) (*action.Project, error) {
	at := found.project.Path
	if found.at != "" {
		at = found.at
	}
	if relocated := found.resumeDirectory(); relocated != nil {
		at = relocated.Path
	}
	dir, err := store.CheckProjectPath(at, s.db.ProjectRoots())
	if err != nil {
		return nil, fmt.Errorf("project %q cannot be opened: %w", found.project.Name, err)
	}
	launch, err := store.EffectiveLaunch(found.profile.Launch, found.groupLaunch(), found.project.Launch)
	if err != nil {
		return nil, fmt.Errorf("project %q cannot be opened: %w", found.project.Name, err)
	}
	agent := action.LaunchAgentOr(launch, s.defaultAgent())
	if action.LaunchAgent(launch) != agent {
		if launch, err = withAgent(launch, agent); err != nil {
			return nil, fmt.Errorf("project %q cannot be opened: %w", found.project.Name, err)
		}
	}
	want := &action.Project{
		Path:      dir,
		Session:   sessionNameOf(found.project),
		Launch:    launch,
		ClaudeBin: found.profile.ClaudeBin,
	}
	if err := s.startOn(ctx, want, found, agent); err != nil {
		return nil, err
	}
	return want, nil
}

// startOn picks the home a session of a project of the map starts on, every
// start the panel makes of one coming here: the account of a working contour
// the map binds the agent to in the project, named and never a path — the
// executor builds the path of its home, claude's config directory or codex's
// home with its daemon — and else the config directory of the project's
// contour, by which the executor finds the codex home the host lists for it.
// A contour with no directory of its own is named instead: codex starts on
// the home the host lists under its name, the one the installer gives a
// codex home on the map. A conversation put to sleep wakes where it ran
// instead, by wokenOn.
func (s *Server) startOn(ctx context.Context, want *action.Project, found mapProject, agent string) error {
	want.Account, want.ConfigDir, want.Contour = nil, found.profile.ConfigDir, ""
	a, ok, err := s.db.AccountFor(ctx, found.project.ID, agent)
	if err != nil {
		return fmt.Errorf("project %q cannot be opened: its account is not known: %w", found.project.Name, err)
	}
	if ok {
		want.Account, want.ConfigDir = startRef(found.profile.Name, a), ""
		return nil
	}
	if agent == schema.AgentAgy {
		// An agy session never inherits Claude's configDir; only the personal
		// contour resolves by contour name, while homeless refuses working
		// contours that lack a bound agy account.
		want.ConfigDir, want.Contour = "", found.profile.Name
		return nil
	}
	if cleanDir(found.profile.ConfigDir) == "" {
		want.Contour = found.profile.Name
	}
	return nil
}

// startRef names to the executor the account of contour a session starts on,
// with what it runs on: its token, which the host must keep for the start to
// go on, and nothing for the sign-in of its home.
func startRef(contour string, a store.Account) *action.AccountRef {
	ref := &action.AccountRef{Contour: contour, Agent: a.Agent, Name: a.Name}
	if a.Auth == store.AuthToken {
		ref.Auth = action.AuthToken
	}
	return ref
}

// homeless refuses the start of a claude session of a project whose contour
// has no directory of its own and whose claude is bound to none of its
// accounts: startOn picks no home for it, and claude handed neither an
// account nor a directory would read ~/.claude, writing its history into the
// personal account. codex starts there on the home the host lists under the
// contour's name, which startOn names: the executor finds it or says the host
// lists none. It is asked once the home is final: after the agent of a New, or
// claude's for a resume, is laid over the project's. A start that goes on a
// home picked elsewhere is not asked — a wake on the home it ran on, a codex
// thread restarted in the daemon that holds it, a background session adopted
// on the home it runs on — nor is a look at a project's launch.
func homeless(want *action.Project, found mapProject) error {
	if want == nil || want.Account != nil {
		return nil
	}
	agent := action.LaunchAgent(want.Launch)
	if agent == schema.AgentAgy {
		if found.profile.Name == contours.Personal {
			return nil
		}
		return fmt.Errorf("project %q cannot be opened: contour %s has no %s account bound to the project — "+
			"add one to the contour and bind it", found.project.Name, found.profile.Name, agent)
	}
	if want.ConfigDir != "" || cleanDir(found.profile.ConfigDir) != "" {
		return nil
	}
	if agent == schema.AgentCodex && want.Contour != "" {
		return nil
	}
	return fmt.Errorf("project %q cannot be opened: contour %s has no configuration directory of its own, and no "+
		"%s account of it is bound to the project — add one to the contour and bind it", found.project.Name,
		found.profile.Name, agent)
}

// serves refuses a start of an agent the host does not serve, as its snapshot
// names the agents the install chose, before the executor is asked: it would
// refuse the start itself. A snapshot that names none serves every agent.
func (s *Server) serves(agent string) error {
	if s.host == nil {
		return nil
	}
	if agents, named := s.host.Agents(); named && !slices.Contains(agents, agent) {
		return fmt.Errorf("%s is not among the agents this host serves — %s leaves it out — so the panel starts no "+
			"session of it; ./install.sh serves it again once it is chosen there", agent, contours.AgentsEnv)
	}
	return nil
}

// defaultAgent is the agent started when neither the map nor the request names
// one: the first served agent in AACP_AGENTS order, or claude when the
// snapshot names none.
func (s *Server) defaultAgent() string {
	if s.host != nil {
		if agents, named := s.host.Agents(); named {
			for _, a := range agents {
				if a == schema.AgentClaude || a == schema.AgentCodex || a == schema.AgentAgy {
					return a
				}
			}
		}
	}
	return schema.AgentClaude
}

// startOf is the agent a session.open or a resume of a conversation starts:
// the one the call asks for, else the one the project's launch says, else the
// host's defaultAgent.
func (s *Server) startOf(agent string, want *action.Project) string {
	if agent != "" {
		return agent
	}
	fallback := s.defaultAgent()
	if want != nil {
		return action.LaunchAgentOr(want.Launch, fallback)
	}
	return fallback
}

// wokenOn puts a conversation the panel put to sleep back on the home it ran
// on: the account of a working contour whose home that is, by its names, and
// else the config directory it ran with. One that ran on the contour's own
// directory wakes on the account startOn bound its claude to, if any: the
// panel binds none while the host keeps that directory as its own, so a bound
// one says the home moved into the panel's root, and what stayed in its old
// place is a link to the home of an account. Started on the link, the session
// would run outside the binding, on whatever sign-in a wrapper picks there. A
// personal agy session keeps its contour name and leaves ConfigDir empty so
// the executor resolves ~/.gemini.
func wokenOn(want *action.Project, ranOn string, profile store.Profile) {
	if contour, agent, name, ok := contourhome.Parse(ranOn); ok && (agent == schema.AgentClaude || agent == schema.AgentAgy) {
		want.Account, want.ConfigDir, want.Contour = &action.AccountRef{Contour: contour, Agent: agent, Name: name}, "", ""
		return
	}
	if action.LaunchAgent(want.Launch) == schema.AgentAgy {
		if want.Contour == contours.Personal || want.Account == nil {
			want.Account, want.ConfigDir = nil, ""
		}
		return
	}
	if want.Account != nil && cleanDir(ranOn) != "" && cleanDir(ranOn) == cleanDir(profile.ConfigDir) {
		want.ConfigDir = ""
		return
	}
	want.Account, want.ConfigDir = nil, ranOn
}

// keptOnFor is keptOn generalized across agents: an agy session stores its own
// agy home rather than falling back to Claude's profile.ConfigDir.
func keptOnFor(agent, ranOn string, profile store.Profile) string {
	if agent == schema.AgentAgy {
		return cleanDir(ranOn)
	}
	return keptOn(ranOn, profile)
}

// keptOn is the config directory the panel keeps a live or sleeping session
// of a contour of the map under: the home of the contour's account it runs
// on — its conversation goes on there — and else the contour's own. A contour
// with no directory of its own keeps the session on the one it ran with,
// where its transcript lies: an empty one a wake would read as the personal
// home.
func keptOn(ranOn string, profile store.Profile) string {
	if contour, agent, _, ok := contourhome.Parse(ranOn); ok && agent == schema.AgentClaude && contour == profile.Name {
		return filepath.Clean(ranOn)
	}
	if cleanDir(profile.ConfigDir) == "" {
		return cleanDir(ranOn)
	}
	return profile.ConfigDir
}

// ofContour tells whether a session that ran with a config directory is of a
// contour of the map: on the contour's own directory, or on the home of one
// of its accounts, claude's or codex's.
func ofContour(profile store.Profile, ranOn string) bool {
	dir := cleanDir(ranOn)
	if dir == "" {
		return false
	}
	if cleanDir(profile.ConfigDir) == dir {
		return true
	}
	contour, _, _, ok := contourhome.Parse(dir)
	return ok && contour == profile.Name
}

// restartsClaude refuses a restart of a claude session of a project whose
// agent is codex or agy: a restart starts the session again as the project
// says, and another agent does not take the place of a claude conversation. A
// conversation resumed from the archive is not asked: it is claude's whatever
// the project says now.
func restartsClaude(project string, launch json.RawMessage) error {
	switch action.LaunchAgent(launch) {
	case schema.AgentCodex:
		return fmt.Errorf("the agent of project %q is codex, and a codex thread does not take the place of a claude "+
			"conversation — close this session and start codex with New, or set the project's agent to Claude Code", project)
	case schema.AgentAgy:
		return fmt.Errorf("the agent of project %q is agy, and a Gemini session does not take the place of a claude "+
			"conversation — close this session and start Gemini with New, or set the project's agent to Claude Code", project)
	default:
		return nil
	}
}

func (s *Server) worktrees() map[string]string {
	if s.host == nil {
		return nil
	}
	return s.host.Worktrees()
}

// worktreesFor adds to the worktrees the snapshot knows the one dir lies in,
// when the snapshot places dir in no project: the collector is asked then and
// there, by the main checkout git names first among the worktrees. The walk
// of the roots runs once a minute and stops at a directory that looks like a
// project, so a worktree a session has just made, or one kept in a folder of
// worktrees under such a directory, is not in the snapshot until a session
// works in it. A collector that does not answer leaves the snapshot as it is.
func (s *Server) worktreesFor(ctx context.Context, list []store.Profile, dir string, worktreeOf map[string]string) map[string]string {
	dir = strings.TrimSpace(dir)
	if dir == "" || s.chat == nil {
		return worktreeOf
	}
	if _, ok := projectAt(list, dir, worktreeOf, s.db.ProjectRoots()); ok {
		return worktreeOf
	}
	out, err := s.chat.Repo(ctx, chat.RepoReq{Op: "refs", Cwd: dir})
	if err != nil {
		log.Printf("the worktree of %s: the collector did not answer: %v", dir, err)
		return worktreeOf
	}
	if out.NoRepo || len(out.Worktrees) == 0 || out.Worktrees[0].Path == "" {
		return worktreeOf
	}
	if worktreeOf == nil {
		worktreeOf = map[string]string{}
	}
	worktreeOf[path.Clean(dir)] = out.Worktrees[0].Path
	return worktreeOf
}

// projectOwning finds the project a directory outside the map belongs to:
// the nearest directory above it that is a project, or the main checkout of
// the git worktree it is in. Worktrees kept inside a project and directories
// inside a project are found the first way, worktrees kept beside the
// repository the second. The climb stops below a root: a project that is a
// root itself — the home directory — holds the machine's own session, not the
// projects under it, and taking it for their owner would start them in its
// contour.
func projectOwning(list []store.Profile, dir string, worktreeOf map[string]string, roots []string, previous bool) (mapProject, bool) {
	for d := dir; belowRoot(d, roots) || previous && path.IsAbs(d) && d != "/"; d = path.Dir(d) {
		if found, ok := projectByDirectory(list, d, previous); ok {
			return found, true
		}
		if main := worktreeOf[d]; main != "" && main != dir {
			if found, ok := projectOwning(list, main, nil, roots, previous); ok {
				return found, true
			}
		}
	}
	return mapProject{}, false
}

func belowRoot(dir string, roots []string) bool {
	for _, root := range roots {
		root = strings.TrimRight(root, "/")
		if root != "" && strings.HasPrefix(dir, root+"/") {
			return true
		}
	}
	return false
}

func locateProject(list []store.Profile, id int, cwd, target string, worktreeOf map[string]string, roots []string) (*mapProject, error) {
	if id > 0 {
		found, ok := projectByID(list, id)
		if !ok {
			return nil, fmt.Errorf("there is no project with id %d in the map — refresh the page", id)
		}
		return &found, nil
	}
	if found, ok := projectAt(list, cwd, worktreeOf, roots); ok {
		return &found, nil
	}
	if name := strings.TrimSpace(target); name != "" {
		switch hits := projectsBySession(list, name); len(hits) {
		case 0:
		case 1:
			return &hits[0], nil
		default:
			where := make([]string, 0, len(hits))
			for _, hit := range hits {
				where = append(where, hit.profile.Name+" · "+hit.project.Path)
			}
			return nil, fmt.Errorf("the map holds several projects named %q (%s) — open the right one from the projects list",
				name, strings.Join(where, ", "))
		}
	}
	return nil, nil
}

// projectAt finds the project a working directory belongs to: the project
// whose directory it is, or the one that owns it — see projectOwning. at is set
// when the directory is not the project's own.
func projectAt(list []store.Profile, cwd string, worktreeOf map[string]string, roots []string) (mapProject, bool) {
	dir := strings.TrimRight(strings.TrimSpace(cwd), "/")
	if dir == "" {
		return mapProject{}, false
	}
	if found, ok := projectByPath(list, dir); ok {
		return found, true
	}
	if found, ok := projectOwning(list, path.Clean(dir), worktreeOf, roots, false); ok {
		found.at = path.Clean(dir)
		return found, true
	}
	if found, ok := projectByDirectory(list, path.Clean(dir), true); ok {
		found.at = path.Clean(dir)
		return found, true
	}
	if found, ok := projectOwning(list, path.Clean(dir), worktreeOf, roots, true); ok {
		found.at = path.Clean(dir)
		return found, true
	}
	return mapProject{}, false
}

func projectByDirectory(list []store.Profile, dir string, previous bool) (mapProject, bool) {
	if !previous {
		return projectByPath(list, dir)
	}
	// A directory claimed by a current project cannot name another project's past.
	if _, taken := projectByPath(list, dir); taken {
		return mapProject{}, false
	}
	for _, profile := range list {
		for _, group := range profile.Groups {
			for _, p := range group.Projects {
				for _, old := range p.PreviousPaths {
					if old == dir {
						return mapProject{profile: profile, group: group.Name, project: p, previous: old}, true
					}
				}
			}
		}
	}
	return mapProject{}, false
}

func (m mapProject) resumeDirectory() *action.ResumeDirectory {
	if m.previous == "" {
		return nil
	}
	suffix := strings.TrimPrefix(m.at, m.previous)
	if m.at != m.previous && !strings.HasPrefix(m.at, m.previous+"/") {
		// A sibling worktree can identify its former repository without being
		// under that path; no corresponding directory can be inferred for it.
		suffix = ""
	}
	return &action.ResumeDirectory{Path: path.Clean(m.project.Path + suffix), Root: m.project.Path}
}

// codexResume is what a resume of a codex thread takes from the map: the
// directory of the project it ran in, the session name of that project, and
// the account of codex the project is bound to in the thread's contour — the
// thread goes on in the daemon of that account's home, whichever account of
// the contour it began on, as the accounts share their rollouts.
type codexResume struct {
	at          *action.ResumeDirectory
	name        string
	account     *action.AccountRef
	profile     *store.Profile
	projectName string
}

// resumeOrigin is what the panel knows about a conversation being resumed:
// where it ran, the name it ran under, its saved home directory, contour, and
// recorded map project ID.
type resumeOrigin struct {
	sessionID    string
	cwd          string
	ranAs        string
	ranOn        string
	contour      string
	project      int
	agent        string
	subagent     bool
	subagentOf   string
	subagentName string
}

// lookupConversation resolves a conversation's saved origin for resume across
// all agents in one canonical order:
//  1. the sleeping row carried in sleepResumeKey (authoritative for a wake);
//  2. session_pauses (most recent saved state of a paused or sleeping session,
//     overriding an older live census row);
//  3. session_living (last live census on this host, with ConfigDir, Contour
//     and ProjectID);
//  4. minute rollups via SessionResumeAt (local history of closed sessions);
//  5. the collector archive filtered by agent (direct transcript scan for
//     short-lived or unrolled conversations, also supplying contour).
//
// Missing metadata returns an empty resumeOrigin with a nil error; callers
// decide whether an unknown directory or contour is fatal for their agent.
func (s *Server) lookupConversation(ctx context.Context, agent, id string, waking *store.LivingSession) (resumeOrigin, error) {
	if waking != nil {
		return resumeOrigin{
			sessionID: id,
			cwd:       waking.CWD,
			ranAs:     waking.Session,
			ranOn:     waking.ConfigDir,
			contour:   waking.Contour,
			project:   waking.ProjectID,
			agent:     waking.Agent,
		}, nil
	}
	if s.db != nil {
		hostID, err := s.db.HostID(ctx, s.hostName)
		if err != nil {
			return resumeOrigin{}, err
		}
		var row *store.LivingSession
		if pauses, err := s.sessionPauses(ctx); err != nil {
			return resumeOrigin{}, err
		} else if p, ok := pauseConversation(pauses, id); ok {
			row = &p.LivingSession
		}
		if row == nil {
			living, err := s.db.LivingConversation(ctx, hostID, id)
			if err != nil {
				return resumeOrigin{}, err
			}
			row = living
		}
		if row != nil {
			return resumeOrigin{
				sessionID: id,
				cwd:       row.CWD,
				ranAs:     row.Session,
				ranOn:     row.ConfigDir,
				contour:   row.Contour,
				project:   row.ProjectID,
				agent:     row.Agent,
			}, nil
		}
		cwd, ranAs, err := s.db.SessionResumeAt(ctx, hostID, id)
		if err != nil {
			return resumeOrigin{}, err
		}
		if cwd != "" {
			return resumeOrigin{sessionID: id, cwd: cwd, ranAs: ranAs}, nil
		}
	}
	if s.chat != nil && s.chat.Available() {
		page, err := s.chat.Archive(ctx, chat.ArchiveReq{Limit: 1, Conversations: []string{id}})
		if err != nil {
			return resumeOrigin{}, err
		}
		for _, archived := range page.Rows {
			if archived.SessionID != id {
				continue
			}
			if archived.Subagent {
				return resumeOrigin{
					sessionID:    id,
					cwd:          archived.CWD,
					ranAs:        archived.Name,
					contour:      archived.Profile,
					agent:        archived.Agent,
					subagent:     true,
					subagentOf:   archived.SubagentOf,
					subagentName: archived.SubagentName,
				}, nil
			}
			if archived.CWD == "" {
				continue
			}
			switch agent {
			case "":
				// Auto-detect for session_open(resume): accept any archived agent so
				// Claude and Gemini resume directly and Codex gets a clear refusal.
			case schema.AgentClaude:
				if archived.Agent != "" {
					continue
				}
			default:
				if archived.Agent != agent {
					continue
				}
			}
			return resumeOrigin{
				sessionID: id,
				cwd:       archived.CWD,
				ranAs:     archived.Name,
				contour:   archived.Profile,
				agent:     archived.Agent,
			}, nil
		}
	}
	return resumeOrigin{sessionID: id}, nil
}

func (s *Server) codexResumeProject(ctx context.Context, conversation, contour string) (codexResume, error) {
	if s.db == nil {
		return codexResume{}, nil
	}
	list, err := s.db.Profiles(ctx)
	if err != nil {
		return codexResume{}, err
	}
	var cwd string
	if s.chat.Available() {
		page, err := s.chat.Archive(ctx, chat.ArchiveReq{Conversations: []string{conversation}, Limit: 1})
		if err != nil {
			return codexResume{}, err
		}
		for _, row := range page.Rows {
			if row.SessionID == conversation && row.Agent == schema.AgentCodex {
				cwd = row.CWD
			}
		}
	} else {
		hostID, err := s.db.HostID(ctx, s.hostName)
		if err != nil {
			return codexResume{}, err
		}
		cwd, _, err = s.db.SessionResumeAt(ctx, hostID, conversation)
		if err != nil {
			return codexResume{}, err
		}
	}
	found, ok := projectAt(list, cwd, s.worktrees(), s.db.ProjectRoots())
	var profile *store.Profile
	for i := range list {
		if list[i].Name == contour {
			profile = &list[i]
			break
		}
	}
	if !ok || found.profile.Name != contour {
		// A thread that ran outside the map, or in a project of another
		// contour, goes on on the account the contour itself binds.
		out := codexResume{account: contourBound(list, contour, schema.AgentCodex), profile: profile}
		if ok {
			out.at, out.name = found.resumeDirectory(), sessionNameOf(found.project)
		}
		return out, nil
	}
	out := codexResume{at: found.resumeDirectory(), name: sessionNameOf(found.project), profile: &found.profile, projectName: found.project.Name}
	a, bound, err := s.db.AccountFor(ctx, found.project.ID, schema.AgentCodex)
	if err != nil {
		return codexResume{}, fmt.Errorf("the account of project %q is not known: %w", found.project.Name, err)
	}
	if bound {
		out.account = &action.AccountRef{Contour: contour, Agent: a.Agent, Name: a.Name}
	}
	return out, nil
}

var errResumeUnavailable = fmt.Errorf("resume metadata unavailable")

func findAgyAccount(list []store.Profile, contour, name string) (store.Account, bool) {
	for _, p := range list {
		if p.Name != contour {
			continue
		}
		for _, a := range p.Accounts {
			if a.Agent == schema.AgentAgy && a.Name == name {
				return a, true
			}
		}
	}
	return store.Account{}, false
}

// agyResumeBinding resolves the contour and agy account for a resumed Gemini
// conversation after the shared lookup and project resolution have run:
//   - contour comes from the request, origin, mapped project, or saved agy home;
//   - a mapped project of another contour is detached so the conversation stays
//     in its own contour;
//   - account priority is waking home -> explicit params["account"] -> saved
//     ranOn home -> mapped project binding -> contour binding;
//   - working contours without an agy account are refused rather than falling
//     back to ~/.gemini (which belongs to the personal contour alone);
//   - the account travels on want.Account when a project is attached, or on
//     req.Account (with req.ResumeAt carrying cwd) when unmapped.
func (s *Server) agyResumeBinding(ctx context.Context, req *action.Request, reqParams map[string]any, origin resumeOrigin, waking *store.LivingSession, want *action.Project, found mapProject) (*action.Project, error) {
	contour, _ := reqParams["contour"].(string)
	if contour == "" {
		contour = origin.contour
	}
	if contour == "" && want != nil {
		contour = found.profile.Name
	}
	if contour == "" && origin.ranOn != "" {
		if c, agent, _, ok := contourhome.Parse(origin.ranOn); ok && agent == schema.AgentAgy {
			contour = c
		}
	}
	if contour == "" {
		return nil, fmt.Errorf("resuming %s conversation %s needs its contour", schema.AgentAgy, req.Resume)
	}

	var accountName string
	if raw, present := reqParams["account"]; present && raw != nil {
		var ok bool
		accountName, ok = raw.(string)
		if !ok || strings.TrimSpace(accountName) == "" {
			return nil, fmt.Errorf("account must name an %s account of the contour", schema.AgentAgy)
		}
		accountName = strings.TrimSpace(accountName)
	}

	var list []store.Profile
	if s.db != nil {
		var err error
		list, err = s.db.Profiles(ctx)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errResumeUnavailable, err)
		}
	}

	if want != nil && found.profile.Name != contour {
		want = nil
	}

	var account *action.AccountRef
	if waking != nil {
		if c, agent, n, ok := contourhome.Parse(waking.ConfigDir); ok && agent == schema.AgentAgy {
			account = &action.AccountRef{Contour: c, Agent: agent, Name: n}
			contour = c
		}
	}
	if account == nil && accountName != "" {
		if a, ok := findAgyAccount(list, contour, accountName); ok {
			account = startRef(contour, a)
		} else if automatic, _ := ctx.Value(automaticActionKey{}).(string); automatic == "" {
			return nil, fmt.Errorf("account %q is not an %s account of contour %s", accountName, schema.AgentAgy, contour)
		}
	}
	if account == nil && origin.ranOn != "" {
		if c, agent, n, ok := contourhome.Parse(origin.ranOn); ok && agent == schema.AgentAgy && c == contour {
			if a, has := findAgyAccount(list, contour, n); has {
				account = startRef(contour, a)
			}
		}
	}
	if account == nil && want != nil {
		account = want.Account
	}
	if account == nil {
		account = contourBound(list, contour, schema.AgentAgy)
	}
	// Working contours without an agy account never fall back to ~/.gemini.
	if account == nil && contour != contours.Personal {
		return nil, fmt.Errorf("contour %s has no %s account bound to resume conversation %s — "+
			"add one to the contour and bind it", contour, schema.AgentAgy, req.Resume)
	}

	req.Contour = contour
	if want != nil {
		req.Account = nil
		if account != nil {
			want.Account, want.ConfigDir, want.Contour = account, "", ""
		} else {
			want.Account, want.ConfigDir, want.Contour = nil, "", contour
		}
		return want, nil
	}
	req.Account = account
	if req.ResumeAt == nil && strings.TrimSpace(origin.cwd) != "" {
		req.ResumeAt = &action.ResumeDirectory{Path: origin.cwd, Root: origin.cwd}
	}
	return nil, nil
}

// contourBound is the account the contour itself binds the agent to, nil
// where it binds none.
func contourBound(list []store.Profile, contour, agent string) *action.AccountRef {
	for _, p := range list {
		if p.Name != contour {
			continue
		}
		id, ok := p.Bindings[agent]
		if !ok {
			return nil
		}
		for _, a := range p.Accounts {
			if a.ID == id {
				return &action.AccountRef{Contour: contour, Agent: a.Agent, Name: a.Name}
			}
		}
	}
	return nil
}

// ref is the entry of the map a session row carries: which project it ran in
// and the session name a new one of that project comes up under.
func (m mapProject) ref() *chat.ArchiveProject {
	return &chat.ArchiveProject{
		ID: m.project.ID, Name: m.project.Name, Session: sessionNameOf(m.project), Path: m.project.Path,
		Group: m.group,
	}
}

// sessionsByProject tells every live session the project of the map it
// belongs to, found the way a resume of it finds it: by its directory — the
// project's own, one inside it, or a git worktree of it — and failing that by
// its name. A session no project owns carries null: the screens show it
// outside the map instead of guessing on their own, and a worktree kept
// beside its repository is known only here.
func sessionsByProject(payload []byte, list []store.Profile, worktreeOf map[string]string, roots []string) []byte {
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return payload
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(snapshot["sessions"], &rows); err != nil {
		return payload
	}
	for _, row := range rows {
		var ref *chat.ArchiveProject
		found, err := locateProject(list, 0, textField(row, "cwd"), textField(row, "session"), worktreeOf, roots)
		if err == nil && found != nil {
			ref = found.ref()
		}
		raw, err := json.Marshal(ref)
		if err != nil {
			return payload
		}
		row["project"] = raw
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return payload
	}
	snapshot["sessions"] = raw
	out, err := json.Marshal(snapshot)
	if err != nil {
		return payload
	}
	return out
}

// textField reads a string field of a snapshot row; anything else reads as empty.
func textField(row map[string]json.RawMessage, key string) string {
	var out string
	if json.Unmarshal(row[key], &out) != nil {
		return ""
	}
	return out
}

func projectByID(list []store.Profile, id int) (mapProject, bool) {
	for _, profile := range list {
		for _, group := range profile.Groups {
			for _, p := range group.Projects {
				if p.ID == id {
					return mapProject{profile: profile, group: group.Name, project: p}, true
				}
			}
		}
	}
	return mapProject{}, false
}

func projectByPath(list []store.Profile, dir string) (mapProject, bool) {
	for _, profile := range list {
		for _, group := range profile.Groups {
			for _, p := range group.Projects {
				if strings.TrimRight(p.Path, "/") == dir {
					return mapProject{profile: profile, group: group.Name, project: p}, true
				}
			}
		}
	}
	return mapProject{}, false
}

func projectsBySession(list []store.Profile, name string) []mapProject {
	var out []mapProject
	for _, profile := range list {
		for _, group := range profile.Groups {
			for _, p := range group.Projects {
				base := path.Base(strings.TrimRight(p.Path, "/"))
				if sessionNameOf(p) == name || base == name {
					out = append(out, mapProject{profile: profile, group: group.Name, project: p})
				}
			}
		}
	}
	return out
}

func projectFromParams(params map[string]any) (int, error) {
	raw, ok := params["project"]
	if !ok || raw == nil {
		return 0, nil
	}
	num, ok := raw.(float64)
	if !ok || num != math.Trunc(num) || num < 1 {
		return 0, fmt.Errorf("the project id did not arrive as a positive integer")
	}
	return int(num), nil
}

// openDir is the directory a session is opened in, where the request names
// one: a session opening another names the directory, the screens name the
// project by its id, and a resume runs where its conversation ran — a
// directory a session names for it is only checked against that. A directory
// and an id at once would leave the project to a guess.
func openDir(kind action.Kind, params map[string]any) (string, error) {
	raw, ok := params["path"]
	if (kind != action.SessionOpen && kind != action.SessionResume) || !ok || raw == nil {
		return "", nil
	}
	dir, ok := raw.(string)
	if !ok || strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("the directory to open the session in did not arrive as a path")
	}
	if params["project"] != nil {
		return "", fmt.Errorf("a session is opened by the project's id or by a directory, not by both")
	}
	return dir, nil
}

// parentFromParams is the session a session.open or a session.resume is asked
// by, as session_open names its caller: the session is shown under it while
// the two are of one project. Empty for an open or a resume a person asked
// for, and no other action has a parent this way.
func parentFromParams(kind action.Kind, params map[string]any) (string, error) {
	raw, ok := params["parent"]
	if !ok || raw == nil {
		return "", nil
	}
	parent, isText := raw.(string)
	if (kind != action.SessionOpen && kind != action.SessionResume) || !isText || strings.TrimSpace(parent) == "" {
		return "", fmt.Errorf("the session that opens this one did not arrive as a name of a session.open or a " +
			"session.resume")
	}
	if err := action.ValidParent(parent); err != nil {
		return "", err
	}
	return parent, nil
}

// resumeName is the name a resume comes back under where the request gives
// one, as session_open may; empty for the one the conversation ran under,
// which the archive knows.
func resumeName(kind action.Kind, params map[string]any) (string, error) {
	raw, ok := params["name"]
	if !ok || raw == nil {
		return "", nil
	}
	name, isText := raw.(string)
	if kind != action.SessionResume || !isText {
		return "", fmt.Errorf("the name to resume the session under did not arrive as a name of a " +
			"session.resume")
	}
	return strings.TrimSpace(name), nil
}

// roleFromParams is the role a session.open or a session.resume gives the
// session, as session_open names it: nil where it names none, and the
// session keeps the role its name has.
func roleFromParams(kind action.Kind, params map[string]any) (*string, error) {
	raw, ok := params["role"]
	if !ok || raw == nil {
		return nil, nil
	}
	text, isText := raw.(string)
	if (kind != action.SessionOpen && kind != action.SessionResume) || !isText {
		return nil, fmt.Errorf("the role did not arrive as the text of a session.open or a session.resume")
	}
	return &text, nil
}

// agentFromParams is the agent a New names for this start over the project's
// own, empty where it names none.
func agentFromParams(params map[string]any) (string, error) {
	raw, ok := params["agent"]
	if !ok || raw == nil {
		return "", nil
	}
	agent, _ := raw.(string)
	if agent != schema.AgentClaude && agent != schema.AgentCodex && agent != schema.AgentAgy {
		return "", fmt.Errorf("the agent to start did not arrive as %s, %s or %s",
			schema.AgentClaude, schema.AgentCodex, schema.AgentAgy)
	}
	return agent, nil
}

// ownValues returns the values a project sets itself and that differ from what
// its contour would give it: a project that repeats its contour says nothing.
func ownValues(contour, project []schema.Value) []schema.Value {
	inherited := make(map[string]any, len(contour))
	for _, v := range contour {
		inherited[v.Key] = v.Value
	}
	var out []schema.Value
	for _, v := range project {
		if v.Layer == schema.LayerProject && !reflect.DeepEqual(v.Value, inherited[v.Key]) {
			out = append(out, v)
		}
	}
	return out
}
