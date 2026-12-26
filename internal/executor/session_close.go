package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/launcher"
	"aacpanel/internal/observer"
	"aacpanel/internal/stream"
)

var (
	softWait  = 15 * time.Second
	pollEvery = time.Second
)

type agentProc struct {
	Session string
	Agent   int
	Konsole int
	Dir     string
	// Home marks the host's main session: the one running in the home
	// directory. Where several run there, it is the one under the name the
	// host gives its main session, and the others are sessions like any other;
	// a lone one is the main session whatever its name.
	Home bool
}

// sessionClose ends a session the gentle way. A session closing itself names
// its conversation, and the close goes ahead only while the session still
// runs it: a late repeat of the call would otherwise close a session brought
// up under the name since.
func (e *Executor) sessionClose(ctx context.Context, target, conversation string, sleeping bool) (detail string, err error) {
	p, err := e.findAgent(target)
	if err != nil {
		return "", err
	}
	if conversation != "" {
		if err := runsConversation(target, conversation, "close"); err != nil {
			return "", err
		}
		key, err := processOwnerKey(p.Agent)
		if err != nil {
			return "", err
		}
		if err := stream.KeepOpenedConversation(key, conversation); err != nil {
			return "", fmt.Errorf("the closing session's opening could not be saved: %w", err)
		}
	}
	if sleeping {
		start, present := procStart(p.Agent)
		if !present {
			return "", fmt.Errorf("the process of session %s is gone", target)
		}
		owner := observer.Owner{Session: target, Conversation: conversation, PID: p.Agent, Start: start}
		defer func() {
			if err != nil {
				err = errors.Join(err, e.Observers().SetAlarmsSleeping(owner, false))
			}
		}()
		if err = e.Observers().SetAlarmsSleeping(owner, true); err != nil {
			return "", err
		}
	}
	if s, err := findOneLiveSession(target); err == nil {
		detail, err = e.closeClaudeSession(ctx, s, p, true, !sleeping)
		if err == nil {
			if !sleeping {
				stream.ClearPending(s.SessionID)
			}
			clearSuperseded(s.SessionID)
		}
		return detail, err
	}
	detail, err = e.closeAgent(ctx, p)
	if err == nil && conversation != "" {
		if !sleeping {
			stream.ClearPending(conversation)
		}
		clearSuperseded(conversation)
	}
	return detail, err
}

func (e *Executor) sessionCloseLive(ctx context.Context, s liveSession, p agentProc, conversation string, sleeping bool) (detail string, err error) {
	if p.Home && !isSupersededProcess(s.SessionID, s.PID) {
		return "", homeCloseRefusal(p.Session)
	}
	if conversation != "" {
		if s.SessionID != conversation {
			return "", fmt.Errorf("session %s runs conversation %s, not %s: a close closes only the conversation it names",
				s.Name, s.SessionID, conversation)
		}
		key, err := processOwnerKey(p.Agent)
		if err != nil {
			return "", err
		}
		if err := stream.KeepOpenedConversation(key, conversation); err != nil {
			return "", fmt.Errorf("the closing session's opening could not be saved: %w", err)
		}
	}
	if sleeping {
		start, present := procStart(p.Agent)
		if !present {
			return "", fmt.Errorf("the process of session %s is gone", s.Name)
		}
		owner := observer.Owner{Session: s.Name, Conversation: conversation, PID: p.Agent, Start: start}
		defer func() {
			if err != nil {
				err = errors.Join(err, e.Observers().SetAlarmsSleeping(owner, false))
			}
		}()
		if err = e.Observers().SetAlarmsSleeping(owner, true); err != nil {
			return "", err
		}
	}
	detail, err = e.closeClaudeSession(ctx, s, p, true, !sleeping)
	if err == nil {
		if !sleeping {
			stream.ClearPending(s.SessionID)
		}
		clearSuperseded(s.SessionID)
	}
	return detail, err
}

