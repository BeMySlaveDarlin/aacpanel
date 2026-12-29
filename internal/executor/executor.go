package executor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/codex"
	"aacpanel/internal/heavy"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
	"aacpanel/internal/observer"
)

// Executor performs the fixed set of allowed host actions.
type Executor struct {
	docker *Docker
	self   string

	sendSignal func(pid int, sig syscall.Signal) error
	poll       time.Duration
	soft       time.Duration

	// restarting holds the sessions a restart is under way for. The close of
	// a restart lets the session stop once more, and whatever asks for a
	// restart at a stop can ask again there: a second restart taken while the
	// first still closes the session would start a second one.
	restarting busy

	// codex holds the links to the codex daemons of the contours.
	codex *codex.Links
	// agyReports drains turn reports spooled by independent agy holder units.
	agyReports *agyReportWatcher

	// keeper keeps the observers and the alarms of the sessions: made once,
	// so the actions that end one reach the keeper that holds it.
	keeper     *observer.Keeper
	keeperOnce sync.Once
	// daemons serialises starting the codex daemons: two News at once would
	// both find no daemon and both start one.
	daemons      sync.Mutex
	updates      sync.Mutex
	projectMoves sync.Mutex

	// cores are the cores every unit the executor starts is held to, as
	// hostcfg.Cores gives them; empty, the system puts the units where it
	// will.
	cores string

	// memory is the budget of the agents: the ceilings of the slice every
	// unit for them lives in, and those of one session on the stream.
	memory hostcfg.Memory
	tasks  string
	heavy  *heavy.Queue

	pluginMgr   *pluginManager
	pluginsOnce sync.Once
}

// busy is a set of names something is under way for.
type busy struct {
	mu sync.Mutex
	on map[string]bool
}

// take marks the name as under way, or reports false when it already is.
func (b *busy) take(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.on[name] {
		return false
	}
	if b.on == nil {
		b.on = map[string]bool{}
	}
	b.on[name] = true
	return true
}

func (b *busy) give(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.on, name)
}

// New creates an Executor for the given Docker client and self container name.
func New(docker *Docker, self string) *Executor {
	return &Executor{docker: docker, self: self}
}

// HoldTo has every unit the executor starts — a session, its window, a
// terminal of the panel, a codex daemon, an observer — run on cores, in the
// form hostcfg.Cores gives them; empty leaves the units to the system.
func (e *Executor) HoldTo(cores string) *Executor {
	e.cores = cores
	return e
}

// HoldMemory has every unit the executor starts for the agents live in their
// slice, and a session on the stream under the ceilings of one; the ceilings
// of the slice itself are SetUpAgentsSlice's.
func (e *Executor) HoldMemory(m hostcfg.Memory) *Executor {
	e.memory = m
	return e
}

// HoldTasks holds every unit the executor starts for the agents to max
// tasks; empty leaves the unit under the slice's ceiling alone.
func (e *Executor) HoldTasks(max string) *Executor {
	e.tasks = max
	return e
}

// Kinds reports the action kinds this executor can perform on this host.
func (e *Executor) Kinds() []action.Kind {
	sessions := sessionsPossible()
	canOpen := launcher.WindowPossible()
	if sessions && canOpen {
		return action.Kinds
	}
	out := make([]action.Kind, 0, len(action.Kinds))
	for _, k := range action.Kinds {
		name := string(k)
		switch {
		case !sessions && strings.HasPrefix(name, "session."):
			continue
		case !sessions && strings.HasPrefix(name, "window."):
			continue
		case !sessions && (k == action.TaskStop || k == action.AgentStop || k == action.ObserverStop ||
			k == action.AlarmCancel):
			continue
		case !sessions && (action.TermKind(k) || k == action.AccountLogin):
			// A sign-in of an account opens a terminal of the panel.
			continue
		case !sessions && k == action.SecretPut:
			// The secret is saved for a session and told to it: with no
			// sessions there is nobody to tell. Removing one needs none.
			continue
		case !canOpen && (k == action.WindowOpen || k == action.TermConsole):
			continue
		}
		out = append(out, k)
	}
	return out
}

