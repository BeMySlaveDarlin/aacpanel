package executor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
	"aacpanel/internal/mcp"
	"aacpanel/internal/role"
	"aacpanel/internal/schema"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/stream"
	"aacpanel/internal/toolset"
)

// codexEnv names the codex program in the machine description, the way
// AACP_CLAUDE names claude's: a router in front of codex chooses the home by
// the directory and would overrule the one the panel names.
const codexEnv = "AACP_CODEX"

// toolServer is the program of the panel's MCP server a codex thread the
// panel starts gets: this very binary, as for a claude session the launcher
// starts. A test puts a path of its own here.
var toolServer = os.Executable

// How long a daemon the executor started has to put up its socket, and a
// link to take its connection.
var (
	daemonWait = 30 * time.Second
	linkWait   = 15 * time.Second
	upPoll     = 100 * time.Millisecond
)

// codexOpen starts a codex session of a project: a thread in the daemon of
// the project's contour, the daemon started first where it does not run, with
// the model, the effort, the approvals and the sandbox the map chose. In the
// daemon the panel is the thread's client and holds it until it closes it,
// and sends the first message as its first turn. In tmux codex resumes the
// thread in a terminal and holds it there, the first message as its prompt;
// naming writes the thread to disk for codex to resume. A daemon thread
// takes the first free name after the project's session.
func (e *Executor) codexOpen(ctx context.Context, p project, c launcher.CodexParams, warns []string, replaceConv string) (string, string, string, string, error) {
	if err := served(schema.AgentCodex); err != nil {
		return "", "", "", "", err
	}
	owner, recoverFrom, err := e.openOwner(p.OpenedBy, replaceConv)
	if err != nil {
		return "", "", "", "", err
	}
	detail, name, conv, _, _, err := e.openCodex(ctx, p, c, warns, owner, sessionintent.First, false)
	return detail, name, conv, recoverFrom, err
}

func resolveCodexHome(p project) (registry.CodexHome, error) {
	home, ok := codexHomeOf(p)
	if !ok && home.Contour == "" {
		return home, fmt.Errorf("the start of %s names no account, config directory or contour, so codex has no "+
			"home to start it in: ~/.codex stands for the personal contour alone", p.Path)
	}
	if !ok {
		return home, fmt.Errorf("contour %s has no codex home — %s names none for it — so codex has no daemon "+
			"to start a session of %s in", home.Contour, registry.CodexHomesEnv, p.Path)
	}
	return home, nil
}

