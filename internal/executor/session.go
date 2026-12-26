package executor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/action"
	"aacpanel/internal/claudecfg"
	"aacpanel/internal/contourhome"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/historymove"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
	"aacpanel/internal/schema"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
)

const projectRootsEnv = hostcfg.ProjectRootsEnv

func homeSessionName() string {
	return hostcfg.Load().HomeSession
}

type project struct {
	Name           string
	Path           string
	Session        string
	Alias          string
	RC             string
	Launch         []byte
	ClaudeBin      string
	ConfigDir      string
	ConfigOverride bool
	// Account is the account of a working contour the session starts on,
	// whose home ConfigDir is: claude's config directory or codex's home.
	Account *action.AccountRef
	// Contour is the contour of the map a project with neither an account
	// nor a config directory stands in; see action.Project.
	Contour string
	FromMap bool
	// Parent is the session that had this one opened, by its name; see
	// action.Project.
	Parent   string
	OpenedBy string
	Codex    *action.CodexLaunch
	// IntentKey selects the saved message at launch; see launcher.Spec.
	IntentKey string
	// Role is the role session_open gives the session; see action.Project.
	Role *action.OpenRole
	// RanIn is the directory a resumed conversation ran in, when it goes on
	// in Path because that one is gone; see launcher.Spec.
	RanIn string
	// ReplaceConversation and ReplaceTmux identify a live session replaced in
	// place so open-before-close keeps its name; see launcher.Spec.
	ReplaceConversation string
	ReplaceTmux         string
	// PendingFrom passes the previous conversation id across a fresh stream
	// restart or reboot revival so its holder adopts undelivered input.
	PendingFrom string
}

// Open starts a session of a project, as New does, or goes on with a thread
// of codex from the archive, and names the session it brought up: claude comes
// up under the name of its project or the first free one after it, and a codex
// thread under the tail of its id.
func (e *Executor) Open(ctx context.Context, req action.Request) (string, string, error) {
	if req.Kind == action.SessionResume && req.Agent == action.ResumeCodex {
		detail, name, err := e.codexResume(ctx, req)
		if err != nil || req.Parent == "" {
			return detail, name, err
		}
		th, ok := e.codex.Thread(req.Resume)
		if !ok {
			return detail, name, fmt.Errorf("the resumed thread is no longer live")
		}
		parent, err := codexParent(th, req.Parent)
		if err != nil {
			return detail, name, err
		}
		return detail + "; " + parent, name, nil
	}
	if req.Kind == action.SessionResume && req.Agent == action.ResumeAgy {
		return e.agyResume(ctx, req)
	}
	return e.sessionOpen(ctx, req)
}

// served refuses a start of an agent the install left out of the host's
// agents: a project of the map, a conversation of the archive or a caller of
// session_open may still name it, and only an install that chooses it again
// serves it.
func served(agent string) error {
	if registry.Serves(agent) {
		return nil
	}
	return fmt.Errorf("%s is not among the agents this host serves — %s leaves it out — so the panel starts no "+
		"session of it; ./install.sh serves it again once it is chosen there", agent, registry.AgentsEnv)
}

// RecoverOpen opens a replacement session for an absent conversation after an
// interrupted restart and passes the replaced conversation's ownership forward.
func (e *Executor) RecoverOpen(ctx context.Context, req action.Request) (string, string, *action.OwnerTransfer, error) {
	if req.Kind != action.SessionOpen {
		return "", "", nil, fmt.Errorf("RecoverOpen handles only %s, not %s", action.SessionOpen, req.Kind)
	}
	return e.sessionOpenTransfer(ctx, req)
}

func (e *Executor) sessionOpen(ctx context.Context, req action.Request) (string, string, error) {
	detail, session, _, err := e.sessionOpenTransfer(ctx, req)
	return detail, session, err
}