// Execute runs one action request and reports what happened.
func (e *Executor) Execute(ctx context.Context, req action.Request) (string, error) {
	if req.Kind == action.AlarmCancel && req.Sleeping {
		if req.Work == nil || req.Conversation == "" {
			return "", fmt.Errorf("a sleeping alarm cancellation needs its id and conversation")
		}
		if err := e.Observers().CancelSleepingAlarm(ctx, req.Conversation, req.Work.ID); err != nil {
			return "", err
		}
		return "the sleeping alarm was reconciled", nil
	}
	if req.Kind == action.SessionMove {
		detail, _, _, err := e.Move(ctx, req)
		return detail, err
	}
	if req.Caller != "" {
		if req.Kind != action.SessionClose && req.Kind != action.SessionAnswer && req.Kind != action.SessionLetter {
			return "", fmt.Errorf("only a child close, answer or letter takes a caller")
		}
		conversation, err := e.checkChild(req.Target, req.Caller)
		if err != nil {
			return "", err
		}
		req.Conversation = conversation
	}
	if req.ParentQuestion != "" {
		return e.parentQuestionLetter(ctx, req)
	}
	if req.Claim != "" && req.From == "" && req.FromPeer == nil {
		return e.claimLetter(ctx, req)
	}
	if req.Report != nil {
		return e.helperReportLetter(ctx, req)
	}
	// A resume of codex or agy names a conversation by its id, and the session
	// it brings up is not there yet to be found by the target.
	if req.Kind == action.SessionResume && req.Agent == action.ResumeCodex {
		detail, _, err := e.codexResume(ctx, req)
		return detail, err
	}
	if req.Kind == action.SessionResume && req.Agent == action.ResumeAgy {
		detail, _, err := e.agyResume(ctx, req)
		return detail, err
	}
	if (req.Kind == action.SessionClose || req.Kind == action.SessionKill) && req.Conversation != "" &&
		!(req.Kind == action.SessionClose && req.Agent == action.ResumeAgy) {
		return e.stopByConversation(ctx, req)
	}
	if sessionTarget(req.Kind) && req.Kind != action.SessionBGAttach && req.Kind != action.SessionBGStop && req.Kind != action.SessionBGAdopt {
		if found, _, err := liveSessionsByName(req.Target); err == nil {
			for _, s := range found {
				if s.Kind == "bg" {
					return "", backgroundReadOnly(req.Target)
				}
			}
		}
	}
	if req.Kind == action.SessionConvert {
		detail, _, _, err := e.Convert(ctx, req)
		return detail, err
	}
	if sessionTarget(req.Kind) && !(req.Kind == action.SessionClose && req.Agent == action.ResumeAgy) {
		stop := req.Kind == action.SessionClose || req.Kind == action.SessionKill
		th, err := e.codexSessionFor(req.Target, stop)
		if err != nil {
			return "", err
		}
		if th != nil {
			if req.Sleeping {
				return "", fmt.Errorf("Codex threads do not sleep")
			}
			return e.codexAction(ctx, *th, req)
		}
		sum, err := e.agySession(req.Target)
		if err != nil {
			return "", err
		}
		if sum != nil {
			return e.agyAction(ctx, *sum, req)
		}
		ts, err := e.agyTmuxSession(req.Target)
		if err != nil {
			return "", err
		}
		if ts != nil {
			return e.agyTmuxAction(ctx, *ts, req)
		}
	}
	switch req.Kind {
	case action.TaskSummary:
		return e.taskSummary(ctx, req)
	case action.CodexUpdate, action.ClaudeUpdate:
		return e.updateAgent(ctx, req)
	case action.ContainerStart, action.ContainerStop, action.ContainerRestart:
		return e.container(ctx, req)
	case action.StackUp:
		return e.stackUp(ctx, req.Target)
	case action.StackDown:
		return e.stackDown(ctx, req.Target)
	case action.SessionBGAttach, action.SessionBGStop, action.SessionBGAdopt:
		return e.backgroundAction(ctx, req)
	case action.SessionOpen:
		detail, _, err := e.sessionOpen(ctx, req)
		return detail, err
	case action.SessionResume:
		return e.sessionResume(ctx, req)
	case action.SessionClose:
		if req.Agent == action.ResumeAgy {
			if req.Caller != "" {
				return "", fmt.Errorf("only a person from the panel can close an outside Gemini session")
			}
			if req.Sleeping {
				return "", fmt.Errorf("outside Gemini sessions do not sleep")
			}
			return e.agyOutsideClose(ctx, req.Target, req.Conversation)
		}
		return e.sessionClose(ctx, req.Target, req.Conversation, req.Sleeping)
	case action.SessionFreeze, action.SessionThaw:
		return e.sessionSleep(ctx, req.Target, req.Conversation, req.Kind == action.SessionFreeze)
	case action.SessionRestart, action.SessionReset:
		detail, _, err := e.Restart(ctx, req)
		return detail, err
	case action.SessionSend:
		if req.Asked != "" {
			return "", fmt.Errorf("%s is no codex session: only codex asks a question it does not wait for", req.Target)
		}
		return e.sessionSend(ctx, req.Target, req.Text, req.MessageID, req.Origin)
	case action.SessionLetter:
		return e.sessionLetter(ctx, req.Target, req.From, req.FromCodex, req.FromPeer, req.Text)
	case action.SessionUnqueue:
		return e.sessionUnqueue(ctx, req.Target, req.MessageID)
	case action.SessionAnswer:
		return e.sessionAnswer(ctx, req.Target, req.Answer)
	case action.SessionDismiss:
		return e.sessionDismiss(ctx, req.Target, req.Answer)
	case action.SessionKill:
		return e.sessionKill(ctx, req.Target)
	case action.SessionStop:
		return e.sessionStop(ctx, req.Target)
	case action.SessionBackground:
		return e.sessionBackground(ctx, req.Target, req.Use)
	case action.SessionEscape:
		return e.sessionEscape(ctx, req.Target)
	case action.SessionFile:
		return e.sessionFile(ctx, req.Target, req.Text, req.Files)
	case action.SessionCommand:
		return e.sessionCommand(ctx, req.Target, req.Command)
	case action.SessionShell:
		return e.sessionShell(ctx, req.Target, req.Text, req.MessageID)
	case action.SessionPermit:
		return e.sessionPermit(ctx, req.Target, req.Permit)
	case action.SessionSwitch:
		return e.sessionSwitch(ctx, req.Target, req.Switch, req.Project)
	case action.SessionSet:
		return e.sessionSet(ctx, req.Target, req.Setting)
	case action.SessionMcp:
		return e.sessionMcp(ctx, req.Target, req.Mcp)
	case action.SessionRename:
		return e.sessionRename(ctx, req.Target, req.Rename)
	case action.SessionIntent:
		return e.sessionIntent(req.Target, req.Intents)
	case action.SessionPin:
		return e.sessionPin(req.Target, *req.Pin)
	case action.SessionRole:
		return e.sessionRole(req.Target, *req.Role)
	case action.SessionChecklist:
		return e.sessionChecklist(req.Target, req.ChecklistEdit)
	case action.SessionRemote:
		return e.sessionRemote(ctx, req.Target, *req.Remote)
	case action.SessionParent:
		return e.sessionParent(req.Target, req.Parent)
	case action.SessionDetach:
		return e.sessionDetach(req.Target)
	case action.TaskStop:
		return e.taskStop(ctx, req.Target, req.Work)
	case action.AgentStop:
		return e.agentStop(ctx, req.Target, req.Work)
	case action.ObserverStop, action.AlarmCancel:
		s, err := findOneLiveSession(req.Target)
		if err != nil {
			return "", err
		}
		if req.Kind == action.AlarmCancel {
			return e.alarmCancel(ctx, s.Name, s.SessionID, req.Work)
		}
		return e.observerStop(ctx, s.Name, s.SessionID, req.Work)
	case action.WindowOpen:
		return e.windowOpen(ctx, req.Target)
	case action.WindowClose:
		return e.windowClose(ctx, req.Target)
	case action.ProjectCreate:
		return projectCreate(req.Target)
	case action.ProjectMove:
		return e.projectMove(ctx, req)
	case action.AccountMake, action.AccountDrop, action.AccountGuard:
		return accountHome(ctx, req)
	case action.AccountLogin:
		return e.accountLogin(ctx, req)
	case action.AccountToken, action.AccountUntoken:
		return accountToken(req)
	case action.TermStart:
		return e.termStart(ctx, req.Target, req.Place, req.TermCommand)
	case action.TermPeek:
		return e.termPeek(ctx, req.Target, req.Log, req.Capture)
	case action.TermClose:
		return e.termClose(ctx, req.Target)
	case action.TmuxClose:
		return e.tmuxClose(ctx, req.Target)
	case action.TermRename:
		return e.termRename(ctx, req.Target, req.Rename)
	case action.TermConsole:
		return e.termConsole(ctx, req.Target)
	case action.SecretPut:
		return e.secretPut(ctx, req.Target, req.Secret)
	case action.SecretDrop:
		return secretDrop(req.Target)
	case action.PluginAction:
		detail, _, err := e.RunPluginAction(ctx, req)
		return detail, err
	default:
		return "", fmt.Errorf("action %s is not supported by the executor", req.Kind)
	}
}