func (e *Executor) closeClaudeSession(ctx context.Context, s liveSession, proc agentProc, gentle, dropPending bool) (string, error) {
	if onStream(s) {
		if streamFrozen(s) {
			if _, err := e.sessionSleepLive(ctx, s, s.SessionID, false); err != nil {
				return "", err
			}
		}
		if gentle {
			return e.closeGently(ctx, s, proc, true, dropPending)
		}
	}
	return e.closeAgent(ctx, proc)
}

// sessionRestart ends a session the gentle way and starts a new one in the
// same place, with an empty context or, where resume names the conversation
// the session runs, going on with it. The panel names the project the session
// belongs to, with its launch parameters from the map and the message after a
// restart as its first one: a project session started without them would come
// up in another setup — the console instead of the feed, another model,
// possibly another account. Without a project only the host's main session is
// restarted, since its launch is fixed: the home directory, the same name.
// A session restarting itself names its conversation, and the restart goes
// ahead only while the session still runs it: a late repeat of the call would
// otherwise close the session an earlier restart brought up under the name.
// The request's text is the session's own next message, for a continued
// conversation or for a fresh start after readiness. It wins over saved messages.
func (e *Executor) sessionRestart(ctx context.Context, req action.Request) (detail string, ownership *action.OwnerTransfer, err error) {
	target, resume := req.Target, req.Resume
	p, err := e.lookupAgent(target)
	if err != nil {
		return "", nil, err
	}
	for _, named := range []string{resume, req.Conversation} {
		if named == "" {
			continue
		}
		if err := runsConversation(target, named, "restart"); err != nil {
			return "", nil, err
		}
	}
	if req.Project != nil {
		return e.restartFromMap(ctx, target, p, req.Project, resume, req.Text, req.Anyway, req.Clean)
	}
	if !p.Home && !e.inMainHomeDir(p.Dir, p.Session) {
		return "", nil, fmt.Errorf(
			"session %s runs in %s, not in the home directory: a restart from scratch is for the host's "+
				"main session only. Other sessions are closed here and opened again from the projects map, "+
				"which carries their launch parameters",
			p.Session, p.Dir)
	}

	home := homeProject(p.Dir, p.Session)
	home.IntentKey = restartIntentKey(req.Text)
	if req.Clean {
		home.IntentKey = ""
	}
	if home.Launch, err = restartOpening(home.Launch, req.Text, req.Clean); err != nil {
		return "", nil, err
	}
	var from string
	var tmux bool
	var (
		wasBusy    bool
		activeStep string
		lostWork   []string
	)
	if s, err := findOneLiveSession(target); err == nil {
		from = s.SessionID
		tmux = !onStream(s)
		if !tmux && resume != "" && req.Text == "" && !req.Clean {
			if st, stErr := streamState(ctx, s); stErr == nil && st.Busy && len(st.Pending) == 0 {
				wasBusy = true
				activeStep = activeChecklistStep(placeOf(s), s.Name)
				lostWork = streamWorkNames(st)
			}
		}
	}
	owner := openerOf(p.Agent)
	var handoff func(context.Context, bool) error
	if resume != "" {
		if start, ok := procStart(p.Agent); ok {
			handoff, err = e.beginRestartHandoff(observer.Owner{
				Session: target, Conversation: resume, PID: p.Agent, Start: start, Tmux: tmux,
			})
			if err != nil {
				return "", nil, err
			}
		}
	}
	started := false
	defer func() {
		if handoff != nil {
			err = errors.Join(err, handoff(context.WithoutCancel(ctx), started))
		}
	}()
	closed, err := e.closeAgent(ctx, p)
	if err != nil {
		return "", nil, fmt.Errorf("the restart stopped at closing, nothing was started: %w", err)
	}
	if wasBusy {
		home.IntentKey = ""
		if home.Launch, err = goingOnLaunch(home.Launch, restartContinuation(activeStep, lostWork)); err != nil {
			return "", nil, fmt.Errorf("%s; the continuation message was not prepared: %w", closed, err)
		}
	}

	if resume == "" && !tmux && from != "" {
		home.PendingFrom = from
	}
	rep, err := e.runLauncher(ctx, home, resume)
	if err != nil {
		return "", nil, fmt.Errorf("%s; the new session did not start: %w", closed, err)
	}
	started = true
	suffix, ownership := passChildren(from, rep)
	return closed + "; " + describeConsole(rep) + restartedWith(resume, "") + suffix, ownership, keepOwner(rep, owner)
}