// The first message goes in the panel's envelope signed by intentKey, as the
// launcher signs claude's and Gemini's.
func (e *Executor) openCodex(ctx context.Context, p project, c launcher.CodexParams, warns []string, owner stream.SessionOwner, intentKey string, keepIntent bool) (string, string, string, string, *codex.Link, error) {
	if err := served(schema.AgentCodex); err != nil {
		return "", "", "", "", nil, err
	}
	sandbox, approval, reviewer, plan, permWarn := c.Permissions()
	if permWarn != "" {
		warns = append(warns, permWarn)
	}
	if p.Codex != nil {
		if err := p.Codex.Validate(); err != nil {
			return "", "", "", "", nil, err
		}
		if p.Codex.Model != "" {
			c.Model = p.Codex.Model
		}
		if p.Codex.Effort != "" {
			c.Effort = p.Codex.Effort
		}
		if p.Codex.Sandbox != "" {
			sandbox = p.Codex.Sandbox
		}
	}
	if owner.Conversation != "" {
		c.Transport = launcher.CodexInDaemon
		if !keepIntent {
			c.Intent = ""
		}
	}
	home, err := resolveCodexHome(p)
	if err != nil {
		return "", "", "", "", nil, err
	}
	link := e.codex.Ensure(home)
	if link == nil {
		return "", "", "", "", nil, fmt.Errorf("the executor keeps no link to the codex home %s", home.Dir)
	}
	started, err := e.codexDaemon(ctx, link, p.Path)
	if err != nil {
		return "", "", "", "", link, err
	}

	tmux := c.Transport == launcher.TransportTmux
	title := p.Session
	if !tmux {
		title, err = launcher.FreeNameExcept(title, p.ReplaceConversation, p.ReplaceTmux)
		if err != nil {
			return "", "", "", "", link, err
		}
	}
	// Naming also materializes an empty thread before the first letter:
	// the daemon cannot resume or list turns of an unwritten thread.
	begin := codex.Begin{CWD: p.Path, Model: c.Model, Approval: approval, Reviewer: reviewer, Sandbox: sandbox, Plan: plan,
		Effort: c.Effort, Parent: p.Parent, Owner: owner, Name: title}
	if p.Codex != nil {
		begin.WritableRoots = p.Codex.WritableRoots
		begin.Workspace = sandbox == "workspace-write"
	}
	warns = append(warns, prepareCodexLaunch(ctx, link, &begin)...)
	if c.PanelTools == nil || *c.PanelTools {
		if path, err := toolServer(); err == nil {
			begin.Tools, begin.Allowed = path, toolset.CodexToolsFor(home.Dir, p.Path)
		} else {
			warns = append(warns, "the session starts without the panel's tools: the executor does not know its own path: "+
				err.Error())
		}
	}
	if !tmux {
		begin.Message, begin.Hold = launcher.OpeningMessage(intentKey, c.Intent), true
	}
	id, err := link.Start(ctx, begin)
	if id == "" {
		return "", "", "", "", link, fmt.Errorf("codex did not start a thread in %s: %w", p.Path, err)
	}
	name := codex.SessionName(id)
	if err != nil {
		return "", name, id, home.Dir, link, fmt.Errorf("session %s started in %s, and %w", name, p.Path, err)
	}

	if p.Role != nil {
		if _, err := role.Keep(role.Dir(), mcp.Place{ConfigDir: home.Dir, Dir: link.Directory(id)}, name,
			p.Role.Text, role.ByOpener(p.Role.Opener), time.Now()); err != nil {
			return "", name, id, home.Dir, link, fmt.Errorf("session %s started, but its role was not kept: %w", name, err)
		}
	}

	detail := fmt.Sprintf("session %s started in the codex daemon of %s", name, homeSaid(home))
	if tmux {
		rep, err := e.runCodexTerminal(ctx, p, home.Dir, id, intentKey)
		if err != nil {
			return "", name, id, home.Dir, link, fmt.Errorf("thread %s started, and codex did not come up in tmux: %w — the daemon "+
				"unloads the thread once nobody joins it", name, err)
		}
		detail = fmt.Sprintf("session %s started: codex in tmux session %s, on the daemon of %s",
			name, rep.Session, homeSaid(home))
		warns = append(warns, rep.Warnings...)
	}
	if c.Intent != "" {
		detail += "; opening message: " + shortIntent(c.Intent)
	}
	if started {
		detail += "; the daemon of " + home.Dir + " was not running and was started"
	}
	for _, w := range warns {
		detail += "; WARNING: " + w
	}
	return detail, name, id, home.Dir, link, nil
}

// codexHomeOf is the codex home a project starts its thread in: the home of
// the account it starts on, which StartHome guarded and named by the
// account's names, and else the home the host lists for its contour — found
// by the contour's config directory, or by its name for a contour with none.
// A project that names none of them has no home: an empty directory would
// read as the personal contour, ~/.codex.
func codexHomeOf(p project) (registry.CodexHome, bool) {
	if a := p.Account; a != nil {
		return registry.CodexHome{Dir: p.ConfigDir, Contour: a.Contour, Account: a.Name}, true
	}
	if p.ConfigDir == "" {
		return registry.ListedCodexHome(p.Contour)
	}
	return registry.CodexHomeOf(p.ConfigDir)
}