func (e *Executor) container(ctx context.Context, req action.Request) (string, error) {
	list, err := e.docker.List(ctx)
	if err != nil {
		return "", err
	}

	target, err := find(list, req.Target)
	if err != nil {
		return "", err
	}
	if err := e.allowed(req.Kind, target); err != nil {
		return "", err
	}

	switch req.Kind {
	case action.CodexUpdate, action.ClaudeUpdate:
		return e.updateAgent(ctx, req)
	case action.ContainerStart:
		if target.Running() {
			return "already running", nil
		}
		if err := e.docker.Start(ctx, target.ID); err != nil {
			return "", err
		}
		return "started " + target.Name, nil

	case action.ContainerStop:
		if !target.Running() {
			return "already stopped", nil
		}
		if err := e.docker.Stop(ctx, target.ID); err != nil {
			return "", err
		}
		return "stopped " + target.Name, nil

	default:
		if err := e.docker.Restart(ctx, target.ID); err != nil {
			return "", err
		}
		return "restarted " + target.Name, nil
	}
}

func (e *Executor) allowed(kind action.Kind, target Container) error {
	if e.self == "" || target.Name != e.self {
		return nil
	}
	if kind == action.ContainerStart {
		return nil
	}
	return fmt.Errorf(
		"%s is the panel's own container: %s is not performed from here, otherwise there would be "+
			"nobody left to report the result. From the host: docker %s %s",
		target.Name, kind, verb(kind), target.Name)
}