func (e *Executor) sessionOpenTransfer(ctx context.Context, req action.Request) (string, string, *action.OwnerTransfer, error) {
	e.projectMoves.Lock()
	defer e.projectMoves.Unlock()
	p, err := chooseProject(req.Target, req.Project)
	if err != nil {
		return "", "", nil, err
	}
	if err := historymove.Pending(registry.ConfigDirs(), p.Path); err != nil {
		return "", "", nil, err
	}

	pass := func(recoverFrom, detail, name, conv string) (string, string, *action.OwnerTransfer, error) {
		if recoverFrom == "" || conv == "" || conv == recoverFrom {
			return detail, name, nil, nil
		}
		ownership, passErr := stream.PassOwners(recoverFrom, stream.SessionOwner{Name: name, Conversation: conv})
		if passErr != nil {
			detail += "; the sessions it had opened stay with its previous conversation: " + passErr.Error()
		}
		return detail, name, ownership, nil
	}

	if c, warns := launcher.ParseCodex(p.Launch); c.Agent == schema.AgentCodex {
		detail, name, conv, recoverFrom, err := e.codexOpen(ctx, p, c, warns, req.Conversation)
		if err != nil {
			return detail, name, nil, err
		}
		return pass(recoverFrom, detail, name, conv)
	}
	if a, warns := launcher.ParseAgy(p.Launch); a.Agent == schema.AgentAgy {
		detail, rep, recoverFrom, err := e.agyOpen(ctx, p, a, warns, req.Conversation)
		if err != nil {
			return detail, rep.Session, nil, err
		}
		return pass(recoverFrom, detail, rep.Session, rep.Conversation)
	}
	if err := served(schema.AgentClaude); err != nil {
		return "", "", nil, err
	}
	if p.Codex != nil {
		return "", "", nil, fmt.Errorf("Codex launch options need agent codex")
	}
	owner, recoverFrom, err := e.openOwner(p.OpenedBy, req.Conversation)
	if err != nil {
		return "", "", nil, err
	}

	if req.Conversation != "" {
		p.PendingFrom = req.Conversation
	}
	detail, rep, err := e.openClaude(ctx, p, owner, sessionintent.First)
	if err != nil {
		return detail, rep.Session, nil, err
	}
	return pass(recoverFrom, detail, rep.Session, rep.Conversation)
}

func (e *Executor) openClaude(ctx context.Context, p project, owner stream.SessionOwner, intentKey string) (string, launcher.Report, error) {
	trusted, err := projectTrustedFor(p)
	if err != nil {
		if !os.IsNotExist(err) {
			trusted = true
		} else {
			trusted = false
		}
	}

	granted := false
	if !trusted {
		if !p.FromMap {
			if claudecfg.AsksForTrust(p.Path) {
				return "", launcher.Report{}, fmt.Errorf(
					"%s has never been opened in Claude Code: it is a repository, and a session started here "+
						"would stop at the directory trust question, which cannot be answered from the phone. "+
						"The panel grants trust only to projects from the map — add this directory as a "+
						"project, or open it once at the keyboard",
					p.Path)
			}
		} else {
			ok, err := trustProjectFor(p)
			if err != nil {
				return "", launcher.Report{}, fmt.Errorf("%s is not trusted, and granting trust failed: %w", p.Path, err)
			}
			granted = ok
		}
	}

	p.IntentKey = intentKey
	rep, err := e.runLauncher(ctx, p, "")
	if err != nil {
		return "", launcher.Report{}, err
	}
	detail := describeConsole(rep)
	if err := keepOwner(rep, owner); err != nil {
		return detail, rep, err
	}
	if granted {
		detail += "; trust for directory " + p.Path + " was granted by the panel — claude itself never asked about it"
	}
	return detail, rep, nil
}