// homeSaid names a codex home in what the executor answers: the contour, and
// the account of a working contour's home.
func homeSaid(h registry.CodexHome) string {
	if h.Account == "" {
		return "contour " + h.Contour
	}
	return fmt.Sprintf("account %s of contour %s", h.Account, h.Contour)
}

// resumeLink is the link of the daemon a thread of the archive goes on in:
// the home of the account a resume names — the project's binding, whichever
// account of the contour the thread began on, since the accounts share their
// rollouts — and else the home the host lists for the thread's contour.
func (e *Executor) resumeLink(req action.Request) (*codex.Link, registry.CodexHome, error) {
	if a := req.Account; a != nil {
		agent, err := agentOf(a.Contour, a.Agent)
		if err != nil {
			return nil, registry.CodexHome{}, err
		}
		home := registry.CodexHome{Dir: agent.Account(a.Name), Contour: a.Contour, Account: a.Name}
		// A daemon started on a home that is not there would make one: the
		// map makes the home with the account.
		if info, err := os.Stat(home.Dir); err != nil || !info.IsDir() {
			return nil, home, fmt.Errorf("the home of account %q of contour %s is not found: create the account again",
				a.Name, a.Contour)
		}
		link := e.codex.Ensure(home)
		if link == nil {
			return nil, home, fmt.Errorf("the executor keeps no link to the codex home %s", home.Dir)
		}
		return link, home, nil
	}
	home := registry.CodexHome{Contour: req.Contour}
	link := e.codex.Contour(req.Contour)
	if link != nil {
		return link, home, nil
	}
	for _, h := range registry.AccountHomes(schema.AgentCodex) {
		if h.Contour == req.Contour {
			return nil, home, fmt.Errorf("contour %s keeps codex in the homes of its accounts, and the map binds none "+
				"to it or to the project thread %s ran in: bind an account of codex there, then resume it", req.Contour, req.Resume)
		}
	}
	return nil, home, fmt.Errorf("contour %s has no codex home — %s names none for it — so the panel has no "+
		"daemon to resume thread %s in", req.Contour, registry.CodexHomesEnv, req.Resume)
}

// codexResume goes on with a thread of codex from the archive: the panel joins
// it in the daemon of its home and holds it, as a thread it started, and gives
// it a free title. Its address stays tied to the tail of its id.
func (e *Executor) codexResume(ctx context.Context, req action.Request) (string, string, error) {
	if err := served(schema.AgentCodex); err != nil {
		return "", "", err
	}
	threadID, base := req.Resume, req.Target
	e.projectMoves.Lock()
	defer e.projectMoves.Unlock()
	dir, err := resumeDirectory(req.ResumeAt)
	if err != nil {
		return "", "", err
	}
	link, home, err := e.resumeLink(req)
	if err != nil {
		return "", "", err
	}
	// A daemon that is down — after a host reboot none is up — is started as
	// an open starts it: the thread goes on only through its home's daemon.
	from := dir
	if from == "" {
		from = link.Home()
	}
	if _, err := e.codexDaemon(ctx, link, from); err != nil {
		return "", "", fmt.Errorf("the codex daemon of %s, which resumes thread %s, is not up: %w", link.Home(), threadID, err)
	}
	name := codex.SessionName(threadID)
	_, live := e.codex.Thread(threadID)
	title := ""
	if !live {
		if base == "" {
			base = name
		}
		title, err = launcher.FreeName(base)
		if err != nil {
			return "", "", err
		}
	}
	var model, effort string
	if req.Codex != nil {
		model, effort = req.Codex.Model, req.Codex.Effort
	}
	cwd, err := link.ResumeWith(ctx, threadID, dir, model, effort)
	if err != nil {
		return "", "", fmt.Errorf("thread %s was not resumed in the codex daemon of %s: %w", name, homeSaid(home), err)
	}
	if title != "" {
		if err := link.Rename(ctx, threadID, title); err != nil {
			return "", name, fmt.Errorf("session %s resumed, but its name was not set: %w", name, err)
		}
	}
	clearSuperseded(threadID)
	return fmt.Sprintf("session %s resumed in the codex daemon of %s, in %s: the panel holds the thread "+
		"until it closes it", name, homeSaid(home), cwd), name, nil
}