func verb(kind action.Kind) string {
	switch kind {
	case action.ContainerStop:
		return "stop"
	case action.ContainerRestart:
		return "restart"
	default:
		return "start"
	}
}

func find(list []Container, name string) (Container, error) {
	for _, c := range list {
		if c.Name == name {
			return c, nil
		}
	}
	return Container{}, fmt.Errorf("docker knows no container %q — neither running nor stopped", name)
}

func (e *Executor) stackUp(ctx context.Context, project string) (string, error) {
	list, err := e.docker.List(ctx)
	if err != nil {
		return "", err
	}

	var stack []Container
	for _, c := range list {
		if c.Project == project {
			stack = append(stack, c)
		}
	}
	if len(stack) == 0 {
		return "", fmt.Errorf("there is no stack %q: not a single container with the compose label %s=%s", project, labelProject, project)
	}

	var started, failed []string
	for _, c := range order(stack) {
		if c.Running() {
			continue
		}
		if err := e.docker.Start(ctx, c.ID); err != nil {
			failed = append(failed, fmt.Sprintf("%s (%v)", c.Name, err))
			continue
		}
		started = append(started, c.Name)
	}

	switch {
	case len(failed) > 0 && len(started) == 0:
		return "", fmt.Errorf("not a single container of stack %s started: %s", project, strings.Join(failed, "; "))
	case len(failed) > 0:
		return "", fmt.Errorf("started %s, failed to start %s", strings.Join(started, ", "), strings.Join(failed, "; "))
	case len(started) == 0:
		return "the whole stack is already running", nil
	default:
		return "started: " + strings.Join(started, ", "), nil
	}
}