// keepOwner records the conversation that asked for the session just
// started, by its claude process: the right to close it and the reports go to
// that conversation, not to a later session of the same name.
func keepOwner(rep launcher.Report, owner stream.SessionOwner) error {
	if owner.Conversation == "" {
		return nil
	}
	key, err := processOwnerKey(rep.Agent)
	if err == nil {
		conversation, profile := rep.Conversation, ""
		if bound, found := launcher.Where(rep.Agent); found == nil {
			profile = registry.ContourOf(bound.Place.ConfigDir)
			if conversation == "" {
				conversation = bound.SessionID
			}
		}
		err = stream.KeepOpened(key, stream.OpenedSession{SessionOwner: owner,
			Session: rep.Session, SessionID: conversation, Agent: "claude", Profile: profile})
	}
	if err != nil {
		return fmt.Errorf("session %s started, but its opening session was not recorded: %w", rep.Session, err)
	}
	return nil
}

func chooseProject(target string, want *action.Project) (project, error) {
	if want != nil {
		path, err := checkProjectDir(want.Path)
		if err != nil {
			return project{}, err
		}
		if want.Account != nil && want.ConfigDir == "" {
			return project{}, fmt.Errorf("the home of account %q was not named before the start", want.Account.Name)
		}
		_, onAccount := registry.WorkingContour(want.ConfigDir)
		bin := want.ClaudeBin
		if _, agent, _, ok := contourhome.Parse(want.ConfigDir); onAccount && ok && agent == "claude" {
			// A wrapper of the contour may set CLAUDE_CONFIG_DIR over the
			// home: the account starts on the binary its sign-in runs.
			if bin, err = backgroundClaude(); err != nil {
				return project{}, fmt.Errorf("a session on the home of an account starts on the binary its sign-in runs: %w", err)
			}
			// The launcher reads the token again as it starts claude; asked
			// here, a restart stands before it closes the session it would
			// bring up again.
			if _, _, err := accounttoken.OfHome(want.ConfigDir); err != nil {
				return project{}, err
			}
		}
		return project{
			Name: want.Session, Path: path, Session: want.Session, RC: want.Session,
			Launch: want.Launch, ClaudeBin: bin, ConfigDir: want.ConfigDir,
			// The home of an account is picked by its directory alone: a
			// wrapper of the contour's would route the session by its own rule.
			ConfigOverride: onAccount, Account: want.Account, Contour: want.Contour,
			FromMap: true, Parent: want.Parent, OpenedBy: want.OpenedBy, Codex: want.Codex, Role: want.Role,
		}, nil
	}
	list, err := projects()
	if err != nil {
		return project{}, err
	}
	return findProject(list, target)
}

func checkProjectDir(path string) (string, error) {
	if path == "" || !strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("project path %q is not absolute", path)
	}
	roots := projectRoots()
	if len(roots) == 0 {
		return "", fmt.Errorf("no project roots are set: neither %s nor the home directory", projectRootsEnv)
	}
	return dirInside(path, roots)
}

// dirInside checks that an absolute path is an existing directory whose real
// path, links resolved, is inside one of the roots.
func dirInside(path string, roots []string) (string, error) {
	clean := filepath.Clean(path)
	if !insideRoots(clean, roots) {
		return "", fmt.Errorf("path %s is outside the allowed roots (%s)", clean, strings.Join(roots, ", "))
	}
	real, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("there is no directory %s: %w", clean, err)
	}
	if !insideRoots(real, roots) {
		return "", fmt.Errorf("path %s is a link leading to %s — outside the allowed roots", clean, real)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("directory %s cannot be read: %w", clean, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory — there is nothing to open in it", clean)
	}
	return clean, nil
}

func projectRoots() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	var out []string
	for _, root := range hostcfg.ProjectRoots(home) {
		if !strings.HasPrefix(root, "/") || filepath.Clean(root) == "/" {
			continue
		}
		out = append(out, filepath.Clean(root))
	}
	return out
}