// runsConversation refuses a restart or a close, as act names it, that names
// a conversation other than the one the session runs: going on with it would
// close one conversation and bring up another in its place, and a restart or
// a close asked for by it would close a session that conversation is no
// longer in.
func runsConversation(target, conversation, act string) error {
	s, err := findOneLiveSession(target)
	if err != nil {
		return fmt.Errorf("the conversation of session %s is not known, so the %s cannot tell it is %s: %w",
			target, act, conversation, err)
	}
	if s.SessionID != conversation {
		return fmt.Errorf("session %s runs conversation %s, not %s: a %s closes only the conversation "+
			"it names", target, s.SessionID, conversation, act)
	}
	return nil
}

// restartedWith says what the new session started with.
func restartedWith(resume, more string) string {
	if resume != "" {
		return ", going on with conversation " + resume + more
	}
	return " with an empty context" + more
}

func (e *Executor) restartFromMap(ctx context.Context, target string, p agentProc, want *action.Project, resume, intent string, anyway, clean bool) (detail string, ownership *action.OwnerTransfer, err error) {
	next, err := chooseProject(target, want)
	if err != nil {
		return "", nil, err
	}
	next.Parent = keptParent(p.Agent, next.Parent)
	s, err := findOneLiveSession(target)
	held := err == nil && onStream(s)
	var from string
	if err == nil {
		from = s.SessionID
	}
	var closed, afresh string
	var (
		preBusy    bool
		activeStep string
		lostWork   []string
	)
	// A conversation on the stream nobody has said a word in has no
	// transcript to go on with: the session starts anew rather than close and
	// bring nothing up.
	if held && resume != "" {
		if st, stErr := streamState(ctx, s); stErr == nil {
			if !st.Said {
				resume, afresh = "", "; nothing had been said in the conversation, so it started anew"
				intent = ""
			} else if intent == "" && !clean {
				preBusy = st.Busy && len(st.Pending) == 0
				activeStep = activeChecklistStep(placeOf(s), s.Name)
				lostWork = streamWorkNames(st)
			}
		}
	}
	next.IntentKey = restartIntentKey(intent)
	if clean {
		next.IntentKey = ""
	}
	if next.Launch, err = restartOpening(next.Launch, intent, clean); err != nil {
		return "", nil, err
	}
	owner := openerOf(p.Agent)
	var handoff func(context.Context, bool) error
	if resume != "" {
		if start, ok := procStart(p.Agent); ok {
			handoff, err = e.beginRestartHandoff(observer.Owner{
				Session: target, Conversation: resume, PID: p.Agent, Start: start, Tmux: !held,
			})
			if err != nil {
				return "", nil, err
			}
		}
	}
	started := false
	defer func() {
		if handoff != nil {
			err = errors.Join(err, handoff(context.WithoutCancel(ctx), started))
		}
	}()
	var closeWasBusy *bool
	if held && !anyway {
		closed, closeWasBusy, err = e.closeGentlyBusy(ctx, s, p, true, false)
	} else {
		closed, err = e.closeAgent(ctx, p)
	}
	if err != nil {
		return "", nil, fmt.Errorf("the restart stopped at closing, nothing was started: %w", err)
	}
	wasBusy := preBusy
	if closeWasBusy != nil {
		wasBusy = *closeWasBusy
	}
	if resume != "" && intent == "" && !clean && wasBusy {
		next.IntentKey = ""
		if next.Launch, err = goingOnLaunch(next.Launch, restartContinuation(activeStep, lostWork)); err != nil {
			return "", nil, fmt.Errorf("%s; the continuation message was not prepared: %w", closed, err)
		}
	}
	if resume == "" && held && from != "" {
		next.PendingFrom = from
	}
	rep, err := e.runLauncher(ctx, next, resume)
	if err != nil {
		return "", nil, fmt.Errorf("%s; the new session did not start: %w", closed, err)
	}
	started = true
	suffix, ownership := passChildren(from, rep)
	return closed + "; " + describeConsole(rep) + restartedWith(resume, " and the project's parameters") + afresh + suffix, ownership, keepOwner(rep, owner)
}