func (e *Executor) stackDown(ctx context.Context, project string) (string, error) {
	list, err := e.docker.List(ctx)
	if err != nil {
		return "", err
	}

	var stack []Container
	for _, c := range list {
		if c.Project == project {
			stack = append(stack, c)
		}
	}
	if len(stack) == 0 {
		return "", fmt.Errorf("there is no stack %q: not a single container with the compose label %s=%s", project, labelProject, project)
	}

	if e.self != "" {
		for _, c := range stack {
			if c.Name == e.self {
				return "", fmt.Errorf(
					"stack %s holds %s itself: shutting it down would leave the panel unable to write this to "+
						"the log or to bring the stack back — the database and the access to docker go down "+
						"with it. From the host: docker compose -p %s stop",
					project, c.Name, project)
			}
		}
	}

	down := layers(stack)
	slices.Reverse(down)

	var stopped, failed []string
	var ranOut []string
	for i, layer := range down {
		if ctx.Err() != nil {
			for _, rest := range down[i:] {
				for _, c := range rest {
					if c.Running() {
						ranOut = append(ranOut, c.Name)
					}
				}
			}
			break
		}

		ok, bad, late := e.stopLayer(ctx, layer)
		stopped = append(stopped, ok...)
		failed = append(failed, bad...)
		ranOut = append(ranOut, late...)
		if len(late) > 0 {
			for _, rest := range down[i+1:] {
				for _, c := range rest {
					if c.Running() {
						ranOut = append(ranOut, c.Name)
					}
				}
			}
			break
		}
	}

	if len(ranOut) > 0 {
		return "", fmt.Errorf("there was not enough time for the whole stack %s: stopped %s, still up %s — repeat the action",
			project, listOr(stopped, "nothing"), strings.Join(ranOut, ", "))
	}
	switch {
	case len(failed) > 0 && len(stopped) == 0:
		return "", fmt.Errorf("not a single container of stack %s stopped: %s", project, strings.Join(failed, "; "))
	case len(failed) > 0:
		return "", fmt.Errorf("stopped %s, still running %s", strings.Join(stopped, ", "), strings.Join(failed, "; "))
	case len(stopped) == 0:
		return "the whole stack is already stopped", nil
	default:
		return "stopped: " + strings.Join(stopped, ", "), nil
	}
}

const atOnce = 8

func (e *Executor) stopLayer(ctx context.Context, layer []Container) (stopped, failed, ranOut []string) {
	type outcome struct {
		name string
		err  error
	}
	results := make([]*outcome, len(layer))

	var wg sync.WaitGroup
	slots := make(chan struct{}, atOnce)
	for i, c := range layer {
		if !c.Running() {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = &outcome{name: c.Name, err: e.docker.Stop(ctx, c.ID)}
		}()
	}
	wg.Wait()

	for _, r := range results {
		if r == nil {
			continue
		}
		switch {
		case r.err == nil:
			stopped = append(stopped, r.name)
		case errors.Is(r.err, context.Canceled), errors.Is(r.err, context.DeadlineExceeded):
			ranOut = append(ranOut, r.name)
		default:
			failed = append(failed, fmt.Sprintf("%s (%v)", r.name, r.err))
		}
	}
	return stopped, failed, ranOut
}

func listOr(names []string, empty string) string {
	if len(names) == 0 {
		return empty
	}
	return strings.Join(names, ", ")
}

func order(stack []Container) []Container {
	var out []Container
	for _, layer := range layers(stack) {
		out = append(out, layer...)
	}
	return out
}

func layers(stack []Container) [][]Container {
	byService := map[string]Container{}
	for _, c := range stack {
		if c.Service != "" {
			byService[c.Service] = c
		}
	}

	placed := map[string]bool{}
	var out [][]Container
	done := 0

	rest := append([]Container(nil), stack...)
	sort.Slice(rest, func(i, j int) bool { return rest[i].Name < rest[j].Name })

	for done < len(rest) {
		var layer []Container
		for _, c := range rest {
			if !placed[c.Name] && ready(c, byService, placed) {
				layer = append(layer, c)
			}
		}
		if len(layer) == 0 {
			for _, c := range rest {
				if !placed[c.Name] {
					layer = append(layer, c)
				}
			}
		}
		for _, c := range layer {
			placed[c.Name] = true
		}
		done += len(layer)
		out = append(out, layer)
	}
	return out
}

func ready(c Container, byService map[string]Container, placed map[string]bool) bool {
	for _, dep := range c.DependsOn {
		other, ok := byService[dep]
		if !ok {
			continue
		}
		if !placed[other.Name] {
			return false
		}
	}
	return true
}