// runCodexTerminal starts codex in tmux on a thread, through the launcher in
// a transient unit as claude is: a tmux server started from the executor
// would live in its unit and go down with it.
func (e *Executor) runCodexTerminal(ctx context.Context, p project, home, thread, intentKey string) (launcher.Report, error) {
	bin, err := launcherPath()
	if err != nil {
		return launcher.Report{}, err
	}
	program, err := codexBin()
	if err != nil {
		return launcher.Report{}, err
	}
	// codex in tmux is a session in tmux: the slice alone.
	return e.runInUnit(ctx, bin, launchFlag, "starting codex", hostcfg.Ceilings{}, launcher.Spec{
		Dir: p.Path, Session: p.Session, Launch: p.Launch, IntentKey: intentKey,
		Codex: &launcher.CodexSpec{Thread: thread, Home: home, Bin: program},
	})
}

// codexDaemon makes sure the daemon of a home runs and the link to it is
// connected; it reports whether it started the daemon. A home whose control
// socket takes no connection has no daemon, and the executor starts one in a
// transient unit of its own: started from the executor it would live in the
// executor's unit and its sandbox, and from a session in that session's unit,
// going down with whichever stops first.
func (e *Executor) codexDaemon(ctx context.Context, link *codex.Link, dir string) (bool, error) {
	e.daemons.Lock()
	defer e.daemons.Unlock()
	started := false
	if !link.Up() {
		bin, err := codexBin()
		if err != nil {
			return false, err
		}
		if err := startDaemon(ctx, bin, link.Home(), dir, e.cores, e.tasks); err != nil {
			return false, err
		}
		started = true
		if err := waitUp(ctx, link, bin); err != nil {
			return false, err
		}
	}
	wctx, cancel := context.WithTimeout(ctx, linkWait)
	defer cancel()
	return started, link.Ready(wctx)
}

func startDaemon(ctx context.Context, bin, home, dir, cores, tasks string) error {
	env := cleanEnv(os.Environ())
	cmd := exec.CommandContext(ctx, systemdRunPath(), daemonArgs(env, bin, home, dir, cores, tasks)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		said := shortenLines(strings.TrimSpace(string(out)))
		return fmt.Errorf("the codex daemon of %s was not started (%s app-server daemon start): %w: %s", home, bin, err, said)
	}
	return nil
}

// daemonArgs start `codex app-server daemon start` in a transient unit of its
// own, in the project's directory and with the home named. The command puts
// the daemon in the background and ends; the unit leaves what it started
// running, as the launcher's unit leaves the tmux server, in the agents' slice
// and on the cores the unit is held to: the commands of every thread run in
// the daemon. One daemon holds every thread of its home, so its unit gets the
// slice's memory budget and the task ceiling of one unit.
func daemonArgs(env []string, bin, home, dir, cores, tasks string) []string {
	args := []string{
		"--user",
		"--wait",
		"--collect",
		"--property=KillMode=process",
		"--description=codex app-server daemon of " + home,
		"--working-directory=" + dir,
	}
	args = append(args, inSlice(hostcfg.Ceilings{}, tasks)...)
	args = append(args, affinity(cores)...)
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); passEnv(name) {
			args = append(args, "--setenv="+kv)
		}
	}
	// Codex puts its sandbox's protected directories inside TMPDIR. Keep
	// them out of the manager's shared temporary root, but let a daemon
	// start with the inherited environment when its cache is unavailable.
	if cache, err := os.UserCacheDir(); err == nil {
		tmp := filepath.Join(cache, "codex-tmp")
		if err := os.MkdirAll(tmp, 0o700); err == nil {
			args = append(args, "--setenv=TMPDIR="+tmp)
		}
	}
	return append(args, "--setenv=CODEX_HOME="+home, "--", bin, "app-server", "daemon", "start")
}