// openerOf reads the opening record of a session about to be restarted. The
// record only follows the session to its replacement, so a process that can no
// longer be identified restarts without one rather than refusing the restart.
func openerOf(pid int) stream.SessionOwner {
	key, err := processOwnerKey(pid)
	if err != nil {
		return stream.SessionOwner{}
	}
	return stream.OwnerOf(key)
}

// passChildren hands the sessions a restarted session had opened to the
// conversation it came back with. A restart anew runs a new conversation, and
// the children recorded under the old one would no longer be its own: it could
// not close them, and their reports would go nowhere. A tmux session names no
// conversation at its start, and its children stay where they were.
func passChildren(from string, rep launcher.Report) (string, *action.OwnerTransfer) {
	ownership, err := stream.PassOwners(from, stream.SessionOwner{Name: rep.Session, Conversation: rep.Conversation})
	if err != nil {
		return "; the sessions it had opened stay with its previous conversation: " + err.Error(), ownership
	}
	return "", ownership
}

// Clean restarts ignore the saved message as well as the inherited one.
func restartOpening(raw json.RawMessage, intent string, clean bool) (json.RawMessage, error) {
	if !clean {
		return goingOnLaunch(raw, intent)
	}
	launch := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &launch); err != nil {
			return nil, err
		}
	}
	launch["intent"] = ""
	return json.Marshal(launch)
}

// goingOnLaunch carries the session's next message as an ordinary opening
// message: a terminal argument or the first message after the stream handshake.
// With no message, the launch keeps the map's restart message.
func goingOnLaunch(raw json.RawMessage, intent string) (json.RawMessage, error) {
	if intent == "" {
		return raw, nil
	}
	launch := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &launch); err != nil {
			return nil, fmt.Errorf("the launch parameters of the project were not read, nothing was closed: %w", err)
		}
	}
	launch["intent"] = intent
	return json.Marshal(launch)
}

// closeAgent ends a session with a signal and waits for its transcript. A
// tmux session the launcher started goes with it, or under remain-on-exit the
// terminal would hang there empty. Any other loses only claude: one typed into
// a shell — of the person's own tmux session or of a terminal of the panel —
// leaves the shell where it was, since the session is the person's.
func (e *Executor) closeAgent(ctx context.Context, p agentProc) (string, error) {
	var launched tmuxPane
	if pane, err := tmuxPaneFor(ctx, p.Agent); err == nil && pane.launched(ctx) {
		launched = pane
	}

	if p.Konsole > 0 {
		_ = e.signal(p.Konsole, syscall.SIGTERM)
	}
	if err := e.signal(p.Agent, syscall.SIGTERM); err != nil {
		return "", fmt.Errorf("could not send TERM to agent %d of session %s: %w", p.Agent, p.Session, err)
	}

	if e.waitGone(ctx, p.Agent, e.softWait()) {
		_ = launched.killSession(ctx)
		return fmt.Sprintf("session %s closed gracefully, the transcript is complete", p.Session), nil
	}
	return "", fmt.Errorf(
		"session %s did not close within %s: agent %d is still alive. "+
			"Only kill -9 is left — it can leave the transcript incomplete, and /resume will not bring it back",
		p.Session, e.softWait(), p.Agent)
}

func (e *Executor) sessionKill(ctx context.Context, target string) (string, error) {
	p, err := e.findAgent(target)
	if err != nil {
		return "", err
	}
	var conv string
	if s, lerr := findOneLiveSession(target); lerr == nil {
		conv = s.SessionID
	}
	detail, err := e.killAgentProc(ctx, p)
	if err == nil && conv != "" {
		stream.ClearPending(conv)
	}
	return detail, err
}