func insideRoots(path string, roots []string) bool {
	for _, root := range roots {
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (e *Executor) sessionResume(ctx context.Context, req action.Request) (string, error) {
	e.projectMoves.Lock()
	defer e.projectMoves.Unlock()
	want := req.Project
	ranIn := ""
	if req.ResumeAt != nil {
		if want == nil {
			return "", fmt.Errorf("a relocated Claude conversation needs its project")
		}
		dir, err := resumeDirectory(req.ResumeAt)
		if err != nil {
			return "", err
		}
		if dir != filepath.Clean(req.ResumeAt.Path) {
			ranIn = filepath.Clean(req.ResumeAt.Path)
		}
		copy := *want
		copy.Path = dir
		want = &copy
	}
	p, err := chooseProject(req.Target, want)
	if err != nil {
		return "", err
	}
	p.RanIn = ranIn
	return e.resumeChosen(ctx, p, req)
}

func (e *Executor) resumeChosen(ctx context.Context, p project, req action.Request) (string, error) {
	if err := served(schema.AgentClaude); err != nil {
		return "", err
	}
	if err := historymove.Pending(registry.ConfigDirs(), p.Path); err != nil {
		return "", err
	}
	owner, err := e.resumedOpening(req.Resume, p.OpenedBy)
	if err != nil {
		return "", err
	}

	if p.FromMap {
		if _, err := trustProjectFor(p); err != nil {
			return "", fmt.Errorf("granting trust for the resumed project: %w", err)
		}
	}
	p.IntentKey = sessionintent.First
	if req.Silent {
		p.IntentKey = ""
		launch, err := restartOpening(p.Launch, "", true)
		if err != nil {
			return "", err
		}
		p.Launch = launch
	}
	rep, err := e.runLauncher(ctx, p, req.Resume)
	if err != nil {
		return "", err
	}
	clearSuperseded(req.Resume)
	detail := describeConsole(rep) + ", resumed conversation " + req.Resume
	return detail, keepOwner(rep, owner)
}

// resumeDirectory is where a conversation goes on: the directory it ran in,
// or its project's own when that directory is gone — a project moved, or a
// worktree removed while the session slept. A directory that is there goes
// only inside the project.
func resumeDirectory(at *action.ResumeDirectory) (string, error) {
	if at == nil {
		return "", nil
	}
	root, err := checkProjectDir(at.Root)
	if err != nil {
		return "", err
	}
	dir := filepath.Clean(at.Path)
	if !filepath.IsAbs(at.Path) {
		return "", fmt.Errorf("the resumed directory %q is outside project %s", at.Path, root)
	}
	info, err := os.Stat(dir)
	if os.IsNotExist(err) || err == nil && !info.IsDir() {
		return root, nil
	}
	if err != nil {
		return "", fmt.Errorf("the resumed directory cannot be read: %w", err)
	}
	if !insideRoots(dir, []string{root}) {
		return "", fmt.Errorf("the resumed directory %q is outside project %s", at.Path, root)
	}
	return checkProjectDir(dir)
}

func projects() ([]project, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("home directory: %w", err)
	}
	p := homeProject(home, homeSessionName())
	if agent := registry.DefaultAgent(); agent != schema.AgentClaude {
		p.Launch = []byte(fmt.Sprintf(`{"agent":%q}`, agent))
		p.Contour = registry.Personal
	}
	return []project{p}, nil
}

func homeProject(home, name string) project {
	return project{
		Name:    "the host's main session",
		Path:    home,
		Session: name,
		Alias:   filepath.Base(home),
		RC:      name,
	}
}

func findProject(list []project, target string) (project, error) {
	for _, p := range list {
		if p.Session == target || (p.Alias != "" && p.Alias == target) {
			return p, nil
		}
	}
	if base, ok := withoutOrdinal(target); ok {
		for _, p := range list {
			if p.Session == base || (p.Alias != "" && p.Alias == base) {
				return p, nil
			}
		}
	}
	known := make([]string, 0, len(list))
	for _, p := range list {
		known = append(known, p.Session)
	}
	return project{}, fmt.Errorf("no project %q among the known ones: %s", target, strings.Join(known, ", "))
}

var ordinalRE = regexp.MustCompile(`^(.+)-\d+$`)

func withoutOrdinal(name string) (string, bool) {
	m := ordinalRE.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	return m[1], true
}