// waitUp waits for the control socket of a daemon the executor started to take
// a connection. A socket that does not is most often a program that chose
// another home.
func waitUp(ctx context.Context, link *codex.Link, bin string) error {
	deadline := time.Now().Add(daemonWait)
	for !link.Up() {
		if !time.Now().Before(deadline) {
			return fmt.Errorf("the codex daemon was started, and no control socket in %s took a connection within %s: "+
				"%s may choose its home by itself — name the codex program itself in %s", link.Home(), daemonWait,
				bin, codexEnv)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the codex daemon of %s did not come up: the action ran out of time", link.Home())
		case <-time.After(upPoll):
		}
	}
	return nil
}

// codexBin is the codex program: the one the machine description names, or
// codex from the executor's PATH.
func codexBin() (string, error) {
	if p := os.Getenv(codexEnv); p != "" {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			return "", fmt.Errorf("the machine description starts codex through %s=%s, and that is no program "+
				"on the host — until the path is fixed, codex is not started", codexEnv, p)
		}
		return p, nil
	}
	// Prefer the managed installation to a contour wrapper from PATH.
	managed := filepath.Join(standaloneCodex(), "current", "bin", "codex")
	if info, err := os.Stat(managed); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
		return managed, nil
	}
	path, err := exec.LookPath("codex")
	if err != nil {
		return "", fmt.Errorf("codex not found: not in %s, not in PATH (%s) — the panel calls codex with the PATH "+
			"of its own unit; put the path into %s of the machine description", codexEnv, os.Getenv("PATH"), codexEnv)
	}
	return path, nil
}

// codexClose lets a codex session go: the turn it runs is interrupted, the
// panel leaves the thread, and the tmux session the launcher started codex in
// on it is closed by its exact name. The thread is not archived:
// the daemon unloads it once no client is left, and codex resume brings it
// back.
func (e *Executor) codexClose(ctx context.Context, th codex.Thread) (string, error) {
	interrupted, err := th.Link.Close(ctx, th.ID)
	if err != nil {
		return "", fmt.Errorf("session %s was not closed: %w", th.Name, err)
	}
	detail := fmt.Sprintf("session %s closed: the panel left the thread, and the daemon unloads it once no client "+
		"is left — codex resume brings it back", th.Name)
	if interrupted {
		detail += "; the turn that ran was interrupted"
	}
	closed, err := closeCodexTerminal(ctx, th.ID)
	if err != nil {
		return detail + "; WARNING: codex in tmux was not closed: " + err.Error(), nil
	}
	for _, name := range closed {
		detail += "; tmux session " + name + " closed with codex in it"
	}
	clearSuperseded(th.ID)
	return detail, nil
}

// codexPanes lists the panes of the user's tmux with the command each was
// started with.
const codexPanes = "#{session_name}\t#{pane_start_command}"

// closeCodexTerminal kills the tmux sessions the launcher started codex in on
// a thread, each by its exact name.
func closeCodexTerminal(ctx context.Context, thread string) ([]string, error) {
	out, err := listCodexPanes(ctx)
	if err != nil {
		if noTmuxServer(err) {
			return nil, nil
		}
		return nil, err
	}
	var closed []string
	for _, line := range strings.Split(out, "\n") {
		name, command, ok := strings.Cut(line, "\t")
		if !ok || !launcher.LaunchedCodex(command, thread) || slices.Contains(closed, name) {
			continue
		}
		if _, err := userTmux.run(ctx, "kill-session", "-t", "="+name); err != nil {
			return closed, fmt.Errorf("tmux session %s: %w", name, err)
		}
		closed = append(closed, name)
	}
	return closed, nil
}