func (e *Executor) killAgentProc(ctx context.Context, p agentProc) (string, error) {
	if p.Konsole > 0 {
		_ = e.signal(p.Konsole, syscall.SIGKILL)
	}
	if err := e.signal(p.Agent, syscall.SIGKILL); err != nil {
		return "", fmt.Errorf("could not send KILL to agent %d of session %s: %w", p.Agent, p.Session, err)
	}
	if e.waitGone(ctx, p.Agent, 5*time.Second) {
		return fmt.Sprintf("session %s killed; the transcript may have stayed incomplete", p.Session), nil
	}
	return "", fmt.Errorf("session %s: agent %d survived KILL — look on the host", p.Session, p.Agent)
}

func (e *Executor) lookupAgentPID(pid int, target, conv string) (agentProc, error) {
	if isAncestor(pid) {
		return agentProc{}, fmt.Errorf(
			"session %s is the one the executor itself runs in: closing it would leave it unable to report the result",
			target)
	}
	dir := procCwd(pid)
	if dir == "" {
		dir = sessionFileCwd(pid)
	}
	return agentProc{
		Session: target, Agent: pid, Konsole: konsoleOf(pid), Dir: dir,
		Home: e.isMainHome(dir, target, "", isHelperPID(pid, conv)),
	}, nil
}

func (e *Executor) waitGone(ctx context.Context, pid int, limit time.Duration) bool {
	// A process that has ended stays in the table until its parent collects
	// it, and a signal still finds it there: the parent of an agent is a tmux
	// server or a holder, and a busy one collects late. It is gone all the
	// same — it wrote what it had to write before it ended.
	alive := func() bool { return e.signal(pid, 0) == nil && !exited(pid) }

	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if !alive() {
			return true
		}
		select {
		case <-ctx.Done():
			return !alive()
		case <-time.After(e.pollEvery()):
		}
	}
	return !alive()
}

func (e *Executor) signal(pid int, sig syscall.Signal) error {
	if sig != 0 && isAncestor(pid) {
		return fmt.Errorf("refusing to send %v to process %d: it is the executor itself or its ancestor", sig, pid)
	}
	if e.sendSignal != nil {
		return e.sendSignal(pid, sig)
	}
	return syscall.Kill(pid, sig)
}

func (e *Executor) softWait() time.Duration {
	if e.soft > 0 {
		return e.soft
	}
	return softWait
}

func (e *Executor) pollEvery() time.Duration {
	if e.poll > 0 {
		return e.poll
	}
	return pollEvery
}

// findAgent finds a live session by name for the actions that end it. The
// host's main session is not among them: the panel does not close it, just as
// it does not stop its own container.
func (e *Executor) findAgent(target string) (agentProc, error) {
	p, err := e.lookupAgent(target)
	if err != nil {
		return agentProc{}, err
	}
	if p.Home {
		return agentProc{}, homeCloseRefusal(p.Session)
	}
	return p, nil
}

func (e *Executor) lookupAgent(target string) (agentProc, error) {
	if found, _, err := liveSessionsByName(target); err == nil {
		for _, s := range found {
			if s.Kind == "bg" {
				return agentProc{}, backgroundReadOnly(target)
			}
		}
	}
	if strings.TrimSpace(target) == "" {
		return agentProc{}, fmt.Errorf("the session name is empty")
	}

	pids, err := claudePIDs()
	if err != nil {
		return agentProc{}, err
	}

	var known []string
	for _, pid := range pids {
		name, ok := sessionName(pid)
		if !ok {
			continue
		}
		known = append(known, name)
		if name != target {
			continue
		}

		dir := procCwd(pid)
		if dir == "" {
			dir = sessionFileCwd(pid)
		}
		if isAncestor(pid) {
			return agentProc{}, fmt.Errorf(
				"session %s is the one the executor itself runs in: closing it would leave it unable to report the result",
				name)
		}
		return agentProc{
			Session: name, Agent: pid, Konsole: konsoleOf(pid), Dir: dir,
			Home: e.isMainHome(dir, name, "", isHelperPID(pid, "")),
		}, nil
	}

	if len(known) == 0 {
		return agentProc{}, fmt.Errorf("there is no session %q: not a single named claude session is running", target)
	}
	return agentProc{}, fmt.Errorf("there is no session %q among the running ones: %s", target, strings.Join(known, ", "))
}

func homeCloseRefusal(name string) error {
	return fmt.Errorf(
		"session %s runs in the home directory — it is the host's main session, and it is not closed from here",
		name)
}

func isHelperID(id string) bool {
	return id != "" && stream.OwnerOf(id).Conversation != ""
}

func isHelperPID(pid int, conv string) bool {
	if isHelperID(conv) {
		return true
	}
	if key, err := processOwnerKey(pid); err == nil && stream.OwnerOf(key).Conversation != "" {
		return true
	}
	return false
}

func isHelperAgyTmux(ts agyTmux) bool {
	return isHelperID(ts.SessionID) || isHelperPID(ts.PID, ts.SessionID)
}

func (e *Executor) checkCloseHome(dir, name, title string, helper, superseded bool) error {
	if superseded || !e.isMainHome(dir, name, title, helper) {
		return nil
	}
	return homeCloseRefusal(name)
}

// isMainHome says whether a live session running in dir is the host's main
// session. Helpers opened via session_open never claim the mark.
func (e *Executor) isMainHome(dir, name, title string, helper bool) bool {
	if helper {
		return false
	}
	return e.inMainHomeDir(dir, name, title)
}

// inMainHomeDir reports whether dir matches $HOME and name (or title for a
// Codex thread) is the main session there, without excluding helpers so a
// restart of an owned session running in $HOME still succeeds.
func (e *Executor) inMainHomeDir(dir, name string, titles ...string) bool {
	home, err := os.UserHomeDir()
	home = strings.TrimRight(home, "/")
	if err != nil || home == "" || strings.TrimRight(dir, "/") != home {
		return false
	}
	title := ""
	if len(titles) > 0 {
		title = titles[0]
	}
	return e.mainAtHome(home, name, title)
}

// mainAtHome says whether the non-helper session called name (or title for a
// Codex thread), running in home, is the host's main session: it is unless
// another live non-helper session in home across any agent goes by the name
// the host gives its main session.
func (e *Executor) mainAtHome(home, name, title string) bool {
	main := homeSessionName()
	if main == "" || strings.EqualFold(name, main) || (title != "" && strings.EqualFold(title, main)) {
		return true
	}
	if pids, err := claudePIDs(); err == nil {
		for _, pid := range pids {
			other, ok := sessionName(pid)
			if !ok || !strings.EqualFold(other, main) || isHelperPID(pid, "") {
				continue
			}
			dir := procCwd(pid)
			if dir == "" {
				dir = sessionFileCwd(pid)
			}
			if strings.TrimRight(dir, "/") == home {
				return false
			}
		}
	}
	for _, th := range e.codex.All() {
		otherTitle := th.Link.Title(th.ID)
		if !strings.EqualFold(th.Name, main) && (otherTitle == "" || !strings.EqualFold(otherTitle, main)) {
			continue
		}
		if isHelperID(th.ID) {
			continue
		}
		if strings.TrimRight(th.Link.Directory(th.ID), "/") == home {
			return false
		}
	}
	for _, sum := range agy.List() {
		if !strings.EqualFold(sum.Name, main) || isHelperID(sum.SessionID) {
			continue
		}
		if strings.TrimRight(sum.CWD, "/") == home {
			return false
		}
	}
	for _, ts := range allAgyTmuxSessions() {
		if !strings.EqualFold(ts.Name, main) || isHelperAgyTmux(ts) {
			continue
		}
		if strings.TrimRight(ts.CWD, "/") == home {
			return false
		}
	}
	return true
}

// sessionFileCwd is the working directory claude wrote into the file of its
// live session, for when the cwd link under /proc goes unread: the sandbox of
// the executor's unit runs it in a user namespace of its own, where the link
// is the collector's to read, and a collector that does not answer leaves it
// refused.
func sessionFileCwd(pid int) string {
	for _, dir := range sessionsDirs() {
		if s, ok := readSessionFile(dir, pid); ok {
			return strings.TrimRight(s.CWD, "/")
		}
	}
	return ""
}
